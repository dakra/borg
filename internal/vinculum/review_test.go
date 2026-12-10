package vinculum

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
)

// reviews returns the reviews requested under a top directive, in the
// order of their names.
func (c *cube) reviews(top string) []home.Directive {
	c.t.Helper()
	under, err := c.srv.reviewsUnder(c.directive(top))
	if err != nil {
		c.t.Fatal(err)
	}
	slices.SortFunc(under, func(a, b home.Directive) int { return strings.Compare(a.Review, b.Review) })
	return under
}

func TestTheWorkIsReviewedBeforeItLasts(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	c.subscriptions(threeSubscriptions)
	c.workflow("careful", "+++\nplan = true\nreviews = [\"other\", \"claude:xl\"]\n+++\nBuild with care.\n")
	top := c.new(api.NewRequest{Workflow: "careful"})
	block := top.RexBlock
	// A review is of the work, which is built once the plan is accepted.
	if code, why := c.refused(block, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		!strings.HasPrefix(why, "A review of the work waits until the Queen accepts your plan") {
		t.Errorf("borg review while the plan waits: %d %s", code, why)
	}
	c.putUp(block, "Build A.")
	c.accept(c.plans()[0].ID)
	if brief := c.brief(block); !strings.Contains(brief, "## Reviews\n\nThe workflow careful has the work reviewed before it lasts, "+
		"by a drone of another vendor (other) and a drone on claude of the size xl (claude:xl).") || !strings.Contains(brief, "borg review TEXT") {
		t.Errorf("the brief does not tell of the reviews:\n%s", brief)
	}

	// A step that lasts waits for the reviews; a command line does not.
	push := api.ActRequest{Action: "push"}
	for _, step := range []api.ActRequest{{Action: "commit", Message: "A"}, {Action: "land"}, push, {Action: "pr", Title: "A"}} {
		if code, why := c.refused(block, "/v1/act", step); code != http.StatusConflict ||
			!strings.HasPrefix(why, "this step waits for the reviews that the workflow careful names: other and claude:xl did not report since the Queen accepted the plan.") {
			t.Errorf("%s before the reviews: %d %s", step.Action, code, why)
		}
	}
	if acted := c.act(block, api.ActRequest{Action: "run", Command: "make"}); acted.Item == 0 {
		t.Errorf("a command line before the reviews: %+v", acted)
	}

	// borg review starts a drone for each, which reviews in the drone's
	// workspace and changes nothing.
	var said api.Text
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look at the change to main.go."}, &said)
	reviews := c.reviews(top.Directive)
	if len(reviews) != 2 || reviews[0].Review != "claude:xl" || reviews[1].Review != "other" || !strings.Contains(said.Text, "reviews as other") {
		t.Fatalf("borg review said %q, and started %+v", said.Text, reviews)
	}
	drones := map[string]string{}
	for _, r := range reviews {
		if r.Workspace != home.WorkspaceNone || r.Dir != c.work || r.Area != "" || r.Asker != top.Drone {
			t.Errorf("the review %s is %+v", r.Review, r)
		}
		holder, err := c.srv.Store.Holder(r.ID)
		if err != nil {
			t.Fatal(err)
		}
		drones[r.Review] = holder.RexBlock
		switch on := c.runsOn(holder.Designation); r.Review {
		case "other":
			if on != "codex gpt-6.2-sol high plus l" || r.Avoid != "anthropic" {
				t.Errorf("the review by another vendor runs on %q, avoiding %q", on, r.Avoid)
			}
		case "claude:xl":
			// The size the workflow names goes past the budget's.
			if !strings.HasPrefix(on, "claude ") || !strings.HasSuffix(on, " max xl") {
				t.Errorf("the review on claude runs on %q", on)
			}
		}
	}
	brief := c.brief(drones["other"])
	if !strings.Contains(brief, "## Your review\n\nYou review the work of "+top.Drone+" in "+c.work+", as your assignment says.") ||
		!strings.Contains(brief, "Look at the change to main.go.") || strings.Contains(brief, "## Reviews") {
		t.Errorf("the brief of a reviewer:\n%s", brief)
	}
	if code, why := c.refused(drones["other"], "/v1/review", api.ReviewRequest{Text: "More."}); code != http.StatusBadRequest ||
		why != "you review the work of "+top.Drone+": report what you find" {
		t.Errorf("a reviewer asks for a review: %d %s", code, why)
	}

	// A review under way is not asked for again.
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look again."}, &said)
	if len(c.reviews(top.Directive)) != 2 || !strings.Contains(said.Text, "The review other is under way, as the directive "+reviews[1].ID) {
		t.Errorf("borg review while the reviews are under way said %q", said.Text)
	}

	// The step goes on once each has reported.
	c.must(drones["other"], "POST", "/v1/report", api.ReportRequest{Text: "Nothing is wrong."}, nil)
	if _, why := c.refused(block, "/v1/act", push); !strings.Contains(why, ": claude:xl did not report") {
		t.Errorf("a push with one review reported: %s", why)
	}
	if r := c.directive(reviews[1].ID); r.Reviewed.IsZero() {
		t.Error("the review that reported is not marked")
	}
	c.must(drones["claude:xl"], "POST", "/v1/report", api.ReportRequest{Text: "One test is missing."}, nil)
	if _, why := c.refused(block, "/v1/act", push); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push with the reviews reported: %s", why)
	}

	// A plan accepted later needs reviews of its own, and a review asked
	// for before it does not count as under way.
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look at the fix."}, &said)
	advance(time.Minute)
	c.putUp(block, "Build A and B.")
	c.accept(c.plans()[0].ID)
	if _, why := c.refused(block, "/v1/act", push); !strings.Contains(why, ": other and claude:xl did not report since the Queen accepted the plan") {
		t.Errorf("a push after a new plan: %s", why)
	}
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look at A and B."}, &said)
	if n := len(c.reviews(top.Directive)); n != 6 || strings.Contains(said.Text, "under way") {
		t.Errorf("borg review after a new plan said %q, with %d reviews", said.Text, n)
	}
}

