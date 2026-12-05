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
