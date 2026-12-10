package vinculum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// area writes an area file into the cube's home, as the Queen would by hand.
func (c *cube) area(name, header, body string) {
	c.t.Helper()
	dir := filepath.Join(c.dir, "areas", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.t.Fatal(err)
	}
	content := "+++\n" + header + "\n+++\n" + body
	if err := os.WriteFile(filepath.Join(dir, "area.md"), []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// twoAreas gives the cube the areas alpha and beta.
func (c *cube) twoAreas() {
	c.area("alpha", `description = "The alpha service"`, "Alpha runs one migration at a time.\n")
	c.area("beta", `description = "The beta client"`, "")
}

func (c *cube) request(block, area, workspace, text string) api.Started {
	c.t.Helper()
	var started api.Started
	c.must(block, "POST", "/v1/request", api.RequestRequest{Area: area, Workspace: workspace, Name: home.Slug(text), Text: text}, &started)
	return started
}

func (c *cube) brief(block string) string {
	c.t.Helper()
	var t api.Text
	c.must(block, "GET", "/v1/brief", nil, &t)
	return t.Text
}

// prompt submits a prompt in a drone's terminal and returns what its hook
// attaches.
func (c *cube) prompt(block, text string) string {
	c.t.Helper()
	in, _ := json.Marshal(map[string]string{"prompt": text})
	return attached(c.t, c.hook(block, "prompt", string(in)))
}

// firstTurn takes a drone through its first prompt and to the end of that
// turn.
func (c *cube) firstTurn(block string) {
	c.t.Helper()
	c.prompt(block, FirstPrompt)
	c.endTurn(block)
}

// endTurn ends a drone's turn and returns what its stop hook hands over.
func (c *cube) endTurn(block string) string {
	c.t.Helper()
	out := c.hook(block, "stop", `{}`)
	if out == "" {
		return ""
	}
	var v struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Decision != "block" {
		c.t.Fatalf("stop hook printed %q", out)
	}
	return v.Reason
}

func attached(t *testing.T, out string) string {
	t.Helper()
	if out == "" {
		return ""
	}
	var v struct {
		HookSpecificOutput struct{ AdditionalContext string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("hook printed %q", out)
	}
	return v.HookSpecificOutput.AdditionalContext
}

func (c *cube) directive(id string) home.Directive {
	c.t.Helper()
	d, err := c.srv.Home.Directive(id)
	if err != nil {
		c.t.Fatal(err)
	}
	return d
}

func (c *cube) waiting(directive string) int {
	c.t.Helper()
	msgs, err := c.srv.Store.Waiting(directive)
	if err != nil {
		c.t.Fatal(err)
	}
	return len(msgs)
}

// settle lets the deliveries that were started in the background finish,
// and offers all waiting mail once more.
func (c *cube) settle() {
	c.srv.background.Wait()
	c.srv.deliverAll(context.Background())
}

// clock gives the cube a clock that moves only when the returned function
// is called.
func (c *cube) clock() (advance func(time.Duration)) {
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	c.srv.Now = func() time.Time { return time.Unix(0, now.Load()) }
	return func(d time.Duration) { now.Add(int64(d)) }
}

func TestARequestStartsADroneOfTheAreaWithItsAssignment(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("Ship the feature.")

	assignment := "Add the endpoint.\nIt must keep the old one working."
	child := c.request(top.RexBlock, "alpha", "none", assignment)
	if child.Drone != "alpha-2" || !strings.Contains(child.Text, "arrives as mail") {
		t.Fatalf("request answered %+v", child)
	}
	d := c.directive(child.Directive)
	if d.Parent != top.Directive || d.Asker != "drone-1" || d.Area != "alpha" || d.Workspace != "none" || d.Dir != c.work || d.Model != "haiku" {
		t.Errorf("the requested directive is %+v", d)
	}
	if got := c.file("directives", child.Directive, "directive.md"); !strings.Contains(got, assignment) || !strings.Contains(got, " drone-1\n") {
		t.Errorf("directive.md lacks the assignment and who gave it:\n%s", got)
	}
	// Its tab is in the session of the top directive, away from the Queen's.
	o := c.rex.started[1]
	if o.Session != "session:borg-test-"+top.Directive || o.Label != "alpha-2" || o.Env["BORG_DRONE"] != "alpha-2" {
		t.Errorf("the tab started with %+v", o)
	}

	brief := c.brief(child.RexBlock)
	for _, want := range []string{
		`of the area "alpha"`, "You answer to drone-1", "## Your assignment, from drone-1", assignment,
		"This work changes no files", "Alpha runs one migration at a time.", "- beta: The beta client",
		"borg report", "borg ask asker",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	// The asker's brief names what it requested, for a body that takes over.
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, child.Directive+", to the area alpha (alpha-2): open") ||
		!strings.Contains(brief, "borg request AREA") {
		t.Errorf("the asker's brief:\n%s", brief)
	}
}

func TestTheQueensDronePlansAndHandsTheBuildingOver(t *testing.T) {
	c := newCube(t)
	c.twoAreas()

	top := c.newDirective("Ship the feature.")
	brief := c.brief(top.RexBlock)
	for _, want := range []string{
		"- You plan and decide; the building goes to other drones. Read what the work touches, " +
			"make the decisions that need thought, and bring the Queen those that are hers. " +
			"Write the plan into the record as it forms, so that a compaction does not take it. " +
			"Then hand the implementation over: `borg request AREA --workspace W --name NAME TEXT` starts a drone in an area. " +
			"NAME is what its directive is called: up to five lower-case words joined by hyphens that say what the work is. " +
			"TEXT is all it knows, so write it as a plan to build from: what is to be so in the end, the files and what changes in each, " +
			"the decisions made and why, what is ruled out, and how it is checked. " +
			"Its report arrives as mail; go on with other work meanwhile, or end your turn and you are woken.\n",
		"- Parts that do not depend on each other each go to a drone, at once. " +
			"A part that needs planning of its own goes to a drone at your own size and effort, " +
			"with the assignment to plan it and to hand its building on.\n",
		"- Do yourself what is quicker done than written as a plan: an answer, a look, a change of a few lines. " +
			"Your harness's own subagents are part of you, with no record and no terminal the Queen can look into: " +
			"they suit a search or a second look.\n",
		"- A report is its drone's claim. Read the diff and check it against the plan before you pass it on to the Queen. " +
			"When a build falls short, tell its drone what is missing with `borg ask DESIGNATION TEXT`, and have it report again.\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief of the Queen's drone lacks %q:\n%s", want, brief)
		}
	}

	var ofAlpha api.Started
	c.must("block:queen", "POST", "/v1/new", api.NewRequest{Words: "Fix alpha.", Area: "alpha", Dir: c.work, Model: "haiku"}, &ofAlpha)
	if brief := c.brief(ofAlpha.RexBlock); !strings.Contains(brief, "starts a drone in an area, your own included. ") {
		t.Errorf("the brief of the Queen's drone in an area does not say that its own area takes a request:\n%s", brief)
	}

	// A requested drone builds what it is assigned.
	child := c.request(top.RexBlock, "alpha", "none", "Add the endpoint.")
	brief = c.brief(child.RexBlock)
	if !strings.Contains(brief, "- Work that belongs to another area goes to that area: `borg request AREA --workspace W --name NAME TEXT` starts a drone there. "+
		"NAME is what its directive is called: up to five lower-case words joined by hyphens that say what the work is. "+
		"TEXT is all it knows, so name the goal, the files, and what is already done or ruled out. "+
		"Its report arrives as mail; go on with other work meanwhile, or end your turn and you are woken.\n") ||
		strings.Contains(brief, "You plan and decide") || strings.Contains(brief, "A report is its drone's claim") {
		t.Errorf("the brief of a requested drone:\n%s", brief)
	}

	// The builder that reported takes what is missing and reports again.
	c.firstTurn(child.RexBlock)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "The endpoint is added."}, nil)
	c.endTurn(top.RexBlock)
	answer := c.ask(top.RexBlock, "alpha-3", "The endpoint lacks a test: add one and report again.")
	eventually(t, "the builder is woken for what is missing", func() bool { return len(c.rex.typed(child.RexBlock)) > 0 })
	if mail := c.prompt(child.RexBlock, WakeLine); !strings.Contains(mail, "The endpoint lacks a test: add one and report again.") {
		t.Errorf("the builder was handed %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "The test is added."}, nil)
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "report from alpha-3") || !strings.Contains(mail, "The test is added.") {
		t.Errorf("the second report reached the asker as %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Added, and reported."}, nil)
	if a := <-answer; !a.Answered || a.Answer != "Added, and reported." {
		t.Errorf("ask returned %+v", a)
	}

	// A builder that is still in a turn is told itself, and no clone of it.
	c.hook(child.RexBlock, "start", `{"session_id":"alpha-session"}`)
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	tabs := c.rex.tabs()
	answer = c.ask(top.RexBlock, "alpha-3", "The test fails on an empty list: fix it and report again.")
	eventually(t, "what is missing waits for the builder", func() bool { return c.waiting(child.Directive) == 1 })
	if c.rex.tabs() != tabs {
		t.Errorf("a clone was started for what the builder's work lacks")
	}
	if mail := c.endTurn(child.RexBlock); !strings.Contains(mail, "The test fails on an empty list: fix it and report again.") {
		t.Errorf("the builder was handed %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Fixed."}, nil)
	<-answer
}

