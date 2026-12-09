package vinculum

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// threeSubscriptions is a list with two vendors at the upper sizes, and
// one at the smallest.
const threeSubscriptions = `
[[subscription]]
name = "max"
harness = "claude"
config = "/accounts/max"

[[subscription]]
name = "plus"
harness = "codex"
models = { s = "" }

[[subscription]]
name = "copilot"
harness = "pi"
vendor = "anthropic"
models = { s = "", m = "", l = "", xl = "github-copilot/claude-fable" }
`

// subscriptions writes the subscriptions.toml of borg's config directory,
// as the Queen does.
func (c *cube) subscriptions(content string) {
	c.t.Helper()
	if err := os.WriteFile(c.shared, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// uses writes what the cube's cube.toml says about what its drones run on.
func (c *cube) uses(content string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, home.CubeFile), []byte("name = \"test\"\n"+content), 0o644); err != nil {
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

// runsOn says what a drone was started on: its harness's program, its model
// and its effort, as its start line names them, and its subscription and
// size.
func (c *cube) runsOn(designation string) string {
	c.t.Helper()
	o := c.startOf(designation)
	argv := o.Argv[slices.Index(o.Argv, "--")+1:]
	model, effort := "", ""
	for i, arg := range argv[:len(argv)-1] {
		switch next := argv[i+1]; {
		case arg == "--model" || arg == "-m":
			model = next
		case arg == "--effort" || arg == "--thinking":
			effort = next
		case arg == "-c" && strings.HasPrefix(next, "model_reasoning_effort="):
			effort = strings.Trim(strings.TrimPrefix(next, "model_reasoning_effort="), `"`)
		}
	}
	d, err := c.srv.Store.Drone(designation)
	if err != nil {
		c.t.Fatal(err)
	}
	if d.Model != model || d.Effort != effort {
		c.t.Errorf("%s is recorded with the model %q at the effort %q, and started with %q at %q", designation, d.Model, d.Effort, model, effort)
	}
	return strings.Join(strings.Fields(strings.Join([]string{argv[0], model, effort, d.Subscription, d.Size}, " ")), " ")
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
	if req.Name == "" {
		req.Name = home.Slug(req.Text)
	}
	var started api.Started
	code := c.call(block, "POST", "/v1/request", req, &started)
	if code == http.StatusOK {
		return started, code, ""
	}
	_, why := c.refused(block, "/v1/request", req)
	return started, code, why
}

func TestADroneIsPickedByItsSize(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)

	// A directive that names neither gets the size and the effort of a
	// directive of the Queen's, and its drone the first subscription's
	// model of that size, on that account.
	top := c.new(api.NewRequest{})
	if got := c.runsOn("drone-1"); got != "claude opus high max l" {
		t.Errorf("the drone runs on %q", got)
	}
	if o := c.startOf("drone-1"); o.Env["CLAUDE_CONFIG_DIR"] != "/accounts/max" {
		t.Errorf("the drone starts with the config directory %q", o.Env["CLAUDE_CONFIG_DIR"])
	}
	header := c.file("directives", top.Directive, "directive.md")
	if !strings.Contains(header, `size = "l"`) || !strings.Contains(header, `effort = "high"`) || strings.Contains(header, "harness") || strings.Contains(header, "model") {
		t.Errorf("the directive's header is:\n%s", header)
	}
	brief := c.brief(top.RexBlock)
	for _, want := range []string{
		"Work is addressed to a size of model and an effort. From the smallest, the sizes are: s, m, l, xl. From the lowest, the efforts are: low, medium, high, xhigh, max. " +
			"You run on a model of the size l, at the effort high.",
		"A request names what its work needs, the cheapest that fits, and at most the size l and the effort high: `borg request AREA --size SIZE --effort EFFORT …`.",
		"A request that names neither runs at l and high.",
		"## Reviews\n\nThe workflow auto has the work reviewed before it lasts, by default by a drone of another vendor (other). ",
		"`borg handover --size SIZE TEXT`, or `--effort EFFORT`",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if d := l.Directives[0]; d.Size != "l" || d.Effort != "high" || d.Drones[0].Size != "l" || d.Drones[0].Effort != "high" || d.Drones[0].Subscription != "max" {
		t.Errorf("the listing shows %+v", d)
	}
	if l.Start != (api.Runs{Size: "l", Effort: "high", Harness: "claude", Model: "opus", Subscription: "max"}) {
		t.Errorf("the listing says a directive starts on %+v", l.Start)
	}

	// A request names its size and its effort, up to what the budget
	// allows.
	small, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "s", Effort: "low"})
	if code != http.StatusOK || c.runsOn(small.Drone) != "claude haiku low max s" {
		t.Fatalf("a request for the size s answered %d %q", code, why)
	}
	plain, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"})
	if got := c.runsOn(plain.Drone); got != "claude opus high max l" {
		t.Errorf("a request that names neither runs on %q", got)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "xl"}); code != http.StatusConflict ||
		!strings.Contains(why, "the budget of "+top.Directive+" allows sizes up to l") || !strings.Contains(why, "`borg budget "+top.Directive+" --size xl`") {
		t.Errorf("a request above the top drone's size answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Effort: "max"}); code != http.StatusConflict ||
		!strings.Contains(why, "the budget of "+top.Directive+" allows efforts up to high") || !strings.Contains(why, "`borg budget "+top.Directive+" --effort max`") {
		t.Errorf("a request above the top drone's effort answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "huge"}); code != http.StatusBadRequest || !strings.Contains(why, `"huge" is not a size: s, m, l, xl`) {
		t.Errorf("a request for a size that does not exist answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Effort: "huge"}); code != http.StatusBadRequest || !strings.Contains(why, `"huge" is not an effort: low, medium, high, xhigh, max`) {
		t.Errorf("a request for an effort that does not exist answered %d %q", code, why)
	}
	// Under a directive below what a request gets, a request that names
	// neither gets the highest the budget allows.
	cheap := c.new(api.NewRequest{Size: "s", Effort: "low", Words: "cheap work"})
	if under, _, _ := c.requestAt(cheap.RexBlock, api.RequestRequest{Area: "beta"}); c.runsOn(under.Drone) != "claude haiku low max s" {
		t.Errorf("a request under a directive at the size s runs on %q", c.runsOn(under.Drone))
	}
	for what, req := range map[string]api.RequestRequest{"size": {Area: "beta", Size: "m"}, "effort": {Area: "beta", Effort: "medium"}} {
		if _, code, _ := c.requestAt(cheap.RexBlock, req); code != http.StatusConflict {
			t.Errorf("a request above the %s of a small directive answered %d", what, code)
		}
	}

	// The Queen raises the ceiling.
	var text api.Text
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Size: "xl", Effort: "xhigh", Bodies: 30}, &text)
	if !strings.HasSuffix(text.Text, "30 drones at once, sizes up to xl, efforts up to xhigh") {
		t.Errorf("budget answered %q", text.Text)
	}
	for what, req := range map[string]api.BudgetRequest{"a size": {Size: "huge"}, "an effort": {Effort: "huge"}} {
		req.Directive = top.Directive
		if code := c.call("block:queen", "POST", "/v1/budget", req, nil); code != http.StatusBadRequest {
			t.Errorf("a budget with %s that does not exist answered %d", what, code)
		}
	}
	big, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "xl", Effort: "xhigh"})
	if code != http.StatusOK || c.runsOn(big.Drone) != "claude fable xhigh max xl" {
		t.Errorf("a request for the size xl answered %d %q", code, why)
	}
	if header := c.file("directives", big.Directive, "directive.md"); !strings.Contains(header, `size = "xl"`) || !strings.Contains(header, `effort = "xhigh"`) {
		t.Errorf("the requested directive's header is:\n%s", header)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Effort: "max"}); code != http.StatusConflict || !strings.Contains(why, "allows efforts up to xhigh") {
		t.Errorf("a request above the raised budget answered %d %q", code, why)
	}

	// She names a size and an effort, or a model, for a directive of hers.
	strong := c.new(api.NewRequest{Size: "xl", Effort: "xhigh", Words: "hard work"})
	if got := c.runsOn(strong.Drone); got != "claude fable xhigh max xl" {
		t.Errorf("a directive at the size xl runs on %q", got)
	}
	for what, req := range map[string]api.NewRequest{
		"a size that does not exist":    {Size: "huge"},
		"an effort that does not exist": {Effort: "huge"},
		"a size and a model":            {Size: "s", Model: "haiku"},
		"a harness that does not exist": {Harness: "claud"},
	} {
		req.Dir, req.Words = c.work, "x"
		if code := c.call("block:queen", "POST", "/v1/new", req, nil); code != http.StatusBadRequest {
			t.Errorf("a directive with %s answered %d", what, code)
		}
	}
	// A harness that is named is the one a model of the size is picked on,
	// and what is requested under the directive runs on it too.
	codex := c.new(api.NewRequest{Harness: "codex", Words: "on codex"})
	if got := c.runsOn(codex.Drone); got != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a directive on a named harness runs on %q", got)
	}
	if header := c.file("directives", codex.Directive, "directive.md"); !strings.Contains(header, `harness = "codex"`) || !strings.Contains(header, `size = "l"`) || strings.Contains(header, "model") {
		t.Errorf("its header is:\n%s", header)
	}
	under, _, _ := c.requestAt(codex.RexBlock, api.RequestRequest{Area: "alpha"})
	if got := c.runsOn(under.Drone); got != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a request under it runs on %q", got)
	}
	if below, _, _ := c.requestAt(under.RexBlock, api.RequestRequest{Area: "beta", Size: "m"}); c.runsOn(below.Drone) != "codex gpt-6.1-terra high plus m" {
		t.Errorf("a request under that one runs on %q", c.runsOn(below.Drone))
	}
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Harness: "codex", Size: "s"}); code != http.StatusConflict ||
		why != "no body on codex at the size s is on the list: no subscription names a model of that size" {
		t.Errorf("a directive on a harness that has no model of the size answered %d %q", code, why)
	}
	// One the list has no subscription of runs on its own account, on the
	// model that is known for the size.
	own := c.new(api.NewRequest{Harness: "agy", Words: "another harness"})
	if got := c.runsOn(own.Drone); got != "agy gemini-4-neon high l" {
		t.Errorf("a directive on a harness without a subscription runs on %q", got)
	}
	// A harness that refuses an effort its model lacks runs at the highest
	// the model has, and the drone is recorded at that.
	lowered := c.new(api.NewRequest{Harness: "agy", Size: "xl", Effort: "max", Words: "all of it"})
	if got := c.runsOn(lowered.Drone); got != "agy gemini-4-carbon high xl" {
		t.Errorf("a directive on agy at the effort max runs on %q", got)
	}
	if header := c.file("directives", lowered.Directive, "directive.md"); !strings.Contains(header, `effort = "max"`) {
		t.Errorf("its header is:\n%s", header)
	}
	// A model that is named runs on the first subscription's harness, and
	// spends that subscription's account.
	named := c.new(api.NewRequest{Model: "haiku", Words: "named"})
	if got := c.runsOn(named.Drone); got != "claude haiku high max" {
		t.Errorf("a directive whose model is named runs on %q", got)
	}
	if o := c.startOf(named.Drone); o.Env["CLAUDE_CONFIG_DIR"] != "/accounts/max" {
		t.Errorf("it starts with the config directory %q", o.Env["CLAUDE_CONFIG_DIR"])
	}
	if header := c.file("directives", named.Directive, "directive.md"); strings.Contains(header, "harness") || !strings.Contains(header, `model = "haiku"`) || strings.Contains(header, "size") {
		t.Errorf("its header is:\n%s", header)
	}
	if brief := c.brief(named.RexBlock); !strings.Contains(brief, "You run on claude haiku, which was named outright, at the effort high.") ||
		!strings.Contains(brief, "A request that names no size runs on haiku, which the Queen named, and one that names no effort at high.") ||
		strings.Contains(brief, "borg handover --size") || !strings.Contains(brief, "`borg handover --effort EFFORT TEXT`") {
		t.Errorf("its brief says:\n%s", brief)
	}
	// What it requests runs on the same, unless the request names a size.
	if same, _, _ := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha", Effort: "low"}); c.runsOn(same.Drone) != "claude haiku low max" {
		t.Errorf("a request under it runs on %q", c.runsOn(same.Drone))
	}
	if other, _, _ := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha", Size: "m"}); c.runsOn(other.Drone) != "claude sonnet high max m" {
		t.Errorf("a request with a size under it runs on %q", c.runsOn(other.Drone))
	}
	// It is held to no harness: with the first subscription out, a request
	// with a size under it comes from the next one. A directive whose
	// harness was named with its model is held to that harness.
	held := c.new(api.NewRequest{Harness: "claude", Model: "haiku", Words: "held"})
	c.mark("max", "exhausted", "")
	if next, _, _ := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha", Size: "m"}); c.runsOn(next.Drone) != "codex gpt-6.1-terra high plus m" {
		t.Errorf("with the first subscription out, a request with a size under it runs on %q", c.runsOn(next.Drone))
	}
	if _, code, why := c.requestAt(held.RexBlock, api.RequestRequest{Area: "alpha", Size: "m"}); code != http.StatusConflict || !strings.Contains(why, "no body on claude at the size m is left: max is exhausted") {
		t.Errorf("under a directive that is held to a harness, the request answered %d %q", code, why)
	}
	c.mark("max", "available", "")

	// An area that names the model its drones run on keeps to that.
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"\nmodel = \"opus\"", "")
	if fixed, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed"}); c.runsOn(fixed.Drone) != "claude opus high max" {
		t.Errorf("a drone of an area that names its model runs on %q", c.runsOn(fixed.Drone))
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed", Size: "s"}); code != http.StatusBadRequest || !strings.Contains(why, "the area fixed names the model its drones run on") {
		t.Errorf("a size for an area that names its model answered %d %q", code, why)
	}
	// One that names its harness alone gets a model of the size on it.
	c.area("gpt", "description = \"Runs on Codex\"\nharness = \"codex\"", "")
	if gpt, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "gpt", Size: "m"}); c.runsOn(gpt.Drone) != "codex gpt-6.1-terra high plus m" {
		t.Errorf("a drone of an area that names its harness runs on %q", c.runsOn(gpt.Drone))
	}
	if hers := c.new(api.NewRequest{Area: "gpt", Dir: c.work, Words: "hers"}); c.runsOn(hers.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a directive of hers in that area runs on %q", c.runsOn(hers.Drone))
	}

	// A body that answers a question to an area runs at the asker's size
	// and effort.
	answer := c.ask(small.RexBlock, "beta", "What is known?")
	eventually(t, "a body is started for the question", func() bool {
		drones, _ := c.srv.Store.Drones(true)
		return slices.ContainsFunc(drones, func(d store.Drone) bool { return d.Question != 0 && d.RexBlock != "" })
	})
	drones, _ := c.srv.Store.Drones(true)
	body := drones[slices.IndexFunc(drones, func(d store.Drone) bool { return d.Question != 0 })]
	if got := c.runsOn(body.Designation); got != "claude haiku low max s" {
		t.Errorf("the body that answers runs on %q", got)
	}
	c.must(body.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Little."}, nil)
	<-answer
}

