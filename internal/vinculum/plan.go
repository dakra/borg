package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// plan puts up the plan of a directive the Queen started, as an item in
// her inbox. It takes the place of the one that was up, and holds building
// until she accepts it, also where the directive's workflow does not have
// her accept one.
func (s *Server) plan(ctx context.Context, c caller, req api.PlanRequest) (api.Text, error) {
	drone := *c.drone
	if drone.Question != 0 {
		return api.Text{}, errorf(http.StatusBadRequest, "a body that answers a question has no plan of its own")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return api.Text{}, errorf(http.StatusBadRequest, "the plan is empty")
	}
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return api.Text{}, err
	}
	if d.Parent != "" {
		return api.Text{}, errorf(http.StatusBadRequest,
			"only the drone of a directive the Queen started puts up a plan: %s accepts your work", d.Asker)
	}

	// A directive that is being closed takes no new plan.
	s.bodies.Lock()
	defer s.bodies.Unlock()
	s.planMu.Lock()
	defer s.planMu.Unlock()
	if now, err := s.Home.Directive(d.ID); err != nil {
		return api.Text{}, err
	} else if now.State == home.StateClosed {
		return api.Text{}, errorf(http.StatusConflict, "%s is closed", d.ID)
	}
	if _, err := s.Home.UpdateDirective(d.ID, "its plan waits", func(d *home.Directive) { d.Plan = home.PlanWaits }); err != nil {
		return api.Text{}, err
	}
	s.drop(d.ID, "", "a newer plan took its place", store.ItemPlan)
	item, err := s.addItem(store.Item{
		Kind: store.ItemPlan, Directive: d.ID, Drone: drone.Designation,
		Title: "The plan for " + d.Name, Body: text, Outside: drone.Outside,
	})
	if err != nil {
		return api.Text{}, err
	}
	s.drop(d.ID, drone.Designation, "its plan is in your inbox", store.ItemTurn)
	return api.Text{Text: fmt.Sprintf("Your plan is item %d in the Queen's inbox. Until she accepts it, change no files: "+
		"the vinculum refuses your lasting steps and requests of work that changes files. "+
		"Tell her in your reply that it waits for her there, and end your turn: her answer arrives as mail.", item.ID)}, nil
}

// acceptPlan is the Queen's acceptance of a plan: building under its
// directive may go on. Her words, where she gave any, go to the drone with
// the news.
func (s *Server) acceptPlan(item store.Item, words string) (api.Text, error) {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	// Only a plan that is still up is accepted, and the item says so only
	// once the directive does.
	if now, err := s.item(item.ID); err != nil {
		return api.Text{}, err
	} else if !now.ClosedAt.IsZero() {
		return api.Text{}, errorf(http.StatusConflict, "item %d is closed: %s", item.ID, now.Verdict)
	}
	now := s.now()
	if _, err := s.Home.UpdateDirective(item.Directive, "its plan is accepted", func(d *home.Directive) {
		d.Plan, d.Accepted = home.PlanAccepted, now
	}); err != nil {
		return api.Text{}, err
	}
	if !s.closeItem(item, store.VerdictAccepted, words) {
		return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
	}
	if err := s.Home.AppendRecord(item.Directive, "vinculum", "decision",
		fmt.Sprintf("The Queen accepted the plan of %s (item %d):\n\n%s", item.Drone, item.ID, item.Body), now); err != nil {
		s.logf("record the plan of %s: %v", item.Directive, err)
	}
	told := fmt.Sprintf("The Queen accepted your plan (item %d): build it. It stands in the record.", item.ID)
	if words != "" {
		told += "\n\nShe says:\n\n" + words
		s.herWords(item.Directive, item.Drone, words, false)
	}
	s.tell(item.Directive, item.ID, told)
	return api.Text{Text: fmt.Sprintf("Accepted. %s builds it now.", item.Drone)}, nil
}

// planWaits says that what is named waits for the Queen to accept the plan
// of a top directive. own is whether it is asked for by that directive's
// drone.
func planWaits(top home.Directive, own bool, what string) string {
	if own {
		return what + " waits until the Queen accepts your plan: put it up with `borg plan` when you agree on it, and build once she has accepted it"
	}
	return fmt.Sprintf("%s waits until the Queen accepts the plan of %s, which its drone puts up", what, top.ID)
}

// editWaits returns why a drone may not edit a file yet, or "": its top
// directive's plan waits for the Queen, and the file lies where the work
// is, or its tool does not say where it lies.
func (s *Server) editWaits(drone store.Drone, path string) string {
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return ""
	}
	top, _, err := s.top(d)
	if err != nil || top.Plan != home.PlanWaits {
		return ""
	}
	if path != "" && filepath.IsAbs(path) {
		m := s.site(d.Host)
		var work []string
		for _, dir := range append([]string{d.Dir, d.From, top.Dir, top.From}, s.projectsOf(d)...) {
			if dir == "" {
				continue
			}
			if resolved, err := m.resolved(dir); err == nil {
				work = append(work, resolved)
			}
			work = append(work, dir)
		}
		parent := filepath.Dir(path)
		if resolved, err := m.resolved(parent); err == nil {
			parent = resolved
		}
		if !within(parent, work) && !within(filepath.Dir(path), work) {
			return ""
		}
	}
	return planWaits(top, d.ID == top.ID && drone.Question == 0, "Editing files where the work is")
}
