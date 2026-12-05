package vinculum

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// top returns the directive the Queen started that d was requested under,
// and how deep d is below her: 1 for a directive of her own.
func (s *Server) top(d home.Directive) (home.Directive, int, error) {
	depth := 1
	for d.Parent != "" {
		parent, err := s.Home.Directive(d.Parent)
		if err != nil {
			return d, depth, err
		}
		d = parent
		depth++
		if depth > 100 {
			return d, depth, fmt.Errorf("directive %s is its own ancestor", d.ID)
		}
	}
	return d, depth, nil
}

// budgetOf is the budget of a top directive: its own limits, else the
// cube's, else the default.
func (s *Server) budgetOf(top home.Directive) home.Budget {
	budget := home.DefaultBudget
	if cube, err := s.Home.Cube(); err == nil {
		budget = cube.Budget.Over(budget)
	}
	return top.Budget.Over(budget)
}

// roomFor checks that a top directive's budget allows one more body. Bodies
// are the drones at work under it: those of its open directives and those
// answering a question. It runs with s.bodies held.
func (s *Server) roomFor(top home.Directive) error {
	drones, err := s.Store.Drones(true)
	if err != nil {
		return err
	}
	type place struct{ under, open bool } // of a directive: under top, and open
	places := map[string]place{}
	bodies := 0
	for _, dr := range drones {
		if dr.Activity == store.ActivityRetiring {
			continue // it is done, and its tab is closing
		}
		p, known := places[dr.Directive]
		if !known {
			if d, err := s.Home.Directive(dr.Directive); err == nil {
				if root, _, err := s.top(d); err == nil {
					p = place{under: root.ID == top.ID, open: d.State == home.StateOpen}
				}
			}
			places[dr.Directive] = p
		}
		// A body that answers a question is at work whatever the state
		// of the directive it was asked from.
		if p.under && (p.open || dr.Question != 0) {
			bodies++
		}
	}
	if budget := s.budgetOf(top); bodies >= budget.Bodies {
		return errorf(http.StatusConflict,
			"the budget of %s allows %d drones at once, and %d are at work: wait for a report, or ask the Queen to raise it with `borg budget`",
			top.ID, budget.Bodies, bodies)
	}
	return nil
}

