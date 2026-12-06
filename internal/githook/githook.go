// Package githook is the git side of a drone's limits. git runs borg's hooks
// for a drone, through settings in the drone's environment, and for nobody
// else: the hooks refuse a push, and a change to any branch but the drone's
// own in the repositories it works in. Each hook then runs the repository's
// own hook of the same name.
package githook

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// What the vinculum puts in a drone's environment, for `borg drone-exec`.
const (
	// HooksEnv names the directory of borg's hooks.
	HooksEnv = "BORG_GIT_HOOKS"
	// BranchEnv names the one branch the drone commits on with plain git;
	// empty for a drone without a worktree of its own.
	BranchEnv = "BORG_BRANCH"
	// DirsEnv lists the directories whose repositories the drone works
	// in, separated like PATH.
	DirsEnv = "BORG_GIT_DIRS"
)

// What `borg drone-exec` adds for the hooks.
const (
	// reposEnv lists the repositories the limits hold in, one git
	// directory per line.
	reposEnv = "BORG_GIT_REPOS"
	// keyEnv names the environment variable through which git is given
	// borg's hooks directory.
	keyEnv = "BORG_GIT_KEY"
)

// ParametersEnv names the variable whose settings git reads after the ones
// Env adds: a hooks directory named there replaces borg's.
const ParametersEnv = "GIT_CONFIG_PARAMETERS"

// Names lists the hooks git runs on the machine a command is typed on, and
// those of a repository that is pushed to.
var Names = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch",
	"pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-rebase", "post-checkout", "post-merge", "pre-push", "reference-transaction",
	"post-rewrite", "pre-auto-gc", "post-index-change", "sendemail-validate", "push-to-checkout",
	"pre-receive", "update", "proc-receive", "post-receive", "post-update",
}

// withInput are the hooks git passes lines to on standard input.
var withInput = []string{"pre-push", "reference-transaction", "post-rewrite", "pre-receive", "post-receive", "proc-receive"}

// ReadsInput reports whether git passes a hook lines on standard input.
func ReadsInput(hook string) bool { return slices.Contains(withInput, hook) }

// Write puts the hook scripts in dir. Each one hands over to `git-hook` of
// the borg program at the given path.
func Write(dir, borg string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(borg, "'", `'\''`) + "'"
	for _, name := range Names {
		want := []byte("#!/bin/sh\nexec " + quoted + " git-hook " + name + " \"$@\"\n")
		path := filepath.Join(dir, name)
		if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
			continue
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, want, 0o755); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	return nil
}

func lookup(environ []string, name string) string {
	for _, kv := range environ {
		if value, ok := strings.CutPrefix(kv, name+"="); ok {
			return value
		}
	}
	return ""
}

