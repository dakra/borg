package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/githook"
)

// project makes a git repository with one commit on main.
func (w *world) project() string {
	w.t.Helper()
	dir, err := filepath.EvalSymlinks(w.t.TempDir())
	if err != nil {
		w.t.Fatal(err)
	}
	w.git(dir, "init", "-q", "-b", "main")
	for name, value := range map[string]string{"user.name": "Queen", "user.email": "queen@cube", "commit.gpgsign": "false"} {
		w.git(dir, "config", name, value)
	}
	w.write(filepath.Join(dir, "main.txt"), "one\n")
	w.git(dir, "add", "-A")
	w.git(dir, "commit", "-q", "-m", "first")
	return dir
}

// git runs git as the Queen does.
func (w *world) git(dir string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *world) write(path, content string) {
	w.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		w.t.Fatal(err)
	}
}

// droneIn builds a borg command run in dir from the terminal of the drone
// that the fake Rex's one tab holds.
func (w *world) droneIn(dir string, args ...string) *exec.Cmd {
	cmd := w.queen(args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env,
		"BORG_SOCKET="+filepath.Join(w.home, "vinculum.sock"), "BORG_CUBE=t", "BORG_DRONE=drone-1", "REX_BLOCK=block:fake")
	return cmd
}

func TestALastingStepFromTheDronesCommandToTheQueensAnswer(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	var started api.Started
	if err := json.Unmarshal([]byte(w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "--json", "--grant", "run:echo 'a  b' c", "Change main.txt"))), &started); err != nil {
		t.Fatal(err)
	}
	if started.Drone != "drone-1" {
		t.Fatalf("new started %+v", started)
	}

	w.write(filepath.Join(repo, "main.txt"), "two\n")
	if out := w.must(w.droneIn(repo, "act", "commit", "-m", "Change main", "--why", "The fix is complete.", "main.txt")); !strings.Contains(out, "item 1 in her inbox") {
		t.Errorf("act printed %q", out)
	}
	if out := w.must(w.queen("inbox")); !strings.Contains(out, "   1  approval  "+started.Directive+"  commit on main: Change main  (drone-1)") {
		t.Errorf("the inbox printed:\n%s", out)
	}
	shown := w.must(w.queen("inbox", "1"))
	for _, want := range []string{"item 1: approval, open", "The fix is complete.", "-one", "+two", "borg answer 1 accept"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the item lacks %q:\n%s", want, shown)
		}
	}
	if out := w.must(w.queen("ls")); !strings.Contains(out, "in your inbox: 1") || !strings.Contains(out, "granted: run:echo 'a  b' c") {
		t.Errorf("ls printed:\n%s", out)
	}

	// The answer is the Queen's, from a terminal of her own.
	if out, err := w.droneIn(repo, "answer", "1", "accept").CombinedOutput(); err == nil {
		t.Errorf("a drone answered its own approval: %s", out)
	}
	if log := w.git(repo, "log", "--format=%s"); log != "first" {
		t.Fatalf("committed before she answered:\n%s", log)
	}
	if out := w.must(w.queen("answer", "1", "accept")); !strings.Contains(out, "Accepted and done. Committed:") {
		t.Errorf("answer printed %q", out)
	}
	if log := w.git(repo, "log", "--format=%s"); log != "Change main\nfirst" {
		t.Errorf("the log is:\n%s", log)
	}
	if out := w.must(w.droneIn(repo, "mail")); !strings.Contains(out, "The Queen accepted: commit on main: Change main") {
		t.Errorf("the drone's mail:\n%s", out)
	}

	// A command line reaches the vinculum as the drone's shell read it.
	if out := w.must(w.droneIn(repo, "act", "run", "--", "echo", "a  b", "c")); !strings.Contains(out, "Granted and done.") || !strings.Contains(out, "\na  b c\n") {
		t.Errorf("a granted command printed %q", out)
	}
	if out := w.must(w.droneIn(repo, "act", "run", "echo one; echo two")); !strings.Contains(out, "item 2 in her inbox") {
		t.Errorf("a command line given as one word printed %q", out)
	}
	if out := w.must(w.queen("answer", "2", "refuse", "Not", "now.")); !strings.Contains(out, "Refused") {
		t.Errorf("refuse printed %q", out)
	}

	if out := w.must(w.droneIn(repo, "ask", "queen", "Which", "port?")); !strings.Contains(out, "item 3 in the Queen's inbox") {
		t.Errorf("ask queen printed %q", out)
	}
	if out := w.must(w.droneIn(repo, "settle", "3", "8080")); !strings.Contains(out, "Item 3 is closed.") {
		t.Errorf("settle printed %q", out)
	}
	if out := w.must(w.queen("grant", started.Directive, "push", "--revoke", "run:echo 'a  b' c")); !strings.Contains(out, "granted: push") || strings.Contains(out, "run:") {
		t.Errorf("grant printed %q", out)
	}
	if out := w.must(w.queen("inbox")); !strings.Contains(out, "nothing needs you") {
		t.Errorf("the inbox printed:\n%s", out)
	}
	if out := w.must(w.queen("close", started.Directive)); !strings.Contains(out, "Closed "+started.Directive) {
		t.Errorf("close printed %q", out)
	}
	if out, err := w.droneIn(repo, "brief").CombinedOutput(); err == nil {
		t.Errorf("the drone of a closed directive still gets its brief:\n%s", out)
	}
	if out := w.must(w.queen("ls")); !strings.Contains(out, "no directives") {
		t.Errorf("ls shows a closed directive:\n%s", out)
	}
	if out := w.must(w.queen("ls", "--all")); !strings.Contains(out, started.Directive+"  closed") {
		t.Errorf("ls --all printed:\n%s", out)
	}

	// What happened.
	record := w.must(w.queen("record", started.Directive))
	for _, want := range []string{
		started.Directive + " is closed.\n",
		"  Queen\nChange main.txt\n",
		"  drone-1 started\nclaude, opus, l, high\n",
		"  item 1, approval from drone-1: commit on main: Change main\naccepted ",
		"  item 2, approval from drone-1: run: echo one; echo two\nrefused ",
		"  item 3, question from drone-1\nsettled ",
		"  drone-1 ended\nits directive is closed\n",
		"  vinculum, closed\nClosed by the Queen.\n",
	} {
		if !strings.Contains(record, want) {
			t.Errorf("borg record lacks %q:\n%s", want, record)
		}
	}
	if out, err := w.droneIn(repo, "record", started.Directive).CombinedOutput(); err == nil {
		t.Errorf("a drone read a record:\n%s", out)
	}
}

