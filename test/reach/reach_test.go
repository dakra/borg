//go:build rex

// Package reach checks with real Rex servers that drones run on another
// machine. The other machine is a second Rex server on this one, with a home
// directory of its own, that the test starts and stops. A drone there reaches
// the vinculum through the socket Rex forwards, and the vinculum works in the
// directories there through `borg link`. The drones run the stand-in harness
// of test/fakeharness. What opens in the Rex server of this machine is in
// sessions named after a cube of the test's own, which are killed at the end.
//
// Run it with `make reach`.
package reach

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
)

var w world

type world struct {
	dir  string   // holds everything the test writes
	cube string   // the cube of the test
	env  []string // the Queen's environment, outside Rex
	far  string   // the other machine, as Rex is told to reach it
	home string   // the home directory there
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) (code int) {
	fail := func(what string, err error, out []byte) int {
		fmt.Fprintf(os.Stderr, "reach: %s: %v\n%s", what, err, out)
		return 1
	}
	if _, err := exec.LookPath("rex"); err != nil {
		return fail("the rex binary is not on PATH", err, nil)
	}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return fail("the temporary directory", err, nil)
	}
	w.cube = fmt.Sprintf("rt%d", os.Getpid())
	w.dir = filepath.Join(tmp, "b"+w.cube)
	w.home = filepath.Join(w.dir, "h")
	// The path of a socket has a short limit, and Rex forwards the
	// vinculum's to a path below the home directory there.
	if socket := filepath.Join(w.home, ".borg", w.cube, "vinculum.sock"); len(socket) > 100 {
		return fail("the temporary directory is too long for the socket "+socket, fmt.Errorf("set TMPDIR to a shorter one"), nil)
	}
	for _, dir := range []string{w.home, filepath.Join(w.dir, "work"), filepath.Join(w.dir, "there")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail("mkdir", err, nil)
		}
	}
	// Last of all, when the vinculum and the server have stopped.
	defer func() {
		if code == 0 {
			os.RemoveAll(w.dir)
		} else {
			fmt.Fprintf(os.Stderr, "reach: what the drones saw is in %s\n", filepath.Join(w.dir, "bin", "log"))
		}
	}()
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "REX_BLOCK" && !strings.HasPrefix(name, "BORG_") {
			env = append(env, kv)
		}
	}
	w.env = append(slices.Clone(env),
		"BORG_CONFIG_DIR="+filepath.Join(w.dir, "config"),
		"BORG_FAKE_HARNESS="+filepath.Join(w.dir, "bin", "fakeharness"),
	)
	for bin, pkg := range map[string]string{"borg": "github.com/dakra/borg/cmd/borg", "fakeharness": "github.com/dakra/borg/test/fakeharness"} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(w.dir, "bin", bin), pkg).CombinedOutput(); err != nil {
			return fail("build "+pkg, err, out)
		}
	}
	// No body of the test runs a real harness: the stand-in is the only
	// subscription there is.
	if err := os.MkdirAll(filepath.Join(w.dir, "config"), 0o755); err != nil {
		return fail("the config directory", err, nil)
	}
	if err := os.WriteFile(filepath.Join(w.dir, "config", "subscriptions.toml"), []byte("[[subscription]]\nname = \"stand-in\"\nharness = \"fake\"\nvendor = \"none\"\nmodels = { s = \"x\", m = \"x\", l = \"x\", xl = \"x\" }\n"), 0o644); err != nil {
		return fail("the subscriptions", err, nil)
	}

	// The other machine: a Rex server whose terminals have another home.
	w.far = "unix://" + filepath.Join(w.dir, "rex.sock")
	server := exec.Command("rex", "server", "run", "--listen", w.far, "--state-dir", filepath.Join(w.dir, "state"),
		"--restore=false", "--autostart=false")
	server.Env = append(slices.Clone(env), "HOME="+w.home)
	var said bytes.Buffer
	server.Stdout, server.Stderr = &said, &said
	if err := server.Start(); err != nil {
		return fail("the second Rex server", err, nil)
	}
	defer func() {
		for _, session := range sessions(farRex("session", "list", "--json")) {
			farRex("kill", session).Run()
		}
		// Rex finds the server to stop below its home directory.
		stop := farRex("server", "stop")
		stop.Env = server.Env
		stop.Run()
		ended := make(chan struct{})
		go func() { server.Wait(); close(ended) }()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			server.Process.Kill()
			<-ended
		}
	}()
	for began := time.Now(); farRex("session", "list", "--json").Run() != nil; time.Sleep(100 * time.Millisecond) {
		if time.Since(began) > 20*time.Second {
			return fail("the second Rex server does not answer", nil, said.Bytes())
		}
	}

	if out, err := w.borg("", "cube", "add", w.cube, filepath.Join(w.dir, "cube")); err != nil {
		return fail("cube add", err, []byte(out))
	}
	defer func() {
		w.borg("", "vinculum", "stop")
		for _, session := range sessions(exec.Command("rex", "session", "list", "--json")) {
			exec.Command("rex", "kill", session).Run()
		}
	}()

	return m.Run()
}

