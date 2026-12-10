package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
)

// cubeInit makes a cube for the directory the Queen is in, and starts a
// drone there that helps her set it up.
func cubeInit(e *env, reg *cubes.Registry, args []string) error {
	o := newOpts()
	dir := o.str("dir", "d")
	records := o.str("home")
	use := o.str("use")
	yes := o.flag("yes", "y")
	noGuide := o.flag("no-guide")
	guideHarness := o.str("harness")
	model := o.str("model", "m")
	rest, err := o.parse(args)
	if err != nil || len(rest) > 1 {
		return errors.New("usage: borg cube init [NAME] [--dir DIR] [--home HOME] [--use SUBSCRIPTIONS] [--yes] [--no-guide] [--harness HARNESS] [--model MODEL]")
	}
	given := cubePlan{dir: *dir, home: *records, use: words(*use)}
	if len(rest) == 1 {
		given.name = rest[0]
	}
	shared := sharedSubscriptions()
	subs, err := home.ReadSubscriptions("", shared)
	if err != nil {
		return err
	}
	guide := ""
	if !*noGuide {
		guide = *guideHarness
	}
	if lacks := notReady(guide); len(lacks) > 0 {
		return errors.New("this machine is not ready for a cube:\n  " + strings.Join(lacks, "\n  "))
	}
	q := e.asker()
	if *yes {
		q = nil
	}
	if q != nil {
		fmt.Fprint(q.out, "This makes a cube: one independent set of directives, areas and drones.\nEnter takes the answer in brackets.\n\n")
	}
	plan, err := settleCube(reg, given, subs, q)
	if err != nil {
		return err
	}
	// Without a harness named, the drone that helps runs in the harness of
	// the cube's first subscription.
	if !*noGuide && *guideHarness == "" {
		i := slices.IndexFunc(subs.Catalogue, func(sub home.Subscription) bool { return sub.Name == plan.use[0] })
		if lacks := notReady(subs.Catalogue[i].Harness); len(lacks) > 0 {
			return errors.New("this machine is not ready for a cube:\n  " + strings.Join(lacks, "\n  "))
		}
	}
	if err := addCube(reg, plan.name, plan.home, plan.dir); err != nil {
		return err
	}
	h, err := home.Open(plan.home)
	if err == nil {
		err = h.AddSettings(cubeLines(plan.use, subs, shared))
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "cube %s: its records are in %s, and its directives start in %s\n", plan.name, plan.home, plan.dir)
	if reg.Default != plan.name {
		fmt.Fprintf(e.stdout, "Your default cube is %s: name this one with --cube %s, or make it the default with `borg cube default %s`.\n",
			reg.Default, plan.name, plan.name)
	}
	if *noGuide {
		return nil
	}
	c, err := connect(plan.name, queenWait)
	if err == nil {
		var started api.Started
		req := api.NewRequest{
			Name: "set-up", Words: cubeGuide(plan.name, plan.dir), CubeDir: true, Harness: *guideHarness, Model: *model,
			Workflow: home.WorkflowAuto,
		}
		if err = c.call(context.Background(), "POST", "/v1/new", req, &started); err == nil {
			where := "the Rex session borg-" + plan.name
			if os.Getenv("REX_BLOCK") != "" {
				where = "this Rex session"
			}
			fmt.Fprintf(e.stdout, "%s helps you set it up: its terminal is a tab in %s\n", started.Drone, where)
			return nil
		}
	}
	return fmt.Errorf("the cube is made, but the drone that helps you set it up did not start: %w", err)
}

// rexAndGit says what is wrong with Rex and with git on this machine, each
// in a sentence, and "" where nothing is.
func rexAndGit() (rexLack, gitLack string) {
	r := &rex.Rex{}
	if err := r.Check(); err != nil {
		rexLack = "rex is not on your PATH: drones run in Rex terminals"
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), queenWait)
		defer cancel()
		if _, err := r.Sessions(ctx); err != nil {
			rexLack = fmt.Sprintf("Rex does not answer: %v", err)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		gitLack = "git is not on your PATH"
	}
	return rexLack, gitLack
}

