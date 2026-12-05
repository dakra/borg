package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Area is one area's area.md: a header the vinculum reads and a body of
// rules for the drones that work in the area. The Queen writes it by hand.
type Area struct {
	Name string `toml:"-"`

	Description string `toml:"description"`
	// Projects are the directories the area covers, as absolute paths; a
	// leading ~/ stands for the home directory. A drone of the area works
	// in the first one unless its asker already works in one of them.
	Projects []string `toml:"projects,omitempty"`
	// Harness and Model are what the area's drones run on; empty for what
	// the asking drone runs on.
	Harness string `toml:"harness,omitempty"`
	Model   string `toml:"model,omitempty"`
	// Worktrees is the directory new worktrees of the area's projects go
	// in, given like a project; empty for .borg/worktrees inside the
	// project.
	Worktrees string `toml:"worktrees,omitempty"`
	// Grants are the lasting actions the vinculum performs for the area's
	// drones without asking the Queen, written as on a directive.
	Grants []string `toml:"grants,omitempty"`

	Body string `toml:"-"`
}

func areaFile(name string) string { return "areas/" + name + "/area.md" }

// Area reads one area.
func (h *Home) Area(name string) (Area, error) {
	var a Area
	if name == "" || Slug(name) != name {
		return a, fmt.Errorf("area %q: %w", name, ErrNotFound)
	}
	content, err := h.read(areaFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return a, fmt.Errorf("area %s: %w", name, ErrNotFound)
	}
	if err != nil {
		return a, err
	}
	header, body, err := splitHeader(content)
	if err != nil {
		return a, fmt.Errorf("%s: %w", areaFile(name), err)
	}
	if _, err := toml.Decode(header, &a); err != nil {
		return a, fmt.Errorf("%s: %w", areaFile(name), err)
	}
	for i, project := range a.Projects {
		if a.Projects[i], err = absolute(project); err != nil {
			return a, fmt.Errorf("%s: projects: %w", areaFile(name), err)
		}
	}
	if a.Worktrees != "" {
		if a.Worktrees, err = absolute(a.Worktrees); err != nil {
			return a, fmt.Errorf("%s: worktrees: %w", areaFile(name), err)
		}
	}
	a.Name, a.Body = name, strings.TrimSpace(body)
	return a, nil
}

// absolute returns a directory the Queen named as a clean absolute path.
func absolute(path string) (string, error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q is not an absolute path", path)
	}
	return filepath.Clean(path), nil
}

// Areas lists the areas by name. An area whose file cannot be read is listed
// with the error as its description, so one bad file does not hide the rest.
func (h *Home) Areas() ([]Area, error) {
	entries, err := os.ReadDir(h.Path("areas"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Area
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		a, err := h.Area(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			a = Area{Name: e.Name(), Description: "unreadable: " + err.Error()}
		}
		out = append(out, a)
	}
	return out, nil
}
