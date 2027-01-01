package vinculum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/policy"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// addItem puts an item in the Queen's inbox.
func (s *Server) addItem(i store.Item) (store.Item, error) {
	i.CreatedAt = s.now()
	i, err := s.Store.AddItem(i)
	if err != nil {
		return i, err
	}
	s.publish("inbox.added", i.Directive, i.Drone, fmt.Sprint(i.ID))
	s.logf("inbox item %d, %s for %s: %s", i.ID, i.Kind, i.Directive, i.Title)
	return i, nil
}

// closeItem closes an inbox item, and reports whether it was open until now.
func (s *Server) closeItem(i store.Item, verdict, answer string) bool {
	closed, err := s.Store.CloseItem(i.ID, verdict, answer, s.now())
	if err != nil {
		s.logf("close the inbox item %d: %v", i.ID, err)
	}
	if closed {
		s.publish("inbox.closed", i.Directive, i.Drone, fmt.Sprint(i.ID))
	}
	return closed
}

// notice puts an item in the inbox that tells the Queen of a state, unless
// one of its kind is open for the drone already. still reports whether the
// state holds; it is asked when no drop can come in between.
func (s *Server) notice(kind, directive, drone, title, body string, still func() bool) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	open, err := s.Store.OpenItems(directive)
	if err != nil {
		s.logf("inbox: %v", err)
		return
	}
	for _, i := range open {
		if i.Kind == kind && i.Drone == drone {
			return
		}
	}
	if !still() {
		return
	}
	if _, err := s.addItem(store.Item{Kind: kind, Directive: directive, Drone: drone, Title: title, Body: body}); err != nil {
		s.logf("inbox: %v", err)
	}
}

// drop closes a directive's open items of the given kinds as moot: what they
// were about is over. With a drone named, only that drone's items.
func (s *Server) drop(directive, drone, why string, kinds ...string) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	open, err := s.Store.OpenItems(directive)
	if err != nil {
		s.logf("inbox: %v", err)
		return
	}
	for _, i := range open {
		if slices.Contains(kinds, i.Kind) && (drone == "" || i.Drone == drone) {
			s.closeItem(i, store.VerdictMoot, why)
		}
	}
}

// watchBlocked tells of the drones that do not go on by themselves. One that
// waits for a person in its terminal, such as at a harness's own dialog, is
// in the inbox while it waits. An error that a drone's harness reports is
// told once while it stands, to whoever the drone answers to; a body that is
// retiring answers to nobody any more.
func (s *Server) watchBlocked(ctx context.Context) {
	drones, err := s.Store.Drones(true)
	if err != nil {
		return
	}
	for _, d := range drones {
		if d.RexBlock == "" || !s.linked(d.Host) {
			continue
		}
		status, err := s.rex(d.Host).Status(ctx, d.RexSession, d.RexBlock)
		if err != nil {
			continue
		}
		still := func() bool {
			live, err := s.Store.DroneByBlock(d.RexBlock)
			return err == nil && live.Designation == d.Designation
		}
		state := status.State
		s.mailMu.Lock()
		if state != rex.StatusBlocked && (state != rex.StatusError || d.Activity == store.ActivityRetiring || s.errorHeld[d.Designation]) {
			state = ""
		}
		was := s.halted[d.Designation]
		if state == "" {
			delete(s.halted, d.Designation)
		} else {
			if s.halted == nil {
				s.halted = map[string]string{}
			}
			s.halted[d.Designation] = state
		}
		s.mailMu.Unlock()
		if state == "" || was != "" && was != state {
			s.drop(d.Directive, d.Designation, "it no longer waits for that", store.ItemBlocked)
		}
		switch {
		case state == rex.StatusBlocked:
			what := status.Msg
			if what == "" {
				what = "its harness asks something"
			}
			s.notice(store.ItemBlocked, d.Directive, d.Designation,
				d.Designation+" waits for you in its terminal: "+firstLine(what, 80),
				"The drone cannot go on until someone answers in its terminal. Its harness says: "+what, still)
		case state == rex.StatusError && was != state:
			s.harnessFailed(d, status.Msg, still)
		}
	}
}

