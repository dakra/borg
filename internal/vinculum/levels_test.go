package vinculum

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// threeSubscriptions is a list with two vendors at the upper levels, and
// one at the lowest.
const threeSubscriptions = `
[[subscription]]
name = "max"
harness = "claude"
config = "/accounts/max"
models = { low = "haiku", medium = "sonnet", high = "opus" }

[[subscription]]
name = "plus"
harness = "codex"
models = { medium = "gpt-6-luna", high = "gpt-6-sol" }

[[subscription]]
name = "copilot"
harness = "pi"
vendor = "anthropic"
models = { high = "github-copilot/claude-opus" }
`

// subscriptions writes the cube's subscriptions.toml, as the Queen does.
func (c *cube) subscriptions(content string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "subscriptions.toml"), []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// startOf returns how the tab of a drone was started.
func (c *cube) startOf(designation string) rex.StartOptions {
	c.t.Helper()
	c.rex.mu.Lock()
	defer c.rex.mu.Unlock()
	for _, o := range c.rex.started {
		if o.Label == designation {
			return o
		}
	}
	c.t.Fatalf("no tab was started for %s", designation)
	return rex.StartOptions{}
}

// runsOn says what a drone was started on: its harness's program and model,
// as its start line names them, and its subscription and level.
func (c *cube) runsOn(designation string) string {
	c.t.Helper()
	o := c.startOf(designation)
	argv := o.Argv[slices.Index(o.Argv, "--")+1:]
	model := ""
	for i, arg := range argv {
		if (arg == "--model" || arg == "-m") && i+1 < len(argv) {
			model = argv[i+1]
		}
	}
	d, err := c.srv.Store.Drone(designation)
	if err != nil {
		c.t.Fatal(err)
	}
	if d.Model != model {
		c.t.Errorf("%s is recorded with the model %q and started with %q", designation, d.Model, model)
	}
	return strings.Join(strings.Fields(strings.Join([]string{argv[0], model, d.Subscription, d.Level}, " ")), " ")
}

// mark says that a subscription's quota ran out, or is back.
func (c *cube) mark(name, state, span string) string {
	c.t.Helper()
	var out api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{Name: name, State: state, For: span}, &out)
	return out.Text
}

func (c *cube) requestAt(block string, req api.RequestRequest) (api.Started, int, string) {
	c.t.Helper()
	if req.Workspace == "" {
		req.Workspace = "none"
	}
	if req.Text == "" {
		req.Text = "work"
	}
	var started api.Started
	code := c.call(block, "POST", "/v1/request", req, &started)
	if code == http.StatusOK {
		return started, code, ""
	}
	_, why := c.refused(block, "/v1/request", req)
	return started, code, why
}

