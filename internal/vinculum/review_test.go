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
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "## Reviews") || strings.Contains(brief, "Review comes before") {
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

	// A workflow that cannot be read, or that names a review by nobody,
	// holds the steps back, and starts no review.
	for content, want := range map[string]string{
		"+++\nreviews = [\"Gemini\"]\n+++\n": "the workflow reviewed of " + top.Directive + " cannot be read, so the reviews it names are not known: ",
		"+++\nreviews = [\"gemini\"]\n+++\n": "the workflow reviewed of " + top.Directive + ": the review gemini is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined. ",
	} {
		c.workflow("reviewed", content)
		for path, req := range map[string]any{"/v1/act": api.ActRequest{Action: "push"}, "/v1/review": api.ReviewRequest{Text: "Look."}} {
			if code, why := c.refused(top.RexBlock, path, req); code != http.StatusConflict || !strings.HasPrefix(why, want) {
				t.Errorf("%s under a broken workflow: %d %s", path, code, why)
			}
		}
	}
}

func TestTwoRequestsAtOnceEachHaveTheirOwnReviews(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	c.workflow("reviewed", "+++\nreviews = [\"codex\"]\n+++\nHave it reviewed.\n")
	top := c.new(api.NewRequest{Workflow: "reviewed"})
	for _, area := range []string{"alpha", "beta"} {
		child := c.request(top.RexBlock, area, home.WorkspaceShared, "build "+area)
		own := func() []home.Directive {
			return slices.DeleteFunc(c.reviews(top.Directive), func(d home.Directive) bool { return d.Parent != child.Directive })
		}
		var said api.Text
		c.must(child.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look at " + area + "."}, &said)
		if reviews := own(); len(reviews) != 1 || reviews[0].Asker != child.Drone || !strings.Contains(said.Text, "reviews as codex, in the directive "+reviews[0].ID+".") {
			t.Fatalf("borg review from the request for %s said %q, and made %+v", area, said.Text, reviews)
		}
		c.must(child.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look again."}, &said)
		if reviews := own(); len(reviews) != 1 || !strings.Contains(said.Text, "The review codex is under way, as the directive "+reviews[0].ID+".") {
			t.Errorf("borg review from the request for %s, with its review under way, said %q, with the reviews %+v", area, said.Text, reviews)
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
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	c.workflow("bare", "+++\nreviews = []\n+++\nBuild.\n")
	top := c.new(api.NewRequest{Workflow: "bare"})
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusBadRequest ||
		why != "the workflow of "+top.Directive+" names no reviews: for one of your own, ask an area with `borg request AREA --workspace none --review`, or with `--harness NAME`" {
		t.Errorf("borg review without reviews: %d %s", code, why)
	}
	if _, why := c.refused(top.RexBlock, "/v1/act", api.ActRequest{Action: "push"}); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push without reviews: %s", why)
	}
	// The brief says what a request can ask for, and asks for no review.
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "## Reviews") || strings.Contains(brief, "borg review") || strings.Contains(brief, "Review comes before") ||
		!strings.Contains(brief, "- A request with `--harness NAME` goes to a drone on that harness, and one with `--review` to a model of another vendor than yours.\n") {
		t.Errorf("the brief speaks of reviews:\n%s", brief)
	}
}

func TestAnOptionalReviewHoldsNothingBack(t *testing.T) {
	c := newCube(t)
	c.subscriptions(threeSubscriptions)
	c.workflow("mixed", "+++\nreviews = [\"claude:xl\", \"other?\"]\n+++\nBuild.\n")
	top := c.new(api.NewRequest{Workflow: "mixed"})
	block := top.RexBlock
	brief := c.brief(block)
	for _, want := range []string{
		"## Reviews\n\nThe workflow mixed has the work reviewed before it lasts, by a drone on claude of the size xl (claude:xl), and by default also by a drone of another vendor (other). ",
		"`--only NAME` asks for the review of that name alone",
		"Leave out a review it names by default only where the change is small, or in a later round, as when you only fixed what an earlier review found, and say in your report which you left out and why. ",
		"The vinculum refuses those steps until claude:xl has reported since " + top.Directive + " started. ",
		"    borg review [--only NAME]… TEXT\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}

	// The optional review is not waited for.
	push := api.ActRequest{Action: "push"}
	if _, why := c.refused(block, "/v1/act", push); !strings.Contains(why, ": claude:xl did not report since "+top.Directive+" started.") {
		t.Errorf("a push before the reviews: %s", why)
	}

	// --only asks for the reviews it names, with or without the mark of an
	// optional one, and for no other.
	if code, why := c.refused(block, "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"codex"}}); code != http.StatusBadRequest ||
		why != "the workflow mixed has you ask for no review codex: it has you ask for claude:xl, other" {
		t.Errorf("borg review --only codex: %d %s", code, why)
	}
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"other?"}}, nil)
	if reviews := c.reviews(top.Directive); len(reviews) != 1 || reviews[0].Review != "other" {
		t.Fatalf("borg review --only other? asked for %+v", reviews)
	}
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"claude?:xl"}}, nil)
	reviews := c.reviews(top.Directive)
	if len(reviews) != 2 || reviews[0].Review != "claude:xl" {
		t.Fatalf("borg review --only claude?:xl asked for %+v", reviews)
	}
	holder, err := c.srv.Store.Holder(reviews[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	c.must(holder.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Nothing is wrong."}, nil)
	if _, why := c.refused(block, "/v1/act", push); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push with the required review reported: %s", why)
	}
}

func TestAnOptionalReviewByAnotherVendorIsLeftOutWhereTheCubeHasOneVendor(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	// The built-in workflows name the optional review other.
	top := c.new(api.NewRequest{})
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "## Reviews") || strings.Contains(brief, "borg review") ||
		!strings.Contains(brief, "- A request with `--harness NAME` goes to a drone on that harness.\n") {
		t.Errorf("the brief of a drone in a cube of one vendor:\n%s", brief)
	}
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusBadRequest ||
		why != "the workflow auto names only reviews that you may leave out and that this cube cannot give you: leave them out. "+
			"For one of your own, ask an area with `borg request AREA --workspace none --harness NAME`" {
		t.Errorf("borg review in a cube of one vendor: %d %s", code, why)
	}

	// Another vendor is one other than the drone's own: a drone on a
	// harness of which the cube uses no subscription has the review.
	c.subscriptions(`
[[subscription]]
name = "max"
harness = "claude"
config = "/accounts/max"
`)
	if brief := c.brief(c.new(api.NewRequest{}).RexBlock); strings.Contains(brief, "## Reviews") {
		t.Errorf("the brief of a drone on claude in a cube of claude:\n%s", brief)
	}
	if brief := c.brief(c.new(api.NewRequest{Harness: "codex"}).RexBlock); !strings.Contains(brief, "## Reviews\n\nThe workflow auto has the work reviewed before it lasts, by default by a drone of another vendor (other). ") ||
		!strings.Contains(brief, "- A request with `--harness NAME` goes to a drone on that harness, and one with `--review` to a model of another vendor than yours.\n") {
		t.Errorf("the brief of a drone on codex in a cube of claude:\n%s", brief)
	}
}

