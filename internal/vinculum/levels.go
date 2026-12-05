package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// defaultHarness runs the drones of a cube without subscriptions whose
// harness is not named.
const defaultHarness = "claude"

// run is what a body runs on.
type run struct {
	Harness string
	Model   string
	// Subscription is the subscription whose account the body runs on;
	// empty where the cube's list has none for its harness. Level is set
	// for a body that was picked by its level.
	Subscription string
	Level        string
	// Config is the config directory of the subscription's account; empty
	// for the harness's own.
	Config string
}

// noBody is the error of a pick that found nothing: no subscription has a
// model at the level and quota left, or none of a harness that was named
// outright has quota left.
type noBody struct {
	Level   string
	Harness string   // the harness that was named, in place of a level
	Avoid   string   // the vendor the body was not to come from
	Why     []string // of each subscription that was looked at, why not that one
}

func (e *noBody) Error() string {
	what := "no body " + e.where()
	if e.Avoid != "" {
		what = "no body of another vendor than " + e.Avoid + " " + e.where()
	}
	if len(e.Why) == 0 {
		return what + " is on the list: no subscription names a model for that level"
	}
	return what + " is left: " + strings.Join(e.Why, "; ")
}

// where says what a body was looked for at.
func (e *noBody) where() string {
	if e.Harness != "" {
		return "on " + e.Harness
	}
	return "at the level " + e.Level
}

// subscriptions reads the cube's subscription list.
func (s *Server) subscriptions() (home.Subscriptions, error) {
	subs, err := s.Home.Subscriptions()
	if err != nil {
		return subs, errorf(http.StatusConflict, "%v", err)
	}
	return subs, nil
}

// noLevels is the answer to a level named in a cube that has none.
func noLevels() error {
	return errorf(http.StatusBadRequest, "this cube has no subscriptions.toml, and so no levels")
}

// notALevel is the answer to a level the cube does not have.
func notALevel(subs home.Subscriptions, level string) error {
	return errorf(http.StatusBadRequest, "%q is not one of the levels: %s", level, strings.Join(subs.Levels, ", "))
}

// problem says why no body can come from a subscription as it is written,
// or "".
func (s *Server) problem(sub home.Subscription) string {
	adapter, ok := s.Adapters[sub.Harness]
	switch {
	case !ok:
		return fmt.Sprintf("names the unknown harness %q", sub.Harness)
	case sub.Config != "" && adapter.ConfigEnv() == "":
		return fmt.Sprintf("names a config directory, and %s takes none", sub.Harness)
	}
	return ""
}

// pick returns the first of the cube's subscriptions that has a model at
// the level and quota left, and that is not of the vendor to avoid. It never
// answers with another level.
func (s *Server) pick(subs home.Subscriptions, level, avoid string) (run, error) {
	if _, ok := subs.Rank(level); !ok {
		return run{}, notALevel(subs, level)
	}
	exhausted, err := s.Store.Exhausted(s.now())
	if err != nil {
		return run{}, err
	}
	none := &noBody{Level: level, Avoid: avoid}
	for _, sub := range subs.List {
		model := sub.Models[level]
		if model == "" {
			continue
		}
		switch why := s.unusable(sub, exhausted); {
		case why == "" && avoid != "" && sub.Vendor == avoid:
			none.Why = append(none.Why, sub.Name+" is "+avoid+"'s")
		case why != "":
			none.Why = append(none.Why, why)
		default:
			return run{Harness: sub.Harness, Model: model, Subscription: sub.Name, Level: level, Config: sub.Config}, nil
		}
	}
	return run{}, none
}

// unusable says why no body can come from a subscription now, or "".
func (s *Server) unusable(sub home.Subscription, exhausted map[string]time.Time) string {
	until, out := exhausted[sub.Name]
	switch problem := s.problem(sub); {
	case problem != "":
		return sub.Name + " " + problem
	case out && until.IsZero():
		return sub.Name + " is exhausted"
	case out:
		return sub.Name + " is exhausted until " + until.Local().Format("2006-01-02 15:04")
	}
	return ""
}

