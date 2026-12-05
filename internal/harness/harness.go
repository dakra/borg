// Package harness adapts borg to the coding-agent programs its drones run
// in. An adapter knows one harness's start line and its hook protocol;
// nothing outside this package is specific to a harness.
package harness

import (
	"crypto/rand"
	"fmt"
)

// Start describes the session an adapter builds a start line for.
type Start struct {
	Model     string // empty for the harness's default
	SessionID string // from NewSessionID
	Name      string // shown by the harness; the drone's designation
	Prompt    string // the first prompt
}

// Hook events, named the same for every harness.
const (
	EventStart  = "start"  // a session started, resumed or was compacted
	EventPrompt = "prompt" // a prompt was submitted
	EventStop   = "stop"   // a turn ended
)

// Hook is what a harness told one of its hooks.
type Hook struct {
	Event      string
	Source     string // for start: startup, resume, fork, compact or clear
	Prompt     string // for prompt: the submitted text
	SessionID  string
	Transcript string
}

// Answer is what the vinculum wants a hook to do. The zero Answer lets the
// harness carry on unchanged.
type Answer struct {
	// Add is text to put in front of the model: with the session start or
	// the submitted prompt.
	Add string
	// Continue, for a stop hook, keeps the turn going with this text.
	Continue string
}

// Adapter is one harness.
type Adapter interface {
	// NewSessionID returns a session id for a new session, or "" when the
	// harness assigns its own.
	NewSessionID() string
	// Argv returns the command that starts a session: without permission
	// prompts, without connectors, and with hooks that call `borg hook`.
	Argv(Start) []string
	// ParseHook reads the JSON a harness passed to a hook on stdin.
	ParseHook(event string, stdin []byte) Hook
	// Reply returns what the hook prints on stdout to carry out an answer.
	Reply(event string, a Answer) string
}

// Adapters lists the harnesses borg can start, by name.
func Adapters() map[string]Adapter {
	return map[string]Adapter{"claude": Claude{}}
}

// uuid returns a random version 4 UUID.
func uuid() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // the system's random source is gone
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
