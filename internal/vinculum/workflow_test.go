package vinculum

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// workflow writes the file of a workflow in borg's config directory.
func (c *cube) workflow(name, content string) string {
	c.t.Helper()
	dir := filepath.Join(filepath.Dir(c.shared), home.WorkflowsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.t.Fatal(err)
	}
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
	return path
}

// turns returns the open inbox items that tell of a drone that waits for
// the Queen's words.
func (c *cube) turns() []api.Item {
	c.t.Helper()
	return slices.DeleteFunc(c.items(), func(i api.Item) bool { return i.Kind != store.ItemTurn })
}

func TestADirectiveFollowsTheFirstWorkflowThatIsNamed(t *testing.T) {
	c := newCube(t)
	follows := func(req api.NewRequest) string {
		t.Helper()
		var started api.Started
		req.Words = "work"
		c.must("block:queen", "POST", "/v1/new", req, &started)
		return c.directive(started.Directive).Workflow
	}
	// Where nothing names one, it is the one that is built in for that.
	if got := follows(api.NewRequest{Dir: c.work}); got != home.WorkflowTalk {
		t.Errorf("with no workflow named, a directive follows %q", got)
	}
	// The file in borg's config directory names another, and the cube's
	// cube.toml before it.
	c.subscriptions("workflow = \"auto\"\n")
	if got := follows(api.NewRequest{Dir: c.work}); got != home.WorkflowAuto {
		t.Errorf("with the workflow of subscriptions.toml, a directive follows %q", got)
	}
	mine := c.workflow("mine", "+++\n+++\nAsk first.\n")
	c.uses("workflow = \"mine\"\n")
	if got := follows(api.NewRequest{Dir: c.work}); got != "mine" {
		t.Errorf("with the workflow of cube.toml, a directive follows %q", got)
	}
	// The area of the directive names its own before those, also for a
	// directive that starts in a project of the area.
	project := mkdir(t, c.work, "alpha")
	c.area("alpha", "description = \"The alpha service\"\nprojects = [\""+project+"\"]\nworkflow = \"auto\"", "")
	for _, req := range []api.NewRequest{{Area: "alpha"}, {Dir: project}} {
		if got := follows(req); got != home.WorkflowAuto {
			t.Errorf("in an area with a workflow, the directive of %+v follows %q", req, got)
		}
	}
	// What she names comes before all of it.
	started := c.begin(api.NewRequest{Area: "alpha", Workflow: "talk"})
	if got := c.directive(started.Directive).Workflow; got != home.WorkflowTalk {
		t.Errorf("with a workflow named, a directive follows %q", got)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if i := slices.IndexFunc(l.Directives, func(d api.Directive) bool { return d.ID == started.Directive }); i < 0 || l.Directives[i].Workflow != home.WorkflowTalk ||
		!slices.Equal(l.Workflows, []string{"auto", "mine", "talk"}) {
		t.Errorf("the listing names the workflows %v, and the directives %+v", l.Workflows, l.Directives)
	}

	// A workflow that is not there starts nothing, and the refusal says
	// where it was named.
	dir := filepath.Dir(mine)
	for where, req := range map[string]api.NewRequest{
		"": {Dir: c.work, Workflow: "none-such"},
		"the cube's cube.toml or subscriptions.toml: ": {Dir: c.work},
		"the header of the area beta: ":                {Area: "beta"},
	} {
		c.uses("workflow = \"none-such\"\n")
		c.area("beta", "description = \"The beta client\"\nprojects = [\""+project+"/beta\"]\nworkflow = \"none-such\"", "")
		mkdir(t, project, "beta")
		req.Words = "work"
		want := where + "there is no workflow none-such: there are auto, mine, talk. A workflow of your own is a file NAME.md in " + dir
		if code, why := c.refused("block:queen", "/v1/new", req); code != http.StatusBadRequest || why != want {
			t.Errorf("a workflow that is not there, named in %q, answered %d: %s\nwant: %s", where, code, why, want)
		}
	}
	// So does one whose file cannot be read.
	c.workflow("mine", "+++\nquestions = \"aloud\"\n+++\n")
	if code, why := c.refused("block:queen", "/v1/new", api.NewRequest{Words: "work", Dir: c.work, Workflow: "mine"}); code != http.StatusBadRequest ||
		why != mine+`: questions is "aloud", and not reply or inbox` {
		t.Errorf("a workflow that cannot be read answered %d: %s", code, why)
	}
}

func TestTheBriefTellsADroneItsWorkflow(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	const (
		inReply = "- A question for the Queen goes in your reply: ask it there, with the options and what you recommend, and end your turn. " +
			"Her inbox then shows that you wait for her words"
		inInbox = "- A question only the Queen can settle goes to her inbox: `borg ask queen TEXT`."
		title   = "Its first line is its title there: one short line of plain words that says what you ask."
	)
	check := func(what, brief string, has, lacks []string) {
		t.Helper()
		for _, want := range has {
			if !strings.Contains(brief, want) {
				t.Errorf("the brief of %s lacks %q:\n%s", what, want, brief)
			}
		}
		for _, not := range lacks {
			if strings.Contains(brief, not) {
				t.Errorf("the brief of %s has %q:\n%s", what, not, brief)
			}
		}
	}

	// A drone that talks the work through asks in its reply.
	talk := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowTalk})
	check("a directive that follows talk", c.brief(talk.RexBlock),
		[]string{"\n## The workflow talk\n\nThis is how the Queen has her directives of this kind done, in her words. Where it differs from what stands above, it holds.\n\n" +
			"Talk the work through with the Queen before you build.\n", "Until she accepts your plan, change no files and have none changed.", inReply, title},
		[]string{inInbox, "Say it in your reply as well"})
	// One that goes ahead asks in her inbox.
	auto := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowAuto})
	check("a directive that follows auto", c.brief(auto.RexBlock),
		[]string{"\n## The workflow auto\n", "Go ahead with what the Queen's words ask for, without waiting for her word first.", inInbox, title,
			"Say it in your reply as well; she answers in either place."},
		[]string{inReply, "Talk the work through"})

	// A file of hers takes the place of the one that is built in, and is
	// read for each brief.
	c.workflow("talk", "+++\nquestions = \"inbox\"\n+++\n\nPlan on paper first.\n\n")
	check("a directive whose workflow she wrote", c.brief(talk.RexBlock),
		[]string{"\n## The workflow talk\n", "it holds.\n\nPlan on paper first.\n\n## ", inInbox},
		[]string{inReply, "Talk the work through"})
	c.workflow("talk", "+++\nquestions = \"reply\"\n+++\n")
	check("a directive whose workflow says nothing to the drone", c.brief(talk.RexBlock), []string{inReply}, []string{"## The workflow"})

	// A drone that a drone asked for answers to that drone, and is told no
	// workflow.
	child := c.request(talk.RexBlock, "alpha", home.WorkspaceNone, "look at alpha")
	check("a requested directive", c.brief(child.RexBlock), nil, []string{"## The workflow", inReply, inInbox})

	// A workflow that can no longer be read leaves the brief without it.
	c.workflow("talk", "no header")
	check("a directive whose workflow cannot be read", c.brief(talk.RexBlock), []string{inInbox}, []string{"## The workflow", inReply})
	// So does a directive that names none.
	if _, err := c.srv.Home.UpdateDirective(auto.Directive, "no workflow", func(d *home.Directive) { d.Workflow = "" }); err != nil {
		t.Fatal(err)
	}
	check("a directive without a workflow", c.brief(auto.RexBlock), []string{inInbox}, []string{"## The workflow", inReply})
}

