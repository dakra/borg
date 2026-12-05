package vinculum

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/policy"
	"github.com/dakra/borg/internal/store"
)

// action is a lasting action a drone asked for, as the vinculum performs it.
type action struct {
	Kind    string   `json:"kind"`
	Dir     string   `json:"dir"`               // where git, or the command, runs
	Message string   `json:"message,omitempty"` // commit, land
	Files   []string `json:"files,omitempty"`   // commit: below Dir

	// For land: the directive whose branch lands, and its worktree. Branch
	// is the branch that lands; for push and pr, the branch that is pushed.
	Directive string `json:"directive,omitempty"`
	Tree      string `json:"tree,omitempty"`
	Branch    string `json:"branch,omitempty"`

	// Tip is the commit that is merged or pushed: the branch's, when the
	// draft was made.
	Tip string `json:"tip,omitempty"`

	Remote  string `json:"remote,omitempty"` // push, pr
	Repo    string `json:"repo,omitempty"`   // pr: the repository on GitHub, as gh names it
	Title   string `json:"title,omitempty"`  // pr
	Body    string `json:"body,omitempty"`
	Base    string `json:"base,omitempty"`
	Draft   bool   `json:"draft,omitempty"`
	Command string `json:"command,omitempty"` // run

	// For area: the proposed area's name, its one line and the directories
	// it covers. Body holds its rules.
	Area        string   `json:"area,omitempty"`
	Description string   `json:"description,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	Proposer    string   `json:"proposer,omitempty"` // the drone that proposed it

	// Seal stands for what the draft showed. The action is performed only
	// while a fresh draft carries the same seal.
	Seal string `json:"seal,omitempty"`
}

// actArea is the action that creates a proposed area. No grant covers it.
const actArea = "area"

// notAreas are names an area cannot take: drones without an area carry
// the first, and `borg ask` reads the others as who is asked.
var notAreas = []string{"drone", "queen", "asker", vinculumName}

// area returns the area an action proposes.
func (a action) area() home.Area {
	return home.Area{Name: a.Area, Description: a.Description, Projects: a.Projects, Body: a.Body}
}

// staleError says that what an action would do is no longer what its draft
// showed, and carries the action and its draft as they are now.
type staleError struct {
	title, draft string
	fresh        action
}

func (e *staleError) Error() string {
	return "what this would do has changed since it was shown"
}

// partError says that an action failed after a part of it was done.
type partError struct {
	done string
	err  error
}

func (e *partError) Error() string { return e.done + " But " + e.err.Error() }

func (e *partError) Unwrap() error { return e.err }

func seal(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

// diff runs git diff so that it prints the same whatever the Queen's own
// settings for it are.
func diff(dir string, env []string, args ...string) (string, error) {
	return gitEnv(dir, env, append([]string{"diff", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}, args...)...)
}

// underway names what is half done in a working tree, such as a merge that
// waits for its conflicts to be resolved; "" when nothing is.
func underway(dir string) string {
	for what, marks := range map[string][]string{
		"a merge": {"MERGE_HEAD"}, "a cherry-pick": {"CHERRY_PICK_HEAD"}, "a revert": {"REVERT_HEAD"},
		"a rebase": {"rebase-merge", "rebase-apply"},
	} {
		for _, mark := range marks {
			path, err := git(dir, "rev-parse", "--path-format=absolute", "--git-path", mark)
			if err != nil {
				continue
			}
			if _, err := os.Stat(path); err == nil {
				return what
			}
		}
	}
	return ""
}

// gitTimeout bounds a git or gh call that talks to another machine.
const gitTimeout = 5 * time.Minute

// remote runs a command that talks to another machine, in dir, without a
// prompt for a name or a password.
func remote(ctx context.Context, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(name), args[0], err, strings.TrimSpace(out.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// act handles `borg act`: the vinculum performs the action at once where a
// grant covers it, and otherwise puts it in the Queen's inbox with the exact
// thing it would do.
func (s *Server) act(ctx context.Context, c caller, req api.ActRequest) (api.Acted, error) {
	drone := *c.drone
	if drone.Question != 0 {
		return api.Acted{}, errorf(http.StatusBadRequest, "a body that answers a question changes nothing")
	}
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return api.Acted{}, err
	}
	if d.State == home.StateClosed {
		return api.Acted{}, errorf(http.StatusConflict, "%s is closed", d.ID)
	}
	top, _, err := s.top(d)
	if err != nil {
		return api.Acted{}, err
	}
	a, err := s.planAction(drone, d, req)
	if err != nil {
		return api.Acted{}, err
	}
	title, draft, err := s.prepare(&a)
	if err != nil {
		return api.Acted{}, err
	}

	grant, ok := s.granted(drone, d, top, a)
	if ok {
		outcome, err, pending := s.performThen(a, s.AskWait, func(outcome string, err error, late bool) {
			s.recordAction(d.ID, drone.Designation, title, "Performed under the grant "+grant+".", outcome, err)
			if late {
				s.tell(d.ID, 0, "What you asked for under a grant has ended: "+title+".\n\n"+outcomeText(outcome, err))
			}
		})
		switch {
		case pending:
			return api.Acted{Text: "Granted, and still running. What comes of it arrives as mail."}, nil
		case err != nil:
			return api.Acted{}, errorf(http.StatusConflict, "granted, but it failed: %v", err)
		}
		return api.Acted{Done: true, Text: "Granted and done. " + outcome}, nil
	}

	raw, err := json.Marshal(a)
	if err != nil {
		return api.Acted{}, err
	}
	// A directive that is being closed takes no new approval.
	s.bodies.Lock()
	defer s.bodies.Unlock()
	if now, err := s.Home.Directive(d.ID); err != nil {
		return api.Acted{}, err
	} else if now.State == home.StateClosed {
		return api.Acted{}, errorf(http.StatusConflict, "%s is closed", d.ID)
	}
	item, err := s.addItem(store.Item{
		Kind: store.ItemApproval, Directive: d.ID, Drone: drone.Designation,
		Title: title, Body: strings.TrimSpace(req.Why), Draft: draft, Action: string(raw), Outside: drone.Outside,
	})
	if err != nil {
		return api.Acted{}, err
	}
	text := fmt.Sprintf("This waits for the Queen's word: it is item %d in her inbox, with exactly what it would do. "+
		"Her answer arrives as mail. Go on with work that does not depend on it, or end your turn and you are woken.", item.ID)
	if grant != "" {
		text += " The grant " + grant + " does not hold for you, because your session has read content from outside this machine."
	}
	return api.Acted{Item: item.ID, Text: text}, nil
}

// granted reports whether an action is performed without asking the Queen,
// and names the grant that covers it; "" when none does. Grants sit on the
// directive the Queen started and stand in the rules of the drone's area.
// A grant for a command line holds where the drone works. None holds for a
// session that has read content from outside the machine.
func (s *Server) granted(drone store.Drone, d, top home.Directive, a action) (string, bool) {
	if !policy.Allows(s.grantsFor(d, top), a.Kind, a.Command) {
		return "", false
	}
	if a.Kind == policy.Run {
		dirs := []string{workspaceOf(d)}
		for _, project := range s.projectsOf(d) {
			dirs = append(dirs, resolved(project))
		}
		if !within(resolved(a.Dir), dirs) {
			return "", false
		}
	}
	return policy.Grant(a.Kind, a.Command), drone.Outside == ""
}

// workspaceOf returns the working tree a directive's drone works in, or its
// directory when that lies in no repository.
func workspaceOf(d home.Directive) string {
	if root, err := git(d.Dir, "rev-parse", "--show-toplevel"); err == nil && root != "" {
		return root
	}
	return resolved(d.Dir)
}

// resolved returns a directory's path without symbolic links.
func resolved(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// grantsFor lists the grants in effect for a directive under a top one.
func (s *Server) grantsFor(d, top home.Directive) []string {
	given := top.Grants
	if d.Area != "" {
		if area, err := s.Home.Area(d.Area); err == nil {
			given = append(append([]string{}, given...), area.Grants...)
		}
	}
	var grants []string
	for _, g := range given {
		if g, err := policy.CheckGrant(g); err == nil {
			grants = append(grants, g)
		}
	}
	return grants
}

// planAction turns a drone's request into the action the vinculum would
// perform, and refuses what is not the drone's to ask for.
func (s *Server) planAction(drone store.Drone, d home.Directive, req api.ActRequest) (action, error) {
	a := action{Kind: req.Action, Message: strings.TrimSpace(req.Message)}
	switch req.Action {
	case policy.Commit:
		switch {
		case d.Branch != "":
			return a, errorf(http.StatusBadRequest, "you work in a worktree of your own: commit on %s with plain git", d.Branch)
		case d.Workspace == home.WorkspaceNone:
			return a, errorf(http.StatusBadRequest, "your work changes no files, so there is nothing of yours to commit")
		case a.Message == "":
			return a, errorf(http.StatusBadRequest, "give the commit its message: -m MESSAGE")
		case len(req.Files) == 0:
			return a, errorf(http.StatusBadRequest, "name the files to commit: yours only, in a tree you share")
		}
		root, err := git(d.Dir, "rev-parse", "--show-toplevel")
		if err != nil {
			return a, errorf(http.StatusBadRequest, "%s is not in a git repository", d.Dir)
		}
		a.Dir = root
		for _, file := range req.Files {
			rel, err := below(root, file)
			if err != nil {
				return a, err
			}
			a.Files = append(a.Files, rel)
		}

	case policy.Land:
		landing := d
		if req.Directive != "" {
			var err error
			if landing, err = s.Home.FindDirective(req.Directive); err != nil {
				return a, err
			}
		}
		switch {
		case landing.ID != d.ID && landing.Parent != d.ID:
			return a, errorf(http.StatusForbidden, "%s is neither your directive nor one you requested", landing.ID)
		case landing.ID == d.ID && d.Parent != "":
			return a, errorf(http.StatusBadRequest,
				"your branch is %s's to take over: commit your work on %s and report", d.Asker, d.Branch)
		case landing.Branch == "":
			return a, errorf(http.StatusBadRequest, "%s has no worktree of its own, so no branch to land", landing.ID)
		case landing.ID != d.ID && d.Branch != "":
			return a, errorf(http.StatusBadRequest,
				"you work in a worktree of your own: merge it yourself with `git merge %s`", landing.Branch)
		}
		a.Directive, a.Branch, a.Tree, a.Dir = landing.ID, landing.Branch, landing.Dir, landing.From
		if a.Dir == "" {
			return a, errorf(http.StatusConflict, "%s does not record where its worktree was taken from", landing.ID)
		}

	case policy.Push, policy.PR:
		if d.Workspace == home.WorkspaceNone {
			return a, errorf(http.StatusBadRequest, "your work changes no files, so there is nothing of yours to push")
		}
		branch, err := git(d.Dir, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil || branch == "HEAD" {
			return a, errorf(http.StatusConflict, "%s has no branch checked out", d.Dir)
		}
		a.Dir, a.Branch, a.Remote = d.Dir, branch, req.Remote
		if a.Remote == "" {
			// "." names the repository itself, for a branch that follows
			// another branch of it.
			if a.Remote, _ = git(d.Dir, "config", "branch."+branch+".remote"); a.Remote == "" || a.Remote == "." {
				a.Remote = "origin"
			}
		}
		if _, err := git(d.Dir, "remote", "get-url", a.Remote); err != nil {
			return a, errorf(http.StatusConflict, "the repository of %s has no remote %q", d.Dir, a.Remote)
		}
		if req.Action == policy.PR {
			a.Title, a.Body, a.Base, a.Draft = strings.TrimSpace(req.Title), strings.TrimSpace(req.Body), req.Base, req.Draft
			if a.Title == "" {
				return a, errorf(http.StatusBadRequest, "give the pull request its title: --title TITLE")
			}
			if a.Base == "" {
				// The branch the remote has checked out, as far as this
				// repository knows.
				head, _ := git(d.Dir, "symbolic-ref", "--short", "refs/remotes/"+a.Remote+"/HEAD")
				if _, a.Base, _ = strings.Cut(head, "/"); a.Base == "" {
					a.Base = "main"
				}
			}
			if a.Base == a.Branch {
				return a, errorf(http.StatusConflict, "%s is the branch the pull request would go into: work on a branch of its own", a.Branch)
			}
			url, _ := git(d.Dir, "remote", "get-url", a.Remote)
			a.Repo = ghRepo(url)
		}

	case policy.Run:
		a.Command = strings.TrimSpace(req.Command)
		if a.Command == "" {
			return a, errorf(http.StatusBadRequest, "give the command line: borg act run -- COMMAND LINE")
		}
		a.Dir = drone.Dir
		if req.Dir != "" {
			if !filepath.IsAbs(req.Dir) {
				return a, errorf(http.StatusBadRequest, "the directory %q is not an absolute path", req.Dir)
			}
			a.Dir = req.Dir
		}

	case actArea:
		a.Area, a.Description, a.Body = strings.TrimSpace(req.Area), firstLine(req.Description, 200), strings.TrimSpace(req.Body)
		a.Proposer = drone.Designation
		switch {
		case a.Area == "" || home.Slug(a.Area) != a.Area:
			return a, errorf(http.StatusBadRequest, "name the area in lower-case words joined by hyphens")
		case slices.Contains(notAreas, a.Area):
			return a, errorf(http.StatusBadRequest, "%q names something else in a cube: choose another name", a.Area)
		case a.Description == "":
			return a, errorf(http.StatusBadRequest, "say in one line what the area holds: --description TEXT")
		}
		for _, project := range req.Projects {
			if info, err := os.Stat(project); !filepath.IsAbs(project) || err != nil || !info.IsDir() {
				return a, errorf(http.StatusBadRequest, "the project %q is not a directory", project)
			}
			a.Projects = append(a.Projects, filepath.Clean(project))
		}

	default:
		return a, errorf(http.StatusBadRequest, "unknown action %q: use %s or %s", req.Action, strings.Join(policy.Actions, ", "), actArea)
	}
	return a, nil
}

// ghRepo returns the repository a remote's address names, as gh's --repo
// takes it: OWNER/REPO, with the host in front when it is not github.com.
// It returns "" for an address that names no such repository.
func ghRepo(address string) string {
	host, path := "", ""
	if scheme, rest, ok := strings.Cut(address, "://"); ok {
		if scheme == "file" {
			return ""
		}
		host, path, _ = strings.Cut(rest, "/")
	} else if before, after, ok := strings.Cut(address, ":"); ok && !strings.Contains(before, "/") {
		host, path = before, after // user@host:path
	}
	if _, after, ok := strings.Cut(host, "@"); ok {
		host = after
	}
	host, _, _ = strings.Cut(host, ":")
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.Count(path, "/") != 1 {
		return ""
	}
	if host == "github.com" {
		return path
	}
	return host + "/" + path
}

// below returns file as a path below root, and refuses one that lies
// elsewhere.
func below(root, file string) (string, error) {
	if !filepath.IsAbs(file) {
		return "", errorf(http.StatusBadRequest, "the file %q is not an absolute path", file)
	}
	// The file may be gone, when its removal is what is committed; its
	// directory is not.
	if dir, err := filepath.EvalSymlinks(filepath.Dir(file)); err == nil {
		file = filepath.Join(dir, filepath.Base(file))
	}
	rel, err := filepath.Rel(root, file)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errorf(http.StatusBadRequest, "%s is not a file in %s", file, root)
	}
	return rel, nil
}

// prepare works out the exact thing an action would do, as the Queen is
// shown it, and seals the action to it. It fails when there is nothing to
// do, or when the action could not be performed as things stand.
func (s *Server) prepare(a *action) (title, draft string, err error) {
	switch a.Kind {
	case policy.Commit:
		title, draft, index, err := commitDraft(a)
		os.Remove(index)
		return title, draft, err
	case policy.Land:
		return landDraft(a)
	case policy.Push, policy.PR:
		return pushDraft(a)
	case policy.Run:
		a.Seal = ""
		return "run: " + firstLine(a.Command, 70), fmt.Sprintf("Run this command line as you, in %s:\n\n    %s\n", a.Dir, a.Command), nil
	case actArea:
		if _, err := s.Home.Area(a.Area); !errors.Is(err, home.ErrNotFound) {
			return "", "", errorf(http.StatusConflict, "the area %s exists already", a.Area)
		}
		content, err := home.AreaFile(a.area())
		if err != nil {
			return "", "", err
		}
		a.Seal = seal(a.Area, content)
		return "area " + a.Area + ": " + firstLine(a.Description, 60),
			fmt.Sprintf("Create the area %s, with this area.md:\n\n%s", a.Area, indent(content)), nil
	}
	return "", "", fmt.Errorf("unknown action %q", a.Kind)
}

// firstLine returns the first line of text, cut to at most max characters.
func firstLine(text string, max int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if runes := []rune(line); len(runes) > max {
		return string(runes[:max-1]) + "…"
	}
	return line
}

// commitDraft computes what committing the named files would record. It
// builds that in an index file of its own, so that the tree's index stays as
// it is, and returns the file's name: a commit from it records exactly what
// the draft shows. The caller removes the file.
func commitDraft(a *action) (title, draft, index string, err error) {
	if what := underway(a.Dir); what != "" {
		return "", "", "", errorf(http.StatusConflict, "%s is under way in %s: nothing is committed there until it is over", what, a.Dir)
	}
	tmp, err := os.CreateTemp("", "borg-index-*")
	if err != nil {
		return "", "", "", err
	}
	tmp.Close()
	index = tmp.Name()
	os.Remove(index) // git makes the file itself
	env := []string{"GIT_INDEX_FILE=" + index}

	if _, err := git(a.Dir, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		if _, err := gitEnv(a.Dir, env, "read-tree", "HEAD"); err != nil {
			return "", "", index, err
		}
	}
	if _, err := gitEnv(a.Dir, env, append([]string{"add", "-A", "--"}, a.Files...)...); err != nil {
		return "", "", index, errorf(http.StatusBadRequest, "these files cannot be committed: %v", err)
	}
	changes, err := diff(a.Dir, env, "--cached")
	if err != nil {
		return "", "", index, err
	}
	if changes == "" {
		return "", "", index, errorf(http.StatusConflict, "nothing to commit: %s hold no change", strings.Join(a.Files, ", "))
	}
	branch, err := git(a.Dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || branch == "HEAD" {
		return "", "", index, errorf(http.StatusConflict, "%s has no branch checked out, so nothing is committed there", a.Dir)
	}
	a.Seal = seal(branch, a.Message, changes)
	title = fmt.Sprintf("commit on %s: %s", branch, firstLine(a.Message, 60))
	draft = fmt.Sprintf("Commit these files on %s, in %s:\n\n    %s\n\nwith the message:\n\n%s\n\n%s\n",
		branch, a.Dir, strings.Join(a.Files, "\n    "), indent(a.Message), changes)
	return title, draft, index, nil
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(text, "\n", "\n    ")
}

// landDraft computes what merging a directive's branch would change in the
// tree it was taken from.
func landDraft(a *action) (string, string, error) {
	tip, err := git(a.Dir, "rev-parse", "--verify", "-q", "refs/heads/"+a.Branch)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the branch %s is gone", a.Branch)
	}
	a.Tip = tip
	if what := underway(a.Dir); what != "" {
		return "", "", errorf(http.StatusConflict, "%s is under way in %s: nothing lands there until it is over", what, a.Dir)
	}
	if _, err := os.Stat(a.Tree); err == nil {
		if left, err := uncommitted(a.Tree); err != nil {
			return "", "", err
		} else if left != "" {
			return "", "", errorf(http.StatusConflict, "commit the work on %s first. Not committed in %s:\n%s", a.Branch, a.Tree, left)
		}
	}
	target, err := git(a.Dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || target == "HEAD" {
		return "", "", errorf(http.StatusConflict, "%s has no branch checked out, so nothing can land there", a.Dir)
	}
	if _, err := git(a.Dir, "merge-base", "--is-ancestor", tip, "HEAD"); err == nil {
		return "", "", errorf(http.StatusConflict, "%s holds all of %s already: nothing is left to land", target, a.Branch)
	}
	merged, err := git(a.Dir, "merge-tree", "--write-tree", "HEAD", tip)
	if err != nil {
		return "", "", errorf(http.StatusConflict,
			"%s does not merge into %s without conflicts. Merge %s into %s, resolve them, commit, and ask again.",
			a.Branch, target, target, a.Branch)
	}
	commits, err := git(a.Dir, "log", "--format=%h %s", "HEAD.."+tip)
	if err != nil {
		return "", "", err
	}
	changes, err := diff(a.Dir, nil, "HEAD", merged)
	if err != nil {
		return "", "", err
	}
	a.Seal = seal(target, tip, changes)
	title := fmt.Sprintf("land %s on %s", a.Branch, target)
	draft := fmt.Sprintf("Merge the branch %s into %s, in %s.\n\nIts commits:\n\n%s\n\nWhat changes in %s:\n\n%s\n",
		a.Branch, target, a.Dir, indent(commits), target, changes)
	return title, draft, nil
}

// pushDraft computes what a push, or a pull request, would publish.
func pushDraft(a *action) (string, string, error) {
	tip, err := git(a.Dir, "rev-parse", "--verify", "-q", "refs/heads/"+a.Branch)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the branch %s is gone", a.Branch)
	}
	a.Tip = tip
	url, err := git(a.Dir, "remote", "get-url", a.Remote)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the repository of %s has no remote %q", a.Dir, a.Remote)
	}
	// What the other side has, as far as this repository knows: for a pull
	// request the branch it goes into, for a push the branch itself.
	have := "refs/remotes/" + a.Remote + "/" + a.Branch
	if a.Kind == policy.PR {
		have = "refs/remotes/" + a.Remote + "/" + a.Base
	}
	var commits, changes string
	if _, err := git(a.Dir, "rev-parse", "--verify", "-q", have); err == nil {
		if commits, err = git(a.Dir, "log", "--format=%h %s", have+".."+tip); err != nil {
			return "", "", err
		}
		if changes, err = diff(a.Dir, nil, have+"..."+tip); err != nil {
			return "", "", err
		}
	} else if commits, err = git(a.Dir, "log", "--format=%h %s", tip, "--not", "--remotes="+a.Remote); err != nil {
		return "", "", err
	}
	if commits == "" {
		return "", "", errorf(http.StatusConflict, "nothing to publish: %s has every commit of %s", a.Remote, a.Branch)
	}
	if a.Kind == policy.Push {
		a.Seal = seal(tip)
		title := fmt.Sprintf("push %s to %s", a.Branch, a.Remote)
		draft := fmt.Sprintf("Push the branch %s to %s (%s).\n\nIts commits that are not there yet:\n\n%s\n\n%s\n",
			a.Branch, a.Remote, url, indent(commits), changes)
		return title, draft, nil
	}
	a.Seal = seal(tip, a.Title, a.Body, a.Base, a.Repo, fmt.Sprint(a.Draft))
	kind := "a pull request"
	if a.Draft {
		kind = "a draft pull request"
	}
	into := a.Base
	if a.Repo != "" {
		into += " of " + a.Repo
	}
	title := fmt.Sprintf("pull request for %s: %s", a.Branch, firstLine(a.Title, 60))
	draft := fmt.Sprintf("Push the branch %s to %s (%s) and open %s into %s.\n\nTitle: %s\n\n%s\n\nIts commits:\n\n%s\n\n%s\n",
		a.Branch, a.Remote, url, kind, into, a.Title, indent(a.Body), indent(commits), changes)
	return title, draft, nil
}

// perform carries an action out, when what it would do is still what its
// seal stands for. It returns what came of it, for the drone that asked.
func (s *Server) perform(ctx context.Context, a *action) (string, error) {
	if a.Kind == policy.Run {
		return s.run(ctx, *a)
	}
	// One change to a repository at a time.
	s.acting.Lock()
	defer s.acting.Unlock()
	sealed := a.Seal
	var title, draft, index string
	var err error
	if a.Kind == policy.Commit {
		title, draft, index, err = commitDraft(a)
		defer os.Remove(index)
	} else {
		title, draft, err = s.prepare(a)
	}
	if err != nil {
		return "", err
	}
	if a.Seal != sealed {
		return "", &staleError{title: title, draft: draft, fresh: *a}
	}
	switch a.Kind {
	case policy.Commit:
		if _, err := gitEnv(a.Dir, []string{"GIT_INDEX_FILE=" + index}, "commit", "-q", "-m", a.Message); err != nil {
			return "", err
		}
		// The tree's own index follows for the files that were committed.
		if _, err := git(a.Dir, append([]string{"reset", "-q", "--"}, a.Files...)...); err != nil {
			s.logf("after the commit in %s: %v", a.Dir, err)
		}
		at, _ := git(a.Dir, "log", "-1", "--format=%h on %D")
		return "Committed: " + at + ".", nil

	case policy.Land:
		target, _ := git(a.Dir, "rev-parse", "--abbrev-ref", "HEAD")
		message := a.Message
		if message == "" {
			message = fmt.Sprintf("Merge branch '%s'", a.Branch)
		}
		if _, err := git(a.Dir, "merge", "-q", "--no-edit", "-m", message, a.Tip); err != nil {
			// The draft found nothing under way, so a merge that is now is
			// this one.
			if underway(a.Dir) == "a merge" {
				_, _ = git(a.Dir, "merge", "--abort")
			}
			return "", err
		}
		at, _ := git(a.Dir, "rev-parse", "--short", "HEAD")
		return fmt.Sprintf("Landed: %s is in %s, which is at %s now.", a.Branch, target, at), nil

	case policy.Push, policy.PR:
		if _, err := remote(ctx, a.Dir, "git", "push", a.Remote, a.Tip+":refs/heads/"+a.Branch); err != nil {
			return "", err
		}
		pushed := fmt.Sprintf("Pushed: %s is on %s at %s.", a.Branch, a.Remote, a.Tip[:min(len(a.Tip), 10)])
		if a.Kind == policy.Push {
			return pushed, nil
		}
		args := []string{"pr", "create", "--head", a.Branch, "--base", a.Base, "--title", a.Title, "--body", a.Body}
		if a.Repo != "" {
			args = append(args, "--repo", a.Repo)
		}
		if a.Draft {
			args = append(args, "--draft")
		}
		out, err := remote(ctx, a.Dir, s.gh(), args...)
		if err != nil {
			return "", &partError{done: pushed, err: fmt.Errorf("no pull request was opened: %w", err)}
		}
		return pushed + " Pull request: " + out, nil

	case actArea:
		if err := s.Home.CreateArea(a.area(), a.Proposer); err != nil {
			return "", err
		}
		s.publish("area.created", "", "", a.Area)
		return fmt.Sprintf("The area %s exists now. Its entries come with `borg learn %s`.", a.Area, a.Area), nil
	}
	return "", fmt.Errorf("unknown action %q", a.Kind)
}

func (s *Server) gh() string {
	if s.Gh != "" {
		return s.Gh
	}
	return "gh"
}

// runKeep is how much of a command's output is kept, from its end, and
// recordKeep how much of what came of an action goes into the record.
const (
	runKeep    = 32 * 1024
	recordKeep = 2000
)

// run runs one command line with the vinculum's own environment, which is
// the Queen's.
func (s *Server) run(ctx context.Context, a action) (string, error) {
	limit := s.RunTimeout
	if limit <= 0 {
		limit = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", a.Command)
	cmd.Dir = a.Dir
	// A command that is stopped takes what it started with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	ended := "exit status 0"
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		ended = fmt.Sprintf("no end after %s, and was stopped", limit)
	case errors.As(err, &exit):
		ended = exit.Error()
	case err != nil:
		return "", err
	}
	text := out.String()
	if len(text) > runKeep {
		text = "…\n" + text[len(text)-runKeep:]
	}
	return fmt.Sprintf("Ran `%s` in %s: %s.\n\n%s", a.Command, a.Dir, ended, strings.TrimRight(text, "\n")), nil
}

// performThen performs an action on its own and waits up to wait for it.
// then is called when the action has ended, with late set when nobody waits
// for it any more. pending reports that the wait ran out first; otherwise
// then has run when performThen returns.
func (s *Server) performThen(a action, wait time.Duration, then func(outcome string, err error, late bool)) (outcome string, err error, pending bool) {
	type result struct {
		outcome string
		err     error
	}
	var mu sync.Mutex
	waiting, done := true, make(chan result, 1)
	s.background.Go(func() {
		outcome, err := s.perform(context.Background(), &a)
		mu.Lock()
		late := !waiting
		if !late {
			then(outcome, err, false)
		}
		done <- result{outcome, err}
		mu.Unlock()
		if late {
			then(outcome, err, true)
		}
	})
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.outcome, r.err, false
	case <-timer.C:
	}
	mu.Lock()
	defer mu.Unlock()
	select {
	case r := <-done:
		return r.outcome, r.err, false
	default:
		waiting = false
		return "", nil, true
	}
}

func outcomeText(outcome string, err error) string {
	if err != nil {
		return "It failed: " + err.Error()
	}
	return outcome
}

// recordAction writes a lasting action a drone asked for into the
// directive's record: how it was decided, and what came of it.
func (s *Server) recordAction(directive, drone, title, how, outcome string, err error) {
	came := outcomeText(outcome, err)
	if runes := []rune(came); len(runes) > recordKeep {
		head, _, _ := strings.Cut(came, "\n")
		came = head + "\n\n…\n" + string(runes[len(runes)-recordKeep:])
	}
	text := fmt.Sprintf("%s asked: %s. %s\n\n%s", drone, title, how, came)
	if err := s.Home.AppendRecord(directive, "vinculum", "action", text, s.now()); err != nil {
		s.logf("record the action for %s: %v", directive, err)
	}
	s.publish("action.performed", directive, drone, title)
	s.logf("%s: %s, %s: %s", drone, title, how, firstLine(outcomeText(outcome, err), 200))
}

// tell sends a drone's directive what became of something it asked the
// Queen or the vinculum for. item is the inbox item, or 0.
func (s *Server) tell(directive string, item int64, text string) {
	if _, err := s.send(store.Message{
		Kind: store.KindOutcome, Sender: "vinculum", ToDirective: directive, ReplyTo: item, Body: text,
	}); err != nil {
		s.logf("tell %s: %v", directive, err)
	}
}