func TestAnOptionalReviewThatCannotBeHadIsLeftOut(t *testing.T) {
	c := newCube(t)
	c.subscriptions(threeSubscriptions)
	c.workflow("maybe", "+++\nreviews = [\"other?\"]\n+++\n")
	top := c.new(api.NewRequest{Workflow: "maybe"})
	c.mark("plus", "exhausted", "")
	// The Queen is not asked for a body: the drone leaves the review out.
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		!strings.HasPrefix(why, "The review other does not start: no body of another vendor than anthropic") ||
		!strings.HasSuffix(why, ". The workflow lets you leave this review out: say in your report that it could not be had.") || len(c.items()) != 0 {
		t.Errorf("an optional review with only anthropic left: %d %s, with %d items", code, why, len(c.items()))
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

func TestAReviewRunsOnTheSubscriptionItNames(t *testing.T) {
	c := newCube(t)
	c.subscriptions(`
[[subscription]]
name = "claude2"
harness = "claude"
config = "/accounts/two"

[[subscription]]
name = "claude"
harness = "claude"
config = "/accounts/one"

[[subscription]]
name = "work"
harness = "claude"
config = "/accounts/work"
`)
	// The cube's reviews of a workflow take the place of the workflow's.
	c.workflow("split", "+++\nreviews = [\"codex\"]\n+++\nBuild.\n")
	c.uses("use = [\"claude2\", \"claude\"]\n[reviews]\nsplit = [\"claude\", \"claude2?:l\"]\n")
	top := c.new(api.NewRequest{Workflow: "split"})
	if on := c.runsOn(top.Drone); !strings.HasSuffix(on, " claude2 l") {
		t.Errorf("the drone runs on %q", on)
	}
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "The workflow split has the work reviewed before it lasts, by a drone on claude (claude), "+
		"and by default also by a drone on claude2 of the size l (claude2:l). ") {
		t.Errorf("the brief:\n%s", brief)
	}

	// A review on a subscription comes from that one alone: the Queen is
	// asked where it is exhausted, and an optional one is left out.
	c.mark("claude", "exhausted", "")
	var said api.Text
	c.must(top.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look."}, &said)
	if !strings.Contains(said.Text, "The review claude does not start: no body on the subscription claude at the size l is left: claude is exhausted. Nothing else is used in its place. The Queen was asked") ||
		strings.Contains(said.Text, "..") || len(c.items()) != 1 {
		t.Errorf("borg review with claude exhausted said %q, with %d items", said.Text, len(c.items()))
	}
	reviews := c.reviews(top.Directive)
	if len(reviews) != 1 || reviews[0].Review != "claude2:l" || reviews[0].Subscription != "claude2" {
		t.Fatalf("the reviews are %+v", reviews)
	}
	holder, err := c.srv.Store.Holder(reviews[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if on := c.runsOn(holder.Designation); !strings.HasSuffix(on, " claude2 l") {
		t.Errorf("the review on claude2 runs on %q", on)
	}
	// The Queen's item goes when that subscription is available again, and
	// not another.
	c.mark("claude2", "available", "")
	if items := c.items(); len(items) != 1 || items[0].Title != "No body left on the subscription claude at the size l" {
		t.Errorf("with claude2 available, the inbox holds %+v", items)
	}
	c.mark("claude", "available", "")
	if items := c.items(); len(items) != 0 {
		t.Errorf("with claude available, the inbox holds %+v", items)
	}
	c.must(top.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"claude"}}, nil)
	reviews = c.reviews(top.Directive)
	if holder, err = c.srv.Store.Holder(reviews[0].ID); err != nil || reviews[0].Review != "claude" {
		t.Fatalf("the reviews are %+v, %v", reviews, err)
	}
	if on := c.runsOn(holder.Designation); !strings.HasSuffix(on, " claude l") {
		t.Errorf("the review on claude runs on %q", on)
	}
	if text := c.mark("claude2", "exhausted", ""); !strings.Contains(text, "for "+reviews[1].ID+", a review that names it\n") ||
		!strings.Contains(text, "These drones stay where they are. `borg handover DIRECTIVE --replace` gives a directive a body from another subscription. "+
			"A review that names this subscription gets a body from no other.\n") {
		t.Errorf("marking claude2 as exhausted says:\n%s", text)
	}
	c.must(top.RexBlock, "POST", "/v1/close", api.CloseRequest{Directive: reviews[1].ID}, nil)
	items := len(c.items())
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"claude2:l"}}); code != http.StatusConflict ||
		!strings.HasSuffix(why, "claude2 is exhausted. The workflow lets you leave this review out: say in your report that it could not be had.") || len(c.items()) != items {
		t.Errorf("an optional review with claude2 exhausted: %d %s, with %d items", code, why, len(c.items()))
	}

	// A subscription that the cube does not use gives no review: an
	// optional one is left out, and the drone is told to ask the Queen
	// about one that is not.
	c.workflow("at-work", "+++\nreviews = [\"work:l\", \"work?:s\"]\n+++\nBuild.\n")
	other := c.new(api.NewRequest{Workflow: "at-work"})
	if brief := c.brief(other.RexBlock); !strings.Contains(brief, "The workflow at-work has the work reviewed before it lasts, by a drone on work of the size l (work:l). ") {
		t.Errorf("the brief:\n%s", brief)
	}
	if code, why := c.refused(other.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		why != "The review work:l does not start: this cube does not use the subscription work. Ask the Queen with `borg ask queen` to change the review work:l of the workflow at-work." {
		t.Errorf("a review on a subscription the cube does not use: %d %s", code, why)
	}

	// A review on a subscription that names no size runs on the model the
	// Queen named for the top directive, from that subscription.
	c.mark("claude2", "available", "")
	named := c.new(api.NewRequest{Workflow: "split", Harness: "claude", Model: "sonnet"})
	c.must(named.RexBlock, "POST", "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"claude"}}, nil)
	if holder, err = c.srv.Store.Holder(c.reviews(named.Directive)[0].ID); err != nil {
		t.Fatal(err)
	}
	if on := c.runsOn(holder.Designation); !strings.HasPrefix(on, "claude sonnet high claude") {
		t.Errorf("the review under a named model runs on %q", on)
	}

	// A subscription that has no model of the size gives no review: the
	// drone is told to ask the Queen to change it.
	c.subscriptions("[[subscription]]\nname = \"claude2\"\nharness = \"claude\"\nmodels = { xl = \"\" }\n\n[[subscription]]\nname = \"claude\"\nharness = \"claude\"\n")
	c.uses("use = [\"claude2\", \"claude\"]\n[reviews]\nsplit = [\"claude2:xl\"]\n")
	items = len(c.items())
	if code, why := c.refused(top.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		why != "The review claude2:xl does not start: no body on the subscription claude2 at the size xl is left: claude2 has no model of the size xl. "+
			"Ask the Queen with `borg ask queen` to change the review claude2:xl of the workflow split." || len(c.items()) != items {
		t.Errorf("a review on a subscription without the size: %d %s, with %d items", code, why, len(c.items()))
	}

	// A workflow whose review is by none of them starts no directive.
	c.workflow("typo", "+++\nreviews = [\"cluade\"]\n+++\nBuild.\n")
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Workflow: "typo", Words: "Build.", Dir: c.work}); code != http.StatusBadRequest ||
		why != "the workflow typo: the review cluade is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined" {
		t.Errorf("a workflow with a review by nobody: %d %s", code, why)
	}
}