func TestADroneThatWaitsForTheQueensWordsIsInHerInbox(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowTalk})
	block := top.RexBlock
	waits := func(what string, want bool) {
		t.Helper()
		turns := c.turns()
		switch {
		case !want && len(turns) > 0:
			t.Errorf("%s, the inbox says that a drone waits for her words: %+v", what, turns)
		case want && (len(turns) != 1 || turns[0].Drone != "drone-1" || turns[0].Directive != top.Directive || turns[0].Title != "drone-1 waits for your words"):
			t.Errorf("%s, the inbox has %+v, want one item that says drone-1 waits for her words", what, c.items())
		}
	}

	// While the drone works, nothing is told. At rest with nothing under
	// way, it waits for her, and is told of once.
	c.prompt(block, FirstPrompt)
	waits("while the drone works", false)
	c.endTurn(block)
	waits("with the drone at rest", true)
	c.srv.watchTurns("")
	waits("on a second look", true)
	if items := c.items(); len(items) != 1 || !strings.Contains(items[0].Body, "Your words there, or as the answer to this item, set it to work.") {
		t.Errorf("the inbox has %+v", items)
	}
	// Her words in its terminal take the item away.
	c.prompt(block, "Tell me more.")
	waits("after she spoke to the drone", false)

	// While she is in its terminal she sees that it waits. The item comes
	// when she leaves.
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: block}, nil)
	c.endTurn(block)
	c.srv.background.Wait()
	waits("while she is in the drone's terminal", false)
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{}, nil)
	c.srv.background.Wait()
	waits("after she left the drone's terminal", true)

	// What she answers the item with reaches the drone as her words.
	item := c.turns()[0]
	if code, why := c.refused("block:queen", "/v1/answer", api.AnswerRequest{ID: item.ID}); code != http.StatusBadRequest ||
		!strings.Contains(why, "a drone waits for your words: say them, here or in its terminal") {
		t.Errorf("an answer without words answered %d: %s", code, why)
	}
	if text, code := c.answer(item.ID, "", "Keep the old URL."); code != http.StatusOK || text != "Answered. drone-1 gets it as mail." {
		t.Errorf("her words for the drone answered %d: %s", code, text)
	}
	waits("after she answered the item", false)
	if mail := c.prompt(block, WakeLine); !strings.Contains(mail, "\n--- the Queen says, from her inbox\n\nKeep the old URL.\n") {
		t.Errorf("the drone got the mail:\n%s", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, "Keep the old URL.") {
		t.Errorf("her words are not in directive.md:\n%s", words)
	}

	// A request that a drone holds is under way, and so is its report on
	// the way to the drone. Once the drone has it and rests, it waits for
	// her.
	child := c.request(block, "alpha", home.WorkspaceNone, "look at alpha")
	c.endTurn(block)
	waits("with a request out", false)
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: block}, nil)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "alpha is fine"}, nil)
	c.settle()
	c.srv.watchTurns("")
	waits("with mail that waits for the drone", false)
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{}, nil)
	c.srv.background.Wait()
	waits("with the drone woken for its mail", false)
	c.prompt(block, WakeLine)
	c.endTurn(block)
	waits("with the request delivered", true)

	// A question of its own in her inbox is what waits for her.
	c.prompt(block, WakeLine)
	var asked api.Asked
	c.must(block, "POST", "/v1/ask", api.AskRequest{Target: "queen", Text: "Which URL?"}, &asked)
	c.endTurn(block)
	if items := c.items(); len(items) != 1 || items[0].ID != asked.Item {
		t.Errorf("with a question of the drone's in her inbox, it has %+v", items)
	}
	c.answer(asked.Item, "", "The old one.")
	c.prompt(block, WakeLine)

	// A question to a drone is under way until that drone has it and
	// rests without an answer.
	other := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowAuto})
	c.prompt(other.RexBlock, FirstPrompt)
	c.srv.AskWait = 10 * time.Millisecond
	if a := <-c.ask(block, other.Drone, "What do you know?"); a.Answered {
		t.Fatalf("the question was answered: %+v", a)
	}
	c.endTurn(block)
	waits("with a question on its way to a drone", false)
	if mail := c.endTurn(other.RexBlock); !strings.Contains(mail, "What do you know?") {
		t.Errorf("the other drone got the mail:\n%s", mail)
	}
	waits("with a question that a drone works on", false)
	// The drone that leaves the question open is told of at the end of
	// its turn, and the one that asked with the vinculum's next look.
	c.endTurn(other.RexBlock)
	if turns := c.turns(); len(turns) != 1 || turns[0].Drone != other.Drone {
		t.Errorf("with the question left open, the inbox says of %+v that they wait", turns)
	}
	c.srv.watchTurns("")
	if turns := c.turns(); len(turns) != 2 {
		t.Errorf("with two drones at rest, one with a question it left open, the inbox says of %+v that they wait", turns)
	}
	if text, code := c.close("block:queen", other.Directive); code != http.StatusOK {
		t.Fatalf("closing the other directive answered %d: %s", code, text)
	}
	waits("after the other directive is closed", true)

	// The drone of a request answers to a drone, and never waits for her.
	c.prompt(block, "Go on.")
	held := c.request(block, "beta", home.WorkspaceNone, "look at beta")
	c.firstTurn(held.RexBlock)
	waits("with the drone of a request at rest", false)

	// A drone that has reported has its result in her inbox.
	c.must(held.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "beta is fine"}, nil)
	c.must(block, "POST", "/v1/report", api.ReportRequest{Text: "all is fine"}, nil)
	c.endTurn(block)
	c.settle()
	c.srv.watchTurns("")
	waits("after the drone's report", false)
	if items := c.items(); len(items) != 1 || items[0].Kind != store.ItemResult {
		t.Errorf("after the report the inbox has %+v", items)
	}
}