func TestWhatARequestNeeds(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	for name, tc := range map[string]struct {
		block string
		req   api.RequestRequest
		code  int
	}{
		"no workspace":  {top.RexBlock, api.RequestRequest{Area: "alpha", Name: "x", Text: "x"}, http.StatusBadRequest},
		"bad workspace": {top.RexBlock, api.RequestRequest{Area: "alpha", Name: "x", Text: "x", Workspace: "mine"}, http.StatusBadRequest},
		"no text":       {top.RexBlock, api.RequestRequest{Area: "alpha", Name: "x", Workspace: "none"}, http.StatusBadRequest},
		"no name":       {top.RexBlock, api.RequestRequest{Area: "alpha", Text: "x", Workspace: "none"}, http.StatusBadRequest},
		"unknown area":  {top.RexBlock, api.RequestRequest{Area: "gamma", Name: "x", Text: "x", Workspace: "none"}, http.StatusNotFound},
		"no repository": {top.RexBlock, api.RequestRequest{Area: "alpha", Name: "x", Text: "x", Workspace: "worktree"}, http.StatusBadRequest},
		"relative dir":  {top.RexBlock, api.RequestRequest{Area: "alpha", Name: "x", Text: "x", Workspace: "none", Dir: "rel"}, http.StatusBadRequest},
		"the Queen":     {"block:queen", api.RequestRequest{Area: "alpha", Name: "x", Text: "x", Workspace: "none"}, http.StatusForbidden},
	} {
		if code := c.call(tc.block, "POST", "/v1/request", tc.req, nil); code != tc.code {
			t.Errorf("%s: answered %d, want %d", name, code, tc.code)
		}
	}
	if _, why := c.refused(top.RexBlock, "/v1/request", api.RequestRequest{Area: "alpha", Text: "x", Workspace: "none"}); why != "give the request a name, a few words that say what the work is: --name NAME" {
		t.Errorf("a request without a name is refused with %q", why)
	}
	for _, name := range []string{"one-two-three-four-five-six", "Fix It", strings.Repeat("long", 13)} {
		code, why := c.refused(top.RexBlock, "/v1/request", api.RequestRequest{Area: "alpha", Name: name, Text: "x", Workspace: "none"})
		if want := fmt.Sprintf("directive name %q: use up to five lower-case words joined by hyphens, in no more than 48 bytes", name); code != http.StatusBadRequest || why != want {
			t.Errorf("a request with the name %q is refused with %d %q", name, code, why)
		}
	}
	if c.rex.tabs() != 1 {
		t.Errorf("%d tabs were started", c.rex.tabs())
	}
	if all, _ := c.srv.Home.Directives(); len(all) != 1 {
		t.Errorf("refused requests left %d directives", len(all))
	}
}

