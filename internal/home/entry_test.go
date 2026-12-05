package home

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func areaHome(t *testing.T) *Home {
	t.Helper()
	h, err := Create(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	createArea(t, h, Area{Name: "infra", Description: "Machines and releases"})
	return h
}

func createArea(t *testing.T, h *Home, a Area) {
	t.Helper()
	was, now, err := h.AreaDraft(a)
	if err != nil || was != "" {
		t.Fatalf("the draft of the new area %s: %q, %v", a.Name, was, err)
	}
	if err := h.PutArea(a.Name, now, "Area "+a.Name+": created"); err != nil {
		t.Fatal(err)
	}
}

func TestEntries(t *testing.T) {
	h := areaHome(t)
	day := DateOf(time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC))

	first, err := h.AddEntry(Entry{
		Area: "infra", Date: day, Source: "directive deploy, drone infra-7",
		Checked: []string{"/src/app/scripts/release.sh@a1b2c3d"}, Expires: day.AddDays(90),
		Text: "A release must pass staging; `make release` refuses otherwise.\n",
	}, nil, "infra-7")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "2026-12-04-a-release-must-pass-staging" {
		t.Errorf("ID = %q", first.ID)
	}
	content, err := os.ReadFile(h.Path("areas/infra/entries", first.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	want := `+++
date = 2026-12-04
source = "directive deploy, drone infra-7"
checked = ["/src/app/scripts/release.sh@a1b2c3d"]
expires = 2027-03-04
+++
A release must pass staging; ` + "`make release`" + ` refuses otherwise.
`
	if string(content) != want {
		t.Errorf("file:\n%s\nwant:\n%s", content, want)
	}

	// The same words on the same day make a second file.
	second, err := h.AddEntry(Entry{Area: "infra", Date: day, Source: "s", Text: "A release must pass staging, always."}, nil, "infra-8")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID+"-2" {
		t.Errorf("second ID = %q", second.ID)
	}
	later, err := h.AddEntry(Entry{Area: "infra", Date: day.AddDays(1), Source: "s", Text: "The staging host is stage-1."}, nil, "infra-8")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PinEntry("infra", first.ID, true); err != nil {
		t.Fatal(err)
	}

	entries, err := h.Entries("infra")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	if got, want := strings.Join(ids, " "), first.ID+" "+later.ID+" "+second.ID; got != want {
		t.Errorf("entries = %s, want %s", got, want)
	}
	if e := entries[0]; !e.Pinned || e.Date != day || e.Expires != "2027-03-04" || len(e.Checked) != 1 ||
		e.Text != "A release must pass staging; `make release` refuses otherwise." {
		t.Errorf("first entry = %+v", e)
	}
	// A pinned entry does not expire, and neither does one without a last day.
	if entries[0].Expired("2028-01-01") || entries[2].Expired("2028-01-01") {
		t.Errorf("expired: pinned %v, without a last day %v", entries[0].Expired("2028-01-01"), entries[2].Expired("2028-01-01"))
	}
	plain := Entry{Expires: "2027-03-04"}
	if plain.Expired("2027-03-04") || !plain.Expired("2027-03-05") {
		t.Errorf("expired on its last day %v, the day after %v", plain.Expired("2027-03-04"), plain.Expired("2027-03-05"))
	}

	// A date written by hand as a string reads the same.
	if err := os.WriteFile(h.Path("areas/infra/entries/by-hand.md"),
		[]byte("+++\ndate = \"2026-11-01\"\nsource = \"the Queen\"\n+++\nBy hand.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e, err := h.Entry("infra", "by-hand"); err != nil || e.Date != "2026-11-01" || e.Text != "By hand." {
		t.Errorf("by hand = %+v, %v", e, err)
	}
	// One bad file does not hide the rest.
	if err := os.WriteFile(h.Path("areas/infra/entries/bad.md"), []byte("no header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if entries, err = h.Entries("infra"); err != nil || len(entries) != 5 {
		t.Fatalf("with a bad file: %d entries, %v", len(entries), err)
	}

	if _, err := h.Entries("nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("entries of no area: %v", err)
	}
	if _, err := h.Entry("infra", "../area"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an entry outside the directory: %v", err)
	}
	if _, err := h.AddEntry(Entry{Area: "infra", Date: day, Source: "s", Text: "  "}, nil, "x"); err == nil {
		t.Error("an empty entry was added")
	}
	if _, err := h.AddEntry(Entry{Area: "nowhere", Date: day, Source: "s", Text: "x"}, nil, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an entry for no area: %v", err)
	}
}

func TestReplacingAndRemovingEntries(t *testing.T) {
	h := areaHome(t)
	day := Date("2026-12-04")
	add := func(text string) Entry {
		t.Helper()
		e, err := h.AddEntry(Entry{Area: "infra", Date: day, Source: "s", Text: text}, nil, "infra-1")
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	a, b, c := add("Alpha is first."), add("Beta is second."), add("Gamma is third.")
	if _, err := h.PinEntry("infra", c.ID, true); err != nil {
		t.Fatal(err)
	}

	// A pinned entry, and one that does not exist, is not replaced, and
	// then nothing is.
	for _, replaces := range [][]string{{a.ID, c.ID}, {a.ID, "nothing"}} {
		if _, err := h.AddEntry(Entry{Area: "infra", Date: day, Source: "s", Text: "All of it."}, replaces, "infra-2"); err == nil {
			t.Errorf("replaced %v", replaces)
		}
	}
	if entries, _ := h.Entries("infra"); len(entries) != 3 {
		t.Fatalf("%d entries after refused replacements", len(entries))
	}

	// An entry that is named twice is replaced once.
	sum, err := h.AddEntry(Entry{Area: "infra", Date: day, Source: "entries " + a.ID + ", " + b.ID, Text: "Alpha, then beta."},
		[]string{a.ID, b.ID, a.ID}, "infra-2")
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := h.git("status", "--porcelain"); status != "" {
		t.Errorf("uncommitted after replacing: %s", status)
	}
	entries, _ := h.Entries("infra")
	if len(entries) != 2 || entries[0].ID != c.ID || entries[1].ID != sum.ID {
		t.Errorf("after replacing: %+v", entries)
	}
	log, err := h.git("log", "-1", "--format=%s", "--name-status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"entry " + sum.ID + " by infra-2, in place of " + a.ID + ", " + b.ID, "D\tareas/infra/entries/" + a.ID + ".md", "A\tareas/infra/entries/" + sum.ID + ".md"} {
		if !strings.Contains(log, want) {
			t.Errorf("the commit lacks %q:\n%s", want, log)
		}
	}

	if err := h.RemoveEntry("infra", sum.ID, "infra-3", "it was wrong"); err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveEntry("infra", sum.ID, "infra-3", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed twice: %v", err)
	}
	if subject, _ := h.git("log", "-1", "--format=%s"); subject != "Area infra: entry "+sum.ID+" removed by infra-3: it was wrong" {
		t.Errorf("subject = %q", subject)
	}
	if e, err := h.PinEntry("infra", c.ID, false); err != nil || e.Pinned {
		t.Errorf("unpinned = %+v, %v", e, err)
	}
	if status, _ := h.git("status", "--porcelain"); status != "" {
		t.Errorf("uncommitted: %s", status)
	}

	// An area's name leads nowhere else.
	elsewhere := t.TempDir()
	post := filepath.Join(elsewhere, "entries", "post.md")
	if err := os.MkdirAll(filepath.Dir(post), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(post, []byte("+++\ndate = 2026-01-01\n+++\nA post.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	away, err := filepath.Rel(h.Path("areas"), elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	for _, area := range []string{away, "infra/../infra", ""} {
		if _, err := h.Entry(area, "post"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Entry in the area %q: %v", area, err)
		}
		if err := h.RemoveEntry(area, "post", "x", "x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("RemoveEntry in the area %q: %v", area, err)
		}
		if _, err := h.PinEntry(area, "post", true); !errors.Is(err, ErrNotFound) {
			t.Errorf("PinEntry in the area %q: %v", area, err)
		}
	}
	if content, err := os.ReadFile(post); err != nil || string(content) != "+++\ndate = 2026-01-01\n+++\nA post.\n" {
		t.Errorf("a file outside the home is now %q, %v", content, err)
	}

	// An entry that cannot be read is removed like any other.
	if err := os.WriteFile(h.Path("areas/infra/entries", "torn.md"), []byte("+++\ndate = \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Entry("infra", "torn"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("a torn entry reads as %v", err)
	}
	if err := h.RemoveEntry("infra", "torn", "infra-3", "it cannot be read"); err != nil {
		t.Errorf("removing a torn entry: %v", err)
	}
	if _, err := os.Stat(h.Path("areas/infra/entries", "torn.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the torn entry is still there: %v", err)
	}
}

func TestCreateArea(t *testing.T) {
	h := areaHome(t)
	no := false
	createArea(t, h, Area{
		Name: "frontend", Description: "The web client", Projects: []string{"/src/web"},
		Reach: Reach{SSH: &no, Connectors: true}, Cap: 500, Body: "Use a worktree.",
	})
	a, err := h.Area("frontend")
	if err != nil {
		t.Fatal(err)
	}
	if a.Description != "The web client" || len(a.Projects) != 1 || a.Body != "Use a worktree." || a.Cap != 500 ||
		a.Reach.SSH == nil || *a.Reach.SSH || a.Reach.GitHub != nil || !a.Reach.Connectors {
		t.Errorf("area = %+v", a)
	}
	if _, _, err := h.AreaDraft(Area{Name: "Not A Slug", Description: "x"}); !errors.Is(err, ErrBadName) {
		t.Errorf("a bad name: %v", err)
	}
	if err := h.PutArea("Not A Slug", "x", "x"); !errors.Is(err, ErrBadName) {
		t.Errorf("a bad name: %v", err)
	}
	// An area without reach or cap says nothing of them.
	content, _ := os.ReadFile(h.Path("areas/infra/area.md"))
	if strings.Contains(string(content), "reach") || strings.Contains(string(content), "cap") {
		t.Errorf("area.md:\n%s", content)
	}

	// A proposal for an area that exists replaces what it names. The rest
	// of the file stays as it is written.
	hand := "+++\ndescription = \"The web client\"\nprojects = [\"~/src/web\"]\nhost = \"far\"\nharness = \"agy\"\ngrants = [\"commit\"]\ncap = 500\n\n[reach]\n  ssh = false\n+++\nUse a worktree.\n"
	if err := h.PutArea("frontend", hand, "by hand"); err != nil {
		t.Fatal(err)
	}
	was, now, err := h.AreaDraft(Area{Name: "frontend", Body: "Use a worktree.\n\nRun one build at a time."})
	if err != nil || was != hand {
		t.Fatalf("the draft of a change: %q, %v", was, err)
	}
	if want := strings.Replace(hand, "Use a worktree.\n", "Use a worktree.\n\nRun one build at a time.\n", 1); now != want {
		t.Errorf("new rules leave:\n%s\nwant:\n%s", now, want)
	}
	_, now, err = h.AreaDraft(Area{Name: "frontend", Description: "The web and mobile clients", Projects: []string{"/src/web", "/src/app"}, Grants: []string{"commit", "land"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`description = "The web and mobile clients"`, `projects = ["/src/web", "/src/app"]`, `grants = ["commit", "land"]`,
		`harness = "agy"`, "cap = 500", "ssh = false", "+++\nUse a worktree.\n",
	} {
		if !strings.Contains(now, want) {
			t.Errorf("the changed area.md lacks %q:\n%s", want, now)
		}
	}
	// Projects that are named lie on the machine of who names them.
	if strings.Contains(now, "host") {
		t.Errorf("the changed area.md keeps the machine of the projects it replaced:\n%s", now)
	}
	if _, now, _ := h.AreaDraft(Area{Name: "frontend"}); now != hand {
		t.Errorf("a proposal that names nothing leaves:\n%s", now)
	}
}