// harnessFailed tells whoever a drone answers to that its harness reported
// an error: the drone that waits for its answer, the drone that requested
// its directive, or the Queen.
func (s *Server) harnessFailed(d store.Drone, says string, still func() bool) {
	s.logf("the harness of %s reported an error", d.Designation)
	if d.Question != 0 {
		s.answerAndRetire(d, "got an error from its harness")
		return
	}
	if says != "" {
		says = " It says: " + says
	}
	asker := ""
	if dir, err := s.Home.Directive(d.Directive); err == nil {
		asker = dir.Parent
	}
	if asker == "" {
		s.notice(store.ItemBlocked, d.Directive, d.Designation,
			"the harness of "+d.Designation+" reported an error",
			"Its terminal shows what went wrong."+says+
				" In that state the drone is not woken for its mail, and it may not go on until someone prompts it there.", still)
		return
	}
	if !still() {
		return
	}
	s.tell(asker, 0, fmt.Sprintf("The harness of %s, the drone of your request %s, reported an error.%s "+
		"In that state a drone is not woken for its mail, and it may not go on by itself. "+
		"What went wrong shows in its terminal, where only the Queen can look. "+
		"Close the request with `borg close %s` and request the work again, or tell whoever you answer to that it waits.",
		d.Designation, d.Directive, says, d.Directive))
}

// backgroundFor is how long work that a drone's harness runs in the
// background counts as under way. Most of it ends sooner; a server that
// stays up never does, and must not keep the drone's words from the Queen.
const backgroundFor = 10 * time.Minute

// atRest reports whether a drone has ended its turn and its harness runs
// nothing in the background that counts as under way.
func (s *Server) atRest(d store.Drone) bool {
	if d.Activity != store.ActivityIdle {
		return false
	}
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	for _, since := range s.inBackground[d.Designation] {
		if s.now().Sub(since) < backgroundFor {
			return false
		}
	}
	return true
}

// runsInBackground reports whether a drone's harness ran anything in the
// background when the drone's last turn ended.
func (s *Server) runsInBackground(designation string) bool {
	s.mailMu.Lock()
	defer s.mailMu.Unlock()
	return len(s.inBackground[designation]) > 0
}

// watchTurns tells the Queen of the drones that wait for her words: each
// one that holds an open directive she started and rests with nothing under
// way that would set it to work again. It is in her inbox from when she is
// in none of the terminals of the directive and its requests until it works
// again, and what was told of a drone that waits no longer is taken back. With only, it looks at the drones of
// that directive alone.
func (s *Server) watchTurns(only string) {
	// One look at a time, each at what holds when it begins: a look that
	// began while a drone worked does not take back what the look at the
	// end of its turn told.
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	drones, err := s.Store.Drones(true)
	if err != nil {
		return
	}
	var directives []home.Directive
	for _, drone := range drones {
		if drone.Question != 0 || only != "" && drone.Directive != only {
			continue
		}
		d, err := s.Home.Directive(drone.Directive)
		if err != nil || d.Parent != "" {
			continue
		}
		waits := s.atRest(drone) && d.State == home.StateOpen
		if waits {
			if directives == nil {
				if directives, err = s.Home.Directives(); err != nil {
					return
				}
			}
			waits = s.nothingOut(d, drones, directives)
		}
		switch {
		case !waits:
			s.drop(d.ID, drone.Designation, "it no longer waits for your words", store.ItemTurn)
		case !s.queenIn(d.ID, drones):
			body := "It ended its turn, and nothing is under way that would set it to work again: "
			if s.runsInBackground(drone.Designation) {
				body = "It ended its turn, and its harness has run something in the background for more than ten minutes, such as a server. " +
					"Nothing else is under way that would set it to work again: "
			}
			body += "no drone works on a request or a question of its own, no step of its own runs, and nothing else of its directive is in your inbox."
			for _, child := range directives {
				if on, held := holderOf(drones, child.ID); held && child.Parent == d.ID && child.State == home.StateOpen {
					body += fmt.Sprintf(" Its request %s is open, and %s, which holds it, rests without a report", child.ID, on.Designation)
					if s.runsInBackground(on.Designation) {
						body += " while its harness runs something in the background"
					}
					body += "."
				}
			}
			s.notice(store.ItemTurn, d.ID, drone.Designation,
				drone.Designation+" waits for your words",
				body+" What it said last stands in its terminal. Your words there, or as the answer to this item, set it to work.",
				func() bool {
					now, err := s.Store.Drone(drone.Designation)
					if err != nil || now.State != store.StateLive || !s.atRest(now) {
						return false
					}
					waiting, err := s.wakeful(d.ID)
					return err == nil && waiting == 0
				})
		}
	}
}

