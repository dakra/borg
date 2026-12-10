package vinculum

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
)

// begin starts a directive of the Queen's where the request says. One that
// names no workflow follows auto, which holds nothing back for a plan.
func (c *cube) begin(req api.NewRequest) api.Started {
	c.t.Helper()
	if req.Words == "" {
		req.Words = "work"
	}
	if req.Workflow == "" {
		req.Workflow = home.WorkflowAuto
	}
	var started api.Started
	c.must("block:queen", "POST", "/v1/new", req, &started)
	return started
}

func (c *cube) setDir(dir string) api.Cube {
	c.t.Helper()
	var cube api.Cube
	c.must("block:queen", "POST", "/v1/cube", api.CubeRequest{Dir: &dir}, &cube)
	return cube
}

func mkdir(t *testing.T, elem ...string) string {
	t.Helper()
	dir := filepath.Join(elem...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWhereADirectiveStarts(t *testing.T) {
	c := newCube(t)
	app, lib, twin, elsewhere, desk := project(t), project(t), project(t), project(t), project(t)
	web := mkdir(t, app, "web")
	auth, pages := mkdir(t, app, "src", "auth"), mkdir(t, web, "pages")
	c.area("backend", fmt.Sprintf("description = \"The API\"\nprojects = [%q, %q]\nharness = \"claude\"\nmodel = \"opus\"", app, lib), "")
	c.area("web", fmt.Sprintf("description = \"The web client\"\nprojects = [%q]", web), "")
	c.area("docs", `description = "The handbook"`, "")
	c.area("twin-a", fmt.Sprintf("description = \"One\"\nprojects = [%q]", twin), "")
	c.area("twin-b", fmt.Sprintf("description = \"Two\"\nprojects = [%q]", twin), "")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}

	type want struct{ dir, area string }
	check := func(what string, req api.NewRequest, want want) {
		t.Helper()
		started := c.begin(req)
		d := c.directive(started.Directive)
		prefix := "drone-"
		if want.area != "" {
			prefix = want.area + "-"
		}
		if started.Dir != want.dir || d.Dir != want.dir || d.Area != want.area || !strings.HasPrefix(started.Drone, prefix) {
			t.Errorf("%s: %s started in %s for the area %q, want %s and %q", what, started.Drone, d.Dir, d.Area, want.dir, want.area)
		}
	}
	refuse := func(what string, req api.NewRequest, code int, why string) {
		t.Helper()
		req.Words = "work"
		if got, text := c.refused("block:queen", "/v1/new", req); got != code || !strings.Contains(text, why) {
			t.Errorf("%s answered %d %q", what, got, text)
		}
	}

	// A cube without a directory.
	check("a place that no area holds", api.NewRequest{Cwd: elsewhere}, want{elsewhere, ""})
	check("a place in a project", api.NewRequest{Cwd: auth}, want{app, "backend"})
	check("a place in a project inside a project", api.NewRequest{Cwd: pages}, want{web, "web"})
	check("a place reached through a link", api.NewRequest{Cwd: filepath.Join(link, "src")}, want{app, "backend"})
	check("a directory that is named", api.NewRequest{Dir: auth, Cwd: elsewhere}, want{auth, "backend"})
	check("an area that is named", api.NewRequest{Area: "backend", Cwd: pages}, want{app, "backend"})
	check("an area that is named for a directory of another", api.NewRequest{Area: "docs", Dir: auth}, want{auth, "docs"})
	check("an area without a project", api.NewRequest{Area: "docs", Cwd: auth}, want{auth, "docs"})
	check("a project that two areas name", api.NewRequest{Cwd: twin}, want{twin, ""})
	check("a directory in a project that two areas name", api.NewRequest{Dir: twin}, want{twin, ""})
	refuse("the cube's directory, when it has none", api.NewRequest{Cwd: auth, CubeDir: true}, http.StatusConflict, "has no directory: give it one with `borg cube set-dir test DIR`")
	refuse("no place at all", api.NewRequest{}, http.StatusBadRequest, "name the directory the directive starts in")
	refuse("a place that is no path", api.NewRequest{Cwd: "src"}, http.StatusBadRequest, "name the directory the directive starts in")
	refuse("a machine without a directory", api.NewRequest{Host: "far", Cwd: auth}, http.StatusBadRequest, "name the directory on far")

	// The area a directive was taken to be of is the one its drone runs
	// on what the area names.
	if d := c.directive(c.begin(api.NewRequest{Cwd: auth}).Directive); d.Harness != "claude" || d.Model != "opus" {
		t.Errorf("a directive that starts in a project runs on %q %q", d.Harness, d.Model)
	}

	// A cube with a directory.
	if cube := c.setDir(desk); cube.Dir != desk {
		t.Fatalf("the cube's directory is %q", cube.Dir)
	}
	check("a place that no area holds, with a cube's directory", api.NewRequest{Cwd: elsewhere}, want{desk, ""})
	check("no place at all, with a cube's directory", api.NewRequest{}, want{desk, ""})
	check("a place in a project, with a cube's directory", api.NewRequest{Cwd: auth}, want{app, "backend"})
	check("the cube's directory, asked for in a project", api.NewRequest{Cwd: auth, CubeDir: true}, want{desk, ""})
	check("an area without a project, with a cube's directory", api.NewRequest{Area: "docs", Cwd: auth}, want{desk, "docs"})
	check("the cube's directory for an area that is named", api.NewRequest{Area: "backend", Cwd: auth, CubeDir: true}, want{desk, "backend"})
	refuse("the cube's directory and another", api.NewRequest{Dir: auth, CubeDir: true}, http.StatusBadRequest, "and not both")

	// A cube's directory in a project is that area's like any other.
	c.setDir(lib)
	check("a cube's directory that an area holds", api.NewRequest{Cwd: elsewhere}, want{lib, "backend"})
}

func TestADirectiveStartsOnItsAreasMachine(t *testing.T) {
	c := newCube(t)
	c.far("far")
	theirs, elsewhere := project(t), project(t)
	c.area("alpha", fmt.Sprintf("description = \"A\"\nhost = \"far\"\nprojects = [%q]", theirs), "")
	c.area("gamma", "description = \"G\"\nhost = \"far\"", "")

	started := c.begin(api.NewRequest{Area: "alpha", Cwd: elsewhere})
	if d := c.directive(started.Directive); started.Host != "far" || d.Host != "far" || d.Dir != theirs {
		t.Errorf("a directive for an area on another machine started in %s on %q", d.Dir, d.Host)
	}
	// A directory there is the area's. The same path here is not.
	if d := c.directive(c.begin(api.NewRequest{Host: "far", Dir: theirs}).Directive); d.Area != "alpha" {
		t.Errorf("a directive in a project on another machine is of the area %q", d.Area)
	}
	for what, req := range map[string]api.NewRequest{"named": {Dir: theirs}, "where she is": {Cwd: theirs}} {
		if d := c.directive(c.begin(req).Directive); d.Area != "" || d.Host != "" || d.Dir != theirs {
			t.Errorf("a directory of this machine, %s, started a directive of %q in %s on %q", what, d.Area, d.Dir, d.Host)
		}
	}
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Words: "x", Area: "gamma", Cwd: elsewhere}); code != http.StatusBadRequest ||
		!strings.Contains(why, "the area gamma is on far and names no project there") {
		t.Errorf("an area on another machine without a project answered %d %q", code, why)
	}
}

