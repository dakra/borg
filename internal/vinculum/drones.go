package vinculum

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/namer"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// FirstPrompt is what every body is started with. The session-start hook
// has by then told it what borg is.
const FirstPrompt = "Run `borg brief` and follow it."

func (s *Server) newDirective(ctx context.Context, c caller, req api.NewRequest) (api.Started, error) {
	var area home.Area
	if req.Area != "" {
		var err error
		if area, err = s.Home.Area(req.Area); err != nil {
			return api.Started{}, errorf(http.StatusNotFound, "there is no area %q", req.Area)
		}
	}
	switch {
	case req.CubeDir && (req.Dir != "" || req.Host != ""):
		return api.Started{}, errorf(http.StatusBadRequest, "name a directory, or ask for the cube's own, and not both")
	case req.Dir == "":
		var err error
		if req.Dir, req.Host, err = s.startDir(req, area); err != nil {
			return api.Started{}, err
		}
	case !filepath.IsAbs(req.Dir):
		return api.Started{}, errorf(http.StatusBadRequest, "the directory %q is not an absolute path", req.Dir)
	}
	m := s.site(req.Host)
	if err := m.reach(ctx); err != nil {
		return api.Started{}, err
	}
	if _, isDir, err := m.stat(req.Dir); err != nil {
		return api.Started{}, err
	} else if !isDir {
		return api.Started{}, errorf(http.StatusBadRequest, "%s is not a directory", on(req.Host, req.Dir))
	}
	// A directive that starts in a project of an area is that area's.
	if req.Area == "" {
		held, _, err := s.covering(req.Host, req.Dir)
		if err != nil {
			return api.Started{}, err
		}
		area, req.Area = held, held.Name
	}
	// What the area names stands in where the request names no harness.
	if req.Harness == "" {
		req.Harness = area.Harness
		if req.Model == "" && req.Size == "" {
			req.Model = area.Model
		}
	}
	// A model that is named is what the drone runs on. Else its model is
	// picked by its size.
	subs, err := s.subscriptions()
	switch {
	case err != nil:
		return api.Started{}, err
	case req.Model != "" && req.Size != "":
		return api.Started{}, errorf(http.StatusBadRequest, "name a size, or a model, and not both")
	case req.Model == "":
		req.Size = cmp.Or(req.Size, subs.Size)
	}
	req.Effort = cmp.Or(req.Effort, subs.Effort)
	// The workflow is the one she names, else the area's, else the cube's.
	named := ""
	switch {
	case req.Workflow != "":
	case area.Workflow != "":
		req.Workflow, named = area.Workflow, "the header of the area "+area.Name+": "
	default:
		req.Workflow, named = subs.Workflow, "the cube's "+home.CubeFile+" or "+home.SubscriptionsFile+": "
	}
	flow, err := home.ReadWorkflow(s.workflows(), req.Workflow)
	if err != nil {
		return api.Started{}, errorf(http.StatusBadRequest, "%s%v", named, err)
	}
	// Its reviews are those she names for it, else its workflow's.
	var reviews []aReview
	if len(req.Reviews) > 0 {
		if reviews, err = reviewsOwn(req.Reviews, subs); err != nil {
			return api.Started{}, errorf(http.StatusBadRequest, "%v", err)
		}
		for _, r := range reviews {
			if _, err := subs.CubeReviewer(r.Review); err != nil {
				return api.Started{}, errorf(http.StatusBadRequest, "%v", err)
			}
		}
	} else if reviews, err = reviewsIn(flow, subs); err != nil {
		return api.Started{}, errorf(http.StatusBadRequest, "the workflow %s: %v", flow.Name, err)
	}
	plan := ""
	if flow.Plan {
		plan = home.PlanWaits
	}
	runs, err := s.runFor(home.Directive{Harness: req.Harness, Model: req.Model, Size: req.Size, Effort: req.Effort})
	if err != nil {
		return api.Started{}, err
	} else if _, ok := s.Adapters[runs.Harness]; !ok {
		return api.Started{}, errorf(http.StatusBadRequest, "unknown harness %q", runs.Harness)
	}
	words := strings.TrimSpace(req.Words)
	switch {
	case req.Name == "" && home.Slug(words) == "" && !req.DryRun:
		return api.Started{}, errorf(http.StatusBadRequest, "give the directive a name or first words")
	case req.Name != "" && home.Slug(req.Name) != req.Name:
		return api.Started{}, fmt.Errorf("directive name %q: %w", req.Name, home.ErrBadName)
	}
	var tree worktree
	switch req.Workspace {
	case "":
	case home.WorkspaceWorktree:
		var err error
		if tree, err = m.planWorktree(req.Dir, area); err != nil {
			return api.Started{}, m.said(err)
		}
	default:
		return api.Started{}, errorf(http.StatusBadRequest,
			"a directive of yours works in the directory as it is, or in a worktree of its own: unknown workspace %q", req.Workspace)
	}
	granted, err := grants(req.Grants)
	if err != nil {
		return api.Started{}, err
	}
	header := home.Directive{
		State:    home.StateOpen,
		Asker:    home.AskerQueen,
		Area:     req.Area,
		Dir:      req.Dir,
		Host:     req.Host,
		Harness:  req.Harness,
		Model:    req.Model,
		Size:     req.Size,
		Effort:   req.Effort,
		Workflow: req.Workflow,
		Reviews:  req.Reviews,
		Plan:     plan,
		Grants:   granted,
	}
	// Its own drone is the one that is told the reviews.
	asker := store.Drone{Harness: runs.Harness, Model: runs.Model, Subscription: runs.Subscription}
	if len(req.Reviews) > 0 {
		// One of hers that its subscription can never give is refused.
		for _, r := range reviews {
			child, err := s.reviewPicked(header, asker, r, subs)
			if err != nil {
				return api.Started{}, err
			}
			if lastsWithout(subs, child) {
				return api.Started{}, errorf(http.StatusBadRequest, "the review %s is by the subscription %s, which has no model of the size %s", r.Name, r.By, child.Size)
			}
		}
	}
	told, err := s.reviewsStarting(header, asker, reviews, subs)
	if err != nil {
		return api.Started{}, err
	}
	if req.DryRun {
		header.Workspace = req.Workspace
		// The body would be recorded at the effort its harness runs the
		// model at.
		runs.Effort = harness.EffortOn(s.Adapters[runs.Harness], runs.Model, runs.Effort)
		return startsWith(header, runs, told), nil
	}
	// The namer is asked last of what happens before the directive is
	// made, and with no lock held: its answer can take a while.
	name, unnamed := req.Name, ""
	if name == "" {
		name, unnamed = s.nameFor(ctx, subs, words)
	}

	s.bodies.Lock()
	defer s.bodies.Unlock()
	header.Name, header.Created = name, s.now()
	d, err := s.Home.CreateDirective(header, words)
	if err != nil {
		return api.Started{}, err
	}
	s.publish("directive.created", d.ID, "", "")
	if req.Workspace == home.WorkspaceWorktree {
		dir, branch, err := tree.add(d.ID)
		if err != nil {
			s.abandon(d, err)
			return api.Started{}, err
		}
		updated, err := s.Home.UpdateDirective(d.ID, "its worktree", func(d *home.Directive) {
			d.Workspace, d.Dir, d.Branch, d.From = home.WorkspaceWorktree, dir, branch, req.Dir
		})
		if err != nil {
			tree.remove(d.ID)
			s.abandon(d, err)
			return api.Started{}, err
		}
		d = updated
		s.setUp(d, area)
	}

	drone, err := s.startDirectiveBody(ctx, d, runs, "", c.block)
	if err != nil {
		return api.Started{}, fmt.Errorf("directive %s is created, but its drone did not start (`borg handover %s` tries again): %w", d.ID, d.ID, err)
	}
	started := startsWith(d, runOf(drone), told)
	started.Directive, started.Drone, started.RexSession, started.RexBlock = d.ID, drone.Designation, drone.RexSession, drone.RexBlock
	started.Text = unnamed
	return started, nil
}