// notReady lists what a cube needs and this machine lacks: Rex and its
// server, git, a harness, and the harness named guide, when one is named.
func notReady(guide string) []string {
	rexLack, gitLack := rexAndGit()
	lacks := slices.DeleteFunc([]string{rexLack, gitLack}, func(lack string) bool { return lack == "" })
	// A harness is started by its name.
	names := harness.Names
	found := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		_, err := exec.LookPath(name)
		return err != nil
	})
	switch {
	case len(found) == 0:
		lacks = append(lacks, "no harness is on your PATH: a drone runs in one of "+strings.Join(names, ", ")+", signed in")
	case slices.Contains(names, guide) && !slices.Contains(found, guide):
		lacks = append(lacks, fmt.Sprintf("the drone that helps you set the cube up runs in %s, which is not on your PATH: "+
			"name another with --harness, of %s, or make the cube without that drone with --no-guide",
			guide, strings.Join(found, ", ")))
	}
	return lacks
}

// onTerminal reports whether f is a terminal: a character device other than
// the null device.
func onTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}

// asker asks the Queen on her terminal.
type asker struct {
	in  *bufio.Reader
	out io.Writer
}

// asker returns the one that asks the Queen, the same for all of a
// command, or nil where stdin is no terminal.
func (e *env) asker() *asker {
	if f, ok := e.stdin.(*os.File); ok && e.q == nil && onTerminal(f) {
		e.q = &asker{in: bufio.NewReader(f), out: e.stdout}
	}
	return e.q
}

// ask prints a question with the answer that Enter gives, and returns what
// she typed, or that answer.
func (q *asker) ask(question, def string) (string, error) {
	if def == "" {
		fmt.Fprintf(q.out, "%s: ", question)
	} else {
		fmt.Fprintf(q.out, "%s [%s]: ", question, def)
	}
	line, err := q.in.ReadString('\n')
	if err != nil {
		fmt.Fprintln(q.out)
		return "", errors.New("stopped before the last answer: nothing was made")
	}
	return cmp.Or(strings.TrimSpace(line), def), nil
}

// settle returns one answer as check takes it: the one she gives when
// asked, asked again with the reason while check refuses it. Without her
// to ask, q is nil, and the answer is def.
func (q *asker) settle(question, def string, check func(string) (string, error)) (string, error) {
	if q == nil {
		return check(def)
	}
	for {
		answer, err := q.ask(question, def)
		if err != nil {
			return "", err
		}
		if answer, err = check(answer); err == nil {
			return answer, nil
		}
		fmt.Fprintf(q.out, "  %v\n", err)
	}
}

// cubePlan is the cube that `borg cube init` makes.
type cubePlan struct {
	name string
	dir  string   // where its directives start
	home string   // where its records are kept
	use  []string // the subscriptions its drones run on, in the order they are tried
}

// settleCube completes given, which holds what the Queen named on the
// command line. q asks her for the rest, each with an answer that Enter
// takes; without q those answers are taken. They are the current
// directory, its name, a directory of that name under borg's data, and the
// subscriptions that subs uses.
func settleCube(reg *cubes.Registry, given cubePlan, subs home.Subscriptions, q *asker) (cubePlan, error) {
	// settle returns one answer: the one she named, else the one she gives
	// when asked, else def. check returns an answer as it is taken, or why
	// it cannot be.
	settle := func(question, named, def string, check func(string) (string, error)) (string, error) {
		if named != "" {
			return check(named)
		}
		return q.settle(question, def, check)
	}
	var plan cubePlan
	cwd, err := filepath.Abs(".")
	if err != nil {
		return plan, err
	}
	if plan.dir, err = settle("Directory where its drones start", given.dir, cwd, existingDir); err != nil {
		return plan, err
	}

	name := home.Slug(filepath.Base(plan.dir))
	if q != nil && reg.Check(name) != nil {
		name = ""
	}
	if plan.name, err = settle("Name of the cube", given.name, name, func(name string) (string, error) {
		if name == "" {
			return "", errors.New("name the cube: `borg cube init NAME`")
		}
		return name, reg.Check(name)
	}); err != nil {
		return plan, err
	}

	data, err := cubes.DataDir()
	if err != nil {
		return plan, err
	}
	plan.home, err = settle("Directory for its records, which borg keeps", given.home, filepath.Join(data, plan.name), func(dir string) (string, error) {
		dir, err := absolute(dir)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(dir, "cube.toml")); err == nil {
			return "", fmt.Errorf("%s is the home of a cube already: register that one with `borg cube add NAME HOME`", dir)
		}
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			return "", fmt.Errorf("%s is not empty; a new cube needs a directory of its own", dir)
		}
		if len(cubes.SocketPath(dir)) > maxSocketPath {
			return "", fmt.Errorf("%s is too long a path for the vinculum's socket; choose a shorter one", dir)
		}
		return dir, nil
	})
	if err != nil {
		return plan, err
	}

	all := names(subs.Catalogue)
	if q != nil && given.use == nil {
		fmt.Fprintf(q.out, "Your subscriptions: %s.\n", strings.Join(all, ", "))
	}
	_, err = settle("Subscriptions its drones run on, in the order they are tried", strings.Join(given.use, " "), strings.Join(names(subs.List), " "),
		func(answer string) (string, error) {
			use, err := namesOf(answer, all)
			plan.use = use
			return answer, err
		})
	return plan, err
}