func TestGitRefusesADroneWhatIsTheQueensToAllow(t *testing.T) {
	w := newWorld(t)
	repo, other := w.project(), w.project()
	remote := filepath.Join(t.TempDir(), "remote.git")
	w.git(repo, "init", "-q", "--bare", remote)
	for _, dir := range []string{repo, other} {
		w.git(dir, "remote", "add", "origin", remote)
	}
	hooks := filepath.Join(t.TempDir(), "githooks")
	if err := githook.Write(hooks, w.bin); err != nil {
		t.Fatal(err)
	}
	// The repository's own hook goes on running.
	own := filepath.Join(repo, ".git", "hooks", "pre-commit")
	w.write(own, "#!/bin/sh\necho ran >> \"$(git rev-parse --git-dir)/own-hook\"\n")

	// drone runs a shell line the way a drone's harness does: started by
	// `borg drone-exec`, in a body that commits on branch.
	drone := func(branch, dir, line string) (string, error) {
		t.Helper()
		cmd := w.queen("drone-exec", "sh", "-c", line)
		cmd.Dir = dir
		cmd.Env = append(cmd.Env, githook.HooksEnv+"="+hooks, githook.BranchEnv+"="+branch, githook.DirsEnv+"="+repo,
			"GIT_AUTHOR_NAME=d", "GIT_AUTHOR_EMAIL=d@d", "GIT_COMMITTER_NAME=d", "GIT_COMMITTER_EMAIL=d@d")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// In the Queen's tree no branch is the drone's.
	out, err := drone("", repo, "echo two > main.txt && git commit -q -am 'By a drone'")
	if err == nil || !strings.Contains(out, "borg act commit") {
		t.Errorf("a commit on her branch ended with %v:\n%s", err, out)
	}
	if log := w.git(repo, "log", "--format=%s"); log != "first" {
		t.Fatalf("her branch moved:\n%s", log)
	}
	w.git(repo, "reset", "-q", "--hard")

	// On its own branch a drone commits freely, and the repository's own
	// hooks run.
	w.git(repo, "branch", "borg/x")
	if out, err := drone("borg/x", repo, "git checkout -q borg/x && echo two > main.txt && git commit -q -am 'By a drone'"); err != nil {
		t.Fatalf("a commit on the drone's own branch failed: %v\n%s", err, out)
	}
	if log := w.git(repo, "log", "--format=%s", "borg/x"); log != "By a drone\nfirst" {
		t.Errorf("the drone's branch holds:\n%s", log)
	}
	if ran, _ := os.ReadFile(filepath.Join(repo, ".git", "own-hook")); strings.Count(string(ran), "ran") != 2 {
		t.Errorf("the repository's own pre-commit hook ran %d times, want 2", strings.Count(string(ran), "ran"))
	}

	// Packing refs changes no branch, and deleting one does.
	w.git(repo, "branch", "side")
	if out, err := drone("borg/x", repo, "git pack-refs --all && git gc -q"); err != nil {
		t.Errorf("packing refs failed: %v\n%s", err, out)
	}
	if out, err := drone("borg/x", repo, "git branch -D side"); err == nil || !strings.Contains(out, "side is not yours to change") {
		t.Errorf("deleting another branch ended with %v:\n%s", err, out)
	}
	if branches := w.git(repo, "branch", "--list", "side"); branches == "" {
		t.Error("the other branch is gone")
	}

	// Another branch is not the drone's, and nothing is pushed.
	out, err = drone("borg/x", repo, "git branch -f main borg/x")
	if err == nil || !strings.Contains(out, "borg act land") {
		t.Errorf("moving her branch ended with %v:\n%s", err, out)
	}
	out, err = drone("borg/x", repo, "git push -q origin borg/x")
	if err == nil || !strings.Contains(out, "borg act push") {
		t.Errorf("a push ended with %v:\n%s", err, out)
	}
	if refs := w.git(remote, "for-each-ref"); refs != "" {
		t.Errorf("the remote has:\n%s", refs)
	}
	if log := w.git(repo, "log", "--format=%s", "main"); log != "first" {
		t.Errorf("her branch moved:\n%s", log)
	}

	// A hook of the repository that fails still stops the commit.
	w.write(own, "#!/bin/sh\necho 'the linter says no' >&2\nexit 1\n")
	out, err = drone("borg/x", repo, "echo three > main.txt && git commit -q -am 'Not linted'")
	if err == nil || !strings.Contains(out, "the linter says no") || strings.Contains(out, "borg:") {
		t.Errorf("a commit the repository's hook refuses ended with %v:\n%s", err, out)
	}

	// In a repository that is not part of its work a drone commits as it
	// likes, but pushes nothing either.
	if out, err := drone("", other, "echo two > main.txt && git commit -q -am 'Elsewhere'"); err != nil {
		t.Errorf("a commit in another repository failed: %v\n%s", err, out)
	}
	if out, err := drone("", other, "git push -q origin main"); err == nil || !strings.Contains(out, "borg act push") {
		t.Errorf("a push from another repository ended with %v:\n%s", err, out)
	}

	// The Queen's own git is as it was.
	w.git(repo, "reset", "-q", "--hard")
	w.git(repo, "checkout", "-q", "main")
	w.git(repo, "push", "-q", "origin", "main")
	if refs := w.git(remote, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("after her push the remote has:\n%s", refs)
	}
}
