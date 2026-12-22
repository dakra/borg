package vinculum

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

func init() {
	// A poll that waits holds up the end of a test's server.
	linkHold = 50 * time.Millisecond
}

// set gives a setting of the links another value for the rest of a test.
func set(t *testing.T, setting *time.Duration, value time.Duration) {
	was := *setting
	*setting = value
	t.Cleanup(func() { *setting = was })
}

// farRex stands in for the Rex server of another machine. In the tests that
// machine is this one: its home directory is a directory of the test's, and
// the `borg link` it is asked to start runs in the test itself.
type farRex struct {
	*fakeRex
	first int           // its blocks are numbered from here on
	home  string        // the home directory there
	url   func() string // of the vinculum under test

	fmu      sync.Mutex
	asked    int                           // how often a session was asked for
	copies   []string                      // FROM -> TO, as they were named
	forwards []string                      // THERE -> HERE
	gones    []chan struct{}               // of the forwards: closed when one has ended
	links    map[string]context.CancelFunc // by block: ends the `borg link` in it
	quiet    map[string]bool               // by block: its `borg link` no longer gets through
	mute     bool                          // what came of an operation does not get through
	hold     chan struct{}                 // when set: the machine is prepared once it is closed
	lives    int                           // how often the live blocks were asked for
	ops      []machine.Op                  // what the links were given to do
	away     error                         // set while the machine does not answer
}

// reach returns the Rex server of another machine, as Server.Reach.
func (c *cube) reach(host string) Reach {
	if f := c.fars[host]; f != nil {
		return f
	}
	return &farRex{fakeRex: &fakeRex{}, away: errors.New("rex knows no host " + host)}
}

// far adds another machine that Rex knows by the given name.
func (c *cube) far(host string) *farRex {
	c.t.Helper()
	home, err := filepath.EvalSymlinks(c.t.TempDir())
	if err != nil {
		c.t.Fatal(err)
	}
	if c.borg == "" {
		c.borg = filepath.Join(c.t.TempDir(), "borg")
		if err := os.WriteFile(c.borg, []byte("borg, version one\n"), 0o755); err != nil {
			c.t.Fatal(err)
		}
		c.srv.BorgBin = c.borg
	}
	first := 1000 * (len(c.fars) + 1)
	f := &farRex{
		fakeRex: &fakeRex{next: first}, first: first, home: home,
		url: func() string { return c.url }, links: map[string]context.CancelFunc{},
	}
	if c.fars == nil {
		c.fars = map[string]*farRex{}
	}
	c.fars[host] = f
	c.t.Cleanup(f.kill)
	return f
}

func (f *farRex) EnsureSession(ctx context.Context, label, dir string) (string, string, error) {
	f.fmu.Lock()
	f.asked++
	err := f.away
	f.fmu.Unlock()
	if err != nil {
		return "", "", err
	}
	return f.fakeRex.EnsureSession(ctx, label, dir)
}

func (f *farRex) LiveBlocks(ctx context.Context) (map[string]bool, error) {
	f.fmu.Lock()
	f.lives++
	err := f.away
	f.fmu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.fakeRex.LiveBlocks(ctx)
}

// blockOf returns the block of the tab with the given label that was
// started last.
func (f *farRex) blockOf(label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.started) - 1; i >= 0; i-- {
		if f.started[i].Label == label {
			return fmt.Sprintf("block:%d", f.first+i+1)
		}
	}
	return ""
}

// labelled returns how the tabs with the given label were started.
func (f *farRex) labelled(label string) []rex.StartOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []rex.StartOptions
	for _, o := range f.started {
		if o.Label == label {
			out = append(out, o)
		}
	}
	return out
}

func (f *farRex) Wait(ctx context.Context, session string, argv ...string) (int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "HOME="+f.home)
	err := cmd.Run()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}

// there returns the file a name stands for: one that begins with a colon is
// on the machine, below its home directory unless it is absolute.
func (f *farRex) there(name string) string {
	rest, far := strings.CutPrefix(name, ":")
	switch {
	case !far:
		return name
	case strings.HasPrefix(rest, "~/"):
		return f.home + rest[1:]
	}
	return rest
}

func (f *farRex) Copy(ctx context.Context, session, from, to string, tree bool) error {
	f.fmu.Lock()
	f.copies = append(f.copies, from+" -> "+to)
	f.fmu.Unlock()
	from, to = f.there(from), f.there(to)
	if tree {
		out, err := exec.Command("cp", "-R", from, to).CombinedOutput()
		if err != nil {
			return fmt.Errorf("cp: %w: %s", err, out)
		}
		return nil
	}
	content, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, content, 0o644)
}

func (f *farRex) Forward(ctx context.Context, session, there, here string) (func(), <-chan struct{}, error) {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	gone := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(gone) }) }
	f.forwards = append(f.forwards, there+" -> "+here)
	f.gones = append(f.gones, gone)
	return stop, gone, nil
}

