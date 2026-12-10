package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
)

// signInWait is how long a harness has to say whether it is signed in.
var signInWait = 10 * time.Second

// signIn is what a harness says about an account.
type signIn struct {
	// said is false where the harness has no command that says, or the
	// command did not run to its end.
	said bool
	// in and out name the account's models the harness is signed in for,
	// and those it is not.
	in, out []string
}

func (s signIn) signedIn() bool  { return s.said && len(s.out) == 0 }
func (s signIn) signedOut() bool { return s.said && len(s.in) == 0 }

// String says it as the end of a sentence about the harness.
func (s signIn) String() string {
	switch {
	case !s.said:
		return "does not say whether it is signed in"
	case len(s.in) == 0:
		return "is not signed in"
	case len(s.out) > 0:
		return "is signed in, but not for " + strings.Join(s.out, ", ")
	}
	return "is signed in"
}

// scan asks the harnesses of this machine.
type scan struct {
	adapters map[string]harness.Adapter
	// said holds what each sign-in command answered, so that none runs
	// twice: whether it exited with 0, or nil where it did not run to its
	// end. A command is named by its words and its config directory.
	said map[string]*bool
}

// exits runs a harness's command and returns whether it exited with 0, or
// nil where it did not run to its end in time. env, unless empty, is one
// more variable of its environment.
func exits(argv []string, env string) *bool {
	ctx, cancel := context.WithTimeout(context.Background(), signInWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if env != "" {
		cmd.Env = append(os.Environ(), env)
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if ctx.Err() != nil || err != nil && (!errors.As(err, &exit) || exit.ExitCode() < 0) {
		return nil
	}
	zero := err == nil
	return &zero
}

// signedIn asks a subscription's harness whether its account is signed in
// for each of the subscription's models. The account is the one in the
// subscription's config directory.
func (s *scan) signedIn(sub home.Subscription) signIn {
	a := s.adapters[sub.Harness]
	var config string
	if name := a.ConfigEnv(); name != "" && sub.Config != "" {
		config = name + "=" + sub.Config
	}
	state := signIn{said: true}
	for _, size := range home.Sizes {
		model, has := sub.Models[size]
		if !has || slices.Contains(state.in, model) || slices.Contains(state.out, model) {
			continue
		}
		argv := a.SignedIn(model)
		if argv == nil {
			return signIn{}
		}
		command := config + "\x00" + strings.Join(argv, "\x00")
		in, asked := s.said[command]
		if !asked {
			in = exits(argv, config)
			s.said[command] = in
		}
		switch {
		case in == nil:
			return signIn{}
		case *in:
			state.in = append(state.in, model)
		default:
			state.out = append(state.out, model)
		}
	}
	return state
}

// account is a harness's own account with the models of one vendor, and
// what the harness says about it.
type account struct {
	sub   home.Subscription
	state signIn
}

// onMachine is a harness as this machine has it.
type onMachine struct {
	name      string
	installed bool
	// accounts holds its own account for each vendor whose models are known
	// for it, the vendors sorted.
	accounts []account
}

// look returns the harnesses in the order of harness.Names. A harness is
// installed when its name is on PATH, which is how a drone starts it.
func (s *scan) look() []onMachine {
	var all []onMachine
	for _, name := range harness.Names {
		h := onMachine{name: name}
		if _, err := exec.LookPath(name); err == nil {
			h.installed = true
			for _, vendor := range home.Vendors(name) {
				sub, _ := home.OwnAccount(name, vendor)
				sub.Name = name
				h.accounts = append(h.accounts, account{sub, s.signedIn(sub)})
			}
		}
		all = append(all, h)
	}
	return all
}

// state says what the machine has of the harness, as the end of a sentence
// about it.
func (h onMachine) state() string {
	switch {
	case !h.installed:
		return "is not on your PATH"
	case len(h.accounts) == 1:
		return h.accounts[0].state.String()
	}
	var in []string
	said := true
	for _, a := range h.accounts {
		if a.state.signedIn() {
			in = append(in, a.sub.Vendor)
		}
		said = said && a.state.said
	}
	switch {
	case len(in) > 0:
		return "is signed in for the models of " + strings.Join(in, ", ")
	case !said:
		return signIn{}.String()
	}
	return "is not signed in for the models borg knows for it"
}

// setupPlan is what `borg setup` writes.
type setupPlan struct {
	list      []home.Subscription
	directive home.At // of a directive the Queen starts
	request   home.At // of a drone that a drone asks for
}

// words splits an answer at spaces and commas.
func words(answer string) []string {
	return strings.Fields(strings.ReplaceAll(answer, ",", " "))
}

// parseAt reads a size and an effort from an answer that names either one
// or both. What it does not name stays as in def.
func parseAt(answer string, def home.At) (home.At, error) {
	at := def
	var size, effort bool
	for _, word := range words(answer) {
		switch {
		case !size && slices.Contains(home.Sizes, word):
			at.Size, size = word, true
		case !effort && slices.Contains(harness.Efforts, word):
			at.Effort, effort = word, true
		default:
			return def, fmt.Errorf("name a size, of %s, and an effort, of %s, such as `xl xhigh`",
				strings.Join(home.Sizes, ", "), strings.Join(harness.Efforts, ", "))
		}
	}
	return at, nil
}

// lower returns the one of a and b that comes first in order.
func lower(order []string, a, b string) string {
	if slices.Index(order, a) < slices.Index(order, b) {
		return a
	}
	return b
}

// settleSetup makes the plan from what the machine has. q asks the Queen,
// each time with an answer that Enter takes; without q those answers are
// taken. They are every harness that is installed and not known to be
// signed out, on its own account, and the size and effort that are built
// in, with no more for a drone that a drone asks for than for a directive.
// A harness that runs the models of several vendors is listed only with
// the vendors she names, once for each, and counts as signed out when it
// is for one of them.
func settleSetup(found []onMachine, q *asker) (setupPlan, error) {
	builtIn, err := home.ReadSubscriptions("", "")
	if err != nil {
		return setupPlan{}, err
	}
	plan := setupPlan{directive: home.At{Size: builtIn.Size, Effort: builtIn.Effort}, request: builtIn.Request}

	offered := map[string][]home.Subscription{}
	var names, def, skipped []string
	for _, h := range found {
		if !h.installed || len(h.accounts) == 0 {
			continue
		}
		accounts := h.accounts
		if len(h.accounts) > 1 {
			var vendors []string
			for _, a := range h.accounts {
				vendors = append(vendors, a.sub.Vendor)
			}
			if q != nil {
				fmt.Fprintf(q.out, "%s runs the models of several vendors: %s.\n", h.name, strings.Join(vendors, ", "))
			}
			question := fmt.Sprintf("The vendors your drones use it for, the preferred one first, such as `%s %s`, or skip to leave %s out",
				vendors[len(vendors)-1], vendors[0], h.name)
			_, err := q.settle(question, "skip", func(answer string) (string, error) {
				accounts = nil
				if answer == "skip" {
					return answer, nil
				}
				for _, vendor := range words(answer) {
					i := slices.Index(vendors, vendor)
					if i < 0 {
						return "", fmt.Errorf("%q is not one of %s", vendor, strings.Join(vendors, ", "))
					}
					if slices.ContainsFunc(accounts, func(a account) bool { return a.sub.Vendor == vendor }) {
						return "", fmt.Errorf("%s is named twice", vendor)
					}
					accounts = append(accounts, h.accounts[i])
				}
				if len(accounts) == 0 {
					return "", fmt.Errorf("name at least one of %s, or skip", strings.Join(vendors, ", "))
				}
				return answer, nil
			})
			if err != nil {
				return plan, err
			}
			if len(accounts) == 0 {
				skipped = append(skipped, h.name)
				continue
			}
		}
		signedOut := false
		for _, a := range accounts {
			if len(accounts) > 1 {
				a.sub.Name += "-" + a.sub.Vendor
			}
			if len(h.accounts) > 1 && !a.state.signedIn() {
				fmt.Fprintf(q.out, "  for the models of %s, %s %s\n", a.sub.Vendor, h.name, a.state)
			}
			offered[h.name] = append(offered[h.name], a.sub)
			signedOut = signedOut || a.state.signedOut()
		}
		names = append(names, h.name)
		if !signedOut {
			def = append(def, h.name)
		}
	}
	switch {
	case len(names) == 0 && len(skipped) > 0:
		return plan, fmt.Errorf("there is no harness to list: %s is listed only with the vendors of its models, which `borg setup` asks for on a terminal",
			strings.Join(skipped, ", "))
	case len(names) == 0:
		return plan, fmt.Errorf("there is no harness to list: a drone runs in one of %s, signed in", strings.Join(harness.Names, ", "))
	case len(def) == 0 && q == nil:
		return plan, fmt.Errorf("none of %s is signed in: sign in to one, then run `borg setup` again", strings.Join(names, ", "))
	}

	_, err = q.settle("The harnesses your drones run in, the preferred one first", strings.Join(def, " "),
		func(answer string) (string, error) {
			list, err := namesOf(answer, names)
			if err != nil {
				return "", err
			}
			plan.list = nil
			for _, name := range list {
				plan.list = append(plan.list, offered[name]...)
			}
			return answer, nil
		})
	if err != nil {
		return plan, err
	}

	if q != nil {
		fmt.Fprintf(q.out, "A drone runs on a model of a size, of %s, at an effort, of %s.\n",
			strings.Join(home.Sizes, ", "), strings.Join(harness.Efforts, ", "))
	}
	ask := func(question string, at *home.At) error {
		_, err := q.settle(question, at.Size+" "+at.Effort, func(answer string) (string, error) {
			named, err := parseAt(answer, *at)
			if err != nil {
				return "", err
			}
			*at = named
			return answer, nil
		})
		return err
	}
	if err := ask("Size and effort of a directive you start", &plan.directive); err != nil {
		return plan, err
	}
	plan.request = home.At{
		Size:   lower(home.Sizes, plan.request.Size, plan.directive.Size),
		Effort: lower(harness.Efforts, plan.request.Effort, plan.directive.Effort),
	}
	return plan, ask("Size and effort of a drone that a drone asks for", &plan.request)
}

// subscriptionLines returns a subscription on a harness's own account as
// the file lists it.
func subscriptionLines(sub home.Subscription) string {
	lines := fmt.Sprintf("[[subscription]]\nname = %q\nharness = %q\n", sub.Name, sub.Harness)
	if home.VendorOf(sub.Harness) == "" {
		lines += fmt.Sprintf("vendor = %q\n", sub.Vendor)
	}
	return lines
}

// file returns the plan as the content of subscriptions.toml.
func (p setupPlan) file() string {
	var b strings.Builder
	fmt.Fprintf(&b, `# What your drones run on, in every cube whose cube.toml does not say.
# `+"`borg setup`"+` checks this file against the machine.

# A directive you start.
size = %q
effort = %q

# How its drone works with you, where neither you, its area nor its cube
# names a workflow: %s, or a file NAME.md of yours in the
# directory workflows beside this file.
# workflow = %q

# The accounts below that drones run on, in the order they are tried, where
# a cube's cube.toml names none. An account left out of it is
# defined and not used. Without it, all are used, in the order below.
# use = [%s]

# A drone that a drone asks for.
[request]
size = %q
effort = %q

# Your accounts. A drone runs on the first one that has a model of its size.
`, p.directive.Size, p.directive.Effort, builtInWorkflows(), home.WorkflowTalk, quoted(names(p.list)), p.request.Size, p.request.Effort)
	for _, sub := range p.list {
		b.WriteString(subscriptionLines(sub) + "\n")
	}
	b.WriteString(`# Another account with a harness names the harness's config directory:
#
# [[subscription]]
# name = "work"
# harness = "claude"
# config = "~/.claude-work"
# models = { xl = "opus" }    # where the account's model of a size is another
`)
	return b.String()
}

// writeWorkflows writes the workflows that are built in as files into dir,
// where there is no such directory yet, for the Queen to change. It returns
// the names of the files it wrote.
func writeWorkflows(dir string) ([]string, error) {
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var wrote []string
	for _, w := range home.BuiltInWorkflows() {
		name := w.Name + ".md"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(home.WorkflowFile(w)), 0o644); err != nil {
			return wrote, err
		}
		wrote = append(wrote, name)
	}
	return wrote, nil
}

// indent puts two spaces before each line of text that is not empty.
func indent(text string) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		if line != "\n" {
			b.WriteString("  ")
		}
		b.WriteString(line)
	}
	return b.String()
}

