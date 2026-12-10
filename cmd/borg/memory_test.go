package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAnEntryFromTheDronesCommandToTheNextReader(t *testing.T) {
	w := newWorld(t)
	repo := w.project()
	if err := os.MkdirAll(filepath.Join(w.home, "areas", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.home, "areas", "alpha", "area.md"), "+++\ndescription = \"The alpha service\"\n+++\n")
	w.must(w.queen("new", "--dir", repo, "--workflow", "auto", "Count the lines."))

	// A file is named from where the drone stands, and words stay words.
	out := w.must(w.droneIn(repo, "learn", "alpha", "--checked", "main.txt", "--checked", "the Queen's word", "--expires", "30d", "main.txt holds", "the count."))
	entered := regexp.MustCompile(`Entered in the area alpha as (\S+)\.`).FindStringSubmatch(out)
	if entered == nil || !strings.Contains(out, "It cites "+filepath.Join(repo, "main.txt")+" at ") || !strings.Contains(out, "Checked against, in words: the Queen's word") {
		t.Fatalf("learn printed %q", out)
	}
	fromStdin := w.droneIn(repo, "learn", "alpha", "--checked", "a number from the dashboard", "-")
	fromStdin.Stdin = strings.NewReader("It runs\nnightly.\n")
	w.must(fromStdin)
	if out, err := w.droneIn(repo, "learn", "alpha", "Nothing it was checked against.").CombinedOutput(); err == nil || !strings.Contains(string(out), "--checked FILE") {
		t.Errorf("an entry without --checked ended with %v: %s", err, out)
	}

	shown := w.must(w.queen("area", "alpha"))
	for _, want := range []string{"2 entries", "main.txt holds the count.", "Checked against " + filepath.Join(repo, "main.txt") + ", which is as it was at", "It runs\nnightly.", "Checked against: a number from the dashboard"} {
		if !strings.Contains(shown, want) {
			t.Errorf("borg area alpha lacks %q:\n%s", want, shown)
		}
	}
	if out := w.must(w.droneIn(repo, "search", "--limit", "3", "count", "LINES")); !strings.Contains(out, "One place holds \"count lines\".") || !strings.Contains(out, "Count the lines.") {
		t.Errorf("search printed:\n%s", out)
	}

	// Pinning is the Queen's.
	if out, err := w.droneIn(repo, "pin", "alpha", entered[1]).CombinedOutput(); err == nil {
		t.Errorf("a drone pinned an entry: %s", out)
	}
	if out := w.must(w.queen("pin", "alpha", entered[1])); !strings.Contains(out, "is pinned") {
		t.Errorf("pin printed %q", out)
	}
	if out, err := w.droneIn(repo, "expire", "alpha", entered[1], "--why", "It is wrong.").CombinedOutput(); err == nil || !strings.Contains(string(out), "only the Queen takes it out") {
		t.Errorf("a drone's expire of a pinned entry ended with %v: %s", err, out)
	}
	w.must(w.queen("pin", "alpha", entered[1], "--remove"))
	if out := w.must(w.droneIn(repo, "expire", "alpha", entered[1], "--why", "It is wrong.")); !strings.Contains(out, "is out of the area alpha") {
		t.Errorf("expire printed %q", out)
	}
	if shown := w.must(w.queen("area", "alpha")); strings.Contains(shown, "main.txt holds the count.") || !strings.Contains(shown, "1 entry") {
		t.Errorf("after the expire, borg area alpha printed:\n%s", shown)
	}

	// A proposed area names its projects from where the drone stands.
	if out := w.must(w.droneIn(repo, "act", "area", "billing", "--description", "Invoices and what is paid", "--project", ".", "--why", "It keeps coming back.", "Amounts are", "integers of cents.")); !strings.Contains(out, "item 1 in her inbox") {
		t.Errorf("act area printed %q", out)
	}
	draft := w.must(w.queen("inbox", "1"))
	for _, want := range []string{"area billing: Invoices and what is paid", `projects = ["` + repo + `"]`, "Amounts are integers of cents.", "It keeps coming back."} {
		if !strings.Contains(draft, want) {
			t.Errorf("the item lacks %q:\n%s", want, draft)
		}
	}
	if out := w.must(w.queen("answer", "1", "accept")); !strings.Contains(out, "The area billing exists now.") {
		t.Errorf("answer printed %q", out)
	}
	if out := w.must(w.queen("area", "billing")); !strings.Contains(out, "Invoices and what is paid") || !strings.Contains(out, "Amounts are integers of cents.") {
		t.Errorf("borg area billing printed:\n%s", out)
	}
}