func (f *farRex) Start(ctx context.Context, o rex.StartOptions) (string, error) {
	block, err := f.fakeRex.Start(ctx, o)
	if err != nil || o.Argv[len(o.Argv)-1] != "link" {
		return block, err
	}
	run, cancel := context.WithCancel(context.Background())
	f.fmu.Lock()
	f.links[block] = cancel
	f.fmu.Unlock()
	go machine.Serve(run, o.Env[LinkEnv], func(ctx context.Context, path string, in, out any) (int, error) {
		f.fmu.Lock()
		lost := f.quiet[block] || f.mute && path == machine.DonePath
		f.fmu.Unlock()
		if lost {
			return 0, errors.New("no route to host")
		}
		return f.post(ctx, path, in, out)
	})
	return block, nil
}

func (f *farRex) Close(ctx context.Context, session, block string) error {
	f.fmu.Lock()
	if cancel := f.links[block]; cancel != nil {
		cancel()
		delete(f.links, block)
	}
	f.fmu.Unlock()
	return f.fakeRex.Close(ctx, session, block)
}

// post is how a `borg link` on the machine calls the vinculum.
func (f *farRex) post(ctx context.Context, path string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", f.url()+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK && out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return 0, err
		}
		if work, ok := out.(*machine.Work); ok {
			f.fmu.Lock()
			f.ops = append(f.ops, work.Op)
			hold := f.hold
			f.fmu.Unlock()
			if work.Op.Kind == machine.Prepare && hold != nil {
				<-hold
			}
		}
	}
	return res.StatusCode, nil
}

// kill ends every `borg link` on the machine, as when its tab is closed.
func (f *farRex) kill() {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	for block, cancel := range f.links {
		cancel()
		delete(f.links, block)
	}
}

// cut takes the links that run on the machine off the vinculum without
// ending them, as when the connection between the machines is lost.
func (f *farRex) cut() {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	f.quiet = map[string]bool{}
	for block := range f.links {
		f.quiet[block] = true
	}
}

// down makes the machine one that does not answer; nil brings it back.
func (f *farRex) down(err error) {
	f.fmu.Lock()
	f.away = err
	f.fmu.Unlock()
	if err != nil {
		f.kill()
	}
}

// ran reports whether a link on the machine was given a program to run
// whose command line holds all the words.
func (f *farRex) ran(words ...string) bool {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	return slices.ContainsFunc(f.ops, func(op machine.Op) bool {
		line := strings.Join(op.Argv, " ")
		return op.Kind == machine.Run && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(line, w) })
	})
}

// given counts the operations of a kind that the links on the machine
// were given, of those whose command line holds the word.
func (f *farRex) given(kind, word string) int {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	n := 0
	for _, op := range f.ops {
		if op.Kind == kind && strings.Contains(strings.Join(op.Argv, " "), word) {
			n++
		}
	}
	return n
}

func (f *farRex) count(what func() int) int {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	return what()
}

// row returns what the store holds of a drone.
func (c *cube) row(designation string) store.Drone {
	c.t.Helper()
	d, err := c.srv.Store.Drone(designation)
	if err != nil {
		c.t.Fatal(err)
	}
	return d
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestADroneRunsOnAnotherMachine(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	// What names a place on the Queen's machine stays there.
	c.srv.DroneEnv = map[string]string{"BORG_CONFIG_DIR": "/queen/config"}
	dir := t.TempDir()
	top := c.new(api.NewRequest{Dir: dir, Host: "far", Words: "look around"})

	// The cube has a directory there, which is the account's alone, with
	// the borg binary in it.
	root := filepath.Join(far.home, ".borg", "test")
	if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the cube's directory there is %v, %v", info, err)
	}
	id, err := fileID(c.borg)
	if err != nil {
		t.Fatal(err)
	}
	borg := filepath.Join(root, "bin", id, "borg")
	if content, err := os.ReadFile(borg); err != nil || string(content) != "borg, version one\n" {
		t.Errorf("the binary there is %q, %v", content, err)
	}
	if info, err := os.Stat(borg); err != nil || info.Mode()&0o100 == 0 {
		t.Errorf("the binary there cannot be run: %v", info)
	}
	// The vinculum's socket is brought there, and a `borg link` runs.
	socket := filepath.Join(root, "vinculum.sock")
	if want := []string{socket + " -> /cube/vinculum.sock"}; !slices.Equal(far.forwards, want) {
		t.Errorf("forwards are %q, want %q", far.forwards, want)
	}
	links := far.labelled("borg link")
	if len(links) != 1 || !slices.Equal(links[0].Argv, []string{borg, "link"}) || links[0].Session != "session:borg-test" ||
		links[0].Env["BORG_SOCKET"] != socket || links[0].Env[LinkEnv] == "" {
		t.Errorf("the link was started as %+v", links)
	}
	if !far.isClosed("shell:borg-test") {
		t.Error("the shell tab of the new session there stayed open")
	}
	// The link wrote the hooks of git and of the harnesses there.
	hooks := filepath.Join(root, "githooks")
	if hook, err := os.ReadFile(filepath.Join(hooks, "pre-commit")); err != nil || !strings.Contains(string(hook), borg) {
		t.Errorf("the pre-commit hook there is %q, %v", hook, err)
	}
	if !exists(filepath.Join(root, "harness", "agy", ".agents", "hooks.json")) {
		t.Error("agy's hooks were not written there")
	}

	// The drone runs there: with that binary, that socket and those hooks.
	if top.RexBlock != far.blockOf("drone-1") || top.Host != "far" || c.rex.tabs() != 0 {
		t.Errorf("the drone runs in %s, with %d tabs on the Queen's machine", top.RexBlock, c.rex.tabs())
	}
	start := far.labelled("drone-1")[0]
	if !slices.Equal(start.Argv[:3], []string{borg, "drone-exec", "--"}) || start.Dir != dir || start.Session != "session:borg-test" {
		t.Errorf("the drone was started as %+v", start)
	}
	if _, set := start.Env["BORG_CONFIG_DIR"]; set || start.Env["BORG_SOCKET"] != socket || start.Env[githook.HooksEnv] != hooks {
		t.Errorf("the drone's environment is %v", start.Env)
	}
	if row := c.row("drone-1"); row.Host != "far" {
		t.Errorf("the drone is recorded on %q", row.Host)
	}
	if d := c.directive(top.Directive); d.Host != "far" || !strings.Contains(c.file("directives", top.Directive, "directive.md"), `host = "far"`) {
		t.Errorf("the directive is recorded on %q", d.Host)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if d := l.Directives[0]; d.Host != "far" || d.Drones[0].Host != "far" || d.Drones[0].StatusDetail != "" {
		t.Errorf("the listing shows %+v", d)
	}
	// It reaches the vinculum as any drone does.
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "look around") {
		t.Errorf("the brief is %q", brief)
	}

	// A second drone there uses the link that stands.
	c.new(api.NewRequest{Dir: dir, Host: "far", Words: "more"})
	if n := len(far.labelled("borg link")); n != 1 || len(far.forwards) != 1 {
		t.Errorf("%d links and %d forwards after a second drone", n, len(far.forwards))
	}
	if n := far.count(func() int { return len(far.copies) }); n != 2 {
		t.Errorf("%d copies were made, want one of where the cube is and one of the binary: %q", n, far.copies)
	}
}