func TestADroneWithSomethingUnderWayDoesNotWaitForTheQueen(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.srv.AskWait = 20 * time.Millisecond
	ctx := context.Background()
	step := "until [ -e gate ]; do sleep 0.02; done; echo it ended"
	top := c.new(api.NewRequest{Grants: []string{"run:" + step}})
	block := top.RexBlock
	waits := func(what string, want int) {
		t.Helper()
		if turns := c.turns(); len(turns) != want {
			t.Errorf("%s, the inbox says of %d drones that they wait for her words: %+v", what, len(turns), c.items())
		}
	}

	// A step that the vinculum performs under a grant is under way until
	// the drone has what became of it.
	c.prompt(block, FirstPrompt)
	if acted := c.act(block, api.ActRequest{Action: "run", Command: step}); acted.Done {
		t.Fatalf("the step answered %+v", acted)
	}
	c.endTurn(block)
	waits("with a step that runs", 0)
	write(t, filepath.Join(c.work, "gate"), "")
	c.srv.background.Wait()
	c.srv.watchTurns("")
	waits("with what became of the step on its way", 0)
	if mail := c.prompt(block, WakeLine); !strings.Contains(mail, "it ended") {
		t.Errorf("the drone was told of its step:\n%s", mail)
	}
	c.endTurn(block)
	waits("with the step over", 1)

	// Mail wakes a drone that waits, and it waits for her no longer.
	other := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowAuto})
	c.prompt(other.RexBlock, FirstPrompt)
	<-c.ask(other.RexBlock, top.Drone, "What do you know?")
	c.settle()
	if typed := c.rex.typed(block); len(typed) == 0 || typed[len(typed)-1] != WakeLine {
		t.Errorf("the drone was not woken for its mail: %q", typed)
	}
	waits("with the drone woken for its mail", 0)
	c.prompt(block, WakeLine)
	if text, code := c.close("block:queen", other.Directive); code != http.StatusOK {
		t.Fatalf("closing the other directive answered %d: %s", code, text)
	}

	// A request is under way while its drone works. A drone that rests
	// without a report has left it open, and the item names the request.
	child := c.request(block, "alpha", home.WorkspaceNone, "look at alpha")
	c.endTurn(block)
	waits("with a request that a drone works on", 0)
	// While she is in the terminal of the request's drone, none comes.
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: child.RexBlock}, nil)
	c.firstTurn(child.RexBlock)
	waits("with the Queen in the terminal of the request's drone", 0)
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{}, nil)
	c.srv.background.Wait()
	waits("with a request whose drone rests", 1)
	item := c.turns()[0]
	if item.Drone != top.Drone ||
		!strings.Contains(item.Body, " Its request "+child.Directive+" is open, and "+child.Drone+", which holds it, rests without a report. ") {
		t.Errorf("the item is %+v", item)
	}
	// One that is there stays while she looks in.
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: child.RexBlock}, nil)
	c.srv.background.Wait()
	c.srv.watchTurns("")
	c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{}, nil)
	c.srv.background.Wait()
	if turns := c.turns(); len(turns) != 1 || turns[0].ID != item.ID {
		t.Errorf("after she looked into the terminal of the request's drone, the inbox has %+v, want item %d", c.items(), item.ID)
	}
	c.prompt(child.RexBlock, WakeLine)
	waits("with the request's drone at work again", 0)
	c.endTurn(child.RexBlock)
	waits("at the end of the turn of the request's drone", 1)
	c.prompt(child.RexBlock, WakeLine)

	// What is under way for the drone of a request is under way for the
	// drone that asked for it. A request whose drone has ended sets
	// nobody to work.
	below := c.request(child.RexBlock, "beta", home.WorkspaceNone, "look at beta")
	c.endTurn(child.RexBlock)
	waits("with a request below the request", 0)
	c.rex.Close(ctx, "", below.RexBlock)
	if err := c.srv.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	c.srv.watchTurns("")
	waits("with the drone of the request below ended", 1)

	// The drone of a request that has reported works for its asker no
	// longer.
	c.prompt(child.RexBlock, WakeLine)
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "alpha is fine"}, nil)
	c.endTurn(child.RexBlock)
	c.settle()
	c.prompt(block, WakeLine)
	c.endTurn(block)
	waits("with the request delivered", 1)
	item = c.turns()[0]
	c.prompt(child.RexBlock, WakeLine)
	if turns := c.turns(); len(turns) != 1 || turns[0].ID != item.ID {
		t.Errorf("with the drone of a delivered request at work, the inbox has %+v, want item %d", c.items(), item.ID)
	}
}

