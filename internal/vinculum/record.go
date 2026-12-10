package vinculum

import (
	"context"
	"slices"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// record tells what happened in a directive, oldest first. The bodies that
// answer one question each are left out.
func (s *Server) record(ctx context.Context, c caller, req api.RecordRequest) (api.Record, error) {
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Record{}, err
	}
	words, err := s.Home.Words(d.ID)
	if err != nil {
		return api.Record{}, err
	}
	record, err := s.Home.Record(d.ID)
	if err != nil {
		return api.Record{}, err
	}
	items, err := s.Store.Items(false)
	if err != nil {
		return api.Record{}, err
	}
	drones, err := s.Store.Drones(false)
	if err != nil {
		return api.Record{}, err
	}

	out := api.Record{Directive: d.ID, State: d.State, Entries: []api.Entry{}}
	for _, e := range home.DirectiveEntries(words) {
		out.Entries = append(out.Entries, api.Entry{At: e.At, Who: e.Who, Kind: "words", Text: e.Text})
	}
	for _, dr := range drones {
		if dr.Directive != d.ID || dr.Question != 0 {
			continue
		}
		runs := strings.Join(slices.DeleteFunc([]string{dr.Harness, dr.Model, dr.Size, dr.Effort},
			func(part string) bool { return part == "" }), ", ")
		if dr.Host != "" {
			runs += ", on " + dr.Host
		}
		out.Entries = append(out.Entries, api.Entry{At: dr.StartedAt, Who: dr.Designation, Kind: "started", Text: runs})
		if !dr.EndedAt.IsZero() {
			out.Entries = append(out.Entries, api.Entry{At: dr.EndedAt, Who: dr.Designation, Kind: "ended", Text: dr.EndedWhy})
		}
	}
	for _, e := range home.DirectiveEntries(record) {
		who, kind, _ := strings.Cut(e.Who, ", ")
		out.Entries = append(out.Entries, api.Entry{At: e.At, Who: who, Kind: kind, Text: e.Text})
	}
	for _, i := range items {
		if i.Directive != d.ID {
			continue
		}
		entry := api.Entry{At: i.CreatedAt, Who: i.Drone, Kind: "item", Item: &api.Item{
			ID: i.ID, Kind: i.Kind, Directive: i.Directive, Area: d.Area, Drone: i.Drone, Title: i.Title,
			Outside: i.Outside, Created: i.CreatedAt, Closed: i.ClosedAt, Verdict: i.Verdict, Answer: i.Answer,
		}}
		if i.Kind == store.ItemQuestion || i.Kind == store.ItemPlan {
			entry.Text = i.Body
		}
		out.Entries = append(out.Entries, entry)
	}
	// Of entries at one time, the words come first, then what became of
	// the drones, the record and the items.
	slices.SortStableFunc(out.Entries, func(a, b api.Entry) int { return a.At.Compare(b.At) })
	return out, nil
}
