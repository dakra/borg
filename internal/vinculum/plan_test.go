package vinculum

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// edit reports that a drone is about to edit the file at path with a tool
// of its harness, and returns why that is refused, or "".
func (c *cube) edit(block, path string) string {
	c.t.Helper()
	in, _ := json.Marshal(map[string]any{"tool_name": "Edit", "tool_input": map[string]string{"file_path": path}})
	out := c.hook(block, "tool", string(in))
	if out == "" {
		return ""
	}
	var v struct {
		HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.HookSpecificOutput.PermissionDecision != "deny" {
		c.t.Fatalf("the tool hook printed %q", out)
	}
	return v.HookSpecificOutput.PermissionDecisionReason
}

// plans returns the open inbox items that hold a plan.
func (c *cube) plans() []api.Item {
	c.t.Helper()
	return slices.DeleteFunc(c.items(), func(i api.Item) bool { return i.Kind != store.ItemPlan })
}

// putUp puts up a drone's plan.
func (c *cube) putUp(block, text string) string {
	c.t.Helper()
	var t api.Text
	c.must(block, "POST", "/v1/plan", api.PlanRequest{Text: text}, &t)
	return t.Text
}

func TestBuildingWaitsUntilTheQueenAcceptsThePlan(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{Workflow: home.WorkflowTalk})
	block := top.RexBlock
	mainGo, notes := filepath.Join(c.work, "main.go"), filepath.Join(t.TempDir(), "notes.md")
	if d := c.directive(top.Directive); d.Plan != home.PlanWaits {
		t.Errorf("a directive of a workflow with a plan starts with its plan %q", d.Plan)
	}
	if brief := c.brief(block); !strings.Contains(brief, "## Your plan\n\nThe Queen accepts your plan before you build.") ||
		!strings.Contains(brief, "borg plan TEXT") {
		t.Errorf("the brief does not say that the plan waits:\n%s", brief)
	}

	// Until she accepts it, what builds is refused: a lasting step, a
	// request that changes files and a tool that edits where the work is,
	// for its drone and for those it requests. A request that changes no
	// files may go, an edit elsewhere, and a proposal of an area.
	run := api.ActRequest{Action: "run", Command: "make"}
	if code, why := c.refused(block, "/v1/act", run); code != http.StatusConflict ||
		!strings.HasPrefix(why, "A lasting step waits until the Queen accepts your plan: put it up with `borg plan`") {
		t.Errorf("a lasting step before the plan is accepted: %d %s", code, why)
	}
	if _, code, why := c.requestAt(block, api.RequestRequest{Area: "alpha", Workspace: home.WorkspaceShared}); code != http.StatusConflict ||
		!strings.HasPrefix(why, "Work that changes files waits until the Queen accepts your plan") || !strings.HasSuffix(why, "A request with --workspace none may go now") {
		t.Errorf("a request that changes files before the plan is accepted: %d %s", code, why)
	}
	child, code, _ := c.requestAt(block, api.RequestRequest{Area: "alpha", Text: "look around"})
	if code != http.StatusOK {
		t.Fatalf("a request that changes no files before the plan is accepted answered %d", code)
	}
	if code, why := c.refused(child.RexBlock, "/v1/act", run); code != http.StatusConflict ||
		why != "A lasting step waits until the Queen accepts the plan of "+top.Directive+", which its drone puts up" {
		t.Errorf("a lasting step of a requested drone: %d %s", code, why)
	}
	if why := c.edit(block, mainGo); !strings.HasPrefix(why, "Refused by the vinculum: Editing files where the work is waits until the Queen accepts your plan") {
		t.Errorf("an edit of its drone: %q", why)
	}
	if why := c.edit(block, ""); why == "" {
		t.Error("an edit of a file that is not named is let through")
	}
	if why := c.edit(child.RexBlock, mainGo); !strings.Contains(why, "Editing files where the work is waits until the Queen accepts the plan of "+top.Directive) {
		t.Errorf("an edit of a requested drone: %q", why)
	}
	if why := c.edit(block, notes); why != "" {
		t.Errorf("an edit outside the work: %s", why)
	}
	if acted := c.act(block, api.ActRequest{Action: "area", Area: "gamma", Description: "The gamma tool", Projects: []string{c.work}}); acted.Item == 0 {
		t.Errorf("a proposal of an area: %+v", acted)
	} else if _, code := c.answer(acted.Item, "refuse", ""); code != http.StatusOK {
		t.Fatalf("refusing the area answered %d", code)
	}
	if why := c.tool(block, "go test ./..."); why != "" {
		t.Errorf("a command is refused: %s", why)
	}
	if _, code := c.close(block, child.Directive); code != http.StatusOK {
		t.Fatalf("closing the request answered %d", code)
	}

	// The plan it puts up is an item in her inbox, which takes the place
	// of the one before and of the item that says it waits for her words.
	c.firstTurn(block)
	if len(c.turns()) != 1 {
		t.Fatalf("no item says that the drone waits: %+v", c.items())
	}
	if said := c.putUp(block, "Build A."); !strings.Contains(said, "in the Queen's inbox") {
		t.Errorf("putting up a plan says %q", said)
	}
	c.putUp(block, "Build A and B.")
	plans := c.plans()
	if len(plans) != 1 || plans[0].Body != "Build A and B." || plans[0].Title != "The plan for "+c.directive(top.Directive).Name || len(c.turns()) != 0 {
		t.Fatalf("the plans in the inbox are %+v, beside %+v", plans, c.items())
	}

	// What a plan said stays in the record of the directive, also where a
	// newer one took its place.
	var r api.Record
	c.must("block:queen", "POST", "/v1/record", api.RecordRequest{Directive: top.Directive}, &r)
	if !slices.ContainsFunc(r.Entries, func(e api.Entry) bool { return e.Item != nil && e.Item.Kind == store.ItemPlan && e.Text == "Build A." }) {
		t.Errorf("the record does not show the plan that was replaced: %+v", r.Entries)
	}

	// Her words in place of an accept go to the drone, and the plan still
	// waits.
	if said, code := c.answer(plans[0].ID, "", "Leave B out."); code != http.StatusOK || !strings.Contains(said, "puts up the plan again") {
		t.Errorf("her words on the plan: %d %s", code, said)
	}
	if mail := c.prompt(block, WakeLine); !strings.Contains(mail, "Leave B out.") {
		t.Errorf("her words did not reach the drone:\n%s", mail)
	}
	if len(c.plans()) != 0 || c.directive(top.Directive).Plan != home.PlanWaits {
		t.Errorf("after her words the plans are %+v, and the plan %q", c.plans(), c.directive(top.Directive).Plan)
	}
	if why := c.edit(block, mainGo); why == "" {
		t.Error("an edit is let through after her words on the plan")
	}
	c.putUp(block, "Build A and C.")
	if said, code := c.answer(c.plans()[0].ID, "refuse", "Not C."); code != http.StatusOK || !strings.Contains(said, "puts up the plan again") {
		t.Errorf("refusing the plan with words: %d %s", code, said)
	}
	if mail := c.prompt(block, WakeLine); !strings.Contains(mail, "Not C.") {
		t.Errorf("her words of refusal did not reach the drone:\n%s", mail)
	}

	// Of two plans, only the one that is up is accepted.
	c.putUp(block, "Build A.")
	old := c.plans()[0].ID
	c.putUp(block, "Build A, and a test of it.")
	if said, code := c.answer(old, "accept", ""); code != http.StatusConflict {
		t.Errorf("accepting a plan that a newer one took the place of: %d %s", code, said)
	}

	// Her accept lets the drone build, and puts the plan in the record.
	id := c.plans()[0].ID
	if said, code := c.answer(id, "accept", "Keep it small."); code != http.StatusOK || !strings.HasPrefix(said, "Accepted.") {
		t.Errorf("accepting the plan: %d %s", code, said)
	}
	if d := c.directive(top.Directive); d.Plan != home.PlanAccepted || d.Accepted.IsZero() {
		t.Errorf("after the accept, the plan is %q, accepted at %v", d.Plan, d.Accepted)
	}
	if record, err := c.srv.Home.Record(top.Directive); err != nil || !strings.Contains(record, "accepted the plan of "+top.Drone) || !strings.Contains(record, "Build A, and a test of it.") {
		t.Errorf("the record does not hold the plan: %v\n%s", err, record)
	}
	if mail := c.prompt(block, WakeLine); !strings.Contains(mail, "The Queen accepted your plan") || !strings.Contains(mail, "Keep it small.") {
		t.Errorf("the drone is not told of the accept:\n%s", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, "Keep it small.") {
		t.Errorf("her words with the accept are not recorded:\n%s", words)
	}
	if brief := c.brief(block); !strings.Contains(brief, "The Queen accepted your plan; it stands in the record.") {
		t.Errorf("the brief does not say that the plan is accepted:\n%s", brief)
	}
	if why := c.edit(block, mainGo); why != "" {
		t.Errorf("an edit after the accept: %s", why)
	}
	if acted := c.act(block, run); acted.Item == 0 {
		t.Errorf("a lasting step after the accept: %+v", acted)
	}
	if _, code, why := c.requestAt(block, api.RequestRequest{Area: "alpha", Workspace: home.WorkspaceShared}); code != http.StatusOK {
		t.Errorf("a request that changes files after the accept: %d %s", code, why)
	}

	// A new plan holds building again, until she accepts that one.
	c.putUp(block, "Build A, then C.")
	if why := c.edit(block, mainGo); why == "" || c.directive(top.Directive).Plan != home.PlanWaits {
		t.Error("an edit is let through while a new plan waits")
	}
}

func TestOnlyTheDroneOfADirectiveOfTheQueensPutsUpAPlan(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	mainGo := filepath.Join(c.work, "main.go")

	// A workflow that has no plan accepted holds nothing back, until its
	// drone puts one up all the same. Closing the directive takes the plan
	// out of her inbox.
	top := c.new(api.NewRequest{Workflow: home.WorkflowAuto})
	if d := c.directive(top.Directive); d.Plan != "" {
		t.Errorf("a directive of a workflow without a plan has its plan %q", d.Plan)
	}
	if why := c.edit(top.RexBlock, mainGo); why != "" {
		t.Errorf("an edit without a plan: %s", why)
	}
	if brief := c.brief(top.RexBlock); strings.Contains(brief, "## Your plan") || strings.Contains(brief, "borg plan") {
		t.Errorf("the brief speaks of a plan:\n%s", brief)
	}
	c.putUp(top.RexBlock, "Build A.")
	if why := c.edit(top.RexBlock, mainGo); why == "" || len(c.plans()) != 1 {
		t.Errorf("a plan that a directive without one puts up holds nothing back: %+v", c.plans())
	}
	if _, code := c.close("block:queen", top.Directive); code != http.StatusOK || len(c.plans()) != 0 {
		t.Errorf("closing the directive answered %d, and leaves the plans %+v", code, c.plans())
	}
	if code, why := c.refused(top.RexBlock, "/v1/plan", api.PlanRequest{Text: "Build B."}); code != http.StatusConflict && code != http.StatusForbidden {
		t.Errorf("a plan of a closed directive: %d %s", code, why)
	}

	// A requested drone answers to its asker, not with a plan.
	talk := c.new(api.NewRequest{Workflow: home.WorkflowTalk})
	child, code, _ := c.requestAt(talk.RexBlock, api.RequestRequest{Area: "alpha", Text: "look around"})
	if code != http.StatusOK {
		t.Fatalf("the request answered %d", code)
	}
	if code, why := c.refused(child.RexBlock, "/v1/plan", api.PlanRequest{Text: "Build A."}); code != http.StatusBadRequest ||
		!strings.HasPrefix(why, "only the drone of a directive the Queen started puts up a plan") {
		t.Errorf("a plan of a requested drone: %d %s", code, why)
	}
	if brief := c.brief(child.RexBlock); strings.Contains(brief, "## Your plan") {
		t.Errorf("the brief of a requested drone speaks of a plan:\n%s", brief)
	}
	if code, why := c.refused(talk.RexBlock, "/v1/plan", api.PlanRequest{Text: " "}); code != http.StatusBadRequest || why != "the plan is empty" {
		t.Errorf("an empty plan: %d %s", code, why)
	}
}