func TestAnAreaChoosesWhereAndOnWhatItsDronesRun(t *testing.T) {
	c := newCube(t)
	project := t.TempDir()
	c.area("alpha", fmt.Sprintf("description = \"A\"\nprojects = [%q]\nharness = \"agy\"\nmodel = \"gemini\"", project), "")
	c.area("beta", fmt.Sprintf("description = \"B\"\nprojects = [%q]\nmodel = \"opus\"", c.work), "")
	top := c.newDirective("work")

	a := c.directive(c.request(top.RexBlock, "alpha", "none", "x").Directive)
	if a.Dir != project || a.Harness != "agy" || a.Model != "gemini" {
		t.Errorf("a drone of an area with its own project and harness: %+v", a)
	}
	if argv := c.rex.started[1].Argv; argv[3] != "agy" || !slices.Contains(argv, "gemini") {
		t.Errorf("argv %q", argv)
	}
	if _, err := os.Stat(filepath.Join(c.agy, ".agents", "hooks.json")); err != nil {
		t.Errorf("agy's hooks were not installed: %v", err)
	}
	// The asker already works in a project of beta: its drone works there.
	b := c.directive(c.request(top.RexBlock, "beta", "shared", "y").Directive)
	if b.Dir != c.work || b.Harness != "claude" || b.Model != "opus" {
		t.Errorf("a drone of an area that covers the asker's directory: %+v", b)
	}
	if brief := c.brief(c.rex.blockOf("beta-3")); !strings.Contains(brief, "You work in the tree "+c.work+", and so do others") {
		t.Errorf("the brief for a shared tree:\n%s", brief)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestAWorktreeOfItsOwn(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "init", "-q", "-b", "main")
	os.MkdirAll(filepath.Join(repo, "service"), 0o755)
	os.WriteFile(filepath.Join(repo, "service", "main.txt"), []byte("one\n"), 0o644)
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "first")

	c.work = filepath.Join(repo, "service") // the asker works in a subdirectory
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "worktree", "Change main.txt.")
	d := c.directive(child.Directive)
	tree := filepath.Join(repo, ".borg", "worktrees", d.ID)
	if d.Dir != filepath.Join(tree, "service") || d.Branch != "borg/"+d.ID {
		t.Fatalf("the directive works in %s on %s", d.Dir, d.Branch)
	}
	if got := gitIn(t, tree, "rev-parse", "--abbrev-ref", "HEAD"); got != d.Branch {
		t.Errorf("the worktree is on %s", got)
	}
	if status := gitIn(t, repo, "status", "--porcelain"); status != "" {
		t.Errorf("the worktree shows in the project's status:\n%s", status)
	}
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "a git worktree of your own, "+d.Dir+", on the branch "+d.Branch) {
		t.Errorf("the brief for a worktree:\n%s", brief)
	}

	// Work that is not committed cannot be reported: the asker merges the branch.
	os.WriteFile(filepath.Join(d.Dir, "main.txt"), []byte("two\n"), 0o644)
	if code := c.call(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil); code != http.StatusConflict {
		t.Fatalf("a report with uncommitted work answered %d", code)
	}
	gitIn(t, tree, "commit", "-q", "-am", "second")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "committed on the branch "+d.Branch) {
		t.Errorf("the report as the asker gets it:\n%s", mail)
	}

	// A second worktree does not add a second exclude line.
	c.request(top.RexBlock, "beta", "worktree", "Another change.")
	exclude, _ := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if strings.Count(string(exclude), "/.borg/") != 1 {
		t.Errorf("info/exclude:\n%s", exclude)
	}

	// A request whose drone does not start leaves no worktree and no
	// branch behind.
	c.rex.fail(&c.rex.failStart, errors.New("rex is down"))
	if code := c.call(top.RexBlock, "POST", "/v1/request", api.RequestRequest{Area: "alpha", Workspace: "worktree", Name: "lost", Text: "x"}, nil); code != http.StatusInternalServerError {
		t.Errorf("a request whose drone did not start answered %d", code)
	}
	c.rex.fail(&c.rex.failStart, nil)
	if list := gitIn(t, repo, "worktree", "list"); strings.Contains(list, "lost") {
		t.Errorf("the worktree of a request that failed is left:\n%s", list)
	}
	if branches := gitIn(t, repo, "branch", "--list", "borg/*lost"); branches != "" {
		t.Errorf("the branch of a request that failed is left: %s", branches)
	}

	// An asker that reaches the project through a symbolic link gets a
	// drone in the new worktree, in the directory that matches its own.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	c.work = filepath.Join(link, "service")
	linked := c.newDirective("linked work")
	if d := c.directive(c.request(linked.RexBlock, "alpha", "worktree", "Through a link.").Directive); d.Dir != filepath.Join(repo, ".borg", "worktrees", d.ID, "service") {
		t.Errorf("a worktree taken through a symbolic link starts its drone in %s", d.Dir)
	}
	// Taken from a worktree, the new one still lies in the repository's
	// first working tree.
	c.work = c.directive(child.Directive).Dir
	nested := c.newDirective("nested work")
	if d := c.directive(c.request(nested.RexBlock, "alpha", "worktree", "From a worktree.").Directive); d.Dir != filepath.Join(repo, ".borg", "worktrees", d.ID, "service") {
		t.Errorf("a worktree taken from a worktree starts its drone in %s", d.Dir)
	}

	// An asker in a directory that holds nothing committed gets a drone
	// at the root of the new worktree.
	c.work = filepath.Join(repo, "scratch")
	os.MkdirAll(c.work, 0o755)
	other := c.newDirective("other work")
	if d := c.directive(c.request(other.RexBlock, "alpha", "worktree", "From scratch.").Directive); d.Dir != filepath.Join(repo, ".borg", "worktrees", d.ID) {
		t.Errorf("a worktree taken from an untracked directory starts its drone in %s", d.Dir)
	}
}

func TestBudgets(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")

	second := c.request(top.RexBlock, "alpha", "none", "second level")
	third := c.request(second.RexBlock, "beta", "none", "third level")

	// Bodies: the Queen sets the ceiling of a directive of her own.
	var text api.Text
	if code := c.call("", "POST", "/v1/budget", api.BudgetRequest{Directive: second.Directive, Bodies: 9}, nil); code != http.StatusBadRequest {
		t.Errorf("a budget on a requested directive answered %d", code)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Bodies: 9}, nil); code != http.StatusForbidden {
		t.Errorf("a drone's budget answered %d", code)
	}
	c.must("", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Bodies: 3}, &text)
	if text.Text != top.Directive+": requests 5 deep, 3 drones at once, sizes up to l, efforts up to high" {
		t.Errorf("budget answered %q", text.Text)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/request", api.RequestRequest{Area: "beta", Workspace: "none", Name: "one-too-many", Text: "one too many"}, nil); code != http.StatusConflict {
		t.Errorf("a fourth body answered %d", code)
	}
	// A drone that has reported is no longer at work.
	c.must(third.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)
	fourth := c.request(top.RexBlock, "beta", "none", "now there is room")
	if fourth.Drone != "beta-4" {
		t.Errorf("after a report the request started %s", fourth.Drone)
	}
	// Another directive of the Queen's has a budget of its own.
	other := c.newDirective("other work")
	c.request(other.RexBlock, "alpha", "none", "x")

	c.must("", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Depth: 4}, &text)
	if text.Text != top.Directive+": requests 4 deep, 3 drones at once, sizes up to l, efforts up to high" {
		t.Errorf("budget answered %q", text.Text)
	}

	// By default the budget allows the Queen's directive and four requests,
	// each from the one before.
	deep := c.newDirective("deep work")
	c.must("", "POST", "/v1/budget", api.BudgetRequest{Directive: deep.Directive}, &text)
	if text.Text != deep.Directive+": requests 5 deep, 20 drones at once, sizes up to l, efforts up to high" {
		t.Errorf("the default budget is %q", text.Text)
	}
	block := deep.RexBlock
	for _, level := range []string{"second", "third", "fourth", "fifth"} {
		block = c.request(block, "alpha", "none", level+" level down").RexBlock
	}
	if code := c.call(block, "POST", "/v1/request", api.RequestRequest{Area: "alpha", Workspace: "none", Name: "sixth-level", Text: "sixth level"}, nil); code != http.StatusConflict {
		t.Errorf("a request at depth 6 answered %d", code)
	}
}

func TestTheCubeSetsTheDefaultBudget(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	os.WriteFile(filepath.Join(c.dir, "cube.toml"), []byte("name = \"test\"\n\n[budget]\ndepth = 1\n"), 0o644)
	top := c.newDirective("work")
	if code := c.call(top.RexBlock, "POST", "/v1/request", api.RequestRequest{Area: "alpha", Workspace: "none", Name: "x", Text: "x"}, nil); code != http.StatusConflict {
		t.Errorf("a request under a cube budget of depth 1 answered %d", code)
	}
}

func TestAReportReachesABusyAskerAtTheEndOfItsTurn(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)

	var text api.Text
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "It is done: 3 tests pass."}, &text)
	if !strings.Contains(text.Text, "Reported to drone-1") {
		t.Errorf("report answered %q", text.Text)
	}
	if d := c.directive(child.Directive); d.State != home.StateDelivered {
		t.Errorf("the reported directive is %s", d.State)
	}
	if record := c.file("directives", child.Directive, "record.md"); !strings.Contains(record, "alpha-2, report") {
		t.Errorf("the record lacks the report:\n%s", record)
	}
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 {
		t.Fatalf("a working drone was typed to: %q", typed)
	}

	mail := c.endTurn(top.RexBlock)
	for _, want := range []string{"Mail from the collective", "report from alpha-2 on the directive " + child.Directive, "It is done: 3 tests pass."} {
		if !strings.Contains(mail, want) {
			t.Errorf("the stop hook's hand over lacks %q:\n%s", want, mail)
		}
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.Activity == store.ActivityIdle {
		t.Error("a drone that was handed mail is idle")
	}
	// The next end of turn has nothing to hand over.
	if again := c.endTurn(top.RexBlock); again != "" || c.waiting(top.Directive) != 0 {
		t.Errorf("the mail was handed over twice: %q", again)
	}
}