// Env returns what to add to a drone's environment, given what the vinculum
// put there, so that git runs borg's hooks: the hooks directory as the last
// of git's settings from the environment, after any the Queen has there.
// It returns nil for an environment without a hooks directory.
func Env(environ []string) map[string]string {
	dir := lookup(environ, HooksEnv)
	if dir == "" {
		return nil
	}
	n, err := strconv.Atoi(lookup(environ, "GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	var repos []string
	for _, d := range filepath.SplitList(lookup(environ, DirsEnv)) {
		if repo := repository(d); repo != "" && !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	return map[string]string{
		"GIT_CONFIG_COUNT":                    strconv.Itoa(n + 1),
		fmt.Sprintf("GIT_CONFIG_KEY_%d", n):   "core.hooksPath",
		fmt.Sprintf("GIT_CONFIG_VALUE_%d", n): dir,
		keyEnv:                                fmt.Sprintf("GIT_CONFIG_KEY_%d", n),
		reposEnv:                              strings.Join(repos, "\n"),
	}
}

// Strip returns an environment without what marks a drone's git: what the
// vinculum put there and what Env added.
func Strip(environ []string) []string {
	drop := []string{HooksEnv, BranchEnv, DirsEnv, reposEnv, keyEnv}
	count := ""
	if key := lookup(environ, keyEnv); key != "" {
		n := strings.TrimPrefix(key, "GIT_CONFIG_KEY_")
		drop = append(drop, key, "GIT_CONFIG_VALUE_"+n, "GIT_CONFIG_COUNT")
		if n != "0" {
			count = "GIT_CONFIG_COUNT=" + n
		}
	}
	var out []string
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); !slices.Contains(drop, name) {
			out = append(out, kv)
		}
	}
	if count != "" {
		out = append(out, count)
	}
	return out
}

// repository returns the git directory shared by all working trees of the
// repository that dir lies in, or "" when it lies in none. dir is "" for the
// repository git runs a hook in.
func repository(dir string) string {
	args := []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	repo := strings.TrimSpace(string(out))
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	return repo
}

// Refusal returns why a hook refuses what git is about to do, or "". It is
// called in the hook's own environment and directory.
func Refusal(hook string, args []string, input []byte) string {
	switch hook {
	case "pre-push":
		return "pushing is the Queen's to allow. Ask with `borg act push`, or `borg act pr` for a pull request."
	case "reference-transaction":
		if len(args) == 0 || args[0] != "prepared" {
			return ""
		}
		own := os.Getenv(BranchEnv)
		var updates [][]string
		for _, line := range strings.Split(string(input), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 3 {
				continue
			}
			if branch, ok := strings.CutPrefix(fields[2], "refs/heads/"); ok && (own == "" || branch != own) {
				updates = append(updates, fields)
			}
		}
		if len(updates) == 0 {
			return ""
		}
		repo := repository("")
		if repo == "" || !slices.Contains(strings.Split(os.Getenv(reposEnv), "\n"), repo) {
			return "" // a repository the drone made or fetched for itself
		}
		other := ""
		for _, u := range updates {
			if !unchanged(repo, u[0], u[1], u[2]) {
				other = strings.TrimPrefix(u[2], "refs/heads/")
				break
			}
		}
		if other == "" {
			return ""
		}
		if own == "" {
			return fmt.Sprintf("the branch %s is not yours to change: you share this tree. "+
				"Commit your files with `borg act commit -m MESSAGE FILE…`; a branch lands with `borg act land`.", other)
		}
		return fmt.Sprintf("the branch %s is not yours to change: you commit on %s only. "+
			"A branch lands with `borg act land`.", other, own)
	}
	return ""
}

// unchanged reports whether an update leaves a ref at the commit it is at.
// git runs the hook for these too when it packs refs: once to write a ref's
// value into packed-refs, and once to delete the file that held it.
func unchanged(repo, old, new, ref string) bool {
	zero := func(oid string) bool { return strings.Trim(oid, "0") == "" }
	if zero(new) {
		return !zero(old) && packed(repo, ref) == old
	}
	out, err := exec.Command("git", "rev-parse", "--verify", "-q", ref).Output()
	return err == nil && strings.TrimSpace(string(out)) == new
}

// packed returns the commit that the packed-refs file of a repository holds
// for a ref, or "".
func packed(repo, ref string) string {
	content, err := os.ReadFile(filepath.Join(repo, "packed-refs"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(content), "\n") {
		if oid, name, ok := strings.Cut(line, " "); ok && name == ref {
			return oid
		}
	}
	return ""
}

// Own returns the repository's own hook of the given name, the one git would
// run without borg's hooks, or "" when there is none.
func Own(hook string) string {
	key := os.Getenv(keyEnv)
	if key == "" {
		return ""
	}
	cmd := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	// The setting that names borg's hooks is renamed for this one call.
	cmd.Env = append(os.Environ(), key+"=borg.hooks")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" || dir == os.Getenv(HooksEnv) {
		return ""
	}
	path := filepath.Join(dir, hook)
	if info, err := os.Stat(path); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return ""
	}
	return path
}
