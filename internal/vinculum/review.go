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
)

// review asks for the reviews that the workflow of the caller's top
// directive names: a request of work that changes no files, in the caller's
// workspace, for each that has none under way.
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
	if len(flow.Reviews) == 0 {
		return api.Text{}, errorf(http.StatusBadRequest,
			"the workflow of %s names no reviews: for one of your own, ask an area with `borg request AREA --workspace none --review`, or with `--harness NAME`", top.ID)
	}
	if top.Plan == home.PlanWaits {
		return api.Text{}, errorf(http.StatusConflict, "%s", planWaits(top, d.ID == top.ID, "A review of the work"))
	}
	var said []string
	going := 0
	for _, name := range flow.Reviews {
		r, _ := home.ParseReview(name)
		// startRequest looks again, where no other call can start one.
		err := s.reviewUnderWay(top, name)
		var got api.Started
		if err == nil {
			got, err = s.startRequest(ctx, asker, home.Area{}, api.RequestRequest{
				Name: home.Slug("review " + strings.ReplaceAll(name, ":", " ")), Workspace: home.WorkspaceNone,
				Size: r.Size, Effort: r.Effort, Harness: r.Harness, Review: r.Other,
			}, text, name)
		}
		var under *underWay
		switch {
		case errors.As(err, &under):
			going++
			said = append(said, fmt.Sprintf("The review %s is under way, as the directive %s.", name, under.id))
		case err != nil:
			said = append(said, fmt.Sprintf("The review %s does not start: %v.", name, err))
		default:
			going++
			said = append(said, fmt.Sprintf("%s reviews as %s, in the directive %s.", got.Drone, name, got.Directive))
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
// waits for reviews, or "": of the reviews its workflow names, those that
// were not asked for and reported since the Queen accepted its plan, or
// since it started.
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
	for _, name := range flow.Reviews {
		if !slices.ContainsFunc(under, func(d home.Directive) bool {
			return d.Review == name && !d.Reviewed.IsZero() && !d.Created.Before(since)
		}) {
			missing = append(missing, name)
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
func (s *Server) reviewsBrief(d home.Directive) string {
	if d.Review != "" || d.Workspace == home.WorkspaceNone {
		return ""
	}
	top, _, err := s.top(d)
	if err != nil {
		return ""
	}
	flow := s.workflowOf(top)
	if len(flow.Reviews) == 0 {
		return ""
	}
	var who []string
	for _, name := range flow.Reviews {
		if r, err := home.ParseReview(name); err == nil {
			who = append(who, fmt.Sprintf("%s (%s)", r, name))
		}
	}
	since := "since " + top.ID + " started"
	if top.Plan != "" {
		since = "since the Queen accepted the plan"
	}
	return fmt.Sprintf("The workflow %s has the work reviewed before it lasts, by %s. "+
		"Before you ask for a commit, a landing, a push or a pull request, have it reviewed with `borg review TEXT`, where TEXT says what changed, where, and what it is for. "+
		"Each reviewer reports to you as mail. Fix what they find that holds, and say in your report what you left and why. "+
		"The vinculum refuses those steps until each review has reported %s. "+
		"`borg review` asks again for each review that is not under way, as after a fix that needs another look.\n",
		flow.Name, strings.Join(who, " and "), since)
}

// reviewerBrief tells the drone of a review what it does.
func reviewerBrief(d home.Directive) string {
	return fmt.Sprintf("You review the work of %s in %s, as your assignment says. Change no files, and have none changed. "+
		"Look for what is wrong in it: bugs, what breaks the rules of the project, and what the change misses. "+
		"Check each finding against the code before you report it. "+
		"Report them most severe first, each with where it is, what goes wrong and the smallest fix; or report that you found nothing, and what you looked at.\n",
		d.Asker, on(d.Host, d.Dir))
}