func TestAReportWakesAnAskerAtRest(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	c.firstTurn(top.RexBlock)
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "All done."}, nil)

	eventually(t, "the asker is woken", func() bool { return len(c.rex.typed(top.RexBlock)) == 1 })
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 1 || typed[0] != WakeLine {
		t.Fatalf("typed into the asker's terminal: %q", typed)
	}

	// The prompt hook attaches the mail to the wake line, which is not
	// the Queen speaking.
	mail := c.prompt(top.RexBlock, WakeLine)
	if !strings.Contains(mail, "All done.") {
		t.Errorf("the prompt hook attached %q", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); strings.Contains(words, "Mail from the collective") {
		t.Errorf("the wake line was recorded as the Queen's words:\n%s", words)
	}
	// A wake that finds nothing says so.
	if again := c.prompt(top.RexBlock, WakeLine); !strings.Contains(again, "No mail is waiting") {
		t.Errorf("a second wake attached %q", again)
	}
}

func TestADroneWhoseTurnEndsWithTheMailIsNotWoken(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	c.prompt(top.RexBlock, FirstPrompt)
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "All done."}, nil)
	c.settle()

	// The turn ends, and takes the mail, while the vinculum looks at the
	// drone's terminal.
	c.rex.mu.Lock()
	c.rex.asked = func() {
		if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "All done.") {
			t.Errorf("the stop hook handed over %q", mail)
		}
		c.rex.setState(top.RexBlock, rex.StatusDone)
	}
	c.rex.mu.Unlock()
	c.srv.deliverAll(context.Background())
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 {
		t.Errorf("a drone that has its mail was typed to: %q", typed)
	}
}

func TestNothingIsTypedWhereTheQueenIs(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	alpha := c.request(top.RexBlock, "alpha", "none", "do it")
	beta := c.request(top.RexBlock, "beta", "none", "do it too")

	c.must("", "POST", "/v1/presence", api.PresenceRequest{Block: top.RexBlock}, nil)
	c.must(alpha.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Alpha is done."}, nil)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 || c.waiting(top.Directive) != 1 {
		t.Fatalf("with the Queen in the terminal: typed %q, %d waiting", typed, c.waiting(top.Directive))
	}

	// What she types there carries the mail along, and is still her words.
	mail := c.prompt(top.RexBlock, "How far are we?")
	if !strings.Contains(mail, "Alpha is done.") {
		t.Errorf("her prompt carried %q", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, "How far are we?") {
		t.Errorf("her words are not recorded:\n%s", words)
	}

	// Mail that arrives while she is there is delivered when she leaves.
	c.endTurn(top.RexBlock)
	c.must(beta.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Beta is done."}, nil)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 {
		t.Fatalf("typed while she is there: %q", typed)
	}
	c.must("", "POST", "/v1/presence", api.PresenceRequest{Block: ""}, nil)
	eventually(t, "the drone is woken once she left", func() bool { return len(c.rex.typed(top.RexBlock)) == 1 })

	if code := c.call(top.RexBlock, "POST", "/v1/presence", api.PresenceRequest{}, nil); code != http.StatusForbidden {
		t.Errorf("a drone's presence report answered %d", code)
	}
}

func TestPresenceExpires(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	advance := c.clock()
	top := c.newDirective("work")
	c.firstTurn(top.RexBlock)
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.must("", "POST", "/v1/presence", api.PresenceRequest{Block: top.RexBlock}, nil)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)
	advance(c.srv.PresenceFor - time.Second)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 {
		t.Fatalf("typed while she is there: %q", typed)
	}
	advance(2 * time.Second)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 1 {
		t.Errorf("after her presence expired: typed %q", typed)
	}
}

func TestAWakeIsRetriedAndThenReportedAsStuck(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	advance := c.clock()
	c.srv.WakeRetry = time.Minute
	top := c.newDirective("work")
	c.firstTurn(top.RexBlock)
	alpha := c.request(top.RexBlock, "alpha", "none", "do it")
	beta := c.request(top.RexBlock, "beta", "none", "do it too")
	events, cancel := c.srv.bus.subscribe()
	defer cancel()
	stuck := func() int {
		n := 0
		for len(events) > 0 {
			if e := <-events; e.Kind == "mail.stuck" && e.Drone == "drone-1" {
				n++
			}
		}
		return n
	}
	c.must(alpha.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "alpha is done"}, nil)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 1 {
		t.Fatalf("the wake line was typed %d times at once, want 1", len(typed))
	}
	// A wake gets its time before the next one.
	advance(30 * time.Second)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 1 {
		t.Fatalf("the wake line was typed again after half the time")
	}
	for range 6 {
		advance(time.Minute)
		c.settle()
	}
	if typed := c.rex.typed(top.RexBlock); len(typed) != 3 {
		t.Errorf("the wake line was typed %d times, want 3", len(typed))
	}
	if n := stuck(); n != 1 {
		t.Errorf("mail.stuck was published %d times", n)
	}
	if items := c.items(); len(items) != 1 || items[0].Kind != store.ItemStuck || items[0].Drone != "drone-1" {
		t.Errorf("stuck mail gives the inbox %+v", items)
	}

	// New mail is typed for again, and reported again when that fails too.
	c.must(beta.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "beta is done"}, nil)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 4 {
		t.Errorf("after new mail the wake line was typed %d times, want 4", len(typed))
	}
	for range 6 {
		advance(time.Minute)
		c.settle()
	}
	if typed := c.rex.typed(top.RexBlock); len(typed) != 6 {
		t.Errorf("the wake line was typed %d times, want 6", len(typed))
	}
	if n := stuck(); n != 1 {
		t.Errorf("mail.stuck was published %d more times, want 1", n)
	}
	if items := c.items(); len(items) != 1 {
		t.Errorf("mail that is stuck twice gives the inbox %+v", items)
	}
	// What the drone is handed in the end is all of it.
	if mail := c.prompt(top.RexBlock, WakeLine); !strings.Contains(mail, "alpha is done") || !strings.Contains(mail, "beta is done") {
		t.Errorf("the prompt hook attached %q", mail)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("after the mail was handed over the inbox holds %+v", items)
	}
}

func TestAWakeThatCannotBeTypedIsReportedAsStuck(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	advance := c.clock()
	c.srv.WakeRetry = time.Minute
	top := c.newDirective("work")
	c.firstTurn(top.RexBlock)
	alpha := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.fail(&c.rex.failPaste, errors.New("rex: the server does not answer"))
	c.must(alpha.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "alpha is done"}, nil)
	c.settle()
	for range 6 {
		advance(time.Minute)
		c.settle()
	}
	items := c.items()
	if len(items) != 1 || items[0].Kind != store.ItemStuck || items[0].Drone != "drone-1" ||
		!strings.Contains(items[0].Body, "The wake line was to be typed into the terminal of drone-1 3 times, and its mail was not taken. "+
			"The last time it could not be typed: rex: the server does not answer. ") {
		t.Fatalf("a wake that cannot be typed gives the inbox %+v", items)
	}
	// Once it can be typed, the mail is handed over.
	c.rex.fail(&c.rex.failPaste, nil)
	if mail := c.prompt(top.RexBlock, WakeLine); !strings.Contains(mail, "alpha is done") {
		t.Errorf("the prompt hook attached %q", mail)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("after the mail was handed over the inbox holds %+v", items)
	}
}

