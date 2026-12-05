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
	EnsureSession(ctx context.Context, label, dir string) (string, error)
	Status(ctx context.Context, session, block string) (rex.Status, error)
	Close(ctx context.Context, session, block string) error
}

// Server is a cube's vinculum.
type Server struct {
	Cube     string
	Home     *home.Home
	Store    *store.Store
	Rex      Terminals
	Adapters map[string]harness.Adapter
	BorgBin  string // the borg binary that drones run
	Socket   string // the socket drones call back on
	// DroneEnv is added to every drone's environment.
	DroneEnv map[string]string
	Log      *log.Logger

	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// RetireAfter is how long the tab of a drone that handed over stays
	// open after its last turn, or after a restart of the vinculum.
	// RetireTimeout closes the tab when that turn never ends.
	RetireAfter   time.Duration
	RetireTimeout time.Duration
	// ReconcileEvery is how often drones are compared with the live Rex
	// blocks. Zero turns the periodic check off.
	ReconcileEvery time.Duration

	bus  bus
	stop context.CancelFunc

	retireMu sync.Mutex
	retiring map[string]*time.Timer // by designation: closes the drone's tab

	// bodies serialises every change of which drones a directive has, so
	// two hand overs of one directive cannot both start a body.
	bodies sync.Mutex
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
	c := caller{block: r.Header.Get(api.BlockHeader)}
	d, err := s.Store.DroneByBlock(c.block)
	if errors.Is(err, store.ErrNoDrone) {
		d, err = s.Store.DroneStarting(r.Header.Get(api.DroneHeader))
	}
	switch {
	case err == nil:
		c.drone = &d
	case !errors.Is(err, store.ErrNoDrone):
		return c, err
	}
	switch {
	case who == queenOnly && c.drone != nil:
		return c, errorf(http.StatusForbidden, "this command is the Queen's; %s cannot run it", c.drone.Designation)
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
	switch {
	case errors.As(err, &he):
		code = he.code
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
	mux.HandleFunc("GET /v1/watch", s.watch)
	mux.HandleFunc("GET /v1/brief", handle(s, droneOnly, s.brief))
	mux.HandleFunc("POST /v1/note", handle(s, droneOnly, s.note))
	mux.HandleFunc("POST /v1/handover", handle(s, anyone, s.handover))
	mux.HandleFunc("POST /v1/hook", handle(s, anyone, s.hook))
	return mux
}

// Serve answers requests on the listener until ctx is cancelled or a stop is
// requested. Alongside, it brings the drones it remembers in line with Rex:
// once at the start, then every ReconcileEvery.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	ctx, s.stop = context.WithCancel(ctx)
	defer s.stop()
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
			if err := s.reconcile(ctx); err != nil && ctx.Err() == nil {
				s.logf("reconcile: %v", err)
			}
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
