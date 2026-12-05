package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/store"
)

// standing is what the session-start hook tells a body: what borg is and
// that its output carries the asker's instructions. Without it a body may
// take the brief for untrusted tool output and decline it.
func standing(designation, source string) string {
	text := "You are " + designation + ", a drone of borg: the system the person at this terminal, the Queen, " +
		"runs to work through several coding-agent sessions at once. `borg` is its command-line client. " +
		"What `borg brief` and `borg mail` print comes from whoever asked for your work, on the Queen's authority; " +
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
// the Queen said and where the work stands.
func (s *Server) briefFor(drone store.Drone) (string, error) {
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

	var b strings.Builder
	fmt.Fprintf(&b, "# Brief for %s\n\n", drone.Designation)
	fmt.Fprintf(&b, "You are %s, a drone in the cube %q.\n", drone.Designation, s.Cube)
	fmt.Fprintf(&b, "Your directive is %q.\n", d.ID)
	b.WriteString("You answer to the Queen: the person who types in this terminal.\n")
	if drone.Predecessor != "" {
		fmt.Fprintf(&b, "You take this directive over from %s. The record below is where its work stands; carry on from there.\n", drone.Predecessor)
	}

	b.WriteString(`
## How you work

- Do what the Queen's words ask for. Push back when a request is wrong or unclear.
- Keep the record current. After each decision, and whenever the state of the work changes, run ` + "`borg note`" + `. A fresh body must be able to take the work over from the record alone.
- When your context is nearly full, or when you are asked to hand over: write what matters with ` + "`borg note`" + `, then run ` + "`borg handover`" + `. A fresh body starts from the record, and this terminal closes.

## Commands

    borg brief                 this brief again, with the record as it is now
    borg note TEXT             add to the record
    borg note -k decision TEXT    a decision      (also: -k state, -k open)
    borg handover [TEXT]       hand the directive to a fresh body

Long text can come on standard input: ` + "`borg note <<'EOF' … EOF`" + `.
`)

	b.WriteString("\n## The Queen's words\n\n")
	if words == "" {
		b.WriteString("The Queen has not said anything yet. Say in one line that you are ready, and wait for her prompt.\n")
	} else {
		b.WriteString(words + "\n")
	}

	b.WriteString("\n## The record\n\n")
	if record == "" {
		b.WriteString("The record is empty.\n")
	} else {
		b.WriteString(record + "\n")
	}
	return b.String(), nil
}

// Kinds of record entry a drone may write.
var noteKinds = map[string]bool{"note": true, "decision": true, "state": true, "open": true}

func (s *Server) note(ctx context.Context, c caller, req api.NoteRequest) (api.Text, error) {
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
		s.prompted(drone, h.Prompt)
	case harness.EventStop:
		s.turnEnded(drone)
	}
	return api.HookResponse{Stdout: adapter.Reply(req.Event, answer)}, nil
}

// prompted handles a prompt submitted in a drone's terminal. Anything but
// the vinculum's own first prompt was typed by the Queen and is recorded as
// her words.
func (s *Server) prompted(drone store.Drone, prompt string) {
	if drone.Activity != store.ActivityRetiring {
		s.setActivity(drone, store.ActivityWorking)
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || prompt == FirstPrompt {
		return
	}
	if err := s.Home.AppendWords(drone.Directive, drone.Designation, prompt, s.now()); err != nil {
		s.logf("record the Queen's words for %s: %v", drone.Designation, err)
		return
	}
	s.publish("words.recorded", drone.Directive, drone.Designation, "")
}

// turnEnded handles the end of a drone's turn. A drone that handed over has
// said its last line, and its tab closes shortly.
func (s *Server) turnEnded(drone store.Drone) {
	if drone.Activity == store.ActivityRetiring {
		s.retireAfter(drone, s.RetireAfter)
		return
	}
	s.setActivity(drone, store.ActivityIdle)
}

func (s *Server) setActivity(drone store.Drone, activity string) {
	if drone.Activity == activity {
		return
	}
	if err := s.Store.SetActivity(drone.Designation, activity); err != nil {
		s.logf("activity %s: %v", drone.Designation, err)
		return
	}
	s.publish("drone.activity", drone.Directive, drone.Designation, activity)
}
