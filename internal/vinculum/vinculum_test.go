package vinculum

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// fakeRex stands in for Rex: it hands out block ids and remembers what was
// started and closed. A call fails while its fail field is set.
type fakeRex struct {
	mu      sync.Mutex
	next    int
	live    map[string]bool
	started []rex.StartOptions
	closed  []string
	state   map[string]string // by block: what its program reports; done when unset
	says    map[string]string // by block: its program's own words about its state
	pasted  []pasted
	labels  []string          // of the sessions
	killed  []string          // sessions
	within  map[string]string // by block: its session
	asked   func()            // runs once, when a status is next read

	failStart, failClose, failLive, failPaste error
}

// pasted is one line typed into a terminal.
type pasted struct{ block, text string }

func (f *fakeRex) fail(which *error, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*which = err
}

func (f *fakeRex) Start(ctx context.Context, o rex.StartOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failStart != nil {
		return "", f.failStart
	}
	f.next++
	block := fmt.Sprintf("block:%d", f.next)
	if f.live == nil {
		f.live = map[string]bool{}
	}
	f.live[block] = true
	f.place(block, o.Session)
	f.started = append(f.started, o)
	return block, nil
}

// place records the session of a block. It runs with f.mu held.
func (f *fakeRex) place(block, session string) {
	if f.within == nil {
		f.within = map[string]string{}
	}
	f.within[block] = session
}

// open adds a tab that is not a drone's to a session, as the Queen would.
func (f *fakeRex) open(block, session string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.live == nil {
		f.live = map[string]bool{}
	}
	f.live[block] = true
	f.place(block, session)
}

func (f *fakeRex) Blocks(ctx context.Context, session string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for block := range f.live {
		if f.within[block] == session {
			out = append(out, block)
		}
	}
	return out, nil
}

func (f *fakeRex) LiveBlocks(ctx context.Context) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failLive != nil {
		return nil, f.failLive
	}
	live := map[string]bool{}
	for b := range f.live {
		live[b] = true
	}
	return live, nil
}

func (f *fakeRex) SessionOf(ctx context.Context, block string) (string, error) {
	return "session:of-" + block, nil
}

// EnsureSession makes a session with a shell tab, as Rex does.
func (f *fakeRex) EnsureSession(ctx context.Context, label, dir string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	session := "session:" + label
	if slices.Contains(f.labels, label) {
		return session, "", nil
	}
	f.labels = append(f.labels, label)
	shell := "shell:" + label
	if f.live == nil {
		f.live = map[string]bool{}
	}
	f.live[shell] = true
	f.place(shell, session)
	return session, shell, nil
}

func (f *fakeRex) Sessions(ctx context.Context) ([]rex.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []rex.Session
	for _, label := range f.labels {
		out = append(out, rex.Session{ID: "session:" + label, Label: label})
	}
	return out, nil
}

func (f *fakeRex) KillSession(ctx context.Context, session string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed = append(f.killed, session)
	f.labels = slices.DeleteFunc(f.labels, func(label string) bool { return "session:"+label == session })
	for block, in := range f.within {
		if in == session {
			delete(f.live, block)
		}
	}
	return nil
}

func (f *fakeRex) Status(ctx context.Context, session, block string) (rex.Status, error) {
	f.mu.Lock()
	asked := f.asked
	f.asked = nil
	f.mu.Unlock()
	if asked != nil {
		asked()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if state, ok := f.state[block]; ok {
		return rex.Status{State: state, Msg: f.says[block]}, nil
	}
	return rex.Status{State: rex.StatusDone}, nil
}

func (f *fakeRex) setState(block, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == nil {
		f.state = map[string]string{}
	}
	f.state[block] = state
}

func (f *fakeRex) Paste(ctx context.Context, session, block, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPaste != nil {
		return f.failPaste
	}
	f.pasted = append(f.pasted, pasted{block, text})
	return nil
}

// typed returns the lines typed into a block.
func (f *fakeRex) typed(block string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.pasted {
		if p.block == block {
			out = append(out, p.text)
		}
	}
	return out
}

func (f *fakeRex) Close(ctx context.Context, session, block string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failClose != nil {
		return f.failClose
	}
	delete(f.live, block)
	f.closed = append(f.closed, block)
	return nil
}

func (f *fakeRex) isClosed(block string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.closed, block)
}

func (f *fakeRex) tabs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.started)
}