// farRex builds a rex command for the server of the other machine.
func farRex(args ...string) *exec.Cmd {
	return exec.Command("rex", append([]string{"--autostart=false", "-S", w.far}, args...)...)
}

// sessions returns the sessions of the test's cube that a `rex session
// list --json` command lists.
func sessions(list *exec.Cmd) []string {
	out, err := list.Output()
	if err != nil {
		return nil
	}
	var listed struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	json.Unmarshal(out, &listed)
	var ids []string
	for _, s := range listed.Sessions {
		if s.Label == "borg-"+w.cube || strings.HasPrefix(s.Label, "borg-"+w.cube+"-") {
			ids = append(ids, s.ID)
		}
	}
	return ids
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

// start has the Queen start a directive with a drone that follows the
// given lines.
func start(t *testing.T, lines []string, args ...string) api.Started {
	t.Helper()
	out, err := w.borg(strings.Join(lines, "\n"), append(append([]string{"new", "--harness", "fake"}, args...), "--json", "-")...)
	if err != nil {
		t.Fatalf("borg new: %v\n%s", err, out)
	}
	var started api.Started
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("borg new printed %q", out)
	}
	return started
}

// directive returns a directive as `borg ls` lists it, closed or not.
func directive(t *testing.T, id string) api.Directive {
	t.Helper()
	out, err := w.borg("", "ls", "--all", "--json")
	if err != nil {
		t.Fatalf("borg ls: %v\n%s", err, out)
	}
	var l api.Listing
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatalf("borg ls printed %q", out)
	}
	for _, d := range l.Directives {
		if d.ID == id {
			return d
		}
	}
	return api.Directive{}
}

// question returns the question of a directive that waits in the Queen's
// inbox, if one does.
func question(t *testing.T, directive string) (api.Item, bool) {
	t.Helper()
	out, err := w.borg("", "inbox", "--json")
	if err != nil {
		t.Fatalf("borg inbox: %v\n%s", err, out)
	}
	var inbox api.Inbox
	json.Unmarshal([]byte(out), &inbox)
	for _, item := range inbox.Items {
		if item.Directive == directive && item.Kind == "question" {
			return item, true
		}
	}
	return api.Item{}, false
}

