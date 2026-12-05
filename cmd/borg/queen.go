package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	req := api.NewRequest{Name: *name, Words: words, Dir: abs, Harness: *harness, Model: *model, Area: *area}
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
			what := dr.Activity
			switch {
			case dr.CloneOf != "":
				what += fmt.Sprintf(", clone of %s for question %d", dr.CloneOf, dr.Question)
			case dr.Question != 0:
				what += fmt.Sprintf(", for question %d", dr.Question)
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
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: borg budget DIRECTIVE [--depth N] [--bodies N]")
	}
	req := api.BudgetRequest{Directive: rest[0]}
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