func TestADroneStartsWithoutWhatItsAreaTakesAway(t *testing.T) {
	w := newWorld(t)
	cmd := w.queen("drone-exec", "sh", "-c", `echo "ssh=${SSH_AUTH_SOCK-none} token=${GH_TOKEN-none} kept=${KEPT-none} list=${BORG_WITHOUT-none}"`)
	cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK=/agent.sock", "GH_TOKEN=secret", "KEPT=yes", "BORG_WITHOUT=SSH_AUTH_SOCK:GH_TOKEN:NOT_SET")
	if out := w.must(cmd); strings.TrimSpace(out) != "ssh=none token=none kept=yes list=none" {
		t.Errorf("the harness started with %q", out)
	}
	cmd = w.queen("drone-exec", "sh", "-c", `echo "ssh=${SSH_AUTH_SOCK-none}"`)
	cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK=/agent.sock")
	if out := w.must(cmd); strings.TrimSpace(out) != "ssh=/agent.sock" {
		t.Errorf("a drone whose area takes nothing away started with %q", out)
	}
}

func TestADroneStartsWithWhatDirenvLoadsForItsDirectory(t *testing.T) {
	w := newWorld(t)
	dir, bin := t.TempDir(), filepath.Dir(w.bin)
	w.write(filepath.Join(dir, ".envrc"), "")
	// direnv prints what changes, with null for what it takes away.
	w.write(filepath.Join(bin, "direnv"), `#!/bin/sh
[ "$1 $2" = "export json" ] && [ -f .envrc ] || exit 0
echo "direnv: loading .envrc" >&2
echo '{"LOADED": "yes", "GONE": null, "PATH": "/from/direnv:'"$PATH"'", "BORG_DRONE": null, "GH_TOKEN": "hers", "SSH_AUTH_SOCK": "/direnv.sock"}'
`)
	// The harness starts in dir with what the vinculum set for a drone
	// whose area takes the SSH agent and the GitHub token away.
	harness := func(dir string) string {
		t.Helper()
		cmd := w.queen("drone-exec", "sh", "-c", `echo "loaded=${LOADED-none} gone=${GONE-none} drone=$BORG_DRONE token=$GH_TOKEN ssh=${SSH_AUTH_SOCK-none} list=${BORG_KEEP-none} path=$PATH"`)
		cmd.Dir = dir
		cmd.Env = append(cmd.Env, "GONE=here", "BORG_DRONE=drone-9", "GH_TOKEN=withheld-by-borg", "BORG_KEEP=BORG_DRONE:GH_TOKEN", "BORG_WITHOUT=SSH_AUTH_SOCK")
		return w.must(cmd)
	}
	// What the vinculum set stays, borg stays first on PATH, and the
	// area's rules hold.
	want := "direnv: loading .envrc\nloaded=yes gone=none drone=drone-9 token=withheld-by-borg ssh=none list=none path=" + bin + ":/from/direnv:"
	if out := harness(dir); !strings.HasPrefix(out, want) {
		t.Errorf("the harness started with:\n%s\nwant:\n%s", out, want)
	}
	if out := harness(t.TempDir()); !strings.HasPrefix(out, "loaded=none gone=here drone=drone-9 token=withheld-by-borg ssh=none list=none path="+bin+":") {
		t.Errorf("in a directory without a file the harness started with:\n%s", out)
	}

	// A file that direnv refuses changes nothing.
	w.write(filepath.Join(bin, "direnv"), `#!/bin/sh
echo '{"LOADED": "yes", "GONE": null}'
echo "direnv: error .envrc is blocked." >&2
exit 1
`)
	if out := harness(dir); !strings.HasPrefix(out, "direnv: error .envrc is blocked.\nloaded=none gone=here ") {
		t.Errorf("with a file that direnv refuses the harness started with:\n%s", out)
	}
}
