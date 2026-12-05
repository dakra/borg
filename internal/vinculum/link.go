package vinculum

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// Reach is what the vinculum needs of the Rex server of another machine:
// its terminals, and the means to set a link up there.
type Reach interface {
	Terminals
	// Wait runs a command there and returns its exit status.
	Wait(ctx context.Context, session string, argv ...string) (int, error)
	// Copy copies a file, or with tree a directory, between the machines.
	// A name that begins with a colon is on the other machine.
	Copy(ctx context.Context, session, from, to string, tree bool) error
	// Forward brings a socket of this machine to the other one: what
	// connects to there is connected to here, until stop is called. gone
	// is closed when the forward has ended.
	Forward(ctx context.Context, session, there, here string) (stop func(), gone <-chan struct{}, err error)
}

// LinkEnv names the environment variable that holds a link's token for the
// `borg link` that serves it.
const LinkEnv = "BORG_LINK"

var (
	// linkHold is how long a poll of a link waits for work, and linkQuiet
	// how long a link may go without a poll before it counts as down.
	linkHold  = 10 * time.Second
	linkQuiet = 25 * time.Second
	// linkStart is how long the far end of a new link gets to call back,
	// and linkRetry how long a link that could not be set up is left
	// alone.
	linkStart = 20 * time.Second
	linkRetry = 30 * time.Second
)

// link is the vinculum's hold on another machine: the cube's directory
// there with the borg binary in it, the forward that brings the vinculum's
// socket there, and the `borg link` that does there what the vinculum asks.
type link struct {
	host    string
	token   string
	reach   Reach
	session string // the cube's Rex session on the machine
	block   string // the tab of its `borg link`

	root     string // the cube's directory on the machine
	home     string // the home directory there
	borg     string // the borg binary there
	socket   string // the vinculum's socket there
	hooks    string // the directory of the git hooks there
	adapters map[string]harness.Adapter

	stop  func()          // ends the forward
	gone  <-chan struct{} // closed when the forward has ended
	queue chan *job       // work for the far end
	first chan struct{}   // closed when the far end has asked for work once
	lost  chan struct{}   // closed when the far end is known to be gone

	mu      sync.Mutex
	seen    time.Time       // when the far end last asked for work
	dropped bool            // lost is closed
	jobs    map[string]*job // by id: those whose result is waited for
}

// job is one operation for the far end of a link.
type job struct {
	id   string
	op   machine.Op
	done chan machine.Result
}

// linkState is what the vinculum knows of its link to one machine.
type linkState struct {
	setup sync.Mutex // held while the link is set up

	// Guarded by Server.linkMu.
	link    *link // the link that stands
	pending *link // the link that is being set up: its far end calls already
	err     error // why the link could not be set up
	tried   time.Time
}

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// alive reports whether the forward stands and the far end asks for work.
func (l *link) alive() bool {
	select {
	case <-l.gone:
		return false
	case <-l.lost:
		return false
	default:
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Since(l.seen) < linkQuiet
}

// drop marks the far end as gone.
func (l *link) drop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.dropped {
		l.dropped = true
		close(l.lost)
	}
}

func (l *link) touch() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen.IsZero() {
		close(l.first)
	}
	l.seen = time.Now()
}

// close ends the forward and the far end.
func (l *link) close(ctx context.Context) {
	l.drop()
	if l.stop != nil {
		l.stop()
	}
	if l.block != "" {
		_ = l.reach.Close(ctx, l.session, l.block)
	}
}

// errLinkDown is the error of a link whose far end does not answer.
var errLinkDown = errors.New("its borg link no longer answers")

