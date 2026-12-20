package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/dakra/borg/internal/api"
)

func TestSizesAndEffortsFromTheCommandLine(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	if err := os.MkdirAll(filepath.Join(w.home, "areas", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.home, "areas", "alpha", "area.md"), "+++\ndescription = \"The alpha service\"\n+++\n")
	out := w.must(w.queen("subscription"))
	for _, want := range []string{
		"a directive of yours runs at the size l and the effort high; a drone that a drone asks for, at l and high\n",
		"\nclaude  claude, anthropic  available  drones now: 0\n  s   haiku\n  m   sonnet\n  l   opus\n  xl  fable\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("without a file, borg subscription lacks %q:\n%s", want, out)
		}
	}
	// The file in borg's config directory says what the cube's own leaves
	// open, and defines the subscriptions.
	cube := filepath.Join(w.home, "cube.toml")
	settings, err := os.ReadFile(cube)
	if err != nil {
		t.Fatal(err)
	}
	w.write(cube, string(settings)+"size = \"m\"\n")
	w.write(filepath.Join(filepath.Dir(w.home), "config", "subscriptions.toml"), `
size = "xl"

[request]
effort = "medium"

[[subscription]]
name = "max"
harness = "claude"
models = { xl = "opus" }

[[subscription]]
name = "plus"
harness = "codex"
models = { s = "" }
`)
	out = w.must(w.queen("subscription"))
	for _, want := range []string{
		"a directive of yours runs at the size m and the effort high; a drone that a drone asks for, at l and medium\n",
		"\nmax  claude, anthropic  available  drones now: 0\n  s   haiku\n  m   sonnet\n  l   opus\n  xl  opus\n",
		"\nplus  codex, openai  available  drones now: 0\n  m   gpt-6.1-terra\n  l   gpt-6.2-sol\n  xl  gpt-6.2-astra\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("borg subscription lacks %q:\n%s", want, out)
		}
	}

	// A dry run says what borg new would start with, and starts nothing.
	want := "The directive would start in " + repo + ".\nIts drone would run on claude/sonnet high (m, max).\n" +
		"It would follow the workflow talk, which has you accept its plan before its drone builds.\n" +
		"Its work would be reviewed by default by a drone of another vendor of the size m at the effort medium.\nIt would be granted commit.\n"
	if out := w.must(w.queen("new", "--dir", repo, "--grant", "commit", "--dry-run")); out != want {
		t.Errorf("borg new --dry-run printed:\n%s", out)
	}
	// The reviews she names take the place of the workflow's.
	for reviews, want := range map[string]string{
		"codex:xl:max, other?": "Its work would be reviewed by a drone on codex of the size xl at the effort max, and by default also by a drone of another vendor of the size m at the effort medium.\n",
		"claude?,codex?:l":     "Its work would be reviewed by default by a drone on claude of the size m at the effort medium and a drone on codex of the size l at the effort medium.\n",
		"none":                 "Its work would have no reviews.\n",
		"none, ":               "Its work would have no reviews.\n",
		"":                     "Its work would be reviewed by default by a drone of another vendor of the size m at the effort medium.\n",
	} {
		if out := w.must(w.queen("new", "--dir", repo, "--reviews", reviews, "--dry-run")); !strings.Contains(out, "\n"+want) {
			t.Errorf("borg new --reviews %q --dry-run lacks %q:\n%s", reviews, want, out)
		}
	}
	if out, err := w.queen("new", "--dir", repo, "--reviews", "nobody", "--dry-run").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "the review nobody is by neither other, a harness") {
		t.Errorf("borg new --reviews nobody --dry-run printed %q, %v", out, err)
	}
	var dry api.Started
	if err := json.Unmarshal([]byte(w.must(w.queen("new", "--dir", repo, "--size", "l", "--harness", "codex", "--dry-run", "--json"))), &dry); err != nil ||
		dry.Directive != "" || dry.Runs == nil || *dry.Runs != (api.Runs{Size: "l", Effort: "high", Harness: "codex", Model: "gpt-6.2-sol", Subscription: "plus"}) {
		t.Errorf("borg new --dry-run --json printed %+v, %v", dry, err)
	}

	started := regexp.MustCompile(`drone-1 started for (\S+)`).FindStringSubmatch(w.must(w.queen("new", "--dir", repo, "--size", "s", "--effort", "low", "Count the lines.")))
	if started == nil {
		t.Fatal("borg new --size did not start a drone")
	}
	directive := started[1]
	if out := w.must(w.queen("ls")); !strings.Contains(out, "claude/haiku low (s, max)") {
		t.Errorf("borg ls printed:\n%s", out)
	}
	if out, err := w.queen("new", "--dir", repo, "--size", "s", "--model", "haiku", "x").CombinedOutput(); err == nil || !strings.Contains(string(out), "name a size, or a model, and not both") {
		t.Errorf("a size and a model ended with %v: %s", err, out)
	}

	// The drone names a size and an effort, and what the budget does not
	// allow is refused.
	if out, err := w.droneIn(repo, "request", "alpha", "--workspace", "none", "--name", "look", "--size", "m", "Look at it.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "the budget of "+directive+" allows sizes up to s") {
		t.Errorf("a request above the budget ended with %v: %s", err, out)
	}
	if out, err := w.droneIn(repo, "request", "alpha", "--workspace", "none", "-n", "look", "-e", "high", "Look at it.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "the budget of "+directive+" allows efforts up to low") {
		t.Errorf("a request above the budget ended with %v: %s", err, out)
	}
	if out, err := w.droneIn(repo, "request", "alpha", "--workspace", "none", "--name", "review", "--review", "Review it.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "no body of another vendor than anthropic at the size s is left: max is anthropic's. Where a review by anthropic's own model will do, ask again without --review") {
		t.Errorf("a review with no other vendor ended with %v: %s", err, out)
	}
	for want, args := range map[string][]string{"allows sizes up to s": {"--size", "m"}, "allows efforts up to low": {"--effort", "medium"}} {
		if out, err := w.droneIn(repo, append([]string{"handover", "It is above me."}, args...)...).CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Errorf("a hand over with %s above the budget ended with %v: %s", args[0], err, out)
		}
	}
	if out := w.must(w.queen("budget", directive, "--size", "m", "--effort", "high")); !strings.Contains(out, "sizes up to m, efforts up to high") {
		t.Errorf("borg budget printed %q", out)
	}
	for flag, want := range map[string]string{"--size": `"huge" is not a size: s, m, l, xl`, "--effort": `"huge" is not an effort: low, medium, high, xhigh, max`} {
		if out, err := w.queen("budget", directive, flag, "huge").CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Errorf("a budget with %s huge ended with %v: %s", flag, err, out)
		}
	}

	// A subscription whose quota ran out.
	if out := w.must(w.queen("subscription", "max", "exhausted", "--for", "5h")); !strings.Contains(out, "max is marked as exhausted until ") ||
		!strings.Contains(out, "  drone-1 runs on it, for "+directive) || !strings.Contains(out, "`borg handover DIRECTIVE --replace`") {
		t.Errorf("the mark printed %q", out)
	}
	if out := w.must(w.queen("subscription")); !strings.Contains(out, "\nmax  claude, anthropic  exhausted until ") || !strings.Contains(out, "drones now: 1\n") {
		t.Errorf("borg subscription printed:\n%s", out)
	}
	var subs api.Subscriptions
	if err := json.Unmarshal([]byte(w.must(w.queen("subscription", "--json"))), &subs); err != nil || len(subs.List) != 2 || !subs.List[0].Exhausted || subs.List[0].Until.IsZero() ||
		subs.Directive != (api.At{Size: "m", Effort: "high"}) || subs.Request != (api.At{Size: "l", Effort: "medium"}) || len(subs.Sizes) != 4 || len(subs.Efforts) != 5 {
		t.Errorf("borg subscription --json gave %+v, %v", subs, err)
	}
	if out, err := w.queen("new", "--dir", repo, "--size", "s", "More.").CombinedOutput(); err == nil || !strings.Contains(string(out), "no body at the size s is left: max is exhausted until ") {
		t.Errorf("a directive at a size with nothing left ended with %v: %s", err, out)
	}
	if out := w.must(w.queen("subscription", "max", "exhausted")); !strings.Contains(out, "max is marked as exhausted. ") {
		t.Errorf("the mark printed %q", out)
	}
	if out := w.must(w.queen("subscription", "max", "available")); out != "max is available again.\n" {
		t.Errorf("the mark printed %q", out)
	}
	// One model of it.
	if out := w.must(w.queen("subscription", "max", "exhausted", "--model", "opus", "--for", "5h")); !strings.Contains(out, "opus on max is marked as exhausted until ") ||
		!strings.Contains(out, "and the other models of max stay in use") {
		t.Errorf("the mark of a model printed %q", out)
	}
	if out := w.must(w.queen("subscription")); !strings.Contains(out, "\nmax  claude, anthropic  available  drones now: 1\n  s   haiku\n  m   sonnet\n  l   opus  exhausted until ") ||
		!strings.Contains(out, "\n  xl  opus  exhausted until ") {
		t.Errorf("borg subscription printed:\n%s", out)
	}
	if out := w.must(w.queen("subscription", "max", "available", "--model", "opus")); out != "opus on max is available again.\n" {
		t.Errorf("the mark of a model printed %q", out)
	}
	for _, args := range [][]string{{"subscription", "max"}, {"subscription", "max", "broken"}, {"subscription", "none", "exhausted"}, {"subscription", "max", "exhausted", "--for", "soon"}} {
		if out, err := w.queen(args...).CombinedOutput(); err == nil {
			t.Errorf("borg %s ended well: %s", strings.Join(args, " "), out)
		}
	}
	if out, err := w.droneIn(repo, "subscription").CombinedOutput(); err == nil {
		t.Errorf("a drone read the subscriptions: %s", out)
	}

	// What ran.
	out = w.must(w.queen("usage"))
	for _, want := range []string{"by subscription\n", "  max ", "  1 started, 1 running, 0.0 hours\n", "  plus ", "  0 started, 0 running, 0.0 hours\n", "by directive\n  " + directive + " "} {
		if !strings.Contains(out, want) {
			t.Errorf("borg usage lacks %q:\n%s", want, out)
		}
	}
	if out := w.must(w.queen("usage", directive)); !strings.Contains(out, "  max ") || strings.Contains(out, "  plus ") {
		t.Errorf("borg usage DIRECTIVE printed:\n%s", out)
	}
	var used api.Usage
	if err := json.Unmarshal([]byte(w.must(w.queen("usage", "--json"))), &used); err != nil || len(used.Subscriptions) != 2 || used.Subscriptions[0].Started != 1 || len(used.Directives) != 1 {
		t.Errorf("borg usage --json gave %+v, %v", used, err)
	}

	// The Queen gives the directive a body of another size, at another
	// effort.
	if out := w.must(w.queen("handover", directive, "--replace", "--size", "m", "--effort", "high")); !strings.Contains(out, "started for "+directive) {
		t.Errorf("borg handover --size printed %q", out)
	}
	if out := w.must(w.queen("ls")); !strings.Contains(out, "claude/sonnet high (m, max)") {
		t.Errorf("after the hand over, borg ls printed:\n%s", out)
	}
	// A directive that names a harness alone gets a model of the size of a
	// directive of hers on it.
	w.must(w.queen("new", "--dir", repo, "--harness", "codex", "-e", "xhigh", "On Codex."))
	if out := w.must(w.queen("ls")); !strings.Contains(out, "codex/gpt-6.1-terra xhigh (m, plus)") {
		t.Errorf("with a harness alone, borg ls printed:\n%s", out)
	}
}

