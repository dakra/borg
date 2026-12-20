package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRex answers the rex calls a vinculum makes, for a Rex whose one tab,
// block:fake, runs nothing.
const fakeRex = `#!/bin/sh
case "$1 $2" in
  "session list") echo '{"sessions":[]}' ;;
  "block inspect") echo '{"session_id":"session:fake"}' ;;
  "block call") echo '{"records":[]}' ;;
  "block ls") echo block:fake ;;
  "new "*) echo '{"session_id":"session:fake"}' ;;
  "run "*) echo '{"block_ids":["block:fake"]}' ;;
esac
`

// world is a built borg binary, a config directory with one cube, and a fake
// rex on PATH.
type world struct {
	t    *testing.T
	bin  string
	home string
	env  []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs the borg binary")
	}
	// The commands run in the binary that is built below. Naming them here
	// links them into the test as well, so that a result is not taken from
	// the test cache after one of them changed.
	if len(commands) == 0 {
		t.Fatal("borg has no commands")
	}
	// A socket path has a short limit, and t.TempDir() is long.
	root, err := os.MkdirTemp("", "borg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	w := &world{t: t, bin: filepath.Join(root, "bin", "borg"), home: filepath.Join(root, "home")}
	if len(w.home)+len("/vinculum.sock") > maxSocketPath {
		t.Skipf("the temporary directory %s is too long for a socket", root)
	}
	if out, err := exec.Command("go", "build", "-o", w.bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "rex"), []byte(fakeRex), 0o755); err != nil {
		t.Fatal(err)
	}
	// A direnv that loads nothing stands before the Queen's own.
	if err := os.WriteFile(filepath.Join(root, "bin", "direnv"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "PATH" && name != "REX_BLOCK" && !strings.HasPrefix(name, "BORG_") {
			w.env = append(w.env, kv)
		}
	}
	w.env = append(w.env,
		"PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"BORG_CONFIG_DIR="+filepath.Join(root, "config"))
	w.must(w.queen("cube", "add", "t", w.home))
	t.Cleanup(func() { w.queen("vinculum", "stop").Run() })
	return w
}

// queen builds a borg command run from a terminal that is not a drone's.
func (w *world) queen(args ...string) *exec.Cmd {
	cmd := exec.Command(w.bin, args...)
	cmd.Env = w.env
	return cmd
}

// drone builds a borg command run from a drone's terminal of the cube.
func (w *world) drone(args ...string) *exec.Cmd {
	cmd := w.queen(args...)
	cmd.Env = append(cmd.Env,
		"BORG_SOCKET="+filepath.Join(w.home, "vinculum.sock"), "BORG_CUBE=t", "BORG_DRONE=drone-9", "REX_BLOCK=block:nine")
	return cmd
}

func (w *world) must(cmd *exec.Cmd) string {
	w.t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("borg %s: %v\n%s", strings.Join(cmd.Args[1:], " "), err, out)
	}
	return string(out)
}

func (w *world) running() bool {
	return strings.Contains(w.must(w.queen("vinculum", "status")), "runs as process")
}

func (w *world) starts() int {
	log, _ := os.ReadFile(filepath.Join(w.home, "vinculum.log"))
	return strings.Count(string(log), "listens on")
}

func TestTheCubesAsJSON(t *testing.T) {
	w := newWorld(t)
	other := filepath.Join(filepath.Dir(w.home), "other")
	w.must(w.queen("cube", "add", "other", other))
	var got struct {
		Config string
		Cubes  []struct {
			Name, Home string
			Default    bool
		}
	}
	if err := json.Unmarshal([]byte(w.must(w.queen("cube", "ls", "--json"))), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Cubes) != 2 || got.Cubes[0].Name != "other" || got.Cubes[0].Home != other || got.Cubes[0].Default ||
		got.Cubes[1].Name != "t" || !got.Cubes[1].Default {
		t.Errorf("the cubes are %+v", got.Cubes)
	}
	if want := filepath.Join(filepath.Dir(w.home), "config"); got.Config != want {
		t.Errorf("borg's config directory is listed as %q, and is %s", got.Config, want)
	}
}

