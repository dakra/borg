package machine

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func do(op Op) Result { return Do(context.Background(), op) }

func TestRunningAProgram(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// What it writes is kept apart, in the directory and with the
	// environment it was given.
	res := do(Op{Kind: Run, Dir: dir, Argv: []string{"sh", "-c", `pwd; echo "$BORG_TEST" >&2`}, Env: []string{"BORG_TEST=given"}})
	if res != (Result{Out: dir + "\n", Stderr: "given\n"}) {
		t.Errorf("a program that ends well gave %+v", res)
	}
	// A program that fails is no failure to run it.
	res = do(Op{Kind: Run, Argv: []string{"sh", "-c", "echo out; echo err >&2; exit 3"}})
	if res != (Result{Out: "out\n", Stderr: "err\n", Status: "exit status 3", Code: 3}) {
		t.Errorf("a program that fails gave %+v", res)
	}
	res = do(Op{Kind: Run, Argv: []string{"sh", "-c", "echo out; echo err >&2; echo more"}, Merged: true})
	if res != (Result{Out: "out\nerr\nmore\n"}) {
		t.Errorf("with its output merged a program gave %+v", res)
	}
	for _, op := range []Op{
		{Kind: Run, Argv: []string{"borg-has-no-such-program"}},
		{Kind: Run, Dir: filepath.Join(dir, "none"), Argv: []string{"true"}},
		{Kind: Run},
		{Kind: "dance"},
	} {
		if res := do(op); res.Error == "" || res.Status != "" {
			t.Errorf("%+v gave %+v, want an error and no status", op, res)
		}
	}
	// The end of long output is what is kept.
	res = do(Op{Kind: Run, Argv: []string{"sh", "-c", "printf 0123456789"}, Keep: 4})
	if res != (Result{Out: "6789", Cut: true}) {
		t.Errorf("output cut to its end is %+v", res)
	}
	if res = do(Op{Kind: Run, Argv: []string{"sh", "-c", "printf 0123"}, Keep: 4}); res != (Result{Out: "0123"}) {
		t.Errorf("output that fits is %+v", res)
	}
}

func TestAProgramEndsWhileWhatItStartedGoesOn(t *testing.T) {
	began := time.Now()
	res := do(Op{Kind: Run, Argv: []string{"sh", "-c", "(sleep 8 &); echo made"}, Group: true, Merged: true})
	if res.Error != "" || res.Status != "" || res.Code != 0 || res.Out != "made\n" {
		t.Errorf("a program that left something running gave %+v", res)
	}
	if took := time.Since(began); took > 7*time.Second {
		t.Errorf("it was waited for %s", took)
	}
}

func TestAProgramThatDoesNotEnd(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	began := time.Now()
	// What it started is stopped with it.
	res := do(Op{
		Kind: Run, Argv: []string{"sh", "-c", "(sleep 2; touch " + mark + ") & echo began; sleep 30"},
		Timeout: 300 * time.Millisecond, Group: true, Merged: true,
	})
	if !res.TimedOut || res.Status == "" || res.Error != "" || res.Out != "began\n" {
		t.Errorf("a program that was stopped gave %+v", res)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("stopping it took %s", took)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(mark); err == nil {
		t.Error("what the program started went on after it was stopped")
	}

	// A program that is stopped because its caller ends did not run out
	// of time.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	res = Do(ctx, Op{Kind: Run, Argv: []string{"sleep", "30"}})
	if res.TimedOut || res.Code != -1 || !strings.Contains(res.Status, "before it ended") || res.Error != "" {
		t.Errorf("a program whose caller ended gave %+v", res)
	}
}

func TestLookingAtFiles(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]Result{
		dir:                          {Exists: true, IsDir: true},
		file:                         {Exists: true},
		filepath.Join(dir, "none"):   {},
		filepath.Join(file, "below"): {},
	} {
		if res := do(Op{Kind: Stat, Path: path}); res != want {
			t.Errorf("%s looks like %+v, want %+v", path, res, want)
		}
	}
	// What cannot be looked at is not taken for something that is not
	// there.
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(locked, "in"), nil, 0o644)
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if res := do(Op{Kind: Stat, Path: filepath.Join(locked, "in")}); os.Getuid() != 0 && (res.Error == "" || res.Exists) {
		t.Errorf("a file that cannot be looked at gave %+v", res)
	}

	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if res := do(Op{Kind: Resolve, Path: filepath.Join(link, "file")}); res != (Result{Path: file}) {
		t.Errorf("a path through a link resolves to %+v", res)
	}
	if res := do(Op{Kind: Resolve, Path: filepath.Join(dir, "none")}); res != (Result{Path: filepath.Join(dir, "none")}) {
		t.Errorf("a path that is not there resolves to %+v", res)
	}

	deep := filepath.Join(dir, "a", "b")
	if res := do(Op{Kind: Mkdir, Path: deep}); res != (Result{}) || !do(Op{Kind: Stat, Path: deep}).IsDir {
		t.Errorf("making a directory gave %+v", res)
	}
	if res := do(Op{Kind: Mkdir, Path: filepath.Join(file, "x")}); res.Error == "" {
		t.Error("a directory was made below a file")
	}
	for range 2 {
		if res := do(Op{Kind: Remove, Path: file}); res != (Result{}) {
			t.Errorf("removing a file gave %+v", res)
		}
	}
	if do(Op{Kind: Stat, Path: file}).Exists {
		t.Error("the file is still there")
	}
	if res := do(Op{Kind: Remove, Path: dir}); res.Error == "" {
		t.Error("a directory that holds something was removed")
	}

	// A name for a temporary file is one that nothing has.
	one, two := do(Op{Kind: Temp}), do(Op{Kind: Temp})
	if one.Path == "" || one.Path == two.Path || one.Error != "" || do(Op{Kind: Stat, Path: one.Path}).Exists {
		t.Errorf("temporary names are %+v and %+v", one, two)
	}
}