func TestADroneIsPickedByItsLevel(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)

	// Without a level a directive gets the default one, and its drone
	// the first subscription's model for it, on that account.
	top := c.new(api.NewRequest{})
	if got := c.runsOn("drone-1"); got != "claude sonnet max medium" {
		t.Errorf("the drone runs on %q", got)
	}
	if o := c.startOf("drone-1"); o.Env["CLAUDE_CONFIG_DIR"] != "/accounts/max" {
		t.Errorf("the drone starts with the config directory %q", o.Env["CLAUDE_CONFIG_DIR"])
	}
	header := c.file("directives", top.Directive, "directive.md")
	if !strings.Contains(header, `level = "medium"`) || strings.Contains(header, "harness") || strings.Contains(header, "model") {
		t.Errorf("the directive's header is:\n%s", header)
	}
	brief := c.brief(top.RexBlock)
	for _, want := range []string{
		"Work is addressed to a level. From the weakest to the strongest, the levels are: low, medium, high. You run at the level medium.",
		"A request names the level its work needs, the cheapest that fits and at most medium: `borg request AREA --level LEVEL …`.",
		"- Review comes before work is called done. Before you report what you built, request a review of it from the area it belongs to, with `--review`: it goes to a model of another vendor than yours.",
		"`borg handover --level LEVEL TEXT`",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if d := l.Directives[0]; d.Level != "medium" || d.Drones[0].Level != "medium" || d.Drones[0].Subscription != "max" {
		t.Errorf("the listing shows %+v", d)
	}

	// A request names its level, up to what the budget allows.
	low, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "low"})
	if code != http.StatusOK || c.runsOn(low.Drone) != "claude haiku max low" {
		t.Fatalf("a request for the level low answered %d %q", code, why)
	}
	plain, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"})
	if got := c.runsOn(plain.Drone); got != "claude sonnet max medium" {
		t.Errorf("a request that names no level runs on %q", got)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "high"}); code != http.StatusConflict ||
		!strings.Contains(why, "the budget of "+top.Directive+" allows levels up to medium") || !strings.Contains(why, "`borg budget "+top.Directive+" --level high`") {
		t.Errorf("a request above the top drone's level answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "huge"}); code != http.StatusBadRequest || !strings.Contains(why, `"huge" is not one of the levels: low, medium, high`) {
		t.Errorf("a request for a level that does not exist answered %d %q", code, why)
	}
	// Under a directive below the default level, a request without a
	// level gets the highest the budget allows.
	cheap := c.new(api.NewRequest{Level: "low", Words: "cheap work"})
	if under, _, _ := c.requestAt(cheap.RexBlock, api.RequestRequest{Area: "beta"}); c.runsOn(under.Drone) != "claude haiku max low" {
		t.Errorf("a request under a directive at the level low runs on %q", c.runsOn(under.Drone))
	}
	if _, code, _ := c.requestAt(cheap.RexBlock, api.RequestRequest{Area: "beta", Level: "medium"}); code != http.StatusConflict {
		t.Errorf("a request above a directive at the level low answered %d", code)
	}

	// The Queen raises the ceiling.
	var text api.Text
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "high", Bodies: 20}, &text)
	if !strings.HasSuffix(text.Text, "20 drones at once, levels up to high") {
		t.Errorf("budget answered %q", text.Text)
	}
	if code := c.call("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "huge"}, nil); code != http.StatusBadRequest {
		t.Errorf("a budget with a level that does not exist answered %d", code)
	}
	high, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "high"})
	if code != http.StatusOK || c.runsOn(high.Drone) != "claude opus max high" {
		t.Errorf("a request for the level high answered %d %q", code, why)
	}
	if header := c.file("directives", high.Directive, "directive.md"); !strings.Contains(header, `level = "high"`) {
		t.Errorf("the requested directive's header is:\n%s", header)
	}

	// She names a level, or a harness and a model, for a directive of hers.
	strong := c.new(api.NewRequest{Level: "high", Words: "hard work"})
	if got := c.runsOn(strong.Drone); got != "claude opus max high" {
		t.Errorf("a directive at the level high runs on %q", got)
	}
	for what, req := range map[string]api.NewRequest{
		"a level that does not exist": {Level: "huge"},
		"a level and a harness":       {Level: "low", Harness: "claude"},
		"a level and a model":         {Level: "low", Model: "haiku"},
	} {
		req.Dir, req.Words = c.work, "x"
		if code := c.call("block:queen", "POST", "/v1/new", req, nil); code != http.StatusBadRequest {
			t.Errorf("a directive with %s answered %d", what, code)
		}
	}
	// A harness that is named spends the account of the cube's
	// subscription of that harness.
	named := c.new(api.NewRequest{Harness: "claude", Model: "haiku", Words: "named"})
	if got := c.runsOn(named.Drone); got != "claude haiku max" {
		t.Errorf("a directive whose harness is named runs on %q", got)
	}
	if o := c.startOf(named.Drone); o.Env["CLAUDE_CONFIG_DIR"] != "/accounts/max" {
		t.Errorf("it starts with the config directory %q", o.Env["CLAUDE_CONFIG_DIR"])
	}
	if brief := c.brief(named.RexBlock); !strings.Contains(brief, "You run on claude haiku, which was named outright.") || strings.Contains(brief, "borg handover --level") {
		t.Errorf("its brief says:\n%s", brief)
	}
	// One the list has no subscription of runs on the harness's own.
	own := c.new(api.NewRequest{Harness: "agy", Words: "another harness"})
	if got := c.runsOn(own.Drone); got != "agy" {
		t.Errorf("a directive on a harness without a subscription runs on %q", got)
	}
	// What it requests runs on the same, unless the request names a level.
	if same, _, _ := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(same.Drone) != "claude haiku max" {
		t.Errorf("a request under it runs on %q", c.runsOn(same.Drone))
	}
	if other, _, _ := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha", Level: "medium"}); c.runsOn(other.Drone) != "claude sonnet max medium" {
		t.Errorf("a request with a level under it runs on %q", c.runsOn(other.Drone))
	}

	// An area that names what its drones run on keeps to that.
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"\nmodel = \"opus\"", "")
	if fixed, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed"}); c.runsOn(fixed.Drone) != "claude opus max" {
		t.Errorf("a drone of an area that names its model runs on %q", c.runsOn(fixed.Drone))
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed", Level: "low"}); code != http.StatusBadRequest || !strings.Contains(why, "the area fixed names what its drones run on") {
		t.Errorf("a level for an area that names its model answered %d %q", code, why)
	}

	// A body that answers a question to an area runs at the asker's level.
	answer := c.ask(low.RexBlock, "beta", "What is known?")
	eventually(t, "a body is started for the question", func() bool {
		drones, _ := c.srv.Store.Drones(true)
		return slices.ContainsFunc(drones, func(d store.Drone) bool { return d.Question != 0 && d.RexBlock != "" })
	})
	drones, _ := c.srv.Store.Drones(true)
	body := drones[slices.IndexFunc(drones, func(d store.Drone) bool { return d.Question != 0 })]
	if got := c.runsOn(body.Designation); got != "claude haiku max low" {
		t.Errorf("the body that answers runs on %q", got)
	}
	c.must(body.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Little."}, nil)
	<-answer
}