// holderOf returns the one of the live drones, in the order they started,
// that holds a directive, as Store.Holder does.
func holderOf(drones []store.Drone, directive string) (store.Drone, bool) {
	for i := len(drones) - 1; i >= 0; i-- {
		if dr := drones[i]; dr.Directive == directive && dr.Question == 0 && dr.Activity != store.ActivityRetiring {
			return dr, true
		}
	}
	return store.Drone{}, false
}

// topOf returns the directive the Queen started that a directive was
// requested under; the directive itself where that cannot be read.
func (s *Server) topOf(directive string) string {
	d, err := s.Home.Directive(directive)
	if err != nil {
		return directive
	}
	top, _, err := s.top(d)
	if err != nil {
		return directive
	}
	return top.ID
}

// openUnder returns the directive the Queen started that an open request
// was requested under, through requests that are all open: the one whose
// drone waits while the request is under way. It is "" for any other
// directive.
func (s *Server) openUnder(directive string) string {
	for depth := 0; depth <= 100; depth++ {
		d, err := s.Home.Directive(directive)
		switch {
		case err != nil || d.State != home.StateOpen:
			return ""
		case d.Parent == "" && depth > 0:
			return d.ID
		case d.Parent == "":
			return ""
		}
		directive = d.Parent
	}
	return ""
}

// queenIn reports whether the Queen is in the terminal of one of the live
// drones that hold a directive she started, or one requested under it.
func (s *Server) queenIn(top string, drones []store.Drone) bool {
	at, when, err := s.Store.Presence()
	if err != nil || at == "" || s.now().Sub(when) >= s.PresenceFor {
		return false
	}
	i := slices.IndexFunc(drones, func(dr store.Drone) bool { return dr.RexBlock == at && dr.Question == 0 })
	return i >= 0 && s.topOf(drones[i].Directive) == top
}

// nothingOut reports whether nothing is under way that would set the drone
// of a directive to work again: no mail for it, no request of its own whose
// drone works or has something under way itself, no question of its own
// that a drone has yet to answer, no step of its own that still runs, no
// setup of its worktree, and nothing else of the directive in her inbox.
// drones are the live ones.
func (s *Server) nothingOut(d home.Directive, drones []store.Drone, directives []home.Directive) bool {
	if waiting, err := s.wakeful(d.ID); err != nil || waiting > 0 {
		return false
	}
	items, err := s.Store.OpenItems(d.ID)
	if err != nil || slices.ContainsFunc(items, func(i store.Item) bool { return i.Kind != store.ItemTurn }) {
		return false
	}
	s.setupMu.Lock()
	_, settingUp := s.settingUp[d.ID]
	s.setupMu.Unlock()
	s.inboxMu.Lock()
	stepping := s.stepping[d.ID] > 0
	s.inboxMu.Unlock()
	if settingUp || stepping {
		return false
	}
	for _, child := range directives {
		if child.Parent != d.ID || child.State != home.StateOpen {
			continue
		}
		// A drone that holds a request and rests with nothing under way
		// has left it open.
		if on, held := holderOf(drones, child.ID); held && (!s.atRest(on) || !s.nothingOut(child, drones, directives)) {
			return false
		}
	}
	asked, err := s.Store.Asked(d.ID)
	if err != nil {
		return false
	}
	for _, q := range asked {
		// A body of its own answers, or is answered for. A drone that got
		// the question and rests has left it open.
		if slices.ContainsFunc(drones, func(dr store.Drone) bool { return dr.Question == q.ID }) {
			return false
		}
		if to, held := holderOf(drones, q.ToDirective); held && (q.DeliveredAt.IsZero() || !s.atRest(to)) {
			return false
		}
	}
	return true
}

