// Package home reads and writes a cube's home directory: its configuration,
// its directives and their records, all plain files in one git repository.
// Every change is committed. Nothing here pushes.
package home

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

const (
	cubeFile  = "cube.toml"
	gitignore = "state.db*\nvinculum.*\n.tmp-*\n"
)

// Home is one cube's directory.
type Home struct {
	Dir string

	mu sync.Mutex // serialises writes and their commits
}

// Cube is the content of cube.toml.
type Cube struct {
	Name string `toml:"name"`
	// Dir is the directory a directive of the Queen's starts in when she
	// names none and no area, and does not start it from a project of an
	// area; a leading ~/ stands for the home directory. Empty for the
	// directory she is in.
	Dir string `toml:"dir,omitempty"`
	// Budget is the ceiling of every top directive that sets none itself.
	Budget *Budget `toml:"budget,omitempty"`
}

// Budget is a ceiling on what one top directive may start.
type Budget struct {
	// Depth is how many directives deep requests may go, the top one
	// counted.
	Depth int `toml:"depth,omitempty"`
	// Bodies is how many drones may run at once for the top directive and
	// everything requested under it.
	Bodies int `toml:"bodies,omitempty"`
	// Size and Effort are the highest a request under the top directive
	// may name; empty for the top directive's own.
	Size   string `toml:"size,omitempty"`
	Effort string `toml:"effort,omitempty"`
}

// DefaultBudget applies where neither the directive nor the cube sets one.
var DefaultBudget = Budget{Depth: 5, Bodies: 20}

// Over returns b with every limit it leaves open taken from base.
func (b *Budget) Over(base Budget) Budget {
	if b == nil {
		return base
	}
	if b.Depth > 0 {
		base.Depth = b.Depth
	}
	if b.Bodies > 0 {
		base.Bodies = b.Bodies
	}
	if b.Size != "" {
		base.Size = b.Size
	}
	if b.Effort != "" {
		base.Effort = b.Effort
	}
	return base
}

// Create makes a new cube home at dir and commits its first files. dir must
// be empty or not exist: everything in a home is committed.
func Create(dir, name string) (*Home, error) {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("%s is not empty; a new cube needs a directory of its own", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "directives"), 0o755); err != nil {
		return nil, err
	}
	h := &Home{Dir: dir}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(Cube{Name: name}); err != nil {
		return nil, err
	}
	if err := h.write(cubeFile, buf.String()); err != nil {
		return nil, err
	}
	if err := h.write(".gitignore", gitignore); err != nil {
		return nil, err
	}
	if _, err := h.git("init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if err := h.commit("Create cube " + name); err != nil {
		return nil, err
	}
	return h, nil
}

// Open returns the cube home at dir.
func Open(dir string) (*Home, error) {
	if _, err := os.Stat(filepath.Join(dir, cubeFile)); err != nil {
		return nil, fmt.Errorf("%s is not a cube home: %w", dir, err)
	}
	return &Home{Dir: dir}, nil
}

// Cube reads cube.toml.
func (h *Home) Cube() (Cube, error) {
	var c Cube
	_, err := toml.DecodeFile(filepath.Join(h.Dir, cubeFile), &c)
	return c, err
}

// StartDir returns the cube's directory as an absolute path, "" when it
// has none.
func (c Cube) StartDir() (string, error) {
	if c.Dir == "" {
		return "", nil
	}
	return absolute(c.Dir)
}

// SetDir records the cube's directory, "" for none, and commits that.
func (h *Home) SetDir(dir string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, err := h.Cube()
	if err != nil {
		return err
	}
	c.Dir = dir
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	if err := h.write(cubeFile, buf.String()); err != nil {
		return err
	}
	return h.commit("Cube: its directory")
}

// WriteSubscriptions writes the cube's subscriptions.toml and commits it.
func (h *Home) WriteSubscriptions(content string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.write(SubscriptionsFile, content); err != nil {
		return err
	}
	return h.commit("Cube: its subscriptions")
}

// Path returns the absolute path of a file in the home.
func (h *Home) Path(elem ...string) string {
	return filepath.Join(append([]string{h.Dir}, elem...)...)
}

// write replaces a file's content through a temporary file, so a reader never
// sees half of it.
func (h *Home) write(rel, content string) error {
	path := h.Path(rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (h *Home) read(rel string) (string, error) {
	b, err := os.ReadFile(h.Path(rel))
	return string(b), err
}

// git runs git in the home. Signing and hooks are off: the vinculum commits
// unattended, and neither a passphrase prompt nor the Queen's own hooks belong
// in that.
func (h *Home) git(args ...string) (string, error) {
	base := []string{"-C", h.Dir, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}
	cmd := exec.Command("git", append(base, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// commit records every change in the home. It does nothing when there is none.
func (h *Home) commit(message string) error {
	if _, err := h.git("add", "-A"); err != nil {
		return err
	}
	if _, err := h.git("diff", "--cached", "--quiet"); err == nil {
		return nil
	}
	args := []string{"commit", "-q", "-m", message}
	if _, err := h.git("config", "user.email"); err != nil {
		// No identity is configured for this user; a commit needs one.
		args = append([]string{"-c", "user.name=borg", "-c", "user.email=borg@localhost"}, args...)
	}
	_, err := h.git(args...)
	return err
}

// ErrNotFound is returned when a directive does not exist.
var ErrNotFound = errors.New("not found")

// ErrBadName is returned for a name that cannot name a directory in the home.
var ErrBadName = errors.New("use up to five lower-case words joined by hyphens, in no more than 48 bytes")
