package vinculum

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/machine"
)

// site is a machine as the vinculum works on it: the Queen's own, where the
// vinculum runs, or another one through its link.
type site struct {
	s    *Server
	host string // as Rex names it; "" for the Queen's machine
}

func (s *Server) site(host string) site { return site{s: s, host: host} }

// unreached says that another machine could not be asked. It is no answer
// about what is on that machine.
type unreached struct {
	host string
	err  error
	// handed is set when the machine was given the operation and did not
	// say what came of it.
	handed bool
}

func (e *unreached) Error() string {
	if e.handed {
		return fmt.Sprintf("the machine %s did not say what came of this, which may have been done there: look before asking again (%v)", e.host, e.err)
	}
	return fmt.Sprintf("the machine %s is not reached: %v", e.host, e.err)
}

func (e *unreached) Unwrap() error { return e.err }

// notReached reports whether an error says that a machine was not reached,
// which tells nothing about what is there.
func notReached(err error) bool {
	var away *unreached
	return errors.As(err, &away)
}

// exited is how a program that ran and failed ended.
type exited struct {
	status string
	code   int
}

func (e *exited) Error() string { return e.status }

// do carries an operation out on the machine. A program that ran and failed
// is no error here.
func (m site) do(op machine.Op) (machine.Result, error) {
	var res machine.Result
	if m.host == "" {
		res = machine.Do(context.Background(), op)
	} else {
		// A link that turns out to be down before it was given the
		// operation is set up once more.
		for try := 0; ; try++ {
			l, err := m.s.link(context.Background(), m.host)
			if err != nil {
				return res, &unreached{host: m.host, err: err}
			}
			var sent bool
			if res, sent, err = l.do(op); err == nil {
				break
			} else if sent || try > 0 {
				return res, &unreached{host: m.host, err: err, handed: sent}
			}
		}
	}
	if res.Error != "" {
		return res, errors.New(res.Error)
	}
	return res, nil
}

// said returns a reason that was worked out from what the machine answered.
// When the machine stopped answering meanwhile, that is the reason: what a
// program seemed to say then is no answer.
func (m site) said(err error) error {
	if err == nil || notReached(err) || m.s.linked(m.host) {
		return err
	}
	return &unreached{host: m.host, err: errLinkDown}
}

// reach reports whether the machine can be asked now.
func (m site) reach(ctx context.Context) error {
	if m.host == "" {
		return nil
	}
	if _, err := m.s.link(ctx, m.host); err != nil {
		return &unreached{host: m.host, err: err}
	}
	return nil
}

// run runs a program and returns what it wrote to standard output.
func (m site) run(op machine.Op) (string, error) {
	res, err := m.do(op)
	if err == nil && res.Status != "" {
		said := res.Stderr
		if op.Merged {
			said = res.Out
		}
		err = fmt.Errorf("%w: %s", &exited{res.Status, res.Code}, strings.TrimSpace(said))
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Out), nil
}

// git runs git in a project directory.
func (m site) git(dir string, args ...string) (string, error) {
	return m.gitEnv(dir, nil, args...)
}

