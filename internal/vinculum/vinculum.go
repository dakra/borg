// Package vinculum is the one long-running part of a cube. It knows the
// drones, starts their bodies, keeps the directive records and answers every
// borg command. Only the vinculum touches the cube's home.
package vinculum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// Version is the borg version the vinculum reports.
const Version = "0.1.0"

// Terminals is what the vinculum needs from Rex.
type Terminals interface {
	Start(ctx context.Context, o rex.StartOptions) (block string, err error)
	LiveBlocks(ctx context.Context) (map[string]bool, error)
	SessionOf(ctx context.Context, block string) (string, error)
	EnsureSession(ctx context.Context, label, dir string) (session, shell string, err error)
	Sessions(ctx context.Context) ([]rex.Session, error)
	Blocks(ctx context.Context, session string) ([]string, error)
	KillSession(ctx context.Context, session string) error
	Status(ctx context.Context, session, block string) (rex.Status, error)
	Paste(ctx context.Context, session, block, text string) error
	Close(ctx context.Context, session, block string) error
}

// Server is a cube's vinculum.
type Server struct {
	Cube  string
	Home  *home.Home
	Store *store.Store
	Rex   Terminals
	// Reach returns the Rex server of another machine, by the name Rex
	// has for it. Without it the cube's drones run on the Queen's machine
	// only.
	Reach    func(host string) Reach
	Adapters map[string]harness.Adapter
	// Shared is the subscriptions.toml of borg's config directory, which
	// says what the cube's cube.toml leaves open; empty for none.
	Shared  string
	BorgBin string // the borg binary that drones run
	Socket  string // the socket drones call back on
	// GitHooks is the directory of the hooks git runs for drones; without
	// it drones run git as the Queen does.
	GitHooks string
	// Gh is the GitHub client that opens pull requests; "gh" when empty.
	Gh string
	// DroneEnv is added to the environment of every drone on the Queen's
	// machine.
	DroneEnv map[string]string
	Log      *log.Logger

	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// RetireAfter is how long the tab of a drone that is done stays open
	// after its last turn, or after a restart of the vinculum: a drone
	// that handed over, or one that answered the question it was started
	// for. RetireTimeout closes the tab when that turn never ends.
	RetireAfter   time.Duration
	RetireTimeout time.Duration
	// ReconcileEvery is how often drones are compared with the live Rex
	// blocks. Zero turns the periodic check off.
	ReconcileEvery time.Duration
	// DeliverEvery is how often waiting mail is offered to drones at rest.
	// Zero turns the periodic offer off.
	DeliverEvery time.Duration
	// WakeRetry is how long a wake gets to deliver mail before the wake
	// line is typed again. After WakeTries wakes the mail is reported as
	// stuck.
	WakeRetry time.Duration
	WakeTries int
	// PresenceFor is how long a report of where the Queen is holds.
	PresenceFor time.Duration
	// AskWait is the longest `borg ask` waits for an answer, and the
	// longest a command waits for an action the vinculum performs.
	AskWait time.Duration
	// NamerWait is how long a new directive waits for its namer; ten
	// seconds when zero.
	NamerWait time.Duration
	// RunTimeout stops a command line that does not end, of `borg act run`
	// or of an area's setup; half an hour when zero.
	RunTimeout time.Duration

	bus  bus
	stop context.CancelFunc

	retireMu sync.Mutex
	retiring map[string]*time.Timer // by designation: closes the drone's tab

	// bodies serialises every change of which drones a directive has, so
	// two hand overs of one directive cannot both start a body, and two
	// requests cannot both take the last place in a budget.
	bodies sync.Mutex

	// background counts the deliveries, actions and setup commands that
	// run on their own.
	background sync.WaitGroup

	// acting serialises the lasting actions on repositories. inboxMu
	// guards the notices added to the inbox, answering, the approvals
	// whose answer is being carried out, and stepping: by directive, how
	// many steps under a grant still run for its drone.
	acting    sync.Mutex
	inboxMu   sync.Mutex
	answering map[int64]bool
	stepping  map[string]int

	// planMu serialises putting up a plan and accepting one, so that an
	// accept cannot stand for a plan that took the place of the one she
	// accepted.
	planMu sync.Mutex

	// turnsMu serialises the looks for drones that wait for the Queen's
	// words, and what the prompt of a request's drone takes back of them.
	turnsMu sync.Mutex

	// consolidating serialises the start of the bodies that consolidate
	// areas. memoryMu guards settled: by area, the size a consolidation
	// left it at.
	consolidating sync.Mutex
	memoryMu      sync.Mutex
	settled       map[string]int

	// setupMu guards settingUp: the directives in whose new worktree the
	// setup command of their area still runs, each with whether a drone was
	// told to wait for it.
	setupMu   sync.Mutex
	settingUp map[string]bool

	// linkMu guards links: by machine, the vinculum's link to it.
	linkMu sync.Mutex
	links  map[string]*linkState

	mailMu  sync.Mutex
	wakes   map[string]*wake        // by directive: the wakes typed for its waiting mail
	waiters map[int64]chan struct{} // by question: closed when its answer arrives
	nudged  map[string]bool         // by designation: bodies reminded to answer their question
	halted  map[string]string       // by designation: blocked or error, where its harness reported that on the last look

	// scheduled holds, by designation, the prompts a drone's harness
	// submits by itself at times set, as its last stop hook said. mailMu
	// guards it.
	scheduled map[string][]harness.Scheduled
	// inBackground holds, by designation, the work that a drone's harness
	// runs in the background, as its last stop hook said, by its ID with
	// when a stop hook first named it. mailMu guards it.
	inBackground map[string]map[string]time.Time
	// errorHeld holds by designation the drones whose failed turn is looked
	// at for its quota, or that wait for a body after their quota ran out:
	// the error their harness shows is not told.
	errorHeld map[string]bool
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Printf(format, args...)
	}
}