func TestACubeWithoutSubscriptionsHasNoLevels(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	if got := c.runsOn(top.Drone); got != "claude" {
		t.Errorf("the drone runs on %q", got)
	}
	if header := c.file("directives", top.Directive, "directive.md"); !strings.Contains(header, `harness = "claude"`) || strings.Contains(header, "level") {
		t.Errorf("the directive's header is:\n%s", header)
	}
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "level") {
		t.Errorf("the brief speaks of levels:\n%s", brief)
	}
	if code := c.call("block:queen", "POST", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Level: "low"}, nil); code != http.StatusBadRequest {
		t.Errorf("a directive with a level answered %d", code)
	}
	for what, req := range map[string]api.RequestRequest{"a level": {Area: "alpha", Level: "low"}, "a review": {Area: "alpha", Review: true}} {
		if _, code, why := c.requestAt(top.RexBlock, req); code != http.StatusBadRequest || !strings.Contains(why, "this cube has no subscriptions.toml") {
			t.Errorf("a request with %s answered %d %q", what, code, why)
		}
	}
	for path, req := range map[string]any{
		"/v1/handover": api.HandoverRequest{Level: "high"},
	} {
		if code := c.call(top.RexBlock, "POST", path, req, nil); code != http.StatusBadRequest {
			t.Errorf("%s with a level answered %d", path, code)
		}
	}
	if code := c.call("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "high"}, nil); code != http.StatusBadRequest {
		t.Errorf("a budget with a level answered %d", code)
	}
	var subs api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
	if len(subs.List) != 0 {
		t.Errorf("the subscriptions are %+v", subs)
	}

	// A list that cannot be read stops every start: the account of each
	// body comes from it.
	c.subscriptions("[[subscription]]\nname = \"max\"\n")
	for what, req := range map[string]api.NewRequest{"a directive": {}, "a directive whose harness is named": {Harness: "claude"}} {
		req.Dir, req.Words = c.work, "x"
		if _, why := c.refused("block:queen", "/v1/new", req); !strings.Contains(why, "subscriptions.toml: the subscription max names no harness") {
			t.Errorf("with a list that cannot be read, %s answered %q", what, why)
		}
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"}); code != http.StatusConflict || !strings.Contains(why, "subscriptions.toml: ") {
		t.Errorf("a request answered %d %q", code, why)
	}
	var text api.Text
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive}, &text)
	if strings.Contains(text.Text, "levels") {
		t.Errorf("the budget is shown as %q", text.Text)
	}
	if code := c.call("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "low"}, nil); code != http.StatusConflict {
		t.Errorf("a budget with a level answered %d", code)
	}
}

func TestADirectiveAtALevelRunsOnNothingElse(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{Level: "low"})
	review, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Level: "low"})
	if review.Drone != "" {
		t.Fatalf("a review at a level only anthropic has started %s", review.Drone)
	}
	plain := c.new(api.NewRequest{Harness: "agy", Words: "named"})

	// With the list gone, a directive at a level gets no body on a model
	// of the harness's own choosing.
	if err := os.Remove(filepath.Join(c.dir, "subscriptions.toml")); err != nil {
		t.Fatal(err)
	}
	code, why := c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: top.Directive, Replace: true})
	if code != http.StatusConflict || !strings.Contains(why, top.Directive+" is at the level low, and this cube has no subscriptions.toml any more") || c.rex.isClosed(top.RexBlock) {
		t.Errorf("a hand over of a directive at a level answered %d %q", code, why)
	}
	if code, why := c.refused(top.RexBlock, "/v1/handover", api.HandoverRequest{}); code != http.StatusConflict || !strings.Contains(why, "No other model is used in its place") {
		t.Errorf("the drone's own hand over answered %d %q", code, why)
	}
	// One whose harness was named goes on.
	var fresh api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: plain.Directive, Replace: true}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "agy" {
		t.Errorf("the directive whose harness was named runs on %q", got)
	}
}