// request starts a directive under the caller's, with a drone of the named
// area.
func (s *Server) request(ctx context.Context, c caller, req api.RequestRequest) (api.Started, error) {
	asker := *c.drone
	if asker.Question != 0 {
		return api.Started{}, errorf(http.StatusBadRequest, "a body that answers a question requests no work")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return api.Started{}, errorf(http.StatusBadRequest, "give the drone its assignment")
	}
	area, err := s.Home.Area(req.Area)
	if err != nil {
		return api.Started{}, errorf(http.StatusNotFound, "there is no area %q; `borg area` lists the areas", req.Area)
	}
	switch req.Workspace {
	case home.WorkspaceWorktree, home.WorkspaceShared, home.WorkspaceNone:
	default:
		return api.Started{}, errorf(http.StatusBadRequest,
			"name the workspace: --workspace worktree (a worktree of its own, taken from your branch), "+
				"shared (your working tree) or none (the work changes no files)")
	}
	name := req.Name
	if name == "" {
		name = home.Slug(text)
	}
	if name == "" {
		return api.Started{}, errorf(http.StatusBadRequest, "give the request a name: --name NAME")
	}
	m := s.site(hostFor(asker, area))
	if err := m.reach(ctx); err != nil {
		return api.Started{}, err
	}
	base, err := m.baseDir(asker, area, req.Dir)
	if err != nil {
		return api.Started{}, err
	}
	var tree worktree
	if req.Workspace == home.WorkspaceWorktree {
		if tree, err = m.planWorktree(base, area); err != nil {
			return api.Started{}, m.said(err)
		}
	}

	s.bodies.Lock()
	defer s.bodies.Unlock()
	parent, err := s.Home.Directive(asker.Directive)
	if err != nil {
		return api.Started{}, err
	}
	if parent.State == home.StateClosed {
		return api.Started{}, errorf(http.StatusConflict, "%s is closed", parent.ID)
	}
	top, depth, err := s.top(parent)
	if err != nil {
		return api.Started{}, err
	}
	if budget := s.budgetOf(top); depth+1 > budget.Depth {
		return api.Started{}, errorf(http.StatusConflict,
			"the budget of %s allows requests %d deep, and you are at depth %d: do this work yourself, or ask the Queen to raise it with `borg budget`",
			top.ID, budget.Depth, depth)
	}
	if err := s.roomFor(top); err != nil {
		return api.Started{}, err
	}
	child := home.Directive{
		Name:      name,
		State:     home.StateOpen,
		Asker:     asker.Designation,
		Parent:    parent.ID,
		Area:      area.Name,
		Workspace: req.Workspace,
		Dir:       base,
		Host:      m.host,
		Created:   s.now(),
	}
	runs, err := s.runsFor(&child, req, area, asker, parent, top)
	if err != nil {
		return api.Started{}, err
	}
	if child, err = s.Home.CreateDirective(child, text); err != nil {
		return api.Started{}, err
	}
	s.publish("directive.created", child.ID, "", "")
	// A request that fails from here on leaves a closed directive, and
	// no worktree.
	fail := func(err error) (api.Started, error) {
		if child.Branch != "" {
			tree.remove(child.ID)
		}
		s.abandon(child, err)
		return api.Started{}, err
	}
	if req.Workspace == home.WorkspaceWorktree {
		dir, branch, err := tree.add(child.ID)
		if err != nil {
			return fail(err)
		}
		child.Dir, child.Branch, child.From = dir, branch, base
		if _, err := s.Home.UpdateDirective(child.ID, "its worktree", func(d *home.Directive) { d.Dir, d.Branch, d.From = dir, branch, base }); err != nil {
			return fail(err)
		}
	}

	drone, err := s.startDirectiveBody(ctx, child, runs, "", "")
	if err != nil {
		return fail(err)
	}
	return api.Started{
		Directive:  child.ID,
		Drone:      drone.Designation,
		RexSession: drone.RexSession,
		RexBlock:   drone.RexBlock,
		Host:       drone.Host,
		Text: fmt.Sprintf("%s works on it as the directive %s, in %s. Its report arrives as mail: "+
			"go on with other work, or end your turn and you are woken.", drone.Designation, child.ID, on(child.Host, child.Dir)),
	}, nil
}

// runsFor decides what the drone of a requested directive runs on, sets it
// in the directive's header and returns the body that was picked: what the
// area names, a model at the level the request names, or what its asker's
// directive names. It answers with an error when no body can be had for it
// now.
func (s *Server) runsFor(child *home.Directive, req api.RequestRequest, area home.Area, asker store.Drone, parent, top home.Directive) (run, error) {
	subs, err := s.subscriptions()
	if err != nil {
		return run{}, err
	}
	switch {
	case area.Harness != "" || area.Model != "":
		if req.Level != "" {
			return run{}, errorf(http.StatusBadRequest, "the area %s names what its drones run on: ask without --level", area.Name)
		}
		child.Harness, child.Model = runsOn(area, asker.Harness, asker.Model)
		if own := vendorOf(subs, asker); req.Review && own != "" && home.VendorOf(child.Harness) == own {
			return run{}, errorf(http.StatusConflict,
				"the drones of the area %s run on %s, which is %s's like the model you run on. Where a review by that vendor will do, ask without --review",
				area.Name, child.Harness, own)
		}
	case req.Level == "" && !req.Review && parent.Harness != "":
		child.Harness, child.Model = parent.Harness, parent.Model
	case !subs.Any():
		if req.Level != "" {
			return run{}, noLevels()
		}
		if req.Review {
			return run{}, errorf(http.StatusBadRequest, "this cube has no subscriptions.toml, so a review runs on what you run on: ask without --review")
		}
		child.Harness, child.Model = parent.Harness, parent.Model
	default:
		if child.Level, err = s.levelFor(subs, top, req.Level); err != nil {
			return run{}, err
		}
		if req.Review {
			if child.Avoid = vendorOf(subs, asker); child.Avoid == "" {
				return run{}, errorf(http.StatusConflict,
					"who makes the model you run on is not known for %s, so no other vendor can be picked: ask without --review", asker.Harness)
			}
		}
	}
	runs, err := s.runFor(*child)
	if none := (*noBody)(nil); errors.As(err, &none) {
		// With only the vendor in the way the drone decides; the Queen
		// is asked when the level has nothing left at all.
		if child.Avoid != "" {
			if _, err := s.pick(subs, child.Level, ""); err == nil {
				return run{}, errorf(http.StatusConflict, "%v. Where a review by %s's own model will do, ask again without --review", none, child.Avoid)
			}
		}
		return run{}, s.outOfBodies(asker, none, "a drone of the area "+area.Name+" "+none.where())
	} else if err != nil {
		return run{}, err
	}
	if _, ok := s.Adapters[runs.Harness]; !ok {
		return run{}, errorf(http.StatusBadRequest, "the area %s names the unknown harness %q", area.Name, runs.Harness)
	}
	return runs, nil
}