func TestWorkOnAnotherMachineIsDoneThere(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	repo := project(t)
	c.area("alpha", fmt.Sprintf("description = \"A\"\nhost = \"far\"\nprojects = [%q]\nsetup = \"echo made\"\nteardown = \"echo gone\"", repo), "")
	top := c.new(api.NewRequest{Grants: []string{"land"}})

	// A drone on the Queen's machine asks for work of an area on another.
	child := c.request(top.RexBlock, "alpha", "worktree", "build it")
	d := c.directive(child.Directive)
	tree := filepath.Join(repo, ".borg", "worktrees", d.ID)
	if d.Host != "far" || d.Dir != tree || d.From != repo || child.RexBlock != far.blockOf("alpha-2") || child.Host != "far" ||
		!strings.Contains(child.Text, "in "+tree+" on far.") {
		t.Fatalf("the requested directive is %+v, in %s", d, child.RexBlock)
	}
	if !exists(tree) || !far.ran("git", "worktree add", tree) {
		t.Errorf("the worktree %s was not made through the link", tree)
	}
	if c.srv.background.Wait(); !far.ran("sh", "-c", "echo made") {
		t.Error("the area's setup command did not run through the link")
	}
	if start := far.labelled("alpha-2")[0]; start.Env[githook.BranchEnv] != d.Branch || !strings.Contains(start.Env[githook.DirsEnv], repo) {
		t.Errorf("the drone's git is held to %v", start.Env)
	}

	// Its drone commits, and its report says what is left.
	write(t, filepath.Join(tree, "new.txt"), "new\n")
	if code, why := c.refused(child.RexBlock, "/v1/report", api.ReportRequest{Text: "done"}); code != http.StatusConflict || !strings.Contains(why, "new.txt") {
		t.Errorf("a report with work that is not committed answered %d %q", code, why)
	}
	gitIn(t, tree, "add", "-A")
	gitIn(t, tree, "commit", "-q", "-m", "second")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)

	// Its asker has the branch landed there, and closes it.
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "land", Directive: child.Directive}); !acted.Done {
		t.Fatalf("the landing was not done: %+v", acted)
	}
	if !exists(filepath.Join(repo, "new.txt")) || !far.ran("git", "merge", "-q") {
		t.Error("the branch did not land through the link")
	}
	c.must(top.RexBlock, "POST", "/v1/close", api.CloseRequest{Directive: child.Directive}, nil)
	if exists(tree) || gitIn(t, repo, "branch", "--list", d.Branch) != "" || !far.isClosed(child.RexBlock) {
		t.Error("closing left the worktree, the branch or the tab")
	}
	if !far.ran("git", "worktree remove") || !far.ran("sh", "-c", "echo gone") {
		t.Error("the worktree was not removed through the link, after the area's teardown command")
	}

	// What waits for the Queen says on which machine it would be done.
	shared := c.request(top.RexBlock, "alpha", "shared", "fix it")
	write(t, filepath.Join(repo, "main.txt"), "two\n")
	asked := c.act(shared.RexBlock, api.ActRequest{Action: "commit", Message: "two", Files: []string{filepath.Join(repo, "main.txt")}})
	if item := c.item(asked.Item); !strings.Contains(item.Draft, "in "+repo+" on far:") || !strings.Contains(item.Draft, "+two") {
		t.Errorf("the draft of a commit there is:\n%s", item.Draft)
	} else if item.Host != "far" || item.Repo != repo {
		t.Errorf("the changes are said to be in %q on %q", item.Repo, item.Host)
	}
	c.accept(asked.Item)
	if got := gitIn(t, repo, "log", "-1", "--format=%s"); got != "two" || !far.ran("git", "commit", "-q", "-m", "two") {
		t.Errorf("the last commit there is %q", got)
	}
}

