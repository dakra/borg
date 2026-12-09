package vinculum

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// run is what a body runs on.
type run struct {
	Harness string
	Model   string
	Effort  string
	// Subscription is the subscription whose account the body runs on;
	// empty where the cube's list has none for its harness. Size is set
	// for a body whose model was picked by its size, and empty for one
	// whose model was named outright.
	Subscription string
	Size         string
	// Config is the config directory of the subscription's account; empty
	// for the harness's own.
	Config string
}

// noBody is the error of a pick that found nothing: no subscription has a
// model of the size and quota left, or none of a harness that was named
// has.
type noBody struct {
	Size         string   // empty where the model was named outright
	Harness      string   // the harness that was named
	Subscription string   // the one subscription the body was to come from
	Avoid        string   // the vendor the body was not to come from
	Why          []string // of each subscription that was looked at, why not that one
}

func (e *noBody) Error() string {
	what := "no body " + e.where()
	if e.Avoid != "" {
		what = "no body of another vendor than " + e.Avoid + " " + e.where()
	}
	if len(e.Why) == 0 {
		return what + " is on the list: no subscription names a model of that size"
	}
	return what + " is left: " + strings.Join(e.Why, "; ")
}

// where says what a body was looked for at.
func (e *noBody) where() string {
	switch {
	case e.Subscription != "" && e.Size != "":
		return "on the subscription " + e.Subscription + " at the size " + e.Size
	case e.Subscription != "":
		return "on the subscription " + e.Subscription
	case e.Size == "":
		return "on " + e.Harness
	case e.Harness != "":
		return "on " + e.Harness + " at the size " + e.Size
	}
	return "at the size " + e.Size
}

