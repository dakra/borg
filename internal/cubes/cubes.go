// Package cubes keeps the Queen's list of cubes: a small file in her config
// directory that names each cube's home and the default cube.
package cubes

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/BurntSushi/toml"
)

// Registry is the content of cubes.toml.
type Registry struct {
	Default string          `toml:"default"`
	Cubes   map[string]Cube `toml:"cubes"`

	path string
}

// Cube is one entry of the registry.
type Cube struct {
	Home string `toml:"home"`
}

// ConfigDirEnv names the environment variable that overrides where the list
// of cubes is kept.
const ConfigDirEnv = "BORG_CONFIG_DIR"

// Dir returns the directory that holds cubes.toml: $BORG_CONFIG_DIR, or
// borg under the user's config directory.
func Dir() (string, error) {
	if dir := os.Getenv(ConfigDirEnv); dir != "" {
		return dir, nil
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "borg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "borg"), nil
}

// DataDir returns the directory under which a cube's home is made when the
// Queen names none: borg under $XDG_DATA_HOME, or under ~/.local/share.
func DataDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "borg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "borg"), nil
}

// Load reads the registry. A missing file is an empty registry.
func Load() (*Registry, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	r := &Registry{path: filepath.Join(dir, "cubes.toml")}
	if _, err := toml.DecodeFile(r.path, r); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", r.path, err)
	}
	if r.Cubes == nil {
		r.Cubes = map[string]Cube{}
	}
	return r, nil
}

// Save writes the registry.
func (r *Registry) Save() error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(r); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(r.path, buf.Bytes(), 0o644)
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Check reports whether a new cube can take the name.
func (r *Registry) Check(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("cube name %q: use lower-case letters, digits and hyphens", name)
	}
	if _, ok := r.Cubes[name]; ok {
		return fmt.Errorf("cube %s is already registered", name)
	}
	return nil
}

// Add registers a cube. The first cube becomes the default.
func (r *Registry) Add(name, home string) error {
	if err := r.Check(name); err != nil {
		return err
	}
	r.Cubes[name] = Cube{Home: home}
	if r.Default == "" {
		r.Default = name
	}
	return nil
}

// Resolve returns a cube by name. An empty name means the default cube.
func (r *Registry) Resolve(name string) (string, Cube, error) {
	if name == "" {
		name = r.Default
	}
	if name == "" {
		return "", Cube{}, errors.New("no cube yet: make one with `borg cube init`")
	}
	c, ok := r.Cubes[name]
	if !ok {
		return "", Cube{}, fmt.Errorf("no cube named %s", name)
	}
	return name, c, nil
}

// Names lists the registered cubes in alphabetical order.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.Cubes))
	for name := range r.Cubes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SocketPath returns where a cube's vinculum listens.
func SocketPath(home string) string { return filepath.Join(home, "vinculum.sock") }
