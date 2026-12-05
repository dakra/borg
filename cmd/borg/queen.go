package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	model := o.str("model", "m")
	harness := o.str("harness")
	area := o.str("area", "a")
	level := o.str("level", "l")
	worktree := o.flag("worktree", "w")
	grants := o.list("grant", "g")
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
	if *dir == "" {
		*dir = "."
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var started api.Started
	req := api.NewRequest{Name: *name, Words: words, Dir: abs, Harness: *harness, Model: *model, Level: *level, Area: *area, Grants: *grants}
	if *worktree {
		req.Workspace = home.WorkspaceWorktree
	}
	if err := c.call(context.Background(), "POST", "/v1/new", req, &started); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e, started)
	}
	fmt.Fprintf(e.stdout, "%s started for %s\n", started.Drone, started.Directive)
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
			model := dr.Model
			if model == "" {
				model = "default"
			}
			switch {
			case dr.Level != "":
				model += fmt.Sprintf(" (%s, %s)", dr.Level, dr.Subscription)
			case dr.Subscription != "":
				model += fmt.Sprintf(" (%s)", dr.Subscription)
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
			fmt.Fprintf(e.stdout, "%s  %-14s %s/%s  %s (rex: %s)\n", indent, dr.Designation, dr.Harness, model, what, status)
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
	level := o.str("level")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: borg budget DIRECTIVE [--depth N] [--bodies N] [--level LEVEL]")
	}
	req := api.BudgetRequest{Directive: rest[0], Level: *level}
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

// cmdInbox lists what needs the Queen, or shows one item in full.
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
		return errors.New("usage: borg inbox [N] [--all]")
	}
	if len(rest) == 1 {
		if req.ID, err = itemNumber(rest[0]); err != nil {
			return err
		}
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var in api.Inbox
	if err := c.call(context.Background(), "POST", "/v1/inbox", req, &in); err != nil {
		return err
	}
	switch {
	case *asJSON:
		return printJSON(e, in)
	case req.ID != 0:
		printItem(e, in.Items[0])
	case len(in.Items) == 0:
		fmt.Fprintf(e.stdout, "cube %s: nothing needs you\n", in.Cube)
	default:
		fmt.Fprintf(e.stdout, "cube %s\n", in.Cube)
		for _, i := range in.Items {
			line := fmt.Sprintf("%4d  %-8s  %s  %s", i.ID, i.Kind, i.Directive, i.Title)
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
		fmt.Fprintln(e.stdout, "\n`borg inbox N` shows one in full; `borg answer N …` answers it.")
	}
	return nil
}

func printItem(e *env, i api.Item) {
	state := "open"
	if !i.Closed.IsZero() {
		state = i.Verdict + ", " + i.Closed.Local().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(e.stdout, "item %d: %s, %s\n", i.ID, i.Kind, state)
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
	case i.Kind == "question":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %d TEXT`, or in the drone's terminal.\n", i.ID)
	case i.Kind == "approval":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %d accept`, or `borg answer %d refuse WHY`.\n", i.ID, i.ID)
	case i.Kind == "result":
		fmt.Fprintf(e.stdout, "\nAnswer with `borg answer %d accept`, which closes the directive, or `borg answer %d WHAT IS MISSING`.\n", i.ID, i.ID)
	default:
		fmt.Fprintln(e.stdout, "\nIt closes by itself when this is over.")
	}
}

// cmdAnswer is the Queen's answer to an inbox item: `accept` or `refuse` for
// an approval or a result, words for a question.
func cmdAnswer(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	seen := o.str("seen")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: borg answer N [accept|refuse] [--seen SEAL] [TEXT]")
	}
	req := api.AnswerRequest{Seen: *seen}
	if req.ID, err = itemNumber(rest[0]); err != nil {
		return err
	}
	rest = rest[1:]
	if len(rest) > 0 && (rest[0] == "accept" || rest[0] == "refuse") {
		req.Verdict, rest = rest[0], rest[1:]
	}
	if len(rest) > 0 {
		if req.Text, err = textFrom(rest, e.stdin); err != nil {
			return err
		}
	}
	c, err := connect(*cube, queenWait)
	if err != nil {
		return err
	}
	var t api.Text
	if err := c.call(context.Background(), "POST", "/v1/answer", req, &t); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, t.Text)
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

// cmdSubscription shows the cube's subscriptions, or marks one as exhausted
// or as available again.
func cmdSubscription(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	span := o.str("for")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	req := api.SubscriptionRequest{For: *span}
	switch len(rest) {
	case 0:
	case 2:
		req.Name, req.State = rest[0], rest[1]
	default:
		return errors.New("usage: borg subscription [NAME exhausted [--for 5h] | NAME available]")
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
	if len(subs.List) == 0 {
		fmt.Fprintln(e.stdout, "This cube has no subscriptions.toml: a drone runs on the harness and model that are named when it starts.")
		return nil
	}
	fmt.Fprintf(e.stdout, "levels, the weakest first: %s; default %s\n", strings.Join(subs.Levels, ", "), subs.Default)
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
		for _, level := range subs.Levels {
			if model := sub.Models[level]; model != "" {
				fmt.Fprintf(e.stdout, "  %-10s %s\n", level, model)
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
				Default bool   `json:"default"`
			}
			list := []cube{}
			for _, name := range reg.Names() {
				list = append(list, cube{Name: name, Home: reg.Cubes[name].Home, Default: name == reg.Default})
			}
			return printJSON(e, map[string]any{"cubes": list})
		}
		for _, name := range reg.Names() {
			mark := " "
			if name == reg.Default {
				mark = "*"
			}
			fmt.Fprintf(e.stdout, "%s %-12s %s\n", mark, name, reg.Cubes[name].Home)
		}
		return nil
	case "add":
		if len(args) != 3 {
			return errors.New("usage: borg cube add NAME HOME")
		}
		name := args[1]
		dir, err := filepath.Abs(args[2])
		if err != nil {
			return err
		}
		if len(cubes.SocketPath(dir)) > maxSocketPath {
			return fmt.Errorf("%s is too long a path for the vinculum's socket; choose a shorter home", dir)
		}
		if err := reg.Add(name, dir); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, "cube.toml")); err == nil {
			h, err := home.Open(dir)
			if err != nil {
				return err
			}
			if c, err := h.Cube(); err != nil {
				return err
			} else if c.Name != name {
				return fmt.Errorf("%s is the home of the cube %s, not %s", dir, c.Name, name)
			}
		} else if _, err := home.Create(dir, name); err != nil {
			return err
		}
		if err := reg.Save(); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "cube %s at %s\n", name, dir)
		return nil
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