func TestSettingTheCubesDirectory(t *testing.T) {
	c := newCube(t)
	var cube api.Cube
	c.must("block:queen", "POST", "/v1/cube", api.CubeRequest{}, &cube)
	if cube.Name != "test" || cube.Dir != "" {
		t.Fatalf("a new cube's settings are %+v", cube)
	}
	desk := project(t)
	if cube := c.setDir(desk); cube.Dir != desk || !strings.Contains(c.file("cube.toml"), fmt.Sprintf("dir = %q", desk)) {
		t.Errorf("the cube's directory is %q:\n%s", cube.Dir, c.file("cube.toml"))
	}
	if log := gitIn(t, c.dir, "log", "--format=%s"); !strings.Contains(log, "Cube: its directory") {
		t.Errorf("the home's history lacks the change:\n%s", log)
	}
	c.must("block:queen", "POST", "/v1/cube", api.CubeRequest{}, &cube)
	if cube.Dir != desk {
		t.Errorf("asking for the settings changed them: %+v", cube)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if l.Dir != desk {
		t.Errorf("the listing names the cube's directory as %q", l.Dir)
	}
	file := filepath.Join(desk, "main.txt")
	for what, dir := range map[string]string{"a file": file, "a directory that is not there": filepath.Join(desk, "none"), "a relative path": "desk"} {
		if code, _ := c.refused("block:queen", "/v1/cube", api.CubeRequest{Dir: &dir}); code != http.StatusBadRequest {
			t.Errorf("%s as the cube's directory answered %d", what, code)
		}
	}
	if cube := c.setDir(""); cube.Dir != "" || strings.Contains(c.file("cube.toml"), "dir") {
		t.Errorf("a cube whose directory was taken away has %q:\n%s", cube.Dir, c.file("cube.toml"))
	}
	// The settings are the Queen's.
	top := c.new(api.NewRequest{})
	if code := c.call(top.RexBlock, "POST", "/v1/cube", api.CubeRequest{Dir: &desk}, nil); code != http.StatusForbidden {
		t.Errorf("a drone that sets the cube's directory answered %d", code)
	}
}

func TestAListingNamesTheProjectsOfAnArea(t *testing.T) {
	c := newCube(t)
	app := project(t)
	c.area("backend", fmt.Sprintf("description = \"The API\"\nprojects = [%q]", app), "")
	c.area("far-off", "description = \"Elsewhere\"\nhost = \"far\"\nprojects = [\"/srv/app\"]", "")
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if len(l.Areas) != 2 || !slices.Equal(l.Areas[0].Projects, []string{app}) || l.Areas[0].Host != "" ||
		!slices.Equal(l.Areas[1].Projects, []string{"/srv/app"}) || l.Areas[1].Host != "far" {
		t.Errorf("the areas are listed as %+v", l.Areas)
	}
}

func TestAProposalChangesAnAreaThatExists(t *testing.T) {
	c := newCube(t)
	repo := project(t)
	c.area("alpha", "description = \"The alpha service\"\nprojects = [\"/srv/alpha\"]\nhost = \"far\"\ngrants = [\"commit\"]\n\n[reach]\n  ssh = false",
		"Alpha runs one migration at a time.\n")
	top := c.new(api.NewRequest{Dir: repo, Grants: []string{"commit", "land", "push", "pr"}})

	change := api.ActRequest{Action: "area", Area: "alpha", Body: "Alpha runs one migration at a time.\n\nIts tests need the database: `make db`.", Why: "The tests failed without it."}
	acted := c.act(top.RexBlock, change)
	if acted.Done || acted.Item == 0 {
		t.Fatalf("the proposal answered %+v", acted)
	}
	item := c.item(acted.Item)
	if item.Title != "area alpha: new rules" || item.Body != "The tests failed without it." {
		t.Errorf("the item is %+v", item)
	}
	for _, want := range []string{
		"Change the area alpha. Its area.md changes like this:\n\n--- a/areas/alpha/area.md\n+++ b/areas/alpha/area.md\n@@ -1,10 +1,12 @@\n",
		"\n description = \"The alpha service\"\n", "\n grants = [\"commit\"]\n", "\n   ssh = false\n",
		"\n Alpha runs one migration at a time.\n+\n+Its tests need the database: `make db`.\n",
	} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	if strings.Contains(item.Draft, "hold these grants") || strings.Contains(strings.Replace(item.Draft, "\n--- a/", "", 1), "\n-") {
		t.Errorf("the draft of new rules:\n%s", item.Draft)
	}
	if strings.Contains(c.file("areas", "alpha", "area.md"), "make db") {
		t.Fatal("the area was changed before the Queen's word")
	}

	// What she changed meanwhile is not written over: she is shown the
	// change again, as it is now.
	c.area("alpha", "description = \"The alpha service, hers\"\nprojects = [\"/srv/alpha\"]\nhost = \"far\"\ngrants = [\"commit\"]\n\n[reach]\n  ssh = false",
		"Alpha runs one migration at a time.\n")
	if out, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict || !strings.Contains(out+c.item(acted.Item).Draft, "The alpha service, hers") {
		t.Errorf("accepting a change to an area that changed answered %d %q", code, out)
	}
	if strings.Contains(c.file("areas", "alpha", "area.md"), "make db") {
		t.Fatal("the area was changed though it was no longer what she was shown")
	}
	if out := c.accept(acted.Item); !strings.Contains(out, "The area alpha is changed.") {
		t.Errorf("accept answered %q", out)
	}
	area, err := c.srv.Home.Area("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if area.Description != "The alpha service, hers" || !strings.HasSuffix(area.Body, "Its tests need the database: `make db`.") ||
		area.Host != "far" || !slices.Equal(area.Projects, []string{"/srv/alpha"}) || !slices.Equal(area.Grants, []string{"commit"}) ||
		area.Reach.SSH == nil || *area.Reach.SSH {
		t.Errorf("the area is %+v", area)
	}
	if log := gitIn(t, c.dir, "log", "--format=%s"); !strings.Contains(log, "Area alpha: changed, proposed by drone-1") {
		t.Errorf("the home's history lacks the change:\n%s", log)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The area alpha is changed.") {
		t.Errorf("the proposing drone was told:\n%s", mail)
	}

	// Projects that are named replace the ones that were, with their
	// machine.
	acted = c.act(top.RexBlock, api.ActRequest{Action: "area", Area: "alpha", Description: "Alpha, here", Projects: []string{repo}})
	if item := c.item(acted.Item); item.Title != "area alpha: new description, projects" ||
		!strings.Contains(item.Draft, "\n-host = \"far\"\n") || !strings.Contains(item.Draft, fmt.Sprintf("\n+projects = [%q]\n", repo)) {
		t.Errorf("the item is %q:\n%s", item.Title, item.Draft)
	}
	// A proposal that changes nothing is none.
	if code, why := c.refused(top.RexBlock, "/v1/act", change); code != http.StatusConflict || !strings.Contains(why, "is as you propose it already") {
		t.Errorf("proposing what is there answered %d %q", code, why)
	}
	if code, why := c.refused(top.RexBlock, "/v1/act", api.ActRequest{Action: "area", Area: "alpha"}); code != http.StatusConflict || !strings.Contains(why, "is as you propose it already") {
		t.Errorf("proposing nothing answered %d %q", code, why)
	}
}

func TestAProposalNamesTheGrantsItGives(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	repo := project(t)
	top := c.new(api.NewRequest{Dir: repo, Grants: []string{"commit", "land", "push", "pr"}})

	propose := api.ActRequest{
		Action: "area", Area: "billing", Description: "Invoices and what is paid", Projects: []string{repo},
		Grants: []string{"commit", "run:make test"}, Why: "Its drones commit often.",
	}
	acted := c.act(top.RexBlock, propose)
	if acted.Done || acted.Item == 0 {
		t.Fatalf("the proposal answered %+v", acted)
	}
	item := c.item(acted.Item)
	if item.Title != "area billing: Invoices and what is paid [grants: commit, run:make test]" {
		t.Errorf("the item is %q", item.Title)
	}
	for _, want := range []string{
		`    grants = ["commit", "run:make test"]`,
		"\nWith this the area's drones hold these grants: commit, run:make test. What a grant covers is done for them without asking you.\n",
	} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	c.accept(acted.Item)
	if area, err := c.srv.Home.Area("billing"); err != nil || !slices.Equal(area.Grants, []string{"commit", "run:make test"}) {
		t.Errorf("the area is %+v, %v", area, err)
	}

	// Grants for an area that exists are named in the same way.
	acted = c.act(top.RexBlock, api.ActRequest{Action: "area", Area: "alpha", Grants: []string{"land"}})
	if item := c.item(acted.Item); item.Title != "area alpha: new grants [grants: land]" ||
		!strings.Contains(item.Draft, "With this the area's drones hold these grants: land.") || !strings.Contains(item.Draft, "\n+grants = [\"land\"]\n") {
		t.Errorf("the item is %q:\n%s", item.Title, item.Draft)
	}
	if area, _ := c.srv.Home.Area("alpha"); len(area.Grants) != 0 {
		t.Errorf("grants were written before the Queen's word: %v", area.Grants)
	}
	propose.Area, propose.Grants = "search", []string{"deploy"}
	if code, why := c.refused(top.RexBlock, "/v1/act", propose); code != http.StatusBadRequest || !strings.Contains(why, "deploy") {
		t.Errorf("proposing a grant that is none answered %d %q", code, why)
	}
}

func TestAProposalNamesTheCommandsItGives(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	repo := project(t)
	top := c.new(api.NewRequest{Dir: repo})

	acted := c.act(top.RexBlock, api.ActRequest{
		Action: "area", Area: "billing", Description: "Invoices", Projects: []string{repo},
		Setup: "make tree", Teardown: "make tree-gone",
	})
	item := c.item(acted.Item)
	if item.Title != "area billing: Invoices [setup: make tree] [teardown: make tree-gone]" {
		t.Errorf("the item is %q", item.Title)
	}
	for _, want := range []string{
		"    setup = \"make tree\"\n    teardown = \"make tree-gone\"\n",
		"\nWith this `make tree` is run as you in each new worktree of the area's projects, without asking you.\n",
		"\nWith this `make tree-gone` is run as you in each worktree of the area's projects before it is removed, without asking you.\n",
	} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	c.accept(acted.Item)
	if area, err := c.srv.Home.Area("billing"); err != nil || area.Setup != "make tree" || area.Teardown != "make tree-gone" {
		t.Errorf("the area is %+v, %v", area, err)
	}

	// One command for an area that exists leaves the other as it is.
	acted = c.act(top.RexBlock, api.ActRequest{Action: "area", Area: "billing", Setup: "make worktree"})
	if item := c.item(acted.Item); item.Title != "area billing: new setup [setup: make worktree]" ||
		!strings.Contains(item.Draft, "\n-setup = \"make tree\"\n+setup = \"make worktree\"\n teardown = \"make tree-gone\"\n") {
		t.Errorf("the item is %q:\n%s", item.Title, item.Draft)
	}
	if area, _ := c.srv.Home.Area("billing"); area.Setup != "make tree" {
		t.Errorf("a command was written before the Queen's word: %q", area.Setup)
	}
}

func TestAnAreasSetupRunsInANewWorktree(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	script, gate := filepath.Join(t.TempDir(), "setup.sh"), filepath.Join(t.TempDir(), "gate")
	setup := "sh " + script
	c.area("alpha", fmt.Sprintf("description = \"The alpha service\"\nprojects = [%q]\nsetup = %q", c.work, setup), "")
	c.area("beta", `description = "The beta client"`, "")
	write(t, script, "until [ -e "+gate+" ]; do sleep 0.02; done\necho made ready in $(pwd)\n")

	// The drone starts at once, and is told to wait while the command runs.
	top := c.new(api.NewRequest{Workspace: "worktree"})
	d := c.directive(top.Directive)
	if top.Drone != "alpha-1" || d.Workspace != home.WorkspaceWorktree {
		t.Fatalf("started %+v for %+v", top, d)
	}
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "Your worktree is not ready yet: the setup command of your area still runs in it.") ||
		!strings.Contains(brief, "The vinculum runs `"+setup+"` in each new worktree of the area's projects, before its drone works there.") {
		t.Errorf("the brief while the command runs:\n%s", brief)
	}
	if code, why := c.refused("block:queen", "/v1/close", api.CloseRequest{Directive: d.ID}); code != http.StatusConflict ||
		!strings.Contains(why, "the setup command of the area alpha still runs in the worktree of "+d.ID) {
		t.Errorf("closing while the command runs answered %d %q", code, why)
	}
	if mail := c.endTurn(top.RexBlock); mail != "" {
		t.Errorf("the drone was told before the command ended:\n%s", mail)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("while the command runs, the inbox has %+v", items)
	}

	write(t, gate, "")
	c.srv.background.Wait()
	c.srv.watchTurns("")
	if items := c.items(); len(items) != 0 {
		t.Errorf("with the mail of the command on its way to the drone, the inbox has %+v", items)
	}
	came := "Ran `" + setup + "` in " + d.Dir + ": exit status 0.\n\nmade ready in " + d.Dir
	if record := c.file("directives", d.ID, "record.md"); !strings.Contains(record, " vinculum, setup\n\nThe command of the area alpha for a new worktree. "+came) {
		t.Errorf("the record:\n%s", record)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "Your worktree is ready") || !strings.Contains(mail, came) {
		t.Errorf("the drone was told:\n%s", mail)
	}
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "not ready yet") || !strings.Contains(brief, came) {
		t.Errorf("the brief after the command:\n%s", brief)
	}
	var text api.Text
	c.must(top.RexBlock, "POST", "/v1/area", api.AreaRequest{Name: "alpha"}, &text)
	if !strings.Contains(text.Text, "The vinculum runs `"+setup+"` in each new worktree of the area's projects") {
		t.Errorf("the area is shown as:\n%s", text.Text)
	}

	// A command that fails leaves the drone its output, and the worktree.
	os.Remove(gate)
	write(t, script, "until [ -e "+gate+" ]; do sleep 0.02; done\necho no server answers\nexit 3\n")
	child := c.request(top.RexBlock, "alpha", "worktree", "Change main.txt.")
	c.brief(child.RexBlock)
	write(t, gate, "")
	c.srv.background.Wait()
	at := c.directive(child.Directive).Dir
	if mail := c.endTurn(child.RexBlock); !strings.Contains(mail, "The command of your area failed in your worktree.") ||
		!strings.Contains(mail, "in "+at+": exit status 3.\n\nno server answers") {
		t.Errorf("the drone of a worktree whose command failed was told:\n%s", mail)
	}
	if _, err := os.Stat(at); err != nil || !c.live(child.Drone) {
		t.Errorf("a command that failed took the worktree or the drone with it: %v", err)
	}

	// A drone that reads its brief after the command has the outcome there,
	// and gets no mail about it.
	write(t, script, "echo quick\n")
	late := c.new(api.NewRequest{Workspace: "worktree", Name: "late"})
	c.srv.background.Wait()
	if brief := c.brief(late.RexBlock); strings.Contains(brief, "not ready yet") || !strings.Contains(brief, "exit status 0.\n\nquick") {
		t.Errorf("the brief of a drone that reads it after the command:\n%s", brief)
	}
	if mail := c.endTurn(late.RexBlock); mail != "" {
		t.Errorf("a drone that did not wait was told:\n%s", mail)
	}

	// The command is for worktrees of its own area that are taken from the
	// area's projects.
	for name, req := range map[string]api.RequestRequest{
		"a shared tree":          {Area: "alpha", Workspace: "shared"},
		"another area":           {Area: "beta", Workspace: "worktree"},
		"a directory elsewhere":  {Area: "alpha", Workspace: "worktree", Dir: project(t)},
		"a directory of its own": {Area: "alpha", Workspace: "worktree", Dir: c.work},
	} {
		req.Name, req.Text = home.Slug(name), "Look at main.txt."
		var other api.Started
		c.must(top.RexBlock, "POST", "/v1/request", req, &other)
		c.srv.background.Wait()
		record, _ := os.ReadFile(filepath.Join(c.dir, "directives", other.Directive, "record.md"))
		if ran := strings.Contains(string(record), "vinculum, setup"); ran != (name == "a directory of its own") {
			t.Errorf("%s: the command ran: %v", name, ran)
		}
	}
}

