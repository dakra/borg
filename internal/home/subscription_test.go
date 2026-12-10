package home

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSubscriptions(t *testing.T) {
	dir := t.TempDir()
	h, err := Create(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), SubscriptionsFile)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	own := filepath.Join(dir, CubeFile)

	// Without a file, what is built in holds: Claude Code's own account,
	// with a model for every size.
	s, err := h.Subscriptions(shared)
	if err != nil {
		t.Fatal(err)
	}
	if s.Size != "l" || s.Effort != "high" || s.Request != (At{Size: "l", Effort: "high"}) || s.Harness() != "claude" {
		t.Errorf("without a file a drone runs at %+v", s)
	}
	if len(s.List) != 1 || s.List[0].Name != "claude" || s.List[0].Vendor != "anthropic" || s.List[0].Config != "" {
		t.Fatalf("without a file the list is %+v", s.List)
	}
	for size, model := range map[string]string{"s": "haiku", "m": "sonnet", "l": "opus", "xl": "fable"} {
		if got := s.List[0].Models[size]; got != model {
			t.Errorf("the size %s is %q on Claude Code", size, got)
		}
	}

	// A harness's own account has the models that are known for it, by
	// vendor where it runs those of several.
	for name, vendors := range map[string]string{"claude": "anthropic", "pi": "anthropic google openai", "vim": ""} {
		if got := strings.Join(Vendors(name), " "); got != vendors {
			t.Errorf("the vendors of %s are %q, want %q", name, got, vendors)
		}
	}
	if sub, ok := OwnAccount("pi", "openai"); !ok || sub.Vendor != "openai" || sub.Models["l"] != "gpt-6.2-sol" {
		t.Errorf("pi's own account with the models of OpenAI is %+v, %v", sub, ok)
	}
	if sub, ok := OwnAccount("codex", ""); !ok || sub.Vendor != "openai" || sub.Models["s"] != "gpt-6-luna" {
		t.Errorf("Codex's own account is %+v, %v", sub, ok)
	}
	if _, ok := OwnAccount("pi", ""); ok {
		t.Error("pi has an own account without a vendor")
	}

	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// The file in borg's config directory defines the subscriptions.
	write(shared, `
[[subscription]]
name = "work"
harness = "claude"
config = "~/.claude-work"
models = { xl = "opus", m = "" }

[[subscription]]
name = "copilot"
harness = "pi"
vendor = "openai"
models = { m = "github-copilot/gpt-6" }

[[subscription]]
name = "local"
harness = "pi"
vendor = "llama"
models = { s = "qwen" }
`)
	if s, err = h.Subscriptions(shared); err != nil {
		t.Fatal(err)
	}
	// A model the file names takes the place of the known one of its
	// size, and the other sizes keep theirs.
	work, ok := s.Find("work")
	if !ok || work.Vendor != "anthropic" || work.Config != filepath.Join(userHome, ".claude-work") || work.Models["xl"] != "opus" || work.Models["s"] != "haiku" {
		t.Errorf("work is %+v", work)
	}
	// An empty name takes a size away.
	if model, has := work.Models["m"]; has {
		t.Errorf("work has the model %q of the size m", model)
	}
	if copilot := s.List[1]; copilot.Name != "copilot" || copilot.Vendor != "openai" || copilot.Models["m"] != "github-copilot/gpt-6" || copilot.Models["xl"] != "gpt-6.2-astra" {
		t.Errorf("copilot is %+v", copilot)
	}
	// Where no models are known, the subscription serves what it names.
	if local := s.List[2]; len(local.Models) != 1 || local.Models["s"] != "qwen" {
		t.Errorf("local is %+v", local)
	}
	if _, ok := s.Find("none"); ok {
		t.Error("a subscription that is not listed was found")
	}
	if s.Size != "l" || s.Harness() != "claude" || len(s.Catalogue) != 3 {
		t.Errorf("with the shared file's subscriptions a drone runs at %+v", s)
	}

	// What the cube's cube.toml leaves open, the shared file says, each
	// setting by itself. The cube's own settings stand beside them.
	write(shared, `
size = "xl"
effort = "xhigh"
[request]
effort = "medium"
[[subscription]]
name = "plus"
harness = "codex"
[[subscription]]
name = "max"
harness = "claude"
`)
	write(own, "name = \"test\"\ndir = \"~/work\"\neffort = \"low\"\n\n[request]\nsize = \"s\"\n\n[budget]\ndepth = 3\n")
	if s, err = h.Subscriptions(shared); err != nil {
		t.Fatal(err)
	}
	if s.Size != "xl" || s.Effort != "low" || s.Request != (At{Size: "s", Effort: "medium"}) || names(s.List) != "plus max" || s.Harness() != "codex" {
		t.Errorf("the cube's file over the shared one gives %+v", s)
	}
	// One file by itself is read as it is written.
	if s, err := ReadCubeSubscriptions(own); err != nil || s.Size != "" || s.Effort != "low" || s.Request != (At{Size: "s"}) || len(s.List) != 0 || s.Use != nil {
		t.Errorf("the cube's file by itself is %+v, %v", s, err)
	}
	if s, err := ReadSubscriptionsFile(shared); err != nil || len(s.List) != 2 || s.List[0].Models["l"] != "gpt-6.2-sol" {
		t.Errorf("the shared file by itself is %+v, %v", s, err)
	}
	if s, err := ReadSubscriptionsFile(filepath.Join(dir, "none.toml")); err != nil || s.Size != "" || len(s.List) != 0 {
		t.Errorf("a file that is not there is %+v, %v", s, err)
	}
	if s, err := h.Subscriptions(""); err != nil || s.Size != "l" || s.Effort != "low" || s.List[0].Name != "claude" {
		t.Errorf("without a shared file: %+v, %v", s, err)
	}

	// use names the subscriptions that drones run on, in its order: the
	// cube's file first, then the shared one. The others are defined and
	// not used.
	for _, c := range []struct{ shared, own, list string }{
		{"", "", "plus max"},
		{`use = ["max"]`, "", "max"},
		{`use = ["max"]`, `use = ["plus"]`, "plus"},
		{"", `use = ["max", "plus"]`, "max plus"},
	} {
		write(own, c.own+"\n")
		write(shared, c.shared+"\n[[subscription]]\nname = \"plus\"\nharness = \"codex\"\n[[subscription]]\nname = \"max\"\nharness = \"claude\"\n")
		s, err := h.Subscriptions(shared)
		if err != nil || names(s.List) != c.list || names(s.Catalogue) != "plus max" {
			t.Errorf("with %q over %q the subscriptions are %v of %v, %v", c.own, c.shared, names(s.List), names(s.Catalogue), err)
		}
	}
	// Without a subscription defined, use names the built-in one.
	write(own, "")
	write(shared, "use = [\"claude\"]\n")
	if s, err := h.Subscriptions(shared); err != nil || names(s.List) != "claude" {
		t.Errorf("use of the built-in subscription gives %v, %v", names(s.List), err)
	}
	// A cube's file defines none, also where the block is wrong, and names
	// only what is defined.
	write(own, "[[subscription]]\nname = \"work\"\nmodel = \"x\"\n")
	if _, err := h.Subscriptions(shared); err == nil ||
		err.Error() != own+": the block of the subscription work belongs in "+shared+`, and a cube names the subscriptions it uses with use = ["work"]` {
		t.Errorf("a cube's file with a subscription gives %v", err)
	}
	write(own, "name = \"test\"\ndefault = \"l\"\n")
	if _, err := h.Subscriptions(shared); err == nil || err.Error() != own+`: "default" is not a setting` {
		t.Errorf("a cube's file with a setting that is none gives %v", err)
	}
	write(own, "use = [\"claude\", \"nope\"]\n")
	if _, err := h.Subscriptions(shared); err == nil || err.Error() != own+": use names nope, and "+shared+" defines no subscription of that name" {
		t.Errorf("a cube's use of a subscription that is not defined gives %v", err)
	}
	write(own, "")
	write(shared, "use = [\"nope\"]\n")
	if _, err := h.Subscriptions(shared); err == nil || err.Error() != shared+": use names nope, and "+shared+" defines no subscription of that name" {
		t.Errorf("a shared use of a subscription that is not defined gives %v", err)
	}

	// A file that is wrong is named with what is wrong in it.
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	write(shared, "size = \"huge\"\n")
	if _, err := h.Subscriptions(shared); err == nil || !strings.Contains(err.Error(), shared+`: the size, "huge", is not one of s, m, l, xl`) {
		t.Errorf("a shared file with a size that is none gives %v", err)
	}
	for want, content := range map[string]string{
		"names no vendor, and pi runs the models of several": "[[subscription]]\nname = \"a\"\nharness = \"pi\"\nmodels = { s = \"x\" }",
		"names no harness": "[[subscription]]\nname = \"a\"\nmodels = { s = \"x\" }",
		"has no model: it names none, and none are known for pi with the models of llama": "[[subscription]]\nname = \"a\"\nharness = \"pi\"\nvendor = \"llama\"",
		"which is not one of the sizes s, m, l, xl":                                       "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { huge = \"x\" }",
		"the subscription a is named twice":                                               "[[subscription]]\nname = \"a\"\nharness = \"claude\"\n[[subscription]]\nname = \"a\"\nharness = \"claude\"",
		"is not lower-case words":                                                         "[[subscription]]\nname = \"My Max\"\nharness = \"claude\"",
		"names a config directory, and \"conf\" is not an absolute":                       "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nconfig = \"conf\"",
		`the effort, "huge", is not one of low, medium, high, xhigh, max`:                 "effort = \"huge\"",
		`the size of a request, "huge", is not one of`:                                    "[request]\nsize = \"huge\"",
		`the effort of a request, "huge", is not one of`:                                  "[request]\neffort = \"huge\"",
		`"default" is not a setting`:                                                      "default = \"l\"",
		`"name" is not a setting`:                                                         "name = \"test\"",
		`"subscription.model" is not a setting`:                                           "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodel = \"x\"",
		"use names no subscription: name those drones run on, or leave use out":           "use = []",
		"use names a twice":                                                               "use = [\"a\", \"b\", \"a\"]",
		shared + ": toml: ":                                                               "[[subscription",
	} {
		write(shared, content)
		if _, err := h.Subscriptions(shared); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}