func TestAnExhaustedSubscriptionIsPassedOver(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	child, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"})

	said := c.mark("max", "exhausted", "")
	for _, want := range []string{
		"max is marked as exhausted. A new body comes from the next subscription that has a model at its level.",
		"  drone-1 runs on it, for " + top.Directive,
		"  " + child.Drone + " runs on it, for " + child.Directive,
		"`borg handover DIRECTIVE --replace` gives a directive a body from another subscription.",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the mark answered without %q:\n%s", want, said)
		}
	}
	var subs api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
	if !slices.Equal(subs.Levels, []string{"low", "medium", "high"}) || subs.Default != "medium" || len(subs.List) != 3 {
		t.Fatalf("the subscriptions are %+v", subs)
	}
	if max := subs.List[0]; max.Name != "max" || !max.Exhausted || !max.Until.IsZero() || max.Live != 2 || max.Vendor != "anthropic" || max.Models["low"] != "haiku" {
		t.Errorf("max is %+v", max)
	}
	if plus := subs.List[1]; plus.Exhausted || plus.Live != 0 || plus.Vendor != "openai" || plus.Problem != "" {
		t.Errorf("plus is %+v", plus)
	}

	// The next body at the level comes from another vendor.
	next, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"})
	if code != http.StatusOK || c.runsOn(next.Drone) != "codex gpt-6-luna plus medium" {
		t.Fatalf("with max exhausted, a request answered %d %q and runs on %q", code, why, c.runsOn(next.Drone))
	}
	if o := c.startOf(next.Drone); o.Env["CODEX_HOME"] != "" || !slices.Contains(o.Argv, "--dangerously-bypass-hook-trust") ||
		!slices.ContainsFunc(o.Argv, func(arg string) bool { return strings.HasPrefix(arg, `projects={"`+c.work+`"={trust_level="trusted"}`) }) {
		t.Errorf("the Codex drone starts as %q with CODEX_HOME=%q", o.Argv, o.Env["CODEX_HOME"])
	}
	// A directive whose drone ran on it gets its next body from there too.
	var fresh api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "codex gpt-6-luna plus medium" || !c.rex.isClosed(child.RexBlock) {
		t.Errorf("after the hand over the directive's drone runs on %q", got)
	}

	// Nothing else has a model at the lowest level. No other level is
	// used in its place: the Queen is told herself, and asked for a drone.
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Level: "low"}); code != http.StatusConflict ||
		why != "no body at the level low is left: max is exhausted" {
		t.Errorf("a new directive at a level with nothing left answered %d %q", code, why)
	}
	before := c.rex.tabs()
	_, code, why = c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Level: "low"})
	if code != http.StatusConflict || !strings.Contains(why, "no body at the level low is left: max is exhausted. Nothing else is used in its place. The Queen was asked, as item 1: her answer arrives as mail") {
		t.Fatalf("a request at a level with nothing left answered %d %q", code, why)
	}
	item := c.item(1)
	if item.Kind != "question" || item.Directive != top.Directive || item.Drone != "drone-1" || item.Title != "No body left at the level low" ||
		!strings.Contains(item.Body, "drone-1 asked for a drone of the area beta at the level low, and found no body at the level low is left: max is exhausted.") {
		t.Errorf("the item is %+v", item)
	}
	// Asking again adds no second item, and no directive was made.
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Level: "low"}); !strings.Contains(why, "as item 1") || len(c.items()) != 1 {
		t.Errorf("asking again answered %q, with %d items", why, len(c.items()))
	}
	if c.rex.tabs() != before {
		t.Error("a tab was started for a request that was refused")
	}
	directives, _ := c.srv.Home.Directives()
	if slices.ContainsFunc(directives, func(d home.Directive) bool { return d.Area == "beta" }) {
		t.Error("a directive was made for a request that was refused")
	}
	// Her answer reaches the drone, which asks again.
	if out, code := c.answer(1, "", "Max is back."); code != http.StatusOK {
		t.Fatalf("the answer was %d %q", code, out)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "the Queen answers item 1") || !strings.Contains(mail, "Max is back.") {
		t.Errorf("the drone was told:\n%s", mail)
	}
	if said := c.mark("max", "available", ""); said != "max is available again.\n" {
		t.Errorf("the mark answered %q", said)
	}
	if again, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Level: "low"}); code != http.StatusOK || c.runsOn(again.Drone) != "claude haiku max low" {
		t.Errorf("with max back, the request answered %d %q", code, why)
	}

	// When a mark is taken off, a drone that found no body is told to
	// ask again, and what it put in her inbox closes.
	c.mark("max", "exhausted", "")
	// A harness that is named has no other account to run on.
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Harness: "claude"}); code != http.StatusConflict ||
		why != "no body on claude is left: max is exhausted" {
		t.Errorf("a new directive on a harness with nothing left answered %d %q", code, why)
	}
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Level: "low"}); !strings.Contains(why, "as item 2") {
		t.Fatalf("a request at a level with nothing left answered %q", why)
	}
	if said := c.mark("max", "available", ""); said != "max is available again.\nTold to ask again for the body they did not get: drone-1.\n" {
		t.Errorf("the mark answered %q", said)
	}
	if item := c.item(2); item.Verdict != store.VerdictMoot || item.Answer != "max is available again" {
		t.Errorf("the item is %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The subscription max is available again. Ask again for what found no body.") {
		t.Errorf("the drone was told:\n%s", mail)
	}

	// A mark for a time ends by itself, and the drones are told then.
	if said := c.mark("max", "exhausted", "5h"); !strings.Contains(said, "max is marked as exhausted until "+c.srv.now().Add(5*time.Hour).Local().Format("2006-01-02 15:04")) {
		t.Errorf("the mark answered %q", said)
	}
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Level: "low"}); !strings.Contains(why, "max is exhausted until ") {
		t.Errorf("a new directive answered %q", why)
	}
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Level: "low"}); !strings.Contains(why, "as item 3") {
		t.Fatalf("a request at a level with nothing left answered %q", why)
	}
	c.srv.lapse()
	if item := c.item(3); !item.Closed.IsZero() {
		t.Errorf("before its time the mark was taken off: %+v", item)
	}
	advance(6 * time.Hour)
	c.srv.lapse()
	if item := c.item(3); item.Verdict != store.VerdictMoot {
		t.Errorf("the item is %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The subscription max is available again.") {
		t.Errorf("the drone was told:\n%s", mail)
	}
	if later := c.new(api.NewRequest{Level: "low", Words: "later"}); c.runsOn(later.Drone) != "claude haiku max low" {
		t.Errorf("six hours on, a directive at the level low runs on %q", c.runsOn(later.Drone))
	}

	for what, req := range map[string]api.SubscriptionRequest{
		"a state that is none":   {Name: "max", State: "broken"},
		"no state":               {Name: "max"},
		"a time that is none":    {Name: "max", State: "exhausted", For: "soon"},
		"a time that is past":    {Name: "max", State: "exhausted", For: "-1h"},
		"a state without a name": {State: "exhausted"},
	} {
		if code := c.call("block:queen", "POST", "/v1/subscription", req, nil); code != http.StatusBadRequest {
			t.Errorf("a mark with %s answered %d", what, code)
		}
	}
	if code := c.call("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{Name: "none", State: "exhausted"}, nil); code != http.StatusNotFound {
		t.Errorf("a mark on a subscription that is not listed answered %d", code)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/subscription", api.SubscriptionRequest{Name: "plus", State: "exhausted"}, nil); code != http.StatusForbidden {
		t.Errorf("a mark from a drone's terminal answered %d", code)
	}
	if said := c.mark("plus", "exhausted", "2d"); !strings.Contains(said, c.srv.now().Add(48*time.Hour).Local().Format("2006-01-02 15:04")) {
		t.Errorf("a mark for two days answered %q", said)
	}
}