func TestWithoutAFileDronesRunOnWhatIsBuiltIn(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	if got := c.runsOn(top.Drone); got != "claude opus high claude l" {
		t.Errorf("the drone runs on %q", got)
	}
	if o := c.startOf(top.Drone); o.Env["CLAUDE_CONFIG_DIR"] != "" {
		t.Errorf("the drone starts with the config directory %q", o.Env["CLAUDE_CONFIG_DIR"])
	}
	if header := c.file("directives", top.Directive, "directive.md"); !strings.Contains(header, `size = "l"`) || !strings.Contains(header, `effort = "high"`) || strings.Contains(header, "harness") {
		t.Errorf("the directive's header is:\n%s", header)
	}
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "You run on a model of the size l, at the effort high.") ||
		!strings.Contains(brief, "- A request with `--harness NAME` goes to a drone on that harness.\n") {
		t.Errorf("the brief says:\n%s", brief)
	}
	if small, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "s", Effort: "low"}); c.runsOn(small.Drone) != "claude haiku low claude s" {
		t.Errorf("a request for the size s runs on %q", c.runsOn(small.Drone))
	}
	// One vendor gives no review by another.
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic at the size l is left: claude is anthropic's. Where a review by anthropic's own model will do, ask again without --review") {
		t.Errorf("a review answered %d %q", code, why)
	}
	var subs api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
	if !slices.Equal(subs.Sizes, home.Sizes) || !slices.Equal(subs.Efforts, harness.Efforts) || subs.Directive != (api.At{Size: "l", Effort: "high"}) || subs.Request != subs.Directive {
		t.Errorf("the subscriptions are %+v", subs)
	}
	if len(subs.List) != 1 || subs.List[0].Name != "claude" || subs.List[0].Models["xl"] != "fable" || subs.List[0].Live != 2 {
		t.Errorf("the list is %+v", subs.List)
	}
	var text api.Text
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive}, &text)
	if !strings.HasSuffix(text.Text, "sizes up to l, efforts up to high") {
		t.Errorf("the budget is shown as %q", text.Text)
	}
	// A harness whose models are of several vendors has none of a size
	// without a subscription that names its vendor.
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Harness: "pi"}); code != http.StatusConflict ||
		!strings.HasPrefix(why, "no body on pi at the size l is on the list") {
		t.Errorf("a directive on a harness for which no models are known answered %d %q", code, why)
	}

	// The file in borg's config directory says what the cube's leaves
	// open: the orchestrator the Queen talks to is the strongest, and what
	// it asks for is cheaper.
	c.subscriptions("size = \"xl\"\neffort = \"xhigh\"\nuse = [\"plus\"]\n[request]\neffort = \"medium\"\n" +
		"[[subscription]]\nname = \"plus\"\nharness = \"codex\"\n[[subscription]]\nname = \"max\"\nharness = \"claude\"\n")
	queens := c.new(api.NewRequest{Words: "orchestrate"})
	if got := c.runsOn(queens.Drone); got != "codex gpt-6.2-astra xhigh plus xl" {
		t.Errorf("with a shared file a directive of hers runs on %q", got)
	}
	if asked, _, _ := c.requestAt(queens.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(asked.Drone) != "codex gpt-6.2-sol medium plus l" {
		t.Errorf("what its drone asks for runs on %q", c.runsOn(asked.Drone))
	}
	if brief := c.brief(queens.RexBlock); !strings.Contains(brief, "at most the size xl and the effort xhigh") || !strings.Contains(brief, "A request that names neither runs at l and medium.") {
		t.Errorf("its brief says:\n%s", brief)
	}
	// The ceiling of a request is the top drone's own.
	if same, code, why := c.requestAt(queens.RexBlock, api.RequestRequest{Area: "alpha", Size: "xl", Effort: "xhigh"}); code != http.StatusOK || c.runsOn(same.Drone) != "codex gpt-6.2-astra xhigh plus xl" {
		t.Errorf("a request at the top drone's own size answered %d %q", code, why)
	}
	if _, code, _ := c.requestAt(queens.RexBlock, api.RequestRequest{Area: "alpha", Effort: "max"}); code != http.StatusConflict {
		t.Errorf("a request above the top drone's effort answered %d", code)
	}
	// The cube's own file goes first, setting by setting, and its use as
	// a whole.
	c.uses("effort = \"low\"\nuse = [\"max\"]\n[request]\nsize = \"s\"\n")
	own := c.new(api.NewRequest{Words: "own"})
	if got := c.runsOn(own.Drone); got != "claude fable low max xl" {
		t.Errorf("with a file of its own a directive runs on %q", got)
	}
	// What a request gets that names no effort is no more than the ceiling.
	if asked, _, _ := c.requestAt(own.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(asked.Drone) != "claude haiku low max s" {
		t.Errorf("what its drone asks for runs on %q", c.runsOn(asked.Drone))
	}

	// A list that cannot be read stops every start: the account of each
	// body comes from it.
	c.subscriptions("[[subscription]]\nname = \"max\"\n")
	for what, req := range map[string]api.NewRequest{"a directive": {}, "a directive whose harness is named": {Harness: "claude"}, "a directive whose model is named": {Model: "opus"}} {
		req.Dir, req.Words = c.work, "x"
		if _, why := c.refused("block:queen", "/v1/new", req); !strings.Contains(why, c.shared+": the subscription max names no harness") {
			t.Errorf("with a list that cannot be read, %s answered %q", what, why)
		}
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"}); code != http.StatusConflict || !strings.Contains(why, "subscriptions.toml: ") {
		t.Errorf("a request answered %d %q", code, why)
	}
	if code := c.call("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, nil); code != http.StatusConflict {
		t.Errorf("the subscriptions answered %d", code)
	}
}

func TestADirectiveAtASizeRunsOnNothingElse(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{Size: "s"})
	review, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Size: "s"})
	if review.Drone != "" || code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic at the size s is left: max is anthropic's. Where a review by anthropic's own model will do, ask again without --review") {
		t.Fatalf("a review at a size only anthropic has answered %d %q and started %q", code, why, review.Drone)
	}

	// With a list that has no model of its size, a directive gets no body
	// of another one.
	c.subscriptions("[[subscription]]\nname = \"plus\"\nharness = \"codex\"\nmodels = { s = \"\" }\n")
	code, why = c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: top.Directive, Replace: true})
	if code != http.StatusConflict || why != "no body at the size s is on the list: no subscription names a model of that size" || c.rex.isClosed(top.RexBlock) {
		t.Errorf("a hand over of a directive at a size nothing has answered %d %q", code, why)
	}
	if code, why := c.refused(top.RexBlock, "/v1/handover", api.HandoverRequest{}); code != http.StatusConflict || !strings.Contains(why, "Nothing else is used in its place") {
		t.Errorf("the drone's own hand over answered %d %q", code, why)
	}
	// She gives it another size.
	var fresh api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: top.Directive, Replace: true, Size: "m"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "codex gpt-6.1-terra high plus m" {
		t.Errorf("at the size she gave, the directive runs on %q", got)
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
		"max is marked as exhausted. A new body comes from the next subscription that has a model of its size.",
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
	if len(subs.List) != 3 {
		t.Fatalf("the subscriptions are %+v", subs)
	}
	if max := subs.List[0]; max.Name != "max" || !max.Exhausted || !max.Until.IsZero() || max.Live != 2 || max.Vendor != "anthropic" || max.Models["s"] != "haiku" {
		t.Errorf("max is %+v", max)
	}
	if plus := subs.List[1]; plus.Exhausted || plus.Live != 0 || plus.Vendor != "openai" || plus.Problem != "" || plus.Models["s"] != "" || plus.Models["l"] != "gpt-6.2-sol" {
		t.Errorf("plus is %+v", plus)
	}

	// The next body of the size comes from another vendor.
	next, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"})
	if code != http.StatusOK || c.runsOn(next.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Fatalf("with max exhausted, a request answered %d %q and runs on %q", code, why, c.runsOn(next.Drone))
	}
	if o := c.startOf(next.Drone); o.Env["CODEX_HOME"] != "" || !slices.Contains(o.Argv, "--dangerously-bypass-hook-trust") ||
		!slices.ContainsFunc(o.Argv, func(arg string) bool { return strings.HasPrefix(arg, `projects={"`+c.work+`"={trust_level="trusted"}`) }) {
		t.Errorf("the Codex drone starts as %q with CODEX_HOME=%q", o.Argv, o.Env["CODEX_HOME"])
	}
	// A directive whose drone ran on it gets its next body from there too.
	var fresh api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "codex gpt-6.2-sol high plus l" || !c.rex.isClosed(child.RexBlock) {
		t.Errorf("after the hand over the directive's drone runs on %q", got)
	}

	// Nothing else has a model of the smallest size. No other size is
	// used in its place: the Queen is told herself, and asked for a drone.
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Size: "s"}); code != http.StatusConflict ||
		why != "no body at the size s is left: max is exhausted" {
		t.Errorf("a new directive at a size with nothing left answered %d %q", code, why)
	}
	before := c.rex.tabs()
	_, code, why = c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Size: "s"})
	if code != http.StatusConflict || !strings.Contains(why, "no body at the size s is left: max is exhausted. Nothing else is used in its place. The Queen was asked, as item 1: her answer arrives as mail") {
		t.Fatalf("a request at a size with nothing left answered %d %q", code, why)
	}
	item := c.item(1)
	if item.Kind != "question" || item.Directive != top.Directive || item.Drone != "drone-1" || item.Title != "No body left at the size s" ||
		!strings.Contains(item.Body, "drone-1 asked for a drone of the area beta at the size s, and found no body at the size s is left: max is exhausted.") {
		t.Errorf("the item is %+v", item)
	}
	// Asking again adds no second item, and no directive was made.
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Size: "s"}); !strings.Contains(why, "as item 1") || len(c.items()) != 1 {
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
	if again, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Size: "s"}); code != http.StatusOK || c.runsOn(again.Drone) != "claude haiku high max s" {
		t.Errorf("with max back, the request answered %d %q", code, why)
	}

	// When a mark is taken off, a drone that found no body is told to
	// ask again, and what it put in her inbox closes.
	c.mark("max", "exhausted", "")
	// A harness that is named has no other account to run on.
	for why, req := range map[string]api.NewRequest{
		"no body on claude at the size l is left: max is exhausted": {Harness: "claude"},
		"no body on claude is left: max is exhausted":               {Harness: "claude", Model: "haiku"},
	} {
		req.Dir, req.Words = c.work, "x"
		if code, got := c.refused("block:queen", "/v1/new", req); code != http.StatusConflict || got != why {
			t.Errorf("a new directive on a harness with nothing left answered %d %q", code, got)
		}
	}
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Size: "s"}); !strings.Contains(why, "as item 2") {
		t.Fatalf("a request at a size with nothing left answered %q", why)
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
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Size: "s"}); !strings.Contains(why, "max is exhausted until ") {
		t.Errorf("a new directive answered %q", why)
	}
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "beta", Size: "s"}); !strings.Contains(why, "as item 3") {
		t.Fatalf("a request at a size with nothing left answered %q", why)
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
	if later := c.new(api.NewRequest{Size: "s", Words: "later"}); c.runsOn(later.Drone) != "claude haiku high max s" {
		t.Errorf("six hours on, a directive at the size s runs on %q", c.runsOn(later.Drone))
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

func TestACubeRunsOnTheSubscriptionsItUses(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	// The Queen defines her accounts once. A cube that names none uses
	// all but work.
	c.subscriptions(`use = ["max", "spare", "plus"]
[[subscription]]
name = "max"
harness = "claude"
[[subscription]]
name = "spare"
harness = "claude"
config = "/accounts/spare"
[[subscription]]
name = "work"
harness = "claude"
config = "/accounts/work"
[[subscription]]
name = "plus"
harness = "codex"
[[subscription]]
name = "copilot"
harness = "pi"
vendor = "openai"
`)
	listed := func() string {
		t.Helper()
		var subs api.Subscriptions
		c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
		var names []string
		for _, sub := range subs.List {
			names = append(names, sub.Name)
		}
		return strings.Join(names, " ")
	}
	if got := listed(); got != "max spare plus" {
		t.Errorf("the cube's subscriptions are %q", got)
	}
	if code, why := c.refused("block:queen", "/v1/subscription", api.SubscriptionRequest{Name: "work", State: "exhausted"}); code != http.StatusNotFound {
		t.Errorf("a mark on a subscription the cube does not use answered %d %q", code, why)
	}
	c.mark("max", "exhausted", "")
	c.mark("spare", "exhausted", "")
	if got := c.runsOn(c.new(api.NewRequest{}).Drone); got != "codex gpt-6.2-sol high plus l" {
		t.Errorf("with max and spare exhausted a directive runs on %q", got)
	}

	// A drone keeps the vendor of its subscription after the cube stops
	// using it.
	c.uses("use = [\"copilot\"]\n")
	builder := c.new(api.NewRequest{Words: "on copilot"})
	c.uses("use = [\"work\"]\n")
	if review, code, why := c.requestAt(builder.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusOK || c.runsOn(review.Drone) != "claude opus high work l" {
		t.Errorf("a review asked from copilot, which the cube no longer uses, answered %d %q", code, why)
	}

	// A cube for work uses work alone, which has no other vendor for a
	// review.
	if got := listed(); got != "work" {
		t.Errorf("the work cube's subscriptions are %q", got)
	}
	top := c.new(api.NewRequest{Words: "for work"})
	if got := c.runsOn(top.Drone); got != "claude opus high work l" || c.startOf(top.Drone).Env["CLAUDE_CONFIG_DIR"] != "/accounts/work" {
		t.Errorf("a directive of the work cube runs on %q in %q", got, c.startOf(top.Drone).Env["CLAUDE_CONFIG_DIR"])
	}
	if review, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); review.Drone != "" || code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic at the size l is left: work is anthropic's") {
		t.Errorf("a review in the work cube answered %d %q", code, why)
	}

	// What the cube's file cannot say stops every start.
	own := filepath.Join(c.dir, home.CubeFile)
	for content, want := range map[string]string{
		"use = [\"work\", \"nope\"]\n": own + ": use names nope, and " + c.shared + " defines no subscription of that name",
		"[[subscription]]\nname = \"mine\"\nharness = \"claude\"\n": own + ": the block of the subscription mine belongs in " + c.shared +
			", and a cube names the subscriptions it uses with use = [\"mine\"]",
	} {
		c.uses(content)
		if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x"}); code != http.StatusConflict || why != want {
			t.Errorf("with %q a directive answered %d %q", content, code, why)
		}
	}
}