func TestKeepingBorgOutOfTheStatus(t *testing.T) {
	dir := t.TempDir()
	exclude := filepath.Join(dir, "info", "exclude")
	read := func() string {
		content, err := os.ReadFile(exclude)
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	for range 2 {
		if res := do(Op{Kind: Exclude, Path: exclude}); res != (Result{}) {
			t.Fatalf("excluding gave %+v", res)
		}
	}
	if got := read(); got != "/.borg/\n" {
		t.Errorf("a new exclude file is %q", got)
	}
	// What the file holds is kept, also without a last newline.
	os.WriteFile(exclude, []byte("*.log\n*.tmp"), 0o644)
	do(Op{Kind: Exclude, Path: exclude})
	if got := read(); got != "*.log\n*.tmp\n/.borg/\n" {
		t.Errorf("an exclude file with lines of its own is %q", got)
	}
}

func TestPreparingAMachine(t *testing.T) {
	root := t.TempDir()
	if res := do(Op{Kind: Prepare, Path: root, Borg: "/there/bin/borg", Fake: "/there/fake"}); res != (Result{}) {
		t.Fatalf("preparing gave %+v", res)
	}
	hook, err := os.ReadFile(filepath.Join(root, "githooks", "pre-commit"))
	if err != nil || !strings.Contains(string(hook), "/there/bin/borg") {
		t.Errorf("the pre-commit hook is %q, %v", hook, err)
	}
	for _, file := range []string{"harness/agy/.agents/hooks.json", "harness/pi/borg.ts"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(file))); err != nil {
			t.Errorf("%s was not written: %v", file, err)
		}
	}
	if res := do(Op{Kind: Prepare, Path: filepath.Join(root, "githooks", "pre-commit"), Borg: "/x"}); res.Error == "" {
		t.Error("preparing below a file went well")
	}
}

// vinculum stands in for the vinculum's end of a link: it answers polls
// with what is queued, and keeps what is reported done.
type vinculum struct {
	mu      sync.Mutex
	answers []func(out any) (int, error) // one for each poll
	polls   int
	done    chan Done
	failed  int // reports of a result to fail first
}

func (v *vinculum) post(ctx context.Context, path string, in, out any) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if path == DonePath {
		if v.failed > 0 {
			v.failed--
			return 0, errors.New("connection refused")
		}
		v.done <- in.(Done)
		return http.StatusNoContent, nil
	}
	v.polls++
	if len(v.answers) == 0 {
		return http.StatusGone, nil
	}
	answer := v.answers[0]
	v.answers = v.answers[1:]
	return answer(out)
}

func work(id string, argv ...string) func(out any) (int, error) {
	return func(out any) (int, error) {
		*out.(*Work) = Work{ID: id, Op: Op{Kind: Run, Argv: argv}}
		return http.StatusOK, nil
	}
}

func status(code int) func(any) (int, error) {
	return func(any) (int, error) { return code, nil }
}

func TestServingALink(t *testing.T) {
	v := &vinculum{done: make(chan Done, 4), failed: 1}
	v.answers = []func(any) (int, error){
		status(http.StatusNoContent),
		func(any) (int, error) { return 0, errors.New("connection refused") },
		status(http.StatusBadGateway),
		work("one", "sh", "-c", "echo did one"),
		work("two", "sh", "-c", "exit 4"),
	}
	ended := make(chan error, 1)
	go func() { ended <- Serve(context.Background(), "the-token", v.post) }()

	// It does what it is given, and says what came of it, also when the
	// vinculum is not reached at first.
	got := map[string]Done{}
	for range 2 {
		select {
		case d := <-v.done:
			got[d.ID] = d
		case <-time.After(10 * time.Second):
			t.Fatalf("results arrived for %v only", got)
		}
	}
	if d := got["one"]; d.Token != "the-token" || d.Result != (Result{Out: "did one\n"}) {
		t.Errorf("the first result is %+v", d)
	}
	if d := got["two"]; d.Result.Code != 4 {
		t.Errorf("the second result is %+v", d)
	}
	// It ends when the vinculum has no link for it any more.
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it went on after the vinculum said the link is gone")
	}
	if v.polls != 6 {
		t.Errorf("it asked %d times, want 6", v.polls)
	}

	// An answer it does not know ends it with an error, and so does its
	// context without one.
	v = &vinculum{answers: []func(any) (int, error){status(http.StatusForbidden)}}
	if err := Serve(context.Background(), "t", v.post); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("an answer of 403 ended it with %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	v = &vinculum{answers: []func(any) (int, error){func(any) (int, error) { cancel(); return http.StatusNoContent, nil }, status(http.StatusForbidden)}}
	if err := Serve(ctx, "t", v.post); err != nil || v.polls != 1 {
		t.Errorf("after its context ended it asked %d times and ended with %v", v.polls, err)
	}
}