// startsWith returns what the Queen's directive d starts with, what its
// drone runs on, and the reviews the drone is told to have.
func startsWith(d home.Directive, runs run, reviews []api.Review) api.Started {
	return api.Started{
		Dir: d.Dir, Host: d.Host, Area: d.Area, Workspace: d.Workspace, Workflow: d.Workflow, Plan: d.Plan != "", Grants: d.Grants,
		Runs:    &api.Runs{Size: runs.Size, Effort: runs.Effort, Harness: runs.Harness, Model: runs.Model, Subscription: runs.Subscription},
		Reviews: reviews,
	}
}

// nameFor returns the name of a directive that the Queen starts with words
// and without a name: the one that the model of the cube's namer gives it,
// else its first words. unnamed says why a namer gave none.
func (s *Server) nameFor(ctx context.Context, subs home.Subscriptions, words string) (name, unnamed string) {
	first := home.Slug(words)
	by, ok := subs.NamerAPI()
	if !ok || first == "" {
		return first, ""
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(s.NamerWait, 10*time.Second))
	defer cancel()
	answer, err := namer.Name(ctx, by.URL, by.Model, by.Key, words)
	if err == nil {
		if name = home.Slug(answer); name != "" {
			return name, ""
		}
		err = fmt.Errorf("%q holds no word", answer)
	}
	s.logf("the namer %s: %v", by.Name, err)
	return first, fmt.Sprintf("It is named by its first words, as the namer %s gave no name: %v", by.Name, err)
}

// sessionFor picks the Rex session a directive's drone opens in. The drone
// of a directive the Queen started opens where she sits, or in the cube's
// own session when she is outside Rex. Drones of requested directives share
// one session per top directive.
func (s *Server) sessionFor(ctx context.Context, d home.Directive, callerBlock string) (session, shell string, err error) {
	if d.Parent != "" {
		top, _, err := s.top(d)
		if err != nil {
			return "", "", err
		}
		return s.droneSession(ctx, top, d.Host, d.Dir)
	}
	// Where she sits is a session of her own machine's Rex.
	if callerBlock != "" && d.Host == "" {
		if session, err := s.Rex.SessionOf(ctx, callerBlock); err == nil {
			return session, "", nil
		}
	}
	session, _, err = s.rex(d.Host).EnsureSession(ctx, "borg-"+s.Cube, d.Dir)
	return session, "", err
}