func TestAReviewGoesToAnotherVendor(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Size: "xl", Bodies: 20}, nil)

	review, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Text: "Review the change."})
	if code != http.StatusOK || c.runsOn(review.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Fatalf("a review answered %d %q and runs on %q", code, why, c.runsOn(review.Drone))
	}
	if header := c.file("directives", review.Directive, "directive.md"); !strings.Contains(header, `avoid = "anthropic"`) || !strings.Contains(header, `size = "l"`) {
		t.Errorf("the review's header is:\n%s", header)
	}
	// The reviewer's own review goes back to the first vendor.
	if back, _, _ := c.requestAt(review.RexBlock, api.RequestRequest{Area: "beta", Review: true}); c.runsOn(back.Drone) != "claude opus high max l" {
		t.Errorf("a review asked by an openai drone runs on %q", c.runsOn(back.Drone))
	}
	if big, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Size: "xl"}); c.runsOn(big.Drone) != "codex gpt-6.2-astra high plus xl" {
		t.Errorf("a review at the size xl runs on %q", c.runsOn(big.Drone))
	}

	// A subscription of the builder's vendor is passed over whatever its
	// harness is. With only the vendor in the way, the drone decides.
	c.mark("plus", "exhausted", "")
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Size: "xl"}); !strings.Contains(why, "max is anthropic's; plus is exhausted; copilot is anthropic's") {
		t.Errorf("a review at the size xl answered %q", why)
	}
	_, code, why = c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Review: true})
	if code != http.StatusConflict || !strings.Contains(why, "no body of another vendor than anthropic at the size l is left: max is anthropic's; plus is exhausted. "+
		"Where a review by anthropic's own model will do, ask again without --review") || len(c.items()) != 0 {
		t.Errorf("a review with no other vendor left answered %d %q, with %d items", code, why, len(c.items()))
	}
	// The fresh body of a review stays off the builder's vendor.
	if code, why := c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: review.Directive, Replace: true}); code != http.StatusConflict ||
		!strings.Contains(why, "no body of another vendor than anthropic") || c.rex.isClosed(review.RexBlock) {
		t.Errorf("handing a review over with no other vendor left answered %d %q", code, why)
	}
	// With nothing left of the size at all, the Queen is asked.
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
	if other, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "other", Review: true}); code != http.StatusOK || c.runsOn(other.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a review by an area of another vendor answered %d %q", code, why)
	}
	// A review is not held to the harness its asker's directive is held to.
	held := c.new(api.NewRequest{Harness: "claude", Words: "held"})
	if other, code, why := c.requestAt(held.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusOK || c.runsOn(other.Drone) != "codex gpt-6.2-sol high plus l" {
		t.Errorf("a review asked under a directive on a named harness answered %d %q", code, why)
	}
	// A drone whose vendor is not known has none to avoid.
	c.subscriptions(strings.Split(threeSubscriptions, "[[subscription]]\nname = \"copilot\"")[0])
	unknown := c.new(api.NewRequest{Harness: "pi", Model: "local", Words: "pi"})
	if got := c.runsOn(unknown.Drone); got != "pi local high" {
		t.Errorf("a directive on a harness of no known vendor runs on %q", got)
	}
	if _, code, why := c.requestAt(unknown.RexBlock, api.RequestRequest{Area: "alpha", Review: true}); code != http.StatusConflict || !strings.Contains(why, "who makes the model you run on is not known for pi") {
		t.Errorf("a review asked by a drone of an unknown vendor answered %d %q", code, why)
	}
}