func TestADroneWithWorkInTheBackgroundDoesNotWaitForTheQueen(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	advance := c.clock()
	c.srv.PresenceFor = time.Hour
	const notice = "<task-notification>\n<summary>Background command finished</summary>\n</task-notification>"
	top := c.new(api.NewRequest{})
	block := top.RexBlock
	endWith := func(block string, tasks ...string) {
		t.Helper()
		var named []string
		for _, id := range tasks {
			named = append(named, `{"id":"`+id+`","type":"shell","status":"running"}`)
		}
		if out := c.hook(block, "stop", `{"background_tasks":[`+strings.Join(named, ",")+`]}`); out != "" {
			t.Fatalf("the stop hook printed %q", out)
		}
	}
	waits := func(what string, want int) {
		t.Helper()
		c.srv.watchTurns("")
		if turns := c.turns(); len(turns) != want {
			t.Errorf("%s, the inbox says of %d drones that they wait for her words: %+v", what, len(turns), c.items())
		}
	}

	// The drone goes on when the work reports back, and waits for her at
	// the end of that turn.
	c.prompt(block, FirstPrompt)
	endWith(block, "suite")
	waits("with the tests in the background", 0)
	advance(5 * time.Minute)
	waits("with the tests in the background for five minutes", 0)
	c.prompt(block, notice)
	endWith(block)
	waits("with the tests over", 1)
	if body := c.turns()[0].Body; strings.Contains(body, "in the background") {
		t.Errorf("with the tests over, the item says: %s", body)
	}

	// Work that does not end, such as a server, holds the item back for a
	// while from when it was first seen, and not once more at each turn.
	c.prompt(block, "Start the server.")
	endWith(block, "server")
	waits("with a server that has just started", 0)
	advance(backgroundFor)
	waits("with a server that stays up", 1)
	if body := c.turns()[0].Body; !strings.Contains(body, "its harness has run something in the background for more than ten minutes") {
		t.Errorf("with a server that stays up, the item says: %s", body)
	}
	c.prompt(block, "Which port?")
	endWith(block, "server")
	waits("at the end of a later turn with the server up", 1)
	c.prompt(block, "Run the tests.")
	endWith(block, "server", "suite-2")
	waits("with the tests in the background beside the server", 0)
	c.prompt(block, notice)
	endWith(block)

	// The work of a request's drone is under way for the drone that asked.
	c.prompt(block, "Have alpha looked at.")
	child := c.request(block, "alpha", home.WorkspaceNone, "look at alpha")
	endWith(block)
	c.prompt(child.RexBlock, FirstPrompt)
	endWith(child.RexBlock, "suite-3")
	waits("with the tests of a request's drone in the background", 0)
	advance(backgroundFor)
	waits("with work of a request's drone that does not end", 1)
	if body := c.turns()[0].Body; !strings.Contains(body, child.Drone+", which holds it, rests without a report while its harness runs something in the background. ") {
		t.Errorf("with work of a request's drone that does not end, the item says: %s", body)
	}
}