func TestAMachineThatIsNotReached(t *testing.T) {
	c := newCube(t)
	set(t, &linkRetry, time.Hour)
	set(t, &linkQuiet, 300*time.Millisecond)

	// A machine Rex does not know: the directive is not made, and the
	// machine is not tried again at once.
	nowhere := c.reach("nowhere").(*farRex)
	c.fars = map[string]*farRex{"nowhere": nowhere}
	for range 2 {
		code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: "/x", Words: "w", Host: "nowhere"})
		if code != http.StatusServiceUnavailable || !strings.Contains(why, "the machine nowhere is not reached: rex knows no host nowhere") {
			t.Errorf("a directive on a machine that is not there answered %d %q", code, why)
		}
	}
	if nowhere.asked != 1 {
		t.Errorf("the machine was tried %d times", nowhere.asked)
	}
	if ds, _ := c.srv.Home.Directives(); len(ds) != 0 {
		t.Errorf("%d directives were made", len(ds))
	}

	far := c.far("far")
	repo := project(t)
	top := c.new(api.NewRequest{Dir: repo, Host: "far", Workspace: "worktree"})
	tree := c.directive(top.Directive).Dir
	c.firstTurn(top.RexBlock)
	var asked api.Asked
	c.must(top.RexBlock, "POST", "/v1/ask", api.AskRequest{Target: "queen", Text: "Which one?"}, &asked)

	// The machine goes away. Its drone stays what it was.
	far.down(errors.New("no route to host"))
	time.Sleep(2 * linkQuiet)
	if err := c.srv.reconcile(context.Background()); err != nil {
		t.Error(err)
	}
	if row := c.row("drone-1"); row.State != store.StateLive {
		t.Errorf("the drone of a machine that does not answer is %s", row.State)
	}
	if n := far.count(func() int { return far.lives }); n != 0 {
		t.Errorf("the terminals of a machine that is not linked were asked for %d times", n)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if dr := l.Directives[0].Drones[0]; dr.StatusDetail != "the machine far is not reached" {
		t.Errorf("the listing says %q of the drone", dr.StatusDetail)
	}
	// Mail for the drone waits.
	c.answer(asked.Item, "", "This one.")
	c.settle()
	if c.waiting(top.Directive) != 1 || len(far.typed(top.RexBlock)) != 0 {
		t.Errorf("%d messages wait for the drone, and its terminal was typed into %d times", c.waiting(top.Directive), len(far.typed(top.RexBlock)))
	}
	// Nothing is taken for an answer about what is there: the directive
	// is not closed, and nothing is torn down.
	code, why := c.refused("block:queen", "/v1/close", api.CloseRequest{Directive: top.Directive})
	if code != http.StatusServiceUnavailable || !strings.Contains(why, "the machine far is not reached: no route to host") {
		t.Errorf("closing answered %d %q", code, why)
	}
	if d := c.directive(top.Directive); d.State != "open" || !exists(tree) || c.row("drone-1").State != store.StateLive {
		t.Errorf("closing took something down: the directive is %s", d.State)
	}

	// The machine is back: the link is set up again, and the drone is
	// woken for its mail.
	far.down(nil)
	set(t, &linkRetry, 0)
	c.srv.relink(context.Background())
	c.settle()
	eventually(t, "the drone is woken for its mail", func() bool { return len(far.typed(top.RexBlock)) == 1 })
	if n := len(far.labelled("borg link")); n != 2 {
		t.Errorf("%d links were started", n)
	}
	c.must("block:queen", "POST", "/v1/close", api.CloseRequest{Directive: top.Directive}, nil)
	if exists(tree) || c.row("drone-1").State == store.StateLive {
		t.Error("closing left the worktree or the drone")
	}
}

func TestASetUpThatWasGivenUpSaysNothingOfTheMachine(t *testing.T) {
	c := newCube(t)
	set(t, &linkRetry, time.Hour)
	far := c.far("far")
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if l, err := c.srv.link(gone, "far"); err == nil {
		t.Fatalf("a link was set up for one who had gone: %+v", l)
	}
	top := c.new(api.NewRequest{Dir: t.TempDir(), Host: "far"})
	if top.RexBlock != far.blockOf("drone-1") {
		t.Errorf("the drone runs in %s", top.RexBlock)
	}
}

