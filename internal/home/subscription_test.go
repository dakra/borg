package home

import (
	"os"
	"path/filepath"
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
	own := filepath.Join(dir, SubscriptionsFile)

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
	write(own, `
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
	if s.Size != "l" || s.Harness() != "claude" {
		t.Errorf("with a list of its own a drone runs at %+v", s)
	}

	// What the cube's file leaves open, the shared one says: each setting
	// by itself, and the list as a whole.
	write(shared, `
size = "xl"
effort = "xhigh"
[request]
effort = "medium"
[[subscription]]
name = "plus"
harness = "codex"
`)
	if s, err = h.Subscriptions(shared); err != nil {
		t.Fatal(err)
	}
	if s.Size != "xl" || s.Effort != "xhigh" || s.Request != (At{Size: "l", Effort: "medium"}) || len(s.List) != 3 || s.List[0].Name != "work" {
		t.Errorf("with a shared file a drone runs at %+v", s)
	}
	write(own, "effort = \"low\"\n[request]\nsize = \"s\"\n")
	if s, err = h.Subscriptions(shared); err != nil {
		t.Fatal(err)
	}
	if s.Size != "xl" || s.Effort != "low" || s.Request != (At{Size: "s", Effort: "medium"}) {
		t.Errorf("the cube's file over the shared one gives %+v", s)
	}
	// One file by itself is read as it is written.
	if s, err := ReadSubscriptionsFile(own); err != nil || s.Size != "" || s.Effort != "low" || s.Request != (At{Size: "s"}) || len(s.List) != 0 {
		t.Errorf("the cube's file by itself is %+v, %v", s, err)
	}
	if s, err := ReadSubscriptionsFile(shared); err != nil || len(s.List) != 1 || s.List[0].Models["l"] != "gpt-6.2-sol" {
		t.Errorf("the shared file by itself is %+v, %v", s, err)
	}
	if s, err := ReadSubscriptionsFile(filepath.Join(dir, "none.toml")); err != nil || s.Size != "" || len(s.List) != 0 {
		t.Errorf("a file that is not there is %+v, %v", s, err)
	}
	if len(s.List) != 1 || s.List[0].Name != "plus" || s.List[0].Vendor != "openai" || s.List[0].Models["l"] != "gpt-6.2-sol" || s.Harness() != "codex" {
		t.Errorf("the shared list is %+v", s.List)
	}
	if s, err := h.Subscriptions(""); err != nil || s.Size != "l" || s.Effort != "low" || s.List[0].Name != "claude" {
		t.Errorf("without a shared file: %+v, %v", s, err)
	}

	// A file that is wrong is named with what is wrong in it.
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	write(shared, "size = \"huge\"\n")
	if _, err := h.Subscriptions(shared); err == nil || !strings.Contains(err.Error(), shared+`: the size, "huge", is not one of s, m, l, xl`) {
		t.Errorf("a shared file with a size that is none gives %v", err)
	}
	write(shared, "")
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
		`"subscription.model" is not a setting`:                                           "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodel = \"x\"",
		own + ": toml: ":                                                                  "[[subscription",
	} {
		write(own, content)
		if _, err := h.Subscriptions(shared); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}