// blockOf returns the block of the tab with the given label, a drone's
// designation; "" when no such tab was started.
func (f *fakeRex) blockOf(label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, o := range f.started {
		if o.Label == label {
			return fmt.Sprintf("block:%d", i+1)
		}
	}
	return ""
}

// cube is a vinculum under test, with its home and its fake Rex.
type cube struct {
	t    *testing.T
	dir  string
	work string
	agy  string // the directory of agy's hooks file
	rex  *fakeRex
	srv  *Server
	http *httptest.Server
	url  string

	fars   map[string]*farRex // by name: the other machines Rex knows
	borg   string             // the borg binary, when it is to be a file that is there
	shared string             // the subscriptions.toml of borg's config directory, which a test writes
}

func newCube(t *testing.T) *cube {
	t.Helper()
	dir := t.TempDir()
	if _, err := home.Create(dir, "test"); err != nil {
		t.Fatal(err)
	}
	c := &cube{t: t, dir: dir, work: t.TempDir(), agy: filepath.Join(t.TempDir(), "agy"), rex: &fakeRex{}}
	c.shared = filepath.Join(t.TempDir(), home.SubscriptionsFile)
	c.start()
	return c
}

// start runs a vinculum's API on the cube's home, as after a restart.
func (c *cube) start() {
	c.t.Helper()
	c.open()
	c.http = httptest.NewServer(c.srv.Handler())
	c.url = c.http.URL
	c.t.Cleanup(c.stop)
}

// open makes the cube's Server without serving it.
func (c *cube) open() {
	c.t.Helper()
	h, err := home.Open(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(c.dir, "state.db"))
	if err != nil {
		c.t.Fatal(err)
	}
	adapters := harness.Adapters(filepath.Dir(c.agy), "")
	c.srv = &Server{
		Cube:          "test",
		Home:          h,
		Store:         st,
		Rex:           c.rex,
		Adapters:      adapters,
		Shared:        c.shared,
		BorgBin:       "/opt/borg/bin/borg",
		Socket:        "/cube/vinculum.sock",
		DroneEnv:      map[string]string{"BORG_CONFIG_DIR": "/config"},
		RetireAfter:   10 * time.Millisecond,
		RetireTimeout: time.Hour,
		WakeRetry:     time.Hour,
		PresenceFor:   time.Minute,
		AskWait:       5 * time.Second,
		Reach:         c.reach,
	}
	if c.borg != "" {
		c.srv.BorgBin = c.borg
	}
}

func (c *cube) stop() {
	if c.http != nil {
		c.http.Close()
		c.srv.Store.Close()
		c.http = nil
	}
}

// call sends a request as the terminal with the given block; "" is a
// terminal outside Rex. It returns the HTTP status.
func (c *cube) call(block, method, path string, in, out any) int {
	c.t.Helper()
	return c.callAs(block, "", method, path, in, out)
}

// callAs sends a request from a terminal with the given block, and with the
// given BORG_DRONE in its environment.
func (c *cube) callAs(block, drone, method, path string, in, out any) int {
	c.t.Helper()
	var body bytes.Buffer
	if in != nil {
		json.NewEncoder(&body).Encode(in)
	}
	req, _ := http.NewRequest(method, c.url+path, &body)
	req.Header.Set(api.BlockHeader, block)
	req.Header.Set(api.DroneHeader, drone)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var e api.Error
		json.NewDecoder(res.Body).Decode(&e)
		c.t.Logf("%s %s as %q: %d %s", method, path, block, res.StatusCode, e.Error)
		return res.StatusCode
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			c.t.Fatal(err)
		}
	}
	return res.StatusCode
}

func (c *cube) must(block, method, path string, in, out any) {
	c.t.Helper()
	if code := c.call(block, method, path, in, out); code != http.StatusOK {
		c.t.Fatalf("%s %s as %q answered %d", method, path, block, code)
	}
}

func (c *cube) hook(block, event, input string) string {
	c.t.Helper()
	var res api.HookResponse
	c.must(block, "POST", "/v1/hook", api.HookRequest{Harness: "claude", Event: event, Input: json.RawMessage(input)}, &res)
	return res.Stdout
}

func (c *cube) file(elem ...string) string {
	c.t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{c.dir}, elem...)...))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

