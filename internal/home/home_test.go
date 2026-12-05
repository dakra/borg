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
	for _, bad := range []string{"", "no header", "+++\na = 1\n"} {
		if _, _, err := splitHeader(bad); err == nil {
			t.Errorf("splitHeader(%q) succeeded", bad)
		}
	}
}