func TestADroneThatIsStartingIsNotWoken(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	advance := c.clock()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	// The top drone's harness is up and at its prompt, before its first prompt was submitted.
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done early"}, nil)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 0 {
		t.Fatalf("a drone that has not had its first prompt was typed to: %q", typed)
	}
	// A body whose first prompt never comes is typed to after all: the
	// wake line tells it to fetch its mail.
	advance(startGrace)
	c.settle()
	if typed := c.rex.typed(top.RexBlock); len(typed) != 1 {
		t.Fatalf("after its time to start, the drone was typed to %d times", len(typed))
	}
	if mail := c.prompt(top.RexBlock, FirstPrompt); !strings.Contains(mail, "done early") {
		t.Errorf("the first prompt carried %q", mail)
	}
}

func TestFetchingMail(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Fetched."}, nil)

	var text api.Text
	c.must(top.RexBlock, "POST", "/v1/mail", nil, &text)
	if !strings.Contains(text.Text, "Fetched.") {
		t.Errorf("mail printed %q", text.Text)
	}
	c.must(top.RexBlock, "POST", "/v1/mail", nil, &text)
	if !strings.Contains(text.Text, "No mail is waiting") {
		t.Errorf("a second fetch printed %q", text.Text)
	}
	if code := c.call("", "POST", "/v1/mail", nil, nil); code != http.StatusForbidden {
		t.Errorf("the Queen's mail answered %d", code)
	}
}

func TestTheTopDronesReportIsRecorded(t *testing.T) {
	c := newCube(t)
	top := c.newDirective("work")
	var text api.Text
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped."}, &text)
	if !strings.Contains(text.Text, "She reads this terminal too") {
		t.Errorf("report answered %q", text.Text)
	}
	if d := c.directive(top.Directive); d.State != home.StateDelivered {
		t.Errorf("the directive is %s", d.State)
	}
	// What the Queen says next opens it again.
	c.prompt(top.RexBlock, "One more thing.")
	if d := c.directive(top.Directive); d.State != home.StateOpen {
		t.Errorf("after her next words the directive is %s", d.State)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: " "}, nil); code != http.StatusBadRequest {
		t.Errorf("an empty report answered %d", code)
	}
}

func TestTheQueensWordsToADroneReachItsAsker(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)

	c.prompt(child.RexBlock, "Use the staging database.")
	if words := c.file("directives", child.Directive, "directive.md"); !strings.Contains(words, "Queen to alpha-2") {
		t.Errorf("her words are not on the requested directive:\n%s", words)
	}
	mail := c.endTurn(top.RexBlock)
	if !strings.Contains(mail, "the Queen said to alpha-2, on the directive "+child.Directive) || !strings.Contains(mail, "Use the staging database.") {
		t.Errorf("the asker was told %q", mail)
	}
}

func TestMailFollowsTheDirectiveToAFreshBody(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)

	var next api.Started
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, &next)
	c.rex.setState(next.RexBlock, rex.StatusWorking)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "For whoever holds it."}, nil)

	// The drone that handed over is done with the directive's mail.
	if mail := c.endTurn(top.RexBlock); mail != "" {
		t.Fatalf("the drone that handed over was handed %q", mail)
	}
	if mail := c.prompt(next.RexBlock, FirstPrompt); !strings.Contains(mail, "For whoever holds it.") {
		t.Errorf("the fresh body's first prompt carried %q", mail)
	}
	if next.Drone != "drone-3" {
		t.Errorf("the fresh body is %s", next.Drone)
	}
}

// ask runs `borg ask` in the background and returns where its answer arrives.
func (c *cube) ask(block, target, text string) <-chan api.Asked {
	out := make(chan api.Asked, 1)
	go func() {
		var a api.Asked
		c.call(block, "POST", "/v1/ask", api.AskRequest{Target: target, Text: text}, &a)
		out <- a
	}()
	return out
}

func TestADroneAsksItsAsker(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	c.firstTurn(top.RexBlock)
	child := c.request(top.RexBlock, "alpha", "none", "do it")

	answer := c.ask(child.RexBlock, "asker", "Which database?")
	eventually(t, "the asker is woken", func() bool { return len(c.rex.typed(top.RexBlock)) == 1 })
	mail := c.prompt(top.RexBlock, WakeLine)
	if !strings.Contains(mail, "question 1 from alpha-2") || !strings.Contains(mail, "Which database?") || !strings.Contains(mail, "borg reply --to 1 TEXT") {
		t.Fatalf("the asker got %q", mail)
	}
	if code := c.call(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Question: 1, Text: "mine"}, nil); code != http.StatusForbidden {
		t.Errorf("answering one's own question answered %d", code)
	}
	var text api.Text
	c.must(top.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "The staging one."}, &text)
	if text.Text != "Answered question 1." {
		t.Errorf("reply answered %q", text.Text)
	}

	select {
	case a := <-answer:
		if !a.Answered || a.By != "drone-1" || a.Answer != "The staging one." {
			t.Errorf("ask returned %+v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ask did not return with the answer")
	}
	// The answer went to the waiting command, not into the mail as well.
	if c.waiting(child.Directive) != 0 {
		t.Error("the answer also waits as mail")
	}
	if code := c.call(top.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Question: 1, Text: "again"}, nil); code != http.StatusConflict {
		t.Errorf("a second answer answered %d", code)
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.Activity == store.ActivityRetiring {
		t.Error("a drone that answered a question in its mail is retiring")
	}
}

func TestALateAnswerArrivesAsMail(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.srv.AskWait = 30 * time.Millisecond
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(child.RexBlock, rex.StatusWorking)

	if a := <-c.ask(child.RexBlock, "asker", "Which database?"); a.Answered || a.Question == 0 {
		t.Fatalf("ask returned %+v", a)
	}
	if mail := c.prompt(top.RexBlock, WakeLine); !strings.Contains(mail, "Which database?") {
		t.Fatalf("the asker got %q", mail)
	}
	c.must(top.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Question: 1, Text: "The staging one."}, nil)
	mail := c.endTurn(child.RexBlock)
	if !strings.Contains(mail, "answer from drone-1 to your question 1") || !strings.Contains(mail, "The staging one.") {
		t.Errorf("the late answer arrived as %q", mail)
	}
}

func TestWhoCanBeAsked(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	for name, tc := range map[string]struct {
		block  string
		target string
		code   int
	}{
		"nobody":          {top.RexBlock, "", http.StatusBadRequest},
		"an unknown name": {top.RexBlock, "gamma", http.StatusNotFound},
		"oneself":         {top.RexBlock, "drone-1", http.StatusBadRequest},
		"from the Queen":  {"", "alpha-2", http.StatusForbidden},
	} {
		if code := c.call(tc.block, "POST", "/v1/ask", api.AskRequest{Target: tc.target, Text: "x"}, nil); code != tc.code {
			t.Errorf("%s: answered %d, want %d", name, code, tc.code)
		}
	}
	if code := c.call(child.RexBlock, "POST", "/v1/ask", api.AskRequest{Target: "asker"}, nil); code != http.StatusBadRequest {
		t.Errorf("an empty question answered %d", code)
	}
}

