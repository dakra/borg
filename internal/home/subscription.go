package home

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dakra/borg/internal/harness"
)

// Sizes are the sizes of model that work is addressed to, the smallest
// first. A size stands for one model of each vendor.
var Sizes = []string{"s", "m", "l", "xl"}

// At is a size of model and a reasoning effort, one of harness.Efforts.
type At struct {
	Size   string `toml:"size"`
	Effort string `toml:"effort"`
}

// Subscriptions says what a cube's drones run on: the size and effort of a
// drone for which none is named, and the subscriptions whose models they
// run on. It is read from subscriptions.toml in the cube's home, then, for
// what that file leaves open, from the file of that name in borg's config
// directory, and last from what is built in. The Queen writes both files
// by hand.
type Subscriptions struct {
	// Size and Effort are those of a directive the Queen starts.
	Size   string `toml:"size"`
	Effort string `toml:"effort"`
	// Request holds those of a drone that a drone asks for.
	Request At `toml:"request"`
	// List holds the subscriptions in the order they are used: a body
	// comes from the first one that fits. It is taken whole from one file.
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
	// Models names the subscription's model for each size it serves: the
	// ones that are known for its harness and vendor, with those the file
	// names in their place. In the file, an empty name says that the
	// subscription has no model of that size.
	Models map[string]string `toml:"models"`
}

// SubscriptionsFile is the name of the file, in a cube's home and in borg's
// config directory.
const SubscriptionsFile = "subscriptions.toml"

// vendors names the vendor of the harnesses that run one vendor's models
// unless told otherwise.
var vendors = map[string]string{"claude": "anthropic", "codex": "openai", "agy": "google"}

// VendorOf returns the vendor whose models a harness runs when none is
// named, or "".
func VendorOf(harness string) string { return vendors[harness] }

// known names the models of each size, by harness and vendor. Claude Code
// takes names that follow the newest model of a family.
var known = map[string]map[string]string{
	"claude/anthropic": {"s": "haiku", "m": "sonnet", "l": "opus", "xl": "fable"},
	"codex/openai":     {"s": "gpt-6-luna", "m": "gpt-6.1-terra", "l": "gpt-6.2-sol", "xl": "gpt-6.2-astra"},
	"agy/google":       {"s": "gemini-4-hydrogen", "m": "gemini-4-neon", "l": "gemini-4-neon", "xl": "gemini-4-carbon"},
	"pi/anthropic":     {"s": "claude-haiku-5.5", "m": "claude-sonnet-5.5", "l": "claude-opus-5.5", "xl": "claude-fable-5.2"},
	"pi/openai":        {"s": "gpt-6-luna", "m": "gpt-6.1-terra", "l": "gpt-6.2-sol", "xl": "gpt-6.2-astra"},
	"pi/google":        {"s": "gemini-4-hydrogen", "m": "gemini-4-neon", "l": "gemini-4-neon", "xl": "gemini-4-carbon"},
}

// Vendors returns the vendors whose models are known for a harness, sorted.
func Vendors(harness string) []string {
	var of []string
	for pair := range known {
		if name, vendor, _ := strings.Cut(pair, "/"); name == harness {
			of = append(of, vendor)
		}
	}
	slices.Sort(of)
	return of
}

// OwnAccount returns the subscription that stands for a harness's own
// account, with the models that are known for it, and whether any are.
// vendor is empty for the one whose models the harness runs when none is
// named.
func OwnAccount(harness, vendor string) (Subscription, bool) {
	sub := Subscription{Harness: harness, Vendor: vendor}
	return sub, sub.check() == nil
}

// builtIn is what drones run on where neither file says.
func builtIn() Subscriptions {
	own, _ := OwnAccount("claude", "")
	own.Name = "claude"
	return Subscriptions{Size: "l", Effort: "high", Request: At{Size: "l", Effort: "high"}, List: []Subscription{own}}
}

