package home

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/BurntSushi/toml"
)

// Subscriptions is a cube's subscriptions.toml: the levels work is addressed
// to, and the subscriptions whose models its drones may run on. The Queen
// writes it by hand. A cube without the file has no levels: its drones run
// on the harness and model that are named when they start.
type Subscriptions struct {
	// Levels names the levels, the weakest first.
	Levels []string `toml:"levels"`
	// Default is the level of a directive that names none.
	Default string `toml:"default"`
	// List holds the subscriptions in the order they are used: a body
	// comes from the first one that fits.
	List []Subscription `toml:"subscription"`
}

// Subscription is one account with one harness.
type Subscription struct {
	Name    string `toml:"name"`
	Harness string `toml:"harness"`
	// Vendor is who makes the subscription's models. A review goes to
	// another vendor than the builder's.
	Vendor string `toml:"vendor"`
	// Config is the harness's config directory for this account, as an
	// absolute path or one that begins with ~/; empty for the harness's own.
	// On another machine a directory below the Queen's home directory is
	// the same one below the home directory there.
	Config string `toml:"config"`
	// Models names the subscription's model for each level it serves.
	Models map[string]string `toml:"models"`
}

// DefaultLevels are the levels of a cube whose subscriptions.toml names none.
var DefaultLevels = []string{"low", "medium", "high"}

// vendors names the vendor of the harnesses that run one vendor's models.
var vendors = map[string]string{"claude": "anthropic", "codex": "openai", "agy": "google"}

// VendorOf returns the vendor of a harness that runs one vendor's models,
// or "".
func VendorOf(harness string) string { return vendors[harness] }

const subscriptionsFile = "subscriptions.toml"

// Subscriptions reads the cube's subscriptions.toml. A cube without the
// file has none.
func (h *Home) Subscriptions() (Subscriptions, error) {
	var s Subscriptions
	content, err := h.read(subscriptionsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if _, err := toml.Decode(content, &s); err != nil {
		return s, fmt.Errorf("%s: %w", subscriptionsFile, err)
	}
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", subscriptionsFile, err)
	}
	return s, nil
}

// check fills in what the file leaves open and reports what is wrong with
// it.
func (s *Subscriptions) check() error {
	if len(s.Levels) == 0 {
		s.Levels = DefaultLevels
	}
	for i, level := range s.Levels {
		if level == "" || Slug(level) != level {
			return fmt.Errorf("the level %q is not a lower-case word", level)
		}
		if slices.Contains(s.Levels[:i], level) {
			return fmt.Errorf("the level %s is named twice", level)
		}
	}
	if s.Default == "" {
		s.Default = s.Levels[(len(s.Levels)-1)/2]
	}
	if !slices.Contains(s.Levels, s.Default) {
		return fmt.Errorf("the default level %q is not one of the levels", s.Default)
	}
	for i := range s.List {
		sub := &s.List[i]
		if sub.Name == "" || Slug(sub.Name) != sub.Name {
			return fmt.Errorf("the subscription name %q is not lower-case words joined by hyphens", sub.Name)
		}
		if slices.ContainsFunc(s.List[:i], func(other Subscription) bool { return other.Name == sub.Name }) {
			return fmt.Errorf("the subscription %s is named twice", sub.Name)
		}
		if sub.Harness == "" {
			return fmt.Errorf("the subscription %s names no harness", sub.Name)
		}
		if sub.Vendor == "" {
			sub.Vendor = VendorOf(sub.Harness)
		}
		if sub.Vendor == "" {
			return fmt.Errorf("the subscription %s names no vendor, and %s runs the models of several", sub.Name, sub.Harness)
		}
		if sub.Config != "" {
			config, err := absolute(sub.Config)
			if err != nil {
				return fmt.Errorf("the subscription %s: config: %w", sub.Name, err)
			}
			sub.Config = config
		}
		if len(sub.Models) == 0 {
			return fmt.Errorf("the subscription %s names no models", sub.Name)
		}
		for level, model := range sub.Models {
			if !slices.Contains(s.Levels, level) {
				return fmt.Errorf("the subscription %s has a model for %q, which is not one of the levels", sub.Name, level)
			}
			if model == "" {
				return fmt.Errorf("the subscription %s names no model for the level %s", sub.Name, level)
			}
		}
	}
	return nil
}

// Any reports whether the cube has subscriptions, and so levels.
func (s Subscriptions) Any() bool { return len(s.List) > 0 }

// Rank returns a level's place among the levels, the weakest being 0, and
// whether it is one of them.
func (s Subscriptions) Rank(level string) (int, bool) {
	i := slices.Index(s.Levels, level)
	return i, i >= 0
}

// Find returns the subscription with the given name.
func (s Subscriptions) Find(name string) (Subscription, bool) {
	for _, sub := range s.List {
		if sub.Name == name {
			return sub, true
		}
	}
	return Subscription{}, false
}