// step counts a lasting step that the vinculum performs under a grant for a
// directive's drone: by is 1 when it starts and -1 when it has ended and the
// drone is told.
func (s *Server) step(directive string, by int) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	if s.stepping == nil {
		s.stepping = map[string]int{}
	}
	if s.stepping[directive] += by; s.stepping[directive] <= 0 {
		delete(s.stepping, directive)
	}
}

func (s *Server) inbox(ctx context.Context, c caller, req api.InboxRequest) (api.Inbox, error) {
	out := api.Inbox{Cube: s.Cube, Items: []api.Item{}}
	if req.ID != 0 {
		i, err := s.item(req.ID)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, s.listedItem(i, true))
		return out, nil
	}
	items, err := s.Store.Items(!req.All)
	if err != nil {
		return out, err
	}
	for _, i := range items {
		out.Items = append(out.Items, s.listedItem(i, false))
	}
	return out, nil
}

func (s *Server) item(id int64) (store.Item, error) {
	i, err := s.Store.Item(id)
	if errors.Is(err, store.ErrNoItem) {
		return i, errorf(http.StatusNotFound, "there is no inbox item %d", id)
	}
	return i, err
}

func (s *Server) listedItem(i store.Item, full bool) api.Item {
	out := api.Item{
		ID: i.ID, Kind: i.Kind, Directive: i.Directive, Drone: i.Drone, Title: i.Title, Body: i.Body,
		Outside: i.Outside, Created: i.CreatedAt, Closed: i.ClosedAt, Verdict: i.Verdict, Answer: i.Answer,
	}
	if d, err := s.Home.Directive(i.Directive); err == nil {
		out.Area = d.Area
	}
	if full {
		out.Draft = i.Draft
		if i.Kind == store.ItemApproval {
			out.Seal = seal(i.Draft)
			inRepo(i, &out)
		}
	}
	return out
}

// inRepo sets where the changes are that the approval i shows. A step
// outside of git has none, and neither has a branch that the remote does not
// have yet, of which the draft shows the commits alone.
func inRepo(i store.Item, out *api.Item) {
	var a action
	if err := json.Unmarshal([]byte(i.Action), &a); err != nil {
		return
	}
	switch a.Kind {
	case policy.Commit, policy.Land, policy.Push, policy.PR:
		out.Repo, out.Host = a.Dir, a.Host
		if strings.Contains(i.Draft, "\ndiff --git ") {
			out.Range = a.changes()
		}
	}
}