// droneSession returns the Rex session for the drones the vinculum starts
// under a top directive, away from the Queen's own: the drones of requested
// directives, and the bodies that answer questions. shell is the shell tab of
// a session that was just made; the body that opens the session's first
// drone tab closes it, so that the session holds nothing but what is put in
// it. The session is one of the Rex server of the machine the drone runs on.
func (s *Server) droneSession(ctx context.Context, top home.Directive, host, dir string) (session, shell string, err error) {
	return s.rex(host).EnsureSession(ctx, "borg-"+s.Cube+"-"+top.ID, dir)
}

// dropEmptySessions ends the drone sessions that hold no tab any more, on
// the Queen's machine and on those that are linked: Rex holds a limited
// number of sessions. A tab the Queen opened in one keeps it.
func (s *Server) dropEmptySessions(ctx context.Context) error {
	s.bodies.Lock()
	defer s.bodies.Unlock()
	drones, err := s.Store.Drones(true)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, d := range drones {
		used[d.Host+"\x00"+d.RexSession] = true
	}
	hosts := []string{""}
	s.linkMu.Lock()
	for host, st := range s.links {
		if st.link != nil && st.link.alive() {
			hosts = append(hosts, host)
		}
	}
	s.linkMu.Unlock()
	for _, host := range hosts {
		r := s.rex(host)
		sessions, err := r.Sessions(ctx)
		if err != nil {
			if host == "" {
				return err
			}
			s.logf("the sessions of %s: %v", host, err)
			continue
		}
		for _, session := range sessions {
			id, ours := strings.CutPrefix(session.Label, "borg-"+s.Cube+"-")
			if !ours || used[host+"\x00"+session.ID] {
				continue
			}
			if _, err := s.Home.Directive(id); err != nil {
				continue
			}
			if blocks, err := r.Blocks(ctx, session.ID); err != nil || len(blocks) > 0 {
				continue
			}
			if err := r.KillSession(ctx, session.ID); err != nil {
				s.logf("end the session %s: %v", session.Label, err)
			}
		}
	}
	return nil
}

// body describes a harness session to start.
type body struct {
	Directive string // the directive it holds; for a question, the asker's
	Prefix    string // of its designation: its area, or "drone"
	Dir       string
	Host      string // the machine Dir lies on, and the body runs on; "" for the Queen's
	run
	Session     string // the Rex session its tab opens in
	Shell       string // a shell tab to close in that session once the body's tab is open
	Predecessor string // the drone it takes the directive over from
	// Branch is the one branch the body commits on with plain git, and
	// Protect lists further directories whose repositories it works in.
	Branch  string
	Protect []string

	Question int64        // the question it answers, if that is all it does
	CloneOf  *store.Drone // the drone whose conversation it starts from
}

// startDirectiveBody starts the drone that holds a directive, on what was
// picked for it.
func (s *Server) startDirectiveBody(ctx context.Context, d home.Directive, runs run, predecessor, callerBlock string) (store.Drone, error) {
	session, shell, err := s.sessionFor(ctx, d, callerBlock)
	if err != nil {
		return store.Drone{}, err
	}
	prefix := d.Area
	if prefix == "" {
		prefix = "drone"
	}
	drone, err := s.startBody(ctx, body{
		Directive: d.ID, Prefix: prefix, Dir: d.Dir, Host: d.Host, run: runs,
		Session: session, Shell: shell, Predecessor: predecessor,
		Branch: d.Branch, Protect: s.projectsOf(d),
	})
	if err == nil {
		s.drop(d.ID, "", "it has a drone again", store.ItemGone)
	}
	return drone, err
}

// projectsOf lists the project directories of a directive's area that lie
// on the machine the directive works on.
func (s *Server) projectsOf(d home.Directive) []string {
	if area, err := s.Home.Area(d.Area); err == nil && area.Host == d.Host {
		return area.Projects
	}
	return nil
}

