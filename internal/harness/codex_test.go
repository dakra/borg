package harness

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCodexArgv(t *testing.T) {
	c := Codex{}
	if c.NewSessionID() != "" || !c.CanClone() {
		t.Errorf("codex: session id %q, clones %v", c.NewSessionID(), c.CanClone())
	}
	argv := c.Argv(Start{Model: "gpt-6-luna", Name: "drone-7", Dir: "/work/tree", Trust: []string{"/work/tree", "/work/a \"b\"\\c\x07é"}, Prompt: "go"})
	want := []string{
		"codex", "-m", "gpt-6-luna",
		"--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust",
		"-c", `projects={"/work/tree"={trust_level="trusted"},"/work/a \"b\"\\c\u0007é"={trust_level="trusted"}}`,
		"-c", `hooks.PostCompact=[{hooks=[{type="command",command="borg hook codex compact"}]}]`,
		"-c", `hooks.PreToolUse=[{hooks=[{type="command",command="borg hook codex tool"}]}]`,
		"-c", `hooks.SessionStart=[{hooks=[{type="command",command="borg hook codex start"}]}]`,
		"-c", `hooks.Stop=[{hooks=[{type="command",command="borg hook codex stop"}]}]`,
		"-c", `hooks.UserPromptSubmit=[{hooks=[{type="command",command="borg hook codex prompt"}]}]`,
		"go",
	}
	if !slices.Equal(argv, want) {
		t.Errorf("argv = %q\nwant   %q", argv, want)
	}

	// A clone forks the session it starts from.
	clone := c.Argv(Start{Prompt: "go", CloneOf: "old-session"})
	if !slices.Equal(clone[:2], []string{"codex", "fork"}) || !slices.Equal(clone[len(clone)-2:], []string{"old-session", "go"}) ||
		slices.Contains(clone, "-m") || strings.Contains(strings.Join(clone, " "), "projects=") {
		t.Errorf("a clone's argv = %q", clone)
	}
}

func TestCodexHooks(t *testing.T) {
	c := Codex{}
	h := c.ParseHook(EventTool, []byte(`{"session_id":"s1","transcript_path":"/t.jsonl","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push"}}`))
	if !reflect.DeepEqual(h, Hook{Event: EventTool, Tool: "Bash", Command: "git push", SessionID: "s1", Transcript: "/t.jsonl"}) {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := c.ParseHook(EventStart, []byte(`{"session_id":"s1","source":"startup"}`)); h.Source != "startup" || h.SessionID != "s1" {
		t.Errorf("ParseHook = %+v", h)
	}
	if out := c.Reply(EventStop, Answer{Continue: "mail"}); out != `{"decision":"block","reason":"mail"}` {
		t.Errorf("Reply = %s", out)
	}
	// The hook after a compact takes no text.
	h = c.ParseHook(EventCompact, []byte(`{"session_id":"s1","hook_event_name":"PostCompact","trigger":"auto"}`))
	if h.Event != EventCompact || h.SessionID != "s1" || c.Reply(EventCompact, Answer{Add: "text"}) != "" {
		t.Errorf("after a compact: %+v, %q", h, c.Reply(EventCompact, Answer{Add: "text"}))
	}
}
