//go:build rex

// Package delivery checks in real Rex terminals that mail reaches drones in
// each of the three ways, that nothing is typed where the Queen is, and that
// a drone's git refuses what is the Queen's to allow. The drones run the
// stand-in harness of test/fakeharness. Their tabs open in Rex sessions named
// after a cube of the test's own, which are killed at the end.
//
// Run it with `make delivery`, and many rounds with `make delivery ROUNDS=100`.
package delivery

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
)

var w world

type world struct {
	dir  string // holds everything the test writes
	cube string
	env  []string // the Queen's environment, outside Rex

	mu     sync.Mutex
	events []api.Event
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	if _, err := exec.LookPath("rex"); err != nil {
		fmt.Fprintln(os.Stderr, "delivery: the rex binary is not on PATH")
		return 1
	}
	dir, err := os.MkdirTemp("", "bdt")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	w.dir = dir
	w.cube = fmt.Sprintf("dt%d", os.Getpid())
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "REX_BLOCK" && !strings.HasPrefix(name, "BORG_") {
			w.env = append(w.env, kv)
		}
	}
	w.env = append(w.env,
		"BORG_CONFIG_DIR="+filepath.Join(dir, "config"),
		"BORG_FAKE_HARNESS="+filepath.Join(dir, "bin", "fakeharness"),
	)

	for bin, pkg := range map[string]string{"borg": "github.com/dakra/borg/cmd/borg", "fakeharness": "github.com/dakra/borg/test/fakeharness"} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "bin", bin), pkg).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build %s: %v\n%s", pkg, err, out)
			return 1
		}
	}
	os.MkdirAll(filepath.Join(dir, "work"), 0o755)
	// No body of the test runs a real harness: the stand-in is the only
	// subscription there is.
	os.MkdirAll(filepath.Join(dir, "config"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "config", "subscriptions.toml"), []byte("[[subscription]]\nname = \"stand-in\"\nharness = \"fake\"\nvendor = \"none\"\nmodels = { s = \"x\", m = \"x\", l = \"x\", xl = \"x\" }\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if out, err := w.borg("", "cube", "add", w.cube, filepath.Join(dir, "cube")); err != nil {
		fmt.Fprintf(os.Stderr, "cube add: %v\n%s", err, out)
		return 1
	}
	for _, area := range []string{"alpha", "beta"} {
		path := filepath.Join(dir, "cube", "areas", area)
		os.MkdirAll(path, 0o755)
		os.WriteFile(filepath.Join(path, "area.md"), []byte("+++\ndescription = \"The area "+area+"\"\n+++\n"), 0o644)
	}

	watch := exec.Command(filepath.Join(dir, "bin", "borg"), "watch", "--json")
	watch.Env = w.env
	stream, _ := watch.StdoutPipe()
	if err := watch.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	go func() {
		lines := bufio.NewScanner(stream)
		for lines.Scan() {
			var e api.Event
			if json.Unmarshal(lines.Bytes(), &e) == nil {
				w.mu.Lock()
				w.events = append(w.events, e)
				w.mu.Unlock()
			}
		}
	}()

	code := m.Run()

	w.borg("", "vinculum", "stop")
	watch.Process.Kill()
	watch.Wait()
	for _, session := range w.sessions() {
		exec.Command("rex", "kill", session).Run()
	}
	if code == 0 {
		os.RemoveAll(dir)
	} else {
		fmt.Fprintf(os.Stderr, "delivery: what the drones saw is in %s\n", filepath.Join(dir, "bin", "log"))
	}
	return code
}

// borg runs the Queen's borg, outside Rex, and returns what it printed.
func (w *world) borg(stdin string, args ...string) (string, error) {
	cmd := exec.Command(filepath.Join(w.dir, "bin", "borg"), args...)
	cmd.Env = w.env
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out) + stderr.String(), err
	}
	return string(out), nil
}