func TestAnAreasCommandsRunWhereItsProjectLiesInTheWorktree(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	for _, dir := range []string{"app/web", "docs"} {
		if err := os.MkdirAll(filepath.Join(c.work, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(c.work, dir, "page.txt"), "one\n")
	}
	gitIn(t, c.work, "add", "-A")
	gitIn(t, c.work, "commit", "-q", "-m", "second")
	// A project that is no repository, and holds one.
	holds, trees := t.TempDir(), t.TempDir()
	for _, dir := range []*string{&holds, &trees} {
		real, err := filepath.EvalSymlinks(*dir)
		if err != nil {
			t.Fatal(err)
		}
		*dir = real
	}
	inner := filepath.Join(holds, "inner")
	gitIn(t, holds, "init", "-q", "-b", "main", inner)
	write(t, filepath.Join(inner, "main.txt"), "one\n")
	gitIn(t, inner, "add", "-A")
	gitIn(t, inner, "commit", "-q", "-m", "first")
	c.area("alpha", fmt.Sprintf("description = \"The alpha service\"\nprojects = [%q, %q]\nworktrees = %q\nsetup = \"pwd\"\nteardown = \"pwd\"",
		filepath.Join(c.work, "app"), holds, trees), "")

	// ran is where the area's command of a kind ran for a directive, "" when
	// it did not.
	ran := func(directive, kind string) string {
		c.srv.background.Wait()
		record, _ := os.ReadFile(filepath.Join(c.dir, "directives", directive, "record.md"))
		_, came, found := strings.Cut(string(record), " vinculum, "+kind+"\n")
		if !found {
			return ""
		}
		_, came, _ = strings.Cut(came, "Ran `pwd` in ")
		at, came, _ := strings.Cut(came, ": exit status 0.\n\n")
		if printed, _, _ := strings.Cut(came, "\n"); printed != at {
			t.Errorf("%s: the %s is recorded in %s, and ran in %s", directive, kind, at, printed)
		}
		return at
	}
	start := func(name, dir string) api.Started {
		return c.new(api.NewRequest{Area: "alpha", Workspace: "worktree", Dir: dir, Name: name})
	}

	below := start("below", filepath.Join(c.work, "app", "web"))
	if d := c.directive(below.Directive); d.Dir != filepath.Join(trees, d.ID, "app", "web") || ran(d.ID, "setup") != filepath.Join(trees, d.ID, "app") {
		t.Errorf("for a worktree taken from below the project, whose drone works in %s, the command ran in %q", d.Dir, ran(d.ID, "setup"))
	}
	// A worktree of the project's repository is no directory of the project.
	var again api.Started
	c.must(below.RexBlock, "POST", "/v1/request", api.RequestRequest{
		Area: "alpha", Workspace: "worktree", Dir: c.directive(below.Directive).Dir, Name: "again", Text: "Look at page.txt.",
	}, &again)
	if got, want := ran(again.Directive, "setup"), filepath.Join(trees, again.Directive, "app"); got != want {
		t.Errorf("for a worktree taken from another worktree of the project, the command ran in %q, not %s", got, want)
	}
	held := start("held", inner)
	if got, want := ran(held.Directive, "setup"), filepath.Join(trees, held.Directive); got != want {
		t.Errorf("for a worktree of a repository that the project holds, the command ran in %q, not %s", got, want)
	}
	beside := start("beside", filepath.Join(c.work, "docs"))
	if got := ran(beside.Directive, "setup"); got != "" {
		t.Errorf("for a worktree taken from beside the project, the command ran in %s", got)
	}

	// The command for a worktree that is removed runs in the same place.
	c.must(again.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Nothing to change."}, nil)
	for _, started := range []api.Started{below, held, beside} {
		if text, code := c.close("block:queen", started.Directive); code != http.StatusOK {
			t.Fatalf("closing %s answered %d %q", started.Directive, code, text)
		}
	}
	for directive, sub := range map[string]string{below.Directive: "app", again.Directive: "app", held.Directive: ""} {
		if got, want := ran(directive, "teardown"), filepath.Join(trees, directive, sub); got != want {
			t.Errorf("before the worktree of %s was removed, the command ran in %q, not %s", directive, got, want)
		}
	}
	if got := ran(beside.Directive, "teardown"); got != "" {
		t.Errorf("before a worktree taken from beside the project was removed, the command ran in %s", got)
	}

	// What lies beside the project in the repository does so in a worktree
	// that stands in the project's directory, too.
	side := filepath.Join(c.work, "app", "side")
	gitIn(t, c.work, "worktree", "add", "-q", "-b", "side", side, "HEAD")
	inside := start("inside", filepath.Join(side, "docs"))
	if got := ran(inside.Directive, "setup"); got != "" {
		t.Errorf("for a worktree taken from beside the project, in a worktree that stands in the project, the command ran in %s", got)
	}
}

func TestAnAreasTeardownRunsBeforeAWorktreeIsRemoved(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	script, ran := filepath.Join(t.TempDir(), "teardown.sh"), filepath.Join(t.TempDir(), "ran")
	teardown := "sh " + script
	c.area("alpha", fmt.Sprintf("description = \"The alpha service\"\nprojects = [%q]\nteardown = %q", c.work, teardown), "")
	top := c.new(api.NewRequest{Workspace: "worktree"})
	child := c.request(top.RexBlock, "alpha", "worktree", "Change main.txt.")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Nothing to change."}, nil)
	topDir, childDir := c.directive(top.Directive).Dir, c.directive(child.Directive).Dir

	// A command that fails keeps the worktree, and the close says why.
	write(t, script, "echo something still answers on the port\nexit 1\n")
	code, why := c.refused("block:queen", "/v1/close", api.CloseRequest{Directive: top.Directive})
	if code != http.StatusConflict {
		t.Fatalf("a close whose teardown command fails answered %d %q", code, why)
	}
	for _, want := range []string{
		child.Directive + " is not closed: the teardown command of the area alpha failed in its worktree. " +
			"The worktree is still there, and the drones of " + child.Directive + " have ended.",
		"`borg close --no-teardown " + child.Directive + "`",
		"Ran `" + teardown + "` in " + childDir + ": exit status 1.\n\nsomething still answers on the port",
	} {
		if !strings.Contains(why, want) {
			t.Errorf("the close lacks %q:\n%s", want, why)
		}
	}
	for _, dir := range []string{topDir, childDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("a close that was refused removed a worktree: %v", err)
		}
	}
	if d := c.directive(child.Directive); d.State == home.StateClosed {
		t.Error("the directive is closed with its worktree left")
	}
	if record := c.file("directives", child.Directive, "record.md"); !strings.Contains(record, " vinculum, teardown\n\nThe command of the area alpha for a worktree that is removed. Ran `") {
		t.Errorf("the record:\n%s", record)
	}
	// Removing a worktree without the command is the Queen's.
	if code, why := c.refused(top.RexBlock, "/v1/close", api.CloseRequest{Directive: child.Directive, NoTeardown: true}); code != http.StatusForbidden {
		t.Errorf("a drone that closes without the teardown command answered %d %q", code, why)
	}

	// The command runs in each worktree while it is there, the deepest first.
	write(t, script, "ls main.txt >/dev/null && pwd >> "+ran+"\n")
	if text, code := c.close("block:queen", top.Directive); code != http.StatusOK || !strings.Contains(text, "2 worktrees removed") {
		t.Fatalf("close answered %d %q", code, text)
	}
	if got, _ := os.ReadFile(ran); string(got) != childDir+"\n"+topDir+"\n" {
		t.Errorf("the command ran in:\n%s", got)
	}
	for _, dir := range []string{topDir, childDir} {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("the worktree %s is left", dir)
		}
	}

	// A worktree that is taken from a directory elsewhere is removed without
	// the command.
	elsewhere := c.new(api.NewRequest{Workspace: "worktree", Area: "alpha", Dir: project(t), Name: "elsewhere"})
	if text, code := c.close("block:queen", elsewhere.Directive); code != http.StatusOK || !strings.Contains(text, "1 worktrees removed") {
		t.Errorf("closing a worktree of another directory answered %d %q", code, text)
	}
	if got, _ := os.ReadFile(ran); strings.Count(string(got), "\n") != 2 {
		t.Errorf("the command ran in a worktree of another directory:\n%s", got)
	}

	// A command that does not end is stopped, and she removes a worktree
	// whose command keeps failing without it.
	set(t, &teardownTimeout, time.Second)
	write(t, script, "echo the server does not answer\nsleep 30\n")
	again := c.new(api.NewRequest{Workspace: "worktree", Name: "again"})
	if code, why := c.refused("block:queen", "/v1/close", api.CloseRequest{Directive: again.Directive}); code != http.StatusConflict ||
		!strings.Contains(why, ": no end after 1s, and was stopped.\n\nthe server does not answer") {
		t.Fatalf("a close whose teardown command does not end answered %d %q", code, why)
	}
	var out api.Text
	c.must("block:queen", "POST", "/v1/close", api.CloseRequest{Directive: again.Directive, NoTeardown: true}, &out)
	if _, err := os.Stat(c.directive(again.Directive).Dir); err == nil || !strings.Contains(out.Text, "1 worktrees removed") {
		t.Errorf("a close without the teardown command answered %q, and the worktree is there: %v", out.Text, err == nil)
	}
}