// names returns the names of subscriptions.
func names(list []home.Subscription) []string {
	var of []string
	for _, sub := range list {
		of = append(of, sub.Name)
	}
	return of
}

// namesOf reads an answer that names some of names, at least one, each
// once.
func namesOf(answer string, names []string) ([]string, error) {
	list := words(answer)
	if len(list) == 0 {
		return nil, fmt.Errorf("name at least one of %s", strings.Join(names, ", "))
	}
	for i, name := range list {
		if !slices.Contains(names, name) {
			return nil, fmt.Errorf("%q is not one of %s", name, strings.Join(names, ", "))
		}
		if slices.Contains(list[:i], name) {
			return nil, fmt.Errorf("%s is named twice", name)
		}
	}
	return list, nil
}

// cubeLines returns the settings of a new cube's cube.toml: the
// subscriptions it uses, and every other setting commented out with the
// value that subs, read from the shared file, gives it, so that the Queen
// sees what she can set. Where the subscriptions are those that the shared
// file uses, their line is commented out as well, and the cube follows that
// file.
func cubeLines(use []string, subs home.Subscriptions, sharedPath string) string {
	var b strings.Builder
	shared := tilde(sharedPath)
	fmt.Fprintf(&b, `# What this cube's drones run on. Of size, effort, workflow, use, namer and
# [request], what this file leaves out, %s
# says, and only that file defines accounts and APIs. A line commented out
# shows a value the setting can take. Every line after one in [ ] belongs to
# that table: a setting of a table needs its [ ] line, and the others stand
# above the first.

# A directive you start that names none: its size, one of %s, and its
# effort, one of %s.
# size = %q
# effort = %q

# How the drone of a directive you start works with you, where neither you
# nor its area names it: %s, or a file NAME.md of yours in
# %s.
# workflow = %q

# The accounts this cube uses, in the order they are tried; without it,
# those that %s uses.
`, shared, strings.Join(home.Sizes, ", "), strings.Join(harness.Efforts, ", "), subs.Size, subs.Effort,
		builtInWorkflows(), tilde(filepath.Join(filepath.Dir(sharedPath), home.WorkflowsDir)), subs.Workflow, shared)
	line := "use = [" + quoted(use) + "]\n"
	if slices.Equal(use, names(subs.List)) {
		line = "# " + line
	}
	b.WriteString(line)
	if len(subs.APIs) > 0 {
		namer := subs.APIs[0].Name
		if subs.Namer != nil && *subs.Namer != "" {
			namer = *subs.Namer
		}
		fmt.Fprintf(&b, "\n# The API whose model names a directive you start without --name; \"\" for\n# none, which leaves the name to its first words.\n# namer = %q\n", namer)
	}
	fmt.Fprintf(&b, "\n# A drone that a drone asks for, where it names none.\n# [request]\n# size = %q\n# effort = %q\n", subs.Request.Size, subs.Request.Effort)
	reviews := []string{"other?"}
	if flow, err := home.ReadWorkflow(filepath.Join(filepath.Dir(sharedPath), home.WorkflowsDir), subs.Workflow); err == nil {
		reviews = flow.Reviews
	}
	fmt.Fprintf(&b, "\n# The reviews of a workflow in this cube, in the place of those its file\n"+
		"# names: \"other\", a subscription this cube uses or a harness, as there.\n"+
		"# Only this file sets them.\n# [reviews]\n# %s = [%s]\n", subs.Workflow, quoted(reviews))
	b.WriteString("\n# The most that a directive you start may spend, with all that is asked for\n# under it. Only this file sets it; where it says nothing, what is shown holds\n# for a directive that names no size or effort.\n# [budget]\n")
	budget := home.DefaultBudget
	for _, setting := range [][2]string{
		{fmt.Sprintf("depth = %d", budget.Depth), "how many directives deep requests may go"},
		{fmt.Sprintf("bodies = %d", budget.Bodies), "how many drones may run at once"},
		{fmt.Sprintf("size = %q", subs.Size), "the largest a request may name; without it, the directive's"},
		{fmt.Sprintf("effort = %q", subs.Effort), "the highest a request may name; without it, the directive's"},
	} {
		fmt.Fprintf(&b, "# %-19s# %s\n", setting[0], setting[1])
	}
	return b.String()
}

