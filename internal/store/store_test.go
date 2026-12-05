package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDesignationsAreNeverReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := open(t, path)

	a, err := s.NewDrone("drone", Drone{Directive: "d1", Harness: "claude", Dir: "/w", StartedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.NewDrone("drone", Drone{Directive: "d1", Harness: "claude", Dir: "/w", StartedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if a.Designation != "drone-1" || b.Designation != "drone-2" {
		t.Fatalf("designations %q, %q", a.Designation, b.Designation)
	}
	if ended, err := s.End(b.Designation, at.Add(time.Minute)); err != nil || !ended {
		t.Fatalf("End = %v, %v", ended, err)
	}
	s.Close()

	s = open(t, path)
	c, err := s.NewDrone("infrastructure", Drone{Directive: "d2", Harness: "claude", Dir: "/w", StartedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if c.Designation != "infrastructure-3" {
		t.Fatalf("after a restart the next designation is %q, want infrastructure-3", c.Designation)
	}
}

func TestDroneLifecycle(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	d, err := s.NewDrone("drone", Drone{Directive: "d1", Harness: "claude", Model: "haiku", Dir: "/w", SessionID: "sid", Predecessor: "drone-0", StartedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if d.State != StateLive || d.Activity != ActivityStarting {
		t.Fatalf("new drone is %s/%s", d.State, d.Activity)
	}
	if _, err := s.DroneByBlock("block:1"); !errors.Is(err, ErrNoDrone) {
		t.Fatalf("DroneByBlock before Attach = %v", err)
	}
	if starting, err := s.DroneStarting(d.Designation); err != nil || starting.Designation != d.Designation {
		t.Fatalf("DroneStarting before Attach = %+v, %v", starting, err)
	}
	if _, err := s.DroneStarting(""); !errors.Is(err, ErrNoDrone) {
		t.Fatalf("DroneStarting(\"\") = %v", err)
	}
	if _, err := s.DroneByBlock(""); !errors.Is(err, ErrNoDrone) {
		t.Fatalf("DroneByBlock(\"\") = %v", err)
	}
	if err := s.Attach(d.Designation, "session:1", "block:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DroneStarting(d.Designation); !errors.Is(err, ErrNoDrone) {
		t.Fatalf("DroneStarting after Attach = %v", err)
	}
	if err := s.SetSession(d.Designation, "", "/t/x.jsonl"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetActivity(d.Designation, ActivityWorking); err != nil {
		t.Fatal(err)
	}

	got, err := s.DroneByBlock("block:1")
	if err != nil {
		t.Fatal(err)
	}
	want := d
	want.RexSession, want.RexBlock, want.Transcript, want.Activity = "session:1", "block:1", "/t/x.jsonl", ActivityWorking
	if got != want {
		t.Errorf("drone read back as\n%+v, want\n%+v", got, want)
	}

	if ended, err := s.End(d.Designation, at.Add(time.Hour)); err != nil || !ended {
		t.Fatalf("End = %v, %v", ended, err)
	}
	if _, err := s.DroneByBlock("block:1"); !errors.Is(err, ErrNoDrone) {
		t.Errorf("an ended drone is still found by its block: %v", err)
	}
	ended, err := s.Drone(d.Designation)
	if err != nil || ended.State != StateEnded || !ended.EndedAt.Equal(at.Add(time.Hour)) {
		t.Errorf("ended drone = %+v, %v", ended, err)
	}
	// Ending again keeps the first end time, and an ended drone's
	// activity no longer changes.
	if ended, _ := s.End(d.Designation, at.Add(2*time.Hour)); ended {
		t.Error("a second End reports that it ended the drone")
	}
	s.SetActivity(d.Designation, ActivityIdle)
	again, _ := s.Drone(d.Designation)
	if !again.EndedAt.Equal(at.Add(time.Hour)) || again.Activity != ActivityWorking {
		t.Errorf("after a second End: %+v", again)
	}

	live, _ := s.Drones(true)
	all, _ := s.Drones(false)
	if len(live) != 0 || len(all) != 1 {
		t.Errorf("Drones: %d live, %d in all", len(live), len(all))
	}
	if _, err := s.Drone("drone-99"); !errors.Is(err, ErrNoDrone) {
		t.Errorf("Drone of nothing = %v", err)
	}
}

func TestARetiringDroneStaysRetiring(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	d, err := s.NewDrone("drone", Drone{Directive: "d1", Harness: "claude", Dir: "/w", StartedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	s.SetActivity(d.Designation, ActivityRetiring)
	s.SetActivity(d.Designation, ActivityWorking)
	if got, _ := s.Drone(d.Designation); got.Activity != ActivityRetiring {
		t.Errorf("activity = %s", got.Activity)
	}
}

func TestMail(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	ask, err := s.AddMessage(Message{Kind: KindAsk, Sender: "alpha-2", FromDirective: "child", ToDirective: "top", Body: "Which one?", CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.AddMessage(Message{Kind: KindReport, Sender: "beta-3", FromDirective: "other", ToDirective: "top", Body: "Done.", CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMessage(Message{Kind: KindAsk, Sender: "drone-1", FromDirective: "top", Body: "For a body of its own.", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}

	waiting, _ := s.Waiting("top")
	if len(waiting) != 2 || waiting[0].ID != ask.ID || waiting[1].Body != "Done." || !waiting[0].DeliveredAt.IsZero() {
		t.Fatalf("Waiting = %+v", waiting)
	}
	if none, _ := s.Waiting(""); len(none) != 0 {
		t.Errorf("mail for no directive: %+v", none)
	}
	if dirs, _ := s.WaitingDirectives(); len(dirs) != 1 || dirs[0] != "top" {
		t.Errorf("WaitingDirectives = %v", dirs)
	}

	// A message is delivered once.
	if ok, err := s.Deliver(report.ID, "stop hook", at); err != nil || !ok {
		t.Fatalf("Deliver = %v, %v", ok, err)
	}
	if ok, _ := s.Deliver(report.ID, "prompt hook", at.Add(time.Minute)); ok {
		t.Error("a message was delivered twice")
	}
	if m, _ := s.Message(report.ID); m.DeliveredBy != "stop hook" || !m.DeliveredAt.Equal(at) {
		t.Errorf("the delivered message is %+v", m)
	}
	if _, err := s.Message(99); !errors.Is(err, ErrNoMessage) {
		t.Errorf("Message of nothing = %v", err)
	}

	// A question has one answer.
	if open, _ := s.Unanswered("top"); len(open) != 1 || open[0].ID != ask.ID {
		t.Errorf("Unanswered = %+v", open)
	}
	if _, err := s.Answer(ask.ID); !errors.Is(err, ErrNoMessage) {
		t.Errorf("Answer before there is one = %v", err)
	}
	answer := Message{Kind: KindAnswer, Sender: "drone-1", ToDirective: "child", ReplyTo: ask.ID, Body: "The first.", CreatedAt: at}
	if _, err := s.AddMessage(answer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMessage(answer); err == nil {
		t.Error("a question was answered twice")
	}
	if a, err := s.Answer(ask.ID); err != nil || a.Body != "The first." {
		t.Errorf("Answer = %+v, %v", a, err)
	}
	if open, _ := s.Unanswered("top"); len(open) != 0 {
		t.Errorf("Unanswered after the answer = %+v", open)
	}

	// Waiting mail can be sent on to a directive.
	if err := s.Readdress(3, "alpha"); err != nil {
		t.Fatal(err)
	}
	if moved, _ := s.Waiting("alpha"); len(moved) != 1 || moved[0].Body != "For a body of its own." {
		t.Errorf("after Readdress: %+v", moved)
	}
}

func TestHolder(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	mk := func(d Drone) Drone {
		t.Helper()
		d.Harness, d.Dir, d.StartedAt = "claude", "/w", at
		d, err := s.NewDrone("drone", d)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if _, err := s.Holder("d1"); !errors.Is(err, ErrNoDrone) {
		t.Fatalf("Holder of a directive without drones = %v", err)
	}
	first := mk(Drone{Directive: "d1"})
	clone := mk(Drone{Directive: "d1", Question: 7, CloneOf: first.Designation})
	if got, _ := s.Drone(clone.Designation); got.Question != 7 || got.CloneOf != first.Designation {
		t.Errorf("a clone read back as %+v", got)
	}
	if h, err := s.Holder("d1"); err != nil || h.Designation != first.Designation {
		t.Errorf("Holder with a body that answers a question = %+v, %v", h, err)
	}
	// After a hand over the fresh body holds the directive.
	second := mk(Drone{Directive: "d1", Predecessor: first.Designation})
	s.SetActivity(first.Designation, ActivityRetiring)
	if h, _ := s.Holder("d1"); h.Designation != second.Designation {
		t.Errorf("Holder after a hand over = %s", h.Designation)
	}
	s.End(second.Designation, at)
	if _, err := s.Holder("d1"); !errors.Is(err, ErrNoDrone) {
		t.Errorf("Holder with only a retiring drone left = %v", err)
	}
}

func TestPresence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := open(t, path)
	if block, when, err := s.Presence(); err != nil || block != "" || !when.IsZero() {
		t.Fatalf("Presence before any report = %q, %v, %v", block, when, err)
	}
	now := at.Add(1500 * time.Millisecond)
	s.SetPresence("block:1", at)
	s.SetPresence("block:2", now)
	s.Close()
	s = open(t, path)
	if block, when, err := s.Presence(); err != nil || block != "block:2" || !when.Equal(now) {
		t.Errorf("Presence after a restart = %q, %v, %v", block, when, err)
	}
}

func TestMigrationKeepsDrones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	old := migrations
	migrations = migrations[:1]
	s := open(t, path)
	if _, err := s.db.Exec(`INSERT INTO drones (designation, directive, harness, dir, state, activity, started_at)
		VALUES ('drone-1', 'd1', 'claude', '/w', 'live', 'idle', ?)`, at.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	migrations = old

	s = open(t, path)
	d, err := s.Drone("drone-1")
	if err != nil || d.Question != 0 || d.CloneOf != "" || d.Activity != ActivityIdle {
		t.Errorf("a drone from before the migration = %+v, %v", d, err)
	}
	if h, err := s.Holder("d1"); err != nil || h.Designation != "drone-1" {
		t.Errorf("Holder = %+v, %v", h, err)
	}
}
