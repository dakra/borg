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

// review asks for the reviews that the workflow of the caller's top
// directive names, or those of them that the request names: a request of
// work that changes no files, in the caller's workspace, for each that has
// none under way.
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
	flow, err := s.reviewsOf(top)
	if err != nil {
		return api.Text{}, err
	}
	reviews := s.reviewsTo(flow, asker)
	if len(reviews) == 0 {
		own := "ask an area with `borg request AREA --workspace none --harness NAME`"
		if subs, err := s.subscriptions(); err == nil && anotherVendor(subs, asker) {
			own = "ask an area with `borg request AREA --workspace none --review`, or with `--harness NAME`"
		}
		if len(flow.Reviews) == 0 {
			return api.Text{}, errorf(http.StatusBadRequest, "the workflow of %s names no reviews: for one of your own, %s", top.ID, own)
		}
		return api.Text{}, errorf(http.StatusBadRequest,
			"the workflow %s names only reviews by another vendor that you may leave out, and the cube uses no subscription of another vendor than yours: leave them out. For one of your own, %s",
			flow.Name, own)
	}
	if len(req.Only) > 0 {
		var names []string
		for _, r := range reviews {
			names = append(names, r.Name)
		}
		var only []home.Review
		for _, name := range req.Only {
			want, err := home.ParseReview(name)
			i := slices.IndexFunc(reviews, func(r home.Review) bool { return err == nil && r.Name == want.Name })
			if i < 0 {
				return api.Text{}, errorf(http.StatusBadRequest, "the workflow %s has you ask for no review %s: it has you ask for %s", flow.Name, name, strings.Join(names, ", "))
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
		err := s.reviewUnderWay(top, r.Name)
		var got api.Started
		if err == nil {
			got, err = s.startRequest(ctx, asker, home.Area{}, api.RequestRequest{
				Name: home.Slug("review " + strings.ReplaceAll(r.Name, ":", " ")), Workspace: home.WorkspaceNone,
				Size: r.Size, Effort: r.Effort, Harness: r.Harness, Review: r.Other,
			}, text, r)
		}
		var under *underWay
		switch {
		case errors.As(err, &under):
			going++
			said = append(said, fmt.Sprintf("The review %s is under way, as the directive %s.", r.Name, under.id))
		case err != nil:
			said = append(said, fmt.Sprintf("The review %s does not start: %v.", r.Name, err))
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

// reviewsOf reads the workflow of a top directive for the reviews it
// names. A workflow that cannot be read is an error, so that the reviews
// it names are not left out.
func (s *Server) reviewsOf(top home.Directive) (home.Workflow, error) {
	if top.Workflow == "" {
		return home.Workflow{}, nil
	}
	flow, err := home.ReadWorkflow(s.workflows(), top.Workflow)
	if err != nil {
		return flow, errorf(http.StatusConflict,
			"the workflow %s of %s cannot be read, so the reviews it names are not known: %v. Tell the Queen with `borg ask queen`", top.Workflow, top.ID, err)
	}
	return flow, nil
}

// reviewsTo returns the reviews of a workflow that a drone under it is to
// ask for: each, but an optional one by another vendor where the cube uses
// no subscription of another vendor than the drone's.
func (s *Server) reviewsTo(flow home.Workflow, drone store.Drone) []home.Review {
	reviews := flow.ParsedReviews()
	if subs, err := s.subscriptions(); err == nil && !anotherVendor(subs, drone) {
		reviews = slices.DeleteFunc(reviews, func(r home.Review) bool { return r.Optional && r.Other })
	}
	return reviews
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

// reviewUnderWay returns an *underWay where a review of the name is open
// under the top directive and counts.
func (s *Server) reviewUnderWay(top home.Directive, name string) error {
	under, err := s.reviewsUnder(top)
	if err != nil {
		return err
	}
	since, _ := reviewsSince(top)
	for _, d := range under {
		if d.Review == name && d.State == home.StateOpen && !d.Created.Before(since) {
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

// reviewedSteps are the lasting steps that wait for the reviews a workflow
// names.
var reviewedSteps = []string{policy.Commit, policy.Land, policy.Push, policy.PR}

// reviewsMissing returns why a lasting step of a kind under a top directive
// waits for reviews, or "": of the reviews its workflow names that are not
// optional, those that were not asked for and reported since the Queen
// accepted its plan, or since it started.
func (s *Server) reviewsMissing(top home.Directive, kind string) (string, error) {
	if !slices.Contains(reviewedSteps, kind) {
		return "", nil
	}
	flow, err := s.reviewsOf(top)
	if err != nil || len(flow.Reviews) == 0 {
		return "", err
	}
	since, sinceWhat := reviewsSince(top)
	under, err := s.reviewsUnder(top)
	if err != nil {
		return "", err
	}
	var missing []string
	for _, r := range flow.ParsedReviews() {
		if !r.Optional && !slices.ContainsFunc(under, func(d home.Directive) bool {
			return d.Review == r.Name && !d.Reviewed.IsZero() && !d.Created.Before(since)
		}) {
			missing = append(missing, r.Name)
		}
	}
	if len(missing) == 0 {
		return "", nil
	}
	return fmt.Sprintf("this step waits for the reviews that the workflow %s names: %s did not report since %s. "+
		"Ask for them with `borg review`, and fix what they find first", flow.Name, strings.Join(missing, " and "), sinceWhat), nil
}

// reviewsBrief tells a drone that builds under a workflow that names
// reviews how to have them, or returns "".
func (s *Server) reviewsBrief(drone store.Drone, d home.Directive) string {
	if d.Review != "" || d.Workspace == home.WorkspaceNone {
		return ""
	}
	top, _, err := s.top(d)
	if err != nil {
		return ""
	}
	flow := s.workflowOf(top)
	var must, mustNames, may []string
	for _, r := range s.reviewsTo(flow, drone) {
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
	switch {
	case len(must) == 0:
		fmt.Fprintf(&b, "The workflow %s has the work reviewed before it lasts, by default by %s. ", flow.Name, strings.Join(may, " and "))
	case len(may) == 0:
		fmt.Fprintf(&b, "The workflow %s has the work reviewed before it lasts, by %s. ", flow.Name, strings.Join(must, " and "))
	default:
		fmt.Fprintf(&b, "The workflow %s has the work reviewed before it lasts, by %s, and by default also by %s. ",
			flow.Name, strings.Join(must, " and "), strings.Join(may, " and "))
	}
	b.WriteString("Before you ask for a commit, a landing, a push or a pull request, have it reviewed with `borg review TEXT`, where TEXT says what changed, where, and what it is for. " +
		"It asks for each review the workflow names; `--only NAME` asks for the review of that name alone, and can be given more than once. ")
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
