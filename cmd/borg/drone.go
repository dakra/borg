package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/api"
)

const (
	// droneWait is how long a drone's command waits for the vinculum, so
	// that a restart of the vinculum does not fail the drone's work.
	droneWait = 60 * time.Second
	// hookWait is how long a hook waits for a vinculum it started. The
	// harness is held up meanwhile.
	hookWait = 3 * time.Second
)

func cmdBrief(e *env, args []string) error {
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "GET", "/v1/brief", nil, &t); err != nil {
		return err
	}
	fmt.Fprint(e.stdout, t.Text)
	return nil
}

func cmdNote(e *env, args []string) error {
	o := newOpts()
	kind := o.str("k", "kind")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	text, err := textFrom(rest, e.stdin)
	if err != nil {
		return err
	}
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", "/v1/note", api.NoteRequest{Kind: *kind, Text: text}, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
	return nil
}

func cmdArea(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return errors.New("usage: borg area [NAME]")
	}
	var req api.AreaRequest
	if len(rest) == 1 {
		req.Name = rest[0]
	}
	wait := queenWait
	if inDrone() {
		wait = droneWait
	}
	c, err := connect(*cube, wait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", "/v1/area", req, &t); err != nil {
		return err
	}
	fmt.Fprint(e.stdout, t.Text)
	return nil
}

func cmdRequest(e *env, args []string) error {
	o := newOpts()
	workspace := o.str("workspace", "w")
	name := o.str("name", "n")
	dir := o.str("dir", "d")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg request AREA --workspace worktree|shared|none [--name NAME] [--dir DIR] TEXT")
	}
	text, err := textFrom(rest[1:], e.stdin)
	if err != nil {
		return err
	}
	if *dir != "" {
		if *dir, err = filepath.Abs(*dir); err != nil {
			return err
		}
	}
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var started api.Started
	req := api.RequestRequest{Area: rest[0], Name: *name, Text: text, Workspace: *workspace, Dir: *dir}
	if err := c.call(context.Background(), "POST", "/v1/request", req, &started); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, started.Text)
	return nil
}

func cmdAsk(e *env, args []string) error {
	o := newOpts()
	wait := o.str("wait")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg ask TARGET TEXT, where TARGET is an area, a drone or `asker`")
	}
	req := api.AskRequest{Target: rest[0]}
	if req.Text, err = textFrom(rest[1:], e.stdin); err != nil {
		return err
	}
	if *wait != "" {
		if req.Wait, err = strconv.Atoi(*wait); err != nil {
			return fmt.Errorf("--wait %q: give a number of seconds", *wait)
		}
	}
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var a api.Asked
	if err := c.call(context.Background(), "POST", "/v1/ask", req, &a); err != nil {
		return err
	}
	if a.Answered {
		fmt.Fprintf(e.stdout, "%s answers:\n\n%s\n", a.By, a.Answer)
	} else {
		fmt.Fprintf(e.stdout, "No answer yet to question %d. It arrives as mail: go on with other work, or end your turn and you are woken.\n", a.Question)
	}
	return nil
}

// cmdReply answers a question: the one --to names, or the only one that
// can be meant.
func cmdReply(e *env, args []string) error {
	o := newOpts()
	to := o.str("to")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	var req api.ReplyRequest
	if *to != "" {
		if req.Question, err = strconv.ParseInt(*to, 10, 64); err != nil || req.Question < 1 {
			return fmt.Errorf("--to %q: give the number of the question", *to)
		}
	}
	if req.Text, err = textFrom(rest, e.stdin); err != nil {
		return err
	}
	return droneText(e, "/v1/reply", req)
}

func cmdReport(e *env, args []string) error {
	text, err := textFrom(args, e.stdin)
	if err != nil {
		return err
	}
	return droneText(e, "/v1/report", api.ReportRequest{Text: text})
}

func cmdMail(e *env, args []string) error {
	return droneText(e, "/v1/mail", nil)
}

// droneText sends a drone's request and prints the prose that answers it.
func droneText(e *env, path string, req any) error {
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", path, req, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, strings.TrimRight(t.Text, "\n"))
	return nil
}

// cmdHandover is both the drone's command, which hands over its own
// directive with optional last words for the record, and the Queen's, which
// names the directive.
func cmdHandover(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	asJSON := o.flag("json")
	replace := o.flag("replace")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	req := api.HandoverRequest{Replace: *replace}
	wait := queenWait
	if inDrone() {
		wait = droneWait
		if len(rest) > 0 {
			if req.Text, err = textFrom(rest, e.stdin); err != nil {
				return err
			}
		}
	} else {
		if len(rest) != 1 {
			return errors.New("usage: borg handover [--replace] DIRECTIVE")
		}
		req.Directive = rest[0]
	}
	c, err := connect(*cube, wait)
	if err != nil {
		return err
	}
	var started api.Started
	if err := c.call(context.Background(), "POST", "/v1/handover", req, &started); err != nil {
		return err
	}
	switch {
	case *asJSON:
		return printJSON(e, started)
	case started.Text != "":
		fmt.Fprintln(e.stdout, started.Text)
	default:
		fmt.Fprintf(e.stdout, "%s started for %s\n", started.Drone, started.Directive)
	}
	return nil
}

// cmdHook is what a harness hook runs: `borg hook HARNESS EVENT`, with the
// hook's input on stdin. It prints what the vinculum answers. A hook never
// fails: outside a drone, or without a vinculum, it prints nothing and the
// harness carries on. It waits for a vinculum only when it could start one.
func cmdHook(e *env, args []string) error {
	if !inDrone() || len(args) != 2 {
		return nil
	}
	input, err := io.ReadAll(e.stdin)
	if err != nil {
		return nil
	}
	c := newClient(os.Getenv("BORG_SOCKET"))
	if !c.up() {
		exited := c.startOwn()
		if exited == nil || c.waitUp(hookWait, exited) != nil {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req := api.HookRequest{Harness: args[0], Event: args[1]}
	if json.Valid(input) {
		req.Input = input
	}
	var res api.HookResponse
	if err := c.call(ctx, "POST", "/v1/hook", req, &res); err != nil {
		return nil
	}
	if res.Stdout != "" {
		fmt.Fprintln(e.stdout, res.Stdout)
	}
	return nil
}

// cmdDroneExec runs a harness with this borg first on PATH, so the drone and
// its hooks call the same binary as the vinculum that started them.
func cmdDroneExec(e *env, args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("usage: borg drone-exec -- COMMAND...")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	os.Setenv("PATH", filepath.Dir(self)+string(os.PathListSeparator)+os.Getenv("PATH"))
	bin, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(bin, args, os.Environ())
}
