package vinculum

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/store"
)

// within reports whether dir is one of the directories or lies below one.
func within(dir string, dirs []string) bool {
	dir = filepath.Clean(dir) + string(filepath.Separator)
	for _, d := range dirs {
		if strings.HasPrefix(dir, filepath.Clean(d)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// startDir is where a directive of the Queen's starts when she names no
// directory, and the machine that is on: the cube's directory when she asks
// for it; else the first project of the area she names; else the project
// of an area that holds the directory she calls from; else the cube's
// directory; else where she calls from.
func (s *Server) startDir(req api.NewRequest, area home.Area) (dir, host string, err error) {
	cube, err := s.cubeDir()
	if err != nil {
		return "", "", err
	}
	switch {
	case req.Host != "":
		return "", "", errorf(http.StatusBadRequest, "name the directory on %s as an absolute path: --dir DIR", req.Host)
	case req.CubeDir && cube == "":
		return "", "", errorf(http.StatusConflict, "the cube %s has no directory: give it one with `borg cube set-dir %s DIR`", s.Cube, s.Cube)
	case req.CubeDir:
		return cube, "", nil
	case len(area.Projects) > 0:
		return area.Projects[0], area.Host, nil
	case area.Host != "":
		return "", "", errorf(http.StatusBadRequest,
			"the area %s is on %s and names no project there: name the directory with --host and --dir", area.Name, area.Host)
	}
	if req.Area == "" && req.Cwd != "" {
		if _, project, err := s.covering("", req.Cwd); err != nil || project != "" {
			return project, "", err
		}
	}
	switch {
	case cube != "":
		return cube, "", nil
	case filepath.IsAbs(req.Cwd):
		return req.Cwd, "", nil
	}
	return "", "", errorf(http.StatusBadRequest, "name the directory the directive starts in: --dir DIR")
}

// cubeDir returns the cube's directory, "" when it has none.
func (s *Server) cubeDir() (string, error) {
	cube, err := s.Home.Cube()
	if err != nil {
		return "", err
	}
	return cube.StartDir()
}

// covering returns the area that has a project which holds dir on the
// machine host, and that project as the area names it. Of several projects
// that hold dir, the one that lies deepest counts. It returns no area when
// none holds dir, and when two areas name that project.
func (s *Server) covering(host, dir string) (home.Area, string, error) {
	areas, err := s.Home.Areas()
	if err != nil {
		return home.Area{}, "", err
	}
	m := s.site(host)
	if dir, err = m.resolved(dir); err != nil {
		return home.Area{}, "", err
	}
	var held home.Area
	var named, deepest string
	shared := false
	for _, a := range areas {
		if a.Host != host {
			continue
		}
		for _, project := range a.Projects {
			real, err := m.resolved(project)
			if err != nil {
				return home.Area{}, "", err
			}
			switch {
			case !within(dir, []string{real}) || len(real) < len(deepest):
			case len(real) > len(deepest):
				held, named, deepest, shared = a, project, real, false
			case a.Name != held.Name:
				shared = true
			}
		}
	}
	if shared {
		return home.Area{}, "", nil
	}
	return held, named, nil
}

// cubeSettings shows the cube's settings, and changes its directory.
func (s *Server) cubeSettings(ctx context.Context, c caller, req api.CubeRequest) (api.Cube, error) {
	if req.Dir != nil {
		dir := *req.Dir
		if dir != "" {
			if !filepath.IsAbs(dir) {
				return api.Cube{}, errorf(http.StatusBadRequest, "the directory %q is not an absolute path", dir)
			}
			if _, isDir, err := s.site("").stat(dir); err != nil {
				return api.Cube{}, err
			} else if !isDir {
				return api.Cube{}, errorf(http.StatusBadRequest, "%s is not a directory", dir)
			}
		}
		if err := s.Home.SetDir(dir); err != nil {
			return api.Cube{}, err
		}
		s.publish("cube.changed", "", "", "")
	}
	dir, err := s.cubeDir()
	return api.Cube{Name: s.Cube, Dir: dir}, err
}

// hostFor is the machine a drone of an area works on when asker asks for
// it: the area's, when the area names one or has projects, which lie on the
// Queen's machine unless it says otherwise; else the asker's.
func hostFor(asker store.Drone, area home.Area) string {
	if area.Host != "" || len(area.Projects) > 0 {
		return area.Host
	}
	return asker.Host
}

// baseDir is the directory a requested drone works in, or takes its
// worktree from, on the machine m: the one the request names, else the
// asker's when it lies on that machine and the area covers it, else the
// area's first project.
func (m site) baseDir(asker store.Drone, area home.Area, named string) (string, error) {
	dir := asker.Dir
	switch {
	case named != "":
		if !filepath.IsAbs(named) {
			return "", errorf(http.StatusBadRequest, "the directory %q is not an absolute path", named)
		}
		dir = named
	case len(area.Projects) > 0 && (asker.Host != m.host || !within(asker.Dir, area.Projects)):
		dir = area.Projects[0]
	case asker.Host != m.host:
		return "", errorf(http.StatusBadRequest,
			"the drones of the area %s work on %s, and the area names no project there: name the directory with --dir", area.Name, m.host)
	}
	if _, isDir, err := m.stat(dir); err != nil {
		return "", err
	} else if !isDir {
		return "", errorf(http.StatusBadRequest, "%s is not a directory", on(m.host, dir))
	}
	return dir, nil
}

// worktree describes a worktree that can be made for a directive.
type worktree struct {
	at     site   // the machine it is made on
	base   string // the directory it is taken from
	prefix string // where base lies below the root of its tree
	root   string // the directory new worktrees go in
	// exclude is the repository's info/exclude file when root lies in
	// the repository's .borg directory, which that file keeps out of the
	// status.
	exclude string
}

// planWorktree checks that a worktree can be taken from base. The area's
// own directory for worktrees is used on the machine the area is on.
func (m site) planWorktree(base string, area home.Area) (worktree, error) {
	w := worktree{at: m, base: base}
	if area.Host == m.host {
		w.root = area.Worktrees
	}
	git := m.git
	if err := m.reach(context.Background()); err != nil {
		return w, err
	}
	if inside, err := git(base, "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		return w, errorf(http.StatusBadRequest, "%s is not in the working tree of a git repository, so no worktree can be taken from it", base)
	}
	if _, err := git(base, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return w, errorf(http.StatusBadRequest, "the repository of %s has no commit yet, so no worktree can be taken from it", base)
	}
	var err error
	if w.prefix, err = git(base, "rev-parse", "--show-prefix"); err != nil {
		return w, err
	}
	if w.root == "" {
		// The repository's first working tree is the one it was made
		// with, also when base lies in another.
		list, err := git(base, "worktree", "list", "--porcelain")
		if err != nil {
			return w, err
		}
		first, _, _ := strings.Cut(list, "\n")
		main, ok := strings.CutPrefix(first, "worktree ")
		if !ok {
			return w, fmt.Errorf("git worktree list: no working tree in %q", first)
		}
		common, err := git(base, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return w, err
		}
		w.root = filepath.Join(main, ".borg", "worktrees")
		w.exclude = filepath.Join(common, "info", "exclude")
	}
	return w, nil
}

// add makes the worktree for a directive on a branch of its own, taken from
// what base has checked out. It returns the directory in the new worktree
// that corresponds to base, or the worktree's root when nothing committed
// lies in base.
func (w worktree) add(id string) (dir, branch string, err error) {
	path := filepath.Join(w.root, id)
	branch = "borg/" + id
	if _, err := w.at.do(machine.Op{Kind: machine.Mkdir, Path: w.root}); err != nil {
		return "", "", err
	}
	if w.exclude != "" {
		if _, err := w.at.do(machine.Op{Kind: machine.Exclude, Path: w.exclude}); err != nil {
			return "", "", err
		}
	}
	if _, err := w.at.git(w.base, "worktree", "add", "-q", "--no-track", "-b", branch, path, "HEAD"); err != nil {
		return "", "", err
	}
	dir = filepath.Join(path, w.prefix)
	if !w.at.isDir(dir) {
		dir = path
	}
	return dir, branch, nil
}

// remove takes back what add made for a directive.
func (w worktree) remove(id string) {
	_, _ = w.at.git(w.base, "worktree", "remove", "--force", filepath.Join(w.root, id))
	_, _ = w.at.git(w.base, "branch", "-D", "borg/"+id)
}

// projectDir returns the directory in a directive's worktree that corresponds
// to a project of the area: there the area's setup and teardown commands
// run. That is the worktree's root for a project that holds the whole
// repository, and for one whose directory is not in the worktree. It
// returns "" for a worktree that was taken from none of them. A worktree was
// taken from a project when the directory it was taken from lies in the
// project, in whichever working tree of the project's repository, on the
// area's machine.
func (s *Server) projectDir(d home.Directive, area home.Area) (string, error) {
	if d.Host != area.Host {
		return "", nil
	}
	m := s.site(d.Host)
	common, top, prefix, err := m.place(d.From)
	if err != nil || top == "" {
		return "", err
	}
	// Of several projects that hold the directory, the deepest counts.
	below, found := "", false
	for _, project := range area.Projects {
		c, _, p, err := m.place(project)
		if err != nil {
			return "", err
		}
		switch {
		case c != common:
			// A project that is no directory of the repository can hold
			// the whole working tree.
			dir, err := m.resolved(project)
			if err != nil {
				return "", err
			}
			found = found || within(filepath.Join(top, prefix), []string{dir})
		case strings.HasPrefix(prefix, p):
			found = true
			if len(p) > len(below) {
				below = p
			}
		}
	}
	if !found {
		return "", nil
	}
	_, root, _, err := m.place(d.Dir)
	if err != nil || root == "" {
		return "", err
	}
	if dir := filepath.Join(root, below); m.isDir(dir) {
		return dir, nil
	}
	return root, nil
}

// setUp has the setup command of a directive's area run in its new worktree,
// on its own. Until the command has ended, a drone that reads its brief is
// told to wait, and the directive is not closed. What came of the command
// goes into the record, and to a drone that waits as mail.
func (s *Server) setUp(d home.Directive, area home.Area) {
	if area.Setup == "" {
		return
	}
	record := func(came string) {
		if err := s.Home.AppendRecord(d.ID, "vinculum", "setup", "The command of the area "+area.Name+" for a new worktree. "+came, s.now()); err != nil {
			s.logf("record the setup of %s: %v", d.ID, err)
		}
	}
	dir, err := s.projectDir(d, area)
	switch {
	case err != nil:
		record(fmt.Sprintf("`%s` was not run in %s: %v", area.Setup, on(d.Host, d.Dir), err))
		s.publish("record.added", d.ID, "", "setup")
		return
	case dir == "":
		return
	}
	s.setupMu.Lock()
	if s.settingUp == nil {
		s.settingUp = map[string]bool{}
	}
	s.settingUp[d.ID] = false
	s.setupMu.Unlock()
	s.background.Go(func() {
		came, ok, err := s.run(d.Host, dir, area.Setup, 0)
		if err != nil {
			came = fmt.Sprintf("`%s` could not be run in %s: %v", area.Setup, on(d.Host, dir), err)
		}
		came = kept(came)
		// Whoever finds the command ended finds the record of it, and the
		// mail for a drone that waits.
		s.setupMu.Lock()
		record(came)
		waits := s.settingUp[d.ID]
		delete(s.settingUp, d.ID)
		switch {
		case !waits:
		case ok:
			s.tell(d.ID, 0, "Your worktree is ready: the command of your area has ended there. Go on with your work.\n\n"+came)
		default:
			s.tell(d.ID, 0, "The command of your area failed in your worktree. See what it printed before you work there.\n\n"+came)
		}
		s.setupMu.Unlock()
		s.publish("record.added", d.ID, "", "setup")
		s.logf("%s: the setup of its worktree: %s", d.ID, firstLine(came, 200))
	})
}

// setupNotice tells a drone to wait while the setup command of its area
// runs in its worktree; "" when none does.
func (s *Server) setupNotice(directive string) string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if _, running := s.settingUp[directive]; !running {
		return ""
	}
	s.settingUp[directive] = true
	return "Your worktree is not ready yet: the setup command of your area still runs in it. " +
		"Read this brief, then say in one line that you wait, and end your turn. " +
		"Run nothing in the worktree and change nothing there until mail tells you how the command ended.\n"
}

// teardownTimeout stops a teardown command that does not end. The close it
// runs in holds up every other start, hand over and close meanwhile.
var teardownTimeout = time.Minute

// tearDown has the teardown command of a directive's area run in its
// worktree, before that is removed and after its drones have ended. It fails
// when the command does, with what the command printed.
func (s *Server) tearDown(d home.Directive) error {
	area, err := s.Home.Area(d.Area)
	switch {
	case errors.Is(err, home.ErrNotFound):
		return nil
	case err != nil:
		return err
	case area.Teardown == "":
		return nil
	}
	if there, err := s.site(d.Host).exists(d.Dir); err != nil || !there {
		return err
	}
	dir, err := s.projectDir(d, area)
	if err != nil || dir == "" {
		return err
	}
	came, ok, err := s.run(d.Host, dir, area.Teardown, teardownTimeout)
	if err != nil {
		return fmt.Errorf("the teardown command of the area %s could not be run in its worktree: %w", area.Name, err)
	}
	came = kept(came)
	if err := s.Home.AppendRecord(d.ID, "vinculum", "teardown", "The command of the area "+area.Name+" for a worktree that is removed. "+came, s.now()); err != nil {
		return err
	}
	if !ok {
		return errorf(http.StatusConflict,
			"the teardown command of the area %s failed in its worktree. The worktree is still there, and the drones of %s have ended. "+
				"Close again when what the command names is put right; "+
				"the Queen removes the worktree without the command with `borg close --no-teardown %s`.\n\n%s", area.Name, d.ID, d.ID, came)
	}
	return nil
}

// worktreeCommands says what the vinculum runs in the worktrees of an area's
// projects, or "".
func worktreeCommands(area home.Area) string {
	var b strings.Builder
	if area.Setup != "" {
		fmt.Fprintf(&b, "The vinculum runs `%s` in each new worktree of the area's projects, before its drone works there.\n", area.Setup)
	}
	if area.Teardown != "" {
		fmt.Fprintf(&b, "The vinculum runs `%s` in each worktree of the area's projects before it removes it.\n", area.Teardown)
	}
	return b.String()
}