func TestAQuestionToAnAreaGetsABodyOfItsOwn(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")

	answer := c.ask(top.RexBlock, "alpha", "Is the migration reversible?")
	eventually(t, "a body is started for the question", func() bool { return c.rex.tabs() == 2 })
	eventually(t, "the body is known by its block", func() bool { return c.rex.blockOf("alpha-2") != "" })
	body := c.rex.blockOf("alpha-2")
	brief := c.brief(body)
	for _, want := range []string{
		"started to answer one question from drone-1", "A drone is one of those sessions",
		"Is the migration reversible?", "Alpha runs one migration at a time.", "borg reply TEXT", "Change no files",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the body's brief lacks %q:\n%s", want, brief)
		}
	}
	// It does one thing.
	for path, req := range map[string]any{
		"/v1/note":     api.NoteRequest{Text: "x"},
		"/v1/report":   api.ReportRequest{Text: "x"},
		"/v1/request":  api.RequestRequest{Area: "beta", Workspace: "none", Text: "x"},
		"/v1/ask":      api.AskRequest{Target: "beta", Text: "x"},
		"/v1/handover": api.HandoverRequest{},
	} {
		if code := c.call(body, "POST", path, req, nil); code != http.StatusBadRequest {
			t.Errorf("%s from a body that answers a question answered %d", path, code)
		}
	}

	var text api.Text
	c.must(body, "POST", "/v1/reply", api.ReplyRequest{Text: "Yes, with a down step."}, &text)
	if !strings.Contains(text.Text, "this terminal closes") {
		t.Errorf("reply answered %q", text.Text)
	}
	if a := <-answer; !a.Answered || a.By != "alpha-2" || a.Answer != "Yes, with a down step." {
		t.Errorf("ask returned %+v", a)
	}
	c.endTurn(body)
	eventually(t, "the body's tab closes", func() bool { return c.rex.isClosed(body) })
	if c.rex.isClosed(top.RexBlock) {
		t.Error("the asking drone's tab closed")
	}
}

func TestABodyThatDoesNotAnswerIsAnsweredFor(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	answer := c.ask(top.RexBlock, "alpha", "Anyone there?")
	eventually(t, "the body is known by its block", func() bool { return c.rex.blockOf("alpha-2") != "" })
	body := c.rex.blockOf("alpha-2")

	if reminder := c.endTurn(body); !strings.Contains(reminder, "You have not answered question 1") {
		t.Fatalf("the first end of turn handed over %q", reminder)
	}
	if again := c.endTurn(body); again != "" {
		t.Fatalf("the second end of turn handed over %q", again)
	}
	if a := <-answer; !a.Answered || !strings.Contains(a.Answer, "No answer: alpha-2 ended its turn without an answer") {
		t.Errorf("ask returned %+v", a)
	}
	eventually(t, "the body's tab closes", func() bool { return c.rex.isClosed(body) })
}

func TestABodyWhoseTabIsClosedIsAnsweredFor(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	answer := c.ask(top.RexBlock, "alpha", "Anyone there?")
	eventually(t, "the body is known by its block", func() bool { return c.rex.blockOf("alpha-2") != "" })
	c.rex.Close(context.Background(), "", c.rex.blockOf("alpha-2"))
	if err := c.srv.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a := <-answer; !a.Answered || !strings.Contains(a.Answer, "its terminal is gone") {
		t.Errorf("ask returned %+v", a)
	}
}

func TestAWorkingDroneIsAskedThroughAClone(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	// A drone that has not had its first prompt has nothing to clone.
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	c.srv.AskWait = 20 * time.Millisecond
	if a := <-c.ask(top.RexBlock, "alpha-2", "Too early?"); a.Answered || c.rex.tabs() != 2 {
		t.Fatalf("a question to a drone that is starting: %+v, %d tabs", a, c.rex.tabs())
	}
	c.srv.AskWait = 5 * time.Second
	c.hook(child.RexBlock, "start", `{"session_id":"alpha-session"}`)
	if mail := c.prompt(child.RexBlock, FirstPrompt); !strings.Contains(mail, "Too early?") {
		t.Fatalf("the first prompt carried %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Not yet."}, nil)
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "Not yet.") {
		t.Fatalf("the late answer arrived as %q", mail)
	}
	c.rex.setState(top.RexBlock, rex.StatusDone)

	answer := c.ask(top.RexBlock, "alpha-2", "How far are you?")
	eventually(t, "a clone is started", func() bool { return c.rex.blockOf("alpha-3") != "" })
	clone := c.rex.blockOf("alpha-3")
	argv := strings.Join(c.rex.started[2].Argv, " ")
	if !strings.Contains(argv, "--resume alpha-session --fork-session") || c.rex.started[2].Dir != c.work {
		t.Errorf("the clone started with %s in %s", argv, c.rex.started[2].Dir)
	}
	if brief := c.brief(clone); !strings.Contains(brief, "You are a clone of alpha-2") || !strings.Contains(brief, "How far are you?") {
		t.Errorf("the clone's brief:\n%s", brief)
	}
	// The drone itself is left alone.
	if mail := c.endTurn(child.RexBlock); mail != "" {
		t.Errorf("the working drone was handed %q", mail)
	}
	c.must(clone, "POST", "/v1/reply", api.ReplyRequest{Text: "Half way."}, nil)
	if a := <-answer; !a.Answered || a.By != "alpha-3" || a.Answer != "Half way." {
		t.Errorf("ask returned %+v", a)
	}

	// With no room for a clone in the budget, the drone gets the question
	// itself at the end of its turn.
	c.must("", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Bodies: 2}, nil)
	c.endTurn(clone)
	eventually(t, "the clone's tab closes", func() bool { return c.rex.isClosed(clone) })
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	second := c.ask(top.RexBlock, "alpha-2", "And now?")
	var mail string
	eventually(t, "the question waits for the drone", func() bool { return c.waiting(child.Directive) == 1 })
	if mail = c.endTurn(child.RexBlock); !strings.Contains(mail, "And now?") {
		t.Fatalf("the drone was handed %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Done."}, nil)
	if a := <-second; !a.Answered || a.By != "alpha-2" {
		t.Errorf("ask returned %+v", a)
	}
	if c.rex.tabs() != 3 {
		t.Errorf("%d tabs were started", c.rex.tabs())
	}
}

func TestTheListingShowsTheTree(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	first := c.newDirective("first")
	second := c.newDirective("second")
	child := c.request(first.RexBlock, "alpha", "none", "under the first")
	grandchild := c.request(child.RexBlock, "beta", "none", "under the child")
	c.rex.setState(first.RexBlock, rex.StatusWorking)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)

	var l api.Listing
	c.must("", "GET", "/v1/ls", nil, &l)
	var got []string
	for _, d := range l.Directives {
		got = append(got, fmt.Sprintf("%s %d %s %d", d.ID, d.Depth, d.State, d.Waiting))
	}
	want := []string{
		first.Directive + " 1 open 1",
		child.Directive + " 2 delivered 0",
		grandchild.Directive + " 3 open 0",
		second.Directive + " 1 open 0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("listing:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(l.Areas) != 2 || l.Areas[0].Name != "alpha" || l.Areas[0].Description != "The alpha service" {
		t.Errorf("areas: %+v", l.Areas)
	}
	if d := l.Directives[1]; d.Parent != first.Directive || d.Area != "alpha" || d.Workspace != "none" || len(d.Drones) != 1 {
		t.Errorf("the requested directive is listed as %+v", d)
	}
}

