package vinculum

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/policy"
	"github.com/dakra/borg/internal/store"
)

// review asks for the reviews of the caller's top directive, or those of
// them that the request names: a request of work that changes no files, in
// the caller's workspace, for each that the caller's directive has none
// under way of.
func (s *Server) review(ctx context.Context, c caller, req api.ReviewRequest) (api.Text, error) {
	asker := *c.drone
	if asker.Question != 0 {
		return api.Text{}, errorf(http.StatusBadRequest, "a body that answers a question asks for no review")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return api.Text{}, errorf(http.StatusBadRequest, "say what to review: what changed, where, and what it is for")
	}
	d, err := s.Home.Directive(asker.Directive)
	if err != nil {
		return api.Text{}, err
	}
	if d.Review != "" {
		return api.Text{}, errorf(http.StatusBadRequest, "you review the work of %s: report what you find", d.Asker)
	}
	top, _, err := s.top(d)
	if err != nil {
		return api.Text{}, err
	}
	by, all, err := s.reviewsOf(top)
	if err != nil {
		return api.Text{}, err
	}
	reviews := s.reviewsTo(all, asker)
	if len(reviews) == 0 {
		own := "ask an area with `borg request AREA --workspace none --harness NAME`"
		if subs, err := s.subscriptions(); err == nil && anotherVendor(subs, asker) {
			own = "ask an area with `borg request AREA --workspace none --review`, or with `--harness NAME`"
		}
		if len(all) == 0 && by.own() {
			return api.Text{}, errorf(http.StatusBadRequest, "%s names no reviews: for one of your own, %s", by, own)
		} else if len(all) == 0 {
			return api.Text{}, errorf(http.StatusBadRequest, "the workflow of %s names no reviews: for one of your own, %s", top.ID, own)
		}
		return api.Text{}, errorf(http.StatusBadRequest,
			"%s names only reviews that you may leave out and that this cube cannot give you: leave them out. For one of your own, %s",
			by, own)
	}
	if len(req.Only) > 0 {
		var names []string
		for _, r := range reviews {
			names = append(names, r.Name)
		}
		var only []aReview
		for _, name := range req.Only {
			want, err := home.ParseReview(name)
			i := slices.IndexFunc(reviews, func(r aReview) bool { return err == nil && r.Name == want.Name })
			if i < 0 {
				return api.Text{}, errorf(http.StatusBadRequest, "%s has you ask for no review %s: it has you ask for %s", by, name, strings.Join(names, ", "))
			}
			if !slices.Contains(only, reviews[i]) {
				only = append(only, reviews[i])
			}
		}
		reviews = only
	}
	if top.Plan == home.PlanWaits {
		return api.Text{}, errorf(http.StatusConflict, "%s", planWaits(top, d.ID == top.ID, "A review of the work"))
	}
	var said []string
	going := 0
	for _, r := range reviews {
		// startRequest looks again, where no other call can start one.
		err := s.reviewUnderWay(top, d.ID, r.Name)
		var got api.Started
		switch {
		case err != nil:
		case r.by.Unused:
			err = errorf(http.StatusConflict, "this cube does not use the subscription %s. %s", r.By, by.change(r.Name))
		default:
			req := r.request()
			req.Name, req.Workspace = home.Slug("review "+strings.ReplaceAll(r.Name, ":", " ")), home.WorkspaceNone
			got, err = s.startRequest(ctx, asker, home.Area{}, req, text, r)
		}
		var under *underWay
		switch {
		case errors.As(err, &under):
			going++
			said = append(said, fmt.Sprintf("The review %s is under way, as the directive %s.", r.Name, under.id))
		case err != nil:
			said = append(said, fmt.Sprintf("The review %s does not start: %s.", r.Name, strings.TrimSuffix(err.Error(), ".")))
		default:
			going++
			said = append(said, fmt.Sprintf("%s reviews as %s, in the directive %s.", got.Drone, r.Name, got.Directive))
		}
	}
	if going == 0 {
		return api.Text{}, errorf(http.StatusConflict, "%s", strings.Join(said, "\n"))
	}
	said = append(said, "Each report arrives as mail: go on with other work, or end your turn and you are woken.")
	return api.Text{Text: strings.Join(said, "\n")}, nil
}