func TestADroneIsToldHowToProposeAnArea(t *testing.T) {
	c := newCube(t)
	// The Queen's drone is told in a cube that has no area yet.
	top := c.new(api.NewRequest{})
	brief := c.brief(top.RexBlock)
	for _, want := range []string{
		"offer to propose it, and propose it with `borg act area`",
		"Never write an area's file yourself.",
		"    borg act area NAME [--description TEXT] [--project DIR]… [--grant GRANT]…\n             [--setup LINE] [--teardown LINE] [RULES]\n                                 propose an area to the Queen, or a change to one;",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	// A drone that answers to another is told how, and not when: that is
	// for the drone the Queen talks to.
	c.twoAreas()
	child := c.request(top.RexBlock, "alpha", "none", "look")
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "    borg act area NAME") || strings.Contains(brief, "offer to propose it") || strings.Count(brief, "borg act area NAME") != 1 {
		t.Errorf("the brief of a requested drone:\n%s", brief)
	}
	if brief := c.brief(top.RexBlock); strings.Count(brief, "borg act area NAME") != 1 {
		t.Errorf("the brief names the command %d times", strings.Count(brief, "borg act area NAME"))
	}
}

func TestFileDiff(t *testing.T) {
	for _, c := range []struct{ was, now, want string }{
		{"a\nb\nc\n", "a\nB\nc\nd\n", "@@ -1,3 +1,4 @@\n a\n-b\n+B\n c\n+d\n"},
		{"a\nb\n", "b\n", "@@ -1,2 +1,1 @@\n-a\n b\n"},
		{"a\n", "x\ny\n", "@@ -1,1 +1,2 @@\n-a\n+x\n+y\n"},
	} {
		if got := fileDiff("f", c.was, c.now); got != "--- a/f\n+++ b/f\n"+c.want {
			t.Errorf("fileDiff(%q, %q) =\n%s", c.was, c.now, got)
		}
	}
}