// do has the far end carry an operation out, and waits for what came of it.
// sent reports whether the far end may have been given the operation: one
// that was not can be asked for again.
func (l *link) do(op machine.Op) (res machine.Result, sent bool, err error) {
	if !l.alive() {
		return res, false, errLinkDown
	}
	j := &job{id: newToken(), op: op, done: make(chan machine.Result, 1)}
	l.mu.Lock()
	l.jobs[j.id] = j
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.jobs, j.id)
		l.mu.Unlock()
	}()
	limit := op.Timeout
	if limit <= 0 {
		limit = machine.DefaultTimeout
	}
	over := time.NewTimer(limit + linkQuiet)
	defer over.Stop()
	check := time.NewTicker(time.Second)
	defer check.Stop()
	queue := l.queue
	for {
		select {
		case queue <- j:
			queue, sent = nil, true // handed out: what is left is to wait
		case res := <-j.done:
			return res, true, nil
		case <-over.C:
			return res, sent, errors.New("it did not answer in time")
		case <-l.lost:
			return res, sent, errLinkDown
		case <-l.gone:
			return res, sent, errLinkDown
		case <-check.C:
			if !l.alive() {
				return res, sent, errLinkDown
			}
		}
	}
}

// rex returns the Rex server that holds the terminals of a machine.
func (s *Server) rex(host string) Terminals {
	if host == "" || s.Reach == nil {
		return s.Rex
	}
	return s.Reach(host)
}

// linked reports whether the link to a machine stands, without setting it
// up. The Queen's own machine needs none.
func (s *Server) linked(host string) bool {
	if host == "" {
		return true
	}
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	st := s.links[host]
	return st != nil && st.link != nil && st.link.alive()
}

// link returns the link to a machine, and sets it up when it does not
// stand. A machine that could not be linked is not tried again at once,
// unless the one who asked gave up before that was known.
func (s *Server) link(ctx context.Context, host string) (*link, error) {
	if s.Reach == nil {
		return nil, errors.New("this vinculum reaches no other machine")
	}
	s.linkMu.Lock()
	if s.links == nil {
		s.links = map[string]*linkState{}
	}
	st := s.links[host]
	if st == nil {
		st = &linkState{}
		s.links[host] = st
	}
	l := st.link
	s.linkMu.Unlock()
	if l != nil && l.alive() {
		return l, nil
	}

	st.setup.Lock()
	defer st.setup.Unlock()
	s.linkMu.Lock()
	l, err, tried := st.link, st.err, st.tried
	s.linkMu.Unlock()
	switch {
	case l != nil && l.alive():
		return l, nil
	case l == nil && err != nil && time.Since(tried) < linkRetry:
		return nil, err
	}
	if l != nil {
		l.close(ctx)
	}
	l, err = s.linkUp(ctx, host, st)
	if err != nil && ctx.Err() != nil {
		s.linkMu.Lock()
		st.link, st.err = nil, nil
		s.linkMu.Unlock()
		return nil, err
	}
	s.linkMu.Lock()
	st.link, st.err, st.tried = l, err, time.Now()
	s.linkMu.Unlock()
	if err != nil {
		s.logf("no link to %s: %v", host, err)
		return nil, err
	}
	s.logf("linked to %s, with the cube in %s there", host, l.root)
	return l, nil
}