func TestAModelThatIsNamedSpendsTheSubscriptionThatHasIt(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(`
[[subscription]]
name = "pi-openai"
harness = "pi"
vendor = "openai"

[[subscription]]
name = "pi-anthropic"
harness = "pi"
vendor = "anthropic"
`)
	named := c.new(api.NewRequest{Harness: "pi", Model: "claude-opus-5.5", Words: "named"})
	if got := c.runsOn(named.Drone); got != "pi claude-opus-5.5 high pi-anthropic" {
		t.Errorf("a directive on a model of the second subscription runs on %q", got)
	}
	// Its review goes to the other vendor.
	review, code, why := c.requestAt(named.RexBlock, api.RequestRequest{Area: "alpha", Review: true, Size: "l"})
	if code != http.StatusOK || c.runsOn(review.Drone) != "pi gpt-6.2-sol high pi-openai l" {
		t.Errorf("its review answered %d %q and runs on %q", code, why, c.runsOn(review.Drone))
	}
	// A model that no subscription has spends the first one, and so does
	// one whose subscription is exhausted.
	if other := c.new(api.NewRequest{Harness: "pi", Model: "mai-code-2", Words: "other"}); c.runsOn(other.Drone) != "pi mai-code-2 high pi-openai" {
		t.Errorf("a directive on a model that no subscription has runs on %q", c.runsOn(other.Drone))
	}
	c.mark("pi-anthropic", "exhausted", "")
	if out := c.new(api.NewRequest{Harness: "pi", Model: "claude-opus-5.5", Words: "out"}); c.runsOn(out.Drone) != "pi claude-opus-5.5 high pi-openai" {
		t.Errorf("with its subscription exhausted, a directive on a named model runs on %q", c.runsOn(out.Drone))
	}
}