func TestAReviewIsAskedForFromBelowARequest(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	c.workflow("reviewed", "+++\nreviews = [\"codex:xl:xhigh\"]\n+++\nHave it reviewed.\n")
	top := c.new(api.NewRequest{Workflow: "reviewed"})
	// Requests go one deep, which holds no review back.
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Depth: 2}, nil)
	child, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Workspace: home.WorkspaceShared, Name: "build", Text: "Build it."})
	if code != http.StatusOK {
		t.Fatalf("the request answered %d %q", code, why)
	}
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "## Reviews") || strings.Contains(brief, "with `--review`") {
		t.Errorf("the brief of the request's drone:\n%s", brief)
	}

	// A review whose drone does not start is not under way.
	c.rex.fail(&c.rex.failStart, errors.New("rex is down"))
	if code, why := c.refused(child.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict || !strings.HasPrefix(why, "The review codex:xl:xhigh does not start: ") {
		t.Errorf("borg review with rex down: %d %s", code, why)
	}
	c.rex.fail(&c.rex.failStart, nil)

	var said api.Text
	c.must(child.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look."}, &said)
	reviews := c.reviews(top.Directive)
	if len(reviews) != 2 || reviews[1].Parent != child.Directive || reviews[1].State != home.StateOpen {
		t.Fatalf("borg review from below a request said %q, and made %+v", said.Text, reviews)
	}
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "- "+reviews[1].ID+", the review codex:xl:xhigh (") {
		t.Errorf("the brief does not list the review:\n%s", brief)
	}

	// One that was closed without a report is asked for again.
	c.must(child.RexBlock, "POST", "/v1/close", api.CloseRequest{Directive: reviews[1].ID}, nil)
	c.must(child.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look."}, &said)
	reviews = c.reviews(top.Directive)
	if len(reviews) != 3 {
		t.Fatalf("borg review after a close said %q", said.Text)
	}
	holder, err := c.srv.Store.Holder(reviews[2].ID)
	if err != nil {
		t.Fatal(err)
	}
	if brief := c.brief(holder.RexBlock); !strings.Contains(brief, "## Your review") || strings.Contains(brief, "with `--review`") || strings.Contains(brief, "## Reviews") {
		t.Errorf("the brief of the reviewer:\n%s", brief)
	}
	// The size and effort the workflow names go past the budget's, while a
	// body that answers the reviewer for an area is of neither.
	if on := c.runsOn(holder.Designation); on != "codex gpt-6.2-astra xhigh plus xl" {
		t.Errorf("the review runs on %q", on)
	}
	c.ask(holder.RexBlock, "alpha", "Where is the parser?")
	var answerer string
	eventually(t, "a body answers for alpha", func() bool {
		c.rex.mu.Lock()
		defer c.rex.mu.Unlock()
		last := c.rex.started[len(c.rex.started)-1].Label
		if last != holder.Designation {
			answerer = last
		}
		return answerer != ""
	})
	if on := c.runsOn(answerer); on != "codex gpt-6.2-sol high plus l" {
		t.Errorf("the body that answers the reviewer runs on %q", on)
	}
	for _, block := range []string{top.RexBlock, child.RexBlock} {
		if _, why := c.refused(block, "/v1/act", api.ActRequest{Action: "push"}); !strings.Contains(why, "waits for the reviews") {
			t.Errorf("a push from %s before the review: %s", block, why)
		}
	}
	c.must(holder.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Fine."}, nil)
	for _, block := range []string{top.RexBlock, child.RexBlock} {
		if _, why := c.refused(block, "/v1/act", api.ActRequest{Action: "push"}); strings.Contains(why, "waits for the reviews") {
			t.Errorf("a push from %s after the review: %s", block, why)
		}
	}

	// A workflow that cannot be read holds the steps back, and starts no
	// review.
	c.workflow("reviewed", "+++\nreviews = [\"gemini\"]\n+++\n")
	for path, req := range map[string]any{"/v1/act": api.ActRequest{Action: "push"}, "/v1/review": api.ReviewRequest{Text: "Look."}} {
		if code, why := c.refused(top.RexBlock, path, req); code != http.StatusConflict ||
			!strings.HasPrefix(why, "the workflow reviewed of "+top.Directive+" cannot be read, so the reviews it names are not known: ") {
			t.Errorf("%s under a broken workflow: %d %s", path, code, why)
		}
	}
}

func TestTheQueenIsAskedWhereNoOtherVendorIsLeftForAReview(t *testing.T) {
	c := newCube(t)
	c.subscriptions(threeSubscriptions)
	c.workflow("other", "+++\nreviews = [\"other\"]\n+++\n")
	top := c.new(api.NewRequest{Workflow: "other"})
	c.mark("plus", "exhausted", "")
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic") || !strings.Contains(why, "The Queen was asked, as item ") {
		t.Errorf("a review with only anthropic left: %d %s", code, why)
	}
	if items := c.items(); len(items) != 1 || !strings.Contains(items[0].Body, "a drone for the review other of the workflow") {
		t.Errorf("the Queen's inbox holds %+v", items)
	}

	// Where no subscription of another vendor has a model of the size,
	// nothing is waited for.
	c.subscriptions(`
[[subscription]]
name = "max"
harness = "claude"
config = "/accounts/max"
`)
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		!strings.Contains(why, "No subscription of another vendor has a model of the size l. Ask the Queen with `borg ask queen` to change the review other of the workflow other") || len(c.items()) != 1 {
		t.Errorf("a review with no other vendor at all: %d %s, with %d items", code, why, len(c.items()))
	}
}

func TestAWorkflowWithoutReviewsHoldsNothingForThem(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{})
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusBadRequest ||
		!strings.HasPrefix(why, "the workflow of "+top.Directive+" names no reviews") {
		t.Errorf("borg review without reviews: %d %s", code, why)
	}
	if _, why := c.refused(top.RexBlock, "/v1/act", api.ActRequest{Action: "push"}); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push without reviews: %s", why)
	}
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "## Reviews") || strings.Contains(brief, "borg review") {
		t.Errorf("the brief speaks of reviews:\n%s", brief)
	}
}

func TestARequestNamesAHarness(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Size: "xl", Bodies: 20}, nil)

	if r, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Harness: "codex"}); code != http.StatusOK || c.runsOn(r.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a request on codex answered %d %q", code, why)
	}
	if r, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Harness: "codex", Review: true}); code != http.StatusOK || c.runsOn(r.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a review on codex answered %d %q", code, why)
	}
	for req, want := range map[*api.RequestRequest]string{
		{Area: "alpha", Harness: "none-such"}:            "there is no harness \"none-such\"",
		{Area: "alpha", Harness: "claude", Review: true}: "claude runs anthropic's models, like the model you run on",
	} {
		if _, code, why := c.requestAt(top.RexBlock, *req); code == http.StatusOK || !strings.Contains(why, want) {
			t.Errorf("the request %+v answered %d %q", *req, code, why)
		}
	}
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"", "")
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed", Harness: "codex"}); code != http.StatusBadRequest ||
		why != "the drones of the area fixed run on claude: ask without --harness" {
		t.Errorf("a request on another harness than its area's answered %d %q", code, why)
	}
}