// answerItem is the Queen's answer to an inbox item: her words for a
// question and for a drone that waits for them, accept, refuse or her words
// for an approval, accept or her words for a result and a plan. A notice is
// closed by any answer but refuse.
func (s *Server) answerItem(ctx context.Context, c caller, req api.AnswerRequest) (api.Text, error) {
	item, err := s.item(req.ID)
	if err != nil {
		return api.Text{}, err
	}
	if !item.ClosedAt.IsZero() {
		return api.Text{}, errorf(http.StatusConflict, "item %d is closed: %s", item.ID, item.Verdict)
	}
	text := strings.TrimSpace(req.Text)
	accept, refuse := req.Verdict == "accept", req.Verdict == "refuse"
	if req.Verdict != "" && !accept && !refuse {
		return api.Text{}, errorf(http.StatusBadRequest, "unknown verdict %q: use accept or refuse", req.Verdict)
	}

	switch item.Kind {
	case store.ItemQuestion, store.ItemTurn:
		// It is answered in words, whatever the first one is.
		if text = strings.TrimSpace(req.Verdict + " " + text); text == "" && item.Kind == store.ItemTurn {
			return api.Text{}, errorf(http.StatusBadRequest, "in item %d a drone waits for your words: say them, here or in its terminal", item.ID)
		} else if text == "" {
			return api.Text{}, errorf(http.StatusBadRequest, "item %d is a question: answer it in words", item.ID)
		}
		if !s.closeItem(item, store.VerdictAnswered, text) {
			return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
		}
		s.queenAnswers(item, text)
		if strings.HasPrefix(item.Title, spentTitle) {
			if fresh := s.takeOver(item.Drone, fmt.Sprintf("%s ran out of quota, and the Queen answered item %d.", item.Drone, item.ID)); fresh != "" {
				return api.Text{Text: fmt.Sprintf("Answered. %s takes the directive over from %s, and gets it as mail.", fresh, item.Drone)}, nil
			}
			return api.Text{Text: fmt.Sprintf("Answered. Still no body takes over from %s: the one that does gets it as mail.", item.Drone)}, nil
		}
		return api.Text{Text: fmt.Sprintf("Answered. %s gets it as mail.", item.Drone)}, nil

	case store.ItemApproval:
		if !accept && !refuse && text == "" {
			return api.Text{}, errorf(http.StatusBadRequest, "item %d is an approval: accept it, refuse it, or say your words, which leave it undone", item.ID)
		}
		if !s.claim(item.ID) {
			return api.Text{}, errorf(http.StatusConflict, "item %d is being carried out: what comes of it closes it", item.ID)
		}
		// An answer that came in meanwhile has closed the item, or changed
		// what it shows.
		now, err := s.item(item.ID)
		switch {
		case err != nil:
			s.release(item.ID)
			return api.Text{}, err
		case !now.ClosedAt.IsZero():
			s.release(item.ID)
			return api.Text{}, errorf(http.StatusConflict, "item %d is closed: %s", item.ID, now.Verdict)
		case accept && (now.Action != item.Action || req.Seen != "" && req.Seen != seal(now.Draft)):
			s.release(item.ID)
			return api.Text{}, errorf(http.StatusConflict,
				"what item %d would do has changed since it was shown, so nothing was done. Look at it again: borg inbox %d", item.ID, item.ID)
		}
		switch {
		case accept:
			return s.approve(item, text)
		case refuse:
			defer s.release(item.ID)
			if !s.closeItem(item, store.VerdictRefused, text) {
				return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
			}
			told := fmt.Sprintf("The Queen refused: %s. Nothing was done.", item.Title)
			if text != "" {
				told += "\n\nShe says:\n\n" + text
				s.herWords(item.Directive, item.Drone, text, false)
			}
			s.tell(item.Directive, item.ID, told)
			s.recordAction(item.Directive, item.Drone, item.Title, fmt.Sprintf("The Queen refused it (item %d).", item.ID), strings.TrimSpace("Nothing was done. "+text), nil)
			return api.Text{Text: fmt.Sprintf("Refused. %s is told.", item.Drone)}, nil
		default:
			// Her words in place of a verdict leave the step undone.
			defer s.release(item.ID)
			if !s.closeItem(item, store.VerdictAnswered, text) {
				return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
			}
			s.tell(item.Directive, item.ID, fmt.Sprintf("The Queen answered your request in words: %s. Nothing was done. "+
				"Where it still stands after what she says, ask for it again.\n\nShe says:\n\n%s", item.Title, text))
			s.recordAction(item.Directive, item.Drone, item.Title, fmt.Sprintf("The Queen answered it in words (item %d).", item.ID), "Nothing was done. "+text, nil)
			said := fmt.Sprintf("Nothing was done, and %s gets your words.", item.Drone)
			if reopened, dropped := s.herWords(item.Directive, item.Drone, text, true); reopened {
				said += fmt.Sprintf(" %s is open again", item.Directive)
				if dropped {
					said += ", and its result is out of your inbox"
				}
				said += "."
			}
			return api.Text{Text: said}, nil
		}

	case store.ItemPlan:
		switch {
		case accept:
			return s.acceptPlan(item, text)
		case text == "":
			return api.Text{}, errorf(http.StatusBadRequest, "item %d is a plan: accept it, or say what to change", item.ID)
		}
		if !s.closeItem(item, store.VerdictRefused, text) {
			return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
		}
		s.queenAnswers(item, text)
		return api.Text{Text: fmt.Sprintf("%s gets your words as mail, and puts up the plan again.", item.Drone)}, nil

	case store.ItemResult:
		switch {
		case accept:
			return s.closeTree(ctx, item.Directive, "the Queen", &item, text, false)
		case text == "":
			return api.Text{}, errorf(http.StatusBadRequest,
				"item %d is a result: accept it, which closes the directive, or say what is missing", item.ID)
		}
		if !s.closeItem(item, store.VerdictRefused, text) {
			return api.Text{}, errorf(http.StatusConflict, "item %d is closed", item.ID)
		}
		s.queenAnswers(item, text)
		return api.Text{Text: fmt.Sprintf("%s is open again, and %s gets your words as mail.", item.Directive, item.Drone)}, nil
	}

	// A notice.
	if refuse {
		return api.Text{}, errorf(http.StatusBadRequest, "item %d is a notice: there is nothing to refuse", item.ID)
	}
	s.closeItem(item, store.VerdictMoot, text)
	return api.Text{Text: "Closed."}, nil
}