// startBody starts a harness session as a tab in a Rex session.
func (s *Server) startBody(ctx context.Context, b body) (store.Drone, error) {
	// On another machine the drone runs the borg binary of the cube's
	// directory there, calls back on the socket the link forwards, and
	// finds its hooks where the link wrote them.
	borg, socket, hooks, adapters := s.BorgBin, s.Socket, s.GitHooks, s.Adapters
	if b.Host != "" {
		l, err := s.link(ctx, b.Host)
		if err != nil {
			return store.Drone{}, &unreached{host: b.Host, err: err}
		}
		borg, socket, hooks, adapters = l.borg, l.socket, l.hooks, l.adapters
		// An account's config directory below the Queen's home directory
		// is the same one below the home directory there.
		if home, err := os.UserHomeDir(); err == nil {
			if rest, ok := strings.CutPrefix(b.Config, home+string(filepath.Separator)); ok {
				b.Config = path.Join(l.home, filepath.ToSlash(rest))
			}
		}
	}
	adapter, ok := adapters[b.Harness]
	if !ok {
		return store.Drone{}, errorf(http.StatusBadRequest, "unknown harness %q", b.Harness)
	}
	if b.Host == "" {
		if err := adapter.Prepare(); err != nil {
			return store.Drone{}, fmt.Errorf("prepare %s: %w", b.Harness, err)
		}
	}
	// The body is recorded at the effort its harness runs the model at.
	b.Effort = harness.EffortOn(adapter, b.Model, b.Effort)
	start := harness.Start{Model: b.Model, Effort: b.Effort, SessionID: adapter.NewSessionID(), Dir: b.Dir, Trust: s.site(b.Host).trusted(b.Dir), Prompt: FirstPrompt}
	row := store.Drone{
		Directive:    b.Directive,
		Harness:      b.Harness,
		Model:        b.Model,
		Subscription: b.Subscription,
		Size:         b.Size,
		Effort:       b.Effort,
		Config:       b.Config,
		Dir:          b.Dir,
		Host:         b.Host,
		SessionID:    start.SessionID,
		Predecessor:  b.Predecessor,
		Question:     b.Question,
		StartedAt:    s.now(),
	}
	if b.CloneOf != nil {
		// A clone has read what the session it starts from has read.
		row.CloneOf, row.Outside, start.CloneOf = b.CloneOf.Designation, b.CloneOf.Outside, b.CloneOf.SessionID
	}
	drone, err := s.Store.NewDrone(b.Prefix, row)
	if err != nil {
		return drone, err
	}
	start.Name = drone.Designation
	env := map[string]string{
		"BORG_SOCKET": socket,
		"BORG_CUBE":   s.Cube,
		"BORG_DRONE":  drone.Designation,
	}
	if hooks != "" {
		env[githook.HooksEnv] = hooks
		env[githook.BranchEnv] = b.Branch
		env[githook.DirsEnv] = strings.Join(append([]string{b.Dir}, b.Protect...), string(os.PathListSeparator))
	}
	if b.Host == "" {
		maps.Copy(env, s.DroneEnv)
	}
	// The account of the body's subscription is the one signed in under
	// its config directory.
	if name := adapter.ConfigEnv(); name != "" && b.Config != "" {
		env[name] = b.Config
	}
	if area, err := s.Home.Area(b.Prefix); err == nil {
		start.Connectors = area.Reach.Connectors
		limit(env, area.Reach)
	}
	// direnv changes none of this, nor the account of a body on its
	// harness's own config directory, nor the hooks git runs.
	keep := slices.Collect(maps.Keys(env))
	if name := adapter.ConfigEnv(); name != "" && b.Config == "" {
		keep = append(keep, name)
	}
	if hooks != "" {
		keep = append(keep, githook.ParametersEnv)
	}
	slices.Sort(keep)
	env[harness.KeepEnv] = strings.Join(keep, ":")
	terminals := s.rex(b.Host)
	block, err := terminals.Start(ctx, rex.StartOptions{
		Session: b.Session,
		Dir:     b.Dir,
		Label:   drone.Designation,
		Env:     env,
		Argv:    append([]string{borg, "drone-exec", "--"}, adapter.Argv(start)...),
	})
	if b.Shell != "" {
		if cerr := terminals.Close(ctx, b.Session, b.Shell); cerr != nil {
			s.logf("close the shell tab %s: %v", b.Shell, cerr)
		}
	}
	// A body that never ran has not left its question unanswered: the
	// caller says what becomes of the question.
	if err != nil {
		s.ended(drone, "its terminal did not start")
		return drone, err
	}
	if err := s.Store.Attach(drone.Designation, b.Session, block); err != nil {
		// A tab the vinculum cannot find again must not stay open.
		if cerr := terminals.Close(ctx, b.Session, block); cerr != nil {
			s.logf("close %s: %v", block, cerr)
		}
		s.ended(drone, "its terminal could not be recorded")
		return drone, err
	}
	drone.RexSession, drone.RexBlock = b.Session, block
	s.publish("drone.started", b.Directive, drone.Designation, "")
	s.logf("%s started for %s in %s", drone.Designation, b.Directive, block)
	return drone, nil
}

// withheld stands in a drone's environment for a GitHub token its area's
// rules take away. gh uses a token from the environment before the one it
// has stored, so it has none that works.
const withheld = "withheld-by-borg"

// limit changes a drone's environment to what its area's rules let it
// reach: without the Queen's SSH agent, and without her GitHub token.
func limit(env map[string]string, reach home.Reach) {
	var without []string
	if reach.SSH != nil && !*reach.SSH {
		without = append(without, "SSH_AUTH_SOCK")
	}
	if reach.GitHub != nil && !*reach.GitHub {
		without = append(without, "GITHUB_TOKEN", "GITHUB_ENTERPRISE_TOKEN")
		env["GH_TOKEN"], env["GH_ENTERPRISE_TOKEN"] = withheld, withheld
	}
	if len(without) > 0 {
		env[harness.WithoutEnv] = strings.Join(without, ":")
	}
}

