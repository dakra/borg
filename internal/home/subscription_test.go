package home

import (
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
	if s, err := h.Subscriptions(); err != nil || s.Any() {
		t.Fatalf("a cube without the file has %+v, %v", s, err)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "subscriptions.toml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	write(`
[[subscription]]
name = "max"
harness = "claude"
config = "~/.claude-work"
models = { low = "haiku", high = "opus" }

[[subscription]]
name = "copilot"
harness = "pi"
vendor = "openai"
models = { medium = "github-copilot/gpt-6" }
`)
	s, err := h.Subscriptions()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Any() || !slices.Equal(s.Levels, []string{"low", "medium", "high"}) || s.Default != "medium" {
		t.Errorf("the levels are %q, with the default %q", s.Levels, s.Default)
	}
	max, ok := s.Find("max")
	if !ok || max.Vendor != "anthropic" || max.Config != filepath.Join(userHome, ".claude-work") || max.Models["high"] != "opus" {
		t.Errorf("max is %+v", max)
	}
	if copilot := s.List[1]; copilot.Name != "copilot" || copilot.Vendor != "openai" || copilot.Config != "" {
		t.Errorf("copilot is %+v", copilot)
	}
	if rank, ok := s.Rank("high"); rank != 2 || !ok {
		t.Errorf("high has the rank %d, %v", rank, ok)
	}
	if _, ok := s.Rank("huge"); ok {
		t.Error("huge is a level")
	}
	if _, ok := s.Find("none"); ok {
		t.Error("a subscription that is not listed was found")
	}

	write(`
levels = ["small", "large"]
default = "small"
[[subscription]]
name = "one"
harness = "codex"
models = { large = "gpt-6-luna" }
`)
	if s, err := h.Subscriptions(); err != nil || s.Default != "small" || s.List[0].Vendor != "openai" {
		t.Errorf("levels of its own: %+v, %v", s, err)
	}
	// Without a default, the middle level is it: of two, the weaker.
	for levels, want := range map[string]string{`"a"`: "a", `"a", "b"`: "a", `"a", "b", "c"`: "b", `"a", "b", "c", "d"`: "b"} {
		write("levels = [" + levels + "]\n[[subscription]]\nname = \"one\"\nharness = \"codex\"\nmodels = { a = \"x\" }\n")
		if s, err := h.Subscriptions(); err != nil || s.Default != want {
			t.Errorf("of the levels %s the default is %q, %v", levels, s.Default, err)
		}
	}

	for want, content := range map[string]string{
		"names no vendor":            "[[subscription]]\nname = \"a\"\nharness = \"pi\"\nmodels = { low = \"x\" }",
		"names no harness":           "[[subscription]]\nname = \"a\"\nmodels = { low = \"x\" }",
		"names no models":            "[[subscription]]\nname = \"a\"\nharness = \"claude\"",
		"not one of the levels":      "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { huge = \"x\" }",
		"names no model for":         "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { low = \"\" }",
		"is named twice":             "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { low = \"x\" }\n[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { low = \"x\" }",
		"is not lower-case words":    "[[subscription]]\nname = \"My Max\"\nharness = \"claude\"\nmodels = { low = \"x\" }",
		"is not an absolute path":    "[[subscription]]\nname = \"a\"\nharness = \"claude\"\nconfig = \"conf\"\nmodels = { low = \"x\" }",
		"default level \"huge\"":     "default = \"huge\"\n[[subscription]]\nname = \"a\"\nharness = \"claude\"\nmodels = { low = \"x\" }",
		"the level low is named":     "levels = [\"low\", \"low\"]",
		"is not a lower-case word":   "levels = [\"Very High\"]",
		"subscriptions.toml: toml: ": "[[subscription",
	} {
		write(content)
		if _, err := h.Subscriptions(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}