func TestTwoCommandsStartOneVinculum(t *testing.T) {
	w := newWorld(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { w.must(w.queen("ls")) })
	}
	wg.Wait()
	if !w.running() || w.starts() != 1 {
		t.Errorf("running: %v, vinculums that came up: %d", w.running(), w.starts())
	}
}

func TestACommandSaysWhyTheVinculumDidNotStart(t *testing.T) {
	w := newWorld(t)
	// The log holds an error of an earlier start.
	w.write(filepath.Join(w.home, "vinculum.log"), "borg: the vinculum of cube t already runs\n")
	// The command runs where rex is not on PATH, as in an Emacs that was
	// not started from a Rex terminal.
	cmd := w.queen("ls")
	cmd.Env = onPath(w.env, t.TempDir())
	if out, err := cmd.CombinedOutput(); err == nil || string(out) != "borg: the vinculum did not start: the rex binary is not on PATH\n" {
		t.Errorf("borg ls ended with %v and printed %q", err, out)
	}
	if w.running() {
		t.Error("a vinculum runs")
	}
}

func TestStopThenACommandAtOnce(t *testing.T) {
	w := newWorld(t)
	w.must(w.queen("ls"))
	watch := w.queen("watch")
	var watched bytes.Buffer
	watch.Stderr = &watched
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the stream is open

	w.must(w.queen("vinculum", "stop"))
	w.must(w.queen("ls"))
	if w.starts() != 2 {
		t.Errorf("vinculums that came up: %d, want 2", w.starts())
	}
	if err := watch.Wait(); err == nil || !strings.Contains(watched.String(), "ended the stream") {
		t.Errorf("watch ended with %v: %s", err, watched.String())
	}
}

func TestAHookNeverFailsOrStalls(t *testing.T) {
	w := newWorld(t)

	// No vinculum, and none that the hook could start.
	hook := w.queen("hook", "claude", "start")
	hook.Env = append(hook.Env, "BORG_SOCKET=/nonexistent/vinculum.sock", "BORG_DRONE=drone-9", "REX_BLOCK=block:nine")
	hook.Stdin = strings.NewReader(`{"source":"startup"}`)
	began := time.Now()
	if out := w.must(hook); out != "" {
		t.Errorf("the hook printed %q", out)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("the hook took %v without a vinculum", took)
	}

	// A drone's hook starts its cube's vinculum when that is down, and
	// input that is not JSON is still an event.
	if w.running() {
		t.Fatal("the vinculum runs before any command needed it")
	}
	hook = w.drone("hook", "claude", "prompt")
	hook.Stdin = strings.NewReader("not json")
	if out := w.must(hook); out != "" {
		t.Errorf("the hook of an unknown drone printed %q", out)
	}
	if !w.running() {
		t.Error("the drone's hook did not start the vinculum")
	}
}

func TestTheQueensLocalCommandsAreRefusedInADrone(t *testing.T) {
	w := newWorld(t)
	w.must(w.queen("ls"))
	for _, args := range [][]string{
		{"cube", "add", "other", filepath.Join(filepath.Dir(w.home), "other")},
		{"cube", "default", "t"},
		{"cube", "ls"},
		{"vinculum", "stop"},
		{"vinculum", "status"},
		{"vinculum"},
		{"ls", "--cube", "t"},
	} {
		out, err := w.drone(args...).CombinedOutput()
		if err == nil {
			t.Errorf("borg %s from a drone succeeded: %s", strings.Join(args, " "), out)
		}
	}
	if !w.running() {
		t.Error("a drone stopped the vinculum")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(w.home), "other")); err == nil {
		t.Error("a drone created a cube")
	}
}

func TestASecondVinculumYieldsToOneThatAnswers(t *testing.T) {
	w := newWorld(t)
	w.must(w.queen("ls"))
	began := time.Now()
	out, err := w.queen("vinculum").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already runs") {
		t.Errorf("a second vinculum ended with %v: %s", err, out)
	}
	if took := time.Since(began); took > lockWait-500*time.Millisecond {
		t.Errorf("a second vinculum took %v to yield", took)
	}
	if !w.running() {
		t.Error("the first vinculum is gone")
	}
}