// reachLine tells a drone what its area's rules take away, or "".
func reachLine(reach home.Reach) string {
	var gone, fails []string
	if reach.SSH != nil && !*reach.SSH {
		gone, fails = append(gone, "the Queen's SSH agent"), append(fails, "SSH to other machines")
	}
	if reach.GitHub != nil && !*reach.GitHub {
		gone, fails = append(gone, "her GitHub token"), append(fails, "`gh`")
	}
	if len(gone) == 0 {
		return ""
	}
	return fmt.Sprintf("The area's drones work without %s: %s will not work for you. Where the work needs it, say so in your report.\n",
		strings.Join(gone, " and without "), strings.Join(fails, " and "))
}

// end marks a drone as ended and tells the watchers why. The question of a
// body that ends without answering is answered for it. It reports whether
// the drone was live until now.
func (s *Server) end(d store.Drone, why string) bool {
	if !s.ended(d, why) {
		return false
	}
	if d.Question != 0 {
		s.answerFor(d, "ended: "+why)
	}
	return true
}

// ended marks a drone as ended and tells the watchers why. It reports
// whether the drone was live until now.
func (s *Server) ended(d store.Drone, why string) bool {
	ended, err := s.Store.End(d.Designation, why, s.now())
	if err != nil {
		s.logf("end %s: %v", d.Designation, err)
	}
	if !ended {
		return false
	}
	s.publish("drone.ended", d.Directive, d.Designation, why)
	s.logf("%s ended: %s", d.Designation, why)
	s.schedule(d.Designation, nil)
	s.runInBackground(d.Designation, nil)
	s.drop(d.Directive, d.Designation, "the drone has ended", store.ItemBlocked, store.ItemTurn)
	s.dropSpent(d, "the drone has ended")
	s.holdError(d.Designation, false)
	return true
}

// leftAlone tells the Queen of an open directive she started that no drone
// holds: nothing closes it by itself then. A fresh drone of the directive
// takes the notice away.
func (s *Server) leftAlone(id string) {
	drones, err := s.Store.Drones(false)
	if err != nil {
		return
	}
	var last store.Drone
	for _, dr := range drones {
		if dr.Directive == id && dr.Question == 0 {
			last = dr
		}
	}
	if last.Designation == "" {
		return
	}
	ended := last.Designation + " has ended"
	if last.EndedWhy != "" {
		ended = last.Designation + " ended, " + last.EndedWhy
	}
	s.notice(store.ItemGone, id, last.Designation,
		"no drone works on "+id+": "+ended,
		fmt.Sprintf("Nothing closes %s by itself now. `borg close %s` closes it, and `borg handover %s` gives it a fresh drone that goes on from its record.", id, id, id),
		func() bool {
			d, err := s.Home.Directive(id)
			if err != nil || d.Parent != "" || d.State != home.StateOpen {
				return false
			}
			_, err = s.Store.Holder(id)
			return errors.Is(err, store.ErrNoDrone)
		})
}

// runsAt records what a directive's bodies run on from now on: the model,
// size and effort of d.
func (s *Server) runsAt(d home.Directive) (home.Directive, error) {
	return s.Home.UpdateDirective(d.ID, "runs at "+strings.Join(strings.Fields(d.Size+" "+d.Effort), " "), func(h *home.Directive) {
		h.Model, h.Size, h.Effort = d.Model, d.Size, d.Effort
	})
}