// subscriptions reads what the cube's drones run on.
func (s *Server) subscriptions() (home.Subscriptions, error) {
	subs, err := s.Home.Subscriptions(s.Shared)
	if err != nil {
		return subs, errorf(http.StatusConflict, "%v", err)
	}
	return subs, nil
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

// pick returns the first of the cube's subscriptions that has a model of
// the size and quota left, and that is not of the vendor to avoid. With a
// harness named, only its subscriptions are looked at, and where the list
// has none of it the body runs on the harness's own account, on the model
// that is known for the size. It never answers with another size.
func (s *Server) pick(subs home.Subscriptions, harnessName, size, avoid string) (run, error) {
	if !slices.Contains(home.Sizes, size) {
		return run{}, sizes.not(size)
	}
	exhausted, err := s.Store.Exhausted(s.now())
	if err != nil {
		return run{}, err
	}
	none := &noBody{Size: size, Harness: harnessName, Avoid: avoid}
	listed := false
	for _, sub := range subs.List {
		if harnessName != "" && sub.Harness != harnessName {
			continue
		}
		listed = true
		model := sub.Models[size]
		if model == "" {
			continue
		}
		switch why := s.unusable(sub, model, exhausted); {
		case why == "" && avoid != "" && sub.Vendor == avoid:
			none.Why = append(none.Why, sub.Name+" is "+avoid+"'s")
		case why != "":
			none.Why = append(none.Why, why)
		default:
			return run{Harness: sub.Harness, Model: model, Subscription: sub.Name, Size: size, Config: sub.Config}, nil
		}
	}
	if harnessName == "" || listed {
		return run{}, none
	}
	if _, ok := s.Adapters[harnessName]; !ok {
		return run{}, errorf(http.StatusBadRequest, "unknown harness %q", harnessName)
	}
	own, _ := home.OwnAccount(harnessName, "")
	switch model := own.Models[size]; {
	case model == "":
		return run{}, none
	case avoid != "" && own.Vendor == avoid:
		none.Why = append(none.Why, harnessName+" is "+avoid+"'s")
		return run{}, none
	default:
		return run{Harness: harnessName, Model: model, Size: size}, nil
	}
}

// unusable says why no body on a model can come from a subscription now, or
// "".
func (s *Server) unusable(sub home.Subscription, model string, exhausted map[store.Mark]time.Time) string {
	if problem := s.problem(sub); problem != "" {
		return sub.Name + " " + problem
	}
	for _, m := range []store.Mark{{Subscription: sub.Name}, {Subscription: sub.Name, Model: model}} {
		if until, out := exhausted[m]; out {
			return marked(m) + " is exhausted" + untilText(until)
		}
	}
	return ""
}

// marked names what a mark is on: a subscription, or a model of it.
func marked(m store.Mark) string {
	if m.Model == "" {
		return m.Subscription
	}
	return m.Model + " on " + m.Subscription
}

// untilText says until when a mark holds, or "" for one that holds until
// the Queen says otherwise.
func untilText(until time.Time) string {
	if until.IsZero() {
		return ""
	}
	return " until " + until.Local().Format("2006-01-02 15:04")
}

// named returns what a body runs on whose model was named outright: the
// account of the first subscription of its harness that has quota left,
// those that have the model for a size before the others, and the
// harness's own account where the list has none for it.
func (s *Server) named(subs home.Subscriptions, harnessName, model string) (run, error) {
	exhausted, err := s.Store.Exhausted(s.now())
	if err != nil {
		return run{}, err
	}
	has := func(sub home.Subscription) bool {
		for _, of := range sub.Models {
			if of == model {
				return true
			}
		}
		return false
	}
	none := &noBody{Harness: harnessName}
	for _, with := range []bool{true, false} {
		for _, sub := range subs.List {
			if sub.Harness != harnessName || has(sub) != with {
				continue
			}
			if why := s.unusable(sub, model, exhausted); why != "" {
				none.Why = append(none.Why, why)
				continue
			}
			return run{Harness: harnessName, Model: model, Subscription: sub.Name, Config: sub.Config}, nil
		}
	}
	if len(none.Why) > 0 {
		return run{}, none
	}
	return run{Harness: harnessName, Model: model}, nil
}

// runFor returns what the body of a directive runs on: the model its header
// names, else a subscription's model of its size, at its effort.
func (s *Server) runFor(d home.Directive) (run, error) {
	subs, err := s.subscriptions()
	if err != nil {
		return run{}, err
	}
	effort := cmp.Or(d.Effort, subs.Effort)
	if !slices.Contains(harness.Efforts, effort) {
		return run{}, efforts.not(effort)
	}
	if d.Subscription != "" {
		size := cmp.Or(d.Size, subs.Size)
		if d.Model != "" {
			size = ""
		}
		none := &noBody{Size: size, Subscription: d.Subscription}
		switch i := slices.IndexFunc(subs.List, func(sub home.Subscription) bool { return sub.Name == d.Subscription }); {
		case i < 0:
			none.Why = []string{d.Subscription + " is not one this cube uses"}
			return run{}, none
		case size != "" && subs.List[i].Models[size] == "":
			none.Why = []string{d.Subscription + " has no model of the size " + size}
			return run{}, none
		default:
			subs.List = subs.List[i : i+1]
		}
	}
	var runs run
	if d.Model != "" {
		runs, err = s.named(subs, cmp.Or(d.Harness, subs.Harness()), d.Model)
	} else {
		runs, err = s.pick(subs, d.Harness, cmp.Or(d.Size, subs.Size), d.Avoid)
	}
	if none := (*noBody)(nil); d.Subscription != "" && errors.As(err, &none) {
		none.Subscription = d.Subscription
	}
	runs.Effort = effort
	return runs, err
}

// lastsWithout reports whether a subscription that a directive's drones
// alone run on cannot give it a body however much quota it has: the cube
// does not use it, or it has no model of the directive's size.
func lastsWithout(subs home.Subscriptions, d home.Directive) bool {
	return d.Subscription != "" && d.Model == "" && !slices.ContainsFunc(subs.List, func(sub home.Subscription) bool {
		return sub.Name == d.Subscription && sub.Models[cmp.Or(d.Size, subs.Size)] != ""
	})
}

// runForArea returns what a body of an area runs on that is started for a
// drone's directive without holding one of its own: what the area names,
// else what the directive's own body would. Where the area's harness takes
// the place of a model that the directive names, the body is of the size of
// a request that names none. For a review, whose size and effort the
// workflow named for its own drone, it is of the size and effort of such a
// request.
func (s *Server) runForArea(area home.Area, asker store.Drone, d home.Directive) (run, error) {
	if area.Harness != "" || area.Model != "" {
		d.Harness, d.Model = runsOn(area, asker.Harness, asker.Model)
	}
	if d.Review != "" {
		d.Subscription = ""
	}
	if d.Model == "" && d.Size == "" || d.Review != "" {
		subs, err := s.subscriptions()
		if err != nil {
			return run{}, err
		}
		top, _, err := s.top(d)
		if err != nil {
			return run{}, err
		}
		if d.Model == "" {
			if d.Size, err = s.sizeUnder(subs, top, ""); err != nil {
				return run{}, err
			}
		}
		if d.Review != "" {
			if d.Effort, err = s.effortUnder(subs, top, ""); err != nil {
				return run{}, err
			}
		}
	}
	return s.runFor(d)
}

// runOf returns what a live drone runs on, for a clone of it.
func runOf(d store.Drone) run {
	return run{Harness: d.Harness, Model: d.Model, Effort: d.Effort, Subscription: d.Subscription, Size: d.Size, Config: d.Config}
}

// vendorOf returns the vendor whose model a drone runs on, or "" when that
// is not known. Its subscription may be one the cube no longer uses.
func vendorOf(subs home.Subscriptions, d store.Drone) string {
	for _, sub := range subs.Catalogue {
		if sub.Name == d.Subscription {
			return sub.Vendor
		}
	}
	return home.VendorOf(d.Harness)
}

// dial is one of the two things a body is picked by: the size of its
// model, or its effort.
type dial struct {
	list []string // the lowest first
	one  string
	many string
	flag string
}

var (
	sizes   = dial{home.Sizes, "a size", "sizes", "--size"}
	efforts = dial{harness.Efforts, "an effort", "efforts", "--effort"}
)

// not is the answer to a word that is not on the dial.
func (d dial) not(word string) error {
	return errorf(http.StatusBadRequest, "%q is not %s: %s", word, d.one, strings.Join(d.list, ", "))
}

// first returns the first of the words that is on the dial, or "".
func (d dial) first(words ...string) string {
	for _, word := range words {
		if slices.Contains(d.list, word) {
			return word
		}
	}
	return ""
}

// within returns what a body under a top directive gets on the dial: what
// was asked for, which the ceiling must allow, else what a request gets
// that names nothing or the ceiling, whichever is lower.
func (d dial) within(top home.Directive, asked, unasked, highest string) (string, error) {
	most := slices.Index(d.list, highest)
	if asked == "" {
		if slices.Index(d.list, unasked) <= most {
			return unasked, nil
		}
		return highest, nil
	}
	rank := slices.Index(d.list, asked)
	if rank < 0 {
		return "", d.not(asked)
	}
	if rank > most {
		return "", errorf(http.StatusConflict,
			"the budget of %s allows %s up to %s: do this at that, or have the Queen raise it with `borg budget %s %s %s`",
			top.ID, d.many, highest, top.ID, d.flag, asked)
	}
	return asked, nil
}

// ceiling returns the highest size and effort a request under a top
// directive may name: its budget's, else the top directive's own, else
// those of a directive for which none is named.
func (s *Server) ceiling(subs home.Subscriptions, top home.Directive) home.At {
	budget := s.budgetOf(top)
	return home.At{
		Size:   sizes.first(budget.Size, top.Size, subs.Size),
		Effort: efforts.first(budget.Effort, top.Effort, subs.Effort),
	}
}

// sizeUnder and effortUnder return the size and the effort that a body
// under a top directive gets, from what was asked for.
func (s *Server) sizeUnder(subs home.Subscriptions, top home.Directive, asked string) (string, error) {
	return sizes.within(top, asked, subs.Request.Size, s.ceiling(subs, top).Size)
}

func (s *Server) effortUnder(subs home.Subscriptions, top home.Directive, asked string) (string, error) {
	return efforts.within(top, asked, subs.Request.Effort, s.ceiling(subs, top).Effort)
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
				"Or answer here, such as with what to use instead, or after a change to subscriptions.toml or cube.toml: your answer reaches the drone as mail.",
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
// what they put in the Queen's inbox: a subscription, or a model of it, has
// quota once more. The directive of a drone that ran out of quota is handed
// over anew instead. It returns the drones it told.
func (s *Server) bodiesBack(m store.Mark) []string {
	s.inboxMu.Lock()
	open, err := s.Store.Items(true)
	if err != nil {
		s.logf("inbox: %v", err)
	}
	var waiting []store.Item
	for _, i := range open {
		// A body on one subscription comes back with that one alone.
		if _, on, pinned := strings.Cut(i.Title, " on the subscription "); pinned && !strings.HasPrefix(on, m.Subscription+" ") && on != m.Subscription {
			continue
		}
		if i.Kind == store.ItemQuestion && strings.HasPrefix(i.Title, noBodyTitle) &&
			s.closeItem(i, store.VerdictMoot, marked(m)+" is available again") {
			waiting = append(waiting, i)
		}
	}
	s.inboxMu.Unlock()
	what := "The subscription " + m.Subscription
	if m.Model != "" {
		what = "The model " + m.Model + " on the subscription " + m.Subscription
	}
	var told []string
	for _, i := range waiting {
		if strings.HasPrefix(i.Title, spentTitle) {
			s.takeOver(i.Drone, i.Drone+" ran out of quota, and "+marked(m)+" is available again.")
			continue
		}
		s.tell(i.Directive, i.ID, what+" is available again. Ask again for what found no body.")
		told = append(told, i.Drone)
	}
	return told
}

// lapse takes off the marks whose quota is back by now. A model is not
// available again while its whole subscription is marked.
func (s *Server) lapse() {
	marks, err := s.Store.Lapsed(s.now())
	if err != nil {
		s.logf("subscriptions: %v", err)
	}
	if len(marks) == 0 {
		return
	}
	still, err := s.Store.Exhausted(s.now())
	if err != nil {
		s.logf("subscriptions: %v", err)
	}
	for _, m := range marks {
		if _, held := still[store.Mark{Subscription: m.Subscription}]; m.Model != "" && held {
			continue
		}
		s.available(m)
	}
}

// available makes it known that a subscription, or a model of it, has quota
// again, and returns the drones that were told to ask again.
func (s *Server) available(m store.Mark) []string {
	s.publish("subscription.available", "", "", marked(m))
	s.logf("%s is available again", marked(m))
	return s.bodiesBack(m)
}

// exhausted marks a subscription, or a model of it, as having no quota left
// until a time, or with the zero time until the Queen says otherwise.
func (s *Server) exhausted(m store.Mark, until time.Time) error {
	if err := s.Store.SetExhausted(m, until); err != nil {
		return err
	}
	s.publish("subscription.exhausted", "", "", marked(m))
	s.logf("%s is marked as exhausted%s", marked(m), untilText(until))
	return nil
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
	out := api.Subscriptions{
		Sizes: home.Sizes, Efforts: harness.Efforts, List: []api.Subscription{},
		Directive: api.At{Size: subs.Size, Effort: subs.Effort}, Request: api.At(subs.Request),
	}
	if req.Name != "" {
		sub, ok := subs.Find(req.Name)
		if !ok {
			return out, errorf(http.StatusNotFound, "there is no subscription %q; `borg subscription` lists them", req.Name)
		}
		m := store.Mark{Subscription: sub.Name, Model: req.Model}
		switch req.State {
		case "exhausted":
			var models []string
			for _, size := range home.Sizes {
				if model := sub.Models[size]; model != "" && !slices.Contains(models, model) {
					models = append(models, model)
				}
			}
			if m.Model != "" && !slices.Contains(models, m.Model) {
				return out, errorf(http.StatusBadRequest, "%s has no model %q: its models are %s", sub.Name, m.Model, strings.Join(models, ", "))
			}
			var until time.Time
			if req.For != "" {
				d, err := span(req.For)
				if err != nil {
					return out, err
				}
				until = s.now().Add(d)
			}
			if err := s.exhausted(m, until); err != nil {
				return out, err
			}
			out.Text = s.exhaustedText(m, until)
		case "available":
			marks, err := s.Store.Exhausted(s.now())
			if err != nil {
				return out, err
			}
			if err := s.Store.SetAvailable(m); err != nil {
				return out, err
			}
			whole := store.Mark{Subscription: sub.Name}
			if until, held := marks[whole]; m.Model != "" && held {
				out.Text = marked(m) + " has no mark of its own any more, and " + sub.Name + " stays marked as exhausted" + untilText(until) +
					": `borg subscription " + sub.Name + " available` takes that off.\n"
				break
			}
			out.Text = marked(m) + " is available again.\n"
			if told := s.available(m); len(told) > 0 {
				out.Text += "Told to ask again for the body they did not get: " + strings.Join(told, ", ") + ".\n"
			}
		default:
			return out, errorf(http.StatusBadRequest, "say what became of %s: exhausted or available", sub.Name)
		}
	} else if req.State != "" || req.For != "" || req.Model != "" {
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
		entry.Until, entry.Exhausted = exhausted[store.Mark{Subscription: sub.Name}]
		for m, until := range exhausted {
			if m.Subscription == sub.Name && m.Model != "" {
				entry.ExhaustedModels = append(entry.ExhaustedModels, api.ExhaustedModel{Model: m.Model, Until: until})
			}
		}
		slices.SortFunc(entry.ExhaustedModels, func(a, b api.ExhaustedModel) int { return strings.Compare(a.Model, b.Model) })
		for _, d := range live {
			if d.Subscription == sub.Name {
				entry.Live++
			}
		}
		out.List = append(out.List, entry)
	}
	return out, nil
}

// exhaustedText says what a mark on a subscription, or on a model of it,
// means, and which directives have a drone that runs on what is marked.
func (s *Server) exhaustedText(m store.Mark, until time.Time) string {
	var b strings.Builder
	b.WriteString(marked(m) + " is marked as exhausted" + untilText(until) + ".")
	if m.Model == "" {
		b.WriteString(" A new body comes from the next subscription that has a model of its size.\n")
	} else {
		b.WriteString(" A new body on " + m.Model + " comes from the next subscription that has a model of its size, and the other models of " + m.Subscription + " stay in use.\n")
	}
	live, err := s.Store.Drones(true)
	if err != nil {
		return b.String()
	}
	var directives []string
	movable, pinned := false, false
	for _, d := range live {
		if d.Subscription != m.Subscription || (m.Model != "" && d.Model != m.Model) || d.Question != 0 || slices.Contains(directives, d.Directive) {
			continue
		}
		directives = append(directives, d.Directive)
		if of, err := s.Home.Directive(d.Directive); err == nil && of.Subscription == m.Subscription {
			pinned = true
			fmt.Fprintf(&b, "  %s runs on it, for %s, a review that names it\n", d.Designation, d.Directive)
			continue
		}
		movable = true
		fmt.Fprintf(&b, "  %s runs on it, for %s\n", d.Designation, d.Directive)
	}
	if len(directives) > 0 {
		b.WriteString("These drones stay where they are.")
		if movable {
			b.WriteString(" `borg handover DIRECTIVE --replace` gives a directive a body from another subscription.")
		}
		if pinned {
			b.WriteString(" A review that names this subscription gets a body from no other.")
		}
		b.WriteString("\n")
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
	subs, _ := s.Home.Subscriptions(s.Shared)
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
			name = strings.TrimSpace(d.Harness+" "+d.Model) + ", on no subscription"
		}
		count(bySubscription, name, d)
		// Under one directive, each directive below it has a line of its own.
		if under != "" {
			top = d.Directive
		}
		count(byDirective, top, d)
	}
	// The subscriptions come in the order they are used, then what ran on
	// none.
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

// runsBrief tells a drone what it runs on, and how work is addressed.
func (s *Server) runsBrief(drone store.Drone, d home.Directive, requests bool) string {
	subs, err := s.Home.Subscriptions(s.Shared)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- Work is addressed to a size of model and an effort. From the smallest, the sizes are: %s. From the lowest, the efforts are: %s. ",
		strings.Join(home.Sizes, ", "), strings.Join(harness.Efforts, ", "))
	if drone.Size != "" {
		fmt.Fprintf(&b, "You run on a model of the size %s", drone.Size)
	} else {
		fmt.Fprintf(&b, "You run on %s, which was named outright", strings.TrimSpace(drone.Harness+" "+drone.Model))
	}
	if drone.Effort != "" {
		fmt.Fprintf(&b, ", at the effort %s", drone.Effort)
	}
	b.WriteString(". ")
	if requests {
		if top, _, err := s.top(d); err == nil {
			highest := s.ceiling(subs, top)
			size, _ := sizes.within(top, "", subs.Request.Size, highest.Size)
			effort, _ := efforts.within(top, "", subs.Request.Effort, highest.Effort)
			fmt.Fprintf(&b, "A request names what its work needs, the cheapest that fits, and at most the size %s and the effort %s: "+
				"`borg request AREA --size SIZE --effort EFFORT …`. The size decides most of what the work costs. ",
				highest.Size, highest.Effort)
			if top.Model == "" {
				fmt.Fprintf(&b, "A request that names neither runs at %s and %s. ", size, effort)
			} else {
				fmt.Fprintf(&b, "A request that names no size runs on %s, which the Queen named, and one that names no effort at %s. ", top.Model, effort)
			}
		}
	}
	if d.Model == "" {
		b.WriteString("When the work turns out to be above you, write where it stands with `borg note`, " +
			"then hand it to a stronger body: `borg handover --size SIZE TEXT`, or `--effort EFFORT` for the same model at a higher effort.")
	} else {
		b.WriteString("When the work turns out to be above you, write where it stands with `borg note`, " +
			"then hand it to a body at a higher effort: `borg handover --effort EFFORT TEXT`.")
	}
	b.WriteString("\n")
	if requests && d.Review == "" {
		b.WriteString("- A request with `--harness NAME` goes to a drone on that harness")
		if anotherVendor(subs, drone) {
			b.WriteString(", and one with `--review` to a model of another vendor than yours")
		}
		b.WriteString(".\n")
	}
	return b.String()
}