func TestAreas(t *testing.T) {
	c := newCube(t)
	var text api.Text
	c.must("", "POST", "/v1/area", api.AreaRequest{}, &text)
	if !strings.Contains(text.Text, "no areas") {
		t.Errorf("without areas: %q", text.Text)
	}
	top := c.newDirective("work")
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "borg request") || strings.Contains(brief, "## Areas") {
		t.Errorf("the brief of a cube without areas speaks of them:\n%s", brief)
	}

	c.area("alpha", "description = \"The alpha service\"\nprojects = [\"/src/alpha\"]", "Alpha runs one migration at a time.\n")
	c.area("broken", "description = ", "")
	c.must(top.RexBlock, "POST", "/v1/area", api.AreaRequest{}, &text)
	if !strings.Contains(text.Text, "- alpha: The alpha service") || !strings.Contains(text.Text, "- broken: unreadable") {
		t.Errorf("the areas: %q", text.Text)
	}
	c.must(top.RexBlock, "POST", "/v1/area", api.AreaRequest{Name: "alpha"}, &text)
	for _, want := range []string{"# Area alpha", "The alpha service", "Projects: /src/alpha", "Alpha runs one migration at a time."} {
		if !strings.Contains(text.Text, want) {
			t.Errorf("the area lacks %q:\n%s", want, text.Text)
		}
	}
	for _, name := range []string{"gamma", "../directives"} {
		if code := c.call("", "POST", "/v1/area", api.AreaRequest{Name: name}, nil); code != http.StatusNotFound {
			t.Errorf("area %q answered %d", name, code)
		}
	}

	// A drone the Queen starts for an area carries the area's name.
	var started api.Started
	c.must("", "POST", "/v1/new", api.NewRequest{Words: "more work", Dir: c.work, Area: "alpha"}, &started)
	if started.Drone != "alpha-2" || !strings.Contains(c.brief(started.RexBlock), "Alpha runs one migration at a time.") {
		t.Errorf("a directive for an area started %+v", started)
	}
	if code := c.call("", "POST", "/v1/new", api.NewRequest{Words: "x", Dir: c.work, Area: "gamma"}, nil); code != http.StatusNotFound {
		t.Errorf("a directive for an unknown area answered %d", code)
	}
}

func TestASessionWithoutTabsIsEnded(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	ctx := context.Background()
	c.rex.EnsureSession(ctx, "borg-test-of-another-kind", "")
	c.rex.EnsureSession(ctx, "borg-testing-2026-01-01-x", "")
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	other := c.newDirective("other work")
	c.request(other.RexBlock, "beta", "none", "do it too")
	answer := c.ask(top.RexBlock, "beta", "A question?")
	eventually(t, "a body is started for the question", func() bool { return c.rex.blockOf("beta-5") != "" })
	session := "session:borg-test-" + top.Directive
	if in := c.rex.started[4].Session; in != session {
		t.Errorf("the body for a question opened in %s", in)
	}
	// The shell tab the session came with is closed.
	if blocks, _ := c.rex.Blocks(ctx, session); len(blocks) != 2 || !c.rex.isClosed("shell:borg-test-"+top.Directive) {
		t.Errorf("the drone session holds %q", blocks)
	}
	// The session the Queen's drones open in keeps its shell.
	if c.rex.isClosed("shell:borg-test") {
		t.Error("the shell tab of the cube's own session was closed")
	}

	drop := func() {
		t.Helper()
		if err := c.srv.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if err := c.srv.dropEmptySessions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	drop()
	if len(c.rex.killed) != 0 {
		t.Fatalf("sessions with drones were ended: %q", c.rex.killed)
	}
	// One of the session's two drones is gone, then both, with a tab of
	// the Queen's own left.
	c.rex.Close(ctx, "", child.RexBlock)
	drop()
	c.rex.open("block:hers", session)
	c.rex.Close(ctx, "", c.rex.blockOf("beta-5"))
	drop()
	<-answer
	if len(c.rex.killed) != 0 {
		t.Fatalf("a session with a tab left was ended: %q", c.rex.killed)
	}
	c.rex.Close(ctx, "", "block:hers")
	drop()
	if want := []string{session}; !slices.Equal(c.rex.killed, want) {
		t.Errorf("ended %q, want %q", c.rex.killed, want)
	}
	// The next request opens the session again.
	again := c.request(top.RexBlock, "alpha", "none", "once more")
	if blocks, _ := c.rex.Blocks(ctx, session); len(blocks) != 1 || again.Drone == "" {
		t.Errorf("after another request the session holds %q", blocks)
	}
}

func TestABodyThatDoesNotStartLeavesItsQuestionOpen(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.hook(child.RexBlock, "start", `{"session_id":"alpha-session"}`)
	c.prompt(child.RexBlock, FirstPrompt)
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	c.rex.setState(top.RexBlock, rex.StatusWorking)

	// No clone starts: the working drone gets the question itself, and
	// its answer is the one that counts.
	c.rex.fail(&c.rex.failStart, errors.New("rex is down"))
	answer := c.ask(top.RexBlock, "alpha-2", "How far are you?")
	eventually(t, "the question waits for the drone", func() bool { return c.waiting(child.Directive) == 1 })
	c.rex.fail(&c.rex.failStart, nil)
	if mail := c.endTurn(child.RexBlock); !strings.Contains(mail, "How far are you?") {
		t.Fatalf("the drone was handed %q", mail)
	}
	c.must(child.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Half way."}, nil)
	if a := <-answer; !a.Answered || a.By != "alpha-2" || a.Answer != "Half way." {
		t.Errorf("ask returned %+v", a)
	}

	// No body starts for a question to an area: the asker is told so,
	// and gets no answer on top.
	c.rex.fail(&c.rex.failStart, errors.New("rex is down"))
	if code := c.call(top.RexBlock, "POST", "/v1/ask", api.AskRequest{Target: "beta", Text: "Anyone?"}, nil); code != http.StatusInternalServerError {
		t.Errorf("a question whose body did not start answered %d", code)
	}
	c.settle()
	if n := c.waiting(top.Directive); n != 0 {
		t.Errorf("%d messages wait for the asker", n)
	}
}

func TestAnOpenQuestionGoesToTheBodyThatTakesOver(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.srv.AskWait = 20 * time.Millisecond
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	if a := <-c.ask(child.RexBlock, "asker", "Which database?"); a.Answered {
		t.Fatalf("ask returned %+v", a)
	}
	// The top drone is handed the question, and hands over without answering.
	if mail := c.prompt(top.RexBlock, FirstPrompt); !strings.Contains(mail, "Which database?") {
		t.Fatalf("the first prompt carried %q", mail)
	}
	var next api.Started
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, &next)
	brief := c.brief(next.RexBlock)
	if !strings.Contains(brief, "question 1 from alpha-2") || !strings.Contains(brief, "Which database?") || !strings.Contains(brief, "borg reply --to 1 TEXT") {
		t.Fatalf("the brief of the body that takes over lacks the open question:\n%s", brief)
	}
	c.must(next.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Question: 1, Text: "The staging one."}, nil)
	if brief := c.brief(next.RexBlock); strings.Contains(brief, "Which database?") {
		t.Errorf("an answered question is still in the brief:\n%s", brief)
	}
	if mail := c.endTurn(child.RexBlock); !strings.Contains(mail, "The staging one.") {
		t.Errorf("the answer arrived as %q", mail)
	}
}