// handover gives a directive a fresh body. A drone hands over its own
// directive and retires after its turn. The Queen names a directive; a body
// it still has is closed at once when she asks for that, and is in her way
// otherwise.
func (s *Server) handover(ctx context.Context, c caller, req api.HandoverRequest) (api.Started, error) {
	// The link to the directive's machine is set up before the lock is
	// taken, which may take its time.
	host := ""
	if c.drone != nil {
		host = c.drone.Host
	} else if d, err := s.Home.FindDirective(req.Directive); err == nil {
		host = d.Host
	}
	if err := s.site(host).reach(ctx); err != nil {
		return api.Started{}, err
	}
	s.bodies.Lock()
	defer s.bodies.Unlock()
	if c.drone != nil {
		return s.droneHandover(ctx, c.drone.Designation, req)
	}
	if err := c.queen(); err != nil {
		return api.Started{}, err
	}
	if req.Directive == "" {
		return api.Started{}, errorf(http.StatusBadRequest, "name the directive to hand over")
	}
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Started{}, err
	}
	if d.State == home.StateClosed {
		return api.Started{}, errorf(http.StatusConflict, "%s is closed", d.ID)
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
		if old.Directive != d.ID || old.Question != 0 {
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
	// The body that is there stays until another one can be had. A size
	// she names takes the place of a model that was named outright.
	if req.Size != "" {
		d.Model, d.Size = "", req.Size
	}
	if req.Effort != "" {
		d.Effort = req.Effort
	}
	runs, err := s.runFor(d)
	if err != nil {
		return api.Started{}, err
	}
	if req.Size != "" || req.Effort != "" {
		if d, err = s.runsAt(d); err != nil {
			return api.Started{}, err
		}
	}
	for _, old := range running {
		if err := s.rex(old.Host).Close(ctx, old.RexSession, old.RexBlock); err != nil {
			return api.Started{}, err
		}
		s.end(old, "the Queen handed the directive over")
	}
	fresh, err := s.startDirectiveBody(ctx, d, runs, predecessor, c.block)
	if err != nil {
		return api.Started{}, err
	}
	return api.Started{Directive: d.ID, Drone: fresh.Designation, RexSession: fresh.RexSession, RexBlock: fresh.RexBlock, Host: fresh.Host}, nil
}

// droneHandover runs with s.bodies held.
func (s *Server) droneHandover(ctx context.Context, designation string, req api.HandoverRequest) (api.Started, error) {
	old, err := s.Store.Drone(designation)
	if err != nil {
		return api.Started{}, err
	}
	if old.Question != 0 {
		return api.Started{}, errorf(http.StatusBadRequest, "a body that answers a question has nothing to hand over")
	}
	if old.State != store.StateLive || old.Activity == store.ActivityRetiring {
		return api.Started{}, errorf(http.StatusConflict, "%s has already handed over", old.Designation)
	}
	d, err := s.Home.Directive(old.Directive)
	if err != nil {
		return api.Started{}, err
	}
	if d.State == home.StateClosed {
		return api.Started{}, errorf(http.StatusConflict, "%s is closed", d.ID)
	}
	what := "a body to hand over to"
	if req.Size != "" || req.Effort != "" {
		subs, err := s.subscriptions()
		if err != nil {
			return api.Started{}, err
		}
		top, _, err := s.top(d)
		if err != nil {
			return api.Started{}, err
		}
		if req.Size != "" {
			if d.Model != "" {
				return api.Started{}, errorf(http.StatusConflict,
					"the model the drones of %s run on was named outright: a body of a size is the Queen's to give, with `borg handover %s --size %s`",
					d.ID, d.ID, req.Size)
			}
			if d.Size, err = s.sizeUnder(subs, top, req.Size); err != nil {
				return api.Started{}, err
			}
			what = "a body at the size " + d.Size + " to hand over to"
		}
		if req.Effort != "" {
			if d.Effort, err = s.effortUnder(subs, top, req.Effort); err != nil {
				return api.Started{}, err
			}
		}
	}
	runs, err := s.runFor(d)
	if none := (*noBody)(nil); errors.As(err, &none) {
		return api.Started{}, s.outOfBodies(old, none, what)
	} else if err != nil {
		return api.Started{}, err
	}
	if text := strings.TrimSpace(req.Text); text != "" {
		if err := s.Home.AppendRecord(d.ID, old.Designation, "hand over", text, s.now()); err != nil {
			return api.Started{}, err
		}
	}
	if req.Size != "" || req.Effort != "" {
		if d, err = s.runsAt(d); err != nil {
			return api.Started{}, err
		}
	}
	prefix, _, _ := cutLast(old.Designation, "-")
	fresh, err := s.startBody(ctx, body{
		Directive: d.ID, Prefix: prefix, Dir: d.Dir, Host: d.Host, run: runs,
		Session: old.RexSession, Predecessor: old.Designation,
		Branch: d.Branch, Protect: s.projectsOf(d),
	})
	if err != nil {
		return api.Started{}, err
	}
	if err := s.Store.SetActivity(old.Designation, store.ActivityRetiring); err != nil {
		return api.Started{}, err
	}
	s.retireAfter(old, s.RetireTimeout)
	return api.Started{
		Directive:  d.ID,
		Drone:      fresh.Designation,
		RexSession: fresh.RexSession,
		RexBlock:   fresh.RexBlock,
		Host:       fresh.Host,
		Text: fresh.Designation + " takes this directive over from the record. " +
			"Say so in one line, then stop: do no more work here. This terminal closes after your reply.",
	}, nil
}

// The harness may write a failed turn to its transcript only after its hook
// ran, so the transcript is read this many times, this far apart.
const (
	failedReads = 10
	failedPause = 200 * time.Millisecond
)

// failed handles a turn of a drone that ended on an error of the model's
// API. Where the account ran out of quota, it is the vinculum's to find the
// drone's work another body, and the error that the drone's harness shows
// is not told. A transcript on another machine is not read, and a drone on
// its harness's own account has no other to go to.
func (s *Server) failed(adapter harness.Adapter, d store.Drone, h harness.Hook) {
	if d.Host != "" || d.Subscription == "" {
		return
	}
	if h.Transcript == "" {
		h.Transcript = d.Transcript
	}
	s.holdError(d.Designation, true)
	s.background.Go(func() {
		for read := 1; read <= failedReads; read++ {
			if read > 1 {
				time.Sleep(failedPause)
			}
			if spent, out := harness.OutOfQuota(adapter, h); out {
				if !s.outOfQuota(d, spent) {
					s.holdError(d.Designation, false)
				}
				return
			}
		}
		s.holdError(d.Designation, false)
	})
}

// holdError keeps the error that a drone's harness shows from being told, or
// lets it be told again.
func (s *Server) holdError(designation string, hold bool) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	if !hold {
		delete(s.errorHeld, designation)
		return
	}
	if s.errorHeld == nil {
		s.errorHeld = map[string]bool{}
	}
	s.errorHeld[designation] = true
}

