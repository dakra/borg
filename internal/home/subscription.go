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
// run on. It also names the workflow of a directive for which none is
// named. It is read from cube.toml in the cube's home, then, for what
// that leaves open, from subscriptions.toml in borg's config directory, and
// last from what is built in. `borg setup` writes subscriptions.toml and
// `borg cube init` the use of a cube's cube.toml, and the Queen changes
// both by hand. Only subscriptions.toml defines subscriptions and APIs: it
// is the catalogue, and a cube names those it uses.
type Subscriptions struct {
	// Size and Effort are those of a directive the Queen starts.
	Size   string `toml:"size"`
	Effort string `toml:"effort"`
	// Request holds those of a drone that a drone asks for.
	Request At `toml:"request"`
	// Use names the subscriptions of the catalogue that drones run on, in
	// the order they are tried; nil for all of them, in the catalogue's
	// order. It is taken whole from one file.
	Use []string `toml:"use"`
	// List holds the subscriptions in the order they are used: a body
	// comes from the first one that fits. In one file by itself it holds
	// those the file defines.
	List []Subscription `toml:"subscription"`
	// Catalogue holds every subscription that is defined, in the order of
	// its file, also those that Use leaves out.
	Catalogue []Subscription `toml:"-"`
	// Namer names the API whose model names a directive that the Queen
	// starts without a name: nil where the file does not say, and empty
	// for none, which leaves the name to the directive's first words.
	Namer *string `toml:"namer"`
	// Workflow names the workflow of a directive the Queen starts for
	// which she names none, and whose area names none.
	Workflow string `toml:"workflow"`
	// Reviews holds, by the name of a workflow, the reviews that take the
	// place of those the workflow names, in this cube. Only a cube's
	// cube.toml sets them.
	Reviews map[string][]string `toml:"reviews"`
	// APIs holds the APIs that are defined.
	APIs []API `toml:"api"`
}

// API is one account with the API of a model.
type API struct {
	Name string `toml:"name"`
	// URL is the endpoint its requests go to, which takes those of
	// Anthropic's Messages API; empty for Anthropic's own.
	URL   string `toml:"url"`
	Model string `toml:"model"`
	// Key is the account's API key; empty for a server that asks for none.
	Key string `toml:"key"`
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

// SubscriptionsFile is the name of the file in borg's config directory.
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
	return Subscriptions{Size: "l", Effort: "high", Request: At{Size: "l", Effort: "high"}, Workflow: WorkflowTalk, List: []Subscription{own}}
}

// Subscriptions reads what the cube's drones run on. shared is the file in
// borg's config directory; empty for none.
func (h *Home) Subscriptions(shared string) (Subscriptions, error) {
	return ReadSubscriptions(h.Path(CubeFile), shared)
}

// ReadSubscriptions reads what drones run on from a cube's cube.toml, then
// from the shared subscriptions.toml, then from what is built in. The
// subscriptions are those that the shared file defines, else the built-in
// one, and of them those that the first file with a use names. The APIs are
// those that the shared file defines, and the namer is the one that the
// first file with a namer names.
func ReadSubscriptions(cube, shared string) (Subscriptions, error) {
	s, meta, err := decode(cube, true)
	if err != nil {
		return s, err
	}
	if len(s.List) > 0 {
		name := s.List[0].Name
		return s, fmt.Errorf("%s: the block of the subscription %s belongs in %s, and a cube names the subscriptions it uses with use = [%q]",
			cube, name, shared, name)
	}
	if len(s.APIs) > 0 {
		name := s.APIs[0].Name
		return s, fmt.Errorf("%s: the block of the api %s belongs in %s, and a cube names the one that names its directives with namer = %q",
			cube, name, shared, name)
	}
	if err := s.verify(cube, meta); err != nil {
		return s, err
	}
	file, err := ReadSubscriptionsFile(shared)
	if err != nil {
		return s, err
	}
	of, namerOf := cube, cube
	if s.Use == nil {
		of = shared
	}
	if s.Namer == nil {
		namerOf = shared
	}
	s.fill(file)
	s.fill(builtIn())
	if _, ok := s.NamerAPI(); !ok && s.Namer != nil && *s.Namer != "" {
		return s, fmt.Errorf("%s: namer names %s, and %s defines no api of that name", namerOf, *s.Namer, shared)
	}
	s.Catalogue = s.List
	if s.Use != nil {
		s.List = nil
		for _, name := range s.Use {
			i := slices.IndexFunc(s.Catalogue, func(sub Subscription) bool { return sub.Name == name })
			if i < 0 {
				return s, fmt.Errorf("%s: use names %s, and %s defines no subscription of that name", of, name, shared)
			}
			s.List = append(s.List, s.Catalogue[i])
		}
	}
	if err := s.checkReviews(); err != nil {
		return s, fmt.Errorf("%s: %w", cube, err)
	}
	return s, nil
}