func TestTerminalsThatCannotBeListedAreNotGone(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	c.new(api.NewRequest{Dir: t.TempDir(), Host: "far"})
	// The link stands, and the Rex server there does not answer.
	far.fmu.Lock()
	far.away = errors.New("rex block ls: timed out")
	far.fmu.Unlock()
	if err := c.srv.reconcile(context.Background()); err != nil {
		t.Error(err)
	}
	if row := c.row("drone-1"); row.State != store.StateLive || far.count(func() int { return far.lives }) != 1 {
		t.Errorf("the drone is %s after its terminals were asked for %d times", row.State, far.lives)
	}
}

func TestALinkThatEndedIsSetUpAgain(t *testing.T) {
	c := newCube(t)
	set(t, &linkQuiet, 300*time.Millisecond)
	far := c.far("far")
	dir := t.TempDir()
	top := c.new(api.NewRequest{Dir: dir, Host: "far", Grants: []string{"run:pwd"}})
	old := far.labelled("borg link")[0]

	// The `borg link` there ends. What is next asked of the machine sets
	// the link up again, and is done.
	far.kill()
	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "pwd"})
	if !acted.Done || !strings.Contains(acted.Text, dir) {
		t.Fatalf("the command was not run there: %+v", acted)
	}
	links := far.labelled("borg link")
	if len(links) != 2 || links[1].Env[LinkEnv] == old.Env[LinkEnv] || len(far.forwards) != 2 {
		t.Fatalf("after the link ended there are %d links and %d forwards", len(links), len(far.forwards))
	}
	if !far.isClosed(fmt.Sprintf("block:%d", far.first+1)) {
		t.Error("the tab of the link that ended stayed open")
	}
	standing := func(forward int) bool {
		select {
		case <-far.gones[forward]:
			return false
		default:
			return true
		}
	}
	if standing(0) || !standing(1) {
		t.Errorf("of the forwards, the old one stands: %v, and the new one: %v", standing(0), standing(1))
	}
	// A far end of the old link is told that it is gone, and so is one
	// that names no link.
	for _, token := range []string{old.Env[LinkEnv], "", "made-up"} {
		for _, path := range []string{machine.PollPath, machine.DonePath} {
			if status, err := far.post(context.Background(), path, machine.Done{Token: token, ID: "x"}, nil); err != nil || status != http.StatusGone {
				t.Errorf("%s with the token %q answered %d, %v", path, token, status, err)
			}
		}
	}
	// The drone that was started before goes on as it was.
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "work") {
		t.Errorf("the brief is %q", brief)
	}
}

func TestALinkThatWentQuietIsSetUpAgain(t *testing.T) {
	c := newCube(t)
	set(t, &linkQuiet, time.Second)
	far := c.far("far")
	dir := t.TempDir()
	top := c.new(api.NewRequest{Dir: dir, Host: "far", Grants: []string{"run:pwd"}})

	// The far end no longer gets through, and the vinculum has not seen
	// that yet. What it asks for is not handed out, and is done on a link
	// that is set up for it.
	far.cut()
	time.Sleep(3 * linkHold) // the far end's last request for work is over
	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "pwd"})
	if !acted.Done || !strings.Contains(acted.Text, dir) {
		t.Fatalf("the command was not run there: %+v", acted)
	}
	if n := len(far.labelled("borg link")); n != 2 {
		t.Errorf("%d links were started", n)
	}
	if n := far.given(machine.Run, "pwd"); n != 1 {
		t.Errorf("the command was handed out %d times", n)
	}
}

func TestWhatWasHandedOutIsNotAskedForAgain(t *testing.T) {
	c := newCube(t)
	set(t, &linkQuiet, 300*time.Millisecond)
	far := c.far("far")
	m := c.srv.site("far")
	if err := m.reach(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The far end does what it is given, and what came of it does not
	// get through.
	far.fmu.Lock()
	far.mute = true
	far.fmu.Unlock()
	mark := filepath.Join(t.TempDir(), "mark")
	_, err := m.do(machine.Op{Kind: machine.Run, Argv: []string{"sh", "-c", "echo ran >> " + mark}, Timeout: 200 * time.Millisecond})
	var away *unreached
	if !errors.As(err, &away) || !away.handed || !strings.Contains(err.Error(), "may have been done there") {
		t.Errorf("an operation without an answer ended with %v", err)
	}
	eventually(t, "the far end has done it", func() bool { return exists(mark) })
	time.Sleep(200 * time.Millisecond)
	if content, _ := os.ReadFile(mark); string(content) != "ran\n" || far.given(machine.Run, mark) != 1 {
		t.Errorf("it was done %d times: %q", far.given(machine.Run, mark), content)
	}
}

func TestALinkStandsOnceItsMachineIsPrepared(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	far.hold = make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := c.srv.link(context.Background(), "far")
		first <- err
	}()
	eventually(t, "the far end is asked to write the hooks", func() bool { return far.given(machine.Prepare, "") == 1 })

	// The far end calls already. The link stands for no one yet.
	if c.srv.linked("far") {
		t.Error("the link stands before its machine is prepared")
	}
	second := make(chan *link, 1)
	go func() {
		l, _ := c.srv.link(context.Background(), "far")
		second <- l
	}()
	select {
	case l := <-second:
		t.Fatalf("a second caller got the link before its machine was prepared: %+v", l)
	case <-time.After(200 * time.Millisecond):
	}
	close(far.hold)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if l := <-second; l == nil || !exists(filepath.Join(l.hooks, "pre-commit")) || !c.srv.linked("far") {
		t.Errorf("the second caller got %+v", l)
	}
	if n := len(far.labelled("borg link")); n != 1 {
		t.Errorf("%d links were started", n)
	}
}