// reviewsBy is who names the reviews of a top directive: the directive,
// where the Queen named them for it, else its workflow.
type reviewsBy struct {
	noun string // reviewsByDirective or reviewsByWorkflow
	name string
}

const (
	reviewsByDirective = "directive"
	reviewsByWorkflow  = "workflow"
)

func reviewsNamedBy(top home.Directive) reviewsBy {
	if len(top.Reviews) > 0 {
		return reviewsBy{reviewsByDirective, top.ID}
	}
	return reviewsBy{reviewsByWorkflow, top.Workflow}
}

func (b reviewsBy) own() bool { return b.noun == reviewsByDirective }

func (b reviewsBy) String() string { return "the " + b.noun + " " + b.name }

// change says what a drone does about a review that cannot be had: the
// Queen changes the review of a workflow, and is told of one that she
// named for the directive.
func (b reviewsBy) change(review string) string {
	if b.own() {
		return fmt.Sprintf("Tell the Queen with `borg ask queen` that the review %s of %s cannot be had", review, b)
	}
	return fmt.Sprintf("Ask the Queen with `borg ask queen` to change the review %s of %s", review, b)
}

// reviewsOf returns the reviews of a top directive in this cube, and who
// names them: the directive, else its workflow. A workflow that cannot be
// read, or a review that is by none of the cube's subscriptions or a
// harness, is an error, so that the reviews are not left out.
func (s *Server) reviewsOf(top home.Directive) (reviewsBy, []aReview, error) {
	by := reviewsNamedBy(top)
	if !by.own() && top.Workflow == "" {
		return by, nil, nil
	}
	subs, err := s.subscriptions()
	if err != nil {
		return by, nil, err
	}
	if by.own() {
		reviews, err := reviewsOwn(top.Reviews, subs)
		if err != nil {
			return by, nil, errorf(http.StatusConflict, "the reviews of %s: %v. Tell the Queen with `borg ask queen`", by, err)
		}
		return by, reviews, nil
	}
	flow, err := home.ReadWorkflow(s.workflows(), top.Workflow)
	if err != nil {
		return by, nil, errorf(http.StatusConflict,
			"the workflow %s of %s cannot be read, so the reviews it names are not known: %v. Tell the Queen with `borg ask queen`", top.Workflow, top.ID, err)
	}
	reviews, err := reviewsIn(flow, subs)
	if err != nil {
		return by, nil, errorf(http.StatusConflict, "the workflow %s of %s: %v. Tell the Queen with `borg ask queen`", flow.Name, top.ID, err)
	}
	return by, reviews, nil
}

// aReview is a review that a workflow or a directive names, and who does it
// in the cube.
type aReview struct {
	home.Review
	by home.Reviewer
}

// request returns what a request for the review asks for.
func (r aReview) request() api.RequestRequest {
	return api.RequestRequest{Size: r.Size, Effort: r.Effort, Harness: r.by.Harness, Review: r.by.Other}
}

// reviewsIn returns the reviews of a workflow in a cube: those its
// cube.toml names for the workflow, else those the workflow names.
func reviewsIn(flow home.Workflow, subs home.Subscriptions) ([]aReview, error) {
	names := flow.Reviews
	if list, ok := subs.Reviews[flow.Name]; ok {
		names = list
	}
	return reviewsNamed(names, subs)
}

// reviewsOwn returns the reviews that the Queen named for a directive, in a
// cube: none where home.ReviewsNone stands alone.
func reviewsOwn(names []string, subs home.Subscriptions) ([]aReview, error) {
	if slices.Equal(names, []string{home.ReviewsNone}) {
		return nil, nil
	}
	if slices.Contains(names, home.ReviewsNone) {
		return nil, fmt.Errorf("name the reviews, or %s alone", home.ReviewsNone)
	}
	return reviewsNamed(names, subs)
}

// reviewsNamed returns the reviews that a list names, and who does each in
// a cube.
func reviewsNamed(names []string, subs home.Subscriptions) ([]aReview, error) {
	parsed, err := home.ParseReviews(names)
	if err != nil {
		return nil, err
	}
	var out []aReview
	for _, r := range parsed {
		by, err := subs.Reviewer(r)
		if err != nil {
			return nil, err
		}
		out = append(out, aReview{r, by})
	}
	return out, nil
}