// linkUp sets the link to a machine up: it finds the cube's directory
// there, copies the borg binary into it unless it is there, forwards the
// vinculum's socket, starts `borg link` and waits until that calls back.
func (s *Server) linkUp(ctx context.Context, host string, st *linkState) (*link, error) {
	r := s.Reach(host)
	session, shell, err := r.EnsureSession(ctx, "borg-"+s.Cube, "/")
	if err != nil {
		return nil, err
	}
	// A new session comes with a shell tab, which goes once the session
	// holds a tab of borg's.
	defer func() {
		if shell != "" {
			if err := r.Close(ctx, session, shell); err != nil {
				s.logf("close the shell tab %s on %s: %v", shell, host, err)
			}
		}
	}()
	tmp, err := os.MkdirTemp("", "borg-link-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	// The cube's directory there, the home directory, what kind of
	// machine it is, and the binaries it has.
	// The directory is the account's alone: the socket in it lets in
	// whoever can reach it.
	there := ".borg/" + s.Cube
	script := fmt.Sprintf(`umask 077 && mkdir -p "$HOME/%[1]s/bin" && chmod 700 "$HOME/%[1]s" && cd "$HOME/%[1]s" && { pwd -P && echo "$HOME" && uname -sm && ls bin; } > where`, there)
	if code, err := r.Wait(ctx, session, "sh", "-c", script); err != nil {
		return nil, err
	} else if code != 0 {
		return nil, fmt.Errorf("the cube's directory ~/%s could not be made there (exit status %d)", there, code)
	}
	where := filepath.Join(tmp, "where")
	if err := r.Copy(ctx, session, ":~/"+there+"/where", where, false); err != nil {
		return nil, err
	}
	content, err := os.ReadFile(where)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) < 3 || !path.IsAbs(lines[0]) || !path.IsAbs(lines[1]) {
		return nil, fmt.Errorf("the machine did not say where the cube's directory is: %q", content)
	}
	root, home, have := lines[0], lines[1], lines[3:]
	binary, err := s.binaryFor(lines[2])
	if err != nil {
		return nil, err
	}
	id, err := fileID(binary)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(have, id) {
		staged := filepath.Join(tmp, filepath.FromSlash(there), "bin", id, "borg")
		if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
			return nil, err
		}
		if err := copyFile(binary, staged); err != nil {
			return nil, err
		}
		if err := r.Copy(ctx, session, filepath.Join(tmp, ".borg"), ":~/", true); err != nil {
			return nil, fmt.Errorf("copy borg to %s: %w", host, err)
		}
	}

	l := &link{
		host: host, token: newToken(), reach: r, session: session,
		root: root, home: home, borg: path.Join(root, "bin", id, "borg"),
		socket: path.Join(root, "vinculum.sock"), hooks: path.Join(root, "githooks"),
		queue: make(chan *job), first: make(chan struct{}), lost: make(chan struct{}), jobs: map[string]*job{},
	}
	fake := ""
	if f, ok := s.Adapters["fake"].(harness.Fake); ok {
		fake = f.Bin
	}
	l.adapters = harness.Adapters(path.Join(root, "harness"), fake)
	if l.stop, l.gone, err = r.Forward(ctx, session, l.socket, s.Socket); err != nil {
		return nil, err
	}
	// The far end is known by its token from its first call on. The
	// link stands for others once the machine is prepared.
	s.linkMu.Lock()
	st.pending = l
	s.linkMu.Unlock()
	defer func() {
		s.linkMu.Lock()
		st.pending = nil
		s.linkMu.Unlock()
	}()
	fail := func(err error) (*link, error) {
		l.close(ctx)
		return nil, err
	}
	l.block, err = r.Start(ctx, rex.StartOptions{
		Session: session, Dir: root, Label: "borg link",
		Env:  map[string]string{"BORG_SOCKET": l.socket, LinkEnv: l.token},
		Argv: []string{l.borg, "link"},
	})
	if err != nil {
		return fail(err)
	}
	called := time.NewTimer(linkStart)
	defer called.Stop()
	select {
	case <-l.first:
	case <-l.gone:
		return fail(errors.New("the forward of the vinculum's socket ended"))
	case <-called.C:
		return fail(fmt.Errorf("`borg link` did not call back through %s in %s", l.socket, linkStart))
	}
	res, _, err := l.do(machine.Op{Kind: machine.Prepare, Path: root, Borg: l.borg, Fake: fake})
	if err == nil && res.Error != "" {
		err = errors.New(res.Error)
	}
	if err != nil {
		return fail(err)
	}
	// Binaries of earlier versions go when no drone runs there that was
	// started with one.
	if drones, err := s.Store.Drones(true); err == nil && !slices.ContainsFunc(drones, func(d store.Drone) bool { return d.Host == host }) {
		_, _, _ = l.do(machine.Op{Kind: machine.Run, Dir: path.Join(root, "bin"), Argv: []string{
			"sh", "-c", `for d in *; do [ "$d" = "$1" ] || rm -rf -- "$d"; done`, "sh", id}})
	}
	return l, nil
}

