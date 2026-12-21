package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/home"
)

// queenWait is how long the Queen's commands wait for the vinculum.
const queenWait = 10 * time.Second

func printJSON(e *env, v any) error {
	enc := json.NewEncoder(e.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func cmdNew(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	name := o.str("name", "n")
	dir := o.str("dir", "d")
	cubeDir := o.flag("cube-dir")
	host := o.str("host")
	model := o.str("model", "m")
	harness := o.str("harness")
	area := o.str("area", "a")
	size := o.str("size", "s")
	effort := o.str("effort", "e")
	worktree := o.flag("worktree", "w")
	grants := o.list("grant", "g")
	workflow := o.str("workflow")
	reviews := o.str("reviews")
	dryRun := o.flag("dry-run")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	words := ""
	if len(rest) > 0 {
		if words, err = textFrom(rest, e.stdin); err != nil {
			return err
		}
	}
	// A directory on another machine is named as it is there. Without a
	// directory, the vinculum picks one, and is told where this is.
	abs, cwd := *dir, ""
	switch {
	case *host != "":
		if !path.IsAbs(abs) {
			return errors.New("with --host, name the directory on that machine as an absolute path: --dir DIR")
		}
	case abs != "":
		if abs, err = filepath.Abs(abs); err != nil {
			return err
		}
	default:
		if cwd, err = filepath.Abs("."); err != nil {
			return err
		}
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var started api.Started
	req := api.NewRequest{
		Name: *name, Words: words, Dir: abs, Cwd: cwd, CubeDir: *cubeDir, Host: *host,
		Harness: *harness, Model: *model, Size: *size, Effort: *effort, Area: *area, Grants: *grants, Workflow: *workflow,
		DryRun: *dryRun,
	}
	for _, name := range strings.Split(*reviews, ",") {
		if name = strings.TrimSpace(name); name != "" {
			req.Reviews = append(req.Reviews, name)
		}
	}
	if *worktree {
		req.Workspace = home.WorkspaceWorktree
	}
	if err := c.call(context.Background(), "POST", "/v1/new", req, &started); err != nil {
		return err
	}
	if *dryRun && !*asJSON {
		printStarting(e, started)
		return nil
	}
	return printStarted(e, started, *asJSON)
}

// printStarting says what a directive would start with, as a dry run of
// `borg new` answered.
func printStarting(e *env, s api.Started) {
	where := s.Dir
	if s.Host != "" {
		where += " on " + s.Host
	}
	if s.Workspace == home.WorkspaceWorktree {
		where = "a worktree of its own, taken from " + where
	}
	if s.Area != "" {
		where += ", for the area " + s.Area
	}
	fmt.Fprintf(e.stdout, "The directive would start in %s.\n", where)
	if r := s.Runs; r != nil {
		fmt.Fprintf(e.stdout, "Its drone would run on %s.\n", runsOn(r.Harness, r.Model, r.Effort, r.Size, r.Subscription))
	}
	flow := "It would follow the workflow " + s.Workflow
	if s.Plan {
		flow += ", which has you accept its plan before its drone builds"
	}
	fmt.Fprintln(e.stdout, flow+".")
	var must, may []string
	for _, r := range s.Reviews {
		if r.Optional {
			may = append(may, reviewedBy(r))
		} else {
			must = append(must, reviewedBy(r))
		}
	}
	switch {
	case len(s.Reviews) == 0:
		fmt.Fprintln(e.stdout, "Its work would have no reviews.")
	case len(must) == 0:
		fmt.Fprintf(e.stdout, "Its work would be reviewed by default by %s.\n", strings.Join(may, " and "))
	case len(may) == 0:
		fmt.Fprintf(e.stdout, "Its work would be reviewed by %s.\n", strings.Join(must, " and "))
	default:
		fmt.Fprintf(e.stdout, "Its work would be reviewed by %s, and by default also by %s.\n", strings.Join(must, " and "), strings.Join(may, " and "))
	}
	if len(s.Grants) > 0 {
		fmt.Fprintf(e.stdout, "It would be granted %s.\n", strings.Join(s.Grants, ", "))
	}
}

// reviewedBy says who does a review, and what its drone is picked by.
func reviewedBy(r api.Review) string {
	who := "a drone of another vendor"
	if r.By != home.ReviewOther {
		who = "a drone on " + r.By
	}
	switch {
	case r.Model != "":
		who += " of the model " + r.Model
	case r.Size != "":
		who += " of the size " + r.Size
	}
	if r.Effort != "" {
		who += " at the effort " + r.Effort
	}
	return who
}

// runsOn says what a drone runs on: its harness and model, its effort, and
// the size and subscription it was picked by.
func runsOn(harness, model, effort, size, subscription string) string {
	if model == "" {
		model = "default"
	}
	out := harness + "/" + model
	if effort != "" {
		out += " " + effort
	}
	if of := slices.DeleteFunc([]string{size, subscription}, func(s string) bool { return s == "" }); len(of) > 0 {
		out += " (" + strings.Join(of, ", ") + ")"
	}
	return out
}

// printStarted says which drone started for which directive, and where.
func printStarted(e *env, started api.Started, asJSON bool) error {
	if asJSON {
		return printJSON(e, started)
	}
	where := started.Dir
	if started.Host != "" {
		where += " on " + started.Host
	}
	fmt.Fprintf(e.stdout, "%s started for %s in %s\n", started.Drone, started.Directive, where)
	if r := started.Runs; r != nil {
		fmt.Fprintf(e.stdout, "It runs on %s.\n", runsOn(r.Harness, r.Model, r.Effort, r.Size, r.Subscription))
	}
	if started.Text != "" {
		fmt.Fprintln(e.stdout, started.Text)
	}
	return nil
}

func cmdLs(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	all := o.flag("all")
	asJSON := o.flag("json")
	if _, err := o.parse(args); err != nil {
		return err
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var l api.Listing
	if err := c.call(context.Background(), "GET", "/v1/ls", nil, &l); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e, l)
	}
	fmt.Fprintf(e.stdout, "cube %s\n", l.Cube)
	if !*all {
		l.Directives = slices.DeleteFunc(l.Directives, func(d api.Directive) bool { return d.State == home.StateClosed })
	}
	if len(l.Directives) == 0 {
		fmt.Fprintln(e.stdout, "  no directives")
	}
	for _, d := range l.Directives {
		indent := strings.Repeat("    ", d.Depth-1)
		if d.Depth == 1 {
			fmt.Fprintln(e.stdout)
		}
		line := fmt.Sprintf("%s%s  %s  %s", indent, d.ID, d.State, d.Dir)
		if d.Host != "" {
			line += " on " + d.Host
		}
		if d.Workspace != "" {
			line += "  (" + d.Workspace + ")"
		}
		if d.Waiting > 0 {
			line += fmt.Sprintf("  mail waiting: %d", d.Waiting)
		}
		if d.Items > 0 {
			line += fmt.Sprintf("  in your inbox: %d", d.Items)
		}
		if len(d.Grants) > 0 {
			line += "  granted: " + strings.Join(d.Grants, ", ")
		}
		if d.Workflow != "" {
			line += "  workflow: " + d.Workflow
		}
		fmt.Fprintln(e.stdout, line)
		if len(d.Drones) == 0 {
			fmt.Fprintln(e.stdout, indent+"  no drone")
		}
		for _, dr := range d.Drones {
			status := dr.Status
			if status == "" {
				status = "-"
			}
			if dr.StatusDetail != "" {
				status += ", " + dr.StatusDetail
			}
			what := dr.Activity
			switch {
			case dr.CloneOf != "":
				what += fmt.Sprintf(", clone of %s for question %d", dr.CloneOf, dr.Question)
			case dr.Question != 0:
				what += fmt.Sprintf(", for question %d", dr.Question)
			}
			if dr.Outside != "" {
				what += ", has read outside content"
			}
			fmt.Fprintf(e.stdout, "%s  %-14s %s  %s (rex: %s)\n", indent, dr.Designation, runsOn(dr.Harness, dr.Model, dr.Effort, dr.Size, dr.Subscription), what, status)
		}
	}
	if len(l.Areas) > 0 {
		fmt.Fprintln(e.stdout, "\nareas")
		for _, a := range l.Areas {
			fmt.Fprintf(e.stdout, "  %-14s %s\n", a.Name, a.Description)
		}
	}
	return nil
}

func cmdBudget(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	depth := o.str("depth")
	bodies := o.str("bodies")
	size := o.str("size", "s")
	effort := o.str("effort", "e")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: borg budget DIRECTIVE [--depth N] [--bodies N] [--size SIZE] [--effort EFFORT]")
	}
	req := api.BudgetRequest{Directive: rest[0], Size: *size, Effort: *effort}
	for flag, into := range map[*string]*int{depth: &req.Depth, bodies: &req.Bodies} {
		if *flag == "" {
			continue
		}
		if *into, err = strconv.Atoi(*flag); err != nil || *into < 1 {
			return fmt.Errorf("%q is not a limit: give a number from 1 up", *flag)
		}
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", "/v1/budget", req, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
	return nil
}

// cmdGrant shows or changes what the vinculum does for a directive without
// asking the Queen.
func cmdGrant(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	revoke := o.list("revoke")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg grant DIRECTIVE [GRANT…] [--revoke GRANT]…, where GRANT is commit, land, push, pr or \"run:COMMAND LINE\"")
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var t api.Text
	req := api.GrantRequest{Directive: rest[0], Add: rest[1:], Revoke: *revoke}
	if err := c.call(context.Background(), "POST", "/v1/grant", req, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
	return nil
}

// itemNumber reads the number of an inbox item.
func itemNumber(arg string) (int64, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q is not the number of an inbox item", arg)
	}
	return id, nil
}

// itemRef reads how an inbox item is named: by its number in the cube
// --cube names or the default one, or as CUBE:N.
func itemRef(arg, cube string) (string, int64, error) {
	if named, number, ok := strings.Cut(arg, ":"); ok {
		if cube != "" && cube != named {
			return "", 0, fmt.Errorf("%s is an item of the cube %s, not of %s", arg, named, cube)
		}
		cube, arg = named, number
	}
	id, err := itemNumber(arg)
	return cube, id, err
}

// cmdInbox lists what needs the Queen, or shows one item in full. Without
// a cube named, it lists the items of all her cubes.
func cmdInbox(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	all := o.flag("all")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	req := api.InboxRequest{All: *all}
	if len(rest) > 1 {
		return errors.New("usage: borg inbox [N|CUBE:N] [--all]")
	}
	if len(rest) == 1 {
		if *cube, req.ID, err = itemRef(rest[0], *cube); err != nil {
			return err
		}
	}
	// One cube: the one that is named, the one an item is of, and the one
	// whose listing is asked for as JSON.
	if *cube != "" || req.ID != 0 || *asJSON || inDrone() || os.Getenv("BORG_CUBE") != "" {
		in, err := inboxOf(*cube, req)
		switch {
		case err != nil:
			return err
		case *asJSON:
			return printJSON(e, in)
		case req.ID != 0:
			printItem(e, in.Items[0], refPrefix(in.Cube)+strconv.FormatInt(req.ID, 10))
		default:
			prefix := refPrefix(in.Cube)
			printInbox(e, in, prefix)
			if len(in.Items) > 0 {
				fmt.Fprintf(e.stdout, "\n`borg inbox %[1]sN` shows one in full; `borg answer %[1]sN …` answers it.\n", prefix)
			}
		}
		return nil
	}
	reg, err := cubes.Load()
	if err != nil {
		return err
	}
	if _, _, err := reg.Resolve(""); err != nil {
		return err
	}
	// The default cube comes first, and its items go by their number alone.
	names := append([]string{reg.Default}, slices.DeleteFunc(reg.Names(), func(name string) bool { return name == reg.Default })...)
	items, failed := 0, 0
	for _, name := range names {
		in, err := inboxOf(name, req)
		if err != nil {
			failed++
			fmt.Fprintf(e.stdout, "cube %s: %v\n", name, err)
			continue
		}
		prefix := name + ":"
		if name == reg.Default {
			prefix = ""
		}
		printInbox(e, in, prefix)
		items += len(in.Items)
	}
	if items > 0 {
		hint := "\n`borg inbox N` shows one in full; `borg answer N …` answers it."
		if len(names) > 1 {
			hint += " An item of another cube than " + reg.Default + " is named with its cube, as in CUBE:N."
		}
		fmt.Fprintln(e.stdout, hint)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d cubes did not answer", failed, len(names))
	}
	return nil
}

// refPrefix returns what stands before the number of an item of a cube
// where `borg inbox` and `borg answer` take it: nothing for the cube that a
// number alone names.
func refPrefix(cube string) string {
	if named, _, err := resolveCube(""); err == nil && named == cube {
		return ""
	}
	return cube + ":"
}

// inboxOf asks one cube for its inbox.
func inboxOf(cube string, req api.InboxRequest) (api.Inbox, error) {
	var in api.Inbox
	c, err := connect(cube, queenWait)
	if err != nil {
		return in, err
	}
	return in, c.call(context.Background(), "POST", "/v1/inbox", req, &in)
}

// printInbox lists a cube's items, each named with the prefix before its
// number.
func printInbox(e *env, in api.Inbox, prefix string) {
	if len(in.Items) == 0 {
		fmt.Fprintf(e.stdout, "cube %s: nothing needs you\n", in.Cube)
		return
	}
	fmt.Fprintf(e.stdout, "cube %s\n", in.Cube)
	for _, i := range in.Items {
		line := fmt.Sprintf("%4s  %-8s  %s  %s", prefix+strconv.FormatInt(i.ID, 10), i.Kind, i.Directive, i.Title)
		if i.Drone != "" {
			line += "  (" + i.Drone + ")"
		}
		if i.Outside != "" {
			line += "  [read outside content]"
		}
		if !i.Closed.IsZero() {
			line += "  " + i.Verdict
		}
		fmt.Fprintln(e.stdout, line)
	}
}

// printItem shows one item in full. ref is how the Queen names it: its
// number, or CUBE:N.
func printItem(e *env, i api.Item, ref string) {
	state := "open"
	if !i.Closed.IsZero() {
		state = i.Verdict + ", " + i.Closed.Local().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(e.stdout, "item %s: %s, %s\n", ref, i.Kind, state)
	from := i.Directive
	if i.Area != "" {
		from += ", area " + i.Area
	}
	if i.Drone != "" {
		from += ", from " + i.Drone
	}
	fmt.Fprintf(e.stdout, "%s, %s\n", from, i.Created.Local().Format("2006-01-02 15:04"))
	if i.Outside != "" {
		fmt.Fprintf(e.stdout, "Its session had read content from outside this machine: %s\n", i.Outside)
	}
	fmt.Fprintf(e.stdout, "\n%s\n", i.Title)
	for _, part := range []string{i.Body, i.Draft} {
		if part != "" {
			fmt.Fprintf(e.stdout, "\n%s\n", strings.TrimRight(part, "\n"))
		}
	}
	switch {
	case !i.Closed.IsZero():
		if i.Answer != "" {
			fmt.Fprintf(e.stdout, "\nAnswer:\n\n%s\n", i.Answer)
		}
	case i.Kind == "question" || i.Kind == "turn":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %s TEXT`, or in the drone's terminal.\n", ref)
	case i.Kind == "approval":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %s accept [TEXT]`, `borg answer %s refuse [WHY]`, or `borg answer %s TEXT`, which leaves it undone.\n", ref, ref, ref)
	case i.Kind == "result":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %s accept`, which closes the directive, or `borg answer %s WHAT IS MISSING`.\n", ref, ref)
	case i.Kind == "plan":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %s accept`, which lets the drone build, or `borg answer %s WHAT TO CHANGE`.\n", ref, ref)
	default:
		fmt.Fprintln(e.stdout, "\nIt closes by itself when this is over.")
	}
}

// cmdAnswer is the Queen's answer to an inbox item: `accept`, `refuse` or
// words for an approval, `accept` or words for a result or a plan, words for a
// question or for a drone that waits for them. Several items named before
// `accept` or `refuse` get that answer each.
func cmdAnswer(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	seen := o.str("seen")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg answer N|CUBE:N… [accept|refuse] [--seen SEAL] [TEXT]")
	}
	isVerdict := func(arg string) bool { return arg == "accept" || arg == "refuse" }
	items := 1
	if at := slices.IndexFunc(rest, isVerdict); at > 1 && !slices.ContainsFunc(rest[:at], func(arg string) bool {
		_, _, err := itemRef(arg, *cube)
		return err != nil
	}) {
		items = at
	}
	refs, rest := rest[:items], rest[items:]
	if len(refs) > 1 && *seen != "" {
		return errors.New("--seen goes with one item")
	}
	req := api.AnswerRequest{Seen: *seen}
	if len(rest) > 0 && isVerdict(rest[0]) {
		req.Verdict, rest = rest[0], rest[1:]
	}
	if len(rest) > 0 {
		if req.Text, err = textFrom(rest, e.stdin); err != nil {
			return err
		}
	}
	answer := func(ref string) (string, error) {
		in, id, err := itemRef(ref, *cube)
		if err != nil {
			return "", err
		}
		c, err := connect(in, queenWait)
		if err != nil {
			return "", err
		}
		one, t := req, api.Text{}
		one.ID = id
		err = c.call(context.Background(), "POST", "/v1/answer", one, &t)
		return t.Text, err
	}
	if len(refs) == 1 {
		text, err := answer(refs[0])
		if err != nil {
			return err
		}
		fmt.Fprintln(e.stdout, text)
		return nil
	}
	failed := 0
	for _, ref := range refs {
		if text, err := answer(ref); err != nil {
			failed++
			fmt.Fprintf(e.stderr, "item %s: %v\n", ref, err)
		} else {
			fmt.Fprintf(e.stdout, "item %s: %s\n", ref, text)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d items were not answered", failed, len(refs))
	}
	return nil
}

func cmdPin(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	remove := o.flag("remove")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return errors.New("usage: borg pin AREA ENTRY [--remove]")
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", "/v1/pin", api.PinRequest{Area: rest[0], Entry: rest[1], Remove: *remove}, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
	return nil
}

// cmdSubscription shows the cube's subscriptions, or marks one, or one of
// its models, as exhausted or as available again.
func cmdSubscription(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	span := o.str("for")
	model := o.str("model")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	req := api.SubscriptionRequest{For: *span, Model: *model}
	switch len(rest) {
	case 0:
	case 2:
		req.Name, req.State = rest[0], rest[1]
	default:
		return errors.New("usage: borg subscription [NAME exhausted [--model MODEL] [--for 5h] | NAME available [--model MODEL]]")
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var subs api.Subscriptions
	if err := c.call(context.Background(), "POST", "/v1/subscription", req, &subs); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e, subs)
	}
	if subs.Text != "" {
		fmt.Fprint(e.stdout, subs.Text)
		return nil
	}
	fmt.Fprintf(e.stdout, "a directive of yours runs at the size %s and the effort %s; a drone that a drone asks for, at %s and %s\n",
		subs.Directive.Size, subs.Directive.Effort, subs.Request.Size, subs.Request.Effort)
	for _, sub := range subs.List {
		state := "available"
		switch {
		case sub.Problem != "":
			state = "not usable: it " + sub.Problem
		case sub.Exhausted && sub.Until.IsZero():
			state = "exhausted"
		case sub.Exhausted:
			state = "exhausted until " + sub.Until.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(e.stdout, "\n%s  %s, %s  %s  drones now: %d\n", sub.Name, sub.Harness, sub.Vendor, state, sub.Live)
		spent := map[string]string{}
		for _, m := range sub.ExhaustedModels {
			spent[m.Model] = "  exhausted"
			if !m.Until.IsZero() {
				spent[m.Model] += " until " + m.Until.Local().Format("2006-01-02 15:04")
			}
		}
		for _, size := range subs.Sizes {
			if model := sub.Models[size]; model != "" {
				fmt.Fprintf(e.stdout, "  %-3s %s%s\n", size, model, spent[model])
			}
		}
		// A model that was named outright is of no size.
		for _, m := range sub.ExhaustedModels {
			if !slices.Contains(slices.Collect(maps.Values(sub.Models)), m.Model) {
				fmt.Fprintf(e.stdout, "  %-3s %s%s\n", "", m.Model, spent[m.Model])
			}
		}
	}
	return nil
}

// cmdUsage shows the bodies that were started and how long they ran.
func cmdUsage(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return errors.New("usage: borg usage [DIRECTIVE]")
	}
	req := api.UsageRequest{}
	if len(rest) == 1 {
		req.Directive = rest[0]
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var u api.Usage
	if err := c.call(context.Background(), "POST", "/v1/usage", req, &u); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e, u)
	}
	for _, part := range []struct {
		title string
		rows  []api.Used
	}{{"by subscription", u.Subscriptions}, {"by directive", u.Directives}} {
		fmt.Fprintf(e.stdout, "%s\n", part.title)
		if len(part.rows) == 0 {
			fmt.Fprintln(e.stdout, "  nothing ran")
		}
		for _, row := range part.rows {
			fmt.Fprintf(e.stdout, "  %-40s %3d started, %d running, %.1f hours\n", row.Name, row.Started, row.Live, row.Hours)
		}
	}
	return nil
}