func TestTheNamerIsTheAPITheFirstFileNames(t *testing.T) {
	dir := t.TempDir()
	h, err := Create(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), SubscriptionsFile)
	own := filepath.Join(dir, CubeFile)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	namer := func() string {
		t.Helper()
		s, err := h.Subscriptions(shared)
		if err != nil {
			t.Fatal(err)
		}
		by, ok := s.NamerAPI()
		if !ok {
			return "none"
		}
		return by.Name + " " + by.URL + " " + by.Model + " " + by.Key
	}
	const apis = `
[[api]]
name = "haiku"
model = "claude-haiku-5-5"
key = "sk-one"

[[api]]
name = "local"
url = "http://localhost:11434/v1/messages"
model = "gemma"
`

	// Without a namer, a directive is named by its first words.
	if got := namer(); got != "none" {
		t.Errorf("without a file the namer is %s", got)
	}
	write(shared, apis)
	if got := namer(); got != "none" {
		t.Errorf("with APIs and no namer, the namer is %s", got)
	}

	// The shared file's namer holds where the cube's file names none, and
	// the cube's own holds where it names one, also none.
	write(shared, "namer = \"haiku\"\n"+apis)
	if got := namer(); got != "haiku  claude-haiku-5-5 sk-one" {
		t.Errorf("the shared file's namer is %s", got)
	}
	write(own, "size = \"m\"\n")
	if got := namer(); got != "haiku  claude-haiku-5-5 sk-one" {
		t.Errorf("under a cube's file that names none, the namer is %s", got)
	}
	write(own, "namer = \"local\"\n")
	if got := namer(); got != "local http://localhost:11434/v1/messages gemma " {
		t.Errorf("the cube's namer is %s", got)
	}
	write(own, "namer = \"\"\n")
	if got := namer(); got != "none" {
		t.Errorf("a cube that names no namer has %s", got)
	}

	// A cube names an API and defines none.
	for content, want := range map[string]string{
		"namer = \"nope\"\n": own + ": namer names nope, and " + shared + " defines no api of that name",
		"[[api]]\nname = \"mine\"\nmodel = \"x\"\nkey = \"sk-two\"\n": own + ": the block of the api mine belongs in " + shared +
			", and a cube names the one that names its directives with namer = \"mine\"",
	} {
		write(own, content)
		if _, err := h.Subscriptions(shared); err == nil || err.Error() != want {
			t.Errorf("with %q in the cube's file, got %v", content, err)
		}
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	for want, content := range map[string]string{
		shared + ": namer names nope, and " + shared + " defines no api of that name": "namer = \"nope\"\n" + apis,
		"the api a names no model":                "[[api]]\nname = \"a\"",
		"the api a is named twice":                "[[api]]\nname = \"a\"\nmodel = \"x\"\n[[api]]\nname = \"a\"\nmodel = \"y\"",
		`the api name "My Key" is not lower-case`: "[[api]]\nname = \"My Key\"\nmodel = \"x\"",
		`"api.token" is not a setting`:            "[[api]]\nname = \"a\"\nmodel = \"x\"\ntoken = \"t\"",
	} {
		write(shared, content)
		if _, err := h.Subscriptions(shared); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}

// names returns the names of subscriptions, joined by spaces.
func names(list []Subscription) string {
	var of []string
	for _, sub := range list {
		of = append(of, sub.Name)
	}
	return strings.Join(of, " ")
}

func TestACubeNamesTheReviewsOfAWorkflow(t *testing.T) {
	dir := t.TempDir()
	h, err := Create(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), SubscriptionsFile)
	own := filepath.Join(dir, CubeFile)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(shared, `
[[subscription]]
name = "claude2"
harness = "claude"

[[subscription]]
name = "claude"
harness = "claude"

[[subscription]]
name = "codex"
harness = "codex"
`)
	write(own, "use = [\"claude2\", \"claude\"]\n[reviews]\ntalk = [\"claude2?\", \"agy\"]\nauto = []\n")
	s, err := h.Subscriptions(shared)
	if err != nil || !slices.Equal(s.Reviews["talk"], []string{"claude2?", "agy"}) || s.Reviews["auto"] == nil {
		t.Fatalf("the cube's reviews are %v, %v", s.Reviews, err)
	}

	// A name is the subscription of that name where the cube uses it, else
	// the harness.
	for name, want := range map[string]Reviewer{
		"other":   {Other: true},
		"claude":  {Subscription: "claude", Harness: "claude"},
		"claude2": {Subscription: "claude2", Harness: "claude"},
		"agy":     {Harness: "agy"},
		"codex":   {Harness: "codex"},
	} {
		r, _ := ParseReview(name)
		if by, err := s.Reviewer(r); err != nil || by != want {
			t.Errorf("%s is %+v, %v", name, by, err)
		}
	}
	write(own, "use = [\"claude2\"]\n")
	if s, err = h.Subscriptions(shared); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Reviewer{"claude": {Harness: "claude"}, "claude2": {Subscription: "claude2", Harness: "claude"}} {
		r, _ := ParseReview(name)
		if by, err := s.Reviewer(r); err != nil || by != want {
			t.Errorf("with claude2 alone, %s is %+v, %v", name, by, err)
		}
	}
	write(shared, "[[subscription]]\nname = \"claude-enbw\"\nharness = \"claude\"\n\n[[subscription]]\nname = \"claude2\"\nharness = \"claude\"\n")
	write(own, "use = [\"claude2\"]\n")
	s, _ = h.Subscriptions(shared)
	for name, want := range map[string]string{
		"claude-enbw": "", "friend": "the review friend is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined",
	} {
		r, _ := ParseReview(name)
		by, err := s.Reviewer(r)
		if got := fmt.Sprint(err); want == "" && (err != nil || !by.Unused) || want != "" && got != want {
			t.Errorf("%s is %+v, %v", name, by, err)
		}
	}

	// What is wrong with the reviews in cube.toml is an error.
	for content, want := range map[string]string{
		"[reviews]\ntalk = [\"friend\"]\n":              "[reviews] talk: the review friend is by neither other, a harness, one of claude, codex, agy, pi, nor a subscription that is defined",
		"[reviews]\ntalk = [\"claude-enbw\"]\n":         "[reviews] talk: the review claude-enbw is by the subscription claude-enbw, which the cube does not use",
		"[reviews]\ntalk = [\"claude\", \"claude?\"]\n": `[reviews] talk: the review "claude" is named twice`,
		"[reviews]\ntalk = [\"claude:huge\"]\n":         `[reviews] talk: the review "claude:huge" names "huge", which is neither a size, one of s, m, l, xl, nor an effort, one of low, medium, high, xhigh, max`,
	} {
		write(own, "use = [\"claude2\"]\n"+content)
		if _, err := h.Subscriptions(shared); err == nil || err.Error() != own+": "+want {
			t.Errorf("%q: %v", content, err)
		}
	}
	// In a cube's file, a harness may not have the name of a subscription
	// that the cube does not use.
	write(shared, "[[subscription]]\nname = \"claude2\"\nharness = \"claude\"\n\n[[subscription]]\nname = \"claude\"\nharness = \"claude\"\n")
	write(own, "use = [\"claude2\"]\n[reviews]\ntalk = [\"claude\"]\n")
	if _, err := h.Subscriptions(shared); err == nil || err.Error() != own+": [reviews] talk: the review claude names the subscription claude, which the cube does not use, as well as the harness of that name: name the subscription in use, or give it another name" {
		t.Errorf("a review by a harness with the name of an unused subscription: %v", err)
	}
	// Only a cube's file names reviews.
	write(shared, "[reviews]\ntalk = [\"claude\"]\n")
	if _, err := h.Subscriptions(shared); err == nil || err.Error() != shared+": [reviews] belongs in a cube's cube.toml: the reviews of a workflow for every cube are in its file" {
		t.Errorf("reviews in the shared file: %v", err)
	}
}