func TestAStrongerBodyTakesTheWorkOver(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	top := c.new(api.NewRequest{})
	child, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "s", Effort: "low"})

	// A drone hands its work to a larger model or a higher effort, up to
	// what the budget allows.
	var fresh api.Started
	c.must(child.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Size: "m", Text: "This needs a schema change I cannot plan."}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "claude sonnet low max m" || fresh.Drone != "alpha-3" {
		t.Errorf("the body that takes over is %s on %q", fresh.Drone, got)
	}
	if header := c.file("directives", child.Directive, "directive.md"); !strings.Contains(header, `size = "m"`) || !strings.Contains(header, `effort = "low"`) {
		t.Errorf("the directive's header is:\n%s", header)
	}
	if record := c.file("directives", child.Directive, "record.md"); !strings.Contains(record, "This needs a schema change I cannot plan.") {
		t.Errorf("the record is:\n%s", record)
	}
	if old, _ := c.srv.Store.Drone(child.Drone); old.Activity != store.ActivityRetiring {
		t.Errorf("the drone that handed over is %s", old.Activity)
	}
	if code, why := c.refused(fresh.RexBlock, "/v1/handover", api.HandoverRequest{Size: "xl"}); code != http.StatusConflict ||
		!strings.Contains(why, "the budget of "+top.Directive+" allows sizes up to l") {
		t.Errorf("a hand over above the budget answered %d %q", code, why)
	}
	for what, req := range map[string]api.HandoverRequest{"sizes up to l": {Size: "xl"}, "efforts up to high": {Effort: "xhigh"}} {
		if code, why := c.refused(top.RexBlock, "/v1/handover", req); code != http.StatusConflict || !strings.Contains(why, "allows "+what) {
			t.Errorf("the top drone's hand over above its own answered %d %q", code, why)
		}
	}
	for what, req := range map[string]api.HandoverRequest{"a size": {Size: "huge"}, "an effort": {Effort: "huge"}} {
		if code := c.call(top.RexBlock, "POST", "/v1/handover", req, nil); code != http.StatusBadRequest {
			t.Errorf("a hand over to %s that does not exist answered %d", what, code)
		}
	}
	if drone, _ := c.srv.Store.Drone("drone-1"); drone.Activity == store.ActivityRetiring {
		t.Error("a drone whose hand over was refused retires")
	}
	c.must(fresh.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Effort: "high"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "claude sonnet high max m" || fresh.Drone != "alpha-4" {
		t.Errorf("the body that takes over at a higher effort is %s on %q", fresh.Drone, got)
	}

	// With the Queen's word the top drone goes up as well.
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Size: "xl", Effort: "xhigh"}, nil)
	var higher api.Started
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Size: "xl", Effort: "xhigh"}, &higher)
	if got := c.runsOn(higher.Drone); got != "claude fable xhigh max xl" {
		t.Errorf("the top directive's next body runs on %q", got)
	}

	// With nothing left of the size the drone stays, and the Queen is
	// asked.
	c.mark("max", "exhausted", "")
	c.mark("plus", "exhausted", "")
	stays := c.rex.blockOf("alpha-4")
	code, why := c.refused(stays, "/v1/handover", api.HandoverRequest{Text: "My context is full."})
	if code != http.StatusConflict || !strings.Contains(why, "no body at the size m is left: max is exhausted; plus is exhausted.") || !strings.Contains(why, "The Queen was asked, as item 1") {
		t.Errorf("a hand over with nothing left answered %d %q", code, why)
	}
	if drone, _ := c.srv.Store.Drone("alpha-4"); drone.Activity == store.ActivityRetiring {
		t.Error("a drone that could not hand over retires")
	}
	if item := c.item(1); item.Directive != child.Directive || !strings.Contains(item.Body, "alpha-4 asked for a body to hand over to") {
		t.Errorf("the item is %+v", item)
	}
	// The Queen is told herself, and the body that is there stays.
	if code, why := c.refused("block:queen", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true}); code != http.StatusConflict ||
		!strings.Contains(why, "no body at the size m is left") || c.rex.isClosed(stays) {
		t.Errorf("the Queen's hand over with nothing left answered %d %q", code, why)
	}
	if code := c.call("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true, Effort: "huge"}, nil); code != http.StatusBadRequest || c.rex.isClosed(stays) {
		t.Errorf("the Queen's hand over to an effort that does not exist answered %d", code)
	}
	// She gives a directive another size and effort.
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: child.Directive, Replace: true, Size: "xl", Effort: "medium"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "pi github-copilot/claude-fable medium copilot xl" || !c.rex.isClosed(stays) {
		t.Errorf("the body the Queen gave runs on %q", got)
	}
	if o := c.startOf(fresh.Drone); !slices.Contains(o.Argv, "--no-mcp") || !slices.Contains(o.Argv, filepath.Join(filepath.Dir(c.agy), "pi", "borg.ts")) {
		t.Errorf("the pi drone starts as %q", o.Argv)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(c.agy), "pi", "borg.ts")); err != nil {
		t.Errorf("pi's extension was not written: %v", err)
	}
	c.mark("max", "available", "")

	// A directive whose model was named is picked by size from then on, on
	// the harness it is held to.
	named := c.new(api.NewRequest{Harness: "claude", Model: "haiku", Words: "named"})
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: named.Directive, Replace: true, Size: "s"}, &fresh)
	if header := c.file("directives", named.Directive, "directive.md"); c.runsOn(fresh.Drone) != "claude haiku high max s" ||
		strings.Contains(header, "model") || !strings.Contains(header, `harness = "claude"`) || !strings.Contains(header, `size = "s"`) {
		t.Errorf("after the Queen named a size, the header is:\n%s", header)
	}
	// One whose model was named without a harness is held to none.
	loose := c.new(api.NewRequest{Model: "haiku", Words: "loose"})
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: loose.Directive, Replace: true, Size: "s"}, &fresh)
	if header := c.file("directives", loose.Directive, "directive.md"); c.runsOn(fresh.Drone) != "claude haiku high max s" ||
		strings.Contains(header, "model") || strings.Contains(header, "harness") || !strings.Contains(header, `size = "s"`) {
		t.Errorf("after the Queen named a size for a directive that was held to no harness, the header is:\n%s", header)
	}
	// Where a model was named, by her or by an area, a size is hers to
	// give. A drone asks for another effort itself.
	c.area("fixed", "description = \"Runs on one model\"\nharness = \"claude\"\nmodel = \"opus\"", "")
	fixed, _, _ := c.requestAt(higher.RexBlock, api.RequestRequest{Area: "fixed"})
	again := c.new(api.NewRequest{Harness: "agy", Model: "gemini", Words: "named again"})
	for what, started := range map[string]api.Started{"an area that names its model": fixed, "a directive whose model she named": again} {
		code, why := c.refused(started.RexBlock, "/v1/handover", api.HandoverRequest{Size: "s"})
		if code != http.StatusConflict || !strings.Contains(why, "the model the drones of "+started.Directive+" run on was named outright: a body of a size is the Queen's to give") {
			t.Errorf("a hand over to a size in %s answered %d %q", what, code, why)
		}
		if header := c.file("directives", started.Directive, "directive.md"); !strings.Contains(header, "model") || strings.Contains(header, "size") {
			t.Errorf("after it the header of %s is:\n%s", what, header)
		}
	}
	c.must(fixed.RexBlock, "POST", "/v1/handover", api.HandoverRequest{Effort: "low"}, &fresh)
	if got := c.runsOn(fresh.Drone); got != "claude opus low max" {
		t.Errorf("at another effort, the drone of an area that names its model runs on %q", got)
	}
}

func TestTheBudgetOfTheCubeNamesASizeAndAnEffort(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.subscriptions(threeSubscriptions)
	if err := os.WriteFile(filepath.Join(c.dir, "cube.toml"), []byte("name = \"test\"\n\n[budget]\nsize = \"xl\"\neffort = \"xhigh\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	top := c.new(api.NewRequest{})
	if big, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "xl", Effort: "xhigh"}); code != http.StatusOK || c.runsOn(big.Drone) != "claude fable xhigh max xl" {
		t.Errorf("under a cube whose budget allows the size xl, a request for it answered %d %q", code, why)
	}
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Effort: "max"}); code != http.StatusConflict || !strings.Contains(why, "allows efforts up to xhigh") {
		t.Errorf("above the cube's budget a request answered %d %q", code, why)
	}
	if plain, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(plain.Drone) != "claude opus high max l" {
		t.Errorf("a request that names neither runs on %q", c.runsOn(plain.Drone))
	}
	// A directive's own budget goes before the cube's.
	c.must("block:queen", "POST", "/v1/budget", api.BudgetRequest{Directive: top.Directive, Size: "s"}, nil)
	if _, code, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "m"}); code != http.StatusConflict || !strings.Contains(why, "allows sizes up to s") {
		t.Errorf("above the directive's own budget a request answered %d %q", code, why)
	}
	if capped, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(capped.Drone) != "claude haiku high max s" {
		t.Errorf("under a budget below what a request gets, one that names neither runs on %q", c.runsOn(capped.Drone))
	}
}