func TestAReviewGoesToAnotherVendor(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "high", Bodies: 20}, nil)

	review, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Text: "Review the change."})
	if code != http.StatusOK || c.runsOn(review.Drone) != "codex gpt-6-luna plus medium" {
		t.Fatalf("a review answered %d %q and runs on %q", code, why, c.runsOn(review.Drone))
	}
	if header := c.file("directives", review.Directive, "directive.md"); !strings.Contains(header, `avoid = "anthropic"`) || !strings.Contains(header, `level = "medium"`) {
		t.Errorf("the review's header is:\n%s", header)
	}
	// The reviewer's own review goes back to the first vendor.
	if back, _, _ := c.requestAt(review.RexBlock, api.RequestRequest{Area: "beta", Review: true}); c.runsOn(back.Drone) != "claude sonnet max medium" {
		t.Errorf("a review asked by an openai drone runs on %q", c.runsOn(back.Drone))
	}
	// A subscription of the builder's vendor is passed over whatever its
	// harness is.
	if high, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Level: "high"}); c.runsOn(high.Drone) != "codex gpt-6-sol plus high" {
		t.Errorf("a review at the level high runs on %q", c.runsOn(high.Drone))
	}

	// With only the vendor in the way, the drone decides.
	c.mark("plus", "exhausted", "")
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Level: "high"}); !strings.Contains(why, "max is anthropic's; plus is exhausted; copilot is anthropic's") {
		t.Errorf("a review at the level high answered %q", why)
	}
	_, code, why = c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true})
	if code != http.StatusConflict || !strings.Contains(why, "no body of another vendor than anthropic at the level medium is left: max is anthropic's; plus is exhausted. "+
		"Where a review by anthropic's own model will do, ask again without --review") || len(c.items()) != 0 {
		t.Errorf("a review with no other vendor left answered %d %q, with %d items", code, why, len(c.items()))
	}
	// The fresh body of a review stays off the builder's vendor.
	if code, why := c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: review.Directive, Replace: true}); code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic") || c.rex.isClosed(review.RexBlock) {
		t.Errorf("handing a review over with no other vendor left answered %d %q", code, why)
	}
	// With nothing left at the level at all, the Queen is asked.
	c.mark("max", "exhausted", "")
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusConflict || !strings.Contains(why, "The Queen was asked, as item 1") {
		t.Errorf("a review with nothing left answered %d %q", code, why)
	}
	c.mark("max", "available", "")
	c.mark("plus", "available", "")

	// An area that names its harness cannot give another vendor's review.
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"", "")
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed", Review: true}); code != http.StatusConflict ||
		!strings.Contains(why, "the drones of the area fixed run on claude, which is anthropic's like the model you run on") {
		t.Errorf("a review by an area of the same vendor answered %d %q", code, why)
	}
	c.area("other", "description = \"Runs on another\"\nharness = \"codex\"", "")
	if other, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "other", Review: true}); code != http.StatusOK || c.runsOn(other.Drone) != "codex plus" {
		t.Errorf("a review by an area of another vendor answered %d %q", code, why)
	}
	// A drone whose vendor is not known has none to avoid.
	c.subscriptions(strings.Split(threeSubscriptions, "[[subscription]]\nname = \"copilot\"")[0])
	unknown := c.new(api.NewRequest{Harness: "pi", Words: "pi"})
	if _, code, why := c.requestAt(unknown.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusConflict || !strings.Contains(why, "who makes the model you run on is not known for pi") {
		t.Errorf("a review asked by a drone of an unknown vendor answered %d %q", code, why)
	}
}

