package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHowAnItemIsNamed(t *testing.T) {
	for _, c := range []struct {
		arg, cube string
		wantCube  string
		wantID    int64
		wantErr   string
	}{
		{arg: "7", wantID: 7},
		{arg: "7", cube: "work", wantCube: "work", wantID: 7},
		{arg: "home:7", wantCube: "home", wantID: 7},
		{arg: "home:7", cube: "home", wantCube: "home", wantID: 7},
		{arg: "home:7", cube: "work", wantErr: "home:7 is an item of the cube home, not of work"},
		{arg: "home:x", wantErr: `"x" is not the number of an inbox item`},
		{arg: "0", wantErr: `"0" is not the number of an inbox item`},
		{arg: ":7", wantCube: "", wantID: 7},
	} {
		cube, id, err := itemRef(c.arg, c.cube)
		switch {
		case c.wantErr != "":
			if err == nil || err.Error() != c.wantErr {
				t.Errorf("itemRef(%q, %q) failed with %v, want %q", c.arg, c.cube, err, c.wantErr)
			}
		case err != nil || cube != c.wantCube || id != c.wantID:
			t.Errorf("itemRef(%q, %q) = %q, %d, %v", c.arg, c.cube, cube, id, err)
		}
	}
}

// droneOf builds a borg command run from the terminal of the drone that the
// fake Rex started for a cube whose home is given.
func (w *world) droneOf(cube, home string, args ...string) *exec.Cmd {
	cmd := w.queen(args...)
	cmd.Env = append(cmd.Env,
		"BORG_SOCKET="+filepath.Join(home, "vinculum.sock"), "BORG_CUBE="+cube, "BORG_DRONE=drone-1", "REX_BLOCK=block:fake")
	return cmd
}

func TestTwoCubesAndOneInbox(t *testing.T) {
	w := newWorld(t)
	other := filepath.Join(filepath.Dir(w.home), "h2")
	w.must(w.queen("cube", "add", "u", other))
	t.Cleanup(func() { w.queen("vinculum", "stop", "--cube", "u").Run() })
	work := t.TempDir()

	// Each cube has a drone, and each drone asks the Queen of its own cube.
	w.must(w.queen("new", "--dir", work, "one"))
	w.must(w.queen("new", "--cube", "u", "--dir", work, "two"))
	w.must(w.droneOf("t", w.home, "ask", "queen", "which of the first?"))
	w.must(w.droneOf("u", other, "ask", "queen", "which of the second?"))

	// A drone reaches no other cube than its own, and no inbox.
	for _, args := range [][]string{{"ls", "--cube", "u"}, {"inbox", "--cube", "u"}, {"answer", "u:1", "mine"}} {
		out, err := w.droneOf("t", w.home, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "a drone reaches only its own cube") {
			t.Errorf("borg %s from a drone of another cube: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if out, err := w.droneOf("t", w.home, "inbox").CombinedOutput(); err == nil || !strings.Contains(string(out), "this command is the Queen's") {
		t.Errorf("borg inbox from a drone: %v\n%s", err, out)
	}

	// The Queen sees both in one inbox. The default cube comes first.
	inbox := w.must(w.queen("inbox"))
	first, second := strings.Index(inbox, "cube t\n   1  question"), strings.Index(inbox, "cube u\n u:1  question")
	if first < 0 || second < first || !strings.Contains(inbox, "which of the first?") || !strings.Contains(inbox, "which of the second?") ||
		!strings.Contains(inbox, "An item of another cube than t is named with its cube, as in CUBE:N.") {
		t.Fatalf("the inbox of both cubes is:\n%s", inbox)
	}
	// As JSON, and with a cube named, it is one cube's.
	if out := w.must(w.queen("inbox", "--json")); !strings.Contains(out, `"cube": "t"`) || strings.Contains(out, "second") {
		t.Errorf("the inbox as JSON is:\n%s", out)
	}
	// An item of a cube that a number alone does not name is shown with
	// its cube, also where only that cube is listed.
	if out := w.must(w.queen("inbox", "--cube", "u")); !strings.Contains(out, " u:1  question") || strings.Contains(out, "first") ||
		!strings.Contains(out, "`borg answer u:N …` answers it.") {
		t.Errorf("the inbox of the cube u is:\n%s", out)
	}
	if out := w.must(w.queen("inbox", "--cube", "u", "1")); !strings.Contains(out, "item u:1: question") || !strings.Contains(out, "`borg answer u:1 TEXT`") {
		t.Errorf("item 1 of the cube u shows as:\n%s", out)
	}
	if out := w.must(w.queen("inbox", "--cube", "t")); !strings.Contains(out, "   1  question") || !strings.Contains(out, "`borg answer N …` answers it.") {
		t.Errorf("the inbox of the default cube is:\n%s", out)
	}

	// An item of another cube is shown and answered by its cube and number.
	item := w.must(w.queen("inbox", "u:1"))
	if !strings.Contains(item, "item u:1: question") || !strings.Contains(item, "which of the second?") || !strings.Contains(item, "`borg answer u:1 TEXT`") {
		t.Errorf("the item u:1 shows as:\n%s", item)
	}
	if out, err := w.queen("inbox", "--cube", "t", "u:1").CombinedOutput(); err == nil || !strings.Contains(string(out), "u:1 is an item of the cube u, not of t") {
		t.Errorf("an item named with another cube than --cube: %v\n%s", err, out)
	}
	w.must(w.queen("answer", "u:1", "the", "second"))
	inbox = w.must(w.queen("inbox"))
	if !strings.Contains(inbox, "cube t\n   1  question") || !strings.Contains(inbox, "cube u: nothing needs you") {
		t.Errorf("after the answer the inbox is:\n%s", inbox)
	}
	// A number alone is the default cube's.
	w.must(w.queen("answer", "1", "the", "first"))
	if inbox = w.must(w.queen("inbox")); !strings.Contains(inbox, "cube t: nothing needs you") || strings.Contains(inbox, "borg answer") {
		t.Errorf("with nothing left the inbox is:\n%s", inbox)
	}
	// The answers went to the cube that was asked.
	for cube, want := range map[string]string{"t": "the first", "u": "the second"} {
		if out := w.must(w.queen("inbox", "--cube", cube, "--all", "1")); !strings.Contains(out, want) {
			t.Errorf("item 1 of the cube %s is:\n%s", cube, out)
		}
	}
}

func TestADirectiveOnAnotherMachineNamesItsDirectory(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{
		{"new", "--host", "far", "words"},
		{"new", "--host", "far", "--dir", "relative/dir", "words"},
	} {
		out, err := w.queen(args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "with --host, name the directory on that machine as an absolute path") {
			t.Errorf("borg %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	// The fake Rex knows no other machine.
	out, err := w.queen("new", "--host", "far", "--dir", "/srv/project", "words").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the machine far is not reached") {
		t.Errorf("a directive on a machine Rex does not reach: %v\n%s", err, out)
	}
	if ls := w.must(w.queen("ls")); !strings.Contains(ls, "no directives") {
		t.Errorf("it left a directive:\n%s", ls)
	}
}