// caller is who sent a request: a drone, or the Queen when drone is nil.
type caller struct {
	block string
	drone *store.Drone
	// was names the drone whose terminal a caller without a live drone
	// sits in: one that has ended.
	was  string
	gone <-chan struct{} // closed when the caller no longer waits for the answer
}

// queen refuses a caller that is no live drone and still not the Queen: the
// terminal of a drone that has ended.
func (c caller) queen() error {
	if c.drone == nil && c.was != "" {
		return errorf(http.StatusForbidden, "this command is the Queen's, and this is the terminal of the drone %s", c.was)
	}
	return nil
}

// httpError is an error with the HTTP status it is answered with.
type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func errorf(code int, format string, args ...any) error {
	return &httpError{code: code, msg: fmt.Sprintf(format, args...)}
}

// Who may call an endpoint.
const (
	anyone = iota
	queenOnly
	droneOnly
)

// identify finds out who sent a request and refuses it when the endpoint is
// not theirs. A drone is known by its block, or by its designation while its
// terminal is being started.
func (s *Server) identify(r *http.Request, who int) (caller, error) {
	c := caller{block: r.Header.Get(api.BlockHeader), gone: r.Context().Done()}
	d, err := s.Store.DroneByBlock(c.block)
	if errors.Is(err, store.ErrNoDrone) {
		d, err = s.Store.DroneStarting(r.Header.Get(api.DroneHeader))
	}
	switch {
	case err == nil:
		c.drone = &d
	case !errors.Is(err, store.ErrNoDrone):
		return c, err
	default:
		c.was = r.Header.Get(api.DroneHeader)
	}
	switch {
	case who == queenOnly && c.drone != nil:
		return c, errorf(http.StatusForbidden, "this command is the Queen's; %s cannot run it", c.drone.Designation)
	case who == queenOnly && c.drone == nil:
		if err := c.queen(); err != nil {
			return c, err
		}
	case who == droneOnly && c.drone == nil:
		return c, errorf(http.StatusForbidden, "this command is for drones; this terminal is not one")
	}
	return c, nil
}

// handle wraps an endpoint: it identifies the caller, enforces who may call,
// decodes the request and encodes the answer. The endpoint runs to its end
// even when the caller goes away, so a started change is never left half done.
func handle[Req, Res any](s *Server, who int, fn func(ctx context.Context, c caller, req Req) (Res, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.identify(r, who)
		if err != nil {
			writeError(w, err)
			return
		}
		var req Req
		if r.Body != nil && r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeError(w, errorf(http.StatusBadRequest, "bad request: %v", err))
				return
			}
		}
		res, err := fn(context.WithoutCancel(r.Context()), c, req)
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(res)
	}
}

func writeError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var he *httpError
	var none *noBody
	var away *unreached
	switch {
	case errors.As(err, &he):
		code = he.code
	case errors.As(err, &none):
		code = http.StatusConflict
	case errors.As(err, &away):
		code = http.StatusServiceUnavailable
	case errors.Is(err, home.ErrNotFound), errors.Is(err, store.ErrNoDrone):
		code = http.StatusNotFound
	case errors.Is(err, home.ErrBadName):
		code = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(api.Error{Error: err.Error()})
}