// saw is what a drone logged.
func saw(drone string) string {
	b, _ := os.ReadFile(filepath.Join(w.dir, "bin", "log", drone+".log"))
	return string(b)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// gate returns a line that keeps a drone busy until the gate is opened, and
// the function that opens it.
func gate(t *testing.T, name string) (line string, open func()) {
	path := filepath.Join(w.dir, name+".open")
	return "do: until [ -e " + path + " ]; do sleep 0.1; done", func() {
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// A drone on another machine runs in the Rex server there, with the home
// directory there, and exchanges mail with the Queen as any drone does.
func TestADroneOnAnotherMachine(t *testing.T) {
	where := filepath.Join(w.dir, "where.txt")
	top := start(t, []string{
		`do: echo "$HOME $BORG_SOCKET" > ` + where,
		"do: borg ask queen which-machine-is-this",
	}, "--host", w.far, "--dir", filepath.Join(w.dir, "there"), "--name", "there")
	if top.Host != w.far {
		t.Errorf("the drone was started on %q", top.Host)
	}
	if there := sessions(farRex("session", "list", "--json")); !slices.Contains(there, top.RexSession) {
		t.Errorf("the Rex server there has the sessions %q, and the drone is in %s", there, top.RexSession)
	}
	if here := sessions(exec.Command("rex", "session", "list", "--json")); slices.Contains(here, top.RexSession) {
		t.Errorf("the drone's session %s is in the Rex server of this machine", top.RexSession)
	}
	if d := directive(t, top.Directive); d.Host != w.far || len(d.Drones) != 1 || d.Drones[0].Host != w.far {
		t.Errorf("the directive is listed as %+v", d)
	}
	if out, _ := w.borg("", "ls"); !strings.Contains(out, " on "+w.far) {
		t.Errorf("borg ls does not say where the directive is:\n%s", out)
	}

	var item api.Item
	eventually(t, "the drone's question is in the inbox", func() (ok bool) {
		item, ok = question(t, top.Directive)
		return ok
	})
	got, err := os.ReadFile(where)
	if want := w.home + " " + filepath.Join(w.home, ".borg", w.cube, "vinculum.sock") + "\n"; err != nil || string(got) != want {
		t.Errorf("the drone's home and socket are %q, %v, want %q", got, err, want)
	}
	// The cube's directory there, and the socket in it, are the account's
	// alone.
	for path, want := range map[string]os.FileMode{
		filepath.Join(w.home, ".borg", w.cube):                  0o700,
		filepath.Join(w.home, ".borg", w.cube, "vinculum.sock"): 0o600,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s has the mode %v, %v, want %v", path, info.Mode().Perm(), err, want)
		}
	}
	if out, err := w.borg("", "answer", fmt.Sprint(item.ID), "the-far-one"); err != nil {
		t.Fatalf("borg answer: %v\n%s", err, out)
	}
	eventually(t, "the answer is typed into the terminal there", func() bool {
		return strings.Contains(saw(top.Drone), "the-far-one")
	})
}

// A request to an area on another machine is worked on there, in a worktree
// of the area's project, and its branch lands there.
func TestWorkForAnAreaOnAnotherMachine(t *testing.T) {
	repo := filepath.Join(w.dir, "repo")
	os.MkdirAll(repo, 0o755)
	git(t, repo, "init", "-q", "-b", "main")
	for name, value := range map[string]string{"user.name": "Queen", "user.email": "queen@cube", "commit.gpgsign": "false"} {
		git(t, repo, "config", name, value)
	}
	os.WriteFile(filepath.Join(repo, "main.txt"), []byte("one\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "first")
	area := filepath.Join(w.dir, "cube", "areas", "yonder")
	os.MkdirAll(area, 0o755)
	header := fmt.Sprintf("+++\ndescription = \"What is there\"\nhost = %q\nprojects = [%q]\n+++\n", w.far, repo)
	if err := os.WriteFile(filepath.Join(area, "area.md"), []byte(header), 0o644); err != nil {
		t.Fatal(err)
	}

	// The asker reads the name of the directive it requested from a file,
	// which is written before the report can arrive.
	child, named := filepath.Join(w.dir, "child.txt"), filepath.Join(w.dir, "requested")
	wait, open := gate(t, "report")
	os.WriteFile(child, []byte(strings.Join([]string{
		"do: echo new > new.txt",
		"do: git add new.txt && git -c user.name=d -c user.email=d@d commit -q -m 'Add new'",
		wait,
		"do: borg report it-is-built",
	}, "\n")+"\n"), 0o644)
	top := start(t, []string{
		"after 1 reports: borg act land $(cat " + named + ") && borg close $(cat " + named + ")",
		"do: borg request yonder --workspace worktree --name a < " + child,
	}, "--dir", filepath.Join(w.dir, "work"), "--name", "build", "--grant", "land")
	var requested api.Directive
	eventually(t, "the requested directive is listed", func() bool {
		out, _ := w.borg("", "ls", "--json")
		var l api.Listing
		json.Unmarshal([]byte(out), &l)
		for _, d := range l.Directives {
			if d.Parent == top.Directive {
				requested = d
			}
		}
		return requested.ID != ""
	})
	tree := filepath.Join(repo, ".borg", "worktrees", requested.ID)
	if requested.Host != w.far || requested.Dir != tree {
		t.Errorf("the requested directive is worked on in %s on %q", requested.Dir, requested.Host)
	}
	if err := os.WriteFile(named, []byte(requested.ID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	open()

	eventually(t, "the requested directive is closed", func() bool {
		return directive(t, requested.ID).State == "closed"
	})
	if log := git(t, repo, "log", "--format=%s"); log != "Add new\nfirst" {
		t.Errorf("after the landing the log there is:\n%s\n%s", log, saw(top.Drone))
	}
	if _, err := os.Stat(tree); err == nil {
		t.Errorf("the worktree %s is still there", tree)
	}
	if top.Host != "" {
		t.Errorf("the asker runs on %q", top.Host)
	}
}

// The far end of a link ends, and the vinculum restarts: what is next asked
// of the machine sets the link up again, and a drone there reaches the
// vinculum that runs now.
func TestTheLinkIsSetUpAgain(t *testing.T) {
	there := filepath.Join(w.dir, "there")
	wait, open := gate(t, "restart")
	stays := start(t, []string{wait, "do: borg ask queen after-the-restart"}, "--host", w.far, "--dir", there, "--name", "stays")

	exec.Command("pkill", "-f", filepath.Join(w.home, ".borg", w.cube, "bin")+"/.*/borg link").Run()
	began := time.Now()
	again := start(t, []string{"do: true"}, "--host", w.far, "--dir", there, "--name", "again")
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("a drone after the link ended took %s to start", took)
	}
	eventually(t, "the drone started after the link ended has its brief", func() bool {
		return strings.Contains(saw(again.Drone), "prompt ")
	})

	if out, err := w.borg("", "vinculum", "stop"); err != nil {
		t.Fatalf("borg vinculum stop: %v\n%s", err, out)
	}
	if d := directive(t, stays.Directive); len(d.Drones) != 1 || d.Drones[0].Host != w.far {
		t.Fatalf("after the restart the directive is listed as %+v", d)
	}
	open()
	eventually(t, "the drone's question reaches the vinculum that runs now", func() bool {
		_, ok := question(t, stays.Directive)
		return ok
	})
}
