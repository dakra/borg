package vinculum

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// FirstPrompt is what every body is started with. The session-start hook
// has by then told it what borg is.
const FirstPrompt = "Run `borg brief` and follow it."

func (s *Server) newDirective(ctx context.Context, c caller, req api.NewRequest) (api.Started, error) {
	if req.Harness == "" {
		req.Harness = "claude"
	}
	if _, ok := s.Adapters[req.Harness]; !ok {
		return api.Started{}, errorf(http.StatusBadRequest, "unknown harness %q", req.Harness)
	}
	if !filepath.IsAbs(req.Dir) {
		return api.Started{}, errorf(http.StatusBadRequest, "the directory %q is not an absolute path", req.Dir)
	}
	if info, err := os.Stat(req.Dir); err != nil || !info.IsDir() {
		return api.Started{}, errorf(http.StatusBadRequest, "%s is not a directory", req.Dir)
	}
	words := strings.TrimSpace(req.Words)
	name := req.Name
	if name == "" {
		name = home.Slug(words)
	}
	if name == "" {
		return api.Started{}, errorf(http.StatusBadRequest, "give the directive a name or first words")
	}

	s.bodies.Lock()
	defer s.bodies.Unlock()
	d, err := s.Home.CreateDirective(home.Directive{
		Name:    name,
		State:   home.StateOpen,
		Asker:   home.AskerQueen,
		Dir:     req.Dir,
		Harness: req.Harness,
		Model:   req.Model,
		Created: s.now(),
	}, words)
	if err != nil {
		return api.Started{}, err
	}
	s.publish("directive.created", d.ID, "", "")

	session, err := s.sessionFor(ctx, c.block, d.Dir)
	if err != nil {
		return api.Started{}, fmt.Errorf("directive %s is created, but its drone did not start (`borg handover %s` tries again): %w", d.ID, d.ID, err)
	}
	drone, err := s.startDrone(ctx, d, "", session)
	if err != nil {
		return api.Started{}, fmt.Errorf("directive %s is created, but its drone did not start (`borg handover %s` tries again): %w", d.ID, d.ID, err)
	}
	return api.Started{Directive: d.ID, Drone: drone.Designation, RexBlock: drone.RexBlock}, nil
}

// sessionFor picks the Rex session a new tab opens in: the one the caller
// sits in, or the cube's own when the caller is outside Rex.
func (s *Server) sessionFor(ctx context.Context, callerBlock, dir string) (string, error) {
	if callerBlock != "" {
		if session, err := s.Rex.SessionOf(ctx, callerBlock); err == nil {
			return session, nil
		}
	}
	return s.Rex.EnsureSession(ctx, "borg-"+s.Cube, dir)
}

// startDrone starts a fresh body for a directive as a tab in a Rex session.
// predecessor names the drone it takes over from, if any.
func (s *Server) startDrone(ctx context.Context, d home.Directive, predecessor, session string) (store.Drone, error) {
	adapter, ok := s.Adapters[d.Harness]
	if !ok {
		return store.Drone{}, errorf(http.StatusBadRequest, "directive %s names the unknown harness %q", d.ID, d.Harness)
	}
	drone, err := s.Store.NewDrone("drone", store.Drone{
		Directive:   d.ID,
		Harness:     d.Harness,
		Model:       d.Model,
		Dir:         d.Dir,
		SessionID:   adapter.NewSessionID(),
		Predecessor: predecessor,
		StartedAt:   s.now(),
	})
	if err != nil {
		return drone, err
	}
	argv := append([]string{s.BorgBin, "drone-exec", "--"}, adapter.Argv(harness.Start{
		Model:     d.Model,
		SessionID: drone.SessionID,
		Name:      drone.Designation,
		Prompt:    FirstPrompt,
	})...)
	env := map[string]string{
		"BORG_SOCKET": s.Socket,
		"BORG_CUBE":   s.Cube,
		"BORG_DRONE":  drone.Designation,
	}
	maps.Copy(env, s.DroneEnv)
	block, err := s.Rex.Start(ctx, rex.StartOptions{
		Session: session,
		Dir:     d.Dir,
		Label:   drone.Designation,
		Env:     env,
		Argv:    argv,
	})
	if err != nil {
		s.end(drone, "its terminal did not start")
		return drone, err
	}
	if err := s.Store.Attach(drone.Designation, session, block); err != nil {
		// A tab the vinculum cannot find again must not stay open.
		if cerr := s.Rex.Close(ctx, session, block); cerr != nil {
			s.logf("close %s: %v", block, cerr)
		}
		s.end(drone, "its terminal could not be recorded")
		return drone, err
	}
	drone.RexSession, drone.RexBlock = session, block
	s.publish("drone.started", d.ID, drone.Designation, "")
	s.logf("%s started for %s in %s", drone.Designation, d.ID, block)
	return drone, nil
}

