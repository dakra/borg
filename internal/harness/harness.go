// Package harness adapts borg to the coding-agent programs its drones run
// in. An adapter knows one harness's start line and its hook protocol;
// nothing outside this package is specific to a harness.
package harness

import (
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Efforts are the reasoning efforts every harness takes, the lowest first.
// Claude Code and pi run a model that lacks one at the highest it has below
// it. Codex and agy refuse to start: Codex's models of the four sizes have
// all five, and agy's adapter lowers the effort itself.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// EffortOn returns the effort an adapter's harness runs a model at when it
// is asked for effort: a lower one where the harness refuses what the model
// lacks, and the adapter knows the model.
func EffortOn(a Adapter, model, effort string) string {
	if lowers, ok := a.(interface {
		Effort(model, effort string) string
	}); ok {
		return lowers.Effort(model, effort)
	}
	return effort
}

// Spent is the quota of an account that ran out.
type Spent struct {
	Until time.Time // when the quota is back
	// OneModel says that only the session's model ran out, and that the
	// account's other models are left.
	OneModel bool
}

// OutOfQuota reports whether a turn ended because the session's account ran
// out of quota. It is known only of a failed turn of Claude Code, from its
// transcript, where that says when the quota is back.
func OutOfQuota(a Adapter, h Hook) (Spent, bool) {
	if _, ok := a.(Claude); !ok || h.Event != EventFailed || h.Transcript == "" {
		return Spent{}, false
	}
	return claudeOutOfQuota(h.Transcript)
}

// Names lists the harnesses borg can start, the one first that drones run in
// where nothing names another.
var Names = []string{"claude", "codex", "agy", "pi"}

// Start describes the session an adapter builds a start line for.
type Start struct {
	Model     string // empty for the harness's default
	Effort    string // one of Efforts; empty for the harness's default
	SessionID string // from NewSessionID
	Name      string // shown by the harness; the drone's designation
	Dir       string // the directory the session works in
	// Trust lists the directories a harness that asks whether it may work
	// in a folder is told to trust: Dir and the roots of its repository.
	Trust  []string
	Prompt string // the first prompt
	// CloneOf is the session whose conversation the new one starts from;
	// empty for a fresh session.
	CloneOf string
	// Connectors leaves the harness's connectors on.
	Connectors bool
}

// WithoutEnv names the environment variable that lists what a drone starts
// without: names of environment variables, separated by colons.
// `borg drone-exec` removes them, and the list, before the harness starts.
const WithoutEnv = "BORG_WITHOUT"

// KeepEnv names the environment variable that lists what direnv does not
// change in a drone's environment: names of environment variables,
// separated by colons. `borg drone-exec` applies what direnv loads to every
// other variable, and removes the list before the harness starts.
const KeepEnv = "BORG_KEEP"

// Hook events, named the same for every harness.
const (
	EventStart  = "start"  // a session started, resumed or was compacted
	EventPrompt = "prompt" // a prompt was submitted
	EventStop   = "stop"   // a turn ended
	EventFailed = "failed" // a turn ended on an error of the model's API
	EventTool   = "tool"   // a tool is about to be called
	// EventCompact is a compact reported by a harness whose hook for it
	// can add no text. The others report a compact as a start.
	EventCompact = "compact"
)

// Hook is what a harness told one of its hooks.
type Hook struct {
	Event      string
	Source     string // for start: startup, resume, fork, compact or clear
	Prompt     string // for prompt: the submitted text
	Tool       string // for tool: the tool's name
	Command    string // for tool: the command line, when the tool is the shell
	Target     string // for tool: what a tool that reads the web is pointed at
	Edits      bool   // for tool: the tool writes files, as an editor does
	Path       string // for tool: the file a tool that edits writes, where it says
	SessionID  string
	Transcript string

	// Automatic, for prompt: the harness submitted the prompt itself, as
	// when work it ran in the background reports back. Nobody typed it.
	Automatic bool
	// Scheduled, for stop: the prompts the harness submits by itself at
	// times set.
	Scheduled []Scheduled
	// Background, for stop: the IDs of the work that the harness still
	// runs in the background. When it ends, the harness sets the drone to
	// work again.
	Background []string
}

// Scheduled is a prompt that a harness submits by itself at a time set.
type Scheduled struct {
	Prompt string // its text; its start where Cut
	Cut    bool
}

// Submits reports whether a submitted prompt is this one.
func (s Scheduled) Submits(prompt string) bool {
	prompt = strings.TrimSpace(prompt)
	if s.Cut {
		return strings.HasPrefix(prompt, s.Prompt)
	}
	return prompt == s.Prompt
}

// Answer is what the vinculum wants a hook to do. The zero Answer lets the
// harness carry on unchanged.
type Answer struct {
	// Add is text to put in front of the model: with the session start or
	// the submitted prompt.
	Add string
	// Continue, for a stop hook, keeps the turn going with this text.
	Continue string
	// Deny, for a tool hook, refuses the call with this reason.
	Deny string
}

// Adapter is one harness.
type Adapter interface {
	// Prepare readies the harness for a drone that is about to start. A
	// harness that takes its hooks on the start line has nothing to prepare.
	Prepare() error
	// NewSessionID returns a session id for a new session, or "" when the
	// harness assigns its own.
	NewSessionID() string
	// CanClone reports whether Argv honours Start.CloneOf.
	CanClone() bool
	// ConfigEnv names the environment variable that holds the harness's
	// config directory, where an account's sign-in lives; "" for a harness
	// that has no such variable.
	ConfigEnv() string
	// SignedIn returns the command that says whether the harness is signed
	// in for a model, by exiting with 0, or nil for a harness that has no
	// such command. It asks about the account in the directory that
	// ConfigEnv names.
	SignedIn(model string) []string
	// Argv returns the command that starts a session: on the model and at
	// the effort that Start names, without permission prompts, without
	// connectors unless Start.Connectors asks for them, and with hooks that
	// call `borg hook`. The tool hook runs at least for the shell and for
	// the tools that read the web.
	Argv(Start) []string
	// ParseHook reads the JSON a harness passed to a hook on stdin. A Hook
	// without an Event is one the vinculum has no use for.
	ParseHook(event string, stdin []byte) Hook
	// Reply returns what the hook prints on stdout to carry out an answer.
	Reply(event string, a Answer) string
}

// Adapters lists the harnesses borg can start, by name. root is the
// directory for the files a harness takes its hooks from, each in a
// directory named after its harness. fake, when not empty, is the path of
// the stand-in harness that tests run.
func Adapters(root, fake string) map[string]Adapter {
	all := map[string]Adapter{
		"claude": Claude{},
		"codex":  Codex{},
		"pi":     Pi{Root: filepath.Join(root, "pi")},
		"agy":    Agy{Root: filepath.Join(root, "agy")},
	}
	if fake != "" {
		all["fake"] = Fake{Bin: fake}
	}
	return all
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