// reviewPicked returns the header of the request for a review under a top
// directive, as far as it says what the review's drone is picked by. asker
// is the drone that asks for the review.
func (s *Server) reviewPicked(top home.Directive, asker store.Drone, r aReview, subs home.Subscriptions) (home.Directive, error) {
	child := home.Directive{Review: r.Name, Subscription: r.by.Subscription}
	err := s.pickedBy(&child, r.request(), home.Area{}, asker, top, subs)
	return child, err
}

// reviewsStarting returns the reviews that the drone of a new top directive
// is told to have, of all that the directive has, and what the drone of
// each would be picked by. asker is the directive's own drone.
func (s *Server) reviewsStarting(top home.Directive, asker store.Drone, all []aReview, subs home.Subscriptions) ([]api.Review, error) {
	var out []api.Review
	for _, r := range s.reviewsTo(all, asker) {
		child, err := s.reviewPicked(top, asker, r, subs)
		if err != nil {
			return nil, err
		}
		out = append(out, api.Review{Name: r.Name, Optional: r.Optional, By: r.By, Size: child.Size, Model: child.Model, Effort: child.Effort})
	}
	return out, nil
}

// reviewsTo returns the reviews of a top directive that a drone under it is
// to ask for: each, but an optional one that the cube cannot give: by another
// vendor where it uses no subscription of another vendor than the drone's,
// or on a subscription it does not use.
func (s *Server) reviewsTo(all []aReview, drone store.Drone) []aReview {
	other := true
	if subs, err := s.subscriptions(); err == nil {
		other = anotherVendor(subs, drone)
	}
	return slices.DeleteFunc(slices.Clone(all), func(r aReview) bool { return r.Optional && (r.by.Unused || r.by.Other && !other) })
}

// anotherVendor reports whether the cube uses a subscription of another
// vendor than the one whose model a drone runs on, where that is known.
func anotherVendor(subs home.Subscriptions, drone store.Drone) bool {
	own := vendorOf(subs, drone)
	return own != "" && slices.ContainsFunc(subs.List, func(sub home.Subscription) bool { return sub.Vendor != own })
}

// reviewsSince returns when the reviews under a top directive count from:
// when the Queen last accepted its plan, else when it started, kept to the
// second as a directive's start is. It says which as well.
func reviewsSince(top home.Directive) (time.Time, string) {
	if !top.Accepted.IsZero() {
		return top.Accepted.Truncate(time.Second), "the Queen accepted the plan"
	}
	return top.Created.Truncate(time.Second), top.ID + " started"
}

// underWay is the answer to a review that has one under way.
type underWay struct{ name, id string }

func (e *underWay) Error() string {
	return fmt.Sprintf("the review %s is under way, as the directive %s", e.name, e.id)
}

// reviewUnderWay returns an *underWay where a directive under the top one
// asked for a review of the name that is open and counts. The report of a
// review reaches the directive that asked for it alone.
func (s *Server) reviewUnderWay(top home.Directive, asker, name string) error {
	under, err := s.reviewsUnder(top)
	if err != nil {
		return err
	}
	since, _ := reviewsSince(top)
	for _, d := range under {
		if d.Parent == asker && d.Review == name && d.State == home.StateOpen && !d.Created.Before(since) {
			return &underWay{name, d.ID}
		}
	}
	return nil
}

// reviewsUnder lists the reviews requested under a top directive.
func (s *Server) reviewsUnder(top home.Directive) ([]home.Directive, error) {
	directives, err := s.Home.Directives()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]home.Directive, len(directives))
	for _, d := range directives {
		byID[d.ID] = d
	}
	var out []home.Directive
	for _, d := range directives {
		if d.Review == "" {
			continue
		}
		at := d
		for depth := 0; at.Parent != "" && depth < 100; depth++ {
			at = byID[at.Parent]
		}
		if at.ID == top.ID {
			out = append(out, d)
		}
	}
	return out, nil
}

