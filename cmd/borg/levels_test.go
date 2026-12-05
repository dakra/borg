package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dakra/borg/internal/api"
)

func TestLevelsFromTheCommandLine(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	if err := os.MkdirAll(filepath.Join(w.home, "areas", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.home, "areas", "alpha", "area.md"), "+++\ndescription = \"The alpha service\"\n+++\n")
	if out := w.must(w.queen("subscription")); !strings.Contains(out, "This cube has no subscriptions.toml") {
		t.Errorf("without a list, borg subscription printed %q", out)
	}
	w.write(filepath.Join(w.home, "subscriptions.toml"), `
[[subscription]]
name = "max"
harness = "claude"
models = { low = "haiku", medium = "sonnet" }

[[subscription]]
name = "plus"
harness = "codex"
models = { medium = "gpt-6-luna" }
`)
	out := w.must(w.queen("subscription"))
	for _, want := range []string{
		"levels, the weakest first: low, medium, high; default medium\n",
		"\nmax  claude, anthropic  available  drones now: 0\n  low        haiku\n  medium     sonnet\n",
		"\nplus  codex, openai  available  drones now: 0\n  medium     gpt-6-luna\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("borg subscription lacks %q:\n%s", want, out)
		}
	}

	started := regexp.MustCompile(`drone-1 started for (\S+)`).FindStringSubmatch(w.must(w.queen("new", "--dir", repo, "--level", "low", "Count the lines.")))
	if started == nil {
		t.Fatal("borg new --level did not start a drone")
	}
	directive := started[1]
	if out := w.must(w.queen("ls")); !strings.Contains(out, "claude/haiku (low, max)") {
		t.Errorf("borg ls printed:\n%s", out)
	}
	if out, err := w.queen("new", "--dir", repo, "--level", "low", "--harness", "claude", "x").CombinedOutput(); err == nil || !strings.Contains(string(out), "name a level, or a harness and a model, and not both") {
		t.Errorf("a level and a harness ended with %v: %s", err, out)
	}

	// The drone names a level, and what the budget does not allow is
	// refused.
	if out, err := w.droneIn(repo, "request", "alpha", "--workspace", "none", "--level", "medium", "Look at it.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "the budget of "+directive+" allows levels up to low") {
		t.Errorf("a request above the budget ended with %v: %s", err, out)
	}
	if out, err := w.droneIn(repo, "request", "alpha", "--workspace", "none", "--review", "Review it.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "no body of another vendor than anthropic at the level low is left: max is anthropic's. Where a review by anthropic's own model will do, ask again without --review") {
		t.Errorf("a review with no other vendor ended with %v: %s", err, out)
	}
	if out, err := w.droneIn(repo, "handover", "--level", "medium", "It is above me.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "allows levels up to low") {
		t.Errorf("a hand over above the budget ended with %v: %s", err, out)
	}
	if out := w.must(w.queen("budget", directive, "--level", "medium")); !strings.Contains(out, "levels up to medium") {
		t.Errorf("borg budget printed %q", out)
	}
	if out, err := w.queen("budget", directive, "--level", "huge").CombinedOutput(); err == nil || !strings.Contains(string(out), `"huge" is not one of the levels`) {
		t.Errorf("a budget with a level that does not exist ended with %v: %s", err, out)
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
	if err := json.Unmarshal([]byte(w.must(w.queen("subscription", "--json"))), &subs); err != nil || len(subs.List) != 2 || !subs.List[0].Exhausted || subs.List[0].Until.IsZero() {
		t.Errorf("borg subscription --json gave %+v, %v", subs, err)
	}
	if out, err := w.queen("new", "--dir", repo, "--level", "low", "More.").CombinedOutput(); err == nil || !strings.Contains(string(out), "no body at the level low is left: max is exhausted until ") {
		t.Errorf("a directive at a level with nothing left ended with %v: %s", err, out)
	}
	if out := w.must(w.queen("subscription", "max", "exhausted")); !strings.Contains(out, "max is marked as exhausted. ") {
		t.Errorf("the mark printed %q", out)
	}
	if out := w.must(w.queen("subscription", "max", "available")); out != "max is available again.\n" {
		t.Errorf("the mark printed %q", out)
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

	// The Queen gives the directive a body at another level.
	if out := w.must(w.queen("handover", directive, "--replace", "--level", "medium")); !strings.Contains(out, "started for "+directive) {
		t.Errorf("borg handover --level printed %q", out)
	}
	if out := w.must(w.queen("ls")); !strings.Contains(out, "claude/sonnet (medium, max)") {
		t.Errorf("after the hand over, borg ls printed:\n%s", out)
	}
}