// checkReviews reports what is wrong with the reviews a cube's file names:
// one that is by none of its subscriptions or a harness, or by a harness
// whose name is that of a subscription it does not use. Whether the
// workflows it names are there, `borg setup` says.
func (s Subscriptions) checkReviews() error {
	for _, flow := range slices.Sorted(maps.Keys(s.Reviews)) {
		named := map[string]bool{}
		for _, name := range s.Reviews[flow] {
			r, err := ParseReview(name)
			if err == nil {
				_, err = s.CubeReviewer(r)
			}
			if err == nil && named[r.Name] {
				err = fmt.Errorf("the review %q is named twice", r.Name)
			}
			if err != nil {
				return fmt.Errorf("[reviews] %s: %w", flow, err)
			}
			named[r.Name] = true
		}
	}
	return nil
}

// Reviewer is who does a review in a cube.
type Reviewer struct {
	Other bool
	// Subscription is the one subscription of the cube the review runs on,
	// and Harness the harness it runs on.
	Subscription string
	Harness      string
	// Unused is set where the review names a subscription that the cube
	// does not use.
	Unused bool
}

// Reviewer returns who does a review in the cube: a drone of another
// vendor, else one on the subscription of its name where the cube uses
// it, else on the harness of its name. It is an error where the name is
// neither that of a subscription that is defined nor of a harness.
func (s Subscriptions) Reviewer(r Review) (Reviewer, error) {
	named := func(sub Subscription) bool { return sub.Name == r.By }
	defined := s.Catalogue
	if defined == nil {
		defined = s.List
	}
	switch i := slices.IndexFunc(s.List, named); {
	case r.Other():
		return Reviewer{Other: true}, nil
	case i >= 0:
		return Reviewer{Subscription: r.By, Harness: s.List[i].Harness}, nil
	case slices.Contains(harness.Names, r.By):
		return Reviewer{Harness: r.By}, nil
	case slices.ContainsFunc(defined, named):
		return Reviewer{Unused: true}, nil
	}
	return Reviewer{}, fmt.Errorf("the review %s is by neither %s, a harness, one of %s, nor a subscription that is defined",
		r.Name, ReviewOther, strings.Join(harness.Names, ", "))
}

// CubeReviewer returns who does a review that is named for this cube alone:
// in its cube.toml, or for a directive of it. Beyond what Reviewer refuses,
// it is an error where the review is by a subscription that the cube does
// not use, or by a harness whose name is that of such a subscription.
func (s Subscriptions) CubeReviewer(r Review) (Reviewer, error) {
	by, err := s.Reviewer(r)
	switch {
	case err != nil:
		return by, err
	case by.Unused:
		return by, fmt.Errorf("the review %s is by the subscription %s, which the cube does not use", r.Name, r.By)
	case by.Subscription == "" && slices.ContainsFunc(s.Catalogue, func(sub Subscription) bool { return sub.Name == r.By }):
		return by, fmt.Errorf("the review %s names the subscription %s, which the cube does not use, as well as the harness of that name: "+
			"name the subscription in use, or give it another name", r.Name, r.By)
	}
	return by, nil
}