// Subscriptions reads what the cube's drones run on. shared is the file in
// borg's config directory; empty for none.
func (h *Home) Subscriptions(shared string) (Subscriptions, error) {
	return ReadSubscriptions(h.Path(SubscriptionsFile), shared)
}

// ReadSubscriptions reads what drones run on from a cube's file, then from
// the shared one, then from what is built in.
func ReadSubscriptions(cube, shared string) (Subscriptions, error) {
	var s Subscriptions
	for _, path := range []string{cube, shared} {
		file, err := ReadSubscriptionsFile(path)
		if err != nil {
			return s, err
		}
		s.fill(file)
	}
	s.fill(builtIn())
	return s, nil
}

// ReadSubscriptionsFile reads one file as it is written: what it leaves
// open is empty. A file that does not exist, or whose path is empty, leaves
// everything open.
func ReadSubscriptionsFile(path string) (Subscriptions, error) {
	var s Subscriptions
	if path == "" {
		return s, nil
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	meta, err := toml.Decode(string(content), &s)
	if err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return s, fmt.Errorf("%s: %q is not a setting", path, unknown[0].String())
	}
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// fill takes from another file what s leaves open.
func (s *Subscriptions) fill(from Subscriptions) {
	for into, value := range map[*string]string{
		&s.Size: from.Size, &s.Effort: from.Effort, &s.Request.Size: from.Request.Size, &s.Request.Effort: from.Request.Effort,
	} {
		if *into == "" {
			*into = value
		}
	}
	if len(s.List) == 0 {
		s.List = from.List
	}
}

// check reports what is wrong with a file, and completes its subscriptions.
func (s *Subscriptions) check() error {
	for what, at := range map[string]At{"": {s.Size, s.Effort}, " of a request": s.Request} {
		if at.Size != "" && !slices.Contains(Sizes, at.Size) {
			return fmt.Errorf("the size%s, %q, is not one of %s", what, at.Size, strings.Join(Sizes, ", "))
		}
		if at.Effort != "" && !slices.Contains(harness.Efforts, at.Effort) {
			return fmt.Errorf("the effort%s, %q, is not one of %s", what, at.Effort, strings.Join(harness.Efforts, ", "))
		}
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
		if err := sub.check(); err != nil {
			return fmt.Errorf("the subscription %s %w", sub.Name, err)
		}
	}
	return nil
}

// check completes a subscription: its vendor, its config directory as an
// absolute path, and its model for each size. The error says what it lacks.
func (sub *Subscription) check() error {
	if sub.Vendor == "" {
		sub.Vendor = VendorOf(sub.Harness)
	}
	if sub.Vendor == "" {
		return fmt.Errorf("names no vendor, and %s runs the models of several", sub.Harness)
	}
	if sub.Config != "" {
		config, err := absolute(sub.Config)
		if err != nil {
			return fmt.Errorf("names a config directory, and %w", err)
		}
		sub.Config = config
	}
	models := maps.Clone(known[sub.Harness+"/"+sub.Vendor])
	if models == nil {
		models = map[string]string{}
	}
	for size, model := range sub.Models {
		if !slices.Contains(Sizes, size) {
			return fmt.Errorf("has a model for %q, which is not one of the sizes %s", size, strings.Join(Sizes, ", "))
		}
		if model == "" {
			delete(models, size)
		} else {
			models[size] = model
		}
	}
	if len(models) == 0 {
		return fmt.Errorf("has no model: it names none, and none are known for %s with the models of %s", sub.Harness, sub.Vendor)
	}
	sub.Models = models
	return nil
}

// Harness returns the harness of a drone for which none is named: that of
// the first subscription.
func (s Subscriptions) Harness() string { return s.List[0].Harness }

// Find returns the subscription with the given name.
func (s Subscriptions) Find(name string) (Subscription, bool) {
	for _, sub := range s.List {
		if sub.Name == name {
			return sub, true
		}
	}
	return Subscription{}, false
}