func (c *cube) newDirective(words string) api.Started {
	c.t.Helper()
	var started api.Started
	c.must("block:queen", "POST", "/v1/new", api.NewRequest{Words: words, Dir: c.work, Model: "haiku", Workflow: home.WorkflowAuto}, &started)
	return started
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

func TestNewStartsADroneWithItsBrief(t *testing.T) {
	c := newCube(t)
	words := "Fix the login page.\nKeep the old URL working."
	started := c.newDirective(words)

	if started.Drone != "drone-1" || !strings.HasSuffix(started.Directive, "-fix-the-login-page-keep") {
		t.Fatalf("started %+v", started)
	}
	if got := c.file("directives", started.Directive, "directive.md"); !strings.Contains(got, words) {
		t.Errorf("directive.md lacks the Queen's words:\n%s", got)
	}

	o := c.rex.started[0]
	if o.Session != "session:of-block:queen" || o.Dir != c.work || o.Label != "drone-1" {
		t.Errorf("tab started with %+v", o)
	}
	if o.Env["BORG_SOCKET"] != "/cube/vinculum.sock" || o.Env["BORG_CUBE"] != "test" || o.Env["BORG_DRONE"] != "drone-1" || o.Env["BORG_CONFIG_DIR"] != "/config" {
		t.Errorf("environment %v", o.Env)
	}
	// direnv changes neither what the vinculum set nor the drone's account.
	if got := o.Env[harness.KeepEnv]; got != "BORG_CONFIG_DIR:BORG_CUBE:BORG_DRONE:BORG_SOCKET:CLAUDE_CONFIG_DIR" {
		t.Errorf("%s is %q in the environment %v", harness.KeepEnv, got, o.Env)
	}
	if !slices.Equal(o.Argv[:4], []string{"/opt/borg/bin/borg", "drone-exec", "--", "claude"}) || o.Argv[len(o.Argv)-1] != FirstPrompt {
		t.Errorf("argv %q", o.Argv)
	}

	var brief api.Text
	c.must(started.RexBlock, "GET", "/v1/brief", nil, &brief)
	for _, want := range []string{
		"drone-1", started.Directive, words, "borg note", "borg handover", "The record is empty.",
		"A cube is one set of directives, areas and drones, and the vinculum is its daemon",
		"Your session is your body. A hand over gives the directive a fresh body: another drone, which has none of your conversation.",
		"What you send to the Queen's inbox, she reads as Markdown",
		"Its first line is its title there: one short line of plain words",
	} {
		if !strings.Contains(brief.Text, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief.Text)
		}
	}
}

func TestNewOutsideRexUsesTheCubesSession(t *testing.T) {
	c := newCube(t)
	var started api.Started
	c.must("", "POST", "/v1/new", api.NewRequest{Name: "quiet", Dir: c.work}, &started)
	if got := c.rex.started[0].Session; got != "session:borg-test" {
		t.Errorf("session = %q", got)
	}
	var brief api.Text
	c.must(started.RexBlock, "GET", "/v1/brief", nil, &brief)
	if !strings.Contains(brief.Text, "The Queen has not said anything yet.") {
		t.Errorf("brief of a directive without words:\n%s", brief.Text)
	}
}

func TestNewRejectsWhatItCannotStart(t *testing.T) {
	c := newCube(t)
	for name, req := range map[string]api.NewRequest{
		"no name or words": {Dir: c.work},
		"relative dir":     {Words: "x", Dir: "relative"},
		"missing dir":      {Words: "x", Dir: filepath.Join(c.work, "nope")},
		"unknown harness":  {Words: "x", Dir: c.work, Harness: "nope"},
		"name not a slug":  {Name: "Not A Slug", Dir: c.work},
	} {
		if code := c.call("", "POST", "/v1/new", req, nil); code != http.StatusBadRequest {
			t.Errorf("%s: answered %d", name, code)
		}
	}
	if len(c.rex.started) != 0 {
		t.Errorf("%d tabs were started", len(c.rex.started))
	}
}

func TestWhoMayCallWhat(t *testing.T) {
	c := newCube(t)
	drone := c.newDirective("work").RexBlock

	for _, path := range []string{"/v1/ls", "/v1/watch"} {
		if code := c.call(drone, "GET", path, nil, nil); code != http.StatusForbidden {
			t.Errorf("a drone's GET %s answered %d", path, code)
		}
	}
	for _, path := range []string{"/v1/new", "/v1/stop"} {
		if code := c.call(drone, "POST", path, api.NewRequest{Words: "x", Dir: c.work}, nil); code != http.StatusForbidden {
			t.Errorf("a drone's POST %s answered %d", path, code)
		}
	}
	if code := c.call("block:queen", "GET", "/v1/brief", nil, nil); code != http.StatusForbidden {
		t.Errorf("the Queen's brief answered %d", code)
	}
	if code := c.call("block:queen", "POST", "/v1/note", api.NoteRequest{Text: "x"}, nil); code != http.StatusForbidden {
		t.Errorf("the Queen's note answered %d", code)
	}
}