func TestAStrongerBodyTakesTheWorkOver(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	child, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "low"})

	// A drone hands its work to a higher level, up to what the budget
	// allows.
	var fresh api.Started
	c.must(child.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Level: "medium", Text: "This needs a schema change I cannot plan."}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "claude sonnet max medium" || fresh.Drone != "alpha-3" {
		t.Errorf("the body that takes over is %s on %q", fresh.Drone, got)
	}
	if header := c.file("directives", child.Directive, "directive.md"); !strings.Contains(header, `level = "medium"`) {
		t.Errorf("the directive's header is:\n%s", header)
	}
	if record := c.file("directives", child.Directive, "record.md"); !strings.Contains(record, "This needs a schema change I cannot plan.") {
		t.Errorf("the record is:\n%s", record)
	}
	if old, _ := c.srv.Store.Drone(child.Drone); old.Activity != store.ActivityRetiring {
		t.Errorf("the drone that handed over is %s", old.Activity)
	}
	if code, why := c.refused(fresh.RexBlock, "/v1/handover", api.HandoverRequest{Level: "high"}); code != http.StatusConflict ||
		!strings.Contains(why, "the budget of "+top.Directive+" allows levels up to medium") {
		t.Errorf("a hand over above the budget answered %d %q", code, why)
	}
	if code, why := c.refused(top.RexBlock, "/v1/handover", api.HandoverRequest{Level: "high"}); code != http.StatusConflict || !strings.Contains(why, "allows levels up to medium") {
		t.Errorf("the top drone's hand over above its own level answered %d %q", code, why)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Level: "huge"}, nil); code != http.StatusBadRequest {
		t.Errorf("a hand over to a level that does not exist answered %d", code)
	}
	if drone, _ := c.srv.Store.Drone("drone-1"); drone.Activity == store.ActivityRetiring {
		t.Error("a drone whose hand over was refused retires")
	}

	// With the Queen's word the top drone goes up as well.
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "high"}, nil)
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Level: "high"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "claude opus max high" {
		t.Errorf("the top directive's next body runs on %q", got)
	}

	// With nothing left at the level the drone stays, and the Queen is
	// asked.
	c.mark("max", "exhausted", "")
	c.mark("plus", "exhausted", "")
	stays := c.rex.blockOf("alpha-3")
	code, why := c.refused(stays, "/v1/handover", api.HandoverRequest{Text: "My context is full."})
	if code != http.StatusConflict || !strings.Contains(why, "no body at the level medium is left: max is exhausted; plus is exhausted.") || !strings.Contains(why, "The Queen was asked, as item 1") {
		t.Errorf("a hand over with nothing left answered %d %q", code, why)
	}
	if drone, _ := c.srv.Store.Drone("alpha-3"); drone.Activity == store.ActivityRetiring {
		t.Error("a drone that could not hand over retires")
	}
	if item := c.item(1); item.Directive != child.Directive || !strings.Contains(item.Body, "alpha-3 asked for a body to hand over to") {
		t.Errorf("the item is %+v", item)
	}
	// The Queen is told herself, and the body that is there stays.
	if code, why := c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true}); code != http.StatusConflict ||
		!strings.Contains(why, "no body at the level medium is left") || c.rex.isClosed(stays) {
		t.Errorf("the Queen's hand over with nothing left answered %d %q", code, why)
	}
	// She gives a directive another level.
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true, Level: "high"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "pi github-copilot/claude-opus copilot high" || !c.rex.isClosed(stays) {
		t.Errorf("the body the Queen gave runs on %q", got)
	}
	if o := c.startOf(fresh.Drone); !slices.Contains(o.Argv, "--no-mcp") || !slices.Contains(o.Argv, filepath.Join(filepath.Dir(c.agy), "pi", "borg.ts")) {
		t.Errorf("the pi drone starts as %q", o.Argv)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(c.agy), "pi", "borg.ts")); err != nil {
		t.Errorf("pi's extension was not written: %v", err)
	}
	c.mark("max", "available", "")

	// A directive whose harness was named is picked by level from then on.
	named := c.new(api.NewRequest{Harness: "claude", Model: "haiku", Words: "named"})
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: named.Directive, Replace: true, Level: "low"}, &fresh)
	if header := c.file("directives", named.Directive, "directive.md"); c.runsOn(fresh.Drone) != "claude haiku max low" || strings.Contains(header, "harness") || !strings.Contains(header, `level = "low"`) {
		t.Errorf("after the Queen named a level, the header is:\n%s", header)
	}
	// Where a harness was named, by her or by an area, a level is hers to
	// give.
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"", "")
	fixed, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed"})
	again := c.new(api.NewRequest{Harness: "agy", Words: "named again"})
	for what, started := range map[string]api.Started{"an area that names its harness": fixed, "a directive whose harness she named": again} {
		code, why := c.refused(started.RexBlock, "/v1/handover", api.HandoverRequest{Level: "low"})
		if code != http.StatusConflict || !strings.Contains(why, "what the drones of "+started.Directive+" run on was named outright: a body at a level is the Queen's to give") {
			t.Errorf("a hand over to a level in %s answered %d %q", what, code, why)
		}
		if header := c.file("directives", started.Directive, "directive.md"); !strings.Contains(header, "harness") {
			t.Errorf("after it the header of %s is:\n%s", what, header)
		}
	}
}