// queenAnswers passes what the Queen answered to an inbox item on to the
// drone it is about, as her words.
func (s *Server) queenAnswers(item store.Item, text string) {
	// The drone knows the items it raised, and no other.
	raised := item.ID
	if item.Kind == store.ItemTurn {
		raised = 0
	}
	if _, err := s.send(store.Message{
		Kind: store.KindQueen, Sender: "Queen", ToDirective: item.Directive, ReplyTo: raised, Body: text,
	}); err != nil {
		s.logf("pass the Queen's answer to item %d on: %v", item.ID, err)
	}
	s.herWords(item.Directive, item.Drone, text, true)
}

// claim marks an approval as being answered, so that it is carried out
// once. It reports whether nobody else holds it.
func (s *Server) claim(item int64) bool {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	if s.answering[item] {
		return false
	}
	if s.answering == nil {
		s.answering = map[int64]bool{}
	}
	s.answering[item] = true
	return true
}

func (s *Server) release(item int64) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	delete(s.answering, item)
}

// approve performs the action of an approval the Queen accepted. It runs
// with the item claimed, and releases it when the action has ended.
func (s *Server) approve(item store.Item, comment string) (api.Text, error) {
	var a action
	if err := json.Unmarshal([]byte(item.Action), &a); err != nil {
		s.release(item.ID)
		return api.Text{}, fmt.Errorf("item %d holds no action: %w", item.ID, err)
	}
	how := fmt.Sprintf("Performed after the Queen accepted it (item %d).", item.ID)
	outcome, err, pending := s.performThen(a, s.AskWait, func(outcome string, err error, late bool) {
		defer s.release(item.ID)
		var stale *staleError
		if errors.As(err, &stale) {
			// She accepted something else than would happen now: the item
			// shows what would, and waits for her again.
			raw, _ := json.Marshal(stale.fresh)
			if err := s.Store.Redraft(item.ID, stale.title, stale.draft, string(raw)); err != nil {
				s.logf("item %d: %v", item.ID, err)
			}
			s.publish("inbox.changed", item.Directive, item.Drone, fmt.Sprint(item.ID))
			return
		}
		told := fmt.Sprintf("The Queen accepted: %s.\n\n", item.Title)
		verdict := store.VerdictAccepted
		var part *partError
		switch {
		case errors.As(err, &part):
			verdict = store.VerdictFailed
			told = fmt.Sprintf("The Queen accepted: %s. A part of it was done, and then it failed. Put right what stands in the way, and ask for what is left.\n\n", item.Title)
		case err != nil:
			verdict = store.VerdictFailed
			told = fmt.Sprintf("The Queen accepted: %s. But it failed, and nothing was done. Put right what stands in the way, and ask again.\n\n", item.Title)
		}
		s.closeItem(item, verdict, strings.TrimSpace(comment+"\n\n"+outcomeText(outcome, err)))
		if comment != "" {
			told += "She says:\n\n" + comment + "\n\n"
			s.herWords(item.Directive, item.Drone, comment, false)
		}
		s.tell(item.Directive, item.ID, told+outcomeText(outcome, err))
		s.recordAction(item.Directive, item.Drone, item.Title, how, outcome, err)
	})
	var stale *staleError
	switch {
	case pending:
		return api.Text{Text: fmt.Sprintf("Accepted, and still running. %s is told what comes of it, and it goes into the record.", item.Drone)}, nil
	case errors.As(err, &stale):
		return api.Text{}, errorf(http.StatusConflict,
			"what item %d would do has changed since it was shown, so nothing was done. Look at it again: borg inbox %d", item.ID, item.ID)
	case err != nil:
		return api.Text{}, errorf(http.StatusConflict, "accepted, but it failed, and %s is told: %v", item.Drone, err)
	}
	return api.Text{Text: "Accepted and done. " + outcome}, nil
}