// outOfQuota marks the model a drone runs on as exhausted until its quota is
// back, or the drone's whole subscription where no other model of it is
// left, and hands the drone's directive to a body from elsewhere. A drone
// that answers a question leaves it to its asker to ask again. It reports
// whether the drone was dealt with.
func (s *Server) outOfQuota(d store.Drone, spent harness.Spent) bool {
	if !spent.Until.After(s.now()) {
		return false
	}
	m := store.Mark{Subscription: d.Subscription}
	if spent.OneModel {
		m.Model = d.Model
	}
	if err := s.exhausted(m, spent.Until); err != nil {
		s.logf("mark %s as exhausted: %v", marked(m), err)
		return false
	}
	why := "ran out of quota, and " + marked(m) + " is marked as exhausted" + untilText(spent.Until)
	if d.Question != 0 {
		s.answerAndRetire(d, why+": ask again, and another body answers")
		return true
	}
	s.takeOver(d.Designation, d.Designation+" "+why+".")
	return true
}

// spentTitle begins the title of the inbox item about a drone that ran out
// of quota with no body to take its directive over.
const spentTitle = noBodyTitle + "to take over from "

// takeOver hands the directive of a drone that ran out of quota to a body
// that is picked anew, records why, and returns the fresh body's
// designation. With no body to be had the drone stays, and an item in the
// Queen's inbox parks the directive until a subscription, or a model of one,
// is available again, or she answers it, when it is tried anew.
func (s *Server) takeOver(designation, why string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s.bodies.Lock()
	defer s.bodies.Unlock()
	// What is not handed over, nor in the inbox, has its error told.
	old, err := s.Store.Drone(designation)
	if err != nil || old.State != store.StateLive || old.Activity == store.ActivityRetiring {
		s.holdError(designation, false)
		return ""
	}
	dir, err := s.Home.Directive(old.Directive)
	if err != nil || dir.State == home.StateClosed {
		s.holdError(designation, false)
		return ""
	}
	runs, err := s.runFor(dir)
	if none := (*noBody)(nil); errors.As(err, &none) {
		s.noBodyToTakeOver(old, none.Error())
		return ""
	} else if err != nil {
		s.noBodyToTakeOver(old, "no body could be picked: "+err.Error())
		return ""
	}
	// The error its harness shows is not told of a drone that retires.
	if err := s.Store.SetActivity(old.Designation, store.ActivityRetiring); err != nil {
		s.logf("retire %s: %v", old.Designation, err)
		s.holdError(designation, false)
		return ""
	}
	prefix, _, _ := cutLast(old.Designation, "-")
	fresh, err := s.startBody(ctx, body{
		Directive: dir.ID, Prefix: prefix, Dir: dir.Dir, Host: dir.Host, run: runs,
		Session: old.RexSession, Predecessor: old.Designation,
		Branch: dir.Branch, Protect: s.projectsOf(dir),
	})
	if err != nil {
		if err := s.Store.SetActivity(old.Designation, old.Activity); err != nil {
			s.logf("keep %s: %v", old.Designation, err)
		}
		s.noBodyToTakeOver(old, "the body to take over did not start: "+err.Error())
		return ""
	}
	if err := s.Home.AppendRecord(dir.ID, "vinculum", "hand over", why+" "+fresh.Designation+" takes over.", s.now()); err != nil {
		s.logf("record the hand over of %s: %v", dir.ID, err)
	}
	s.logf("%s takes %s over from %s, which ran out of quota", fresh.Designation, dir.ID, old.Designation)
	s.retireAfter(old, s.RetireAfter)
	return fresh.Designation
}

// noBodyToTakeOver puts into the Queen's inbox that a drone ran out of quota
// and why no body takes its directive over, unless that is open there
// already.
func (s *Server) noBodyToTakeOver(d store.Drone, why string) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	title := spentTitle + d.Designation
	if open, err := s.Store.OpenItems(d.Directive); err == nil {
		for _, i := range open {
			if i.Kind == store.ItemQuestion && i.Title == title {
				return
			}
		}
	}
	if _, err := s.addItem(store.Item{
		Kind: store.ItemQuestion, Directive: d.Directive, Drone: d.Designation, Title: title, Outside: d.Outside,
		Body: fmt.Sprintf("%s ran out of quota, and %s.\n\n"+
			"When a subscription or a model of one is available again, this closes, and a fresh body takes the directive over. "+
			"An answer here tries that at once, such as after a change to subscriptions.toml or cube.toml, and reaches the body that takes over as mail.",
			d.Designation, why),
	}); err != nil {
		s.logf("inbox: %v", err)
	}
}

// dropSpent closes what waits in the Queen's inbox for a body to take over
// from a drone.
func (s *Server) dropSpent(d store.Drone, why string) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	open, err := s.Store.OpenItems(d.Directive)
	if err != nil {
		s.logf("inbox: %v", err)
		return
	}
	for _, i := range open {
		if i.Kind == store.ItemQuestion && i.Title == spentTitle+d.Designation {
			s.closeItem(i, store.VerdictMoot, why)
		}
	}
}

// retireAfter closes the tab of a drone that is done, after a delay: one
// that handed over, or one that answered the question it was started for. A
// later call for the same drone replaces an earlier one: the end of its last
// turn replaces the timeout that waits for that turn.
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
		if err := s.rex(current.Host).Close(ctx, current.RexSession, current.RexBlock); err != nil {
			s.logf("close %s: %v", d.Designation, err)
			return
		}
		s.end(current, "retired")
	})
	s.retiring[d.Designation] = timer
}