func TestABodyThatAnswersForAnAreaStaysUnderTheCeiling(t *testing.T) {
	c := newCube(t)
	c.subscriptions("size = \"xl\"\n[request]\nsize = \"m\"\n" + threeSubscriptions)
	c.area("fixed", "description = \"Runs on one model\"\nmodel = \"haiku\"", "")
	c.area("gpt", "description = \"Runs on Codex\"\nharness = \"codex\"", "")
	c.area("alpha", "description = \"Names nothing\"", "")
	top := c.new(api.NewRequest{Size: "l"})
	fixed, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "fixed"})
	if got := c.runsOn(fixed.Drone); got != "claude haiku high max" {
		t.Fatalf("the drone of an area that names its model runs on %q", got)
	}
	// The area's harness takes the place of the model its asker runs on:
	// the body is of the size of a request that names none.
	answer := c.ask(fixed.RexBlock, "gpt", "What is known?")
	eventually(t, "a body is started for the question", func() bool {
		drones, _ := c.srv.Store.Drones(true)
		return slices.ContainsFunc(drones, func(d store.Drone) bool { return d.Question != 0 && d.RexBlock != "" })
	})
	drones, _ := c.srv.Store.Drones(true)
	body := drones[slices.IndexFunc(drones, func(d store.Drone) bool { return d.Question != 0 })]
	if got := c.runsOn(body.Designation); got != "codex gpt-6.1-terra high plus m" {
		t.Errorf("the body that answers runs on %q", got)
	}
	c.must(body.RexBlock, "POST", "/v1/reply", api.ReplyRequest{Text: "Little."}, nil)
	<-answer
	// The area's model is that of its own drones: what one of them asks
	// for is of a size.
	if brief := c.brief(fixed.RexBlock); !strings.Contains(brief, "A request that names neither runs at m and high.") {
		t.Errorf("the brief of a drone on its area's model says:\n%s", brief)
	}
	if below, _, _ := c.requestAt(fixed.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(below.Drone) != "claude sonnet high max m" {
		t.Errorf("a request under a drone on its area's model runs on %q", c.runsOn(below.Drone))
	}
}

func TestAnAreasHarnessIsThatOfItsOwnDrones(t *testing.T) {
	c := newCube(t)
	c.subscriptions(threeSubscriptions)
	c.area("gpt", "description = \"Runs on Codex\"\nharness = \"codex\"", "")
	c.area("alpha", "description = \"Names nothing\"", "")
	// Under a top directive that is held to no harness, what a drone of
	// the area asks for is picked from the whole list.
	top := c.new(api.NewRequest{})
	gpt, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "gpt"})
	if got := c.runsOn(gpt.Drone); got != "codex gpt-6.2-sol high plus l" {
		t.Fatalf("the drone of an area that names a harness runs on %q", got)
	}
	if below, _, _ := c.requestAt(gpt.RexBlock, api.RequestRequest{Area: "alpha"}); c.runsOn(below.Drone) != "claude opus high max l" {
		t.Errorf("a request under it runs on %q", c.runsOn(below.Drone))
	}
	// Under one that is held to a harness, it runs on that harness.
	held := c.new(api.NewRequest{Harness: "claude", Words: "held"})
	gpt, _, _ = c.requestAt(held.RexBlock, api.RequestRequest{Area: "gpt"})
	if got := c.runsOn(gpt.Drone); got != "codex gpt-6.2-sol high plus l" {
		t.Fatalf("under a directive that is held to a harness, the drone of the area runs on %q", got)
	}
	c.mark("max", "exhausted", "")
	if _, code, why := c.requestAt(gpt.RexBlock, api.RequestRequest{Area: "alpha"}); code != http.StatusConflict || !strings.Contains(why, "no body on claude at the size l is left: max is exhausted") {
		t.Errorf("a request under it answered %d %q", code, why)
	}
}

func TestADryRunSaysWhatADirectiveStartsWith(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	c.subscriptions(threeSubscriptions)
	c.workflow("careful", "+++\nplan = true\n+++\nBuild with care.\n")
	c.area("gpt", "description = \"Runs on Codex\"\nharness = \"codex\"\nworkflow = \"careful\"\nprojects = [\""+c.work+"\"]", "")
	// It needs no words, and says what the area and the cube give the
	// directive where she names nothing.
	req := api.NewRequest{Dir: c.work, Workspace: home.WorkspaceWorktree, Grants: []string{"commit"}, Effort: "xhigh", DryRun: true}
	var dry api.Started
	c.must("block:queen", "POST", "/v1/new", req, &dry)
	want := api.Started{
		Dir: c.work, Area: "gpt", Workspace: home.WorkspaceWorktree, Workflow: "careful", Plan: true, Grants: []string{"commit"},
		Runs: &api.Runs{Size: "l", Effort: "xhigh", Harness: "codex", Model: "gpt-6.2-sol", Subscription: "plus"},
	}
	if !reflect.DeepEqual(dry, want) {
		t.Errorf("a dry run answered %+v, %+v", dry, *dry.Runs)
	}
	if ds, err := c.srv.Home.Directives(); err != nil || len(ds) != 0 || len(c.rex.started) != 0 {
		t.Fatalf("a dry run made %d directives and started %d drones, %v", len(ds), len(c.rex.started), err)
	}
	// The directive then starts with it.
	req.DryRun, req.Words = false, "Build it."
	var started api.Started
	c.must("block:queen", "POST", "/v1/new", req, &started)
	if !reflect.DeepEqual(started.Runs, want.Runs) || started.Area != "gpt" || started.Workflow != "careful" || !started.Plan ||
		started.Workspace != home.WorkspaceWorktree || started.Dir == c.work || !slices.Equal(started.Grants, want.Grants) {
		t.Errorf("the directive started with %+v, %+v", started, *started.Runs)
	}
	if got := c.runsOn(started.Drone); got != "codex gpt-6.2-sol xhigh plus l" {
		t.Errorf("its drone runs on %q", got)
	}

	// The effort is the one its harness runs the model at, and a body on
	// a harness that the list has no subscription of runs on its own
	// account.
	var agy api.Started
	c.must("block:queen", "POST", "/v1/new", api.NewRequest{Dir: c.work, Harness: "agy", Size: "xl", Effort: "max", DryRun: true}, &agy)
	if want := (api.Runs{Size: "xl", Effort: "high", Harness: "agy", Model: "gemini-4-carbon"}); *agy.Runs != want {
		t.Errorf("a dry run on agy at the effort max runs on %+v", *agy.Runs)
	}
	// What would be refused is.
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Name: "Fix It", DryRun: true}); code != http.StatusBadRequest ||
		why != `directive name "Fix It": use up to five lower-case words joined by hyphens, in no more than 48 bytes` {
		t.Errorf("a dry run with a name that is not one answered %d %q", code, why)
	}
	c.mark("plus", "exhausted", "")
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, DryRun: true}); code != http.StatusConflict ||
		why != "no body on codex at the size l is left: plus is exhausted" {
		t.Errorf("a dry run with no body left answered %d %q", code, why)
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
	child, _, _ := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "s", Effort: "medium"})
	c.prompt(child.RexBlock, FirstPrompt)
	c.rex.setState(child.RexBlock, rex.StatusWorking)
	// The list changes while the drone works: its clone runs on what it
	// runs on, where its conversation is.
	c.mark("max", "exhausted", "")
	c.subscriptions("effort = \"low\"\n" + strings.Replace(threeSubscriptions, "/accounts/max", "/accounts/moved", 1))

	answer := c.ask(top.RexBlock, child.Drone, "How far are you?")
	eventually(t, "a clone is started", func() bool { return c.rex.blockOf("alpha-3") != "" })
	if got := c.runsOn("alpha-3"); got != "claude haiku medium max s" {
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
	child, _, _ := c.requestAt(first.RexBlock, api.RequestRequest{Area: "alpha", Size: "s"})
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
		{Name: "agy gemini, on no subscription", Started: 1, Live: 1, Hours: 1},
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
models = { l = "opus" }

[[subscription]]
name = "gemini"
harness = "agy"
config = "/accounts/gemini"
models = { s = "" }

[[subscription]]
name = "plus"
harness = "codex"
config = "~/accounts/plus"
models = { s = "" }
`)
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	top := c.new(api.NewRequest{})
	if got := c.runsOn(top.Drone); got != "codex gpt-6.2-sol high plus l" {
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
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x"}); why != `no body at the size l is left: typo names the unknown harness "claud"; gemini names a config directory, and agy takes none; plus is exhausted` {
		t.Errorf("with nothing usable, a new directive answered %q", why)
	}
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Size: "s"}); why != "no body at the size s is on the list: no subscription names a model of that size" {
		t.Errorf("at a size no subscription has, a new directive answered %q", why)
	}
}

// twoAccounts is two accounts of Claude Code.
const twoAccounts = `
[[subscription]]
name = "max"
harness = "claude"
config = "/accounts/max"

[[subscription]]
name = "spare"
harness = "claude"
config = "/accounts/spare"
`

// markModel says that the quota of one model of a subscription ran out, or
// is back.
func (c *cube) markModel(name, model, state, span string) string {
	c.t.Helper()
	var out api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{Name: name, Model: model, State: state, For: span}, &out)
	return out.Text
}

// runsOut ends a drone's turn as Claude Code does when the account ran out
// of quota: for the drone's model alone, or for every model of it.
func (c *cube) runsOut(block string, resets time.Time, oneModel bool) {
	c.t.Helper()
	entry := fmt.Sprintf(`{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your limit"}]},`+
		`"apiError":"usage_limit_reached","quotaLimits":{"status":"rejected","resetsAt":%d,"unifiedRateLimitFallbackAvailable":%t},"error":"rate_limit","isApiErrorMessage":true}`,
		resets.Unix(), oneModel)
	transcript := filepath.Join(c.t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte(entry+"\n"), 0o644); err != nil {
		c.t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]string{"session_id": "s", "transcript_path": transcript, "hook_event_name": "StopFailure", "error": "rate_limit"})
	if out := c.hook(block, "failed", string(input)); out != "" {
		c.t.Errorf("the hook of a failed turn printed %q", out)
	}
}

