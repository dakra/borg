package vinculum

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// git runs git in a project directory.
func git(dir string, args ...string) (string, error) {
	return gitEnv(dir, nil, args...)
}

// gitEnv runs git in a project directory, with env added to its environment.
func gitEnv(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// within reports whether dir is one of the directories or lies below one.
func within(dir string, dirs []string) bool {
	dir = filepath.Clean(dir) + string(filepath.Separator)
	for _, d := range dirs {
		if strings.HasPrefix(dir, filepath.Clean(d)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// baseDir is the directory a requested drone works in, or takes its
// worktree from: the one the request names, else the asker's when the area
// covers it, else the area's first project.
func baseDir(asker store.Drone, area home.Area, named string) (string, error) {
	dir := asker.Dir
	switch {
	case named != "":
		if !filepath.IsAbs(named) {
			return "", errorf(http.StatusBadRequest, "the directory %q is not an absolute path", named)
		}
		dir = named
	case len(area.Projects) > 0 && !within(asker.Dir, area.Projects):
		dir = area.Projects[0]
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", errorf(http.StatusBadRequest, "%s is not a directory", dir)
	}
	return dir, nil
}

// worktree describes a worktree that can be made for a directive.
type worktree struct {
	base   string // the directory it is taken from
	prefix string // where base lies below the root of its tree
	root   string // the directory new worktrees go in
	// exclude is the repository's info/exclude file when root lies in
	// the repository's .borg directory, which that file keeps out of the
	// status.
	exclude string
}

// planWorktree checks that a worktree can be taken from base.
func planWorktree(base string, area home.Area) (worktree, error) {
	w := worktree{base: base, root: area.Worktrees}
	if inside, err := git(base, "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		return w, errorf(http.StatusBadRequest, "%s is not in the working tree of a git repository, so no worktree can be taken from it", base)
	}
	if _, err := git(base, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return w, errorf(http.StatusBadRequest, "the repository of %s has no commit yet, so no worktree can be taken from it", base)
	}
	var err error
	if w.prefix, err = git(base, "rev-parse", "--show-prefix"); err != nil {
		return w, err
	}
	if w.root == "" {
		// The repository's first working tree is the one it was made
		// with, also when base lies in another.
		list, err := git(base, "worktree", "list", "--porcelain")
		if err != nil {
			return w, err
		}
		first, _, _ := strings.Cut(list, "\n")
		main, ok := strings.CutPrefix(first, "worktree ")
		if !ok {
			return w, fmt.Errorf("git worktree list: no working tree in %q", first)
		}
		common, err := git(base, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return w, err
		}
		w.root = filepath.Join(main, ".borg", "worktrees")
		w.exclude = filepath.Join(common, "info", "exclude")
	}
	return w, nil
}

// add makes the worktree for a directive on a branch of its own, taken from
// what base has checked out. It returns the directory in the new worktree
// that corresponds to base, or the worktree's root when nothing committed
// lies in base.
func (w worktree) add(id string) (dir, branch string, err error) {
	path := filepath.Join(w.root, id)
	branch = "borg/" + id
	if err := os.MkdirAll(w.root, 0o755); err != nil {
		return "", "", err
	}
	if w.exclude != "" {
		if err := excludeBorg(w.exclude); err != nil {
			return "", "", err
		}
	}
	if _, err := git(w.base, "worktree", "add", "-q", "--no-track", "-b", branch, path, "HEAD"); err != nil {
		return "", "", err
	}
	dir = filepath.Join(path, w.prefix)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = path
	}
	return dir, branch, nil
}

// remove takes back what add made for a directive.
func (w worktree) remove(id string) {
	_, _ = git(w.base, "worktree", "remove", "--force", filepath.Join(w.root, id))
	_, _ = git(w.base, "branch", "-D", "borg/"+id)
}

// excludeBorg keeps the .borg directory out of the repository's status,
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

// uncommitted lists what is not committed in a worktree, as git prints it,
// untracked files included whatever the Queen's settings hide.
func uncommitted(dir string) (string, error) {
	return git(dir, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
}
