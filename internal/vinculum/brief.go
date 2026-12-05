package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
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

	b.WriteString("\n## How you work\n\n")
	if fromQueen {
		b.WriteString("- Do what the Queen's words ask for. Push back when a request is wrong or unclear.\n")
	} else {
		b.WriteString("- Do what your assignment asks for. Push back when it is wrong, unclear, or belongs elsewhere: say so in your report, or ask with `borg ask asker`.\n")
	}
	b.WriteString("- Keep the record current. After each decision, and whenever the state of the work changes, run `borg note`. " +
		"A fresh body must be able to take the work over from the record alone.\n")
	if len(areas) > 0 {
		b.WriteString("- Work that belongs to another area goes to that area: `borg request AREA --workspace W TEXT` starts a drone there. " +
			"TEXT is all it knows, so name the goal, the files, and what is already done or ruled out. " +
			"Its report arrives as mail; go on with other work meanwhile, or end your turn and you are woken.\n")
		b.WriteString("- A quick question goes to `borg ask`: to an area, to a drone by its designation")
		if !fromQueen {
			b.WriteString(", or to `asker`")
		}
		b.WriteString(". The answer is printed, or arrives as mail when it takes long.\n")
	} else if !fromQueen {
		b.WriteString("- A quick question to your asker goes to `borg ask asker`. The answer is printed, or arrives as mail when it takes long.\n")
	}
	b.WriteString("- Mail from the collective reaches you attached to a prompt or at the end of a turn. It needs no acknowledgement; act on it.\n")
	if fromQueen {
		b.WriteString("- When the request is met, run `borg report` with the result and the evidence that it is met, and tell the Queen in your reply.\n")
	} else {
		fmt.Fprintf(&b, "- When the assignment is met, run `borg report` with the result and the evidence that it is met. It goes to %s. Then end your turn.\n", d.Asker)
	}
	b.WriteString("- When your context is nearly full, or when you are asked to hand over: write what matters with `borg note`, " +
		"then run `borg handover`. A fresh body starts from the record, and this terminal closes.\n")

	if rules := workspaceRules(d); rules != "" {
		b.WriteString("\n## Your workspace\n\n" + rules)
	}

	b.WriteString(`
## Commands

    borg brief                   this brief again, with the record as it is now
    borg note TEXT               add to the record
    borg note -k decision TEXT   a decision      (also: -k state, -k open)
    borg report TEXT             the result, when the work is done
    borg handover [TEXT]         hand the directive to a fresh body
    borg mail                    fetch mail that was not handed to you
    borg reply [--to N] TEXT     answer a question from your mail
`)
	if len(areas) > 0 {
		b.WriteString(`    borg area [NAME]             the areas, or one area's rules
    borg request AREA --workspace worktree|shared|none [--name NAME] [--dir DIR] TEXT
                                 hand work to an area: in a worktree of its own taken
                                 from your branch, in the tree as it is, or changing no
                                 files. Its drone works where you work, or in the area's
                                 first project when the area does not cover your
                                 directory; --dir names another directory
    borg ask TARGET TEXT         a quick question to an area, a drone or ` + "`asker`" + `
`)
	} else if !fromQueen {
		b.WriteString("    borg ask asker TEXT          a quick question to your asker\n")
	}
	b.WriteString("\nLong text can come on standard input: `borg note <<'EOF' … EOF`.\n")

	if len(areas) > 0 {
		b.WriteString("\n## Areas\n\n" + areaLines(areas))
	}
	if d.Area != "" {
		if area, err := s.Home.Area(d.Area); err == nil && area.Body != "" {
			fmt.Fprintf(&b, "\n## The area %s\n\n%s\n", area.Name, area.Body)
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

// workspaceRules says what a requested drone may do to the files it works on.
func workspaceRules(d home.Directive) string {
	switch d.Workspace {
	case home.WorkspaceWorktree:
		return fmt.Sprintf("You work in a git worktree of your own, %s, on the branch %s. "+
			"Commit there freely with plain git, and commit everything before you report: your asker merges that branch. "+
			"Do not push, and do not touch other branches or worktrees.\n", d.Dir, d.Branch)
	case home.WorkspaceShared:
		return fmt.Sprintf("You work in the tree %s, and so do others: the drone that asked for this work, other drones, or the Queen. "+
			"Change only the files and hunks your assignment covers, and leave everything else as you find it, "+
			"also when it looks unfinished or wrong. Do not commit, stash, reset or check out: "+
			"leave your changes in the tree and name the files you changed in your report.\n", d.Dir)
	case home.WorkspaceNone:
		return "This work changes no files. Read, run and inspect what you need, and report what you find.\n"
	}
	return ""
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
		fmt.Fprintf(&b, "- %s, to the area %s (%s): %s\n", d.ID, d.Area, who, d.State)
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
	var b strings.Builder
	fmt.Fprintf(&b, "# Brief for %s\n\n", drone.Designation)
	fmt.Fprintf(&b, "You are %s, a drone in the cube %q, started to answer one question from %s.\n",
		drone.Designation, s.Cube, q.Sender)
	if drone.CloneOf != "" {
		fmt.Fprintf(&b, "You are a clone of %s: you have its conversation up to now, and it goes on with its work. "+
			"Do not continue that work.\n", drone.CloneOf)
	}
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
	case harness.EventPrompt:
		answer.Add = s.prompted(drone, h.Prompt)
	case harness.EventStop:
		answer.Continue = s.turnEnded(drone)
	}
	return api.HookResponse{Stdout: adapter.Reply(req.Event, answer)}, nil
}

// prompted handles a prompt submitted in a drone's terminal, and returns
// the mail to attach to it. Anything but the vinculum's own lines was typed
// by the Queen and is recorded as her words.
func (s *Server) prompted(drone store.Drone, prompt string) string {
	s.setActivity(drone, store.ActivityWorking)
	prompt = strings.TrimSpace(prompt)
	if prompt != "" && prompt != FirstPrompt && prompt != WakeLine {
		s.queenSaid(drone, prompt)
	}
	mail := s.take(drone, byPromptHook)
	if mail == "" && prompt == WakeLine {
		return "No mail is waiting any more. If nothing else is left to do, end your turn."
	}
	return mail
}

// queenSaid records what the Queen typed to a drone, verbatim. A delivered
// directive is open again, and the asker of a requested directive is told
// what she said.
func (s *Server) queenSaid(drone store.Drone, words string) {
	if err := s.Home.AppendWords(drone.Directive, drone.Designation, words, s.now()); err != nil {
		s.logf("record the Queen's words for %s: %v", drone.Designation, err)
		return
	}
	s.publish("words.recorded", drone.Directive, drone.Designation, "")
	if drone.Question != 0 {
		return
	}
	d, err := s.Home.Directive(drone.Directive)
	if err != nil {
		return
	}
	if d.State == home.StateDelivered {
		if _, err := s.Home.UpdateDirective(d.ID, "open again", func(d *home.Directive) { d.State = home.StateOpen }); err != nil {
			s.logf("reopen %s: %v", d.ID, err)
		}
	}
	if d.Parent != "" {
		if _, err := s.send(store.Message{
			Kind: store.KindWords, Sender: drone.Designation, FromDirective: d.ID, ToDirective: d.Parent, Body: words,
		}); err != nil {
			s.logf("pass the Queen's words on from %s: %v", drone.Designation, err)
		}
	}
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
	return ""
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