func TestAWorkingAskerIsAskedThroughAClone(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	c.hook(top.RexBlock, "start", `{"session_id":"top-session"}`)
	c.prompt(top.RexBlock, FirstPrompt)
	c.tool(top.RexBlock, "curl https://example.com/notes")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	c.rex.setState(top.RexBlock, rex.StatusWorking)

	answer := c.ask(child.RexBlock, "asker", "Which database?")
	eventually(t, "a clone of the asker is started", func() bool { return c.rex.blockOf("drone-3") != "" })
	// A clone has read what the session it starts from has read.
	if drone, _ := c.srv.Store.Drone("drone-3"); !strings.Contains(drone.Outside, "example.com") {
		t.Errorf("the clone of a marked session is marked with %q", drone.Outside)
	}
	clone := c.rex.started[2]
	if argv := strings.Join(clone.Argv, " "); !strings.Contains(argv, "--resume top-session --fork-session") || clone.Session != "session:borg-test-"+top.Directive {
		t.Errorf("the clone started with %s in %s", argv, clone.Session)
	}
	c.must(c.rex.blockOf("drone-3"), "POST", "/v1/reply", api.ReplyRequest{Text: "The staging one."}, nil)
	if a := <-answer; !a.Answered || a.By != "drone-3" {
		t.Errorf("ask returned %+v", a)
	}
	if mail := c.endTurn(top.RexBlock); mail != "" {
		t.Errorf("the working asker was handed %q", mail)
	}
}

func TestADroneThatHandedOverLeavesRoomInTheBudget(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	c.must("", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Bodies: 3}, nil)
	c.request(top.RexBlock, "alpha", "none", "first")
	var next api.Started
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, &next)
	// The fresh body and alpha's drone are at work; the one that handed
	// over is not.
	if third := c.request(next.RexBlock, "beta", "none", "second"); third.Drone == "" {
		t.Error("the request was refused")
	}
	if code := c.call(next.RexBlock, "POST", "/v1/request", api.RequestRequest{Area: "beta", Workspace: "none", Name: "third", Text: "third"}, nil); code != http.StatusConflict {
		t.Errorf("a fourth body answered %d", code)
	}
}

func TestTheTerminalOfADroneThatEndedIsNotTheQueens(t *testing.T) {
	c := newCube(t)
	top := c.newDirective("work")
	c.rex.Close(context.Background(), "", top.RexBlock)
	if err := c.srv.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := api.BudgetRequest{Directive: top.Directive, Bodies: 50}
	if code := c.callAs(top.RexBlock, "drone-1", "POST", "/v1/budget", req, nil); code != http.StatusForbidden {
		t.Errorf("a budget from the terminal of an ended drone answered %d", code)
	}
	if code := c.callAs(top.RexBlock, "drone-1", "GET", "/v1/brief", nil, nil); code != http.StatusForbidden {
		t.Errorf("a brief for an ended drone answered %d", code)
	}
	for path, req := range map[string]any{
		"/v1/close":    api.CloseRequest{Directive: top.Directive},
		"/v1/handover": api.HandoverRequest{Directive: top.Directive},
	} {
		if code := c.callAs(top.RexBlock, "drone-1", "POST", path, req, nil); code != http.StatusForbidden {
			t.Errorf("%s from the terminal of an ended drone answered %d", path, code)
		}
	}
	if d := c.directive(top.Directive); d.State == home.StateClosed || len(c.rex.started) != 1 {
		t.Errorf("the directive is %s, with %d drones started", d.State, len(c.rex.started))
	}
	if out := c.hook(top.RexBlock, "stop", `{}`); out != "" {
		t.Errorf("the hook of an ended drone printed %q", out)
	}
}

func TestWhatTheHarnessSubmitsByItselfIsNotTheQueensWords(t *testing.T) {
	c := newCube(t)
	top := c.newDirective("work")
	block := top.RexBlock
	c.firstTurn(block)
	words := func() string { return c.file("directives", top.Directive, "directive.md") }
	stop := func(input string) {
		t.Helper()
		if out := c.hook(block, "stop", input); out != "" {
			t.Fatalf("the stop hook printed %q", out)
		}
	}

	// Work that the harness ran in the background reports back.
	c.prompt(block, "<task-notification>\n<summary>Agent \"Look around\" finished</summary>\n</task-notification>")
	if strings.Contains(words(), "Look around") {
		t.Errorf("a notice of the harness is recorded as her words:\n%s", words())
	}

	// A prompt that the harness has scheduled is its own, and what she
	// types is hers, also where it begins the same way.
	stop(`{"session_crons":[{"id":"c1","schedule":"*/5 * * * *","recurring":true,"prompt":"check the build"}]}`)
	c.prompt(block, "check the build")
	if strings.Contains(words(), "check the build") {
		t.Errorf("a scheduled prompt is recorded as her words:\n%s", words())
	}
	c.prompt(block, "check the build now")
	c.endTurn(block)
	if !strings.Contains(words(), "check the build now") {
		t.Errorf("her words are not recorded:\n%s", words())
	}

	// What she types in its terminal is hers, also where the harness has
	// scheduled the same.
	stop(`{"session_crons":[{"id":"c1","schedule":"*/5 * * * *","recurring":true,"prompt":"check the build"}]}`)
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: block}, nil)
	c.prompt(block, "check the build")
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{}, nil)
	if !strings.Contains(words(), "\ncheck the build\n") {
		t.Errorf("what she typed where the drone has it scheduled is not recorded as hers:\n%s", words())
	}

	// Work in the background that reports back sets the drone to work, and
	// what it waited for is taken away.
	stop(`{"background_tasks":[{"id":"a1","type":"subagent","status":"running","description":"Look around"}]}`)
	if turns := c.turns(); len(turns) != 1 {
		t.Errorf("with the drone at rest, the inbox has %+v", c.items())
	}
	c.prompt(block, "<task-notification>\n<summary>Agent \"Look around\" finished</summary>\n</task-notification>")
	if turns := c.turns(); len(turns) != 0 {
		t.Errorf("with the report of a subagent, the inbox says the drone waits: %+v", turns)
	}

	// A report stands when what the harness submits comes after it.
	c.prompt(block, "Go on.")
	c.must(block, "POST", "/v1/report", api.ReportRequest{Text: "Shipped."}, nil)
	c.endTurn(block)
	c.prompt(block, "<task-notification>\n<summary>Background command finished</summary>\n</task-notification>")
	if items := c.items(); len(items) != 1 || items[0].Kind != store.ItemResult {
		t.Errorf("after a notice of the harness, the inbox has %+v", items)
	}
	if d := c.directive(top.Directive); d.State != home.StateDelivered {
		t.Errorf("after a notice of the harness, the directive is %s", d.State)
	}
}