// binaryFor returns the borg binary for a machine that names its kind as
// uname -sm does: the vinculum's own for a machine like the Queen's, else
// the file borg-OS-ARCH beside it.
func (s *Server) binaryFor(uname string) (string, error) {
	kind := strings.Fields(uname)
	if len(kind) != 2 {
		return "", fmt.Errorf("the machine did not say what kind it is: %q", uname)
	}
	goos, goarch := strings.ToLower(kind[0]), kind[1]
	switch goarch {
	case "x86_64":
		goarch = "amd64"
	case "aarch64":
		goarch = "arm64"
	}
	if goos == runtime.GOOS && goarch == runtime.GOARCH {
		return s.BorgBin, nil
	}
	binary := filepath.Join(filepath.Dir(s.BorgBin), "borg-"+goos+"-"+goarch)
	if _, err := os.Stat(binary); err != nil {
		return "", fmt.Errorf("the machine is %s/%s, and there is no %s: `make cross` builds it", goos, goarch, binary)
	}
	return binary, nil
}

// fileID names a file by what is in it.
func fileID(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// relink sets up again the links to the machines that drones run on: a
// drone there reaches the vinculum through its link's forward.
func (s *Server) relink(ctx context.Context) {
	drones, err := s.Store.Drones(true)
	if err != nil {
		return
	}
	var hosts []string
	for _, d := range drones {
		if d.Host != "" && !slices.Contains(hosts, d.Host) {
			hosts = append(hosts, d.Host)
		}
	}
	for _, host := range hosts {
		if ctx.Err() != nil {
			return
		}
		_, _ = s.link(ctx, host)
	}
}

// unlink ends the forwards of all links.
func (s *Server) unlink() {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	for _, st := range s.links {
		for _, l := range []*link{st.link, st.pending} {
			if l != nil && l.stop != nil {
				l.stop()
			}
		}
	}
}

// linkOf returns the link that stands with the token.
func (s *Server) linkOf(token string) *link {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	for _, st := range s.links {
		for _, l := range []*link{st.link, st.pending} {
			if l != nil && token != "" && l.token == token {
				return l
			}
		}
	}
	return nil
}

// linkPoll answers the far end of a link that asks for work: with an
// operation, or with nothing when there was none for a while. A far end
// whose link no longer stands is told that it is gone.
func (s *Server) linkPoll(w http.ResponseWriter, r *http.Request) {
	var poll machine.Poll
	if err := json.NewDecoder(r.Body).Decode(&poll); err != nil {
		writeError(w, errorf(http.StatusBadRequest, "bad request: %v", err))
		return
	}
	l := s.linkOf(poll.Token)
	if l == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	l.touch()
	hold := time.NewTimer(linkHold)
	defer hold.Stop()
	select {
	case j := <-l.queue:
		// Work that did not get through is not waited for.
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(machine.Work{ID: j.id, Op: j.op})
		if err == nil {
			err = http.NewResponseController(w).Flush()
		}
		if err != nil {
			l.drop()
		}
	case <-hold.C:
		w.WriteHeader(http.StatusNoContent)
	case <-l.gone:
		w.WriteHeader(http.StatusNoContent)
	case <-l.lost:
		w.WriteHeader(http.StatusGone)
	case <-r.Context().Done():
	}
	// A far end that is there waits for its answer.
	if r.Context().Err() != nil {
		l.drop()
	}
}

// linkDone takes what came of an operation from the far end of a link.
func (s *Server) linkDone(w http.ResponseWriter, r *http.Request) {
	var done machine.Done
	if err := json.NewDecoder(r.Body).Decode(&done); err != nil {
		writeError(w, errorf(http.StatusBadRequest, "bad request: %v", err))
		return
	}
	l := s.linkOf(done.Token)
	if l == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	l.mu.Lock()
	j := l.jobs[done.ID]
	l.mu.Unlock()
	if j != nil {
		select {
		case j.done <- done.Result:
		default:
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