// runsAt says what a drone at a size and an effort runs on where nothing
// else is named: the model of the first subscription that has one.
func (s *scan) runsAt(subs home.Subscriptions, at home.At) string {
	for _, sub := range subs.List {
		if model := sub.Models[at.Size]; model != "" {
			return fmt.Sprintf("%s's %s at %s", sub.Harness, model, harness.EffortOn(s.adapters[sub.Harness], model, at.Effort))
		}
	}
	return "no model, as no subscription has one of the size " + at.Size
}

// check prints each subscription of a list with what this machine has for
// it, and returns those of them that used names and a drone cannot run on,
// each as a sentence. of says whose list it is, as the end of "the
// subscription NAME".
func (s *scan) check(out io.Writer, list []home.Subscription, used []string, of string) []string {
	var lacks []string
	for _, sub := range list {
		var state string
		bad := true
		a, known := s.adapters[sub.Harness]
		_, missing := exec.LookPath(sub.Harness)
		switch {
		case !known:
			state = fmt.Sprintf("names the unknown harness %q", sub.Harness)
		case missing != nil:
			state = sub.Harness + " is not on your PATH"
		case sub.Config == "":
			says := s.signedIn(sub)
			state, bad = sub.Harness+" "+says.String(), says.signedOut()
		case a.ConfigEnv() == "":
			state = fmt.Sprintf("names a config directory, and %s takes none", sub.Harness)
		default:
			if _, err := existingDir(sub.Config); err != nil {
				state = fmt.Sprintf("its config directory, %s, is not there", sub.Config)
				break
			}
			says := s.signedIn(sub)
			state, bad = fmt.Sprintf("%s, in %s, %s", sub.Harness, sub.Config, says), says.signedOut()
		}
		fmt.Fprintf(out, "  %s: %s\n", sub.Name, state)
		if bad && slices.Contains(used, sub.Name) {
			lacks = append(lacks, fmt.Sprintf("the subscription %s%s: %s", sub.Name, of, state))
		}
	}
	return lacks
}