// builtInWorkflows names the workflows that are built in.
func builtInWorkflows() string { return home.WorkflowTalk + " or " + home.WorkflowAuto }

// quoted returns names as the items of a TOML array.
func quoted(names []string) string {
	items := make([]string, len(names))
	for i, name := range names {
		items[i] = strconv.Quote(name)
	}
	return strings.Join(items, ", ")
}

// tilde writes a path below the user's home directory with a leading ~.
func tilde(path string) string {
	if dir, err := os.UserHomeDir(); err == nil {
		if rest, ok := strings.CutPrefix(path, dir+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return path
}

// absolute returns a path as an absolute one. A leading ~ is the user's
// home directory, as a shell would have made it.
func absolute(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[1:])
	}
	return filepath.Abs(path)
}

// existingDir returns a directory's absolute path, or says that it is none.
func existingDir(path string) (string, error) {
	dir, err := absolute(path)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return dir, nil
}

// areaAdd starts a drone in a directory, which proposes an area for it.
func areaAdd(e *env, args []string) error {
	if inDrone() {
		return errors.New("this command is the Queen's; a drone proposes an area with `borg act area`")
	}
	o := newOpts()
	cube := o.str("cube")
	size := o.str("size", "s")
	effort := o.str("effort", "e")
	runsIn := o.str("harness")
	model := o.str("model", "m")
	asJSON := o.flag("json")
	rest, err := o.parse(args)
	if err != nil || len(rest) > 1 {
		return errors.New("usage: borg area add [DIR] [--size SIZE | --model MODEL] [--effort EFFORT] [--harness HARNESS]")
	}
	dir, err := filepath.Abs(strings.Join(rest, ""))
	if err != nil {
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
	for _, a := range l.Areas {
		if a.Host == "" && slices.ContainsFunc(a.Projects, func(project string) bool { return sameDir(project, dir) }) {
			return fmt.Errorf("%s is a project of the area %s already: `borg area %s` shows it", dir, a.Name, a.Name)
		}
	}
	req := api.NewRequest{
		Name: strings.TrimRight("area-"+home.Slug(filepath.Base(dir)), "-"), Words: areaGuide(dir), Dir: dir,
		Harness: *runsIn, Model: *model, Size: *size, Effort: *effort, Workflow: home.WorkflowAuto,
	}
	var started api.Started
	if err := c.call(context.Background(), "POST", "/v1/new", req, &started); err != nil {
		return err
	}
	return printStarted(e, started, *asJSON)
}

// sameDir reports whether two paths name one directory.
func sameDir(a, b string) bool {
	one, err := os.Stat(a)
	if err != nil {
		return false
	}
	other, err := os.Stat(b)
	return err == nil && os.SameFile(one, other)
}