func TestTheQueenNamesTheReviewsOfADirective(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	// Her reviews take the place of the workflow's, also of those the cube
	// names for it, and a dry run says what the drone of each would be
	// picked by.
	c.workflow("strict", "+++\nreviews = [\"codex\"]\n+++\nBuild.\n")
	c.uses("[reviews]\nstrict = [\"plus\"]\n")
	req := api.NewRequest{Dir: c.work, Workflow: "strict", Reviews: []string{"claude:xl", "other?"}, DryRun: true}
	var dry api.Started
	c.must("block:queen", "POST", "/v1/new", req, &dry)
	if want := []api.Review{
		{Name: "claude:xl", By: "claude", Size: "xl", Effort: "high"},
		{Name: "other", Optional: true, By: "other", Size: "l", Effort: "high"},
	}; !slices.Equal(dry.Reviews, want) {
		t.Errorf("a dry run answered the reviews %+v", dry.Reviews)
	}
	req.DryRun = false
	top := c.new(req)
	block, id := top.RexBlock, top.Directive
	if !slices.Equal(top.Reviews, dry.Reviews) || !slices.Equal(c.directive(id).Reviews, req.Reviews) {
		t.Errorf("the directive started with the reviews %+v, and its header names %q", top.Reviews, c.directive(id).Reviews)
	}
	brief := c.brief(block)
	for _, want := range []string{
		"## Reviews\n\nThe directive " + id + " has the work reviewed before it lasts, by a drone on claude of the size xl (claude:xl), and by default also by a drone of another vendor (other). ",
		"It asks for each review the directive names; ",
		"The vinculum refuses those steps until claude:xl has reported since " + id + " started. ",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	push := api.ActRequest{Action: "push"}
	if code, why := c.refused(block, "/v1/act", push); code != http.StatusConflict ||
		!strings.HasPrefix(why, "this step waits for the reviews that the directive "+id+" names: claude:xl did not report since "+id+" started.") {
		t.Errorf("a push before her reviews: %d %s", code, why)
	}
	if code, why := c.refused(block, "/v1/review", api.ReviewRequest{Text: "Look.", Only: []string{"codex"}}); code != http.StatusBadRequest ||
		why != "the directive "+id+" has you ask for no review codex: it has you ask for claude:xl, other" {
		t.Errorf("borg review --only codex: %d %s", code, why)
	}
	// An optional one of hers that cannot be had is left out.
	c.mark("plus", "exhausted", "")
	var said api.Text
	c.must(block, "POST", "/v1/review", api.ReviewRequest{Text: "Look."}, &said)
	if !strings.Contains(said.Text, "reviews as claude:xl") ||
		!strings.Contains(said.Text, ". The directive lets you leave this review out: say in your report that it could not be had.") {
		t.Errorf("borg review with only anthropic left said %q", said.Text)
	}
	c.mark("plus", "available", "")
	// The review is picked by what the dry run said.
	asked := c.reviews(id)[0]
	if asked.Review != "claude:xl" || asked.Size != dry.Reviews[0].Size || asked.Effort != dry.Reviews[0].Effort || asked.Model != dry.Reviews[0].Model {
		t.Errorf("the review %s is picked by %q %q %q, and the dry run said %+v", asked.Review, asked.Size, asked.Model, asked.Effort, dry.Reviews[0])
	}
	holder, err := c.srv.Store.Holder(asked.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.must(holder.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Nothing is wrong."}, nil)
	if _, why := c.refused(block, "/v1/act", push); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push with her required review reported: %s", why)
	}

	// A review that names no size runs on the model she named.
	var named api.Started
	c.must("block:queen", "POST", "/v1/new", api.NewRequest{Dir: c.work, Harness: "claude", Model: "sonnet", Reviews: []string{"claude"}, DryRun: true}, &named)
	if want := []api.Review{{Name: "claude", By: "claude", Model: "sonnet", Effort: "high"}}; !slices.Equal(named.Reviews, want) {
		t.Errorf("a dry run under a named model answered the reviews %+v", named.Reviews)
	}

	// One of hers that cannot be had is told to her: she has no way to
	// change it.
	never := c.new(api.NewRequest{Workflow: "strict", Reviews: []string{"other:s"}})
	if code, why := c.refused(never.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusConflict ||
		!strings.HasSuffix(why, "No subscription of another vendor has a model of the size s. Tell the Queen with `borg ask queen` that the review other:s of the directive "+never.Directive+" cannot be had.") {
		t.Errorf("a review of hers that no other vendor has the size for: %d %s", code, why)
	}

	// With none, nothing waits for a review, whatever the workflow names.
	bare := c.new(api.NewRequest{Workflow: "strict", Reviews: []string{"none"}})
	if len(bare.Reviews) != 0 || !slices.Equal(c.directive(bare.Directive).Reviews, []string{"none"}) {
		t.Errorf("a directive with no reviews started with %+v, and its header names %q", bare.Reviews, c.directive(bare.Directive).Reviews)
	}
	if brief := c.brief(bare.RexBlock); strings.Contains(brief, "## Reviews") || strings.Contains(brief, "borg review") {
		t.Errorf("the brief of a directive with no reviews speaks of them:\n%s", brief)
	}
	if _, why := c.refused(bare.RexBlock, "/v1/act", push); strings.Contains(why, "waits for the reviews") {
		t.Errorf("a push with no reviews: %s", why)
	}
	if code, why := c.refused(bare.RexBlock, "/v1/review", api.ReviewRequest{Text: "Look."}); code != http.StatusBadRequest ||
		why != "the directive "+bare.Directive+" names no reviews: for one of your own, ask an area with `borg request AREA --workspace none --review`, or with `--harness NAME`" {
		t.Errorf("borg review with no reviews: %d %s", code, why)
	}

	// What she names is checked before the directive starts.
	before, err := c.srv.Home.Directives()
	if err != nil {
		t.Fatal(err)
	}
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "work", Reviews: []string{"copilot?:l"}}); code != http.StatusBadRequest ||
		why != "the review copilot:l is by the subscription copilot, which has no model of the size l" {
		t.Errorf("a review of hers on a subscription without the size answered %d %q", code, why)
	}
	c.uses("use = [\"max\", \"plus\"]\n")
	for want, reviews := range map[string][]string{
		"the review nobody is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined": {"nobody"},
		`the review "other" is named twice`:                                              {"other", "other?"},
		"name the reviews, or none alone":                                                {"none", "other"},
		"the review copilot is by the subscription copilot, which the cube does not use": {"copilot"},
		`the review "other:huge" names "huge", which is neither a size, one of s, m, l, xl, nor an effort, one of low, medium, high, xhigh, max`: {"other:huge"},
	} {
		if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "work", Reviews: reviews}); code != http.StatusBadRequest || why != want {
			t.Errorf("the reviews %q answered %d %q", reviews, code, why)
		}
	}
	if after, err := c.srv.Home.Directives(); err != nil || len(after) != len(before) {
		t.Errorf("reviews that were refused left %d directives where %d were, %v", len(after), len(before), err)
	}
}
