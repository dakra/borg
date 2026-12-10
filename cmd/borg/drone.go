package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/machine"
	"github.com/dakra/borg/internal/vinculum"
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
	if len(args) > 0 && args[0] == "add" {
		return areaAdd(e, args[1:])
	}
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

// bothText sends a request that is the Queen's and a drone's alike, and
// prints the prose that answers it.
func bothText(e *env, cube, path string, req any) error {
	wait := queenWait
	if inDrone() {
		wait = droneWait
	}
	c, err := connect(cube, wait)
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

func cmdLearn(e *env, args []string) error {
	const usage = "usage: borg learn AREA --checked FILE|TEXT [--expires DAY|30d] TEXT"
	o := newOpts()
	cube := o.str("cube")
	checked := o.list("checked")
	expires := o.str("expires")
	replaces := o.list("replaces")
	rest, err := o.parse(args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if len(rest) == 0 {
		return errors.New(usage)
	}
	req := api.LearnRequest{Area: rest[0], Expires: *expires, Replaces: *replaces}
	if req.Text, err = textFrom(rest[1:], e.stdin); err != nil {
		return err
	}
	// What names a file is a file, and anything else is said in words.
	for _, c := range *checked {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			if c, err = filepath.Abs(c); err != nil {
				return err
			}
		}
		req.Checked = append(req.Checked, c)
	}
	return bothText(e, *cube, "/v1/learn", req)
}

func cmdExpire(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	why := o.str("why")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return errors.New("usage: borg expire AREA ENTRY --why TEXT")
	}
	return bothText(e, *cube, "/v1/expire", api.ExpireRequest{Area: rest[0], Entry: rest[1], Why: *why})
}

func cmdSearch(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	area := o.str("area")
	limit := o.str("limit")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg search [--area AREA] [--limit N] WORD…")
	}
	req := api.SearchRequest{Words: rest, Area: *area}
	if *limit != "" {
		if req.Limit, err = strconv.Atoi(*limit); err != nil || req.Limit < 1 {
			return fmt.Errorf("--limit takes a number, not %q", *limit)
		}
	}
	return bothText(e, *cube, "/v1/search", req)
}