// cmdRecord shows what happened in a directive, oldest first.
func cmdRecord(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: borg record DIRECTIVE")
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var r api.Record
	if err := c.call(context.Background(), "POST", "/v1/record", api.RecordRequest{Directive: rest[0]}, &r); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e, r)
	}
	fmt.Fprintf(e.stdout, "%s is %s.\n", r.Directive, r.State)
	for _, entry := range r.Entries {
		fmt.Fprintf(e.stdout, "\n%s  %s\n", entry.At.Local().Format("2006-01-02 15:04"), entryHeading(entry))
		if entry.Text != "" {
			fmt.Fprintln(e.stdout, entry.Text)
		}
	}
	return nil
}

// entryHeading says what an entry of a directive's record is, and for an
// inbox item what became of it.
func entryHeading(entry api.Entry) string {
	switch {
	case entry.Item != nil:
		// The text of a question is all of it, and its title the start.
		i := entry.Item
		heading := fmt.Sprintf("item %d, %s from %s", i.ID, i.Kind, i.Drone)
		if entry.Text == "" {
			heading += ": " + i.Title
		}
		heading += "\n"
		switch {
		case i.Closed.IsZero():
			return heading + "It waits for you."
		case i.Verdict == "moot" && i.Answer != "":
			return heading + fmt.Sprintf("moot %s: %s", i.Closed.Local().Format("2006-01-02 15:04"), i.Answer)
		}
		return heading + i.Verdict + " " + i.Closed.Local().Format("2006-01-02 15:04")
	case entry.Kind == "started" || entry.Kind == "ended":
		return entry.Who + " " + entry.Kind
	case entry.Kind == "words":
		return entry.Who
	}
	return entry.Who + ", " + entry.Kind
}