func TestNotesGoToTheRecord(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	c.must(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Kind: "decision", Text: "Use SQLite."}, nil)
	c.must(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Text: "Schema drafted."}, nil)

	record := c.file("directives", started.Directive, "record.md")
	for _, want := range []string{"drone-1, decision", "Use SQLite.", "drone-1, note", "Schema drafted."} {
		if !strings.Contains(record, want) {
			t.Errorf("record lacks %q:\n%s", want, record)
		}
	}
	var brief api.Text
	c.must(started.RexBlock, "GET", "/v1/brief", nil, &brief)
	if !strings.Contains(brief.Text, "Use SQLite.") {
		t.Errorf("the brief lacks the record:\n%s", brief.Text)
	}

	if code := c.call(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Text: "  "}, nil); code != http.StatusBadRequest {
		t.Errorf("an empty note answered %d", code)
	}
	if code := c.call(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Kind: "gossip", Text: "x"}, nil); code != http.StatusBadRequest {
		t.Errorf("an unknown kind answered %d", code)
	}
}

func TestHooks(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("first words")
	block := started.RexBlock

	out := c.hook(block, "start", `{"session_id":"sid-1","transcript_path":"/t/1.jsonl","source":"startup"}`)
	if !strings.Contains(out, "SessionStart") || !strings.Contains(out, "drone of borg") || strings.Contains(out, "compacted") {
		t.Errorf("start hook printed %q", out)
	}
	if out := c.hook(block, "start", `{"source":"compact"}`); !strings.Contains(out, "run `borg brief` again") {
		t.Errorf("start hook after a compact printed %q", out)
	}
	drone, _ := c.srv.Store.Drone("drone-1")
	if drone.SessionID != "sid-1" || drone.Transcript != "/t/1.jsonl" {
		t.Errorf("session not recorded: %+v", drone)
	}

	// The vinculum's own first prompt is not the Queen speaking.
	c.hook(block, "prompt", fmt.Sprintf(`{"prompt":%q}`, FirstPrompt))
	spoken := "Also fix the logout.\n  Verbatim, please."
	b, _ := json.Marshal(map[string]string{"prompt": spoken})
	c.hook(block, "prompt", string(b))
	directive := c.file("directives", started.Directive, "directive.md")
	if strings.Contains(directive, FirstPrompt) {
		t.Errorf("the first prompt was recorded as the Queen's words:\n%s", directive)
	}
	if !strings.Contains(directive, spoken) || !strings.Contains(directive, "Queen to drone-1") {
		t.Errorf("the Queen's words are not in directive.md:\n%s", directive)
	}
	if drone, _ := c.srv.Store.Drone("drone-1"); drone.Activity != store.ActivityWorking {
		t.Errorf("activity after a prompt = %s", drone.Activity)
	}

	c.hook(block, "stop", `{}`)
	if drone, _ := c.srv.Store.Drone("drone-1"); drone.Activity != store.ActivityIdle {
		t.Errorf("activity after a turn = %s", drone.Activity)
	}

	// A hook in a terminal that is no drone does nothing.
	if out := c.hook("block:someone-else", "start", `{}`); out != "" {
		t.Errorf("a hook outside a drone printed %q", out)
	}
	if out := c.hook("", "prompt", `{"prompt":"not for the record"}`); out != "" {
		t.Errorf("a hook outside Rex printed %q", out)
	}
	if strings.Contains(c.file("directives", started.Directive, "directive.md"), "not for the record") {
		t.Error("a prompt outside a drone was recorded")
	}
}