// settle closes a question to the Queen that she answered in the drone's
// terminal. Only the drone that asked settles it, and only a question.
func (s *Server) settle(ctx context.Context, c caller, req api.SettleRequest) (api.Text, error) {
	item, err := s.item(req.ID)
	if err != nil {
		return api.Text{}, err
	}
	switch {
	case item.Directive != c.drone.Directive:
		return api.Text{}, errorf(http.StatusForbidden, "item %d is not of your directive", item.ID)
	case item.Kind != store.ItemQuestion:
		return api.Text{}, errorf(http.StatusForbidden, "item %d is no question of yours: only the Queen closes it, in her inbox", item.ID)
	case !s.closeItem(item, store.VerdictSettled, strings.TrimSpace(req.Text)):
		return api.Text{}, errorf(http.StatusConflict, "item %d is closed already", item.ID)
	}
	return api.Text{Text: fmt.Sprintf("Item %d is closed.", item.ID)}, nil
}

// askQueen puts a drone's question in the Queen's inbox. Only the drone at
// the top of a chain asks her: what a drone below cannot settle goes to its
// asker first.
func (s *Server) askQueen(asker store.Drone, d home.Directive, text string) (api.Asked, error) {
	if d.Parent != "" {
		return api.Asked{}, errorf(http.StatusBadRequest,
			"you answer to %s: put the question to it with `borg ask asker`. What it cannot settle, it takes further up.", d.Asker)
	}
	item, err := s.addItem(store.Item{
		Kind: store.ItemQuestion, Directive: d.ID, Drone: asker.Designation,
		Title: firstLine(text, 80), Body: text, Outside: asker.Outside,
	})
	if err != nil {
		return api.Asked{}, err
	}
	return api.Asked{Item: item.ID}, nil
}

// questionsToQueen tells a drone which of its questions are open in the
// Queen's inbox, when she speaks in its terminal.
func (s *Server) questionsToQueen(directive string) string {
	open, err := s.Store.OpenItems(directive)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, i := range open {
		if i.Kind == store.ItemQuestion {
			fmt.Fprintf(&b, "Your question to the Queen is open in her inbox as item %d: %s\n", i.ID, i.Title)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String() + "If what she says here answers one, close it with `borg settle N`."
}

// grant shows or changes the grants of a directive the Queen started.
func (s *Server) grant(ctx context.Context, c caller, req api.GrantRequest) (api.Text, error) {
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Text{}, err
	}
	if d.Parent != "" {
		top, _, err := s.top(d)
		if err != nil {
			return api.Text{}, err
		}
		return api.Text{}, errorf(http.StatusBadRequest, "%s was requested under %s, which holds the grants", d.ID, top.ID)
	}
	add, err := grants(req.Add)
	if err != nil {
		return api.Text{}, err
	}
	revoke, err := grants(req.Revoke)
	if err != nil {
		return api.Text{}, err
	}
	if len(add)+len(revoke) > 0 {
		d, err = s.Home.UpdateDirective(d.ID, "grants", func(d *home.Directive) {
			var kept []string
			for _, g := range append(d.Grants, add...) {
				if g, err := policy.CheckGrant(g); err == nil && !slices.Contains(revoke, g) && !slices.Contains(kept, g) {
					kept = append(kept, g)
				}
			}
			d.Grants = kept
		})
		if err != nil {
			return api.Text{}, err
		}
		s.publish("directive.grants", d.ID, "", strings.Join(d.Grants, ", "))
	}
	if len(d.Grants) == 0 {
		return api.Text{Text: d.ID + ": no grants. Every lasting step waits for you."}, nil
	}
	return api.Text{Text: d.ID + ": granted: " + strings.Join(d.Grants, ", ")}, nil
}

// grants checks grants as the Queen wrote them.
func grants(given []string) ([]string, error) {
	var out []string
	for _, g := range given {
		g, err := policy.CheckGrant(g)
		if err != nil {
			return nil, errorf(http.StatusBadRequest, "%v", err)
		}
		out = append(out, g)
	}
	return out, nil
}