func TestAModelOfASubscriptionIsPassedOver(t *testing.T) {
	c := newCube(t)
	c.clock()
	c.subscriptions(twoAccounts)
	before := c.new(api.NewRequest{Size: "xl", Words: "before"})
	opus := c.new(api.NewRequest{Size: "l", Words: "opus"})

	until := c.srv.now().Add(5 * time.Hour).Local().Format("2006-01-02 15:04")
	said := c.markModel("max", "fable", "exhausted", "5h")
	for _, want := range []string{
		"fable on max is marked as exhausted until " + until + ". A new body on fable comes from the next subscription that has a model of its size, and the other models of max stay in use.\n",
		"  " + before.Drone + " runs on it, for " + before.Directive + "\n",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the mark answered without %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, opus.Drone) {
		t.Errorf("a drone on another model is named:\n%s", said)
	}
	var subs api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &subs)
	if max := subs.List[0]; max.Exhausted || len(max.ExhaustedModels) != 1 || max.ExhaustedModels[0].Model != "fable" || max.ExhaustedModels[0].Until.IsZero() {
		t.Errorf("max is %+v", max)
	}

	// Fable comes from the next account, also where it is named, and the
	// other models of max stay in use.
	for _, tc := range []struct {
		req  api.NewRequest
		want string
	}{
		{api.NewRequest{Size: "xl"}, "claude fable high spare xl"},
		{api.NewRequest{Model: "fable"}, "claude fable high spare"},
		{api.NewRequest{Size: "l"}, "claude opus high max l"},
	} {
		if got := c.runsOn(c.new(tc.req).Drone); got != tc.want {
			t.Errorf("%+v runs on %q", tc.req, got)
		}
	}
	c.markModel("spare", "fable", "exhausted", "")
	if _, why := c.refused("block:queen", "/v1/new", api.NewRequest{Dir: c.work, Words: "x", Size: "xl"}); why != "no body at the size xl is left: fable on max is exhausted until "+until+"; fable on spare is exhausted" {
		t.Errorf("with fable spent on both, a new directive answered %q", why)
	}

	// A model is available again by itself, and a subscription with every
	// model of it.
	if said := c.markModel("spare", "fable", "available", ""); said != "fable on spare is available again.\n" {
		t.Errorf("the mark answered %q", said)
	}
	if got := c.runsOn(c.new(api.NewRequest{Size: "xl"}).Drone); got != "claude fable high spare xl" {
		t.Errorf("with fable on spare back, a directive runs on %q", got)
	}
	// While the whole subscription is marked, its models stay out with it.
	c.markModel("max", "opus", "exhausted", "")
	c.mark("max", "exhausted", "")
	if said := c.markModel("max", "opus", "available", ""); said != "opus on max has no mark of its own any more, and max stays marked as exhausted: `borg subscription max available` takes that off.\n" {
		t.Errorf("the mark answered %q", said)
	}
	c.markModel("max", "opus", "exhausted", "")
	if said := c.mark("max", "available", ""); said != "max is available again.\n" {
		t.Errorf("the mark answered %q", said)
	}
	var after api.Subscriptions
	c.must("block:queen", "POST", "/v1/subscription", api.SubscriptionRequest{}, &after)
	if max := after.List[0]; max.Exhausted || len(max.ExhaustedModels) != 0 {
		t.Errorf("after max is available again, it is %+v", max)
	}

	for what, req := range map[string]api.SubscriptionRequest{
		"a model it does not have": {Name: "max", Model: "gpt-6.2-sol", State: "exhausted"},
		"a model without a name":   {Model: "fable", State: "exhausted"},
	} {
		if code := c.call("block:queen", "POST", "/v1/subscription", req, nil); code != http.StatusBadRequest {
			t.Errorf("a mark of %s answered %d", what, code)
		}
	}
	if _, why := c.refused("block:queen", "/v1/subscription", api.SubscriptionRequest{Name: "max", Model: "gpt-6.2-sol", State: "exhausted"}); why != `max has no model "gpt-6.2-sol": its models are haiku, sonnet, opus, fable` {
		t.Errorf("a mark of a model it does not have answered %q", why)
	}
}

func TestADroneThatRunsOutOfQuotaIsHandedOver(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	c.subscriptions(twoAccounts)
	top := c.new(api.NewRequest{Size: "xl", Words: "Ship it."})
	if got := c.runsOn(top.Drone); got != "claude fable high max xl" {
		t.Fatalf("the directive runs on %q", got)
	}
	c.must(top.RexBlock, "POST", "/v1/note", api.NoteRequest{Kind: "state", Text: "Half done."}, nil)

	// Only its model ran out: it is passed over until it is back, and a
	// body on it comes from the next account.
	resets := c.srv.now().Add(10 * time.Hour)
	c.runsOut(top.RexBlock, resets, true)
	eventually(t, "a fresh body takes the directive over", func() bool { return c.rex.blockOf("drone-2") != "" })
	if got := c.runsOn("drone-2"); got != "claude fable high spare xl" {
		t.Errorf("the fresh body runs on %q", got)
	}
	if got := c.startOf("drone-2").Session; got != c.startOf(top.Drone).Session {
		t.Errorf("the fresh body opened in session %q", got)
	}
	eventually(t, "the old tab closes", func() bool { return c.rex.isClosed(top.RexBlock) })
	eventually(t, "the old drone is ended", func() bool {
		d, _ := c.srv.Store.Drone(top.Drone)
		return d.State == store.StateEnded
	})
	fresh := c.rex.blockOf("drone-2")
	why := "drone-1 ran out of quota, and fable on max is marked as exhausted until " + resets.Local().Format("2006-01-02 15:04") + ". drone-2 takes over."
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, " vinculum, hand over\n\n"+why) {
		t.Errorf("the record lacks why it was handed over:\n%s", record)
	}
	if brief := c.brief(fresh); !strings.Contains(brief, "over from drone-1") || !strings.Contains(brief, "Half done.") {
		t.Errorf("the fresh body's brief:\n%s", brief)
	}
	if got := c.runsOn(c.new(api.NewRequest{Size: "l", Words: "Look."}).Drone); got != "claude opus high max l" {
		t.Errorf("another model of max is passed over: a directive runs on %q", got)
	}

	// Every model of the next account ran out too: nothing is left at the
	// size, the drone stays, and the Queen is told.
	soon := c.srv.now().Add(2 * time.Hour)
	c.runsOut(fresh, soon, false)
	eventually(t, "the Queen is told", func() bool { return len(c.items()) == 1 })
	item := c.items()[0]
	if item.Kind != "question" || item.Drone != "drone-2" || item.Title != "No body left to take over from drone-2" {
		t.Errorf("the item is %+v", item)
	}
	if body := c.item(item.ID).Body; !strings.Contains(body, "drone-2 ran out of quota, and no body at the size xl is left: "+
		"fable on max is exhausted until "+resets.Local().Format("2006-01-02 15:04")+"; spare is exhausted until "+soon.Local().Format("2006-01-02 15:04")+".\n\n"+
		"When a subscription or a model of one is available again, this closes, and a fresh body takes the directive over. "+
		"An answer here tries that at once") {
		t.Errorf("the item says:\n%s", body)
	}
	if d, _ := c.srv.Store.Drone("drone-2"); c.rex.isClosed(fresh) || d.Activity == store.ActivityRetiring {
		t.Errorf("the drone was let go with no body to take over: %+v", d)
	}
	// A second failure adds no second item, and the error its harness
	// shows is not told besides.
	c.runsOut(fresh, soon, false)
	c.srv.background.Wait()
	c.rex.setState(fresh, rex.StatusError)
	c.srv.watchBlocked(context.Background())
	if items := c.items(); len(items) != 1 {
		t.Errorf("a second failure left the items %+v", items)
	}

	// When the account is back, the directive is handed over then, and
	// fable on max stays marked.
	advance(3 * time.Hour)
	c.srv.lapse()
	if item := c.item(item.ID); item.Verdict != store.VerdictMoot || item.Answer != "spare is available again" {
		t.Errorf("the item is %+v", item)
	}
	if got := c.runsOn("drone-4"); got != "claude fable high spare xl" {
		t.Errorf("the body that takes over runs on %q", got)
	}
	eventually(t, "the drone that ran out closes", func() bool { return c.rex.isClosed(fresh) })
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, " vinculum, hand over\n\ndrone-2 ran out of quota, and spare is available again. drone-4 takes over.") {
		t.Errorf("the record lacks why it was handed over again:\n%s", record)
	}
	exhausted, err := c.srv.Store.Exhausted(c.srv.now())
	if err != nil || len(exhausted) != 1 || !exhausted[store.Mark{Subscription: "max", Model: "fable"}].Equal(resets.Truncate(time.Second)) {
		t.Errorf("the marks are %v, %v", exhausted, err)
	}
}

