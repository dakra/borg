// Package rex holds every call borg makes to the rex binary. Rex owns the
// terminals: borg starts, observes and addresses drones through it.
package rex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Rex runs the rex binary.
type Rex struct {
	// Bin is the rex binary; "rex" when empty.
	Bin string
	// Server is the Rex server that is talked to, as rex takes it with -S:
	// a host's label or a server's address. Empty for the server of this
	// machine.
	Server string
}

// callTimeout bounds one call to the rex binary, and copyTimeout one that
// copies files.
const (
	callTimeout = 15 * time.Second
	copyTimeout = 10 * time.Minute
)

// command returns the rex binary with the arguments that pick the server,
// followed by args.
func (r *Rex) command(ctx context.Context, args ...string) *exec.Cmd {
	bin := r.Bin
	if bin == "" {
		bin = "rex"
	}
	if r.Server != "" {
		// A server elsewhere is not this machine's to start.
		args = append([]string{"-S", r.Server, "--autostart=false"}, args...)
	}
	return exec.CommandContext(ctx, bin, args...)
}

func (r *Rex) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return r.runFor(ctx, callTimeout, stdin, args...)
}

func (r *Rex) runFor(ctx context.Context, limit time.Duration, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := r.command(ctx, args...)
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

// Session is a Rex session: a set of tabs.
type Session struct {
	ID    string `json:"session_id"`
	Label string `json:"label"`
}

// Sessions lists the sessions. A Rex server holds a limited number of them.
func (r *Rex) Sessions(ctx context.Context) ([]Session, error) {
	out, err := r.run(ctx, nil, "session", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Sessions []Session `json:"sessions"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("rex session list: %w", err)
	}
	return list.Sessions, nil
}

// KillSession ends a session and every block in it.
func (r *Rex) KillSession(ctx context.Context, session string) error {
	_, err := r.run(ctx, nil, "kill", session)
	return err
}

// Blocks returns the ids of the blocks in a session.
func (r *Rex) Blocks(ctx context.Context, session string) ([]string, error) {
	out, err := r.run(ctx, nil, "block", "ls", "-s", session, "-q", "--short=false")
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

// EnsureSession returns the id of the session with the given label. When
// there is none it creates the session in dir, and also returns the block of
// the shell tab a new session comes with.
func (r *Rex) EnsureSession(ctx context.Context, label, dir string) (session, shell string, err error) {
	sessions, err := r.Sessions(ctx)
	if err != nil {
		return "", "", err
	}
	for _, s := range sessions {
		if s.Label == label {
			return s.ID, "", nil
		}
	}
	out, err := r.run(ctx, nil, "new", label, "-c", dir, "--json")
	if err != nil {
		return "", "", err
	}
	var created struct {
		SessionID string `json:"session_id"`
		Windows   []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(out, &created); err != nil || created.SessionID == "" {
		return "", "", fmt.Errorf("rex new: no session in %q", strings.TrimSpace(string(out)))
	}
	if len(created.Windows) > 0 && len(created.Windows[0].BlockIDs) > 0 {
		shell = created.Windows[0].BlockIDs[0]
	}
	return created.SessionID, shell, nil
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

// pasteSettle is how long a program gets to take in pasted text before the
// key that submits it.
const pasteSettle = 300 * time.Millisecond

// Paste pastes text into the program in a block and presses Enter.
func (r *Rex) Paste(ctx context.Context, session, block, text string) error {
	event, err := json.Marshal(map[string]any{
		"session_id": session,
		"block_id":   block,
		"event":      map[string]any{"type": "paste", "payload": map[string]string{"text": text}},
	})
	if err != nil {
		return err
	}
	if _, err := r.run(ctx, event, "api", "call", "block.event", "-"); err != nil {
		return err
	}
	time.Sleep(pasteSettle)
	_, err = r.run(ctx, nil, "send-key", "-s", session, "-b", block, "enter")
	return err
}

// AtRest reports whether the program waits for input at its prompt: its last
// turn is over and nobody is asked anything.
func (s Status) AtRest() bool {
	return s.State == StatusDone || s.State == StatusIdle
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

// Wait runs a command as a tab in a session, without a shell and without
// taking focus, waits until it has ended, and returns its exit status.
func (r *Rex) Wait(ctx context.Context, session string, argv ...string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := r.command(ctx, append([]string{"run", "-s", session, "--focus=false", "--wait", "--shell=none", "--json", "--"}, argv...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	// Rex writes what it created before it waits: with that on standard
	// output, the exit status is the command's.
	case errors.As(err, &exit) && ctx.Err() == nil && bytes.Contains(out, []byte("block_ids")):
		return exit.ExitCode(), nil
	}
	return 0, fmt.Errorf("rex run: %w: %s", err, strings.TrimSpace(stderr.String()))
}

// Copy copies a file, or with tree a directory and everything in it, between
// this machine and the server's. A name that begins with a colon is on the
// server's machine. Nothing appears at the destination before the whole
// copy has arrived.
func (r *Rex) Copy(ctx context.Context, session, from, to string, tree bool) error {
	args := []string{"cp", "-s", session}
	if tree {
		args = append(args, "-r")
	}
	_, err := r.runFor(ctx, copyTimeout, nil, append(args, from, to)...)
	return err
}

// forward is a forward as rex lists it.
type forward struct {
	Block  string `json:"block_id"`
	State  string `json:"state"`
	Listen string `json:"listen"`
}

func (r *Rex) forwards(ctx context.Context, session string) ([]forward, error) {
	out, err := r.run(ctx, nil, "forward", "ls", "-s", session, "--json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Forwards []forward `json:"forwards"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("rex forward ls: %w", err)
	}
	return list.Forwards, nil
}

// forwardUp is how long a forward gets to begin listening.
const forwardUp = 10 * time.Second

// Forward listens on the socket there, on the server's machine, and connects
// what arrives to the socket here, on this one. Both are absolute paths
// without a colon. A forward that listens on there already is closed first:
// a program that was killed leaves one behind. The forward lasts until stop
// is called, and gone is closed when it has ended. Its block is kept in the
// session.
func (r *Rex) Forward(ctx context.Context, session, there, here string) (stop func(), gone <-chan struct{}, err error) {
	if strings.Contains(there, ":") || strings.Contains(here, ":") {
		return nil, nil, fmt.Errorf("rex forwards no socket with a colon in its path: %s, %s", there, here)
	}
	old, err := r.forwards(ctx, session)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range old {
		if f.Listen == there {
			if _, err := r.run(ctx, nil, "forward", "close", "-s", session, f.Block); err != nil {
				return nil, nil, err
			}
		}
	}
	// The forward outlives ctx, which bounds only its start.
	cmd := r.command(context.Background(), "forward", "new", "-s", session, "-R", there+":"+here)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("rex forward new: %w", err)
	}
	ended := make(chan struct{})
	go func() {
		cmd.Wait()
		close(ended)
	}()
	stop = func() {
		cmd.Process.Signal(os.Interrupt)
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			cmd.Process.Kill()
			<-ended
		}
	}
	for deadline := time.Now().Add(forwardUp); ; {
		select {
		case <-ended:
			return nil, nil, fmt.Errorf("rex forward new: %s", strings.TrimSpace(said.String()))
		case <-time.After(100 * time.Millisecond):
		}
		list, err := r.forwards(ctx, session)
		if err == nil {
			for _, f := range list {
				if f.Listen == there && f.State == "active" {
					return stop, ended, nil
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			stop()
			if err == nil {
				err = errors.New("it does not listen")
			}
			return nil, nil, fmt.Errorf("rex forward new: %w", err)
		}
	}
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
