package main

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
)

// ownAccount returns a harness's own account with a vendor's models, as
// `borg setup` lists it.
func ownAccount(t *testing.T, name, vendor string) home.Subscription {
	t.Helper()
	sub, ok := home.OwnAccount(name, vendor)
	if !ok {
		t.Fatalf("no models are known for %s with those of %q", name, vendor)
	}
	sub.Name = name
	return sub
}

// stand-ins for the harnesses, which answer the command that says whether
// one is signed in. Claude Code is signed out in a config directory named
// signed-out, Codex is signed in only in a config directory, and pi lists
// the models of Anthropic and the smallest one of OpenAI, and for it and
// the next one of OpenAI another whose name begins like it.
var standIns = map[string]string{
	"claude": `[ "$1 $2" = "auth status" ] && [ "${CLAUDE_CONFIG_DIR##*/}" != signed-out ]`,
	"codex":  `[ "$1 $2" = "login status" ] && [ -n "$CODEX_HOME" ]`,
	"pi": `[ "$1" = "--list-models" ] || exit 2
case "$2" in
claude-*) set -- "$2" ;;
gpt-6-luna | github-copilot/gpt-6-luna) set -- gpt-6-luna-decisions gpt-6-luna ;;
gpt-6.1-terra) set -- gpt-6.1-terra-preview ;;
*) echo "No models matching \"$2\"" && exit ;;
esac
echo "provider        model                 context  max-out  thinking  images"
printf 'github-copilot  %s  1M  128K  yes  yes\n' "$@"`,
}