func TestACubesSettingsAreChangedInTheQueensEditor(t *testing.T) {
	w := newWorld(t)
	file := filepath.Join(w.home, "cube.toml")
	// An editor that adds its first argument to the file as a line.
	add := filepath.Join(t.TempDir(), "add")
	w.write(add, "#!/bin/sh\nprintf '%s\\n' \"$1\" >> \"$2\"\n")
	edit := func(visual, editor string, args ...string) (string, error) {
		cmd := w.queen(append([]string{"cube", "edit"}, args...)...)
		cmd.Env = append(cmd.Env, "VISUAL="+visual, "EDITOR="+editor)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// The editor is a command line, and VISUAL comes before EDITOR. Then
	// it says what a directive would start with, as a dry run does.
	out, err := edit(add+` 'size = "s"'`, "false")
	if err != nil || !strings.HasPrefix(out, "A directive that you start here in the cube t, as its settings are now:\nThe directive would start in ") ||
		!strings.Contains(out, "\nIts drone would run on claude/haiku high (s, claude).\n") {
		t.Errorf("borg cube edit printed %q, %v", out, err)
	}
	if out, err := edit("", add+` 'effort = "low"'`, "t"); err != nil || !strings.Contains(out, "\nIts drone would run on claude/haiku low (s, claude).\n") {
		t.Errorf("borg cube edit t printed %q, %v", out, err)
	}

	// Settings that start no directive are said as such.
	if out, err := edit("", add+` 'workflow = "none"'`); err == nil || !strings.Contains(out, "there is no workflow none") {
		t.Errorf("with a workflow that is not there, borg cube edit printed %q, %v", out, err)
	}
	if out, err := edit("", add+" 'size ='"); err == nil || !strings.Contains(out, file) {
		t.Errorf("with a file that cannot be read, borg cube edit printed %q, %v", out, err)
	}

	if out, err := edit("", ""); err == nil || !strings.Contains(out, "neither VISUAL nor EDITOR names an editor: the settings of the cube t are in "+file) {
		t.Errorf("without an editor, borg cube edit printed %q, %v", out, err)
	}
	if out, err := edit("", "false"); err == nil || !strings.Contains(out, "the editor false: exit status 1") {
		t.Errorf("with an editor that fails, borg cube edit printed %q, %v", out, err)
	}
	if out, err := edit("", add, "t", "u"); err == nil || !strings.Contains(out, "usage: borg cube edit [NAME]") {
		t.Errorf("with two cubes named, borg cube edit printed %q, %v", out, err)
	}
	if out, err := w.drone("cube", "edit").CombinedOutput(); err == nil || !strings.Contains(string(out), "this command is the Queen's") {
		t.Errorf("borg cube edit from a drone: %v\n%s", err, out)
	}
}

func TestANewDirectiveIsNamedByTheNamer(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	status, body := http.StatusOK, `{"content": [{"type": "text", "text": "count-the-lines"}], "stop_reason": "end_turn"}`
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		rw.WriteHeader(status)
		io.WriteString(rw, body)
	}))
	defer server.Close()
	w.write(filepath.Join(filepath.Dir(w.home), "config", "subscriptions.toml"),
		"namer = \"haiku\"\n\n[[api]]\nname = \"haiku\"\nurl = \""+server.URL+"\"\nmodel = \"claude-haiku-5-5\"\nkey = \"sk-one\"\n")

	named := regexp.MustCompile(`^drone-1 started for \d{4}-\d\d-\d\d-count-the-lines in \S+\nIt runs on claude/opus high \(l, claude\)\.\n$`)
	if out := w.must(w.queen("new", "--dir", repo, "How many lines does the file have?")); !named.MatchString(out) {
		t.Errorf("borg new printed:\n%s", out)
	}

	// Where the namer gives no name, borg new says why.
	mu.Lock()
	status, body = http.StatusUnauthorized, `{"type": "error", "error": {"type": "authentication_error", "message": "invalid x-api-key"}}`
	mu.Unlock()
	first := regexp.MustCompile(`^drone-2 started for \d{4}-\d\d-\d\d-look-at-the-file in \S+\nIt runs on claude/opus high \(l, claude\)\.\n` +
		`It is named by its first words, as the namer haiku gave no name: 401 Unauthorized: invalid x-api-key\n$`)
	if out := w.must(w.queen("new", "--dir", repo, "Look at the file.")); !first.MatchString(out) {
		t.Errorf("with a namer that gives no name, borg new printed:\n%s", out)
	}
}