func TestABranchLandsWhereItWasTakenFrom(t *testing.T) {
	c := newCube(t)
	c.far("far")
	mine, theirs := project(t), project(t)
	c.area("alpha", fmt.Sprintf("description = \"A\"\nhost = \"far\"\nprojects = [%q]", theirs), "")
	c.area("beta", `description = "B"`, "")
	// The asker works in a worktree of its own, on the Queen's machine.
	top := c.new(api.NewRequest{Dir: mine, Workspace: "worktree", Grants: []string{"land"}})

	// A branch in a repository on another machine is not the asker's to
	// merge: it lands in the tree it was taken from.
	child := c.request(top.RexBlock, "alpha", "worktree", "build it")
	tree := c.directive(child.Directive).Dir
	write(t, filepath.Join(tree, "new.txt"), "new\n")
	gitIn(t, tree, "add", "-A")
	gitIn(t, tree, "commit", "-q", "-m", "second")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "done"}, nil)
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "land", Directive: child.Directive}); !acted.Done {
		t.Fatalf("the landing was not done: %+v", acted)
	}
	if !exists(filepath.Join(theirs, "new.txt")) {
		t.Error("the branch did not land in the tree it was taken from")
	}

	// A branch taken from the asker's own worktree is the asker's to merge.
	own := c.request(top.RexBlock, "beta", "worktree", "build more")
	code, why := c.refused(top.RexBlock, "/v1/act", api.ActRequest{Action: "land", Directive: own.Directive})
	if code != http.StatusBadRequest || !strings.Contains(why, "merge it yourself with `git merge "+c.directive(own.Directive).Branch) {
		t.Errorf("landing a branch of the asker's own tree answered %d %q", code, why)
	}
}

func TestNoAnswerIsNotTakenForWhatIsThere(t *testing.T) {
	c := newCube(t)
	m := c.srv.site("nowhere")
	if dir, err := m.resolved("/srv/app"); !notReached(err) {
		t.Errorf("a directory on a machine that is not reached resolves to %q, %v", dir, err)
	}
	if dir, err := m.workspaceOf(home.Directive{Dir: "/srv/app"}); !notReached(err) {
		t.Errorf("the workspace on a machine that is not reached is %q, %v", dir, err)
	}
	if rel, err := m.below("/srv/app", "/srv/app/main.txt"); !notReached(err) {
		t.Errorf("a file on a machine that is not reached lies at %q, %v", rel, err)
	}
	if cited, err := m.cite("/srv/app/main.txt"); !notReached(err) {
		t.Errorf("a file on a machine that is not reached is cited as %q, %v", cited, err)
	}
	// On a machine that answers, what is not there keeps its name.
	if dir, err := here.resolved("/no/such/directory"); err != nil || dir != "/no/such/directory" {
		t.Errorf("a directory that is not there resolves to %q, %v", dir, err)
	}
	if dir, err := here.workspaceOf(home.Directive{Dir: "/no/such/directory"}); err != nil || dir != "/no/such/directory" {
		t.Errorf("the workspace of a directory that is not there is %q, %v", dir, err)
	}
}

