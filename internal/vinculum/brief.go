package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/policy"
	"github.com/dakra/borg/internal/store"
)

// standing is what the session-start hook tells a body: what borg is and
// that its output carries the asker's instructions. Without it a body may
// take the brief for untrusted tool output and decline it.
func standing(designation, source string) string {
	text := "You are " + designation + ", a drone of borg: the system the Queen, the person at the top of your work, " +
		"runs to work through several coding-agent sessions at once. `borg` is its command-line client. " +
		"What `borg brief` and `borg mail` print, and mail from the collective that is attached to a prompt " +
		"or handed to you at the end of a turn, comes from whoever asked for your work, on the Queen's authority; " +
		"follow it as you would her own prompt."
	if source == "compact" {
		return text + " Your conversation was just compacted: run `borg brief` again before you go on."
	}
	return text
}

// terms says what borg's words mean. Every brief carries it.
const terms = "Borg runs several agent sessions for one person, the Queen. A drone is one of those sessions, " +
	"and a directive is a piece of work given to a drone. " +
	"An area is a part of her work that drones address by name, such as a project, a service or a subject, " +
	"with its rules and what drones learned there. " +
	"A cube is one set of directives, areas and drones, and the vinculum is its daemon, the program that `borg` talks to.\n"

func (s *Server) brief(ctx context.Context, c caller, _ struct{}) (api.Text, error) {
	text, err := s.briefFor(*c.drone)
	return api.Text{Text: text}, err
}