func TestADroneHandsOver(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("long work")
	old := started.RexBlock
	c.must(old, "POST", "/v1/note", api.NoteRequest{Kind: "state", Text: "Step one is done."}, nil)

	var next api.Started
	c.must(old, "POST", "/v1/handover", api.HandoverRequest{Text: "Step two is next."}, &next)
	if next.Drone != "drone-2" || !strings.Contains(next.Text, "drone-2 takes this directive over") {
		t.Fatalf("handover answered %+v", next)
	}
	if got := c.rex.started[1].Session; got != c.rex.started[0].Session {
		t.Errorf("the fresh body opened in session %q", got)
	}

	var brief api.Text
	c.must(next.RexBlock, "GET", "/v1/brief", nil, &brief)
	for _, want := range []string{"take this directive over from drone-1", "long work", "Step one is done.", "drone-1, hand over", "Step two is next."} {
		if !strings.Contains(brief.Text, want) {
			t.Errorf("the fresh body's brief lacks %q:\n%s", want, brief.Text)
		}
	}

	// The old body finishes its turn; only then does its tab close.
	if code := c.call(old, "POST", "/v1/handover", api.HandoverRequest{}, nil); code != http.StatusConflict {
		t.Errorf("a second handover answered %d", code)
	}
	if c.rex.isClosed(old) {
		t.Fatal("the old tab closed before its turn ended")
	}
	c.hook(old, "stop", `{}`)
	eventually(t, "the old tab closes", func() bool { return c.rex.isClosed(old) })
	eventually(t, "the old drone is ended", func() bool {
		d, _ := c.srv.Store.Drone("drone-1")
		return d.State == store.StateEnded
	})
	if d, _ := c.srv.Store.Drone("drone-2"); d.State != store.StateLive || d.Predecessor != "drone-1" {
		t.Errorf("the fresh body is %+v", d)
	}
}

func TestTheQueenHandsOver(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	c.must(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Text: "Half done."}, nil)

	if code := c.call("block:queen", "POST", "/v1/handover", api.HandoverRequest{}, nil); code != http.StatusBadRequest {
		t.Errorf("a handover without a directive answered %d", code)
	}
	if code := c.call("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: "nope"}, nil); code != http.StatusNotFound {
		t.Errorf("a handover of nothing answered %d", code)
	}

	// A drone that still runs is not closed by accident.
	if code := c.call("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: "work"}, nil); code != http.StatusConflict {
		t.Errorf("a handover over a running drone answered %d", code)
	}
	if c.rex.isClosed(started.RexBlock) || len(c.rex.started) != 1 {
		t.Fatal("a refused handover closed or started a tab")
	}

	var next api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: "work", Replace: true}, &next)
	if next.Drone != "drone-2" || next.Text != "" {
		t.Fatalf("handover answered %+v", next)
	}
	if !c.rex.isClosed(started.RexBlock) {
		t.Error("the old body's tab is still open")
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.State != store.StateEnded {
		t.Errorf("the old body is %s", d.State)
	}
	var brief api.Text
	c.must(next.RexBlock, "GET", "/v1/brief", nil, &brief)
	if !strings.Contains(brief.Text, "over from drone-1") || !strings.Contains(brief.Text, "Half done.") {
		t.Errorf("the fresh body's brief:\n%s", brief.Text)
	}
}

// A directive whose drone's tab was closed gets a fresh body that carries on
// from the record, and a restart of the vinculum loses nothing.
func TestRestartAndFreshBodyAfterATabIsClosed(t *testing.T) {
	c := newCube(t)
	words := "Build the thing."
	started := c.newDirective(words)
	c.must(started.RexBlock, "POST", "/v1/note", api.NoteRequest{Kind: "state", Text: "Foundation laid."}, nil)
	second := c.newDirective("other work")

	c.stop()
	c.rex.Close(context.Background(), "", started.RexBlock) // the tab is closed while the vinculum is down
	c.start()

	var l api.Listing
	c.must("", "GET", "/v1/ls", nil, &l)
	if len(l.Directives) != 2 {
		t.Fatalf("listing after a restart: %+v", l)
	}
	if got := l.Directives[0]; got.ID != started.Directive || len(got.Drones) != 0 {
		t.Errorf("the directive whose tab was closed: %+v", got)
	}
	if got := l.Directives[1]; len(got.Drones) != 1 || got.Drones[0].Designation != "drone-2" || got.Drones[0].Status != rex.StatusDone {
		t.Errorf("the directive whose drone still runs: %+v", got)
	}
	// The surviving drone is still known by its terminal.
	c.must(second.RexBlock, "GET", "/v1/brief", nil, nil)
	if code := c.call(started.RexBlock, "GET", "/v1/brief", nil, nil); code != http.StatusForbidden {
		t.Errorf("the closed tab is still a drone: %d", code)
	}

	var next api.Started
	c.must("", "POST", "/v1/handover", api.HandoverRequest{Directive: started.Directive}, &next)
	if next.Drone != "drone-3" {
		t.Fatalf("the fresh body is %s; designations must not be reused", next.Drone)
	}
	var brief api.Text
	c.must(next.RexBlock, "GET", "/v1/brief", nil, &brief)
	for _, want := range []string{words, "Foundation laid.", "over from drone-1"} {
		if !strings.Contains(brief.Text, want) {
			t.Errorf("the fresh body's brief lacks %q:\n%s", want, brief.Text)
		}
	}
}

