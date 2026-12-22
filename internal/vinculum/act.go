package vinculum

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/policy"
	"github.com/dakra/borg/internal/store"
)

// action is a lasting action a drone asked for, as the vinculum performs it.
type action struct {
	Kind string `json:"kind"`
	Dir  string `json:"dir"` // where git, or the command, runs
	// Host is the machine Dir lies on, and for area the proposed
	// projects; empty for the Queen's.
	Host    string   `json:"host,omitempty"`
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

	// For area: the name of the area that is proposed or changed, its one
	// line, the directories it covers, its standing grants and the commands
	// for its worktrees. Body holds its rules. Of an area that exists, what
	// is empty stays as it is.
	Area        string   `json:"area,omitempty"`
	Description string   `json:"description,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	Grants      []string `json:"grants,omitempty"`
	Setup       string   `json:"setup,omitempty"`
	Teardown    string   `json:"teardown,omitempty"`
	Proposer    string   `json:"proposer,omitempty"` // the drone that proposed it
	// The area.md that the draft showed, and whether the area was there.
	content string
	exists  bool

	// Seal stands for what the draft showed. The action is performed only
	// while a fresh draft carries the same seal.
	Seal string `json:"seal,omitempty"`
}

// actArea is the action that writes a proposed area, or a proposed change
// to one. No grant covers it.
const actArea = "area"

// notAreas are names an area cannot take: drones without an area carry
// the first, `borg ask` reads the next ones as who is asked, and
// `borg area add` is a command.
var notAreas = []string{"drone", "queen", "asker", vinculumName, "add"}

// area returns the area an action proposes.
func (a action) area() home.Area {
	area := home.Area{
		Name: a.Area, Description: a.Description, Projects: a.Projects, Grants: a.Grants,
		Setup: a.Setup, Teardown: a.Teardown, Body: a.Body,
	}
	if len(a.Projects) > 0 {
		area.Host = a.Host
	}
	return area
}

// published names the ref that says what the remote has of what a push or a
// pull request publishes, as far as this repository knows: for a pull request
// the branch it goes into, for a push the branch itself.
func (a action) published() string {
	if a.Kind == policy.PR {
		return "refs/remotes/" + a.Remote + "/" + a.Base
	}
	return "refs/remotes/" + a.Remote + "/" + a.Branch
}

// changes names the range of commits whose changes an action lands or
// publishes, as git reads it in Dir; "" for one that does neither.
func (a action) changes() string {
	switch a.Kind {
	case policy.Land:
		return "HEAD..." + a.Tip
	case policy.Push, policy.PR:
		return a.published() + "..." + a.Tip
	}
	return ""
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
	// An area is a proposal, which waits for the Queen in any case.
	if top.Plan == home.PlanWaits && req.Action != actArea {
		return api.Acted{}, errorf(http.StatusConflict, "%s", planWaits(top, d.ID == top.ID, "A lasting step"))
	}
	if why, err := s.reviewsMissing(top, req.Action); err != nil {
		return api.Acted{}, err
	} else if why != "" {
		return api.Acted{}, errorf(http.StatusConflict, "%s", why)
	}
	if err := s.site(d.Host).reach(ctx); err != nil {
		return api.Acted{}, err
	}
	a, err := s.planAction(drone, d, req)
	if err != nil {
		return api.Acted{}, s.site(d.Host).said(err)
	}
	title, draft, err := s.prepare(&a)
	if err != nil {
		return api.Acted{}, s.site(a.Host).said(err)
	}

	grant, ok := s.granted(drone, d, top, a)
	if ok {
		s.step(d.ID, 1)
		outcome, err, pending := s.performThen(a, s.AskWait, func(outcome string, err error, late bool) {
			defer s.step(d.ID, -1)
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
// A grant for a command line holds where the drone works, and not while
// its machine cannot be asked where that is. None holds for a session that
// has read content from outside the machine.
func (s *Server) granted(drone store.Drone, d, top home.Directive, a action) (string, bool) {
	if !policy.Allows(s.grantsFor(d, top), a.Kind, a.Command) {
		return "", false
	}
	if a.Kind == policy.Run {
		m := s.site(a.Host)
		work, err := m.workspaceOf(d)
		if err != nil {
			return "", false
		}
		dirs := []string{work}
		for _, project := range s.projectsOf(d) {
			dir, err := m.resolved(project)
			if err != nil {
				return "", false
			}
			dirs = append(dirs, dir)
		}
		if dir, err := m.resolved(a.Dir); err != nil || !within(dir, dirs) {
			return "", false
		}
	}
	return policy.Grant(a.Kind, a.Command), drone.Outside == ""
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
	a := action{Kind: req.Action, Host: d.Host, Message: strings.TrimSpace(req.Message)}
	m := s.site(d.Host)
	git := m.git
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
			rel, err := m.below(root, file)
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
		case landing.ID != d.ID && d.Branch != "" && s.tookFrom(landing, d):
			return a, errorf(http.StatusBadRequest,
				"you work in a worktree of your own: merge it yourself with `git merge %s`", landing.Branch)
		}
		a.Directive, a.Branch, a.Tree, a.Dir, a.Host = landing.ID, landing.Branch, landing.Dir, landing.From, landing.Host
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
			if strings.Contains(a.Title, "\n") {
				return a, errorf(http.StatusBadRequest, "the title of a pull request is one line: put the rest into --body TEXT")
			}
			if a.Base == "" {
				// The branch the remote has checked out, as far as this
				// repository knows.
				head, _ := git(d.Dir, "symbolic-ref", "--short", "refs/remotes/"+a.Remote+"/HEAD")
				if _, a.Base, _ = strings.Cut(head, "/"); a.Base == "" {
					a.Base = "main"
				}
			}
			if strings.Contains(a.Base, "\n") {
				return a, errorf(http.StatusBadRequest, "%q is not the name of a branch", a.Base)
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
		a.Setup, a.Teardown = strings.TrimSpace(req.Setup), strings.TrimSpace(req.Teardown)
		a.Proposer = drone.Designation
		switch {
		case a.Area == "" || home.Slug(a.Area) != a.Area:
			return a, errorf(http.StatusBadRequest, "name the area in up to five lower-case words joined by hyphens, in no more than 48 bytes")
		case slices.Contains(notAreas, a.Area):
			return a, errorf(http.StatusBadRequest, "%q names something else in a cube: choose another name", a.Area)
		}
		for _, project := range req.Projects {
			if !filepath.IsAbs(project) || !m.isDir(project) {
				return a, errorf(http.StatusBadRequest, "the project %q is not a directory", project)
			}
			a.Projects = append(a.Projects, filepath.Clean(project))
		}
		var err error
		if a.Grants, err = grants(req.Grants); err != nil {
			return a, err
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

// tookFrom reports whether the worktree of a requested directive was taken
// from the working tree its asker works in, where the asker can merge its
// branch.
func (s *Server) tookFrom(requested, asker home.Directive) bool {
	if requested.Host != asker.Host {
		return false
	}
	m := s.site(asker.Host)
	from, err := m.git(requested.From, "rev-parse", "--show-toplevel")
	if err != nil {
		return true
	}
	mine, err := m.git(asker.Dir, "rev-parse", "--show-toplevel")
	return err != nil || from == mine
}

// below returns file as a path below root, and refuses one that lies
// elsewhere.
func (m site) below(root, file string) (string, error) {
	if !filepath.IsAbs(file) {
		return "", errorf(http.StatusBadRequest, "the file %q is not an absolute path", file)
	}
	// A draft lists the files, one to a line.
	if strings.Contains(file, "\n") {
		return "", errorf(http.StatusBadRequest, "the name of the file %q holds a line break: rename it", file)
	}
	// The file may be gone, when its removal is what is committed; its
	// directory is not.
	dir, err := m.resolved(filepath.Dir(file))
	if err != nil {
		return "", err
	}
	file = filepath.Join(dir, filepath.Base(file))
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
	m := s.site(a.Host)
	switch a.Kind {
	case policy.Commit:
		title, draft, index, err := m.commitDraft(a)
		m.remove(index)
		return title, draft, err
	case policy.Land:
		return m.landDraft(a)
	case policy.Push, policy.PR:
		return m.pushDraft(a)
	case policy.Run:
		a.Seal = ""
		return "run: " + firstLine(a.Command, 70), fmt.Sprintf("Run this command line as you, in %s:\n\n    %s\n", on(a.Host, a.Dir), a.Command), nil
	case actArea:
		was, now, err := s.Home.AreaDraft(a.area())
		switch {
		case err != nil:
			return "", "", errorf(http.StatusConflict, "%v", err)
		case was == "" && a.Description == "":
			return "", "", errorf(http.StatusBadRequest, "say in one line what the area holds: --description TEXT")
		case was == now:
			return "", "", errorf(http.StatusConflict, "the area %s is as you propose it already", a.Area)
		}
		a.Seal, a.content, a.exists = seal(a.Area, was, now), now, was != ""
		// Grants and the commands for worktrees are authority, so they
		// are named apart from the file.
		gives, marked := "", ""
		if len(a.Grants) > 0 {
			gives = fmt.Sprintf("\nWith this the area's drones hold these grants: %s. What a grant covers is done for them without asking you.\n",
				strings.Join(a.Grants, ", "))
			marked = " [grants: " + strings.Join(a.Grants, ", ") + "]"
		}
		if a.Setup != "" {
			gives += fmt.Sprintf("\nWith this `%s` is run as you in each new worktree of the area's projects, without asking you.\n", a.Setup)
			marked += " [setup: " + a.Setup + "]"
		}
		if a.Teardown != "" {
			gives += fmt.Sprintf("\nWith this `%s` is run as you in each worktree of the area's projects before it is removed, without asking you.\n", a.Teardown)
			marked += " [teardown: " + a.Teardown + "]"
		}
		if !a.exists {
			return "area " + a.Area + ": " + firstLine(a.Description, 60) + marked,
				fmt.Sprintf("Create the area %s, with this area.md:\n\n%s\n%s", a.Area, indent(strings.TrimSuffix(now, "\n")), gives), nil
		}
		var parts []string
		for part, named := range map[string]bool{
			"description": a.Description != "", "projects": len(a.Projects) > 0, "grants": len(a.Grants) > 0, "rules": a.Body != "",
			"setup": a.Setup != "", "teardown": a.Teardown != "",
		} {
			if named {
				parts = append(parts, part)
			}
		}
		slices.Sort(parts)
		return "area " + a.Area + ": new " + strings.Join(parts, ", ") + marked,
			fmt.Sprintf("Change the area %s. Its area.md changes like this:\n%s\n%s", a.Area, gives, fileDiff("areas/"+a.Area+"/area.md", was, now)), nil
	}
	return "", "", fmt.Errorf("unknown action %q", a.Kind)
}

// fileDiff shows how a small file changes, as a unified diff that holds the
// whole file.
func fileDiff(path, was, now string) string {
	a := strings.Split(strings.TrimSuffix(was, "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(now, "\n"), "\n")
	// same[i][j] is how many lines a[i:] and b[j:] have in common, in order.
	same := make([][]int, len(a)+1)
	for i := range same {
		same[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n@@ -1,%d +1,%d @@\n", path, path, len(a), len(b))
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out.WriteString(" " + a[i] + "\n")
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && same[i+1][j] >= same[i][j+1]:
			out.WriteString("-" + a[i] + "\n")
			i++
		default:
			out.WriteString("+" + b[j] + "\n")
			j++
		}
	}
	return out.String()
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
func (m site) commitDraft(a *action) (title, draft, index string, err error) {
	git, gitEnv, diff := m.git, m.gitEnv, m.diff
	if what := m.underway(a.Dir); what != "" {
		return "", "", "", errorf(http.StatusConflict, "%s is under way in %s: nothing is committed there until it is over", what, a.Dir)
	}
	// A name for the index file, which git makes itself.
	tmp, err := m.do(machine.Op{Kind: machine.Temp})
	if err != nil {
		return "", "", "", err
	}
	index = tmp.Path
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
		branch, on(m.host, a.Dir), strings.Join(a.Files, "\n    "), indent(a.Message), changes)
	return title, draft, index, nil
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(text, "\n", "\n    ")
}

// landDraft computes what merging a directive's branch would change in the
// tree it was taken from.
func (m site) landDraft(a *action) (string, string, error) {
	git, diff := m.git, m.diff
	tip, err := git(a.Dir, "rev-parse", "--verify", "-q", "refs/heads/"+a.Branch)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the branch %s is gone", a.Branch)
	}
	a.Tip = tip
	if what := m.underway(a.Dir); what != "" {
		return "", "", errorf(http.StatusConflict, "%s is under way in %s: nothing lands there until it is over", what, a.Dir)
	}
	if there, err := m.exists(a.Tree); err != nil {
		return "", "", err
	} else if there {
		if left, err := m.uncommitted(a.Tree); err != nil {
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
	commits, err := m.commits(a.Dir, "HEAD.."+tip)
	if err != nil {
		return "", "", err
	}
	changes, err := diff(a.Dir, nil, "HEAD", merged)
	if err != nil {
		return "", "", err
	}
	a.Seal = seal(target, tip, changes)
	title := fmt.Sprintf("land %s on %s", a.Branch, target)
	message := ""
	if a.Message != "" {
		message = "The message of the merge commit, where git makes one:\n\n" + indent(a.Message) + "\n\n"
	}
	draft := fmt.Sprintf("Merge the branch %s into %s, in %s.\n\nIts commits:\n\n%s\n\n%sWhat changes in %s:\n\n%s\n",
		a.Branch, target, on(m.host, a.Dir), indent(commits), message, target, changes)
	return title, draft, nil
}

// pushDraft computes what a push, or a pull request, would publish.
func (m site) pushDraft(a *action) (string, string, error) {
	git, diff := m.git, m.diff
	tip, err := git(a.Dir, "rev-parse", "--verify", "-q", "refs/heads/"+a.Branch)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the branch %s is gone", a.Branch)
	}
	a.Tip = tip
	url, err := git(a.Dir, "remote", "get-url", a.Remote)
	if err != nil {
		return "", "", errorf(http.StatusConflict, "the repository of %s has no remote %q", a.Dir, a.Remote)
	}
	have := a.published()
	var commits, changes string
	if _, err := git(a.Dir, "rev-parse", "--verify", "-q", have); err == nil {
		if commits, err = m.commits(a.Dir, have+".."+tip); err != nil {
			return "", "", err
		}
		if changes, err = diff(a.Dir, nil, a.changes()); err != nil {
			return "", "", err
		}
	} else if commits, err = m.commits(a.Dir, tip, "--not", "--remotes="+a.Remote); err != nil {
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
		outcome, _, err := s.run(a.Host, a.Dir, a.Command, 0)
		return outcome, err
	}
	// One change to a repository at a time.
	s.acting.Lock()
	defer s.acting.Unlock()
	sealed := a.Seal
	m := s.site(a.Host)
	git, gitEnv, remote := m.git, m.gitEnv, m.remote
	var title, draft, index string
	var err error
	if a.Kind == policy.Commit {
		title, draft, index, err = m.commitDraft(a)
		defer m.remove(index)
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
		at, _ := git(a.Dir, "log", "--no-show-signature", "-1", "--format=%h on %D")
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
			if m.underway(a.Dir) == "a merge" {
				_, _ = git(a.Dir, "merge", "--abort")
			}
			return "", err
		}
		at, _ := git(a.Dir, "rev-parse", "--short", "HEAD")
		return fmt.Sprintf("Landed: %s is in %s, which is at %s now.", a.Branch, target, at), nil

	case policy.Push, policy.PR:
		if _, err := remote(a.Dir, "git", "push", a.Remote, a.Tip+":refs/heads/"+a.Branch); err != nil {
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
		out, err := remote(a.Dir, s.gh(), args...)
		if err != nil {
			return "", &partError{done: pushed, err: fmt.Errorf("no pull request was opened: %w", err)}
		}
		return pushed + " Pull request: " + out, nil

	case actArea:
		if a.exists {
			if err := s.Home.PutArea(a.Area, a.content, "Area "+a.Area+": changed, proposed by "+a.Proposer); err != nil {
				return "", err
			}
			s.publish("area.changed", "", "", a.Area)
			return fmt.Sprintf("The area %s is changed. `borg area %s` shows it as it is now.", a.Area, a.Area), nil
		}
		if err := s.Home.PutArea(a.Area, a.content, "Area "+a.Area+": created, proposed by "+a.Proposer); err != nil {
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

// run runs one command line in a directory of a machine, as the account the
// vinculum's link runs as there: on her own machine, as the Queen. A command
// that has not ended after limit is stopped; after RunTimeout when limit is
// zero. It returns what came of it, and whether the command ended with
// success.
func (s *Server) run(host, dir, line string, limit time.Duration) (outcome string, ok bool, err error) {
	if limit <= 0 {
		limit = s.RunTimeout
	}
	if limit <= 0 {
		limit = 30 * time.Minute
	}
	// A command that is stopped takes what it started with it.
	res, err := s.site(host).do(machine.Op{
		Kind: machine.Run, Dir: dir, Argv: []string{"sh", "-c", line},
		Merged: true, Group: true, Keep: runKeep, Timeout: limit,
	})
	if err != nil {
		return "", false, err
	}
	ended := "exit status 0"
	switch {
	case res.TimedOut:
		ended = fmt.Sprintf("no end after %s, and was stopped", limit)
	case res.Status != "":
		ended = res.Status
	}
	text := res.Out
	if res.Cut {
		text = "…\n" + text
	}
	return fmt.Sprintf("Ran `%s` in %s: %s.\n\n%s", line, on(host, dir), ended, strings.TrimRight(text, "\n")), res.Status == "", nil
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

// kept cuts what came of an action to what goes into a record: its first
// line and its end.
func kept(came string) string {
	runes := []rune(came)
	if len(runes) <= recordKeep {
		return came
	}
	head, _, _ := strings.Cut(came, "\n")
	return head + "\n\n…\n" + string(runes[len(runes)-recordKeep:])
}

// recordAction writes a lasting action a drone asked for into the
// directive's record: how it was decided, and what came of it.
func (s *Server) recordAction(directive, drone, title, how, outcome string, err error) {
	text := fmt.Sprintf("%s asked: %s. %s\n\n%s", drone, title, how, kept(outcomeText(outcome, err)))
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
