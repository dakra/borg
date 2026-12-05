package vinculum

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dakra/borg/internal/api"
)

// begin starts a directive of the Queen's as the request names it.
func (c *cube) begin(req api.NewRequest) api.Started {
	c.t.Helper()
	if req.Words == "" {
		req.Words = "work"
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

func TestADroneIsToldHowToProposeAnArea(t *testing.T) {
	c := newCube(t)
	// The Queen's drone is told in a cube that has no area yet.
	top := c.new(api.NewRequest{})
	brief := c.brief(top.RexBlock)
	for _, want := range []string{
		"offer to propose it, and propose it with `borg act area`",
		"Never write an area's file yourself.",
		"    borg act area NAME [--description TEXT] [--project DIR]… [--grant GRANT]… [RULES]\n                                 propose an area to the Queen, or a change to one\n",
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
