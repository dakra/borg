package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
)

func TestWhereBorgNewStarts(t *testing.T) {
	w := newWorld(t)
	app, desk := w.project(), w.project()
	sub := filepath.Join(app, "src")
	for _, dir := range []string{sub, filepath.Join(w.home, "areas", "backend")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.write(filepath.Join(w.home, "areas", "backend", "area.md"), fmt.Sprintf("+++\ndescription = \"The API\"\nprojects = [%q]\n+++\n", app))
	// in runs a command of the Queen's from a directory.
	in := func(dir string, args ...string) (string, error) {
		cmd := w.queen(args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	started := func(out string, err error) (drone, dir string) {
		t.Helper()
		m := regexp.MustCompile(`^(\S+) started for \S+ in (\S+)\nIt runs on .+\.\n$`).FindStringSubmatch(out)
		if err != nil || m == nil {
			t.Fatalf("borg new printed %q, %v", out, err)
		}
		return m[1], m[2]
	}

	// From inside a project, the directive is the area's and starts in the
	// project. A directory that is named is taken as it is.
	if drone, dir := started(in(sub, "new", "Fix the login.")); drone != "backend-1" || dir != app {
		t.Errorf("from inside a project, %s started in %s", drone, dir)
	}
	if drone, dir := started(in(app, "new", "--dir", "src", "Here.")); drone != "backend-2" || dir != sub {
		t.Errorf("with a directory named, %s started in %s", drone, dir)
	}

	// The cube's directory.
	if out := w.must(w.queen("cube", "ls")); strings.Contains(out, "directives start in") {
		t.Errorf("a cube without a directory is listed with one:\n%s", out)
	}
	if out, err := w.queen("cube", "set-dir", "t").CombinedOutput(); err == nil || !strings.Contains(string(out), "usage: borg cube set-dir NAME DIR | --none") {
		t.Errorf("borg cube set-dir without a directory: %v\n%s", err, out)
	}
	if out, err := in(sub, "new", "--cube-dir", "The cube."); err == nil || !strings.Contains(out, "the cube t has no directory") {
		t.Errorf("asking for a directory the cube does not have: %v\n%s", err, out)
	}
	if out, err := in(filepath.Dir(desk), "cube", "set-dir", "t", filepath.Base(desk)); err != nil || out != "cube t: directives start in "+desk+"\n" {
		t.Errorf("borg cube set-dir printed %q, %v", out, err)
	}
	if out := w.must(w.queen("cube", "ls")); !strings.Contains(out, w.home+"  (directives start in "+desk+")\n") {
		t.Errorf("borg cube ls printed %q", out)
	}
	if out := w.must(w.queen("cube", "ls", "--json")); !strings.Contains(out, fmt.Sprintf(`"dir": %q`, desk)) {
		t.Errorf("borg cube ls --json printed %s", out)
	}
	if drone, dir := started(in(sub, "new", "--cube-dir", "The cube.")); drone != "drone-3" || dir != desk {
		t.Errorf("with the cube's directory asked for, %s started in %s", drone, dir)
	}
	if drone, dir := started(in(t.TempDir(), "new", "From anywhere.")); drone != "drone-4" || dir != desk {
		t.Errorf("from a place no area holds, %s started in %s", drone, dir)
	}
	if out, err := in(sub, "new", "--cube-dir", "--dir", ".", "x"); err == nil || !strings.Contains(out, "and not both") {
		t.Errorf("the cube's directory and another: %v\n%s", err, out)
	}
	if out, err := w.queen("cube", "set-dir", "t", desk, "--none").CombinedOutput(); err == nil || !strings.Contains(string(out), "usage: borg cube set-dir") {
		t.Errorf("a directory and none: %v\n%s", err, out)
	}
	if out := w.must(w.queen("cube", "set-dir", "t", "--none")); out != "cube t has no directory: a directive starts where you are\n" {
		t.Errorf("borg cube set-dir --none printed %q", out)
	}
	if out := w.must(w.queen("cube", "ls")); strings.Contains(out, "directives start in") {
		t.Errorf("a cube whose directory was taken away is listed with one:\n%s", out)
	}
	if out, err := w.drone("cube", "set-dir", "t", desk).CombinedOutput(); err == nil || !strings.Contains(string(out), "this command is the Queen's") {
		t.Errorf("borg cube set-dir from a drone: %v\n%s", err, out)
	}

	// A cube is given its directory when it is made.
	other := filepath.Join(filepath.Dir(w.home), "h2")
	w.must(w.queen("cube", "add", "u", other, "--dir", desk))
	t.Cleanup(func() { w.queen("vinculum", "stop", "--cube", "u").Run() })
	if out := w.must(w.queen("cube", "ls")); !strings.Contains(out, other+"  (directives start in "+desk+")\n") {
		t.Errorf("a cube made with a directory is listed as:\n%s", out)
	}
	none := filepath.Join(filepath.Dir(w.home), "h3")
	if out, err := w.queen("cube", "add", "v", none, "--dir", filepath.Join(desk, "none")).CombinedOutput(); err == nil || !strings.Contains(string(out), "is not a directory") {
		t.Errorf("a cube with a directory that is not there: %v\n%s", err, out)
	}
	if out := w.must(w.queen("cube", "ls")); strings.Contains(out, "v ") {
		t.Errorf("a cube that was refused is listed:\n%s", out)
	}
	// A home that exists is registered as it is, and gets its directory
	// through its vinculum.
	again := w.queen("cube", "add", "t", w.home, "--dir", app)
	again.Env = append(again.Env, "BORG_CONFIG_DIR="+t.TempDir())
	w.must(again)
	if out := w.must(w.queen("cube", "ls")); !strings.Contains(out, w.home+"  (directives start in "+app+")\n") {
		t.Errorf("a registered cube that was given a directory is listed as:\n%s", out)
	}
}

func TestProposingGrantsForAnArea(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "Look at billing."))
	if out := w.must(w.droneIn(repo, "act", "area", "billing", "--description", "Invoices", "--project", ".", "--grant", "commit", "-g", "run:make test")); !strings.Contains(out, "item 1 in her inbox") {
		t.Errorf("act area printed %q", out)
	}
	if draft := w.must(w.queen("inbox", "1")); !strings.Contains(draft, "area billing: Invoices [grants: commit, run:make test]") ||
		!strings.Contains(draft, "With this the area's drones hold these grants: commit, run:make test.") {
		t.Errorf("the item is:\n%s", draft)
	}
	w.must(w.queen("answer", "1", "accept"))
	// What is not named stays.
	w.must(w.droneIn(repo, "act", "area", "billing", "Amounts are integers of cents."))
	if draft := w.must(w.queen("inbox", "2")); !strings.Contains(draft, "area billing: new rules") || !strings.Contains(draft, "+Amounts are integers of cents.") ||
		!strings.Contains(draft, ` grants = ["commit", "run:make test"]`) {
		t.Errorf("the item is:\n%s", draft)
	}
}

func TestAnAreasCommandsFromTheProposalToTheClose(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	var first, second api.Started
	if err := json.Unmarshal([]byte(w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "--json", "Look at billing."))), &first); err != nil {
		t.Fatal(err)
	}
	w.must(w.droneIn(repo, "act", "area", "billing", "--description", "Invoices", "--project", ".",
		"--setup", "echo made ready", "--teardown", "echo still busy; exit 1"))
	if draft := w.must(w.queen("inbox", "1")); !strings.Contains(draft, "area billing: Invoices [setup: echo made ready] [teardown: echo still busy; exit 1]") {
		t.Errorf("the item is:\n%s", draft)
	}
	w.must(w.queen("answer", "1", "accept"))
	w.must(w.queen("close", first.Directive))

	if err := json.Unmarshal([]byte(w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "--worktree", "--json", "Change it."))), &second); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(w.home, "directives", second.Directive, "record.md")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got, _ := os.ReadFile(record); strings.Contains(string(got), "in "+second.Dir+": exit status 0.\n\nmade ready") {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the setup command did not run in the new worktree; the record:\n%s", got)
		}
	}
	if out, err := w.queen("close", second.Directive).CombinedOutput(); err == nil || !strings.Contains(string(out), "still busy") ||
		!strings.Contains(string(out), "borg close --no-teardown "+second.Directive) {
		t.Errorf("a close whose teardown command fails printed %q, %v", out, err)
	}
	if _, err := os.Stat(second.Dir); err != nil {
		t.Fatalf("the worktree is gone after a close that was refused: %v", err)
	}
	if out := w.must(w.queen("close", "--no-teardown", second.Directive)); !strings.Contains(out, "1 worktrees removed") {
		t.Errorf("close --no-teardown printed %q", out)
	}
}