// reviewedSteps are the lasting steps that wait for the reviews of a top
// directive.
var reviewedSteps = []string{policy.Commit, policy.Land, policy.Push, policy.PR}

// reviewsMissing returns why a lasting step of a kind under a top directive
// waits for reviews, or "": of its reviews that are not optional, those
// that were not asked for and reported since the Queen accepted its plan,
// or since it started.
func (s *Server) reviewsMissing(top home.Directive, kind string) (string, error) {
	if !slices.Contains(reviewedSteps, kind) {
		return "", nil
	}
	by, all, err := s.reviewsOf(top)
	if err != nil || len(all) == 0 {
		return "", err
	}
	since, sinceWhat := reviewsSince(top)
	under, err := s.reviewsUnder(top)
	if err != nil {
		return "", err
	}
	var missing []string
	for _, r := range all {
		if !r.Optional && !slices.ContainsFunc(under, func(d home.Directive) bool {
			return d.Review == r.Name && !d.Reviewed.IsZero() && !d.Created.Before(since)
		}) {
			missing = append(missing, r.Name)
		}
	}
	if len(missing) == 0 {
		return "", nil
	}
	return fmt.Sprintf("this step waits for the reviews that %s names: %s did not report since %s. "+
		"Ask for them with `borg review`, and fix what they find first", by, strings.Join(missing, " and "), sinceWhat), nil
}

// reviewsBrief tells a drone that builds under a top directive with reviews
// how to have them, or returns "".
func (s *Server) reviewsBrief(drone store.Drone, d home.Directive) string {
	if d.Review != "" || d.Workspace == home.WorkspaceNone {
		return ""
	}
	top, _, err := s.top(d)
	if err != nil {
		return ""
	}
	by, all, err := s.reviewsOf(top)
	if err != nil {
		return ""
	}
	var must, mustNames, may []string
	for _, r := range s.reviewsTo(all, drone) {
		who := fmt.Sprintf("%s (%s)", r, r.Name)
		if r.Optional {
			may = append(may, who)
		} else {
			must, mustNames = append(must, who), append(mustNames, r.Name)
		}
	}
	if len(must)+len(may) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The %s %s has the work reviewed before it lasts, ", by.noun, by.name)
	switch {
	case len(must) == 0:
		fmt.Fprintf(&b, "by default by %s. ", strings.Join(may, " and "))
	case len(may) == 0:
		fmt.Fprintf(&b, "by %s. ", strings.Join(must, " and "))
	default:
		fmt.Fprintf(&b, "by %s, and by default also by %s. ", strings.Join(must, " and "), strings.Join(may, " and "))
	}
	b.WriteString("Before you ask for a commit, a landing, a push or a pull request, have it reviewed with `borg review TEXT`, where TEXT says what changed, where, and what it is for. " +
		"It asks for each review the " + by.noun + " names; `--only NAME` asks for the review of that name alone, and can be given more than once. ")
	if len(may) > 0 {
		b.WriteString("Leave out a review it names by default only where the change is small, or in a later round, as when you only fixed what an earlier review found, " +
			"and say in your report which you left out and why. ")
	}
	b.WriteString("Each reviewer reports to you as mail. Fix what they find that holds, and say in your report what you left and why. ")
	if len(must) > 0 {
		since := "since " + top.ID + " started"
		if top.Plan != "" {
			since = "since the Queen accepted the plan"
		}
		have := "has"
		if len(must) > 1 {
			have = "have"
		}
		fmt.Fprintf(&b, "The vinculum refuses those steps until %s %s reported %s. ", strings.Join(mustNames, " and "), have, since)
	}
	b.WriteString("`borg review` asks again for each review that is not under way, as after a fix that needs another look.\n")
	return b.String()
}

// reviewerBrief tells the drone of a review what it does.
func reviewerBrief(d home.Directive) string {
	return fmt.Sprintf("You review the work of %s in %s, as your assignment says. Change no files, and have none changed. "+
		"Look for what is wrong in it: bugs, what breaks the rules of the project, and what the change misses. "+
		"Check each finding against the code before you report it. "+
		"Report them most severe first, each with where it is, what goes wrong and the smallest fix; or report that you found nothing, and what you looked at.\n",
		d.Asker, on(d.Host, d.Dir))
}