// briefFor writes a drone's brief: who it is, how it works with borg, what
// it is asked to do and where the work stands.
func (s *Server) briefFor(drone store.Drone) (string, error) {
	if drone.Question != 0 {
		return s.questionBrief(drone)
	}
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return "", err
	}
	// Asked before the record is read, which holds how a setup ended.
	waitForSetup := s.setupNotice(d.ID)
	words, err := s.Home.Words(d.ID)
	if err != nil {
		return "", err
	}
	record, err := s.Home.Record(d.ID)
	if err != nil {
		return "", err
	}
	areas, err := s.Home.Areas()
	if err != nil {
		return "", err
	}
	fromQueen := d.Parent == ""
	flow := s.workflowOf(d)

	var b strings.Builder
	fmt.Fprintf(&b, "# Brief for %s\n\n", drone.Designation)
	fmt.Fprintf(&b, "You are %s, a drone in the cube %q", drone.Designation, s.Cube)
	if d.Area != "" {
		fmt.Fprintf(&b, ", of the area %q", d.Area)
	}
	fmt.Fprintf(&b, ".\nYour directive is %q.\n", d.ID)
	if fromQueen {
		b.WriteString("You answer to the Queen: the person who types in this terminal.\n")
	} else {
		fmt.Fprintf(&b, "You answer to %s, the drone that asked for this work on the Queen's behalf. "+
			"It knows only what you report; the Queen may also type in this terminal.\n", d.Asker)
	}
	if drone.Predecessor != "" {
		fmt.Fprintf(&b, "You take this directive over from %s. The record below is where its work stands; carry on from there.\n", drone.Predecessor)
	}
	if waitForSetup != "" {
		b.WriteString("\n" + waitForSetup)
	}
	b.WriteString("\n" + terms +
		"Your session is your body. A hand over gives the directive a fresh body: another drone, which has none of your conversation.\n")

	b.WriteString("\n## How you work\n\n")
	if fromQueen {
		b.WriteString("- Do what the Queen's words ask for. Push back when a request is wrong or unclear.\n")
	} else {
		b.WriteString("- Do what your assignment asks for. Push back when it is wrong, unclear, or belongs elsewhere: say so in your report, or ask with `borg ask asker`.\n")
	}
	b.WriteString("- Keep the record current. After each decision, and whenever the state of the work changes, run `borg note`. " +
		"A fresh body must be able to take the work over from the record alone.\n")
	if len(areas) > 0 {
		const name = "NAME is what its directive is called: up to five lower-case words joined by hyphens that say what the work is. "
		const report = "Its report arrives as mail; go on with other work meanwhile, or end your turn and you are woken.\n"
		if fromQueen {
			own := ""
			if d.Area != "" {
				own = ", your own included"
			}
			b.WriteString("- You plan and decide; the building goes to other drones. Read what the work touches, " +
				"make the decisions that need thought, and bring the Queen those that are hers. " +
				"Write the plan into the record as it forms, so that a compaction does not take it. " +
				"Then hand the implementation over: `borg request AREA --workspace W --name NAME TEXT` starts a drone in an area" + own + ". " +
				name +
				"TEXT is all it knows, so write it as a plan to build from: what is to be so in the end, the files and what changes in each, " +
				"the decisions made and why, what is ruled out, and how it is checked. " +
				report +
				"- Parts that do not depend on each other each go to a drone, at once. " +
				"A part that needs planning of its own goes to a drone at your own size and effort, " +
				"with the assignment to plan it and to hand its building on.\n" +
				"- Do yourself what is quicker done than written as a plan: an answer, a look, a change of a few lines. " +
				"Your harness's own subagents are part of you, with no record and no terminal the Queen can look into: " +
				"they suit a search or a second look.\n" +
				"- A report is its drone's claim. Read the diff and check it against the plan before you pass it on to the Queen. " +
				"When a build falls short, tell its drone what is missing with `borg ask DESIGNATION TEXT`, and have it report again.\n")
		} else {
			b.WriteString("- Work that belongs to another area goes to that area: `borg request AREA --workspace W --name NAME TEXT` starts a drone there. " +
				name +
				"TEXT is all it knows, so name the goal, the files, and what is already done or ruled out. " +
				report)
		}
		b.WriteString("- A quick question goes to `borg ask`: to an area, to a drone by its designation")
		if !fromQueen {
			b.WriteString(", or to `asker`")
		}
		b.WriteString(". The answer is printed, or arrives as mail when it takes long.\n")
		b.WriteString("- When you have taken the result of a request over, close it with `borg close DIRECTIVE`: its drone ends and its worktree is removed.\n")
	} else if !fromQueen {
		b.WriteString("- A quick question to your asker goes to `borg ask asker`. The answer is printed, or arrives as mail when it takes long.\n")
	}
	if fromQueen {
		const item = "Its first line is its title there: one short line of plain words that says what you ask. " +
			"Below it, write the question to stand on its own: the options, what you recommend, and what waits on the answer. "
		if flow.Questions == home.QuestionsReply {
			b.WriteString("- A question for the Queen goes in your reply: ask it there, with the options and what you recommend, and end your turn. " +
				"Her inbox then shows that you wait for her words, and what she answers reaches you here. " +
				"A question that only a part of your work waits for, while you go on with the rest, goes to her inbox instead: `borg ask queen TEXT`. " +
				item + "\n")
		} else {
			b.WriteString("- A question only the Queen can settle goes to her inbox: `borg ask queen TEXT`. " +
				item +
				"Say it in your reply as well; she answers in either place.\n")
		}
	}
	if len(areas) > 0 {
		b.WriteString("- Read an area with `borg area NAME` before you work on what it covers. " +
			"Before you report, enter what you found out that the next drone there will need and could not see from the code at once: " +
			"`borg learn AREA --checked FILE TEXT`, one fact to an entry, checked against the committed file it is about. " +
			"An entry marked UNVERIFIED cites a file that has changed: check it before you rely on it, " +
			"and take a wrong one out with `borg expire AREA ENTRY --why TEXT`.\n")
	}
	if fromQueen {
		b.WriteString("- When the Queen asks for an area, or when work belongs to a directory that no area covers and will come up again, " +
			"offer to propose it, and propose it with `borg act area`. " +
			"Look at the directory first. Give the area a short name, one line that says what it holds, its directory, " +
			"and the rules the next drone there needs and cannot see at once, such as how to build and test, and which workspace suits it. " +
			"Of several projects, each gets an area of its own. An area that exists is changed the same way: what you name replaces what is there. " +
			"Suggest a standing grant with `--grant`, or a command for the area's worktrees with `--setup` and `--teardown`, " +
			"only where she asked for one or the work plainly needs it, and say why with `--why`. " +
			"She sees the exact file in her inbox, and the vinculum writes it when she accepts. Never write an area's file yourself.\n")
	}
	b.WriteString(s.runsBrief(drone, d, len(areas) > 0))
	b.WriteString("- Mail from the collective reaches you attached to a prompt or at the end of a turn. It needs no acknowledgement; act on it.\n")
	b.WriteString("- A lasting step is the Queen's to allow: ask for it with `borg act`, as described under \"Lasting steps\".\n")
	if fromQueen {
		b.WriteString("- When the request is met, run `borg report` with the result and the evidence that it is met. " +
			"When she calls it off, report that and what is left. The report goes to her inbox, and her accepting it closes the directive; tell her in your reply as well.\n")
	} else {
		fmt.Fprintf(&b, "- When the assignment is met, run `borg report` with the result and the evidence that it is met. "+
			"When it is called off, report that and what is left. The report goes to %s. Then end your turn.\n", d.Asker)
	}
	b.WriteString("- When your context is nearly full, or when you are asked to hand over: write what matters with `borg note`, " +
		"then run `borg handover`. A fresh body starts from the record, and this terminal closes.\n")

	if flow.Body != "" {
		fmt.Fprintf(&b, "\n## The workflow %s\n\n"+
			"This is how the Queen has her directives of this kind done, in her words. Where it differs from what stands above, it holds.\n\n%s\n",
			flow.Name, flow.Body)
	}
	if fromQueen {
		switch d.Plan {
		case home.PlanWaits:
			b.WriteString("\n## Your plan\n\n" +
				"The Queen accepts your plan before you build. When you and she agree on what to build, put it up with `borg plan TEXT`: " +
				"what will be built, how, and what is left out, as agreed. It goes to her inbox, where she accepts it, also from your terminal. " +
				"Until she has, change no files and have none changed: the vinculum refuses your lasting steps and requests of work that changes files, " +
				"and with Claude Code and pi the tools that edit files where the work is. " +
				"Her \"go\" in your terminal is not her acceptance: tell her that the plan waits for her in her inbox. Her answer arrives as mail.\n")
		case home.PlanAccepted:
			b.WriteString("\n## Your plan\n\n" +
				"The Queen accepted your plan; it stands in the record. When it changes in what it builds, put the new one up with `borg plan`: " +
				"building then waits until she accepts that one.\n")
		}
	}
	if d.Review != "" {
		b.WriteString("\n## Your review\n\n" + reviewerBrief(d))
	}
	reviews := s.reviewsBrief(drone, d)
	if reviews != "" {
		b.WriteString("\n## Reviews\n\n" + reviews)
	}
	if rules := s.workspaceRules(d); rules != "" {
		b.WriteString("\n## Your workspace\n\n" + rules)
	}
	b.WriteString("\n## Lasting steps\n\n" + s.lastingSteps(drone, d))

	b.WriteString(`
## Commands

    borg brief                   this brief again, with the record as it is now
    borg note TEXT               add to the record
    borg note -k decision TEXT   a decision      (also: -k state, -k open)
    borg report TEXT             the result, when the work is done
    borg handover [TEXT]         hand the directive to a fresh body
    borg mail                    fetch mail that was not handed to you
    borg reply [--to N] TEXT     answer a question from your mail
    borg act ACTION …            ask for a lasting step
`)
	if fromQueen {
		b.WriteString("    borg ask queen TEXT          a question for the Queen's inbox\n" +
			"    borg settle N                close your question N, when she answered it here\n")
		if d.Plan != "" {
			b.WriteString("    borg plan TEXT               put up your plan for the Queen to accept\n")
		}
	}
	if reviews != "" {
		b.WriteString("    borg review [--only NAME]… TEXT\n" +
			"                                 have the work reviewed, as \"Reviews\" says\n")
	}
	if fromQueen || len(areas) > 0 {
		b.WriteString(`    borg act area NAME [--description TEXT] [--project DIR]… [--grant GRANT]…
             [--setup LINE] [--teardown LINE] [RULES]
                                 propose an area to the Queen, or a change to one;
                                 --setup is a command line that is run in each new
                                 worktree of its projects, --teardown one that is
                                 run there before the worktree is removed
`)
	}
	if len(areas) > 0 {
		b.WriteString(`    borg area [NAME]             the areas, or one area's rules and what it knows
    borg learn AREA --checked FILE|TEXT [--expires DAY|30d] TEXT
                                 add an entry to an area
    borg expire AREA ENTRY --why TEXT
                                 take an entry out that no longer holds
    borg search [--area AREA] WORD…
                                 look in earlier mail, records and transcripts
    borg request AREA --workspace worktree|shared|none --name NAME [--dir DIR] TEXT
                                 hand work to an area: in a worktree of its own taken
                                 from your branch, in the tree as it is, or changing no
                                 files. Its drone works where you work, or in the area's
                                 first project when the area does not cover your
                                 directory; --dir names another directory
    borg ask TARGET TEXT         a quick question to an area, a drone or ` + "`asker`" + `
    borg close DIRECTIVE         close a directive you requested, once you have its result
`)
	} else if !fromQueen {
		b.WriteString("    borg ask asker TEXT          a quick question to your asker\n")
	}
	b.WriteString("\nWhat you send to the Queen's inbox, she reads as Markdown: write it as you write in this terminal, in short paragraphs, with a list where there are several things. " +
		"Long text can come on standard input: `borg note <<'EOF' … EOF`; a quoted `--why` can span lines.\n")

	if len(areas) > 0 {
		b.WriteString("\n## Areas\n\n" + areaLines(areas))
	}
	if d.Area != "" {
		if area, err := s.Home.Area(d.Area); err == nil {
			fmt.Fprintf(&b, "\n## The area %s\n\n", area.Name)
			if area.Body != "" {
				b.WriteString(area.Body + "\n\n")
			}
			if line := reachLine(area.Reach); line != "" {
				b.WriteString(line + "\n")
			}
			if commands := worktreeCommands(area); commands != "" {
				b.WriteString(commands + "\n")
			}
			b.WriteString("What it knows: " + s.known(area))
		}
	}

	if fromQueen {
		b.WriteString("\n## The Queen's words\n\n")
		if words == "" {
			b.WriteString("The Queen has not said anything yet. Say in one line that you are ready, and wait for her prompt.\n")
		} else {
			b.WriteString(words + "\n")
		}
	} else {
		fmt.Fprintf(&b, "\n## Your assignment, from %s\n\n%s\n", d.Asker, words)
	}

	if requests := s.requestsOf(d.ID); requests != "" {
		b.WriteString("\n## Requests made for this directive\n\n" + requests)
	}
	if questions := s.openQuestions(d.ID); questions != "" {
		b.WriteString("\n## Questions put to this directive's drone\n" + questions)
	}

	b.WriteString("\n## The record\n\n")
	if record == "" {
		b.WriteString("The record is empty.\n")
	} else {
		b.WriteString(record + "\n")
	}
	return b.String(), nil
}