func TestTheQueenGivesADroneThatRanOutOfQuotaABody(t *testing.T) {
	c := newCube(t)
	c.clock()
	c.subscriptions(twoAccounts)
	top := c.new(api.NewRequest{Size: "xl", Words: "Ship it."})
	c.mark("spare", "exhausted", "")
	c.runsOut(top.RexBlock, c.srv.now().Add(time.Hour), false)
	eventually(t, "the Queen is told", func() bool { return len(c.items()) == 1 })
	first := c.items()[0]

	// Her answer tries again at once. With no body yet, the item is there
	// again; with one, it takes over and gets her answer.
	if out, code := c.answer(first.ID, "", "Try once more."); code != http.StatusOK || out != "Answered. Still no body takes over from drone-1: the one that does gets it as mail." {
		t.Errorf("the answer was %d %q", code, out)
	}
	items := c.items()
	if len(items) != 1 || items[0].ID == first.ID || items[0].Title != "No body left to take over from drone-1" {
		t.Fatalf("after the answer the items are %+v", items)
	}
	if err := c.srv.Store.SetAvailable(store.Mark{Subscription: "spare"}); err != nil {
		t.Fatal(err)
	}
	if out, code := c.answer(items[0].ID, "", "Spare is back."); code != http.StatusOK || out != "Answered. drone-2 takes the directive over from drone-1, and gets it as mail." {
		t.Errorf("the answer was %d %q", code, out)
	}
	if got := c.runsOn("drone-2"); got != "claude fable high spare xl" {
		t.Errorf("the body that takes over runs on %q", got)
	}
	if mail := c.endTurn(c.rex.blockOf("drone-2")); !strings.Contains(mail, "Spare is back.") {
		t.Errorf("the body that took over was told:\n%s", mail)
	}

	// A hand over of her own closes what waits for a body.
	c.runsOut(c.rex.blockOf("drone-2"), c.srv.now().Add(time.Hour), false)
	eventually(t, "the Queen is told again", func() bool { return len(c.items()) == 1 })
	third := c.items()[0]
	if err := c.srv.Store.SetAvailable(store.Mark{Subscription: "max"}); err != nil {
		t.Fatal(err)
	}
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: top.Directive, Replace: true}, nil)
	if item := c.item(third.ID); item.Verdict != store.VerdictMoot || item.Answer != "the drone has ended" {
		t.Errorf("after her hand over the item is %+v", item)
	}
}

// A failed turn whose quota did not run out is told, as before.
func TestAFailedTurnOfAnotherKindIsTold(t *testing.T) {
	c := newCube(t)
	c.subscriptions(twoAccounts)
	top := c.new(api.NewRequest{Size: "xl", Words: "Ship it."})
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	overloaded := `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"API Error: overloaded"}]},"apiError":"overloaded","error":"server_error","isApiErrorMessage":true}`
	if err := os.WriteFile(transcript, []byte(overloaded+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.hook(top.RexBlock, "failed", `{"transcript_path":"`+transcript+`","error":"server_error"}`)
	c.rex.setState(top.RexBlock, rex.StatusError)
	c.srv.watchBlocked(context.Background())
	if items := c.items(); len(items) != 0 {
		t.Errorf("while the turn is looked at, the items are %+v", items)
	}
	c.srv.background.Wait()
	c.srv.watchBlocked(context.Background())
	if items := c.items(); len(items) != 1 || items[0].Title != "the harness of drone-1 reported an error" {
		t.Errorf("the items are %+v", items)
	}
	if exhausted, _ := c.srv.Store.Exhausted(c.srv.now()); len(exhausted) != 0 || c.rex.tabs() != 1 {
		t.Errorf("the marks are %v, with %d tabs", exhausted, c.rex.tabs())
	}
}

// A model whose mark ends while its whole subscription is marked is not
// available again.
func TestAModelIsNotBackWhileItsSubscriptionIsOut(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	c.twoAreas()
	c.subscriptions(twoAccounts)
	top := c.new(api.NewRequest{Size: "xl", Words: "Ship it."})
	c.markModel("max", "fable", "exhausted", "1h")
	c.mark("max", "exhausted", "")
	c.mark("spare", "exhausted", "")
	if _, _, why := c.requestAt(top.RexBlock, api.RequestRequest{Area: "alpha", Size: "xl"}); !strings.Contains(why, "as item 1") {
		t.Fatalf("a request with nothing left answered %q", why)
	}
	advance(2 * time.Hour)
	c.srv.lapse()
	if item := c.item(1); !item.Closed.IsZero() {
		t.Errorf("the item closed: %+v", item)
	}
	if exhausted, _ := c.srv.Store.Exhausted(c.srv.now()); len(exhausted) != 2 {
		t.Errorf("the marks are %v", exhausted)
	}
}

func TestABodyThatRunsOutOfQuotaIsAnsweredFor(t *testing.T) {
	c := newCube(t)
	c.clock()
	c.twoAreas()
	c.subscriptions(twoAccounts)
	top := c.newDirective("work")
	answer := c.ask(top.RexBlock, "alpha", "Anyone there?")
	eventually(t, "the body is known by its block", func() bool { return c.rex.blockOf("alpha-2") != "" })
	body := c.rex.blockOf("alpha-2")
	if got := c.runsOn("alpha-2"); got != "claude haiku high max" {
		t.Fatalf("the body runs on %q", got)
	}

	resets := c.srv.now().Add(time.Hour)
	c.runsOut(body, resets, true)
	if a := <-answer; !a.Answered || !strings.Contains(a.Answer, "No answer: alpha-2 ran out of quota, and haiku on max is marked as exhausted until "+
		resets.Local().Format("2006-01-02 15:04")+": ask again, and another body answers.") {
		t.Errorf("ask returned %+v", a)
	}
	eventually(t, "the body's tab closes", func() bool { return c.rex.isClosed(body) })
	if c.rex.tabs() != 2 {
		t.Errorf("%d tabs were started", c.rex.tabs())
	}

	again := c.ask(top.RexBlock, "alpha", "Anyone there?")
	eventually(t, "another body is started", func() bool { return c.rex.blockOf("alpha-3") != "" })
	if got := c.runsOn("alpha-3"); got != "claude haiku high spare" {
		t.Errorf("the body asked again runs on %q", got)
	}
	c.must(c.rex.blockOf("alpha-3"), "POST", "/v1/reply", api.ReplyRequest{Text: "Here."}, nil)
	if a := <-again; a.Answer != "Here." {
		t.Errorf("asked again, ask returned %+v", a)
	}
}