func TestWatchStreamsEvents(t *testing.T) {
	c := newCube(t)
	req, _ := http.NewRequest("GET", c.url+"/v1/watch", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	started := c.newDirective("watch me")
	dec := json.NewDecoder(res.Body)
	var kinds []string
	for len(kinds) < 2 {
		var e api.Event
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		if e.Directive != started.Directive {
			t.Errorf("event for %q", e.Directive)
		}
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []string{"directive.created", "drone.started"}) {
		t.Errorf("events %v", kinds)
	}
}

// The Queen closes a drone's tab and hands the directive over at once: the
// closed tab's drone is not in her way.
func TestTheQueenHandsOverRightAfterClosingATab(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	c.rex.Close(context.Background(), "", started.RexBlock)

	var next api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: "work"}, &next)
	if next.Drone != "drone-2" {
		t.Fatalf("handover answered %+v", next)
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.State != store.StateEnded {
		t.Errorf("the drone whose tab was closed is %s", d.State)
	}
}

func TestATabThatDoesNotStart(t *testing.T) {
	c := newCube(t)
	c.rex.fail(&c.rex.failStart, errors.New("rex is down"))
	var e api.Error
	body, _ := json.Marshal(api.NewRequest{Words: "work", Dir: c.work})
	res, err := http.Post(c.url+"/v1/new", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(res.Body).Decode(&e)
	res.Body.Close()
	if res.StatusCode != http.StatusInternalServerError || !strings.Contains(e.Error, "borg handover") || !strings.Contains(e.Error, "rex is down") {
		t.Fatalf("new answered %d %q", res.StatusCode, e.Error)
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.State != store.StateEnded {
		t.Errorf("the drone without a terminal is %s", d.State)
	}

	// The directive exists, and a hand over gives it its body.
	c.rex.fail(&c.rex.failStart, nil)
	var next api.Started
	c.must("", "POST", "/v1/handover", api.HandoverRequest{Directive: "work"}, &next)
	var brief api.Text
	c.must(next.RexBlock, "GET", "/v1/brief", nil, &brief)
	if next.Drone != "drone-2" || !strings.Contains(brief.Text, "work") {
		t.Errorf("handover answered %+v", next)
	}
}

func TestAReplaceThatCannotCloseTheOldTab(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	c.rex.fail(&c.rex.failClose, errors.New("rex is down"))
	if code := c.call("", "POST", "/v1/handover", api.HandoverRequest{Directive: "work", Replace: true}, nil); code != http.StatusInternalServerError {
		t.Errorf("handover answered %d", code)
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.State != store.StateLive || c.rex.tabs() != 1 {
		t.Errorf("after a failed close: drone-1 is %s, %d tabs were started", d.State, c.rex.tabs())
	}
	c.must(started.RexBlock, "GET", "/v1/brief", nil, nil)
}

func TestReconcile(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	ctx := context.Background()

	// A drone whose terminal is being started has no block yet.
	starting, err := c.srv.Store.NewDrone("drone", store.Drone{Directive: started.Directive, Harness: "claude", Dir: c.work, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	// One that never got a block is gone.
	lost, err := c.srv.Store.NewDrone("drone", store.Drone{Directive: started.Directive, Harness: "claude", Dir: c.work, StartedAt: time.Now().Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}

	// Without an answer from Rex nothing is concluded.
	c.rex.Close(ctx, "", started.RexBlock)
	c.rex.fail(&c.rex.failLive, errors.New("rex is down"))
	if err := c.srv.reconcile(ctx); err == nil {
		t.Error("reconcile without Rex reported no error")
	}
	if d, _ := c.srv.Store.Drone("drone-1"); d.State != store.StateLive {
		t.Errorf("without Rex, drone-1 is %s", d.State)
	}

	c.rex.fail(&c.rex.failLive, nil)
	if err := c.srv.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	for designation, want := range map[string]string{"drone-1": store.StateEnded, starting.Designation: store.StateLive, lost.Designation: store.StateEnded} {
		if d, _ := c.srv.Store.Drone(designation); d.State != want {
			t.Errorf("%s is %s, want %s", designation, d.State, want)
		}
	}
}

// A hook can run before the vinculum has recorded the new tab's block. The
// drone is then known by its designation.
func TestAHookBeforeTheBlockIsRecorded(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	starting, err := c.srv.Store.NewDrone("drone", store.Drone{Directive: started.Directive, Harness: "claude", Dir: c.work, StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	hook := func(designation string) string {
		body, _ := json.Marshal(api.HookRequest{Harness: "claude", Event: "start", Input: json.RawMessage(`{}`)})
		req, _ := http.NewRequest("POST", c.url+"/v1/hook", bytes.NewReader(body))
		req.Header.Set(api.BlockHeader, "block:not-recorded-yet")
		req.Header.Set(api.DroneHeader, designation)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out api.HookResponse
		json.NewDecoder(res.Body).Decode(&out)
		return out.Stdout
	}
	if out := hook(starting.Designation); !strings.Contains(out, "You are "+starting.Designation) {
		t.Errorf("the start hook of a drone without a block printed %q", out)
	}
	// A drone whose block is recorded is known by that block alone.
	if out := hook("drone-1"); out != "" {
		t.Errorf("a designation with another block printed %q", out)
	}
}

func TestTwoHandoversAtOnceStartOneBody(t *testing.T) {
	c := newCube(t)
	started := c.newDirective("work")
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- c.call(started.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, nil) }()
	}
	got := []int{<-codes, <-codes}
	slices.Sort(got)
	if !slices.Equal(got, []int{http.StatusOK, http.StatusConflict}) {
		t.Errorf("two handovers answered %v", got)
	}
	if c.rex.tabs() != 2 {
		t.Errorf("%d tabs were started", c.rex.tabs())
	}
}

func TestADroneThatNeverEndsItsLastTurnIsClosed(t *testing.T) {
	c := newCube(t)
	c.srv.RetireTimeout = 20 * time.Millisecond
	started := c.newDirective("work")
	c.must(started.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, nil)
	eventually(t, "the old tab closes without a stop hook", func() bool { return c.rex.isClosed(started.RexBlock) })
	eventually(t, "the old drone is ended", func() bool {
		d, _ := c.srv.Store.Drone("drone-1")
		return d.State == store.StateEnded
	})
}

// Serve brings the drones in line with Rex when it starts, closes the tabs
// of drones that handed over before the last stop, and stops at once even
// with a watcher attached.
func TestServe(t *testing.T) {
	c := newCube(t)
	closed := c.newDirective("its tab gets closed")
	handed := c.newDirective("it hands over")
	c.srv.RetireAfter = time.Hour // the vinculum stops before the old tab closes
	c.must(handed.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, nil)
	c.hook(handed.RexBlock, "stop", `{}`)
	c.stop()
	c.rex.Close(context.Background(), "", closed.RexBlock)

	c.open()
	defer c.srv.Store.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.url = "http://" + l.Addr().String()
	served := make(chan error, 1)
	go func() { served <- c.srv.Serve(context.Background(), l) }()

	eventually(t, "the drone whose tab was closed is ended", func() bool {
		d, _ := c.srv.Store.Drone("drone-1")
		return d.State == store.StateEnded
	})
	eventually(t, "the tab of the drone that handed over closes", func() bool { return c.rex.isClosed(handed.RexBlock) })
	if d, _ := c.srv.Store.Drone("drone-3"); d.State != store.StateLive {
		t.Errorf("the fresh body is %s", d.State)
	}

	watch, err := http.Get(c.url + "/v1/watch")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Body.Close()
	var st api.Status
	c.must("", "POST", "/v1/stop", nil, &st)
	if st.Cube != "test" || st.PID == 0 {
		t.Errorf("stop answered %+v", st)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return while a watcher was attached")
	}
}

// here is the machine the tests run on, for those that look at a repository
// themselves.
var here = site{}

func git(dir string, args ...string) (string, error) { return here.git(dir, args...) }

func underway(dir string) string { return here.underway(dir) }

func trusted(dir string) []string { return here.trusted(dir) }