func cmdRequest(e *env, args []string) error {
	o := newOpts()
	workspace := o.str("workspace", "w")
	name := o.str("name", "n")
	dir := o.str("dir", "d")
	size := o.str("size", "s")
	effort := o.str("effort", "e")
	review := o.flag("review")
	harnessName := o.str("harness")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg request AREA --workspace worktree|shared|none --name NAME [--size SIZE] [--effort EFFORT] [--review] [--harness HARNESS] [--dir DIR] TEXT")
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
	req := api.RequestRequest{Area: rest[0], Name: *name, Text: text, Workspace: *workspace, Dir: *dir, Size: *size, Effort: *effort, Review: *review, Harness: *harnessName}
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
	switch {
	case a.Item != 0:
		fmt.Fprintf(e.stdout, "Your question is item %d in the Queen's inbox. Say it in your reply as well, and end your turn. "+
			"Her answer from the inbox arrives as mail; when she answers in this terminal instead, close the item with `borg settle %d`.\n", a.Item, a.Item)
	case a.Answered:
		fmt.Fprintf(e.stdout, "%s answers:\n\n%s\n", a.By, a.Answer)
	default:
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

func cmdReview(e *env, args []string) error {
	const usage = "usage: borg review [--only NAME]… TEXT"
	o := newOpts()
	only := o.list("only")
	rest, err := o.parse(args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	text, err := textFrom(rest, e.stdin)
	if err != nil {
		return err
	}
	return droneText(e, "/v1/review", api.ReviewRequest{Text: text, Only: *only})
}

func cmdPlan(e *env, args []string) error {
	text, err := textFrom(args, e.stdin)
	if err != nil {
		return err
	}
	return droneText(e, "/v1/plan", api.PlanRequest{Text: text})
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
	size := o.str("size", "s")
	effort := o.str("effort", "e")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	req := api.HandoverRequest{Replace: *replace, Size: *size, Effort: *effort}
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
			return errors.New("usage: borg handover [--replace] [--size SIZE] [--effort EFFORT] DIRECTIVE")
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

// cmdAct asks the vinculum for a lasting action.
func cmdAct(e *env, args []string) error {
	const usage = `usage:
  borg act commit -m MESSAGE FILE…
  borg act land [DIRECTIVE] [-m MESSAGE]
  borg act push [--remote NAME]
  borg act pr --title TITLE [--body TEXT] [--base BRANCH] [--draft] [--remote NAME]
  borg act run [--dir DIR] -- COMMAND LINE
  borg act area NAME [--description TEXT] [--project DIR]… [--grant GRANT]…
           [--setup LINE] [--teardown LINE] [RULES]
each with --why TEXT for what the Queen needs to know to decide`
	o := newOpts()
	message := o.str("m", "message")
	why := o.str("why")
	title := o.str("title")
	body := o.str("body")
	base := o.str("base")
	draft := o.flag("draft")
	remote := o.str("remote")
	dir := o.str("dir", "d")
	description := o.str("description")
	projects := o.list("project")
	grants := o.list("grant", "g")
	setup := o.str("setup")
	teardown := o.str("teardown")
	rest, err := o.parse(args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if len(rest) == 0 {
		return errors.New(usage)
	}
	req := api.ActRequest{
		Action: rest[0], Why: *why, Message: *message,
		Remote: *remote, Title: *title, Body: *body, Base: *base, Draft: *draft,
	}
	rest = rest[1:]
	switch req.Action {
	case "commit":
		for _, file := range rest {
			abs, err := filepath.Abs(file)
			if err != nil {
				return err
			}
			req.Files = append(req.Files, abs)
		}
	case "land":
		if len(rest) > 1 {
			return errors.New(usage)
		}
		if len(rest) == 1 {
			req.Directive = rest[0]
		}
	case "push", "pr":
		if len(rest) > 0 {
			return errors.New(usage)
		}
		if req.Body == "-" {
			if req.Body, err = textFrom(nil, e.stdin); err != nil {
				return err
			}
		}
	case "area":
		if len(rest) == 0 {
			return errors.New(usage)
		}
		req.Area, req.Description, req.Grants = rest[0], *description, *grants
		req.Setup, req.Teardown = *setup, *teardown
		if len(rest) > 1 || req.Body == "-" {
			if req.Body, err = textFrom(rest[1:], e.stdin); err != nil {
				return err
			}
		}
		for _, project := range *projects {
			abs, err := filepath.Abs(project)
			if err != nil {
				return err
			}
			req.Projects = append(req.Projects, abs)
		}
	case "run":
		req.Command = commandLine(rest)
		if *dir == "" {
			*dir = "."
		}
		if req.Dir, err = filepath.Abs(*dir); err != nil {
			return err
		}
	default:
		return errors.New(usage)
	}
	c, err := connect("", droneWait)
	if err != nil {
		return err
	}
	var acted api.Acted
	if err := c.call(context.Background(), "POST", "/v1/act", req, &acted); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, acted.Text)
	return nil
}

// commandLine joins the words of a command line as a shell reads them. One
// word alone is the whole line already.
func commandLine(words []string) string {
	if len(words) == 1 {
		return words[0]
	}
	quoted := make([]string, len(words))
	for i, word := range words {
		if word != "" && !strings.ContainsAny(word, " \t\n'\"\\$`|&;<>()*?[]{}~#!") {
			quoted[i] = word
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// cmdSettle closes a question to the Queen that she answered in the drone's
// terminal.
func cmdSettle(e *env, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: borg settle N [WHAT SHE ANSWERED]")
	}
	id, err := itemNumber(args[0])
	if err != nil {
		return err
	}
	return droneText(e, "/v1/settle", api.SettleRequest{ID: id, Text: strings.Join(args[1:], " ")})
}

// cmdClose closes a directive: for the Queen any one, for a drone one it
// requested.
func cmdClose(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	noTeardown := o.flag("no-teardown")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: borg close [--no-teardown] DIRECTIVE")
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
	if err := c.call(context.Background(), "POST", "/v1/close", api.CloseRequest{Directive: rest[0], NoTeardown: *noTeardown}, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
	return nil
}

// cmdGitHook is what git runs for a drone in place of a repository's hooks:
// `borg git-hook NAME ARGS…`. It refuses what is not the drone's to do, and
// then runs the repository's own hook of that name.
func cmdGitHook(e *env, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: borg git-hook NAME [ARGS…]")
	}
	name, rest := args[0], args[1:]
	var input []byte
	if githook.ReadsInput(name) {
		input, _ = io.ReadAll(e.stdin)
	}
	if why := githook.Refusal(name, rest, input); why != "" {
		return errors.New(why)
	}
	own := githook.Own(name)
	if own == "" {
		return nil
	}
	cmd := exec.Command(own, rest...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = e.stdin, e.stdout, e.stderr
	if githook.ReadsInput(name) {
		cmd.Stdin = bytes.NewReader(input)
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	return err
}

// cmdDroneExec runs a harness with this borg first on PATH, so the drone and
// its hooks call the same binary as the vinculum that started them, with git
// set to run borg's hooks, and without what its area's rules take away, all
// on top of what direnv loads for the directory.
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
	loadDirenv(e.stderr)
	os.Unsetenv(harness.KeepEnv)
	os.Setenv("PATH", filepath.Dir(self)+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, value := range githook.Env(os.Environ()) {
		os.Setenv(name, value)
	}
	for _, name := range strings.Split(os.Getenv(harness.WithoutEnv), ":") {
		os.Unsetenv(name)
	}
	os.Unsetenv(harness.WithoutEnv)
	bin, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(bin, args, os.Environ())
}

// loadDirenv changes the environment to what direnv gives a shell in the
// working directory, except for the variables the vinculum names. A file
// that direnv refuses is not loaded, and direnv's message goes to stderr.
// Without direnv nothing changes.
func loadDirenv(stderr io.Writer) {
	direnv, err := exec.LookPath("direnv")
	if err != nil {
		return
	}
	cmd := exec.Command(direnv, "export", "json")
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return
	}
	// A variable that direnv takes away is null.
	var loaded map[string]*string
	if json.Unmarshal(out, &loaded) != nil {
		return
	}
	keep := strings.Split(os.Getenv(harness.KeepEnv), ":")
	for name, value := range loaded {
		switch {
		case slices.Contains(keep, name):
		case value == nil:
			os.Unsetenv(name)
		default:
			os.Setenv(name, *value)
		}
	}
}

// cmdLink is the far end of a vinculum's link to this machine: it does here
// what the vinculum asks, through the socket the link forwards. A vinculum
// starts it; it ends when that vinculum has no use for it any more.
func cmdLink(e *env, args []string) error {
	socket, token := os.Getenv("BORG_SOCKET"), os.Getenv(vinculum.LinkEnv)
	if socket == "" || token == "" {
		return errors.New("borg link is started by a vinculum, for a machine its drones run on")
	}
	// What it runs is run as the account's own, not as a drone's.
	for _, name := range []string{"BORG_SOCKET", vinculum.LinkEnv, "BORG_CUBE", "BORG_DRONE", "REX_BLOCK"} {
		os.Unsetenv(name)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	return machine.Serve(ctx, token, newClient(socket).post)
}