func TestARequestRunsOnItsAreasMachine(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	there, here := t.TempDir(), t.TempDir()
	c.area("alpha", fmt.Sprintf("description = \"A\"\nhost = \"far\"\nprojects = [%q]", there), "")
	c.area("beta", `description = "B"`, "")
	c.area("gamma", fmt.Sprintf("description = \"C\"\nprojects = [%q]", here), "")
	c.area("delta", "description = \"D\"\nhost = \"far\"", "")
	top := c.new(api.NewRequest{})

	// An area with a machine: its drones work in its project there.
	alpha := c.request(top.RexBlock, "alpha", "none", "x")
	if d := c.directive(alpha.Directive); d.Host != "far" || d.Dir != there || alpha.RexBlock != far.blockOf("alpha-2") {
		t.Errorf("the drone of an area on another machine works in %s on %q", d.Dir, d.Host)
	}
	// An area without projects: its drone works where its asker does.
	beta := c.request(alpha.RexBlock, "beta", "none", "x")
	if d := c.directive(beta.Directive); d.Host != "far" || d.Dir != there || beta.RexBlock != far.blockOf("beta-3") {
		t.Errorf("the drone of an area without projects works in %s on %q", d.Dir, d.Host)
	}
	// An area with projects and no machine is on the Queen's.
	gamma := c.request(alpha.RexBlock, "gamma", "none", "x")
	if d := c.directive(gamma.Directive); d.Host != "" || d.Dir != here || gamma.RexBlock != c.rex.blockOf("gamma-4") {
		t.Errorf("the drone of an area on the Queen's machine works in %s on %q", d.Dir, d.Host)
	}
	// A machine without a project there needs the directory named.
	_, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "delta"})
	if code != http.StatusBadRequest || !strings.Contains(why, "the drones of the area delta work on far, and the area names no project there") {
		t.Errorf("a request to an area with a machine and no project answered %d %q", code, why)
	}
	delta, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "delta", Dir: there})
	if d := c.directive(delta.Directive); code != http.StatusOK || d.Host != "far" || d.Dir != there {
		t.Errorf("a request with its directory named answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "delta", Dir: filepath.Join(there, "none")}); code != http.StatusBadRequest ||
		!strings.Contains(why, "none on far is not a directory") {
		t.Errorf("a request in a directory that is not there answered %d %q", code, why)
	}

	// A question to an area is answered where the area is, and a clone
	// answers where its drone runs.
	answer := c.ask(top.RexBlock, "alpha", "what?")
	eventually(t, "a body of alpha answers on its machine", func() bool { return far.blockOf("alpha-6") != "" })
	if row := c.row("alpha-6"); row.Host != "far" || row.Dir != there || row.RexSession != "session:borg-test-"+top.Directive {
		t.Errorf("the body that answers runs in %s on %q, in %s", row.Dir, row.Host, row.RexSession)
	}
	c.must(far.blockOf("alpha-6"), "POST", "/v1/reply", api.ReplyRequest{Text: "that"}, nil)
	if a := <-answer; a.Answer != "that" {
		t.Errorf("the answer is %+v", a)
	}
	if code, why := c.refused(top.RexBlock, "/v1/ask", api.AskRequest{Target: "delta", Text: "what?"}); code != http.StatusConflict ||
		!strings.Contains(why, "names no project there for one to answer in") {
		t.Errorf("a question to an area with a machine and no project answered %d %q", code, why)
	}
}

func TestADirectoryOfOneMachineIsNotTakenForOneOfAnother(t *testing.T) {
	c := newCube(t)
	c.far("far")
	project := t.TempDir()
	sub := filepath.Join(project, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	c.area("here", fmt.Sprintf("description = \"H\"\nprojects = [%q]", project), "")

	// A drone on the Queen's machine that works below the area's project
	// has the area's drone work where it works.
	near := c.new(api.NewRequest{Dir: sub})
	child := c.request(near.RexBlock, "here", "none", "x")
	if d := c.directive(child.Directive); d.Host != "" || d.Dir != sub {
		t.Errorf("for an asker on the same machine the drone works in %s on %q", d.Dir, d.Host)
	}
	// A drone on another machine works below a path of the same name
	// there. The area's drone works in the project.
	away := c.new(api.NewRequest{Dir: sub, Host: "far"})
	child = c.request(away.RexBlock, "here", "none", "x")
	if d := c.directive(child.Directive); d.Host != "" || d.Dir != project || child.RexBlock != c.rex.blockOf("here-4") {
		t.Errorf("for an asker on another machine the drone works in %s on %q", d.Dir, d.Host)
	}
}

func TestAnEntryNamesTheMachineOfItsFile(t *testing.T) {
	c := newCube(t)
	set(t, &linkQuiet, 300*time.Millisecond)
	far := c.far("far")
	repo := project(t)
	c.area("alpha", `description = "A"`, "")
	top := c.new(api.NewRequest{Dir: repo, Host: "far", Area: "alpha"})
	file := filepath.Join(repo, "main.txt")

	id := c.learned(top.RexBlock, api.LearnRequest{Area: "alpha", Text: "The main text is one.", Checked: []string{file}})
	if entry := c.file("areas", "alpha", "entries", id+".md"); !strings.Contains(entry, `host = "far"`) {
		t.Errorf("the entry does not name its machine:\n%s", entry)
	}
	if !far.ran("git", "cat-file", "main.txt") {
		t.Error("the file was not looked at through the link")
	}
	if knows := c.knows("alpha"); !strings.Contains(knows, "Checked against "+file+" on far, which is as it was at") {
		t.Errorf("the area shows:\n%s", knows)
	}
	write(t, file, "two\n")
	if knows := c.knows("alpha"); !strings.Contains(knows, "UNVERIFIED: "+file+" has changed since") {
		t.Errorf("the area shows of a file that changed:\n%s", knows)
	}
	// Words that begin like a path, and name no file, are words.
	words := "/" + strings.Repeat("x", 300) + " as the Queen decided"
	id = c.learned(top.RexBlock, api.LearnRequest{Area: "alpha", Text: "The limit is 300.", Checked: []string{words}})
	if entry := c.file("areas", "alpha", "entries", id+".md"); !strings.Contains(entry, "as the Queen decided") || strings.Contains(entry, "host") {
		t.Errorf("an entry checked against words is:\n%s", entry)
	}
	// A machine that does not answer says nothing about the file.
	far.down(errors.New("no route to host"))
	time.Sleep(2 * linkQuiet)
	if knows := c.knows("alpha"); !strings.Contains(knows, "cannot be compared") || !strings.Contains(knows, "the machine far is not reached") {
		t.Errorf("the area shows of a machine that is away:\n%s", knows)
	}

	// The Queen's own file is on her machine.
	gitIn(t, repo, "commit", "-q", "-am", "two")
	id = c.learned("block:queen", api.LearnRequest{Area: "alpha", Text: "The main text is two.", Checked: []string{file}})
	if entry := c.file("areas", "alpha", "entries", id+".md"); strings.Contains(entry, "host") {
		t.Errorf("an entry of the Queen's names a machine:\n%s", entry)
	}
}

func TestTheBinaryOfAMachine(t *testing.T) {
	c := newCube(t)
	dir := t.TempDir()
	c.srv.BorgBin = filepath.Join(dir, "borg")
	names := map[string]string{"darwin": "Darwin", "linux": "Linux", "amd64": "x86_64", "arm64": "aarch64"}
	own := names[runtime.GOOS] + " " + names[runtime.GOARCH]
	if bin, err := c.srv.binaryFor(own); err != nil || bin != c.srv.BorgBin {
		t.Errorf("a machine like this one gets %q, %v", bin, err)
	}
	if bin, err := c.srv.binaryFor(names[runtime.GOOS] + " " + runtime.GOARCH); err != nil || bin != c.srv.BorgBin {
		t.Errorf("a machine that names its kind as Go does gets %q, %v", bin, err)
	}
	other, file := "Linux x86_64", "borg-linux-amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		other, file = "Darwin arm64", "borg-darwin-arm64"
	}
	if _, err := c.srv.binaryFor(other); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, file)) || !strings.Contains(err.Error(), "make cross") {
		t.Errorf("a machine of another kind without its binary: %v", err)
	}
	write(t, filepath.Join(dir, file), "x")
	if bin, err := c.srv.binaryFor(other); err != nil || bin != filepath.Join(dir, file) {
		t.Errorf("a machine of another kind gets %q, %v", bin, err)
	}
	if _, err := c.srv.binaryFor("who knows what this is"); err == nil {
		t.Error("a machine that does not say what it is got a binary")
	}
}