func TestTheBudgetOfTheCubeNamesALevel(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	if err := os.WriteFile(filepath.Join(c.dir, "cube.toml"), []byte("name = \"test\"\n\n[budget]\nlevel = \"high\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	top := c.new(api.NewRequest{})
	if high, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "high"}); code != http.StatusOK || c.runsOn(high.Drone) != "claude opus max high" {
		t.Errorf("under a cube whose budget allows the level high, a request for it answered %d %q", code, why)
	}
	if plain, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(plain.Drone) != "claude sonnet max medium" {
		t.Errorf("a request without a level runs on %q", c.runsOn(plain.Drone))
	}
	// A directive's own budget goes before the cube's.
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Level: "low"}, nil)
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "medium"}); code != http.StatusConflict || !strings.Contains(why, "allows levels up to low") {
		t.Errorf("above the directive's own budget a request answered %d %q", code, why)
	}
}

func TestAWorktreeIsTrustedWithItsRepository(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.work = project(t)
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "worktree", "work")
	dir := c.directive(child.Directive).Dir
	if got := trusted(dir); !slices.Equal(got, []string{dir, c.work}) {
		t.Errorf("a worktree at %s is trusted as %q, and its repository is %s", dir, got, c.work)
	}
	sub := filepath.Join(c.work, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := trusted(sub); !slices.Equal(got, []string{sub, c.work}) {
		t.Errorf("a directory in a repository is trusted as %q", got)
	}
	if outside := t.TempDir(); !slices.Equal(trusted(outside), []string{outside}) {
		t.Errorf("a directory in no repository is trusted as %q", trusted(outside))
	}
}

func TestACodexDroneIsToldOfACompactByMail(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{Harness: "codex"})
	c.firstTurn(top.RexBlock)
	var res api.HookResponse
	c.must(top.RexBlock, "POST", "/v1/hook", api.HookRequest{Harness: "codex", Event: "compact", Input: []byte(`{"session_id":"s1","hook_event_name":"PostCompact"}`)}, &res)
	if res.Stdout != "" {
		t.Errorf("the hook after a compact printed %q", res.Stdout)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "You are drone-1, a drone of borg") || !strings.Contains(mail, "Your conversation was just compacted: run `borg brief` again") {
		t.Errorf("after a compact the drone was told:\n%s", mail)
	}
}

func TestACloneRunsOnWhatItsDroneRunsOn(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	c.firstTurn(top.RexBlock)
	child, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Level: "low"})
	c.prompt(child.RexBlock, FirstPrompt)
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	// The list changes while the drone works: its clone runs on what it
	// runs on, where its conversation is.
	c.mark("max", "exhausted", "")
	c.subscriptions(strings.Replace(threeSubscriptions, "/accounts/max", "/accounts/moved", 1))

	answer := c.ask(top.RexBlock, child.Drone, "How far are you?")
	eventually(t, "a clone is started", func() bool { return c.rex.blockOf("alpha-3") != "" })
	if got := c.runsOn("alpha-3"); got != "claude haiku max low" {
		t.Errorf("the clone runs on %q", got)
	}
	if o := c.startOf("alpha-3"); o.Env["CLAUDE_CONFIG_DIR"] != "/accounts/max" || !slices.Contains(o.Argv, "--fork-session") {
		t.Errorf("the clone starts as %q with the config directory %q", o.Argv, o.Env["CLAUDE_CONFIG_DIR"])
	}
	c.must(c.rex.blockOf("alpha-3"), "POST", "/v1/reply", api.ReplyRequest{Text: "Half way."}, nil)
	<-answer
}