// runsOn returns the harness and model an area's drones run on: the area's
// own, else the given ones.
func runsOn(area home.Area, harnessName, model string) (string, string) {
	switch {
	case area.Harness != "":
		return area.Harness, area.Model
	case area.Model != "":
		return harnessName, area.Model
	}
	return harnessName, model
}

// abandon closes a requested directive that never got its drone.
func (s *Server) abandon(d home.Directive, why error) {
	if err := s.Home.AppendRecord(d.ID, "vinculum", "closed", "Not started: "+why.Error(), s.now()); err != nil {
		s.logf("abandon %s: %v", d.ID, err)
	}
	if _, err := s.Home.UpdateDirective(d.ID, "closed", func(d *home.Directive) { d.State = home.StateClosed }); err != nil {
		s.logf("abandon %s: %v", d.ID, err)
	}
}

// report records a directive's result and passes it to its asker.
func (s *Server) report(ctx context.Context, c caller, req api.ReportRequest) (api.Text, error) {
	drone := *c.drone
	if drone.Question != 0 {
		return api.Text{}, errorf(http.StatusBadRequest, "you answer a question: give the answer with `borg reply`")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return api.Text{}, errorf(http.StatusBadRequest, "the report is empty")
	}
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return api.Text{}, err
	}
	about := ""
	switch d.Workspace {
	case home.WorkspaceWorktree:
		if left, err := s.site(d.Host).uncommitted(d.Dir); err != nil {
			return api.Text{}, err
		} else if left != "" {
			return api.Text{}, errorf(http.StatusConflict,
				"commit your work on the branch %s first; your asker merges that branch. Not committed:\n%s", d.Branch, left)
		}
		about = fmt.Sprintf("\n\nIts work is committed on the branch %s, in the worktree %s.", d.Branch, d.Dir)
		if d.Parent != "" {
			about += fmt.Sprintf(" When you accept it, merge that branch into yours, then run `borg close %s`: its drone ends and its worktree is removed.", d.ID)
		}
	case home.WorkspaceShared:
		about = fmt.Sprintf("\n\nIts changes are in the working tree %s. When you need nothing more from its drone, run `borg close %s`.", d.Dir, d.ID)
	case home.WorkspaceNone:
		about = fmt.Sprintf("\n\nWhen you need nothing more from its drone, run `borg close %s`.", d.ID)
	}
	if err := s.Home.AppendRecord(d.ID, drone.Designation, "report", text, s.now()); err != nil {
		return api.Text{}, err
	}
	if _, err := s.Home.UpdateDirective(d.ID, "delivered", func(d *home.Directive) { d.State = home.StateDelivered }); err != nil {
		return api.Text{}, err
	}
	s.publish("directive.delivered", d.ID, drone.Designation, "")
	if d.Parent == "" {
		// One result at a time waits for her: a later one replaces it.
		s.drop(d.ID, "", "a later result replaces it", store.ItemResult)
		item, err := s.addItem(store.Item{
			Kind: store.ItemResult, Directive: d.ID, Drone: drone.Designation,
			Title: "result of " + d.ID, Body: text + about, Outside: drone.Outside,
		})
		if err != nil {
			return api.Text{}, err
		}
		return api.Text{Text: fmt.Sprintf("Recorded, and in the Queen's inbox as item %d. She reads this terminal too: give her the result in your reply as well.", item.ID)}, nil
	}
	if _, err := s.send(store.Message{
		Kind: store.KindReport, Sender: drone.Designation, FromDirective: d.ID, ToDirective: d.Parent, Body: text + about,
	}); err != nil {
		return api.Text{}, err
	}
	return api.Text{Text: "Reported to " + d.Asker + ". End your turn; a question about it reaches you here as mail."}, nil
}