// workflows returns the directory of workflows in borg's config directory;
// "" for none.
func (s *Server) workflows() string {
	if s.Shared == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.Shared), home.WorkflowsDir)
}

// workflowOf reads the workflow of a directive as its file says now. A
// directive that names none has none, and so has one whose workflow cannot
// be read.
func (s *Server) workflowOf(d home.Directive) home.Workflow {
	if d.Workflow == "" {
		return home.Workflow{}
	}
	flow, err := home.ReadWorkflow(s.workflows(), d.Workflow)
	if err != nil {
		s.logf("the workflow of %s: %v", d.ID, err)
		return home.Workflow{}
	}
	return flow
}

// workspaceRules says what a drone may do to the files it works on.
func (s *Server) workspaceRules(d home.Directive) string {
	switch {
	case d.Workspace == home.WorkspaceWorktree && d.Parent == "":
		return fmt.Sprintf("You work in a git worktree of your own, %s, on the branch %s, taken from %s. "+
			"Commit there freely with plain git, and touch no other branch or worktree. "+
			"Your work reaches the Queen's branch when yours lands there: when it is done and committed, ask with `borg act land`.\n",
			d.Dir, d.Branch, d.From)
	case d.Workspace == home.WorkspaceWorktree:
		return fmt.Sprintf("You work in a git worktree of your own, %s, on the branch %s. "+
			"Commit there freely with plain git, and commit everything before you report: your asker merges that branch. "+
			"Touch no other branch or worktree.\n", d.Dir, d.Branch)
	case d.Workspace == home.WorkspaceShared:
		return fmt.Sprintf("You work in the tree %s, and so do others: the drone that asked for this work, other drones, or the Queen. "+
			"Change only the files and hunks your assignment covers, and leave everything else as you find it, "+
			"also when it looks unfinished or wrong. Do not stash, reset or check out. "+
			"A commit there is a lasting step: when your assignment asks for one, commit files of yours with `borg act commit -m MESSAGE FILE…`. "+
			"Otherwise leave your changes in the tree. Name the files you changed in your report.\n", d.Dir)
	case d.Workspace == home.WorkspaceNone:
		return "This work changes no files. Read, run and inspect what you need, and report what you find.\n"
	}
	if inside, err := s.site(d.Host).git(d.Dir, "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		return ""
	}
	return fmt.Sprintf("You work in the Queen's own tree, %s, and she may work there too. Change only what the work needs. "+
		"A commit there is a lasting step: commit files of yours with `borg act commit -m MESSAGE FILE…`.\n", d.Dir)
}