// standIn puts the stand-in for a harness in a directory. It adds each
// call to the file that CALLS names.
func standIn(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ -z \"$CALLS\" ] || echo \"${0##*/} $*\" >> \"$CALLS\"\n" + standIns[name] + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// newScan returns a scan that has asked nothing yet.
func newScan() *scan {
	return &scan{adapters: harness.Adapters("", ""), said: map[string]*bool{}}
}

func TestAHarnessSaysWhetherItIsSignedIn(t *testing.T) {
	bin := t.TempDir()
	for name := range standIns {
		standIn(t, bin, name)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("PATH", bin)
	t.Setenv("CALLS", calls)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	s := newScan()
	says := func(name, vendor, config string) signIn {
		sub := ownAccount(t, name, vendor)
		sub.Config = config
		return s.signedIn(sub)
	}
	// called returns the calls since it was last asked.
	called := func() []string {
		t.Helper()
		content, err := os.ReadFile(calls)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		os.Remove(calls)
		return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	}

	// One command says it for all of an account's models, and is run once.
	if state := says("claude", "", ""); !state.signedIn() || len(state.in) != 4 || state.String() != "is signed in" {
		t.Errorf("Claude Code on its own account: %+v", state)
	}
	if got := called(); !slices.Equal(got, []string{"claude auth status"}) {
		t.Errorf("Claude Code was asked with %q", got)
	}
	// The account is the one in the subscription's config directory.
	if state := says("claude", "", "/accounts/signed-out"); !state.signedOut() || state.String() != "is not signed in" {
		t.Errorf("Claude Code in a config directory that is signed out: %+v", state)
	}
	if state := says("codex", "", ""); !state.signedOut() {
		t.Errorf("Codex on its own account: %+v", state)
	}
	if state := says("codex", "", "/accounts/plus"); !state.signedIn() {
		t.Errorf("Codex in a config directory: %+v", state)
	}
	called()
	// pi is asked for each model, and for one that serves two sizes once.
	if state := says("pi", "anthropic", ""); !state.signedIn() || len(state.in) != 4 {
		t.Errorf("pi with the models of Anthropic: %+v", state)
	}
	if state := says("pi", "openai", ""); state.signedIn() || state.signedOut() || state.String() != "is signed in, but not for gpt-6.1-terra, gpt-6.2-sol, gpt-6.2-astra" {
		t.Errorf("pi with the models of OpenAI: %+v, %s", state, state)
	}
	if state := says("pi", "google", ""); !state.signedOut() || len(state.out) != 3 {
		t.Errorf("pi with the models of Google: %+v", state)
	}
	if got := called(); len(got) != 11 || got[0] != "pi --list-models claude-haiku-5.5" {
		t.Errorf("pi was asked with %q", got)
	}
	// A model is also listed by its provider and its name.
	named := ownAccount(t, "pi", "openai")
	named.Models = map[string]string{"s": "github-copilot/gpt-6-luna", "m": "openai/gpt-6-luna"}
	if state := s.signedIn(named); !slices.Equal(state.in, []string{"github-copilot/gpt-6-luna"}) || !slices.Equal(state.out, []string{"openai/gpt-6-luna"}) {
		t.Errorf("pi with models that name their provider: %+v", state)
	}
	called()
	// agy has no command that says.
	if state := says("agy", "", ""); state.said || state.signedIn() || state.signedOut() || state.String() != "does not say whether it is signed in" {
		t.Errorf("agy: %+v", state)
	}

	// What was asked is not asked again.
	var states []string
	for _, h := range s.look() {
		states = append(states, h.name+" "+h.state())
	}
	if want := []string{
		"claude is signed in", "codex is not signed in", "agy is not on your PATH", "pi is signed in for the models of anthropic",
	}; !slices.Equal(states, want) {
		t.Errorf("the machine has %q\nwant            %q", states, want)
	}
	if got := called(); !slices.Equal(got, []string{""}) {
		t.Errorf("the harnesses were asked again with %q", got)
	}

	// A subscription is checked against the machine. One that is used,
	// and that a drone cannot run on, is a lack.
	work := t.TempDir()
	standIn(t, bin, "agy")
	list := []home.Subscription{ownAccount(t, "claude", ""), ownAccount(t, "claude", ""), ownAccount(t, "agy", ""), ownAccount(t, "agy", "")}
	list[0].Name, list[0].Config = "work", work
	list[1].Name, list[1].Config = "gone", filepath.Join(work, "none")
	list[3].Name, list[3].Config = "gem", work
	var said bytes.Buffer
	lacks := s.check(&said, list, []string{"work", "gone", "agy"}, " of the cube t")
	if want := "  work: claude, in " + work + ", is signed in\n  gone: its config directory, " + work + "/none, is not there\n" +
		"  agy: agy does not say whether it is signed in\n  gem: names a config directory, and agy takes none\n"; said.String() != want {
		t.Errorf("the list is said to be:\n%s\nwant:\n%s", said.String(), want)
	}
	if want := []string{
		"the subscription gone of the cube t: its config directory, " + work + "/none, is not there",
	}; !slices.Equal(lacks, want) {
		t.Errorf("the list lacks %q\nwant           %q", lacks, want)
	}

	// A harness that is not there, or that does not answer in time, says
	// nothing.
	t.Setenv("PATH", t.TempDir())
	if state := newScan().signedIn(ownAccount(t, "claude", "")); state.said {
		t.Errorf("Claude Code where it is not installed: %+v", state)
	}
	slow := t.TempDir()
	if err := os.WriteFile(filepath.Join(slow, "claude"), []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", slow)
	wait := signInWait
	signInWait = 200 * time.Millisecond
	t.Cleanup(func() { signInWait = wait })
	began := time.Now()
	if state := newScan().signedIn(ownAccount(t, "claude", "")); state.said || time.Since(began) > 3*time.Second {
		t.Errorf("Claude Code that does not answer: %+v, after %s", state, time.Since(began))
	}
}

func TestSetupAsks(t *testing.T) {
	in, out := signIn{said: true, in: []string{"a"}}, signIn{said: true, out: []string{"a"}}
	one := func(name string, state signIn) onMachine {
		return onMachine{name: name, installed: true, accounts: []account{{ownAccount(t, name, ""), state}}}
	}
	pi := onMachine{name: "pi", installed: true, accounts: []account{
		{ownAccount(t, "pi", "anthropic"), in}, {ownAccount(t, "pi", "google"), out}, {ownAccount(t, "pi", "openai"), signIn{}},
	}}
	found := []onMachine{one("claude", in), one("codex", out), one("agy", signIn{}), pi}
	asked := func(found []onMachine, typed string) (setupPlan, string, error) {
		var said bytes.Buffer
		plan, err := settleSetup(found, &asker{in: bufio.NewReader(strings.NewReader(typed)), out: &said})
		return plan, said.String(), err
	}
	listed := func(plan setupPlan) string {
		var names []string
		for _, sub := range plan.list {
			names = append(names, strings.TrimSpace(sub.Name+" "+sub.Config))
			if sub.Harness != sub.Name {
				t.Errorf("the subscription %s is one of %s", sub.Name, sub.Harness)
			}
		}
		return strings.Join(names, " ")
	}
	high := home.At{Size: "l", Effort: "high"}

	// Enter takes the answer in brackets: the harnesses that are not known
	// to be signed out, without the one that runs several vendors' models,
	// at the size and effort that are built in.
	plan, said, err := asked(found, "\n\n\n\n")
	if err != nil || listed(plan) != "claude agy" || plan.directive != high || plan.request != high {
		t.Errorf("with Enter four times the plan is %+v, %v", plan, err)
	}
	if want := "pi runs the models of several vendors: anthropic, google, openai.\n" +
		"The vendors your drones use it for, the preferred one first, such as `openai anthropic`, or skip to leave pi out [skip]: " +
		"The harnesses your drones run in, the preferred one first [claude agy]: " +
		"A drone runs on a model of a size, of s, m, l, xl, at an effort, of low, medium, high, xhigh, max.\n" +
		"Size and effort of a directive you start [l high]: Size and effort of a drone that a drone asks for [l high]: "; said != want {
		t.Errorf("it asked %q\nwant     %q", said, want)
	}

	// What she names is taken: a vendor, an order, a size and an effort.
	plan, said, err = asked(found, "anthropic\npi codex, claude\nxl xhigh\n\n")
	if err != nil || listed(plan) != "pi codex claude" || plan.list[0].Vendor != "anthropic" || plan.list[0].Models["l"] != "claude-opus-5.5" ||
		plan.directive != (home.At{Size: "xl", Effort: "xhigh"}) || plan.request != high {
		t.Errorf("with all of it named the plan is %+v, %v", plan, err)
	}
	if !strings.Contains(said, "the preferred one first [claude agy pi]: ") || strings.Contains(said, "for the models of") {
		t.Errorf("with a vendor named it asked %q", said)
	}
	// The file it makes reads as the plan.
	path := filepath.Join(t.TempDir(), home.SubscriptionsFile)
	if err := os.WriteFile(path, []byte(plan.file()), 0o644); err != nil {
		t.Fatal(err)
	}
	subs, err := home.ReadSubscriptions("", path)
	if err != nil || !reflect.DeepEqual(subs.List, plan.list) || subs.Size != "xl" || subs.Effort != "xhigh" || subs.Request != high {
		t.Errorf("the file reads as %+v, %v\n%s", subs, err, plan.file())
	}

	// Each of several vendors is a subscription, in the order she names
	// them, at the place of the harness.
	plan, said, err = asked(found, "openai, anthropic\npi claude\n\n\n")
	var vendors []string
	for _, sub := range plan.list {
		vendors = append(vendors, sub.Name+" "+sub.Harness+" "+sub.Vendor)
	}
	if want := []string{"pi-openai pi openai", "pi-anthropic pi anthropic", "claude claude anthropic"}; err != nil || !slices.Equal(vendors, want) ||
		plan.list[0].Models["l"] != "gpt-6.2-sol" || !strings.Contains(said, "  for the models of openai, pi does not say whether it is signed in\n") {
		t.Errorf("with two vendors named the plan is %q, %v, after %q", vendors, err, said)
	}

	// What a drone runs on is the first subscription's model of the size,
	// at the effort its harness runs that model at.
	s := newScan()
	small := ownAccount(t, "claude", "")
	small.Models = map[string]string{"s": "haiku"}
	onAgy := home.Subscriptions{List: []home.Subscription{small, ownAccount(t, "agy", ""), ownAccount(t, "claude", "")}}
	if got := s.runsAt(onAgy, home.At{Size: "xl", Effort: "max"}); got != "agy's gemini-4-carbon at high" {
		t.Errorf("at xl and max a drone runs on %s", got)
	}
	if got := s.runsAt(onAgy, home.At{Size: "s", Effort: "max"}); got != "claude's haiku at max" {
		t.Errorf("at s and max a drone runs on %s", got)
	}
	if got := s.runsAt(home.Subscriptions{List: onAgy.List[:1]}, high); got != "no model, as no subscription has one of the size l" {
		t.Errorf("where no subscription has the size a drone runs on %s", got)
	}

	// One of the two can be named alone, and a drone that a drone asks for
	// is offered no more than a directive.
	plan, said, err = asked(found, "\n\nm\n\n")
	if want := (home.At{Size: "m", Effort: "high"}); err != nil || plan.directive != want || plan.request != want ||
		!strings.Contains(said, "a drone that a drone asks for [m high]: ") {
		t.Errorf("with the size m the plan is %+v, %v, after %q", plan, err, said)
	}
	plan, said, err = asked(found, "\n\nmedium xl\nlow\n")
	if err != nil || plan.directive != (home.At{Size: "xl", Effort: "medium"}) || plan.request != (home.At{Size: "l", Effort: "low"}) ||
		!strings.Contains(said, "a drone that a drone asks for [l medium]: ") {
		t.Errorf("with the effort first the plan is %+v, %v, after %q", plan, err, said)
	}

	// An answer that cannot be is asked for again, with the reason.
	plan, said, err = asked(found, "mistral\nopenai skip\n,\ngoogle google\nanthropic google\nvim\npi pi\ncodex\nhuge\nxl l\ns max\n\n")
	if err != nil || listed(plan) != "codex" || plan.directive != (home.At{Size: "s", Effort: "max"}) || plan.request != (home.At{Size: "s", Effort: "high"}) {
		t.Errorf("with answers that cannot be the plan is %+v, %v", plan, err)
	}
	for _, why := range []string{
		`"mistral" is not one of anthropic, google, openai`, `"skip" is not one of anthropic, google, openai`,
		"name at least one of anthropic, google, openai, or skip", "google is named twice", "for the models of google, pi is not signed in",
		`"vim" is not one of claude, codex, agy, pi`, "pi is named twice",
		"name a size, of s, m, l, xl, and an effort, of low, medium, high, xhigh, max, such as `xl xhigh`",
	} {
		if !strings.Contains(said, "  "+why+"\n") {
			t.Errorf("it does not say %q:\n%s", why, said)
		}
	}
	if n := strings.Count(said, "name a size, of"); n != 2 {
		t.Errorf("it refused %d answers for the size and effort, want 2:\n%s", n, said)
	}
	// With a vendor it is signed out for, the harness is not offered.
	if strings.Contains(said, "the preferred one first [claude agy pi]: ") {
		t.Errorf("pi is offered with a vendor it is signed out for:\n%s", said)
	}
	// Where every harness is signed out, none is offered.
	plan, said, err = asked(found[1:2], "\ncodex\n\n\n")
	if err != nil || listed(plan) != "codex" || !strings.Contains(said, "the preferred one first: ") || !strings.Contains(said, "  name at least one of codex\n") {
		t.Errorf("with one harness that is signed out the plan is %+v, %v, after %q", plan, err, said)
	}
	// Input that ends makes nothing.
	if _, _, err := asked(found, "\n\n"); err == nil || !strings.Contains(err.Error(), "nothing was made") {
		t.Errorf("input that ends: %v", err)
	}

	// Without her to ask, the answers in brackets are taken.
	if plan, err := settleSetup(found, nil); err != nil || listed(plan) != "claude agy" || plan.directive != high || plan.request != high {
		t.Errorf("without asking the plan is %+v, %v", plan, err)
	}
	if _, err := settleSetup(found[1:2], nil); err == nil || !strings.Contains(err.Error(), "none of codex is signed in: sign in to one, then run `borg setup` again") {
		t.Errorf("without asking, with one harness that is signed out: %v", err)
	}
	if _, err := settleSetup([]onMachine{{name: "claude"}, {name: "pi"}}, nil); err == nil ||
		!strings.Contains(err.Error(), "there is no harness to list: a drone runs in one of claude, codex, agy, pi, signed in") {
		t.Errorf("without asking, with no harness installed: %v", err)
	}
	// A harness that runs several vendors' models is not listed unasked.
	if _, err := settleSetup([]onMachine{pi}, nil); err == nil ||
		!strings.Contains(err.Error(), "there is no harness to list: pi is listed only with the vendors of its models, which `borg setup` asks for on a terminal") {
		t.Errorf("without asking, with pi alone: %v", err)
	}
}

func TestSetup(t *testing.T) {
	w := newWorld(t)
	root := filepath.Dir(w.home)
	// Only stand-ins are on PATH: Rex, git, and three of the harnesses.
	bin := filepath.Join(root, "only")
	bare := filepath.Join(root, "bare")
	for name := range standIns {
		standIn(t, bin, name)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{bin, bare} {
		for name, path := range map[string]string{"rex": filepath.Join(filepath.Dir(w.bin), "rex"), "git": git} {
			if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	setup := func(config string, path string, args ...string) (string, error) {
		cmd := w.queen(append([]string{"setup"}, args...)...)
		cmd.Env = append(onPath(w.env, path), "BORG_CONFIG_DIR="+config, "HOME="+root, "CLAUDE_CONFIG_DIR=", "CODEX_HOME=")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	config := filepath.Join(root, "config")
	shared := filepath.Join(config, home.SubscriptionsFile)
	read := func(path string) string {
		t.Helper()
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	machine := "On this machine:\n  rex     answers\n  git     is on your PATH\n  claude  is signed in\n  codex   is not signed in\n" +
		"  agy     is not on your PATH\n  pi      is signed in for the models of anthropic\n\n"

	// The first time it writes the file, with the harnesses that are
	// installed and not signed out. Without a terminal it asks nothing.
	out, err := setup(config, bin)
	if err != nil || !strings.HasPrefix(out, machine+"wrote "+shared+":\n\n  # What your drones run on") ||
		!strings.HasSuffix(out, "\nWhere nothing else is named, a directive runs on claude's opus at high, and a drone that a drone asks for on claude's opus at high.\n"+
			wroteWorkflows(config)) {
		t.Fatalf("borg setup printed, %v:\n%s", err, out)
	}
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file, which can hold keys, has the mode %v, %v", info.Mode().Perm(), err)
	}
	written := read(shared)
	if !strings.Contains(written, "size = \"l\"\neffort = \"high\"\n") || !strings.Contains(written, "[[subscription]]\nname = \"claude\"\nharness = \"claude\"\n") ||
		strings.Count(written, "\n[[subscription]]") != 1 || !strings.Contains(written, "\n# defined and not used. Without it, all are used, in the order below.\n# use = [\"claude\"]\n\n") ||
		!strings.Contains(out, indent(written)) {
		t.Errorf("it wrote:\n%s\nand printed:\n%s", written, out)
	}

	// It wrote the workflows that are built in as files, which say what
	// the built-in ones say.
	flows := filepath.Join(config, home.WorkflowsDir)
	for _, builtIn := range home.BuiltInWorkflows() {
		if got, err := home.ReadWorkflow(flows, builtIn.Name); err != nil || !reflect.DeepEqual(got, builtIn) {
			t.Errorf("the file of the workflow %s says %+v, %v", builtIn.Name, got, err)
		}
		if file := read(filepath.Join(flows, builtIn.Name+".md")); !strings.Contains(file, "\n# Where the drone puts a question to you:") {
			t.Errorf("the file of the workflow %s does not say what its setting does:\n%s", builtIn.Name, file)
		}
	}

	// After that it checks the file against the machine, and names a
	// harness that is signed in and not listed. The workflows are hers:
	// it writes none where the directory is there.
	talk, auto := filepath.Join(flows, "talk.md"), filepath.Join(flows, "auto.md")
	w.write(talk, "+++\n+++\nAsk me first.\n")
	if err := os.Remove(auto); err != nil {
		t.Fatal(err)
	}
	out, err = setup(config, bin)
	if _, gone := os.Stat(auto); read(talk) != "+++\n+++\nAsk me first.\n" || !errors.Is(gone, fs.ErrNotExist) {
		t.Errorf("a second borg setup wrote workflows where the directory was there: talk.md is %q, auto.md: %v", read(talk), gone)
	}
	if want := machine + shared + ":\n  a directive of yours runs at the size l and the effort high; a drone that a drone asks for, at l and high\n" +
		"  claude: claude is signed in\n\n" +
		"Installed, and not on the list:\n  pi is signed in for the models of anthropic\nTo list one, add its lines to the file:\n\n" +
		"  [[subscription]]\n  name = \"pi\"\n  harness = \"pi\"\n  vendor = \"anthropic\"\n"; err != nil || out != want {
		t.Errorf("a second borg setup printed, %v:\n%s\nwant:\n%s", err, out, want)
	}
	if read(shared) != written {
		t.Errorf("a second borg setup changed the file:\n%s", read(shared))
	}

	// A review that is by none of the subscriptions or harnesses is named.
	typo := filepath.Join(flows, "typo.md")
	w.write(typo, "+++\nreviews = [\"cluade?\"]\n+++\nBuild.\n")
	if out, err = setup(config, bin); err == nil ||
		!strings.Contains(out, "\nthe workflow typo: the review cluade is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined\n") {
		t.Errorf("borg setup with a review by nobody printed, %v:\n%s", err, out)
	}
	if err := os.Remove(typo); err != nil {
		t.Fatal(err)
	}

	// A subscription that drones cannot run on is named, and is an error.
	accounts := filepath.Join(root, "accounts")
	for _, name := range []string{"work", "signed-out"} {
		if err := os.MkdirAll(filepath.Join(accounts, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.write(shared, `size = "xl"
[request]
effort = "medium"
[[subscription]]
name = "max"
harness = "claude"
[[subscription]]
name = "work"
harness = "claude"
config = "~/accounts/work"
[[subscription]]
name = "old"
harness = "claude"
config = "`+accounts+`/signed-out"
[[subscription]]
name = "gone"
harness = "codex"
config = "`+accounts+`/none"
[[subscription]]
name = "plus"
harness = "codex"
[[subscription]]
name = "copilot"
harness = "pi"
vendor = "openai"
[[subscription]]
name = "gem"
harness = "agy"
[[subscription]]
name = "odd"
harness = "vim"
vendor = "none"
models = { s = "x" }
`)
	out, err = setup(config, bin)
	lacks := []string{
		"old: claude, in " + accounts + "/signed-out, is not signed in",
		"gone: its config directory, " + accounts + "/none, is not there",
		"plus: codex is not signed in",
		"gem: agy is not on your PATH",
		`odd: names the unknown harness "vim"`,
	}
	if want := machine + shared + ":\n  a directive of yours runs at the size xl and the effort high; a drone that a drone asks for, at l and medium\n" +
		"  max: claude is signed in\n  work: claude, in " + accounts + "/work, is signed in\n  " + lacks[0] + "\n  " + lacks[1] + "\n  " + lacks[2] + "\n" +
		"  copilot: pi is signed in, but not for gpt-6.1-terra, gpt-6.2-sol, gpt-6.2-astra\n  " + lacks[3] + "\n  " + lacks[4] + "\n" +
		"borg: this machine is not ready:\n  the subscription " + strings.Join(lacks, "\n  the subscription ") + "\n"; err == nil || out != want {
		t.Errorf("borg setup with subscriptions that cannot run printed, %v:\n%s\nwant:\n%s", err, out, want)
	}

	// A file without a list leaves the built-in one, and a list it gets
	// takes that one's place.
	w.write(shared, "size = \"xl\"\n")
	out, err = setup(config, bin)
	if want := machine + shared + ":\n  a directive of yours runs at the size xl and the effort high; a drone that a drone asks for, at l and high\n" +
		"  it lists no subscriptions, so the built-in one holds:\n  claude: claude is signed in\n\n" +
		"Installed, and not on the list:\n  pi is signed in for the models of anthropic\n" +
		"To list one, add its lines to the file after those of the built-in subscription, whose place a list in the file takes:\n\n" +
		"  [[subscription]]\n  name = \"claude\"\n  harness = \"claude\"\n\n" +
		"  [[subscription]]\n  name = \"pi\"\n  harness = \"pi\"\n  vendor = \"anthropic\"\n"; err != nil || out != want {
		t.Errorf("borg setup with a file that has no list printed, %v:\n%s\nwant:\n%s", err, out, want)
	}

	// A subscription that no use names is checked, and is no lack. A
	// cube's own use is checked as well; a cube's file without one is not.
	w.write(shared, "use = [\"max\"]\n[[subscription]]\nname = \"max\"\nharness = \"claude\"\n[[subscription]]\nname = \"team\"\nharness = \"codex\"\n")
	own := filepath.Join(w.home, home.CubeFile)
	cube := read(own)
	w.write(own, cube+"size = \"s\"\n")
	out, err = setup(config, bin)
	if want := machine + shared + ":\n  a directive of yours runs at the size l and the effort high; a drone that a drone asks for, at l and high\n" +
		"  a cube without a use of its own runs on max, in this order\n  max: claude is signed in\n  team: codex is not signed in\n\n" +
		"Installed, and not on the list:\n  pi is signed in for the models of anthropic\nTo list one, add its lines to the file, and its name to use:\n\n" +
		"  [[subscription]]\n  name = \"pi\"\n  harness = \"pi\"\n  vendor = \"anthropic\"\n"; err != nil || out != want {
		t.Errorf("borg setup with a subscription that is not used printed, %v:\n%s\nwant:\n%s", err, out, want)
	}
	w.write(own, cube+"use = [\"team\", \"max\"]\n")
	if out, err := setup(config, bin); err == nil || !strings.Contains(out, "\nThe cube t uses team, max:\n  team: codex is not signed in\n  max: claude is signed in\n") ||
		!strings.HasSuffix(out, "borg: this machine is not ready:\n  the subscription team of the cube t: codex is not signed in\n") {
		t.Errorf("with a cube's own use: %v\n%s", err, out)
	}
	for content, why := range map[string]string{
		"use = [\"nope\"]\n": own + ": use names nope, and " + shared + " defines no subscription of that name\n",
		"[[subscription]]\nname = \"mine\"\nharness = \"claude\"\n": own + ": the block of the subscription mine belongs in " + shared +
			", and a cube names the subscriptions it uses with use = [\"mine\"]\n",
		"size = \"huge\"\n":               own + `: the size, "huge", is not one of s, m, l, xl` + "\n",
		"[reviews]\ntlak = [\"other\"]\n": "[reviews] names the workflow tlak, and there is no such workflow in " + filepath.Join(config, home.WorkflowsDir) + "\n",
	} {
		w.write(own, cube+content)
		if out, err := setup(config, bin); err == nil || !strings.Contains(out, "\nThe cube t: "+why) {
			t.Errorf("with a cube's file that says %q: %v\n%s", content, err, out)
		}
	}
	w.write(own, cube)
	w.write(shared, "use = [\"nope\"]\n")
	if out, err := setup(config, bin); err == nil || !strings.Contains(out, "borg: "+shared+": use names nope, and "+shared+" defines no subscription of that name\n") {
		t.Errorf("with a use of a subscription that is not defined: %v\n%s", err, out)
	}
	w.write(shared, "size = \"huge\"\n")
	if out, err := setup(config, bin); err == nil || !strings.Contains(out, "borg: "+shared+`: the size, "huge", is not one of s, m, l, xl`) {
		t.Errorf("with a file that cannot be read: %v\n%s", err, out)
	}

	// A workflow whose file cannot be read is a lack, and so is a setting
	// that names a workflow that is not there.
	w.write(shared, written)
	mine := filepath.Join(flows, "mine.md")
	w.write(mine, "+++\nquestions = \"aloud\"\n+++\n")
	if out, err := setup(config, bin); err == nil || !strings.Contains(out, mine+`: questions is "aloud", and not reply or inbox`) {
		t.Errorf("with a workflow that cannot be read: %v\n%s", err, out)
	}
	w.write(mine, "+++\nquestions = \"reply\"\n+++\nAsk me first.\n")
	w.write(shared, "workflow = \"mine\"\n"+written)
	if out, err := setup(config, bin); err != nil {
		t.Errorf("with a workflow of her own: %v\n%s", err, out)
	}
	w.write(shared, "workflow = \"none-such\"\n"+written)
	if out, err := setup(config, bin); err == nil || !strings.Contains(out, shared+": workflow names none-such, and there is no such workflow in "+flows) {
		t.Errorf("with a workflow that is not there: %v\n%s", err, out)
	}

	// With no cube yet it says how one is made, also with --yes.
	for i, args := range [][]string{nil, {"--yes"}} {
		fresh := filepath.Join(root, "fresh", string(rune('a'+i)))
		out, err := setup(fresh, bin, args...)
		if err != nil || !strings.HasSuffix(out, "claude's opus at high.\n"+wroteWorkflows(fresh)+"\nYou have no cube yet: `borg cube init` makes one for the directory you are in.\n") {
			t.Errorf("borg setup %v with no cube printed, %v:\n%s", args, err, out)
		}
		if _, err := os.Stat(filepath.Join(fresh, "cubes.toml")); err == nil {
			t.Errorf("borg setup %v made a cube without a terminal", args)
		}
	}

	// What a cube needs besides is looked for, and the file is written
	// without it. Without a harness there is nothing to write.
	lone := filepath.Join(root, "lone")
	standIn(t, lone, "claude")
	fresh := filepath.Join(root, "fresh", "lone")
	out, err = setup(fresh, lone)
	if err == nil || !strings.HasPrefix(out, "On this machine:\n  rex     is not on your PATH: drones run in Rex terminals\n  git     is not on your PATH\n  claude  is signed in\n  codex   is not on your PATH\n") ||
		!strings.HasSuffix(out, "borg: this machine is not ready:\n  rex is not on your PATH: drones run in Rex terminals\n  git is not on your PATH\n") {
		t.Errorf("borg setup without Rex and git printed, %v:\n%s", err, out)
	}
	if !strings.Contains(read(filepath.Join(fresh, home.SubscriptionsFile)), "name = \"claude\"") {
		t.Errorf("borg setup without Rex and git wrote no file")
	}
	fresh = filepath.Join(root, "fresh", "bare")
	if out, err := setup(fresh, bare); err == nil || !strings.HasSuffix(out, "borg: there is no harness to list: a drone runs in one of claude, codex, agy, pi, signed in\n") {
		t.Errorf("borg setup without a harness printed, %v:\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(fresh, home.SubscriptionsFile)); err == nil {
		t.Errorf("borg setup without a harness wrote a file")
	}

	if out, err := setup(config, bin, "now"); err == nil || !strings.Contains(out, "usage: borg setup [--yes]") {
		t.Errorf("borg setup with a word: %v\n%s", err, out)
	}
	if out, err := w.drone("setup").CombinedOutput(); err == nil || !strings.Contains(string(out), "this command is the Queen's") {
		t.Errorf("borg setup from a drone: %v\n%s", err, out)
	}
}

func TestSetupOnATerminal(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	for name := range standIns {
		standIn(t, bin, name)
	}
	if err := os.WriteFile(filepath.Join(bin, "rex"), []byte(fakeRex), 0o755); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	for _, name := range []string{"BORG_SOCKET", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(name, "")
	}
	// in runs borg setup in a config directory, with what she types.
	in := func(config, typed string, args ...string) (string, error) {
		t.Setenv(cubes.ConfigDirEnv, filepath.Join(root, config))
		var out bytes.Buffer
		e := &env{stdout: &out, stderr: &out, q: &asker{in: bufio.NewReader(strings.NewReader(typed)), out: &out}}
		err := cmdSetup(e, args)
		return out.String(), err
	}
	file := func(config string) string {
		content, _ := os.ReadFile(filepath.Join(root, config, home.SubscriptionsFile))
		return string(content)
	}
	noCube := func(config string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(root, config, "cubes.toml")); err == nil {
			t.Errorf("a cube was made in %s", config)
		}
	}
	const later = "`borg cube init` makes one for the directory you are in.\n"

	// It asks, writes the file, and offers a cube.
	out, err := in("a", "anthropic\n\nxl xhigh\n\nno\n")
	if err != nil || !strings.Contains(out, "\nThis writes "+filepath.Join(root, "a", home.SubscriptionsFile)+", which says what your drones run on in every cube.\nEnter takes the answer in brackets.\n\npi runs the models") ||
		!strings.Contains(out, "the preferred one first [claude pi]: ") ||
		!strings.HasSuffix(out, "a drone that a drone asks for on claude's opus at high.\n"+wroteWorkflows(filepath.Join(root, "a"))+
			"\nYou have no cube yet. Make one now [yes]: "+later) {
		t.Errorf("borg setup on a terminal printed, %v:\n%s", err, out)
	}
	if written := file("a"); !strings.Contains(written, "size = \"xl\"\neffort = \"xhigh\"\n") || !strings.Contains(written, "harness = \"pi\"\nvendor = \"anthropic\"\n") {
		t.Errorf("it wrote:\n%s", written)
	}
	noCube("a")

	// With the file there it checks it, and goes on to make the cube she
	// asks for, reading what she typed ahead.
	out, err = in("a", "yes\n/nowhere\n")
	if err == nil || !strings.Contains(err.Error(), "nothing was made") ||
		!strings.Contains(out, "  pi: pi is signed in\n\nYou have no cube yet. Make one now [yes]: \nThis makes a cube: ") ||
		!strings.Contains(out, "  /nowhere is not a directory\nDirectory where its drones start [") {
		t.Errorf("borg setup with a cube asked for printed, %v:\n%s", err, out)
	}
	noCube("a")
	// An answer that is neither is asked for again, and input that ends is
	// a no.
	if out, err := in("a", "maybe\n"); err != nil || !strings.Contains(out, "Make one now [yes]:   answer yes or no\nYou have no cube yet. Make one now [yes]: \n"+later) {
		t.Errorf("borg setup with input that ends printed, %v:\n%s", err, out)
	}

	// A harness she lists that is signed out is named, and no cube is
	// offered.
	out, err = in("b", "\ncodex claude\n\n\n")
	if err == nil || err.Error() != "this machine is not ready:\n  the subscription codex: codex is not signed in" || strings.Contains(out, "You have no cube yet") {
		t.Errorf("borg setup with a harness that is signed out: %v\n%s", err, out)
	}
	if written := file("b"); !strings.Contains(written, "name = \"codex\"\nharness = \"codex\"\n\n[[subscription]]\nname = \"claude\"") {
		t.Errorf("it wrote:\n%s", written)
	}

	// --yes asks nothing and makes no cube.
	out, err = in("c", "codex\nxl\nxl\nyes\n", "--yes")
	if err != nil || strings.Contains(out, "]: ") || !strings.HasSuffix(out, "\nYou have no cube yet: "+later) {
		t.Errorf("borg setup --yes on a terminal printed, %v:\n%s", err, out)
	}
	if written := file("c"); !strings.Contains(written, "size = \"l\"\neffort = \"high\"\n") || strings.Count(written, "\n[[subscription]]") != 1 || !strings.Contains(written, "\nname = \"claude\"\n") {
		t.Errorf("borg setup --yes wrote:\n%s", written)
	}
	noCube("c")
}

// wroteWorkflows is what `borg setup` prints when it has written the
// workflows that are built in into a config directory.
func wroteWorkflows(config string) string {
	return "\nwrote auto.md and talk.md in " + filepath.Join(config, home.WorkflowsDir) + ": how the drone of a directive you start works with you.\n" +
		"Change them as you like, or add a file of your own beside them; `workflow` in subscriptions.toml names the one a directive follows.\n"
}
