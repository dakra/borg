// Package api defines what the borg client and the vinculum say to each
// other: JSON over HTTP on the vinculum's Unix socket.
package api

import (
	"encoding/json"
	"time"
)

// BlockHeader carries the caller's REX_BLOCK. It is how the vinculum tells a
// drone from the Queen, and one drone from another.
const BlockHeader = "X-Borg-Block"

// DroneHeader carries the caller's BORG_DRONE. It identifies a drone whose
// first calls arrive before the vinculum has recorded its block.
const DroneHeader = "X-Borg-Drone"

// Error is the body of every response that is not a success.
type Error struct {
	Error string `json:"error"`
}

// Status describes a running vinculum.
type Status struct {
	Cube    string `json:"cube"`
	Home    string `json:"home"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// NewRequest starts a directive with a drone.
type NewRequest struct {
	Name    string `json:"name,omitempty"`    // derived from Words when empty
	Words   string `json:"words,omitempty"`   // the Queen's first words
	Dir     string `json:"dir"`               // where the drone works
	Harness string `json:"harness,omitempty"` // "claude" when empty
	Model   string `json:"model,omitempty"`
}

// Started names a directive and the drone that was started for it.
type Started struct {
	Directive string `json:"directive"`
	Drone     string `json:"drone"`
	RexBlock  string `json:"rex_block"`
	// Text, when set, is for the caller to read: what a drone does next
	// after handing over.
	Text string `json:"text,omitempty"`
}

// Text is a response that is prose for the caller to read.
type Text struct {
	Text string `json:"text"`
}

// NoteRequest adds an entry to the caller's directive record.
type NoteRequest struct {
	Kind string `json:"kind,omitempty"` // note, decision, state or open
	Text string `json:"text"`
}

// HandoverRequest asks for a fresh body. From a drone it concerns the
// drone's own directive; from the Queen, Directive names one.
type HandoverRequest struct {
	Directive string `json:"directive,omitempty"`
	Text      string `json:"text,omitempty"` // a last entry for the record
	// Replace lets the Queen hand over a directive whose drone still
	// runs: that drone's terminal is closed.
	Replace bool `json:"replace,omitempty"`
}

// HookRequest is a harness hook's input, passed on as it came.
type HookRequest struct {
	Harness string          `json:"harness"`
	Event   string          `json:"event"`
	Input   json.RawMessage `json:"input,omitempty"`
}

// HookResponse is what the hook process prints.
type HookResponse struct {
	Stdout string `json:"stdout,omitempty"`
}

// Listing is the overview `borg ls` shows.
type Listing struct {
	Cube       string      `json:"cube"`
	Directives []Directive `json:"directives"`
}

// Directive is one directive in a listing, with its drones.
type Directive struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	State   string    `json:"state"`
	Asker   string    `json:"asker"`
	Dir     string    `json:"dir"`
	Created time.Time `json:"created"`
	Drones  []Drone   `json:"drones"` // live ones only
}

// Drone is one live drone in a listing.
type Drone struct {
	Designation string `json:"designation"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	Activity    string `json:"activity"` // from its hooks
	Status      string `json:"status"`   // what the harness reports to Rex
	// StatusDetail says what a blocked drone waits for, in the harness's
	// words.
	StatusDetail string    `json:"status_detail,omitempty"`
	RexSession   string    `json:"rex_session"`
	RexBlock     string    `json:"rex_block"`
	StartedAt    time.Time `json:"started_at"`
}

// Event is one line of the change stream.
type Event struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"` // such as directive.created, drone.started, drone.ended
	Directive string    `json:"directive,omitempty"`
	Drone     string    `json:"drone,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}