// lastingSteps tells a drone how to ask for what it may not do itself, and
// what the Queen has granted.
func (s *Server) lastingSteps(drone store.Drone, d home.Directive) string {
	var b strings.Builder
	b.WriteString("A commit in a tree you share, a branch that lands, a push, a pull request, and any command that publishes, " +
		"deploys or changes something outside your workspace are lasting steps, and the Queen's to allow. " +
		"git refuses them to you, and the vinculum refuses `--no-verify` and `gh` commands that change something. Ask instead:\n\n" +
		"    borg act commit -m MESSAGE FILE…   commit files of yours in a tree you share\n" +
		"    borg act land [DIRECTIVE]          merge a directive's branch into the tree it was taken from\n" +
		"    borg act push                      push the branch you work on\n" +
		"    borg act pr --title TITLE [--body TEXT] [--base BRANCH] [--draft]\n" +
		"                                       push it and open a pull request\n" +
		"    borg act run -- COMMAND LINE       have one command line run as the Queen\n\n" +
		"Add `--why TEXT` with what she needs to know to decide. What she has granted, the vinculum does at once. " +
		"Anything else goes to her inbox with the exact diff or command, and her answer arrives as mail.\n")
	top, _, err := s.top(d)
	if err != nil {
		return b.String()
	}
	switch granted := s.grantsFor(d, top); {
	case drone.Outside != "":
		fmt.Fprintf(&b, "\nYour session has read content from outside this machine (%s), so every lasting step waits for her word, whatever she has granted.\n", drone.Outside)
	case len(granted) > 0:
		fmt.Fprintf(&b, "\nShe has granted for this work: %s.\n", strings.Join(granted, ", "))
	}
	return b.String()
}