// cmdPresence tells every cube whose vinculum runs which terminal the Queen
// is in. It starts no vinculum and fails for none that is down: an editor
// calls it on every change of window.
func cmdPresence(e *env, args []string) error {
	if inDrone() {
		return errQueenOnly
	}
	if len(args) != 1 {
		return errors.New("usage: borg presence BLOCK|--none")
	}
	block := args[0]
	if block == "--none" {
		block = ""
	}
	reg, err := cubes.Load()
	if err != nil {
		return err
	}
	for _, name := range reg.Names() {
		c := newClient(cubes.SocketPath(reg.Cubes[name].Home))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.call(ctx, "POST", "/v1/presence", api.PresenceRequest{Block: block}, nil)
		cancel()
	}
	return nil
}

func cmdWatch(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	asJSON := o.flag("json")
	if _, err := o.parse(args); err != nil {
		return err
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	res, err := c.send(context.Background(), "GET", "/v1/watch", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for lines.Scan() {
		if *asJSON {
			fmt.Fprintln(e.stdout, lines.Text())
			continue
		}
		var ev api.Event
		if json.Unmarshal(lines.Bytes(), &ev) != nil {
			continue
		}
		fields := []string{ev.At.Format("15:04:05"), ev.Kind}
		for _, f := range []string{ev.Directive, ev.Drone, ev.Detail} {
			if f != "" {
				fields = append(fields, f)
			}
		}
		fmt.Fprintln(e.stdout, strings.Join(fields, "  "))
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return errors.New("the vinculum ended the stream")
}

func cmdCube(e *env, args []string) error {
	if inDrone() {
		return errQueenOnly
	}
	if len(args) == 0 {
		args = []string{"ls"}
	}
	reg, err := cubes.Load()
	if err != nil {
		return err
	}
	switch args[0] {
	case "ls":
		if slices.Contains(args[1:], "--json") {
			type cube struct {
				Name    string `json:"name"`
				Home    string `json:"home"`
				Dir     string `json:"dir,omitempty"`
				Default bool   `json:"default"`
			}
			list := []cube{}
			for _, name := range reg.Names() {
				list = append(list, cube{Name: name, Home: reg.Cubes[name].Home, Dir: startDirOf(reg.Cubes[name].Home), Default: name == reg.Default})
			}
			config, err := cubes.Dir()
			if err != nil {
				return err
			}
			return printJSON(e, map[string]any{"config": config, "cubes": list})
		}
		for _, name := range reg.Names() {
			mark := " "
			if name == reg.Default {
				mark = "*"
			}
			line := fmt.Sprintf("%s %-12s %s", mark, name, reg.Cubes[name].Home)
			if dir := startDirOf(reg.Cubes[name].Home); dir != "" {
				line += "  (directives start in " + dir + ")"
			}
			fmt.Fprintln(e.stdout, line)
		}
		return nil
	case "init":
		return cubeInit(e, reg, args[1:])
	case "add":
		o := newOpts()
		start := o.str("dir", "d")
		rest, err := o.parse(args[1:])
		if err != nil || len(rest) != 2 {
			return errors.New("usage: borg cube add NAME HOME [--dir DIR]")
		}
		name := rest[0]
		dir, err := filepath.Abs(rest[1])
		if err != nil {
			return err
		}
		if *start != "" {
			if *start, err = existingDir(*start); err != nil {
				return err
			}
		}
		if err := addCube(reg, name, dir, *start); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "cube %s at %s\n", name, dir)
		return nil
	case "set-dir":
		o := newOpts()
		none := o.flag("none")
		rest, err := o.parse(args[1:])
		if err != nil || len(rest) == 0 || len(rest) > 2 || *none != (len(rest) == 1) {
			return errors.New("usage: borg cube set-dir NAME DIR | --none")
		}
		req := api.CubeRequest{Dir: new(string)}
		if !*none {
			abs, err := filepath.Abs(rest[1])
			if err != nil {
				return err
			}
			req.Dir = &abs
		}
		cube, err := cubeSettings(rest[0], req)
		if err != nil {
			return err
		}
		if cube.Dir == "" {
			fmt.Fprintf(e.stdout, "cube %s has no directory: a directive starts where you are\n", cube.Name)
		} else {
			fmt.Fprintf(e.stdout, "cube %s: directives start in %s\n", cube.Name, cube.Dir)
		}
		return nil
	case "edit":
		return cubeEdit(e, args[1:])
	case "default":
		if len(args) != 2 {
			return errors.New("usage: borg cube default NAME")
		}
		name, _, err := reg.Resolve(args[1])
		if err != nil {
			return err
		}
		reg.Default = name
		return reg.Save()
	}
	return fmt.Errorf("unknown cube command %q", args[0])
}

// cubeEdit opens a cube's cube.toml in the Queen's editor. When the editor
// has ended, it says what a directive that she starts from where she is
// would start with, as a dry run of `borg new` does, or why none would.
func cubeEdit(e *env, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: borg cube edit [NAME]")
	}
	name, entry, err := resolveCube(strings.Join(args, ""))
	if err != nil {
		return err
	}
	file := filepath.Join(entry.Home, home.CubeFile)
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"))
	if editor == "" {
		return fmt.Errorf("neither VISUAL nor EDITOR names an editor: the settings of the cube %s are in %s", name, file)
	}
	// The variable holds a command line, as in "emacsclient -t".
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, file)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = e.stdin, e.stdout, e.stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("the editor %s: %w", editor, err)
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	c, err := connect(name, queenWait)
	if err != nil {
		return err
	}
	var starts api.Started
	if err := c.call(context.Background(), "POST", "/v1/new", api.NewRequest{Cwd: cwd, DryRun: true}, &starts); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "A directive that you start here in the cube %s, as its settings are now:\n", name)
	printStarting(e, starts)
	return nil
}

