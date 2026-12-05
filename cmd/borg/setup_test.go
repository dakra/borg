package main

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dakra/borg/internal/cubes"
)

// program puts a program that does nothing in a directory.
func (w *world) program(dir, name string) {
	w.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.write(filepath.Join(dir, name), "#!/bin/sh\n")
}

// onPath returns a command's environment with dirs as its PATH.
func onPath(env []string, dirs ...string) []string {
	out := []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))}
	for _, kv := range env {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return out
}

// words returns the first words of the one directive in a cube's home.
func (w *world) words(home string) string {
	w.t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "directives", "*", "directive.md"))
	if len(files) != 1 {
		w.t.Fatalf("the directives of %s are %v", home, files)
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		w.t.Fatal(err)
	}
	return string(content)
}

func TestCubeInit(t *testing.T) {
	w := newWorld(t)
	root := filepath.Dir(w.home)
	bin := filepath.Dir(w.bin)
	w.program(bin, "claude")
	data := filepath.Join(root, "d")
	w.env = append(w.env, "XDG_DATA_HOME="+data)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "My Work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	in := func(dir string, env []string, args ...string) (string, error) {
		cmd := w.queen(args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, name := range []string{"my-work", "two", "three", "four", "on-codex"} {
		t.Cleanup(func() { w.queen("vinculum", "stop", "--cube", name).Run() })
	}

	// What a cube needs is looked for first, and nothing is made without it.
	empty := t.TempDir()
	out, err := in(work, onPath(w.env, empty), "cube", "init")
	for _, lack := range []string{"this machine is not ready for a cube", "rex is not on your PATH", "git is not on your PATH", "no harness is on your PATH"} {
		if err == nil || !strings.Contains(out, lack) {
			t.Errorf("on a machine with nothing, borg cube init does not say %q: %v\n%s", lack, err, out)
		}
	}
	// The drone that helps runs in a harness that is there.
	other := filepath.Join(root, "other")
	w.program(other, "codex")
	for _, name := range []string{"rex", "git"} {
		path := filepath.Join(bin, name)
		if name == "git" {
			if path, err = exec.LookPath("git"); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(path, filepath.Join(other, name)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := in(work, onPath(w.env, other), "cube", "init"); err == nil || !strings.Contains(out, "runs in claude, which is not on your PATH") || !strings.Contains(out, "of codex") {
		t.Errorf("without the harness of the drone that helps: %v\n%s", err, out)
	}
	if out := w.must(w.queen("cube", "ls")); strings.Contains(out, "my-work") {
		t.Errorf("a cube was made on a machine that is not ready:\n%s", out)
	}
	// The file in borg's config directory says which harness that is.
	shared := filepath.Join(root, "config", "subscriptions.toml")
	w.write(shared, "size = \"huge\"\n")
	if out, err := in(work, onPath(w.env, other), "cube", "init", "on-codex"); err == nil || !strings.Contains(out, shared+`: the size, "huge", is not one of s, m, l, xl`) {
		t.Errorf("with a file that cannot be read: %v\n%s", err, out)
	}
	w.write(shared, "effort = \"xhigh\"\n[[subscription]]\nname = \"plus\"\nharness = \"codex\"\n")
	if out, err := in(work, onPath(w.env, other), "cube", "init", "on-codex"); err != nil {
		t.Errorf("on a machine with the harness of the first subscription: %v\n%s", err, out)
	}
	if out := w.must(w.queen("ls", "--cube", "on-codex")); !strings.Contains(out, "codex/gpt-6.2-sol xhigh (l, plus)") {
		t.Errorf("the drone that helps runs on:\n%s", out)
	}
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}

	// Without a terminal it takes its own answers: the directory it is
	// called in, that directory's name, and a home under borg's data.
	home := filepath.Join(data, "borg", "my-work")
	out, err = in(work, w.env, "cube", "init")
	if want := "cube my-work: its records are in " + home + ", and its directives start in " + work + "\n" +
		"Your default cube is t: name this one with --cube my-work, or make it the default with `borg cube default my-work`.\n" +
		"drone-1 helps you set it up: its terminal is a tab in the Rex session borg-my-work\n"; err != nil || out != want {
		t.Fatalf("borg cube init printed %q, %v\nwant %q", out, err, want)
	}
	if out := w.must(w.queen("cube", "ls")); !strings.Contains(out, "  my-work      "+home+"  (directives start in "+work+")\n") {
		t.Errorf("borg cube ls printed:\n%s", out)
	}
	// Its drone starts in the cube's directory with the words of a guide.
	if out := w.must(w.queen("ls", "--cube", "my-work")); !regexp.MustCompile(`(?m)^\S+-set-up  open  `+regexp.QuoteMeta(work)+`$`).MatchString(out) || !strings.Contains(out, "drone-1") {
		t.Errorf("borg ls printed:\n%s", out)
	}
	if words := w.words(home); !strings.Contains(words, "I have just made this cube, my-work") || !strings.Contains(words, "Look around "+work) ||
		!strings.Contains(words, "`borg act area`") {
		t.Errorf("the drone's words are:\n%s", words)
	}

	// What cannot be is refused, and what is named is taken.
	if out, err := in(work, w.env, "cube", "init"); err == nil || !strings.Contains(out, "cube my-work is already registered") {
		t.Errorf("a second cube of one name: %v\n%s", err, out)
	}
	if out, err := in(work, w.env, "cube", "init", "two", "--home", home); err == nil || !strings.Contains(out, "is the home of a cube already") {
		t.Errorf("a cube in the home of another: %v\n%s", err, out)
	}
	if out, err := in(work, w.env, "cube", "init", "two", "--home", work+"/.."); err == nil || !strings.Contains(out, "is not empty") {
		t.Errorf("a cube in a directory that holds something: %v\n%s", err, out)
	}
	if out, err := in(work, w.env, "cube", "init", "two", "--dir", filepath.Join(work, "none")); err == nil || !strings.Contains(out, "is not a directory") {
		t.Errorf("a cube that starts nowhere: %v\n%s", err, out)
	}
	if out, err := in(base, w.env, "cube", "init", "Two"); err == nil || !strings.Contains(out, "use lower-case letters") {
		t.Errorf("a cube with a name that is none: %v\n%s", err, out)
	}
	second := filepath.Join(root, "h2")
	out, err = in(base, w.env, "cube", "init", "two", "--dir", "My Work", "--home", second, "--no-guide")
	if err != nil || !strings.HasPrefix(out, "cube two: its records are in "+second+", and its directives start in "+work+"\n") || strings.Contains(out, "helps you") {
		t.Errorf("borg cube init with all of it named printed %q, %v", out, err)
	}
	if out := w.must(w.queen("ls", "--cube", "two")); !strings.Contains(out, "no directives") {
		t.Errorf("a cube made without the drone that helps has directives:\n%s", out)
	}
	// Without that drone, its harness is not asked for.
	if out, err := in(work, onPath(w.env, other), "cube", "init", "three", "--no-guide"); err != nil {
		t.Errorf("a cube without the drone that helps, on a machine without its harness: %v\n%s", err, out)
	}
	// Called in a Rex session, the drone's terminal opens there.
	if out, err := in(work, append(w.env[:len(w.env):len(w.env)], "REX_BLOCK=block:fake"), "cube", "init", "four"); err != nil ||
		!strings.HasSuffix(out, "drone-1 helps you set it up: its terminal is a tab in this Rex session\n") {
		t.Errorf("borg cube init in a Rex session printed %q, %v", out, err)
	}
	if out, err := w.drone("cube", "init", "five").CombinedOutput(); err == nil || !strings.Contains(string(out), "this command is the Queen's") {
		t.Errorf("borg cube init from a drone: %v\n%s", err, out)
	}
}

func TestCubeInitAsks(t *testing.T) {
	// A socket path has a short limit, and t.TempDir() is long.
	root, err := os.MkdirTemp("", "borg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	work, full, taken := filepath.Join(root, "Work"), filepath.Join(root, "full"), filepath.Join(root, "taken")
	for _, dir := range []string{work, filepath.Join(full, "sub"), taken} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(cubes.ConfigDirEnv, filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "d"))
	t.Setenv("HOME", root)
	t.Chdir(work)
	reg, err := cubes.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add("taken", filepath.Join(root, "h")); err != nil {
		t.Fatal(err)
	}
	asked := func(given cubePlan, typed string) (cubePlan, string, error) {
		var out bytes.Buffer
		plan, err := settleCube(reg, given, &asker{in: bufio.NewReader(strings.NewReader(typed)), out: &out})
		return plan, out.String(), err
	}

	// Enter takes the answer in brackets.
	plan, out, err := asked(cubePlan{}, "\n\n\n")
	if want := (cubePlan{name: "work", dir: work, home: filepath.Join(root, "d", "borg", "work")}); err != nil || plan != want {
		t.Errorf("with Enter three times the cube is %+v, %v", plan, err)
	}
	if want := "Directory where its drones start [" + work + "]: Name of the cube [work]: " +
		"Directory for its records, which borg keeps [" + filepath.Join(root, "d", "borg", "work") + "]: "; out != want {
		t.Errorf("it asked %q\nwant     %q", out, want)
	}

	// An answer that cannot be is asked for again, with the reason.
	plan, out, err = asked(cubePlan{}, "nowhere\n"+full+"\nNot A Name\ntaken\nmine\n"+full+"\n"+filepath.Join(root, "records")+"\n")
	if want := (cubePlan{name: "mine", dir: full, home: filepath.Join(root, "records")}); err != nil || plan != want {
		t.Errorf("with answers that cannot be the cube is %+v, %v", plan, err)
	}
	for _, why := range []string{filepath.Join(work, "nowhere") + " is not a directory", `cube name "Not A Name": use lower-case`, "cube taken is already registered", full + " is not empty"} {
		if !strings.Contains(out, "  "+why) {
			t.Errorf("it does not say %q:\n%s", why, out)
		}
	}
	// A directory whose name is taken gives no name to take.
	if _, out, _ = asked(cubePlan{dir: taken}, ""); !strings.Contains(out, "Name of the cube: ") {
		t.Errorf("for a directory whose name is taken it asked %q", out)
	}

	// What was named is not asked for.
	plan, out, err = asked(cubePlan{name: "named", dir: full}, "~/records\n")
	if want := (cubePlan{name: "named", dir: full, home: filepath.Join(root, "records")}); err != nil || plan != want ||
		strings.Contains(out, "Name of the cube") || strings.Contains(out, "drones start") {
		t.Errorf("with the name and the directory named the cube is %+v, %v, after %q", plan, err, out)
	}
	// Input that ends makes nothing.
	if _, _, err := asked(cubePlan{}, "\n"); err == nil || !strings.Contains(err.Error(), "nothing was made") {
		t.Errorf("input that ends: %v", err)
	}

	// Without her to ask, the answers in brackets are taken, and one that
	// cannot be is an error.
	if plan, err := settleCube(reg, cubePlan{}, nil); err != nil || plan.name != "work" || plan.dir != work {
		t.Errorf("without asking the cube is %+v, %v", plan, err)
	}
	t.Chdir(taken)
	if _, err := settleCube(reg, cubePlan{}, nil); err == nil || !strings.Contains(err.Error(), "cube taken is already registered") {
		t.Errorf("without asking, in a directory whose name is taken: %v", err)
	}
}

func TestAreaAdd(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	if err := os.Mkdir(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	in := func(dir string, args ...string) (string, error) {
		cmd := w.queen(args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	started := regexp.MustCompile(`^(\S+) started for (\S+-area-\S+) in (\S+)\n$`)

	// The drone starts in the directory with words that ask for its area.
	out, err := in(repo, "area", "add")
	if m := started.FindStringSubmatch(out); err != nil || m == nil || m[1] != "drone-1" || m[3] != repo {
		t.Fatalf("borg area add printed %q, %v", out, err)
	}
	if words := w.words(w.home); !strings.Contains(words, "I want "+repo+" to be an area of this cube.") || !strings.Contains(words, "`borg act area`") {
		t.Errorf("the drone's words are:\n%s", words)
	}
	if out, err := w.drone("area", "add").CombinedOutput(); err == nil || !strings.Contains(string(out), "a drone proposes an area with `borg act area`") {
		t.Errorf("borg area add from a drone: %v\n%s", err, out)
	}
	if out, err := w.droneIn(repo, "act", "area", "add", "--description", "Sums").CombinedOutput(); err == nil || !strings.Contains(string(out), `"add" names something else in a cube`) {
		t.Errorf("an area named add: %v\n%s", err, out)
	}

	// A directory that is an area's project has its area. One inside it
	// can get an area of its own.
	w.must(w.droneIn(repo, "act", "area", "billing", "--description", "Invoices", "--project", "."))
	w.must(w.queen("answer", "1", "accept"))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, link} {
		if out, err := in(dir, "area", "add"); err == nil || !strings.Contains(out, "is a project of the area billing already: `borg area billing` shows it") {
			t.Errorf("borg area add in %s, an area's project: %v\n%s", dir, err, out)
		}
	}
	out, err = in(repo, "area", "add", "src", "--json")
	if err != nil || !strings.Contains(out, `"drone": "billing-2"`) || !strings.Contains(out, `"dir": "`+filepath.Join(repo, "src")+`"`) || !strings.Contains(out, `"rex_block"`) {
		t.Errorf("borg area add of a directory inside an area's project printed %s, %v", out, err)
	}
	if out, err := in(repo, "area", "add", "none"); err == nil || !strings.Contains(out, "is not a directory") {
		t.Errorf("borg area add of a directory that is not there: %v\n%s", err, out)
	}
}

func TestAnsweringSeveralItems(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	w.must(w.queen("new", "--dir", repo, "Look around."))
	for _, name := range []string{"a", "b", "c", "d"} {
		if err := os.Mkdir(filepath.Join(repo, name), 0o755); err != nil {
			t.Fatal(err)
		}
		w.must(w.droneIn(repo, "act", "area", "area-"+name, "--description", "Part "+name, "--project", name))
	}
	w.must(w.droneIn(repo, "ask", "queen", "How", "many?"))

	if out, err := w.queen("answer", "1", "2", "accept", "--seen", "x").CombinedOutput(); err == nil || !strings.Contains(string(out), "--seen goes with one item") {
		t.Errorf("several items and one seal: %v\n%s", err, out)
	}
	if out := w.must(w.queen("answer", "1", "2", "accept")); !strings.HasPrefix(out, "item 1: ") || !strings.Contains(out, "The area area-a exists now.") ||
		!strings.Contains(out, "\nitem 2: ") || !strings.Contains(out, "The area area-b exists now.") {
		t.Errorf("accepting two items printed %q", out)
	}
	// One that cannot be answered does not keep the others from it.
	out, err := w.queen("answer", "9", "3", "refuse", "Not", "this", "one.").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "item 9: ") || !strings.Contains(string(out), "item 3: ") || !strings.Contains(string(out), "1 of 2 items were not answered") {
		t.Errorf("refusing two items, one of them unknown: %v\n%s", err, out)
	}
	// Words that are numbers stay words.
	w.must(w.queen("answer", "5", "4", "of", "them"))
	inbox := w.must(w.queen("inbox"))
	if !strings.Contains(inbox, "area area-d") || strings.Contains(inbox, "area area-c") || strings.Contains(inbox, "How many?") {
		t.Errorf("after the answers the inbox is:\n%s", inbox)
	}
	if areas := w.must(w.queen("area")); !strings.Contains(areas, "area-a") || !strings.Contains(areas, "area-b") || strings.Contains(areas, "area-c") {
		t.Errorf("the areas are:\n%s", areas)
	}
}