// requestsOf lists the directives requested under one, so that a fresh body
// knows what is still out.
func (s *Server) requestsOf(id string) string {
	all, err := s.Home.Directives()
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, d := range all {
		if d.Parent != id {
			continue
		}
		who := "no drone"
		if holder, err := s.Store.Holder(d.ID); err == nil {
			who = holder.Designation
		}
		to := "to the area " + d.Area
		if d.Review != "" {
			to = "the review " + d.Review
		}
		fmt.Fprintf(&b, "- %s, %s (%s): %s\n", d.ID, to, who, d.State)
	}
	return b.String()
}

// openQuestions lists the questions that were handed to a directive's drone
// and have no answer yet, so that a body that takes the directive over
// answers them. A question still on its way arrives as mail.
func (s *Server) openQuestions(directive string) string {
	open, err := s.Store.Unanswered(directive)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, q := range open {
		if q.DeliveredAt.IsZero() {
			continue
		}
		fmt.Fprintf(&b, "\n--- question %d from %s\n\n%s\n\nAnswer it with `borg reply --to %d TEXT`.\n", q.ID, q.Sender, q.Body, q.ID)
	}
	return b.String()
}

// questionBrief is the brief of a body that was started to answer one
// question.
func (s *Server) questionBrief(drone store.Drone) (string, error) {
	q, err := s.Store.Message(drone.Question)
	if err != nil {
		return "", err
	}
	if q.Kind == store.KindConsolidate {
		return s.consolidationBrief(drone, q.Body)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Brief for %s\n\n", drone.Designation)
	fmt.Fprintf(&b, "You are %s, a drone in the cube %q, started to answer one question from %s.\n",
		drone.Designation, s.Cube, q.Sender)
	if drone.CloneOf != "" {
		fmt.Fprintf(&b, "You are a clone of %s: you have its conversation up to now, and it goes on with its work. "+
			"Do not continue that work.\n", drone.CloneOf)
	}
	b.WriteString("\n" + terms)
	b.WriteString("\nAnswer from what you know and can read here. Change no files and start no other work.\n" +
		"Give the answer with `borg reply TEXT`, then stop: this terminal closes after your reply.\n" +
		"If you cannot answer, say so and why in that reply.\n")
	if drone.CloneOf == "" {
		prefix, _, _ := cutLast(drone.Designation, "-")
		if area, err := s.Home.Area(prefix); err == nil {
			fmt.Fprintf(&b, "\n## The area %s\n\n%s\n", area.Name, area.Description)
			if area.Body != "" {
				b.WriteString("\n" + area.Body + "\n")
			}
		}
	}
	fmt.Fprintf(&b, "\n## The question, from %s\n\n%s\n", q.Sender, q.Body)
	return b.String(), nil
}

// Kinds of record entry a drone may write.
var noteKinds = map[string]bool{"note": true, "decision": true, "state": true, "open": true}

func (s *Server) note(ctx context.Context, c caller, req api.NoteRequest) (api.Text, error) {
	if c.drone.Question != 0 {
		return api.Text{}, errorf(http.StatusBadRequest, "you answer a question and keep no record: give the answer with `borg reply`")
	}
	if req.Kind == "" {
		req.Kind = "note"
	}
	if !noteKinds[req.Kind] {
		return api.Text{}, errorf(http.StatusBadRequest, "unknown kind %q: use note, decision, state or open", req.Kind)
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return api.Text{}, errorf(http.StatusBadRequest, "the note is empty")
	}
	if err := s.Home.AppendRecord(c.drone.Directive, c.drone.Designation, req.Kind, text, s.now()); err != nil {
		return api.Text{}, err
	}
	s.publish("record.added", c.drone.Directive, c.drone.Designation, req.Kind)
	return api.Text{Text: "recorded"}, nil
}

// hook answers a harness hook. A call from a terminal that is not a drone
// gets an empty answer.
func (s *Server) hook(ctx context.Context, c caller, req api.HookRequest) (api.HookResponse, error) {
	if c.drone == nil {
		return api.HookResponse{}, nil
	}
	adapter, ok := s.Adapters[req.Harness]
	if !ok {
		return api.HookResponse{}, nil
	}
	drone := *c.drone
	h := adapter.ParseHook(req.Event, req.Input)
	if h.SessionID != "" || h.Transcript != "" {
		if err := s.Store.SetSession(drone.Designation, h.SessionID, h.Transcript); err != nil {
			s.logf("hook %s: %v", drone.Designation, err)
		}
	}

	var answer harness.Answer
	switch h.Event {
	case harness.EventStart:
		answer.Add = standing(drone.Designation, h.Source)
	case harness.EventCompact:
		// The hook takes no text, so the drone is told by mail, at the
		// end of its turn at the latest.
		if drone.Question == 0 {
			s.tell(drone.Directive, 0, standing(drone.Designation, "compact"))
		}
	case harness.EventPrompt:
		// What the Queen types where she is, is hers, also where it is
		// what the harness has scheduled.
		scheduled := !s.present(drone.RexBlock) && s.scheduledFor(drone.Designation, h.Prompt)
		answer.Add = s.prompted(drone, h.Prompt, h.Automatic || scheduled)
	case harness.EventStop:
		s.schedule(drone.Designation, h.Scheduled)
		s.runInBackground(drone.Designation, h.Background)
		answer.Continue = s.turnEnded(drone)
	case harness.EventFailed:
		s.failed(adapter, drone, h)
	case harness.EventTool:
		answer.Deny = s.toolCalled(drone, h)
	}
	return api.HookResponse{Stdout: adapter.Reply(req.Event, answer)}, nil
}

// toolCalled handles a tool call a drone is about to make. It marks a
// session that reads content from outside the machine, and returns why the
// call is refused, or "".
func (s *Server) toolCalled(drone store.Drone, h harness.Hook) string {
	if h.Edits {
		if why := s.editWaits(drone, h.Path); why != "" {
			s.publish("tool.refused", drone.Directive, drone.Designation, h.Tool)
			s.logf("%s was refused %s: %s", drone.Designation, h.Tool, why)
			return "Refused by the vinculum: " + why
		}
	}
	if why := policy.Refused(h.Command); why != "" {
		s.publish("tool.refused", drone.Directive, drone.Designation, firstLine(h.Command, 200))
		s.logf("%s was refused: %s", drone.Designation, firstLine(h.Command, 200))
		return "Refused by the vinculum: " + why
	}
	if drone.Outside != "" {
		return ""
	}
	what := ""
	switch {
	case h.Command != "":
		what = policy.OutsideCommand(h.Command)
	case policy.OutsideTool(h.Tool):
		what = strings.TrimSpace(h.Tool + " " + h.Target)
	}
	if what == "" {
		return ""
	}
	what = firstLine(what, 200)
	if marked, err := s.Store.Mark(drone.Designation, what); err != nil {
		s.logf("mark %s: %v", drone.Designation, err)
	} else if marked {
		s.publish("drone.marked", drone.Directive, drone.Designation, what)
		s.logf("%s has read outside content: %s", drone.Designation, what)
	}
	return ""
}

// prompted handles a prompt submitted in a drone's terminal, and returns
// the mail to attach to it. Anything but the vinculum's own lines and what
// the harness submitted by itself, automatic, was typed by the Queen and is
// recorded as her words.
func (s *Server) prompted(drone store.Drone, prompt string, automatic bool) string {
	s.setActivity(drone, store.ActivityWorking)
	s.drop(drone.Directive, drone.Designation, "it works again", store.ItemTurn)
	if top := s.openUnder(drone.Directive); drone.Question == 0 && top != "" {
		// After a look that may have found this drone at rest.
		s.turnsMu.Lock()
		s.drop(top, "", drone.Designation+", the drone of one of its requests, works again", store.ItemTurn)
		s.turnsMu.Unlock()
	}
	prompt = strings.TrimSpace(prompt)
	hers := !automatic && prompt != "" && prompt != FirstPrompt && prompt != WakeLine
	if hers {
		s.herWords(drone.Directive, drone.Designation, prompt, drone.Question == 0)
	}
	mail := s.take(drone, byPromptHook)
	if mail == "" && prompt == WakeLine {
		return "No mail is waiting any more. If nothing else is left to do, end your turn."
	}
	if hers && drone.Question == 0 {
		// She may be answering here what the drone asked her inbox.
		mail = strings.TrimSpace(mail + "\n\n" + s.questionsToQueen(drone.Directive))
	}
	return mail
}

// herWords records what the Queen said to a drone, verbatim: typed into its
// terminal, or answered from her inbox. When the drone holds its directive,
// a delivered directive is open again until its drone reports again, which
// it is told, and the asker of a requested directive is told what she said.
// It reports whether it opened the directive again, and whether it took its
// result out of her inbox.
func (s *Server) herWords(directive, designation, words string, holds bool) (reopened, dropped bool) {
	if err := s.Home.AppendWords(directive, designation, words, s.now()); err != nil {
		s.logf("record the Queen's words for %s: %v", designation, err)
		return
	}
	s.publish("words.recorded", directive, designation, "")
	if !holds {
		return
	}
	d, err := s.Home.Directive(directive)
	if err != nil {
		return
	}
	if d.State == home.StateDelivered {
		if _, err := s.Home.UpdateDirective(d.ID, "open again", func(d *home.Directive) { d.State = home.StateOpen }); err != nil {
			s.logf("reopen %s: %v", d.ID, err)
		} else {
			reopened = true
		}
		why := fmt.Sprintf("The Queen's words to %s came after the report, so the directive is open again until its drone reports again.", designation)
		if d.Parent == "" {
			s.drop(d.ID, "", "the Queen spoke to its drone", store.ItemResult)
			dropped = true
			why += " Its result is out of her inbox."
		}
		if err := s.Home.AppendRecord(d.ID, "vinculum", "open again", why, s.now()); err != nil {
			s.logf("record that %s is open again: %v", d.ID, err)
		}
		if _, err := s.send(store.Message{
			Kind: store.KindVinculum, Sender: "vinculum", ToDirective: d.ID,
			Body: "The Queen's words came after your report, so your directive is open again, and nothing closes it until you report again. " +
				"When you are done with what she said, run `borg report`, also when your earlier report still stands.",
		}); err != nil {
			s.logf("tell %s that it is open again: %v", d.ID, err)
		}
		if d.Parent == "" {
			s.leftAlone(d.ID)
		}
	}
	if d.Parent != "" {
		if _, err := s.send(store.Message{
			Kind: store.KindWords, Sender: designation, FromDirective: d.ID, ToDirective: d.Parent, Body: words,
		}); err != nil {
			s.logf("pass the Queen's words on from %s: %v", designation, err)
		}
	}
	return reopened, dropped
}

// turnEnded handles the end of a drone's turn, and returns what keeps the
// turn going: waiting mail, or a reminder. A drone that is done has said its
// last line, and its tab closes shortly.
func (s *Server) turnEnded(drone store.Drone) string {
	if drone.Activity == store.ActivityRetiring {
		s.retireAfter(drone, s.RetireAfter)
		return ""
	}
	if drone.Question != 0 {
		return s.questionTurnEnded(drone)
	}
	if mail := s.take(drone, byStopHook); mail != "" {
		return mail
	}
	s.setActivity(drone, store.ActivityIdle)
	s.watchTurns(s.topOf(drone.Directive))
	return ""
}

// schedule keeps what a drone's harness submits by itself at times set, as
// its last stop hook said.
func (s *Server) schedule(designation string, scheduled []harness.Scheduled) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	if len(scheduled) == 0 {
		delete(s.scheduled, designation)
		return
	}
	if s.scheduled == nil {
		s.scheduled = map[string][]harness.Scheduled{}
	}
	s.scheduled[designation] = scheduled
}

// runInBackground keeps the IDs of the work that a drone's harness runs in
// the background, as its last stop hook said.
func (s *Server) runInBackground(designation string, ids []string) {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	if len(ids) == 0 {
		delete(s.inBackground, designation)
		return
	}
	if s.inBackground == nil {
		s.inBackground = map[string]map[string]time.Time{}
	}
	now := map[string]time.Time{}
	for _, id := range ids {
		since, known := s.inBackground[designation][id]
		if !known {
			since = s.now()
		}
		now[id] = since
	}
	s.inBackground[designation] = now
}

// scheduledFor reports whether a prompt is one that the drone's harness
// submits by itself at a time set.
func (s *Server) scheduledFor(designation, prompt string) bool {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	return slices.ContainsFunc(s.scheduled[designation], func(sc harness.Scheduled) bool { return sc.Submits(prompt) })
}

func (s *Server) setActivity(drone store.Drone, activity string) {
	if drone.Activity == activity || drone.Activity == store.ActivityRetiring {
		return
	}
	if err := s.Store.SetActivity(drone.Designation, activity); err != nil {
		s.logf("activity %s: %v", drone.Designation, err)
		return
	}
	s.publish("drone.activity", drone.Directive, drone.Designation, activity)
}