// end marks a drone as ended and tells the watchers why.
func (s *Server) end(d store.Drone, why string) {
	ended, err := s.Store.End(d.Designation, s.now())
	if err != nil {
		s.logf("end %s: %v", d.Designation, err)
	}
	if !ended {
		return
	}
	s.publish("drone.ended", d.Directive, d.Designation, why)
	s.logf("%s ended: %s", d.Designation, why)
}

// handover gives a directive a fresh body. A drone hands over its own
// directive and retires after its turn. The Queen names a directive; a body
// it still has is closed at once when she asks for that, and is in her way
// otherwise.
func (s *Server) handover(ctx context.Context, c caller, req api.HandoverRequest) (api.Started, error) {
	s.bodies.Lock()
	defer s.bodies.Unlock()
	if c.drone != nil {
		return s.droneHandover(ctx, c.drone.Designation, req)
	}
	if req.Directive == "" {
		return api.Started{}, errorf(http.StatusBadRequest, "name the directive to hand over")
	}
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Started{}, err
	}
	// A drone whose tab she just closed no longer runs.
	if err := s.reconcile(ctx); err != nil {
		s.logf("reconcile: %v", err)
	}
	drones, err := s.Store.Drones(false)
	if err != nil {
		return api.Started{}, err
	}
	predecessor := ""
	var running []store.Drone
	for _, old := range drones {
		if old.Directive != d.ID {
			continue
		}
		predecessor = old.Designation
		if old.State == store.StateLive {
			running = append(running, old)
		}
	}
	if len(running) > 0 && !req.Replace {
		return api.Started{}, errorf(http.StatusConflict,
			"%s still runs for %s: ask it to hand over, or pass --replace to close its terminal",
			running[len(running)-1].Designation, d.ID)
	}
	for _, old := range running {
		if err := s.Rex.Close(ctx, old.RexSession, old.RexBlock); err != nil {
			return api.Started{}, err
		}
		s.end(old, "the Queen handed the directive over")
	}
	session, err := s.sessionFor(ctx, c.block, d.Dir)
	if err != nil {
		return api.Started{}, err
	}
	fresh, err := s.startDrone(ctx, d, predecessor, session)
	if err != nil {
		return api.Started{}, err
	}
	return api.Started{Directive: d.ID, Drone: fresh.Designation, RexBlock: fresh.RexBlock}, nil
}

// droneHandover runs with s.bodies held.
func (s *Server) droneHandover(ctx context.Context, designation string, req api.HandoverRequest) (api.Started, error) {
	old, err := s.Store.Drone(designation)
	if err != nil {
		return api.Started{}, err
	}
	if old.State != store.StateLive || old.Activity == store.ActivityRetiring {
		return api.Started{}, errorf(http.StatusConflict, "%s has already handed over", old.Designation)
	}
	d, err := s.Home.Directive(old.Directive)
	if err != nil {
		return api.Started{}, err
	}
	if text := strings.TrimSpace(req.Text); text != "" {
		if err := s.Home.AppendRecord(d.ID, old.Designation, "hand over", text, s.now()); err != nil {
			return api.Started{}, err
		}
	}
	fresh, err := s.startDrone(ctx, d, old.Designation, old.RexSession)
	if err != nil {
		return api.Started{}, err
	}
	if err := s.Store.SetActivity(old.Designation, store.ActivityRetiring); err != nil {
		return api.Started{}, err
	}
	s.retireAfter(old, s.RetireTimeout)
	return api.Started{
		Directive: d.ID,
		Drone:     fresh.Designation,
		RexBlock:  fresh.RexBlock,
		Text: fresh.Designation + " takes this directive over from the record. " +
			"Say so in one line, then stop: do no more work here. This terminal closes after your reply.",
	}, nil
}