func TestTheQueenIsWithADirectiveInTheTerminalOfADroneThatHoldsIt(t *testing.T) {
	c := newCube(t)
	top := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowTalk})
	drones, err := c.srv.Store.Drones(true)
	if err != nil {
		t.Fatal(err)
	}
	answers := store.Drone{Designation: "drone-9", Directive: top.Directive, RexBlock: "block:answers", Question: 3}
	for block, want := range map[string]bool{top.RexBlock: true, answers.RexBlock: false, "": false} {
		c.must("block:queen", "POST", "/v1/presence", api.PresenceRequest{Block: block}, nil)
		if got := c.srv.queenIn(top.Directive, append(drones, answers)); got != want {
			t.Errorf("with the Queen in %q, she is with the directive: %v", block, got)
		}
	}
}

func TestADroneNoLongerWaitsWhenItEndsOrItsDirectiveCloses(t *testing.T) {
	c := newCube(t)
	top := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowTalk})
	c.firstTurn(top.RexBlock)
	if turns := c.turns(); len(turns) != 1 {
		t.Fatalf("with the drone at rest the inbox has %+v", c.items())
	}
	// A hand over ends the drone, and the fresh one has not rested yet.
	var handed api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: top.Directive, Replace: true}, &handed)
	if turns := c.turns(); len(turns) != 0 {
		t.Errorf("after a hand over the inbox says that a drone waits: %+v", turns)
	}
	c.firstTurn(handed.RexBlock)
	if turns := c.turns(); len(turns) != 1 || turns[0].Drone != handed.Drone {
		t.Errorf("with the fresh drone at rest the inbox has %+v", c.items())
	}
	if text, code := c.close("block:queen", top.Directive); code != http.StatusOK {
		t.Fatalf("closing answered %d: %s", code, text)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("after the close the inbox has %+v", items)
	}
}