// resumeRetiring closes the tabs of drones that were done before the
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

// reconcile ends every drone whose Rex block is gone. The drones of a
// machine whose Rex does not answer are left as they are.
func (s *Server) reconcile(ctx context.Context) error {
	drones, err := s.Store.Drones(true)
	if err != nil || len(drones) == 0 {
		return err
	}
	blocks := map[string]map[string]bool{}
	for _, d := range drones {
		if d.RexBlock == "" && s.now().Sub(d.StartedAt) < time.Minute {
			continue // its terminal is being started
		}
		live, asked := blocks[d.Host]
		if !asked && !s.linked(d.Host) {
			// Nothing is known of a machine that is not linked.
			live, asked = nil, true
			blocks[d.Host] = nil
		}
		if !asked {
			if live, err = s.rex(d.Host).LiveBlocks(ctx); err != nil {
				if d.Host == "" {
					return err
				}
				s.logf("the terminals of %s: %v", d.Host, err)
				live = nil
			}
			blocks[d.Host] = live
		}
		if live != nil && !live[d.RexBlock] {
			if s.end(d, "its terminal is gone") && d.Question == 0 {
				s.leftAlone(d.Directive)
			}
		}
	}
	return nil
}

func (s *Server) list(ctx context.Context, c caller, _ struct{}) (api.Listing, error) {
	out := api.Listing{Cube: s.Cube, Directives: []api.Directive{}, Areas: []api.Area{}}
	out.Dir, _ = s.cubeDir()
	if subs, err := s.subscriptions(); err == nil {
		out.Start = api.Runs{Size: subs.Size, Effort: subs.Effort}
		if runs, err := s.pick(subs, "", subs.Size, ""); err == nil {
			out.Start.Harness, out.Start.Model, out.Start.Subscription = runs.Harness, runs.Model, runs.Subscription
		}
	}
	if err := s.reconcile(ctx); err != nil {
		s.logf("reconcile: %v", err)
	}
	out.Workflows, _ = home.Workflows(s.workflows())
	areas, err := s.Home.Areas()
	if err != nil {
		return out, err
	}
	for _, a := range areas {
		out.Areas = append(out.Areas, api.Area{Name: a.Name, Description: a.Description, Projects: a.Projects, Host: a.Host})
	}
	directives, err := s.Home.Directives()
	if err != nil {
		return out, err
	}
	drones, err := s.Store.Drones(true)
	if err != nil {
		return out, err
	}

	known := map[string]bool{}
	children := map[string][]home.Directive{}
	for _, d := range directives {
		known[d.ID] = true
	}
	for _, d := range directives {
		parent := d.Parent
		if !known[parent] {
			parent = "" // a directive whose parent is lost is listed at the top
		}
		children[parent] = append(children[parent], d)
	}
	var add func(parent string, depth int)
	add = func(parent string, depth int) {
		for _, d := range children[parent] {
			entry := api.Directive{
				ID: d.ID, Name: d.Name, State: d.State, Asker: d.Asker, Parent: d.Parent, Depth: depth,
				Area: d.Area, Size: d.Size, Effort: d.Effort, Workspace: d.Workspace, Branch: d.Branch, Dir: d.Dir, Host: d.Host, Created: d.Created,
				Grants: d.Grants, Workflow: d.Workflow, Drones: []api.Drone{},
			}
			if waiting, err := s.Store.Waiting(d.ID); err == nil {
				entry.Waiting = len(waiting)
			}
			if items, err := s.Store.OpenItems(d.ID); err == nil {
				entry.Items = len(items)
			}
			for _, dr := range drones {
				if dr.Directive == d.ID {
					entry.Drones = append(entry.Drones, s.listed(ctx, dr))
				}
			}
			out.Directives = append(out.Directives, entry)
			add(d.ID, depth+1)
		}
	}
	add("", 1)
	return out, nil
}

// listed describes a live drone for a listing, with what its harness
// reports to Rex.
func (s *Server) listed(ctx context.Context, dr store.Drone) api.Drone {
	var status rex.Status
	detail := ""
	if !s.linked(dr.Host) {
		detail = "the machine " + dr.Host + " is not reached"
	} else if st, err := s.rex(dr.Host).Status(ctx, dr.RexSession, dr.RexBlock); err != nil {
		s.logf("status %s: %v", dr.Designation, err)
	} else if status = st; status.State == rex.StatusBlocked {
		detail = status.Msg
	}
	return api.Drone{
		Designation:  dr.Designation,
		Harness:      dr.Harness,
		Model:        dr.Model,
		Subscription: dr.Subscription,
		Size:         dr.Size,
		Effort:       dr.Effort,
		Question:     dr.Question,
		CloneOf:      dr.CloneOf,
		Outside:      dr.Outside,
		Activity:     dr.Activity,
		Status:       status.State,
		StatusDetail: detail,
		Host:         dr.Host,
		RexSession:   dr.RexSession,
		RexBlock:     dr.RexBlock,
		StartedAt:    dr.StartedAt,
	}
}