// ReadSubscriptionsFile reads one file as it is written: what it leaves
// open is empty. A file that does not exist, or whose path is empty, leaves
// everything open.
func ReadSubscriptionsFile(path string) (Subscriptions, error) {
	s, meta, err := decode(path, false)
	if err != nil {
		return s, err
	}
	if s.Reviews != nil {
		return s, fmt.Errorf("%s: [reviews] belongs in a cube's %s: the reviews of a workflow for every cube are in its file", path, CubeFile)
	}
	return s, s.verify(path, meta)
}

// ReadCubeSubscriptions reads what a cube's cube.toml says about what its
// drones run on, as it is written.
func ReadCubeSubscriptions(path string) (Subscriptions, error) {
	s, meta, err := decode(path, true)
	if err != nil {
		return s, err
	}
	return s, s.verify(path, meta)
}

// decode reads one file without looking at what it says. In a cube's
// cube.toml, the settings of the cube itself are known as well.
func decode(path string, cube bool) (Subscriptions, toml.MetaData, error) {
	var file struct {
		Cube
		Subscriptions
	}
	if path == "" {
		return file.Subscriptions, toml.MetaData{}, nil
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return file.Subscriptions, toml.MetaData{}, nil
	}
	if err != nil {
		return file.Subscriptions, toml.MetaData{}, err
	}
	var into any = &file.Subscriptions
	if cube {
		into = &file
	}
	meta, err := toml.Decode(string(content), into)
	if err != nil {
		return file.Subscriptions, meta, fmt.Errorf("%s: %w", path, err)
	}
	return file.Subscriptions, meta, nil
}

// verify reports what is wrong with a file that decode read, and completes
// its subscriptions.
func (s *Subscriptions) verify(path string, meta toml.MetaData) error {
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return fmt.Errorf("%s: %q is not a setting", path, unknown[0].String())
	}
	if err := s.check(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// fill takes from another file what s leaves open.
func (s *Subscriptions) fill(from Subscriptions) {
	for into, value := range map[*string]string{
		&s.Size: from.Size, &s.Effort: from.Effort, &s.Request.Size: from.Request.Size, &s.Request.Effort: from.Request.Effort,
		&s.Workflow: from.Workflow,
	} {
		if *into == "" {
			*into = value
		}
	}
	if s.Use == nil {
		s.Use = from.Use
	}
	if len(s.List) == 0 {
		s.List = from.List
	}
	if s.Namer == nil {
		s.Namer = from.Namer
	}
	if len(s.APIs) == 0 {
		s.APIs = from.APIs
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
	if s.Workflow != "" && Slug(s.Workflow) != s.Workflow {
		return fmt.Errorf("the workflow name %q is not lower-case words joined by hyphens", s.Workflow)
	}
	if s.Use != nil && len(s.Use) == 0 {
		return errors.New("use names no subscription: name those drones run on, or leave use out for all of them")
	}
	for i, name := range s.Use {
		if slices.Contains(s.Use[:i], name) {
			return fmt.Errorf("use names %s twice", name)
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
	for i, a := range s.APIs {
		if a.Name == "" || Slug(a.Name) != a.Name {
			return fmt.Errorf("the api name %q is not lower-case words joined by hyphens", a.Name)
		}
		if slices.ContainsFunc(s.APIs[:i], func(other API) bool { return other.Name == a.Name }) {
			return fmt.Errorf("the api %s is named twice", a.Name)
		}
		if a.Model == "" {
			return fmt.Errorf("the api %s names no model", a.Name)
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

// NamerAPI returns the API whose model names a directive that the Queen
// starts without a name, and whether there is one.
func (s Subscriptions) NamerAPI() (API, bool) {
	if s.Namer == nil {
		return API{}, false
	}
	i := slices.IndexFunc(s.APIs, func(a API) bool { return a.Name == *s.Namer })
	if i < 0 {
		return API{}, false
	}
	return s.APIs[i], true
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
