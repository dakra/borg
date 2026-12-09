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
// rules for the drones that work in the area. The Queen writes it, or
// accepts what a drone proposes.
type Area struct {
	Name string `toml:"-"`

	Description string `toml:"description"`
	// Projects are the directories the area covers, as absolute paths; a
	// leading ~/ stands for the home directory. A drone of the area works
	// in the first one unless its asker already works in one of them.
	Projects []string `toml:"projects,omitempty"`
	// Host is the machine the area's directories lie on and its drones
	// work on, as Rex names it; empty for the Queen's. On another machine
	// a directory is named without ~/.
	Host string `toml:"host,omitempty"`
	// Harness and Model are what the area's drones run on; empty for what
	// the asking drone runs on.
	Harness string `toml:"harness,omitempty"`
	Model   string `toml:"model,omitempty"`
	// Workflow names the workflow of a directive of the area that the
	// Queen starts; empty for the cube's.
	Workflow string `toml:"workflow,omitempty"`
	// Worktrees is the directory new worktrees of the area's projects go
	// in, given like a project; empty for .borg/worktrees inside the
	// project.
	Worktrees string `toml:"worktrees,omitempty"`
	// Setup is a command line the vinculum runs in each new worktree that
	// is taken from a project of the area for one of its directives, where
	// the project lies in the worktree, and Teardown one it runs there
	// before it removes the worktree; empty for none.
	Setup    string `toml:"setup,omitempty"`
	Teardown string `toml:"teardown,omitempty"`
	// Grants are the lasting actions the vinculum performs for the area's
	// drones without asking the Queen, written as on a directive.
	Grants []string `toml:"grants,omitempty"`
	// Reach is what the area's drones can reach beyond their workspace.
	Reach Reach `toml:"reach,omitempty"`
	// Cap is how large the area's entries may grow together, in tokens,
	// before they are consolidated; 0 for DefaultCap.
	Cap int `toml:"cap,omitzero"`

	Body string `toml:"-"`
}

// DefaultCap is the size cap of an area that sets none, in tokens.
const DefaultCap = 2000

// Reach is what an area's drones can reach beyond their workspace.
type Reach struct {
	// SSH and GitHub say whether the drones keep the Queen's SSH agent,
	// and her GitHub token in the environment and in gh; nil for yes.
	SSH    *bool `toml:"ssh,omitempty"`
	GitHub *bool `toml:"github,omitempty"`
	// Connectors says whether the harness's connectors are on.
	Connectors bool `toml:"connectors,omitempty"`
}

// AreaDraft returns the area.md a proposal would leave, and the one that is
// there now: "" for an area that does not exist yet. Of an area that exists
// the proposal replaces what it names, which is its description, its
// projects with their machine, the commands for its worktrees, its grants
// and its rules. Everything else in the file stays.
func (h *Home) AreaDraft(p Area) (was, now string, err error) {
	if p.Name == "" || Slug(p.Name) != p.Name {
		return "", "", fmt.Errorf("area name %q: %w", p.Name, ErrBadName)
	}
	was, err = h.read(areaFile(p.Name))
	if errors.Is(err, fs.ErrNotExist) {
		now, err = AreaFile(p)
		return "", now, err
	}
	if err != nil {
		return "", "", err
	}
	header, body, err := splitHeader(was)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", areaFile(p.Name), err)
	}
	var a Area
	if _, err := toml.Decode(header, &a); err != nil {
		return "", "", fmt.Errorf("%s: %w", areaFile(p.Name), err)
	}
	a.Body = body
	if p.Description != "" {
		a.Description = p.Description
	}
	if len(p.Projects) > 0 {
		a.Projects, a.Host = p.Projects, p.Host
	}
	if p.Setup != "" {
		a.Setup = p.Setup
	}
	if p.Teardown != "" {
		a.Teardown = p.Teardown
	}
	if len(p.Grants) > 0 {
		a.Grants = p.Grants
	}
	if p.Body != "" {
		a.Body = p.Body
	}
	now, err = AreaFile(a)
	return was, now, err
}

// PutArea writes content as an area's area.md and commits it with the
// message.
func (h *Home) PutArea(name, content, message string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if name == "" || Slug(name) != name {
		return fmt.Errorf("area name %q: %w", name, ErrBadName)
	}
	if err := h.write(areaFile(name), content); err != nil {
		return err
	}
	return h.commit(message)
}

// AreaFile returns the content of an area.md for a.
func AreaFile(a Area) (string, error) {
	body := strings.TrimSpace(a.Body)
	if body != "" {
		body += "\n"
	}
	return joinHeader(a, body)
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
		if a.Projects[i], err = absoluteOn(a.Host, project); err != nil {
			return a, fmt.Errorf("%s: projects: %w", areaFile(name), err)
		}
	}
	if a.Worktrees != "" {
		if a.Worktrees, err = absoluteOn(a.Host, a.Worktrees); err != nil {
			return a, fmt.Errorf("%s: worktrees: %w", areaFile(name), err)
		}
	}
	a.Name, a.Body = name, strings.TrimSpace(body)
	return a, nil
}

// absoluteOn returns a directory the Queen named on a machine as a clean
// absolute path. Her home directory is known on her own machine only.
func absoluteOn(host, path string) (string, error) {
	if host != "" && strings.HasPrefix(path, "~/") {
		return "", fmt.Errorf("%q is on the machine %s: name it as an absolute path there", path, host)
	}
	return absolute(path)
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
