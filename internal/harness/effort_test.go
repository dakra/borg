package harness

import (
	"slices"
	"testing"
)

func TestTheEffortIsNamedOnTheStartLine(t *testing.T) {
	after := func(argv []string, flag string) string {
		if i := slices.Index(argv, flag); i >= 0 {
			return argv[i+1]
		}
		return ""
	}
	start := Start{Model: "m", Effort: "xhigh", SessionID: "s", Name: "d", Prompt: "go"}
	if argv := (Claude{}).Argv(start); after(argv, "--effort") != "xhigh" {
		t.Errorf("claude starts as %q", argv)
	}
	if argv := (Codex{}).Argv(start); !slices.Equal(argv[1:5], []string{"-m", "m", "-c", `model_reasoning_effort="xhigh"`}) {
		t.Errorf("codex starts as %q", argv)
	}
	if argv := (Pi{Root: "/pi"}).Argv(start); after(argv, "--thinking") != "xhigh" {
		t.Errorf("pi starts as %q", argv)
	}
	if argv := (Agy{Root: "/agy"}).Argv(start); after(argv, "--effort") != "xhigh" {
		t.Errorf("agy starts as %q", argv)
	}

	// agy refuses an effort its model lacks, so a body on it runs at the
	// highest the model has. The other harnesses take what is asked for.
	for _, c := range []struct{ model, effort, want string }{
		{"gemini-4-carbon", "max", "high"},
		{"gemini-4-carbon", "xhigh", "high"},
		{"gemini-4-carbon", "medium", "medium"},
		{"gemini-4-neon", "max", "xhigh"},
		{"gemini-4-neon", "xhigh", "xhigh"},
		{"gemini-4-hydrogen", "max", "xhigh"},
		{"gemini-4-hydrogen", "low", "low"},
		{"another", "max", "max"},
	} {
		if got := EffortOn(Agy{Root: "/agy"}, c.model, c.effort); got != c.want {
			t.Errorf("agy runs %s at %s when asked for %s", c.model, got, c.effort)
		}
	}
	if got := EffortOn(Agy{}, "gemini-4-carbon", ""); got != "" {
		t.Errorf("without an effort agy is asked for %q", got)
	}
	for _, other := range []Adapter{Claude{}, Codex{}, Pi{}} {
		if got := EffortOn(other, "gemini-4-carbon", "max"); got != "max" {
			t.Errorf("%T runs at %s when asked for max", other, got)
		}
	}

	// Without an effort the harness keeps its own.
	start.Effort = ""
	for name, argv := range map[string][]string{
		"claude": (Claude{}).Argv(start), "codex": (Codex{}).Argv(start), "pi": (Pi{Root: "/pi"}).Argv(start), "agy": (Agy{Root: "/agy"}).Argv(start),
	} {
		if slices.Contains(argv, "--effort") || slices.Contains(argv, "--thinking") || slices.Contains(argv, `model_reasoning_effort=""`) {
			t.Errorf("without an effort %s starts as %q", name, argv)
		}
	}
	if !slices.Equal(Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Errorf("the efforts are %q", Efforts)
	}
}