// named returns what a body runs on whose harness was named outright: the
// account of the first subscription of that harness that has quota left,
// and the harness's own account where the list has none for it.
func (s *Server) named(subs home.Subscriptions, harnessName, model string) (run, error) {
	exhausted, err := s.Store.Exhausted(s.now())
	if err != nil {
		return run{}, err
	}
	none := &noBody{Harness: harnessName}
	for _, sub := range subs.List {
		if sub.Harness != harnessName {
			continue
		}
		if why := s.unusable(sub, exhausted); why != "" {
			none.Why = append(none.Why, why)
			continue
		}
		return run{Harness: harnessName, Model: model, Subscription: sub.Name, Config: sub.Config}, nil
	}
	if len(none.Why) > 0 {
		return run{}, none
	}
	return run{Harness: harnessName, Model: model}, nil
}

// runFor returns what the body of a directive runs on: the harness and
// model its header names, else a subscription's model at its level.
func (s *Server) runFor(d home.Directive) (run, error) {
	subs, err := s.subscriptions()
	if err != nil {
		return run{}, err
	}
	switch {
	case d.Harness != "":
		return s.named(subs, d.Harness, d.Model)
	case subs.Any():
		level := d.Level
		if level == "" {
			level = subs.Default
		}
		return s.pick(subs, level, d.Avoid)
	case d.Level != "" || d.Avoid != "":
		return run{}, errorf(http.StatusConflict,
			"%s is at the level %s, and this cube has no subscriptions.toml any more. No other model is used in its place: put the list back", d.ID, d.Level)
	}
	return run{Harness: defaultHarness, Model: d.Model}, nil
}

// runForArea returns what a body of an area runs on that is started for a
// drone's directive without holding one of its own: what the area names,
// else what the directive's own body would.
func (s *Server) runForArea(area home.Area, asker store.Drone, d home.Directive) (run, error) {
	if area.Harness != "" || area.Model != "" {
		d.Harness, d.Model = runsOn(area, asker.Harness, asker.Model)
	}
	return s.runFor(d)
}

// runOf returns what a live drone runs on, for a clone of it.
func runOf(d store.Drone) run {
	return run{Harness: d.Harness, Model: d.Model, Subscription: d.Subscription, Level: d.Level, Config: d.Config}
}

// vendorOf returns the vendor whose model a drone runs on, or "" when that
// is not known.
func vendorOf(subs home.Subscriptions, d store.Drone) string {
	if sub, ok := subs.Find(d.Subscription); ok {
		return sub.Vendor
	}
	return home.VendorOf(d.Harness)
}

// ceiling returns the highest level a request under a top directive may
// name: its budget's, else the level of the top directive itself, else the
// default level.
func (s *Server) ceiling(subs home.Subscriptions, top home.Directive) string {
	for _, level := range []string{s.budgetOf(top).Level, top.Level} {
		if _, ok := subs.Rank(level); ok {
			return level
		}
	}
	return subs.Default
}

// levelFor returns the level a body under a top directive is picked at: the
// one that was asked for, which the top directive's budget must allow, else
// the default level or the highest the budget allows, whichever is lower.
func (s *Server) levelFor(subs home.Subscriptions, top home.Directive, asked string) (string, error) {
	highest := s.ceiling(subs, top)
	most, _ := subs.Rank(highest)
	if asked == "" {
		if rank, _ := subs.Rank(subs.Default); rank <= most {
			return subs.Default, nil
		}
		return highest, nil
	}
	rank, ok := subs.Rank(asked)
	if !ok {
		return "", notALevel(subs, asked)
	}
	if rank > most {
		return "", errorf(http.StatusConflict,
			"the budget of %s allows levels up to %s: do this at that level, or have the Queen raise it with `borg budget %s --level %s`",
			top.ID, highest, top.ID, asked)
	}
	return asked, nil
}