// Handler returns the vinculum's HTTP API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", handle(s, anyone, s.status))
	mux.HandleFunc("POST /v1/stop", handle(s, queenOnly, s.stopRequest))
	mux.HandleFunc("POST /v1/new", handle(s, queenOnly, s.newDirective))
	mux.HandleFunc("GET /v1/ls", handle(s, queenOnly, s.list))
	mux.HandleFunc("POST /v1/cube", handle(s, queenOnly, s.cubeSettings))
	mux.HandleFunc("GET /v1/watch", s.watch)
	mux.HandleFunc("GET /v1/brief", handle(s, droneOnly, s.brief))
	mux.HandleFunc("POST /v1/note", handle(s, droneOnly, s.note))
	mux.HandleFunc("POST /v1/handover", handle(s, anyone, s.handover))
	mux.HandleFunc("POST /v1/hook", handle(s, anyone, s.hook))
	mux.HandleFunc("POST /v1/area", handle(s, anyone, s.area))
	mux.HandleFunc("POST /v1/learn", handle(s, anyone, s.learn))
	mux.HandleFunc("POST /v1/expire", handle(s, anyone, s.expire))
	mux.HandleFunc("POST /v1/pin", handle(s, queenOnly, s.pin))
	mux.HandleFunc("POST /v1/search", handle(s, anyone, s.search))
	mux.HandleFunc("POST /v1/request", handle(s, droneOnly, s.request))
	mux.HandleFunc("POST /v1/report", handle(s, droneOnly, s.report))
	mux.HandleFunc("POST /v1/plan", handle(s, droneOnly, s.plan))
	mux.HandleFunc("POST /v1/review", handle(s, droneOnly, s.review))
	mux.HandleFunc("POST /v1/ask", handle(s, droneOnly, s.ask))
	mux.HandleFunc("POST /v1/reply", handle(s, droneOnly, s.reply))
	mux.HandleFunc("POST /v1/mail", handle(s, droneOnly, s.mail))
	mux.HandleFunc("POST /v1/presence", handle(s, queenOnly, s.presence))
	mux.HandleFunc("POST /v1/budget", handle(s, queenOnly, s.budget))
	mux.HandleFunc("POST /v1/subscription", handle(s, queenOnly, s.subscription))
	mux.HandleFunc("POST /v1/usage", handle(s, queenOnly, s.usage))
	mux.HandleFunc("POST /v1/record", handle(s, queenOnly, s.record))
	mux.HandleFunc("POST /v1/grant", handle(s, queenOnly, s.grant))
	mux.HandleFunc("POST /v1/act", handle(s, droneOnly, s.act))
	mux.HandleFunc("POST /v1/settle", handle(s, droneOnly, s.settle))
	mux.HandleFunc("POST /v1/close", handle(s, anyone, s.closeDirective))
	mux.HandleFunc("POST /v1/inbox", handle(s, queenOnly, s.inbox))
	mux.HandleFunc("POST /v1/answer", handle(s, queenOnly, s.answerItem))
	mux.HandleFunc("POST "+machine.PollPath, s.linkPoll)
	mux.HandleFunc("POST "+machine.DonePath, s.linkDone)
	return mux
}

// Serve answers requests on the listener until ctx is cancelled or a stop is
// requested. Alongside, it brings the drones it remembers in line with Rex,
// once at the start and then every ReconcileEvery, sets up the links to the
// other machines that drones run on, puts the drones that wait for a person
// or for the Queen's words in the inbox, takes the mark off the subscriptions
// whose quota is back, and offers waiting mail every DeliverEvery.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	ctx, s.stop = context.WithCancel(ctx)
	defer s.stop()
	defer s.unlink()
	defer func() {
		s.retireMu.Lock()
		defer s.retireMu.Unlock()
		for _, timer := range s.retiring {
			timer.Stop()
		}
	}()

	s.resumeRetiring()
	go func() {
		check := func() {
			err := s.reconcile(ctx)
			if err == nil {
				err = s.dropEmptySessions(ctx)
			}
			if err != nil && ctx.Err() == nil {
				s.logf("reconcile: %v", err)
			}
			s.relink(ctx)
			if ctx.Err() != nil {
				return
			}
			s.watchBlocked(ctx)
			s.watchTurns("")
			s.lapse()
		}
		check()
		if s.ReconcileEvery <= 0 {
			return
		}
		t := time.NewTicker(s.ReconcileEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				check()
			}
		}
	}()

	if s.DeliverEvery > 0 {
		go func() {
			t := time.NewTicker(s.DeliverEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.deliverAll(ctx)
				}
			}
		}()
	}

	// Streams end with ctx, so a watcher does not hold up the shutdown.
	srv := &http.Server{Handler: s.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
		return nil
	}
}

func (s *Server) status(ctx context.Context, c caller, _ struct{}) (api.Status, error) {
	return api.Status{Cube: s.Cube, Home: s.Home.Dir, PID: os.Getpid(), Version: Version}, nil
}

func (s *Server) stopRequest(ctx context.Context, c caller, _ struct{}) (api.Status, error) {
	if s.stop != nil {
		// Answer first; the listener closes right after.
		time.AfterFunc(50*time.Millisecond, s.stop)
	}
	return s.status(ctx, c, struct{}{})
}

// watch streams events as lines of JSON until the client goes away.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	if _, err := s.identify(r, queenOnly); err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, errors.New("streaming is not supported"))
		return
	}
	events, cancel := s.bus.subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher.Flush()
	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-events:
			if enc.Encode(e) != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// publish sends an event to everyone watching.
func (s *Server) publish(kind, directive, drone, detail string) {
	s.bus.publish(api.Event{At: s.now(), Kind: kind, Directive: directive, Drone: drone, Detail: detail})
}

// bus fans events out to the watchers. A watcher that does not keep up
// loses events; it is a view, not a record.
type bus struct {
	mu   sync.Mutex
	subs map[chan api.Event]struct{}
}

func (b *bus) subscribe() (<-chan api.Event, func()) {
	ch := make(chan api.Event, 64)
	b.mu.Lock()
	if b.subs == nil {
		b.subs = map[chan api.Event]struct{}{}
	}
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

func (b *bus) publish(e api.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