// budget sets the budget of a directive the Queen started.
func (s *Server) budget(ctx context.Context, c caller, req api.BudgetRequest) (api.Text, error) {
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Text{}, err
	}
	if d.Parent != "" {
		top, _, err := s.top(d)
		if err != nil {
			return api.Text{}, err
		}
		return api.Text{}, errorf(http.StatusBadRequest, "%s was requested under %s, which holds the budget", d.ID, top.ID)
	}
	if req.Depth < 0 || req.Bodies < 0 {
		return api.Text{}, errorf(http.StatusBadRequest, "a limit cannot be negative")
	}
	subs, subsErr := s.subscriptions()
	if req.Level != "" {
		switch _, ok := subs.Rank(req.Level); {
		case subsErr != nil:
			return api.Text{}, subsErr
		case !subs.Any():
			return api.Text{}, noLevels()
		case !ok:
			return api.Text{}, notALevel(subs, req.Level)
		}
	}
	if req.Depth > 0 || req.Bodies > 0 || req.Level != "" {
		d, err = s.Home.UpdateDirective(d.ID, "budget", func(d *home.Directive) {
			own := home.Budget{}
			if d.Budget != nil {
				own = *d.Budget
			}
			if req.Depth > 0 {
				own.Depth = req.Depth
			}
			if req.Bodies > 0 {
				own.Bodies = req.Bodies
			}
			if req.Level != "" {
				own.Level = req.Level
			}
			d.Budget = &own
		})
		if err != nil {
			return api.Text{}, err
		}
	}
	b := s.budgetOf(d)
	out := fmt.Sprintf("%s: requests %d deep, %d drones at once", d.ID, b.Depth, b.Bodies)
	if subsErr == nil && subs.Any() {
		out += ", levels up to " + s.ceiling(subs, d)
	}
	return api.Text{Text: out}, nil
}

// area prints one area's rules and what it knows, or the list of areas when
// none is named.
func (s *Server) area(ctx context.Context, c caller, req api.AreaRequest) (api.Text, error) {
	if req.Name == "" {
		areas, err := s.Home.Areas()
		if err != nil {
			return api.Text{}, err
		}
		if len(areas) == 0 {
			return api.Text{Text: "This cube has no areas.\n"}, nil
		}
		return api.Text{Text: areaLines(areas)}, nil
	}
	a, err := s.Home.Area(req.Name)
	if err != nil {
		return api.Text{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Area %s\n\n%s\n", a.Name, a.Description)
	if len(a.Projects) > 0 {
		fmt.Fprintf(&b, "\nProjects: %s\n", strings.Join(a.Projects, ", "))
	}
	if a.Body != "" {
		fmt.Fprintf(&b, "\n%s\n", a.Body)
	}
	b.WriteString("\n## What the area knows\n\n" + s.known(a))
	return api.Text{Text: b.String()}, nil
}

// areaLines lists areas, one line each.
func areaLines(areas []home.Area) string {
	var b strings.Builder
	for _, a := range areas {
		fmt.Fprintf(&b, "- %s: %s\n", a.Name, a.Description)
	}
	return b.String()
}