func TestUsageBySubscriptionAndDirective(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	usage := func(directive string) api.Usage {
		t.Helper()
		var u api.Usage
		c.must("block:queen", "POST", "/v1/usage", api.UsageRequest{Directive: directive}, &u)
		for _, rows := range [][]api.Used{u.Subscriptions, u.Directives} {
			for i := range rows {
				rows[i].Hours = float64(int(rows[i].Hours*100+0.5)) / 100
			}
		}
		return u
	}
	if u := usage(""); len(u.Directives) != 0 || !slices.Equal(u.Subscriptions, []api.Used{{Name: "max"}, {Name: "plus"}, {Name: "copilot"}}) {
		t.Errorf("before anything ran, the usage is %+v", u)
	}

	first := c.new(api.NewRequest{Words: "first"})
	advance(time.Hour)
	child, _, _ := c.requestAt(first.RexBlock, api.RequestRequest{Area: "alpha", Level: "low"})
	c.mark("max", "exhausted", "")
	second := c.new(api.NewRequest{Words: "second"})
	named := c.new(api.NewRequest{Words: "named", Harness: "agy", Model: "gemini"})
	advance(30 * time.Minute)
	if _, code := c.close(first.RexBlock, child.Directive); code != http.StatusOK {
		t.Fatalf("close answered %d", code)
	}
	advance(30 * time.Minute)

	u := usage("")
	if want := []api.Used{
		{Name: "max", Started: 2, Live: 1, Hours: 2.5},
		{Name: "plus", Started: 1, Live: 1, Hours: 1},
		{Name: "copilot"},
		{Name: "agy gemini, named outright", Started: 1, Live: 1, Hours: 1},
	}; !slices.Equal(u.Subscriptions, want) {
		t.Errorf("by subscription the usage is\n%+v, want\n%+v", u.Subscriptions, want)
	}
	if want := []api.Used{
		{Name: first.Directive, Started: 2, Live: 1, Hours: 2.5},
		{Name: named.Directive, Started: 1, Live: 1, Hours: 1},
		{Name: second.Directive, Started: 1, Live: 1, Hours: 1},
	}; !slices.Equal(u.Directives, want) {
		t.Errorf("by directive the usage is\n%+v, want\n%+v", u.Directives, want)
	}
	// Under one directive, each directive below it is counted by itself.
	for _, name := range []string{first.Directive, child.Directive} {
		u := usage(name)
		if !slices.Equal(u.Subscriptions, []api.Used{{Name: "max", Started: 2, Live: 1, Hours: 2.5}}) ||
			!slices.Equal(u.Directives, []api.Used{{Name: first.Directive, Started: 1, Live: 1, Hours: 2}, {Name: child.Directive, Started: 1, Hours: 0.5}}) {
			t.Errorf("under %s the usage is %+v", name, u)
		}
	}
	if code := c.call("block:queen", "POST", "/v1/usage", api.UsageRequest{Directive: "none"}, nil); code != http.StatusNotFound {
		t.Errorf("the usage of a directive that does not exist answered %d", code)
	}
}

func TestASubscriptionThatCannotBeUsedIsPassedOver(t *testing.T) {
	c := newCube(t)
	c.subscriptions(`
[[subscription]]
name = "typo"
harness = "claud"
vendor = "anthropic"
models = { medium = "sonnet" }

[[subscription]]
name = "gemini"
harness = "agy"
config = "/accounts/gemini"
models = { medium = "gemini-4" }

[[subscription]]
name = "plus"
harness = "codex"
config = "~/accounts/plus"
models = { medium = "gpt-6-luna" }
`)
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	top := c.new(api.NewRequest{})
	if got := c.runsOn(top.Drone); got != "codex gpt-6-luna plus medium" {
		t.Errorf("the drone runs on %q", got)
	}
	if o := c.startOf(top.Drone); o.Env["CODEX_HOME"] != filepath.Join(userHome, "accounts", "plus") {
		t.Errorf("the drone starts with CODEX_HOME=%q", o.Env["CODEX_HOME"])
	}
	var subs api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
	if subs.List[0].Problem != `names the unknown harness "claud"` || subs.List[1].Problem != "names a config directory, and agy takes none" || subs.List[2].Problem != "" {
		t.Errorf("the subscriptions are %+v", subs.List)
	}
	c.mark("plus", "exhausted", "")
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x"}); why != `no body at the level medium is left: typo names the unknown harness "claud"; gemini names a config directory, and agy takes none; plus is exhausted` {
		t.Errorf("with nothing usable, a new directive answered %q", why)
	}
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Level: "high"}); why != "no body at the level high is on the list: no subscription names a model for that level" {
		t.Errorf("at a level no subscription serves, a new directive answered %q", why)
	}
}