func TestABinaryOfAnEarlierVersion(t *testing.T) {
	c := newCube(t)
	set(t, &linkQuiet, 300*time.Millisecond)
	far := c.far("far")
	dir := t.TempDir()
	bin := filepath.Join(far.home, ".borg", "test", "bin")
	versions := func() []string {
		entries, _ := os.ReadDir(bin)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	top := c.new(api.NewRequest{Dir: dir, Host: "far"})
	one, _ := fileID(c.borg)

	// A new borg is copied next to the one a drone there was started with.
	write(t, c.borg, "borg, version two\n")
	two, _ := fileID(c.borg)
	far.kill()
	second := c.new(api.NewRequest{Dir: dir, Host: "far"})
	if got := versions(); !slices.Equal(got, slices.Sorted(slices.Values([]string{one, two}))) {
		t.Errorf("the binaries there are %q, want %q and %q", got, one, two)
	}
	if start := far.labelled("drone-2")[0]; start.Argv[0] != filepath.Join(bin, two, "borg") {
		t.Errorf("the new drone runs %s", start.Argv[0])
	}
	// With no drone left there, a new link keeps the binary it uses.
	for _, started := range []api.Started{top, second} {
		c.must("block:queen", "POST", "/v1/close", api.CloseRequest{Directive: started.Directive}, nil)
	}
	far.kill()
	c.new(api.NewRequest{Dir: dir, Host: "far"})
	if got := versions(); !slices.Equal(got, []string{two}) {
		t.Errorf("the binaries there are %q, want only %q", got, two)
	}
}

func TestAnAccountOnAnotherMachine(t *testing.T) {
	c := newCube(t)
	far := c.far("far")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	c.subscriptions(`
[[subscription]]
name = "max"
harness = "claude"
config = "~/.claude-max"

[[subscription]]
name = "plus"
harness = "codex"
config = "/accounts/plus"
`)
	dir := t.TempDir()
	// A config directory below the Queen's home directory is the one
	// below the home directory there; any other is the same there.
	c.new(api.NewRequest{Dir: dir, Host: "far"})
	if got, want := far.labelled("drone-1")[0].Env["CLAUDE_CONFIG_DIR"], filepath.Join(far.home, ".claude-max"); got != want {
		t.Errorf("the account's config directory there is %q, want %q", got, want)
	}
	if row := c.row("drone-1"); row.Config != filepath.Join(far.home, ".claude-max") {
		t.Errorf("the drone is recorded with the config directory %q", row.Config)
	}
	c.new(api.NewRequest{Dir: dir, Host: "far", Harness: "codex"})
	if got := far.labelled("drone-2")[0].Env["CODEX_HOME"]; got != "/accounts/plus" {
		t.Errorf("a config directory elsewhere is %q there", got)
	}
	c.new(api.NewRequest{Dir: dir})
	if got := c.startOf("drone-3").Env["CLAUDE_CONFIG_DIR"]; got != filepath.Join(home, ".claude-max") {
		t.Errorf("the account's config directory on the Queen's machine is %q", got)
	}
}
