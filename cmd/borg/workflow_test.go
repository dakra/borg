package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBorgNewNamesTheWorkflow(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "Fix it."))
	w.must(w.queen("new", "--dir", repo, "Talk about it."))
	out := w.must(w.queen("ls"))
	for name, workflow := range map[string]string{"fix-it": "auto", "talk-about-it": "talk"} {
		if !regexp.MustCompile(`(?m)^\S+-` + name + `  open  .*  workflow: ` + workflow + `$`).MatchString(out) {
			t.Errorf("borg ls does not say that %s follows %s:\n%s", name, workflow, out)
		}
	}
	if out, err := w.queen("new", "--dir", repo, "--workflow", "none-such", "Nothing.").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "there is no workflow none-such: there are auto, talk. A workflow of your own is a file NAME.md in ") {
		t.Errorf("a workflow that is not there: %v\n%s", err, out)
	}
}

func TestADroneThatWaitsForTheQueensWordsIsAnsweredInWords(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	w.must(w.queen("new", "--dir", repo, "Talk about it."))
	stop := w.droneIn(repo, "hook", "claude", "stop")
	stop.Stdin = strings.NewReader("{}")
	w.must(stop)
	if out := w.must(w.queen("inbox", "1")); !strings.Contains(out, "\ndrone-1 waits for your words\n") ||
		!strings.HasSuffix(out, "\nAnswer with `borg answer 1 TEXT`, or in the drone's terminal.\n") {
		t.Errorf("the item of a drone that waits is shown as:\n%s", out)
	}
	if out, err := w.queen("answer", "1", "Go on.").CombinedOutput(); err != nil || !strings.Contains(string(out), "drone-1 gets it as mail") {
		t.Errorf("words for the drone answered %v:\n%s", err, out)
	}
	if out := w.must(w.queen("inbox", "1")); !strings.HasSuffix(out, "\nAnswer:\n\nGo on.\n") {
		t.Errorf("the item that was answered is shown as:\n%s", out)
	}
}

func TestAPlanFromTheDronesCommandToTheQueensAccept(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	w.must(w.queen("new", "--dir", repo, "Talk about it."))
	if out, err := w.droneIn(repo, "act", "run", "make").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "A lasting step waits until the Queen accepts your plan") {
		t.Errorf("a lasting step before the plan is accepted: %v\n%s", err, out)
	}
	plan := w.droneIn(repo, "plan", "-")
	plan.Stdin = strings.NewReader("Build the parser.\n\nLeave the printer as it is.\n")
	if out := w.must(plan); !strings.HasPrefix(out, "Your plan is item 1 in the Queen's inbox.") {
		t.Errorf("borg plan printed:\n%s", out)
	}
	if out := w.must(w.queen("inbox", "1")); !strings.Contains(out, "Leave the printer as it is.") ||
		!strings.HasSuffix(out, "\nAnswer with `borg answer 1 accept`, which lets the drone build, or `borg answer 1 WHAT TO CHANGE`.\n") {
		t.Errorf("the plan is shown as:\n%s", out)
	}
	if out := w.must(w.queen("answer", "1", "accept")); !strings.Contains(out, "Accepted. drone-1 builds it now.") {
		t.Errorf("accepting the plan printed:\n%s", out)
	}
	if out, err := w.droneIn(repo, "act", "run", "make").CombinedOutput(); err != nil || !strings.Contains(string(out), "waits for the Queen's word") {
		t.Errorf("a lasting step after the plan is accepted: %v\n%s", err, out)
	}
}

func TestAReviewFromTheDronesCommandToItsReport(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	flows := filepath.Join(filepath.Dir(w.home), "config", "workflows")
	if err := os.MkdirAll(flows, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flows, "reviewed.md"), []byte("+++\nreviews = [\"claude\", \"codex?\"]\n+++\nHave it reviewed.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.must(w.queen("new", "--dir", repo, "--workflow", "reviewed", "Fix it."))
	if out, err := w.droneIn(repo, "act", "push").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "this step waits for the reviews that the workflow reviewed names: claude did not report") {
		t.Errorf("a push before the review: %v\n%s", err, out)
	}
	review := w.droneIn(repo, "review", "--only", "claude", "-")
	review.Stdin = strings.NewReader("Look at main.txt.\n")
	if out := w.must(review); !regexp.MustCompile(`^drone-2 reviews as claude, in the directive \S+-review-claude\.\n`).MatchString(out) {
		t.Errorf("borg review printed:\n%s", out)
	}
}
