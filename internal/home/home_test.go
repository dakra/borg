package home

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newHome(t *testing.T) *Home {
	t.Helper()
	h, err := Create(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func commits(t *testing.T, h *Home) int {
	t.Helper()
	out, err := exec.Command("git", "-C", h.Dir, "rev-list", "--count", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var at = time.Date(2026, 12, 5, 10, 30, 0, 0, time.FixedZone("CET", 3600))

func TestCreateAndOpen(t *testing.T) {
	h := newHome(t)
	if c, err := h.Cube(); err != nil || c.Name != "test" {
		t.Fatalf("Cube() = %+v, %v", c, err)
	}
	if _, err := Open(h.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(h.Dir, "again"); err == nil {
		t.Fatal("Create over an existing cube succeeded")
	}
	project := t.TempDir()
	os.WriteFile(filepath.Join(project, "notes.txt"), []byte("mine"), 0o644)
	if _, err := Create(project, "taken"); err == nil {
		t.Fatal("Create in a directory with files succeeded")
	}
	if _, err := os.Stat(filepath.Join(project, ".git")); err == nil {
		t.Fatal("a refused Create left a repository behind")
	}
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("Open of a directory without a cube succeeded")
	}
	if commits(t, h) != 1 {
		t.Fatalf("commits = %d, want 1", commits(t, h))
	}
}

func TestTheCubesDirectory(t *testing.T) {
	h := newHome(t)
	// The cube's directory is kept with what else the file holds, as it is
	// written.
	const file = "name = \"test\"\n# mine\nuse = [\"work\"]\n\n[budget]\n  bodies = 9\n"
	if err := os.WriteFile(h.Path(CubeFile), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.SetDir("~/work"); err != nil {
		t.Fatal(err)
	}
	c, err := h.Cube()
	if err != nil || c.Dir != "~/work" || c.Budget == nil || c.Budget.Bodies != 9 || commits(t, h) != 2 {
		t.Fatalf("Cube() = %+v, %v, after %d commits", c, err, commits(t, h))
	}
	if got, _ := h.read(CubeFile); got != "name = \"test\"\ndir = \"~/work\"\n# mine\nuse = [\"work\"]\n\n[budget]\n  bodies = 9\n" {
		t.Errorf("with a directory the file is:\n%s", got)
	}
	if err := h.SetDir("/srv"); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.read(CubeFile); got != "name = \"test\"\ndir = \"/srv\"\n# mine\nuse = [\"work\"]\n\n[budget]\n  bodies = 9\n" {
		t.Errorf("with another directory the file is:\n%s", got)
	}
	if err := h.SetDir("~/work"); err != nil {
		t.Fatal(err)
	}
	userHome, _ := os.UserHomeDir()
	if dir, err := c.StartDir(); err != nil || dir != filepath.Join(userHome, "work") {
		t.Errorf("StartDir() = %q, %v", dir, err)
	}
	if err := h.SetDir(""); err != nil {
		t.Fatal(err)
	}
	if c, _ := h.Cube(); c.Dir != "" || c.Budget == nil {
		t.Errorf("Cube() without a directory = %+v", c)
	}
	if got, _ := h.read(CubeFile); got != file {
		t.Errorf("without a directory the file is:\n%s", got)
	}
	// A file whose dir cannot be changed line by line stays as it is.
	for _, odd := range []string{"name = \"test\"\n\"dir\" = \"/a\"\n", "name = \"test\"\n[budget\n"} {
		if err := os.WriteFile(h.Path(CubeFile), []byte(odd), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := h.SetDir("/b"); err == nil || !strings.HasPrefix(err.Error(), h.Path(CubeFile)+": ") {
			t.Errorf("SetDir on %q gave %v", odd, err)
		}
		if got, _ := h.read(CubeFile); got != odd {
			t.Errorf("SetDir on %q wrote:\n%s", odd, got)
		}
	}
}

func TestAHomeKeepsWhatAnEditorLeavesOutOfItsCommits(t *testing.T) {
	h := newHome(t)
	if err := os.MkdirAll(h.Path("areas", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cube.toml~", "#cube.toml#", ".#cube.toml", ".cube.toml.swp", "areas/alpha/area.md~"} {
		if err := os.WriteFile(h.Path(name), []byte("left behind"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SetDir("~/work"); err != nil {
		t.Fatal(err)
	}
	tracked, err := h.git("ls-files")
	if err != nil || tracked != ".gitignore\ncube.toml" {
		t.Errorf("the home's commits hold %q, %v", tracked, err)
	}
}

func TestDirectiveKeepsTheQueensWordsVerbatim(t *testing.T) {
	h := newHome(t)
	first := "Fix the login.\n\n+++\n# not a heading of ours\n  indented, with `code` and \"quotes\""
	d, err := h.CreateDirective(Directive{Name: "fix-login", State: StateOpen, Asker: AskerQueen, Dir: "/work", Harness: "claude", Created: at}, first)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "2026-12-05-fix-login" {
		t.Fatalf("ID = %q", d.ID)
	}
	second := "And the logout, too."
	if err := h.AppendWords(d.ID, "drone-1", second, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	words, err := h.Words(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{first, second, "2026-12-05T10:30:00+01:00 Queen", "Queen to drone-1"} {
		if !strings.Contains(words, want) {
			t.Errorf("words lack %q:\n%s", want, words)
		}
	}

	got, err := h.Directive(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "fix-login" || got.Dir != "/work" || got.Asker != AskerQueen || !got.Created.Equal(at) {
		t.Errorf("header read back as %+v", got)
	}
	if commits(t, h) != 3 {
		t.Errorf("commits = %d, want 3", commits(t, h))
	}
}

func TestDirectiveIDsAreUniqueAndFound(t *testing.T) {
	h := newHome(t)
	mk := func(name string, when time.Time) Directive {
		t.Helper()
		d, err := h.CreateDirective(Directive{Name: name, State: StateOpen, Asker: AskerQueen, Dir: "/w", Harness: "claude", Created: when}, "")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a := mk("deploy", at)
	b := mk("deploy", at)
	c := mk("other", at.Add(24*time.Hour))
	if a.ID == b.ID || b.ID != "2026-12-05-deploy-2" {
		t.Fatalf("IDs %q and %q", a.ID, b.ID)
	}

	if d, err := h.FindDirective("other"); err != nil || d.ID != c.ID {
		t.Errorf("FindDirective by name = %+v, %v", d, err)
	}
	if d, err := h.FindDirective(b.ID); err != nil || d.ID != b.ID {
		t.Errorf("FindDirective by ID = %+v, %v", d, err)
	}
	if _, err := h.FindDirective("deploy"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("FindDirective of a shared name = %v", err)
	}
	if _, err := h.FindDirective("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindDirective of nothing = %v", err)
	}

	all, err := h.Directives()
	if err != nil || len(all) != 3 || all[2].ID != c.ID {
		t.Errorf("Directives() = %+v, %v", all, err)
	}
	if _, err := h.CreateDirective(Directive{Name: "Not A Slug", Created: at}, ""); !errors.Is(err, ErrBadName) {
		t.Errorf("a name that is not a slug: %v", err)
	}

	// A directory that holds no directive is passed over; one whose file
	// cannot be read is listed as such.
	os.MkdirAll(h.Path("directives", "stray"), 0o755)
	os.MkdirAll(h.Path("directives", "2026-12-07-broken"), 0o755)
	os.WriteFile(h.Path("directives", "2026-12-07-broken", "directive.md"), []byte("no header"), 0o644)
	all, err = h.Directives()
	if err != nil || len(all) != 4 {
		t.Fatalf("Directives() with a stray and a broken directory = %+v, %v", all, err)
	}
	if all[0].ID != "2026-12-07-broken" || all[0].State != StateUnreadable {
		t.Errorf("the broken directive is listed as %+v", all[0])
	}
}

func TestRecord(t *testing.T) {
	h := newHome(t)
	d, err := h.CreateDirective(Directive{Name: "x", State: StateOpen, Asker: AskerQueen, Dir: "/w", Harness: "claude", Created: at}, "go")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := h.Record(d.ID); err != nil || r != "" {
		t.Fatalf("empty record = %q, %v", r, err)
	}
	if err := h.AppendRecord(d.ID, "drone-1", "decision", "Use SQLite.", at); err != nil {
		t.Fatal(err)
	}
	if err := h.AppendRecord(d.ID, "drone-2", "state", "Half done.", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	r, err := h.Record(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	first, second := strings.Index(r, "drone-1, decision"), strings.Index(r, "drone-2, state")
	if first < 0 || second < first || !strings.Contains(r, "Use SQLite.") || !strings.Contains(r, "Half done.") {
		t.Errorf("record:\n%s", r)
	}
	if err := h.AppendRecord("2026-01-01-missing", "drone-1", "note", "x", at); !errors.Is(err, ErrNotFound) {
		t.Errorf("AppendRecord to a missing directive = %v", err)
	}
}

func TestTheEntriesOfADirectiveAreReadBack(t *testing.T) {
	h := newHome(t)
	first := "Fix the login.\n\n#### Not a time\n#### 2026 neither"
	d, err := h.CreateDirective(Directive{Name: "x", State: StateOpen, Asker: AskerQueen, Dir: "/w", Harness: "claude", Created: at}, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.AppendWords(d.ID, "drone-1", "And the logout.", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := h.AppendRecord(d.ID, "drone-1", "hand over", "Half done.\n\nThe rest is in the plan.", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	words, _ := h.Words(d.ID)
	record, _ := h.Record(d.ID)
	got := append(DirectiveEntries(words), DirectiveEntries(record)...)
	want := []DirectiveEntry{
		{At: at, Who: "Queen", Text: first},
		{At: at.Add(time.Minute), Who: "Queen to drone-1", Text: "And the logout."},
		{At: at.Add(time.Hour), Who: "drone-1, hand over", Text: "Half done.\n\nThe rest is in the plan."},
	}
	if len(got) != len(want) {
		t.Fatalf("entries = %+v", got)
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].Who != want[i].Who || got[i].Text != want[i].Text {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the login page, please! And more words": "fix-the-login-page-please",
		"  ":                 "",
		"deploy-pipeline":    "deploy-pipeline",
		"Ünïcode & symbols…": "ünïcode-symbols",
		"Prüfe die Übersetzung für Einstellungsoberfläche": "prüfe-die-übersetzung-für-einstellungsoberfl",
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		} else if Slug(got) != got {
			t.Errorf("Slug(%q) = %q is not a slug itself", in, got)
		}
	}
}

func TestSplitHeader(t *testing.T) {
	header, body, err := splitHeader("+++\na = 1\n+++\nbody\n+++\nmore\n")
	if err != nil || header != "a = 1" || body != "body\n+++\nmore\n" {
		t.Errorf("splitHeader = %q, %q, %v", header, body, err)
	}
	if header, body, err := splitHeader("+++\n+++\nbody\n"); err != nil || header != "" || body != "body\n" {
		t.Errorf("splitHeader with an empty header = %q, %q, %v", header, body, err)
	}
	for _, bad := range []string{"", "no header", "+++\na = 1\n"} {
		if _, _, err := splitHeader(bad); err == nil {
			t.Errorf("splitHeader(%q) succeeded", bad)
		}
	}
}

func TestAreas(t *testing.T) {
	h := newHome(t)
	if areas, err := h.Areas(); err != nil || len(areas) != 0 {
		t.Fatalf("Areas() of a new cube = %+v, %v", areas, err)
	}
	write := func(name, content string) {
		t.Helper()
		os.MkdirAll(h.Path("areas", name), 0o755)
		if err := os.WriteFile(h.Path("areas", name, "area.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("backend", "+++\ndescription = \"The API\"\nprojects = [\"/src/api\", \"/src/lib\"]\nharness = \"agy\"\nmodel = \"m\"\nworktrees = \"/wt\"\n+++\n\nRun one migration at a time.\n")
	write("frontend", "+++\ndescription = \"The web client\"\n+++\n")
	write("broken", "no header")
	os.MkdirAll(h.Path("areas", "empty"), 0o755)

	a, err := h.Area("backend")
	want := Area{Name: "backend", Description: "The API", Projects: []string{"/src/api", "/src/lib"}, Harness: "agy", Model: "m", Worktrees: "/wt", Body: "Run one migration at a time."}
	if err != nil || a.Name != want.Name || a.Description != want.Description || len(a.Projects) != 2 ||
		a.Harness != want.Harness || a.Model != want.Model || a.Worktrees != want.Worktrees || a.Body != want.Body {
		t.Errorf("Area = %+v, %v", a, err)
	}
	// Directories are absolute, and ~/ stands for the home directory.
	t.Setenv("HOME", "/home/queen")
	write("tilde", "+++\ndescription = \"x\"\nprojects = [\"~/src/api/\"]\nworktrees = \"~/wt\"\n+++\n")
	if a, err := h.Area("tilde"); err != nil || a.Projects[0] != "/home/queen/src/api" || a.Worktrees != "/home/queen/wt" {
		t.Errorf("an area with ~/ paths = %+v, %v", a, err)
	}
	for name, header := range map[string]string{"relproject": `projects = ["src/api"]`, "relworktrees": `worktrees = "wt"`} {
		write(name, "+++\ndescription = \"x\"\n"+header+"\n+++\n")
		if _, err := h.Area(name); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
			t.Errorf("an area with %s = %v", header, err)
		}
		os.RemoveAll(h.Path("areas", name))
	}
	os.RemoveAll(h.Path("areas", "tilde"))
	// On another machine the Queen's home directory names nothing.
	write("far", "+++\ndescription = \"x\"\nhost = \"nether\"\nprojects = [\"/srv/api/\"]\n+++\n")
	if a, err := h.Area("far"); err != nil || a.Host != "nether" || a.Projects[0] != "/srv/api" {
		t.Errorf("an area on another machine = %+v, %v", a, err)
	}
	for _, header := range []string{`projects = ["~/src/api"]`, `worktrees = "~/wt"`} {
		write("far", "+++\ndescription = \"x\"\nhost = \"nether\"\n"+header+"\n+++\n")
		if _, err := h.Area("far"); err == nil || !strings.Contains(err.Error(), "is on the machine nether: name it as an absolute path there") {
			t.Errorf("an area on another machine with %s = %v", header, err)
		}
	}
	os.RemoveAll(h.Path("areas", "far"))

	for _, name := range []string{"missing", "empty", "", "../directives", "Back End"} {
		if _, err := h.Area(name); !errors.Is(err, ErrNotFound) {
			t.Errorf("Area(%q) = %v", name, err)
		}
	}
	areas, err := h.Areas()
	if err != nil || len(areas) != 3 || areas[0].Name != "backend" || areas[2].Name != "frontend" ||
		!strings.HasPrefix(areas[1].Description, "unreadable: ") {
		t.Errorf("Areas() = %+v, %v", areas, err)
	}
}

func TestUpdateDirectiveKeepsTheWords(t *testing.T) {
	h := newHome(t)
	words := "Do it.\n\n+++\nstill her words"
	d, err := h.CreateDirective(Directive{Name: "x", State: StateOpen, Asker: "drone-1", Parent: "2026-12-01-top", Area: "backend",
		Workspace: WorkspaceWorktree, Dir: "/w", Harness: "claude", Created: at}, words)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := h.Words(d.ID); !strings.Contains(body, at.Format(time.RFC3339)+" drone-1\n") {
		t.Errorf("a requested directive's words are not its asker's:\n%s", body)
	}
	got, err := h.UpdateDirective(d.ID, "its worktree", func(d *Directive) {
		d.Dir, d.Branch, d.State = "/wt/x", "borg/x", StateDelivered
		d.Budget = &Budget{Bodies: 9}
	})
	if err != nil {
		t.Fatal(err)
	}
	read, _ := h.Directive(d.ID)
	if read.Dir != "/wt/x" || read.Branch != "borg/x" || read.State != StateDelivered || read.Parent != "2026-12-01-top" ||
		read.Area != "backend" || read.Workspace != WorkspaceWorktree || read.Budget == nil || read.Budget.Bodies != 9 || got.Dir != read.Dir {
		t.Errorf("the updated directive reads as %+v", read)
	}
	if body, _ := h.Words(d.ID); !strings.Contains(body, words) {
		t.Errorf("the words changed:\n%s", body)
	}
	if _, err := h.UpdateDirective("2026-01-01-missing", "x", func(*Directive) {}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateDirective of nothing = %v", err)
	}
}

func TestBudgetOver(t *testing.T) {
	var none *Budget
	if got := none.Over(DefaultBudget); got != DefaultBudget {
		t.Errorf("no budget over the default = %+v", got)
	}
	if got := (&Budget{Bodies: 9}).Over(DefaultBudget); got != (Budget{Depth: DefaultBudget.Depth, Bodies: 9}) {
		t.Errorf("a budget that sets only bodies = %+v", got)
	}
}