// addCube puts a cube in the Queen's list: one whose home exists, or a new
// one, whose home it makes. start, when not empty, becomes the directory
// the cube's directives start in.
func addCube(reg *cubes.Registry, name, dir, start string) error {
	if len(cubes.SocketPath(dir)) > maxSocketPath {
		return fmt.Errorf("%s is too long a path for the vinculum's socket; choose a shorter home", dir)
	}
	if err := reg.Add(name, dir); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "cube.toml")); err != nil {
		h, err := home.Create(dir, name)
		if err != nil {
			return err
		}
		if start != "" {
			if err := h.SetDir(start); err != nil {
				return err
			}
		}
		return reg.Save()
	}
	h, err := home.Open(dir)
	if err != nil {
		return err
	}
	if c, err := h.Cube(); err != nil {
		return err
	} else if c.Name != name {
		return fmt.Errorf("%s is the home of the cube %s, not %s", dir, c.Name, name)
	}
	if err := reg.Save(); err != nil {
		return err
	}
	// The home of a cube that exists is its vinculum's to change.
	if start != "" {
		_, err = cubeSettings(name, api.CubeRequest{Dir: &start})
	}
	return err
}

// cubeSettings changes a cube's settings through its vinculum, and returns
// them as they are then.
func cubeSettings(name string, req api.CubeRequest) (api.Cube, error) {
	var cube api.Cube
	c, err := connect(name, queenWait)
	if err != nil {
		return cube, err
	}
	return cube, c.call(context.Background(), "POST", "/v1/cube", req, &cube)
}

// startDirOf reads the directory of the cube whose home is given; "" when
// it has none or cannot be read.
func startDirOf(cubeHome string) string {
	h, err := home.Open(cubeHome)
	if err != nil {
		return ""
	}
	cube, err := h.Cube()
	if err != nil {
		return ""
	}
	dir, _ := cube.StartDir()
	return dir
}