// gitEnv runs git in a project directory, with env added to its environment.
func (m site) gitEnv(dir string, env []string, args ...string) (string, error) {
	out, err := m.run(machine.Op{Kind: machine.Run, Argv: append([]string{"git", "-C", dir}, args...), Env: env})
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// gitOK puts a question to git that it answers with its exit status. An
// error is a question that could not be put.
func (m site) gitOK(dir string, args ...string) (bool, error) {
	_, err := m.git(dir, args...)
	if exit := (*exited)(nil); err == nil || errors.As(err, &exit) {
		return err == nil, nil
	}
	return false, err
}

// diff runs git diff so that it prints the same whatever the settings for it
// are.
func (m site) diff(dir string, env []string, args ...string) (string, error) {
	return m.gitEnv(dir, env, append([]string{"diff", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/",
		"--no-relative", "--no-textconv", "--submodule=short", "--ignore-submodules=none"}, args...)...)
}

// commits lists commits, a line for each with its hash and its subject,
// whatever the settings for git log are.
func (m site) commits(dir string, args ...string) (string, error) {
	return m.git(dir, append([]string{"log", "--no-show-signature", "--format=%h %s"}, args...)...)
}

// uncommitted lists what is not committed in a worktree, as git prints it,
// untracked files included whatever the settings hide.
func (m site) uncommitted(dir string) (string, error) {
	return m.git(dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
}

// underway names what is half done in a working tree, such as a merge that
// waits for its conflicts to be resolved; "" when nothing is.
func (m site) underway(dir string) string {
	for what, marks := range map[string][]string{
		"a merge": {"MERGE_HEAD"}, "a cherry-pick": {"CHERRY_PICK_HEAD"}, "a revert": {"REVERT_HEAD"},
		"a rebase": {"rebase-merge", "rebase-apply"},
	} {
		for _, mark := range marks {
			path, err := m.git(dir, "rev-parse", "--path-format=absolute", "--git-path", mark)
			if err != nil {
				continue
			}
			if there, _ := m.exists(path); there {
				return what
			}
		}
	}
	return ""
}

// gitTimeout bounds a git or gh call that talks to another machine.
const gitTimeout = 5 * time.Minute

// remote runs a command that talks to a repository elsewhere, in dir,
// without a prompt for a name or a password.
func (m site) remote(dir, name string, args ...string) (string, error) {
	out, err := m.run(machine.Op{
		Kind: machine.Run, Dir: dir, Argv: append([]string{name}, args...),
		Env: []string{"GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1"}, Merged: true, Timeout: gitTimeout,
	})
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", filepath.Base(name), args[0], err)
	}
	return out, nil
}

// stat looks at a path: whether something is there, and whether that is a
// directory.
func (m site) stat(path string) (there, dir bool, err error) {
	res, err := m.do(machine.Op{Kind: machine.Stat, Path: path})
	return res.Exists, res.IsDir, err
}

func (m site) exists(path string) (bool, error) {
	there, _, err := m.stat(path)
	return there, err
}

// isDir reports whether path is known to be a directory.
func (m site) isDir(path string) bool {
	_, dir, err := m.stat(path)
	return err == nil && dir
}

// remove removes a file, which need not be there.
func (m site) remove(path string) {
	if path != "" {
		_, _ = m.do(machine.Op{Kind: machine.Remove, Path: path})
	}
}

// resolved returns a directory's path without symbolic links, and the path
// as it was named when that cannot be told. It fails when the machine is
// not reached.
func (m site) resolved(dir string) (string, error) {
	res, err := m.do(machine.Op{Kind: machine.Resolve, Path: dir})
	switch {
	case notReached(err):
		return "", err
	case err != nil || res.Path == "":
		return dir, nil
	}
	return res.Path, nil
}

// place asks git where a directory lies: the directory that the working
// trees of its repository share, the root of its own working tree, and its
// path below that root, which is empty or ends in a slash. All are "" for a
// directory that lies in no working tree.
func (m site) place(dir string) (common, root, prefix string, err error) {
	out, err := m.git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel", "--show-prefix")
	if exit := (*exited)(nil); errors.As(err, &exit) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", err
	}
	common, rest, _ := strings.Cut(out, "\n")
	root, prefix, _ = strings.Cut(rest, "\n")
	return common, root, prefix, nil
}

// workspaceOf returns the working tree a directive's drone works in, or its
// directory when that lies in no repository. It fails when the machine is
// not reached.
func (m site) workspaceOf(d home.Directive) (string, error) {
	root, err := m.git(d.Dir, "rev-parse", "--show-toplevel")
	switch {
	case notReached(err):
		return "", err
	case err == nil && root != "":
		return root, nil
	}
	return m.resolved(d.Dir)
}

// trusted lists the directories a harness is told to trust for a body that
// works in dir: dir, the root of its repository, and the main checkout a
// worktree belongs to.
func (m site) trusted(dir string) []string {
	dirs := []string{dir}
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if root, err := m.git(dir, "rev-parse", "--show-toplevel"); err == nil {
		add(root)
		if common, err := m.git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil && filepath.Base(common) == ".git" {
			add(filepath.Dir(common))
		}
	}
	return dirs
}

// on names a directory with the machine it lies on, for a reader who may
// take it for one of her own.
func on(host, dir string) string {
	if host == "" {
		return dir
	}
	return dir + " on " + host
}