// noBodyTitle begins the title of the inbox item about a body that was not
// to be had.
const noBodyTitle = "No body left "

// outOfBodies puts into the Queen's inbox that a drone found no body,
// unless that is open there already, and returns the answer for the drone.
// The item parks the drone's directive until she answers, or until a
// subscription has quota again.
func (s *Server) outOfBodies(asker store.Drone, none *noBody, what string) error {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	title := noBodyTitle + none.where()
	var id int64
	if open, err := s.Store.OpenItems(asker.Directive); err == nil {
		for _, i := range open {
			if i.Kind == store.ItemQuestion && i.Drone == asker.Designation && i.Title == title {
				id = i.ID
			}
		}
	}
	if id == 0 {
		item, err := s.addItem(store.Item{
			Kind: store.ItemQuestion, Directive: asker.Directive, Drone: asker.Designation, Title: title, Outside: asker.Outside,
			Body: fmt.Sprintf("%s asked for %s, and found %v.\n\n"+
				"With `borg subscription NAME available` this closes, and the drone is told to ask again. "+
				"Or answer here, such as with what to use instead, or after a change to subscriptions.toml: your answer reaches the drone as mail.",
				asker.Designation, what, none),
		})
		if err != nil {
			return err
		}
		id = item.ID
	}
	return errorf(http.StatusConflict,
		"%v. Nothing else is used in its place. The Queen was asked, as item %d: her answer arrives as mail, and so does word that a body is to be had again. "+
			"Go on with other work, or end your turn and you are woken.", none, id)
}

// bodiesBack tells the drones that found no body to ask again, and closes
// what they put in the Queen's inbox: a subscription has quota once more.
// It returns the drones it told.
func (s *Server) bodiesBack(subscription string) []string {
	s.inboxMu.Lock()
	open, err := s.Store.Items(true)
	if err != nil {
		s.logf("inbox: %v", err)
	}
	var waiting []store.Item
	for _, i := range open {
		if i.Kind == store.ItemQuestion && strings.HasPrefix(i.Title, noBodyTitle) &&
			s.closeItem(i, store.VerdictMoot, subscription+" is available again") {
			waiting = append(waiting, i)
		}
	}
	s.inboxMu.Unlock()
	var told []string
	for _, i := range waiting {
		s.tell(i.Directive, i.ID, "The subscription "+subscription+" is available again. Ask again for what found no body.")
		told = append(told, i.Drone)
	}
	return told
}

// lapse takes the mark off the subscriptions whose quota is back by now.
func (s *Server) lapse() {
	names, err := s.Store.Lapsed(s.now())
	if err != nil {
		s.logf("subscriptions: %v", err)
	}
	for _, name := range names {
		s.available(name)
	}
}

// available makes it known that a subscription has quota again, and returns
// the drones that were told to ask again.
func (s *Server) available(name string) []string {
	s.publish("subscription.available", "", "", name)
	s.logf("the subscription %s is available again", name)
	return s.bodiesBack(name)
}

// trusted lists the directories a harness is told to trust for a body that
// works in dir: dir, the root of its repository, and the main checkout a
// worktree belongs to.
func trusted(dir string) []string {
	dirs := []string{dir}
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if root, err := git(dir, "rev-parse", "--show-toplevel"); err == nil {
		add(root)
		if common, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil && filepath.Base(common) == ".git" {
			add(filepath.Dir(common))
		}
	}
	return dirs
}

// span reads how long a subscription stays marked: a duration such as 5h or
// 90m, or a number of days such as 2d.
func span(text string) (time.Duration, error) {
	var d time.Duration
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, errorf(http.StatusBadRequest, "--for takes a time such as 5h, 90m or 2d, not %q", text)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(text); err != nil {
			return 0, errorf(http.StatusBadRequest, "--for takes a time such as 5h, 90m or 2d, not %q", text)
		}
	}
	if d <= 0 {
		return 0, errorf(http.StatusBadRequest, "--for takes a time that lies ahead, not %q", text)
	}
	return d, nil
}