// retireAfter closes a retiring drone's tab after a delay. A later call for
// the same drone replaces an earlier one: the end of its last turn replaces
// the timeout that waits for that turn.
func (s *Server) retireAfter(d store.Drone, delay time.Duration) {
	s.retireMu.Lock()
	defer s.retireMu.Unlock()
	if prev := s.retiring[d.Designation]; prev != nil {
		prev.Stop()
	}
	if s.retiring == nil {
		s.retiring = map[string]*time.Timer{}
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.retireMu.Lock()
		if s.retiring[d.Designation] == timer {
			delete(s.retiring, d.Designation)
		}
		s.retireMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		current, err := s.Store.Drone(d.Designation)
		if err != nil || current.State != store.StateLive {
			return
		}
		if err := s.Rex.Close(ctx, current.RexSession, current.RexBlock); err != nil {
			s.logf("close %s: %v", d.Designation, err)
			return
		}
		s.end(current, "handed over")
	})
	s.retiring[d.Designation] = timer
}

// resumeRetiring closes the tabs of drones that handed over before the
// vinculum last stopped.
func (s *Server) resumeRetiring() {
	drones, err := s.Store.Drones(true)
	if err != nil {
		s.logf("resume retiring: %v", err)
		return
	}
	for _, d := range drones {
		if d.Activity == store.ActivityRetiring {
			s.retireAfter(d, s.RetireAfter)
		}
	}
}

// reconcile ends every drone whose Rex block is gone.
func (s *Server) reconcile(ctx context.Context) error {
	drones, err := s.Store.Drones(true)
	if err != nil || len(drones) == 0 {
		return err
	}
	live, err := s.Rex.LiveBlocks(ctx)
	if err != nil {
		return err
	}
	for _, d := range drones {
		if d.RexBlock == "" && s.now().Sub(d.StartedAt) < time.Minute {
			continue // its terminal is being started
		}
		if !live[d.RexBlock] {
			s.end(d, "its terminal is gone")
		}
	}
	return nil
}

func (s *Server) list(ctx context.Context, c caller, _ struct{}) (api.Listing, error) {
	out := api.Listing{Cube: s.Cube, Directives: []api.Directive{}}
	if err := s.reconcile(ctx); err != nil {
		s.logf("reconcile: %v", err)
	}
	directives, err := s.Home.Directives()
	if err != nil {
		return out, err
	}
	drones, err := s.Store.Drones(true)
	if err != nil {
		return out, err
	}
	for _, d := range directives {
		entry := api.Directive{
			ID: d.ID, Name: d.Name, State: d.State, Asker: d.Asker, Dir: d.Dir, Created: d.Created,
			Drones: []api.Drone{},
		}
		for _, dr := range drones {
			if dr.Directive != d.ID {
				continue
			}
			status, err := s.Rex.Status(ctx, dr.RexSession, dr.RexBlock)
			if err != nil {
				s.logf("status %s: %v", dr.Designation, err)
			}
			detail := ""
			if status.State == rex.StatusBlocked {
				detail = status.Msg
			}
			entry.Drones = append(entry.Drones, api.Drone{
				Designation:  dr.Designation,
				Harness:      dr.Harness,
				Model:        dr.Model,
				Activity:     dr.Activity,
				Status:       status.State,
				StatusDetail: detail,
				RexSession:   dr.RexSession,
				RexBlock:     dr.RexBlock,
				StartedAt:    dr.StartedAt,
			})
		}
		out.Directives = append(out.Directives, entry)
	}
	return out, nil
}
