package harness

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"
)

func TestClaudeArgv(t *testing.T) {
	c := Claude{}
	sid := c.NewSessionID()
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(sid) {
		t.Fatalf("session id %q is not a version 4 UUID", sid)
	}
	argv := c.Argv(Start{Model: "haiku", SessionID: sid, Name: "drone-7", Prompt: "go"})
	if argv[0] != "claude" || argv[len(argv)-1] != "go" {
		t.Fatalf("argv = %q", argv)
	}
	value := func(flag string) string {
		i := slices.Index(argv, flag)
		if i < 0 {
			t.Fatalf("argv lacks %s: %q", flag, argv)
		}
		return argv[i+1]
	}
	if value("--model") != "haiku" || value("--session-id") != sid || value("--name") != "drone-7" {
		t.Errorf("argv = %q", argv)
	}
	for _, flag := range []string{"--dangerously-skip-permissions", "--strict-mcp-config"} {
		if !slices.Contains(argv, flag) {
			t.Errorf("argv lacks %s", flag)
		}
	}

	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal([]byte(value("--settings")), &settings); err != nil {
		t.Fatal(err)
	}
	for hook, event := range map[string]string{"SessionStart": "start", "UserPromptSubmit": "prompt", "Stop": "stop"} {
		groups := settings.Hooks[hook]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Command != "borg hook claude "+event {
			t.Errorf("hook %s = %+v", hook, groups)
		}
	}

	if slices.Contains(c.Argv(Start{SessionID: sid, Name: "d", Prompt: "go"}), "--model") {
		t.Error("--model is passed without a model")
	}
}

func TestClaudeHooks(t *testing.T) {
	c := Claude{}
	h := c.ParseHook(EventPrompt, []byte(`{"session_id":"s1","transcript_path":"/t.jsonl","prompt":"hello","source":"compact"}`))
	if h != (Hook{Event: EventPrompt, Source: "compact", Prompt: "hello", SessionID: "s1", Transcript: "/t.jsonl"}) {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := c.ParseHook(EventStop, []byte("not json")); h != (Hook{Event: EventStop}) {
		t.Errorf("ParseHook of garbage = %+v", h)
	}

	context := func(out string) (hook, text string) {
		var v struct {
			HookSpecificOutput struct{ HookEventName, AdditionalContext string }
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
		return v.HookSpecificOutput.HookEventName, v.HookSpecificOutput.AdditionalContext
	}
	if hook, text := context(c.Reply(EventStart, Answer{Add: "a"})); hook != "SessionStart" || text != "a" {
		t.Errorf("start reply = %s, %s", hook, text)
	}
	if hook, text := context(c.Reply(EventPrompt, Answer{Add: "b"})); hook != "UserPromptSubmit" || text != "b" {
		t.Errorf("prompt reply = %s, %s", hook, text)
	}
	var stop struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(c.Reply(EventStop, Answer{Continue: "more"})), &stop); err != nil || stop.Decision != "block" || stop.Reason != "more" {
		t.Errorf("stop reply = %+v, %v", stop, err)
	}
	for _, event := range []string{EventStart, EventPrompt, EventStop} {
		if out := c.Reply(event, Answer{}); out != "" {
			t.Errorf("empty answer to %s printed %q", event, out)
		}
	}
}