// subscription handles `borg subscription`: the cube's subscriptions with
// the state of each, after a mark on one when the request names it.
func (s *Server) subscription(ctx context.Context, c caller, req api.SubscriptionRequest) (api.Subscriptions, error) {
	subs, err := s.subscriptions()
	if err != nil {
		return api.Subscriptions{}, err
	}
	out := api.Subscriptions{Levels: subs.Levels, Default: subs.Default, List: []api.Subscription{}}
	if req.Name != "" {
		sub, ok := subs.Find(req.Name)
		if !ok {
			return out, errorf(http.StatusNotFound, "there is no subscription %q; `borg subscription` lists them", req.Name)
		}
		switch req.State {
		case "exhausted":
			var until time.Time
			if req.For != "" {
				d, err := span(req.For)
				if err != nil {
					return out, err
				}
				until = s.now().Add(d)
			}
			if err := s.Store.SetExhausted(sub.Name, until); err != nil {
				return out, err
			}
			s.publish("subscription.exhausted", "", "", sub.Name)
			s.logf("the subscription %s is marked as exhausted", sub.Name)
			out.Text = s.exhaustedText(sub.Name, until)
		case "available":
			if err := s.Store.SetAvailable(sub.Name); err != nil {
				return out, err
			}
			out.Text = sub.Name + " is available again.\n"
			if told := s.available(sub.Name); len(told) > 0 {
				out.Text += "Told to ask again for the body they did not get: " + strings.Join(told, ", ") + ".\n"
			}
		default:
			return out, errorf(http.StatusBadRequest, "say what became of %s: exhausted or available", sub.Name)
		}
	} else if req.State != "" || req.For != "" {
		return out, errorf(http.StatusBadRequest, "name the subscription")
	}

	exhausted, err := s.Store.Exhausted(s.now())
	if err != nil {
		return out, err
	}
	live, err := s.Store.Drones(true)
	if err != nil {
		return out, err
	}
	for _, sub := range subs.List {
		entry := api.Subscription{
			Name: sub.Name, Harness: sub.Harness, Vendor: sub.Vendor, Config: sub.Config, Models: sub.Models,
			Problem: s.problem(sub),
		}
		entry.Until, entry.Exhausted = exhausted[sub.Name]
		for _, d := range live {
			if d.Subscription == sub.Name {
				entry.Live++
			}
		}
		out.List = append(out.List, entry)
	}
	return out, nil
}

// exhaustedText says what a mark on a subscription means, and which
// directives have a drone that runs on it.
func (s *Server) exhaustedText(name string, until time.Time) string {
	var b strings.Builder
	b.WriteString(name + " is marked as exhausted")
	if !until.IsZero() {
		b.WriteString(" until " + until.Local().Format("2006-01-02 15:04"))
	}
	b.WriteString(". A new body comes from the next subscription that has a model at its level.\n")
	live, err := s.Store.Drones(true)
	if err != nil {
		return b.String()
	}
	var directives []string
	for _, d := range live {
		if d.Subscription == name && d.Question == 0 && !slices.Contains(directives, d.Directive) {
			directives = append(directives, d.Directive)
			fmt.Fprintf(&b, "  %s runs on it, for %s\n", d.Designation, d.Directive)
		}
	}
	if len(directives) > 0 {
		b.WriteString("These drones stay where they are. `borg handover DIRECTIVE --replace` gives a directive a body from another subscription.\n")
	}
	return b.String()
}

