// Package machine does on the machine it runs on what the vinculum needs of
// the place a directive's work lies: it runs git and other programs, and
// looks at files. The vinculum calls it for the Queen's machine; `borg link`
// runs it on another machine and passes the results back.
package machine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/harness"
)

// Kinds of Op.
const (
	Run     = "run"     // run Argv in Dir
	Stat    = "stat"    // look at Path
	Resolve = "resolve" // Path without symbolic links
	Mkdir   = "mkdir"   // make the directory Path, and those above it
	Remove  = "remove"  // remove the file Path
	Temp    = "temp"    // a name for a temporary file, which does not exist
	Exclude = "exclude" // keep /.borg/ out of the status of the repository whose info/exclude file is Path
	Prepare = "prepare" // write the git hooks and the harness files below Path, for the borg binary at Borg
)

// Op is one thing to do.
type Op struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`

	Dir  string   `json:"dir,omitempty"`
	Argv []string `json:"argv,omitempty"`
	Env  []string `json:"env,omitempty"` // added to the environment
	// Timeout stops a program that does not end; ten minutes when zero.
	Timeout time.Duration `json:"timeout,omitempty"`
	// Merged puts what the program writes to standard error into Out, in
	// the order it was written.
	Merged bool `json:"merged,omitempty"`
	// Group stops what the program started along with it.
	Group bool `json:"group,omitempty"`
	// Keep, when not zero, is how many bytes of Out are kept, from its end.
	Keep int `json:"keep,omitempty"`

	Borg string `json:"borg,omitempty"`
	Fake string `json:"fake,omitempty"` // for Prepare: the stand-in harness of tests
}

// Result is what came of an Op.
type Result struct {
	// Error says why the Op could not be done at all, such as a program
	// that is not there. A program that ran and failed is no such error.
	Error string `json:"error,omitempty"`

	Out    string `json:"out,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	// Status is how a program that failed ended, as in "exit status 1",
	// and Code its exit status. TimedOut says that it did not end in its
	// time and was stopped.
	Status   string `json:"status,omitempty"`
	Code     int    `json:"code,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Cut      bool   `json:"cut,omitempty"` // Out lost its beginning to Keep

	Exists bool   `json:"exists,omitempty"`
	IsDir  bool   `json:"is_dir,omitempty"`
	Path   string `json:"path,omitempty"`
}

// DefaultTimeout stops a program whose Op names no timeout.
const DefaultTimeout = 10 * time.Minute

// Do carries out an Op on this machine.
func Do(ctx context.Context, op Op) Result {
	fail := func(err error) Result {
		if err != nil {
			return Result{Error: err.Error()}
		}
		return Result{}
	}
	switch op.Kind {
	case Run:
		return run(ctx, op)
	case Stat:
		info, err := os.Stat(op.Path)
		switch {
		case err == nil:
			return Result{Exists: true, IsDir: info.IsDir()}
		case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return Result{}
		}
		return fail(err)
	case Resolve:
		if real, err := filepath.EvalSymlinks(op.Path); err == nil {
			return Result{Path: real}
		}
		return Result{Path: op.Path}
	case Mkdir:
		return fail(os.MkdirAll(op.Path, 0o755))
	case Remove:
		if err := os.Remove(op.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail(err)
		}
		return Result{}
	case Temp:
		tmp, err := os.CreateTemp("", "borg-*")
		if err != nil {
			return fail(err)
		}
		tmp.Close()
		os.Remove(tmp.Name())
		return Result{Path: tmp.Name()}
	case Exclude:
		return fail(excludeBorg(op.Path))
	case Prepare:
		if err := githook.Write(filepath.Join(op.Path, "githooks"), op.Borg); err != nil {
			return fail(err)
		}
		for name, adapter := range harness.Adapters(filepath.Join(op.Path, "harness"), op.Fake) {
			if err := adapter.Prepare(); err != nil {
				return Result{Error: "prepare " + name + ": " + err.Error()}
			}
		}
		return Result{}
	}
	return Result{Error: "unknown operation " + op.Kind}
}

func run(ctx context.Context, op Op) Result {
	if len(op.Argv) == 0 {
		return Result{Error: "no program to run"}
	}
	limit := op.Timeout
	if limit <= 0 {
		limit = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	began := time.Now()
	cmd := exec.CommandContext(ctx, op.Argv[0], op.Argv[1:]...)
	cmd.Dir = op.Dir
	if len(op.Env) > 0 {
		cmd.Env = append(os.Environ(), op.Env...)
	}
	if op.Group {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 5 * time.Second
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if op.Merged {
		cmd.Stderr = &out
	}
	err := cmd.Run()
	res := Result{Out: out.String(), Stderr: stderr.String()}
	if op.Keep > 0 && len(res.Out) > op.Keep {
		res.Out, res.Cut = res.Out[len(res.Out)-op.Keep:], true
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.TimedOut, res.Status, res.Code = true, "stopped after "+limit.String(), -1
	case ctx.Err() != nil:
		res.Status, res.Code = "stopped after "+time.Since(began).Round(time.Second).String()+", before it ended", -1
	case errors.As(err, &exit):
		res.Status, res.Code = exit.Error(), exit.ExitCode()
	case errors.Is(err, exec.ErrWaitDelay):
		// It ended with success, and something it started still held its
		// output.
	case err != nil:
		res.Error = err.Error()
	}
	return res
}

// excludeBorg keeps the .borg directory out of a repository's status,
// through its info/exclude file, which is not part of the project's files.
func excludeBorg(path string) error {
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, line := range strings.Split(string(content), "\n") {
		if strings.TrimSpace(line) == "/.borg/" {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		content = append(content, '\n')
	}
	return os.WriteFile(path, append(content, "/.borg/\n"...), 0o644)
}