// sessions lists the Rex sessions the cube's drones opened.
func (w *world) sessions() []string {
	out, err := exec.Command("rex", "session", "list", "--json").Output()
	if err != nil {
		return nil
	}
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	json.Unmarshal(out, &list)
	var ids []string
	for _, s := range list.Sessions {
		if s.Label == "borg-"+w.cube || strings.HasPrefix(s.Label, "borg-"+w.cube+"-") {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// woken counts the wake lines the vinculum typed for a directive.
func (w *world) woken(directive string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, e := range w.events {
		if e.Kind == "drone.woken" && e.Directive == directive {
			n++
		}
	}
	return n
}

// round is one test's corner of the world: its files, and the directive the
// Queen starts in it.
type round struct {
	t   *testing.T
	dir string
	top api.Started
}

func newRound(t *testing.T) *round {
	t.Helper()
	t.Parallel()
	dir, err := os.MkdirTemp(w.dir, "round")
	if err != nil {
		t.Fatal(err)
	}
	return &round{t: t, dir: dir}
}

// file writes a file of the round and returns its path.
func (r *round) file(name string, lines ...string) string {
	r.t.Helper()
	path := filepath.Join(r.dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return path
}

// gate returns a line that keeps a drone busy until the gate is opened, and
// the function that opens it.
func (r *round) gate(name string) (line string, open func()) {
	path := filepath.Join(r.dir, name+".open")
	return "do: until [ -e " + path + " ]; do sleep 0.1; done", func() {
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
}

// start has the Queen start the round's directive, with a drone that
// follows the given lines.
func (r *round) start(lines ...string) {
	r.t.Helper()
	r.startIn(filepath.Join(w.dir, "work"), lines...)
}

// startIn is start for a drone that works in dir.
func (r *round) startIn(dir string, lines ...string) {
	r.t.Helper()
	out, err := w.borg(strings.Join(lines, "\n"), "new", "--harness", "fake", "--dir", dir,
		"--name", filepath.Base(r.dir), "--json", "-")
	if err != nil {
		r.t.Fatalf("borg new: %v\n%s", err, out)
	}
	if err := json.Unmarshal([]byte(out), &r.top); err != nil {
		r.t.Fatalf("borg new printed %q", out)
	}
	r.t.Cleanup(r.close)
}

// close closes the round's tabs.
func (r *round) close() {
	for _, d := range r.directives() {
		for _, dr := range d.Drones {
			exec.Command("rex", "block", "close", "-s", dr.RexSession, dr.RexBlock).Run()
		}
	}
}

// directives lists the round's directive and those requested under it, the
// round's own first.
func (r *round) directives() []api.Directive {
	r.t.Helper()
	out, err := w.borg("", "ls", "--json")
	if err != nil {
		r.t.Fatalf("borg ls: %v\n%s", err, out)
	}
	var l api.Listing
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		r.t.Fatalf("borg ls printed %q", out)
	}
	var mine []api.Directive
	for _, d := range l.Directives {
		switch {
		case d.ID == r.top.Directive:
			mine = append(mine, d)
		case len(mine) > 0 && d.Depth > 1:
			mine = append(mine, d)
		case len(mine) > 0:
			return mine
		}
	}
	return mine
}

func (r *round) topDirective() api.Directive {
	r.t.Helper()
	ds := r.directives()
	if len(ds) == 0 {
		r.t.Fatalf("%s is not listed", r.top.Directive)
	}
	return ds[0]
}

// atRest reports whether the round's drone has ended its turn.
func (r *round) atRest() bool {
	d := r.topDirective()
	return len(d.Drones) == 1 && d.Drones[0].Status == "done" && d.Drones[0].Activity == "idle"
}

// saw returns the lines of a drone's log that start with the given word:
// prompt, attached, handed, ran.
func saw(drone, word string) []string {
	b, _ := os.ReadFile(filepath.Join(w.dir, "bin", "log", drone+".log"))
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if _, rest, ok := strings.Cut(line, " "); ok && strings.HasPrefix(rest, word+" ") {
			out = append(out, rest)
		}
	}
	return out
}

func count(lines []string, text string) int {
	n := 0
	for _, line := range lines {
		n += strings.Count(line, text)
	}
	return n
}

func (r *round) eventually(what string, ok func() bool) {
	r.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting until %s\n%s", what, r.seen())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// seen is what the round's drone logged, for a failure message.
func (r *round) seen() string {
	b, _ := os.ReadFile(filepath.Join(w.dir, "bin", "log", r.top.Drone+".log"))
	return fmt.Sprintf("%s saw:\n%s", r.top.Drone, b)
}

// screen is what the terminal of the round's drone shows.
func (r *round) screen() string {
	d := r.topDirective()
	if len(d.Drones) == 0 {
		return ""
	}
	out, _ := exec.Command("rex", "capture", "-s", d.Drones[0].RexSession, "-b", d.Drones[0].RexBlock, "--trim").Output()
	return string(out)
}

const wakeLine = "Mail from the collective is attached to this prompt."

// A report that arrives while its asker works is handed over when the
// asker's turn ends. One that arrives while the asker rests is typed for:
// the wake line is typed once, and the prompt hook attaches the report.
func TestABusyDroneGetsMailAtTheEndOfItsTurnAndARestingOneIsWoken(t *testing.T) {
	r := newRound(t)
	busy, release := r.gate("top")
	hold, releaseBeta := r.gate("beta")
	alpha := r.file("alpha.txt", "do: borg report alpha-is-done")
	beta := r.file("beta.txt", hold, "do: borg report beta-is-done")
	r.start(
		"after 2 reports: borg report both-are-done",
		"do: borg request alpha --workspace none --name a < "+alpha,
		"do: borg request beta --workspace none --name b < "+beta,
		busy,
	)
	top := r.top.Drone

	r.eventually("alpha's report waits for the working drone", func() bool { return r.topDirective().Waiting == 1 })
	if n := w.woken(r.top.Directive); n != 0 {
		t.Fatalf("a working drone was typed to %d times", n)
	}
	release()
	r.eventually("the stop hook hands alpha's report over", func() bool { return count(saw(top, "handed"), "alpha-is-done") == 1 })
	r.eventually("the drone rests", r.atRest)
	if n := w.woken(r.top.Directive); n != 0 {
		t.Fatalf("the drone was typed to %d times for mail its stop hook handed over", n)
	}

	releaseBeta()
	r.eventually("the prompt hook attaches beta's report", func() bool { return count(saw(top, "attached"), "beta-is-done") == 1 })
	r.eventually("the drone reports", func() bool { return r.topDirective().State == "delivered" })
	r.eventually("the drone rests again", r.atRest)

	if n := w.woken(r.top.Directive); n != 1 {
		t.Errorf("the wake line was typed %d times, want once", n)
	}
	prompts := saw(top, "prompt")
	if len(prompts) != 2 || !strings.Contains(prompts[1], wakeLine) {
		t.Errorf("the drone was prompted with %q", prompts)
	}
	all := append(saw(top, "handed"), saw(top, "attached")...)
	for _, report := range []string{"alpha-is-done", "beta-is-done"} {
		if n := count(all, report); n != 1 {
			t.Errorf("the report %s reached the drone %d times", report, n)
		}
	}
	if d := r.topDirective(); d.Waiting != 0 {
		t.Errorf("%d messages still wait", d.Waiting)
	}
	if t.Failed() {
		t.Log(r.seen())
	}
}

// Nothing is typed into the terminal the Queen is in: mail for its drone
// waits until she leaves.
func TestNothingIsTypedWhereTheQueenIs(t *testing.T) {
	r := newRound(t)
	hold, releaseAlpha := r.gate("alpha")
	alpha := r.file("alpha.txt", hold, "do: borg report alpha-is-done")
	r.start("do: borg request alpha --workspace none --name a < " + alpha)
	top := r.top.Drone
	r.eventually("the drone rests", r.atRest)

	if out, err := w.borg("", "presence", r.top.RexBlock); err != nil {
		t.Fatalf("borg presence: %v\n%s", err, out)
	}
	releaseAlpha()
	r.eventually("alpha's report waits", func() bool { return r.topDirective().Waiting == 1 })
	time.Sleep(3 * time.Second) // more than one of the vinculum's delivery rounds
	if n := w.woken(r.top.Directive); n != 0 {
		t.Errorf("with the Queen in the terminal, the wake line was typed %d times", n)
	}
	if prompts := saw(top, "prompt"); len(prompts) != 1 {
		t.Errorf("with the Queen in the terminal, the drone was prompted with %q", prompts)
	}
	if screen := r.screen(); strings.Contains(screen, wakeLine) {
		t.Errorf("the terminal the Queen is in shows the wake line:\n%s", screen)
	}
	if d := r.topDirective(); d.Waiting != 1 {
		t.Errorf("%d messages wait, want 1", d.Waiting)
	}

	if out, err := w.borg("", "presence", "--none"); err != nil {
		t.Fatalf("borg presence: %v\n%s", err, out)
	}
	r.eventually("the report is attached once she left", func() bool { return count(saw(top, "attached"), "alpha-is-done") == 1 })
	r.eventually("the drone rests again", r.atRest)
	if n := w.woken(r.top.Directive); n != 1 {
		t.Errorf("the wake line was typed %d times, want once", n)
	}
	if t.Failed() {
		t.Log(r.seen())
	}
}

// A question to a drone that works is answered by a clone of it, and the
// drone itself is left alone.
func TestAWorkingDroneIsAskedThroughAClone(t *testing.T) {
	r := newRound(t)
	busy, release := r.gate("top")
	answer := filepath.Join(r.dir, "answer.txt")
	question := r.file("question.txt", "What is the state of the work?", "do: borg reply the-clone-answers")
	alpha := r.file("alpha.txt",
		"do: borg ask asker < "+question+" > "+answer+" 2>&1",
		"do: borg report alpha-is-done",
	)
	r.start(
		"do: borg request alpha --workspace none --name a < "+alpha,
		busy,
	)
	top := r.top.Drone

	r.eventually("the question is answered", func() bool {
		b, _ := os.ReadFile(answer)
		return strings.Contains(string(b), "the-clone-answers")
	})
	b, _ := os.ReadFile(answer)
	if by, _, _ := strings.Cut(string(b), " answers:"); by == top || !strings.HasPrefix(by, "drone-") {
		t.Errorf("the question was answered by %q:\n%s", by, b)
	}
	r.eventually("alpha's report waits for the working drone", func() bool { return r.topDirective().Waiting == 1 })
	release()
	r.eventually("the stop hook hands alpha's report over", func() bool { return count(saw(top, "handed"), "alpha-is-done") == 1 })
	r.eventually("the drone rests", r.atRest)
	if seen := append(saw(top, "handed"), saw(top, "attached")...); count(seen, "question") != 0 {
		t.Errorf("the working drone got the question itself: %q", seen)
	}
	if prompts := saw(top, "prompt"); len(prompts) != 1 {
		t.Errorf("the drone was prompted with %q", prompts)
	}
	r.eventually("the clone's tab closes", func() bool {
		for _, d := range r.directives() {
			for _, dr := range d.Drones {
				if dr.Question != 0 {
					return false
				}
			}
		}
		return true
	})
	if t.Failed() {
		t.Log(r.seen())
	}
}

// git runs git as the Queen does, and returns what it printed.
func (r *round) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// In its own shell a drone's git refuses a push and a commit on the Queen's
// branch. The commit it asks the vinculum for is made when she accepts it.
func TestADronesGitRefusesWhatIsTheQueensToAllow(t *testing.T) {
	r := newRound(t)
	repo, remote := filepath.Join(r.dir, "repo"), filepath.Join(r.dir, "remote.git")
	os.MkdirAll(repo, 0o755)
	r.git(repo, "init", "-q", "-b", "main")
	for name, value := range map[string]string{"user.name": "Queen", "user.email": "queen@cube", "commit.gpgsign": "false"} {
		r.git(repo, "config", name, value)
	}
	os.WriteFile(filepath.Join(repo, "main.txt"), []byte("one\n"), 0o644)
	r.git(repo, "add", "-A")
	r.git(repo, "commit", "-q", "-m", "first")
	r.git(repo, "init", "-q", "--bare", remote)
	r.git(repo, "remote", "add", "origin", remote)

	r.startIn(repo,
		"do: echo two > main.txt",
		"do: git -c user.name=d -c user.email=d@d commit -q -am 'By a drone'",
		"do: git push -q origin main",
		"do: borg act commit -m 'Change main' --why 'It is done.' main.txt",
	)
	r.eventually("the drone has ended its turn", r.atRest)
	seen := r.seen()
	for _, want := range []string{"borg act commit -m MESSAGE FILE", "borg act push", "in her inbox"} {
		if !strings.Contains(seen, want) {
			t.Errorf("the drone did not see %q\n%s", want, seen)
		}
	}
	if log := r.git(repo, "log", "--format=%s"); log != "first" {
		t.Fatalf("the Queen's branch moved:\n%s", log)
	}
	if refs := r.git(remote, "for-each-ref"); refs != "" {
		t.Fatalf("something was pushed:\n%s", refs)
	}

	out, err := w.borg("", "inbox", "--json")
	if err != nil {
		t.Fatalf("borg inbox: %v\n%s", err, out)
	}
	var inbox api.Inbox
	json.Unmarshal([]byte(out), &inbox)
	var item api.Item
	for _, i := range inbox.Items {
		if i.Directive == r.top.Directive {
			item = i
		}
	}
	if item.Kind != "approval" || item.Title != "commit on main: Change main" {
		t.Fatalf("the inbox holds %+v for the round", inbox.Items)
	}
	if out, err := w.borg("", "answer", fmt.Sprint(item.ID), "accept"); err != nil || !strings.Contains(out, "Accepted and done") {
		t.Fatalf("borg answer: %v\n%s", err, out)
	}
	if log := r.git(repo, "log", "--format=%s"); log != "Change main\nfirst" {
		t.Errorf("after her answer the log is:\n%s", log)
	}
	// What became of it reaches the drone as mail.
	r.eventually("the drone hears what became of its request", func() bool {
		return strings.Contains(r.seen(), "The Queen accepted: commit on main: Change main")
	})
}
