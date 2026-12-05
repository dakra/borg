// Package rex holds every call borg makes to the rex binary. Rex owns the
// terminals: borg starts, observes and addresses drones through it.
package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Rex runs the rex binary.
type Rex struct {
	// Bin is the rex binary; "rex" when empty.
	Bin string
}

// callTimeout bounds one call to the rex binary.
const callTimeout = 15 * time.Second

func (r *Rex) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	bin := r.Bin
	if bin == "" {
		bin = "rex"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("rex %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// StartOptions describes a terminal tab to start.
type StartOptions struct {
	Session string            // the Rex session's id or label
	Dir     string            // working directory
	Label   string            // the tab's label
	Env     map[string]string // added to the terminal's environment; not for secrets
	Argv    []string          // the command and its arguments
}

// Start runs a command as a new tab in a session, without taking focus, and
// returns the tab's block id.
func (r *Rex) Start(ctx context.Context, o StartOptions) (string, error) {
	args := []string{"run", "-s", o.Session, "--focus=false", "-c", o.Dir, "--label", o.Label, "--json"}
	keys := make([]string, 0, len(o.Env))
	for k := range o.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--env", k+"="+o.Env[k])
	}
	args = append(args, "--")
	args = append(args, o.Argv...)
	out, err := r.run(ctx, nil, args...)
	if err != nil {
		return "", err
	}
	var res struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := json.Unmarshal(out, &res); err != nil || len(res.BlockIDs) == 0 {
		return "", fmt.Errorf("rex run: no block in %q", strings.TrimSpace(string(out)))
	}
	return res.BlockIDs[0], nil
}

// LiveBlocks returns the ids of all blocks in all sessions.
func (r *Rex) LiveBlocks(ctx context.Context) (map[string]bool, error) {
	out, err := r.run(ctx, nil, "block", "ls", "-A", "-q", "--short=false")
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, line := range strings.Fields(string(out)) {
		live[line] = true
	}
	return live, nil
}

// SessionOf returns the id of the session that holds a block.
func (r *Rex) SessionOf(ctx context.Context, block string) (string, error) {
	out, err := r.run(ctx, nil, "block", "inspect", block, "--json")
	if err != nil {
		return "", err
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &res); err != nil || res.SessionID == "" {
		return "", fmt.Errorf("rex block inspect: no session for %s", block)
	}
	return res.SessionID, nil
}

// EnsureSession returns the id of the session with the given label, creating
// the session in dir when there is none.
func (r *Rex) EnsureSession(ctx context.Context, label, dir string) (string, error) {
	out, err := r.run(ctx, nil, "session", "list", "--json")
	if err != nil {
		return "", err
	}
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return "", fmt.Errorf("rex session list: %w", err)
	}
	for _, s := range list.Sessions {
		if s.Label == label {
			return s.ID, nil
		}
	}
	out, err = r.run(ctx, nil, "new", label, "-c", dir, "--json")
	if err != nil {
		return "", err
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &created); err != nil || created.SessionID == "" {
		return "", fmt.Errorf("rex new: no session in %q", strings.TrimSpace(string(out)))
	}
	return created.SessionID, nil
}

// Program states a harness reports to Rex.
const (
	StatusWorking = "working"
	StatusDone    = "done"
	StatusIdle    = "idle"
	StatusBlocked = "blocked"
	StatusError   = "error"
)

// Status is what the program in a block last reported about itself.
type Status struct {
	State string `json:"state"`          // empty when the program reported nothing
	Kind  string `json:"kind,omitempty"` // for blocked: permission, question or auth
	Msg   string `json:"msg,omitempty"`  // the program's own words about its state
}

// Status returns the state the program in a block reported to Rex.
func (r *Rex) Status(ctx context.Context, session, block string) (Status, error) {
	out, err := r.run(ctx, nil, "block", "call", "-s", session, "-b", block, "program_status")
	if err != nil {
		return Status{}, err
	}
	var res struct {
		Records []Status `json:"records"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return Status{}, fmt.Errorf("rex program_status: %w", err)
	}
	if len(res.Records) == 0 {
		return Status{}, nil
	}
	return res.Records[0], nil
}

// Close closes a block and ends the program in it. Closing a block that is
// already gone is not an error.
func (r *Rex) Close(ctx context.Context, session, block string) error {
	_, err := r.run(ctx, nil, "block", "close", "-s", session, block)
	if err != nil {
		live, lerr := r.LiveBlocks(ctx)
		if lerr == nil && !live[block] {
			return nil
		}
	}
	return err
}

// ErrNoRex is returned when the rex binary cannot be found.
var ErrNoRex = errors.New("the rex binary is not on PATH")

// Check reports whether the rex binary can be run.
func (r *Rex) Check() error {
	bin := r.Bin
	if bin == "" {
		bin = "rex"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return ErrNoRex
	}
	return nil
}