func TestTheDroneThatHoldsARequestIsItsNewestBody(t *testing.T) {
	old := store.Drone{Designation: "alpha-1", Directive: "d", Activity: store.ActivityIdle}
	fresh := store.Drone{Designation: "alpha-2", Directive: "d", Activity: store.ActivityStarting}
	answers := store.Drone{Designation: "alpha-3", Directive: "d", Activity: store.ActivityWorking, Question: 7}
	other := store.Drone{Designation: "beta-1", Directive: "e", Activity: store.ActivityIdle}
	if on, held := holderOf([]store.Drone{old, fresh, answers, other}, "d"); !held || on.Designation != "alpha-2" {
		t.Errorf("in a hand over, %+v holds the request", on)
	}
	fresh.Activity = store.ActivityRetiring
	if on, held := holderOf([]store.Drone{old, fresh, answers}, "d"); !held || on.Designation != "alpha-1" {
		t.Errorf("with the newer body retiring, %+v holds the request", on)
	}
	if on, held := holderOf([]store.Drone{fresh, answers, other}, "d"); held {
		t.Errorf("with no body that is not retiring or answering a question, %+v holds the request", on)
	}
}

func TestADirectiveThatIsItsOwnAncestorStopsTheWalkToItsTop(t *testing.T) {
	c := newCube(t)
	top := c.begin(api.NewRequest{Dir: c.work, Workflow: home.WorkflowTalk})
	if _, err := c.srv.Home.UpdateDirective(top.Directive, "a loop", func(d *home.Directive) { d.Parent = top.Directive }); err != nil {
		t.Fatal(err)
	}
	found := make(chan string, 1)
	go func() { found <- c.srv.topOf(top.Directive) }()
	select {
	case got := <-found:
		if got != top.Directive {
			t.Errorf("the top of a directive that is its own parent is %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the walk to the top of a directive that is its own parent does not end")
	}
}