// usage handles `borg usage`: the bodies that were started and the time
// they ran, by subscription and by directive. With a directive named, what
// ran under the directive the Queen started it belongs to.
func (s *Server) usage(ctx context.Context, c caller, req api.UsageRequest) (api.Usage, error) {
	out := api.Usage{Subscriptions: []api.Used{}, Directives: []api.Used{}}
	directives, err := s.Home.Directives()
	if err != nil {
		return out, err
	}
	parent := map[string]string{}
	for _, d := range directives {
		parent[d.ID] = d.Parent
	}
	topOf := func(id string) string {
		for range len(parent) {
			up, ok := parent[id]
			if !ok || up == "" {
				break
			}
			id = up
		}
		return id
	}
	under := ""
	if req.Directive != "" {
		d, err := s.Home.FindDirective(req.Directive)
		if err != nil {
			return out, err
		}
		under = topOf(d.ID)
	}
	subs, _ := s.Home.Subscriptions()
	drones, err := s.Store.Drones(false)
	if err != nil {
		return out, err
	}
	bySubscription, byDirective := map[string]*api.Used{}, map[string]*api.Used{}
	count := func(rows map[string]*api.Used, name string, d store.Drone) {
		row := rows[name]
		if row == nil {
			row = &api.Used{Name: name}
			rows[name] = row
		}
		row.Started++
		end := d.EndedAt
		if d.State == store.StateLive {
			row.Live++
			end = s.now()
		}
		if end.After(d.StartedAt) {
			row.Hours += end.Sub(d.StartedAt).Hours()
		}
	}
	for _, d := range drones {
		top := topOf(d.Directive)
		if under != "" && top != under {
			continue
		}
		name := d.Subscription
		if name == "" {
			name = strings.TrimSpace(d.Harness+" "+d.Model) + ", named outright"
		}
		count(bySubscription, name, d)
		// Under one directive, each directive below it has a line of its own.
		if under != "" {
			top = d.Directive
		}
		count(byDirective, top, d)
	}
	// The subscriptions come in the order they are used, then what was
	// named outright.
	for _, sub := range subs.List {
		if row := bySubscription[sub.Name]; row != nil {
			out.Subscriptions = append(out.Subscriptions, *row)
			delete(bySubscription, sub.Name)
		} else if under == "" {
			out.Subscriptions = append(out.Subscriptions, api.Used{Name: sub.Name})
		}
	}
	out.Subscriptions = append(out.Subscriptions, sorted(bySubscription)...)
	out.Directives = sorted(byDirective)
	return out, nil
}

func sorted(rows map[string]*api.Used) []api.Used {
	out := make([]api.Used, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// levelsBrief tells a drone of the cube's levels, or "" in a cube that has
// none.
func (s *Server) levelsBrief(drone store.Drone, d home.Directive, requests bool) string {
	subs, err := s.Home.Subscriptions()
	if err != nil || !subs.Any() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- Work is addressed to a level. From the weakest to the strongest, the levels are: %s. ", strings.Join(subs.Levels, ", "))
	if drone.Level != "" {
		fmt.Fprintf(&b, "You run at the level %s. ", drone.Level)
	} else {
		fmt.Fprintf(&b, "You run on %s, which was named outright. ", strings.TrimSpace(drone.Harness+" "+drone.Model))
	}
	if requests {
		if top, _, err := s.top(d); err == nil {
			fmt.Fprintf(&b, "A request names the level its work needs, the cheapest that fits and at most %s: "+
				"`borg request AREA --level LEVEL …`. ", s.ceiling(subs, top))
		}
	}
	if d.Harness == "" {
		b.WriteString("When the work turns out to be above your level, write where it stands with `borg note`, " +
			"then hand it to a stronger body: `borg handover --level LEVEL TEXT`.")
	}
	b.WriteString("\n")
	if requests {
		b.WriteString("- Review comes before work is called done. Before you report what you built, request a review of it from the area it belongs to, " +
			"with `--review`: it goes to a model of another vendor than yours. " +
			"Where a review does not fit, such as for a change of a few lines, say so in your report.\n")
	}
	return b.String()
}