// cmdSetup looks at what this machine has for drones to run on. Where
// borg's config directory has no subscriptions.toml, it asks the Queen what
// her drones run on and writes one. Where it has one, that file and the
// subscriptions her cubes use are checked against the machine. With no cube
// yet and nothing missing, it asks whether to make one.
func cmdSetup(e *env, args []string) error {
	if inDrone() {
		return errQueenOnly
	}
	o := newOpts()
	yes := o.flag("yes", "y")
	if rest, err := o.parse(args); err != nil || len(rest) > 0 {
		return errors.New("usage: borg setup [--yes]")
	}
	dir, err := cubes.Dir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, home.SubscriptionsFile)
	reg, err := cubes.Load()
	if err != nil {
		return err
	}
	q := e.asker()
	if *yes {
		q = nil
	}
	out := e.stdout

	s := &scan{adapters: harness.Adapters("", ""), said: map[string]*bool{}}
	found := s.look()
	rexLack, gitLack := rexAndGit()
	// A lack is a sentence that begins with what is lacking.
	_, rexState, _ := strings.Cut(rexLack, " ")
	_, gitState, _ := strings.Cut(gitLack, " ")
	fmt.Fprintln(out, "On this machine:")
	fmt.Fprintf(out, "  %-7s %s\n", "rex", cmp.Or(rexState, "answers"))
	fmt.Fprintf(out, "  %-7s %s\n", "git", cmp.Or(gitState, "is on your PATH"))
	for _, h := range found {
		fmt.Fprintf(out, "  %-7s %s\n", h.name, h.state())
	}
	lacks := slices.DeleteFunc([]string{rexLack, gitLack}, func(lack string) bool { return lack == "" })

	var subs home.Subscriptions
	switch _, err := os.Stat(path); {
	case errors.Is(err, fs.ErrNotExist):
		if q != nil {
			fmt.Fprintf(out, "\nThis writes %s, which says what your drones run on in every cube.\nEnter takes the answer in brackets.\n\n", path)
		}
		plan, err := settleSetup(found, q)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		// The file can hold the keys of APIs.
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(plan.file())
		if err = cmp.Or(err, f.Close()); err != nil {
			os.Remove(path)
			return err
		}
		if subs, err = home.ReadSubscriptions("", path); err != nil {
			return err
		}
		fmt.Fprintf(out, "\nwrote %s:\n\n%s\n", path, indent(plan.file()))
		fmt.Fprintf(out, "Where nothing else is named, a directive runs on %s, and a drone that a drone asks for on %s.\n",
			s.runsAt(subs, plan.directive), s.runsAt(subs, plan.request))
		// She may have listed a harness that is signed out.
		lacks = append(lacks, s.check(io.Discard, subs.List, names(subs.List), "")...)
	case err != nil:
		return err
	default:
		if subs, err = home.ReadSubscriptions("", path); err != nil {
			return err
		}
		written, err := home.ReadSubscriptionsFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "\n%s:\n  a directive of yours runs at the size %s and the effort %s; a drone that a drone asks for, at %s and %s\n",
			path, subs.Size, subs.Effort, subs.Request.Size, subs.Request.Effort)
		if written.Use != nil {
			fmt.Fprintf(out, "  a cube without a use of its own runs on %s, in this order\n", strings.Join(names(subs.List), ", "))
		}
		if len(written.List) == 0 {
			fmt.Fprintln(out, "  it lists no subscriptions, so the built-in one holds:")
		}
		lacks = append(lacks, s.check(out, subs.Catalogue, names(subs.List), "")...)

		// The harnesses that could be listed: each with its first account
		// that is signed in, or that the harness says nothing about.
		var unlisted string
		var add []home.Subscription
		for _, h := range found {
			listed := slices.ContainsFunc(subs.Catalogue, func(sub home.Subscription) bool { return sub.Harness == h.name })
			i := slices.IndexFunc(h.accounts, func(a account) bool { return a.state.signedIn() || !a.state.said })
			if h.installed && !listed && i >= 0 {
				unlisted += fmt.Sprintf("  %s %s\n", h.name, h.state())
				add = append(add, h.accounts[i].sub)
			}
		}
		if len(add) > 0 {
			lead := "To list one, add its lines to the file"
			if len(written.List) == 0 {
				lead += " after those of the built-in subscription, whose place a list in the file takes"
				add = append(slices.Clone(subs.Catalogue), add...)
			}
			if written.Use != nil {
				lead += ", and its name to use"
			}
			fmt.Fprintf(out, "\nInstalled, and not on the list:\n%s%s:\n", unlisted, lead)
			for _, sub := range add {
				fmt.Fprintf(out, "\n%s", indent(subscriptionLines(sub)))
			}
		}
	}

	flows := filepath.Join(dir, home.WorkflowsDir)
	wrote, err := writeWorkflows(flows)
	if err != nil {
		return err
	}
	if len(wrote) > 0 {
		fmt.Fprintf(out, "\nwrote %s in %s: how the drone of a directive you start works with you.\n"+
			"Change them as you like, or add a file of your own beside them; `workflow` in %s names the one a directive follows.\n",
			strings.Join(wrote, " and "), flows, home.SubscriptionsFile)
	}
	workflows, err := home.Workflows(flows)
	if err != nil {
		return err
	}
	for _, name := range workflows {
		flow, err := home.ReadWorkflow(flows, name)
		for _, r := range flow.ParsedReviews() {
			if _, by := subs.Reviewer(r); err == nil && by != nil {
				err = fmt.Errorf("the workflow %s: %w", name, by)
			}
		}
		if err != nil {
			fmt.Fprintf(out, "\n%v\n", err)
			lacks = append(lacks, err.Error())
		}
	}
	if !slices.Contains(workflows, subs.Workflow) {
		lacks = append(lacks, fmt.Sprintf("%s: workflow names %s, and there is no such workflow in %s", path, subs.Workflow, flows))
	}

	for _, name := range reg.Names() {
		file := filepath.Join(reg.Cubes[name].Home, home.CubeFile)
		uses, err := home.ReadSubscriptions(file, path)
		var own home.Subscriptions
		if err == nil {
			own, err = home.ReadCubeSubscriptions(file)
		}
		if err == nil && own.Workflow != "" && !slices.Contains(workflows, own.Workflow) {
			err = fmt.Errorf("its workflow is %s, and there is no such workflow in %s", own.Workflow, flows)
		}
		for _, flow := range slices.Sorted(maps.Keys(own.Reviews)) {
			if err == nil && !slices.Contains(workflows, flow) {
				err = fmt.Errorf("[reviews] names the workflow %s, and there is no such workflow in %s", flow, flows)
			}
		}
		switch {
		case err != nil:
			fmt.Fprintf(out, "\nThe cube %s: %v\n", name, err)
			lacks = append(lacks, fmt.Sprintf("the cube %s: %v", name, err))
		case own.Use != nil:
			fmt.Fprintf(out, "\nThe cube %s uses %s:\n", name, strings.Join(own.Use, ", "))
			lacks = append(lacks, s.check(out, uses.List, own.Use, " of the cube "+name)...)
		}
	}

	switch {
	case len(lacks) > 0:
		return errors.New("this machine is not ready:\n  " + strings.Join(lacks, "\n  "))
	case len(reg.Cubes) > 0:
		return nil
	}
	const later = "`borg cube init` makes one for the directory you are in."
	if q == nil {
		fmt.Fprintln(out, "\nYou have no cube yet: "+later)
		return nil
	}
	fmt.Fprintln(out)
	// Input that ends here is a no: the file is written.
	answer, _ := q.settle("You have no cube yet. Make one now", "yes", func(answer string) (string, error) {
		switch strings.ToLower(answer) {
		case "yes", "y":
			return "yes", nil
		case "no", "n":
			return "no", nil
		}
		return "", errors.New("answer yes or no")
	})
	if answer != "yes" {
		fmt.Fprintln(out, later)
		return nil
	}
	fmt.Fprintln(out)
	return cubeInit(e, reg, nil)
}
