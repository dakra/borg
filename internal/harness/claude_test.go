package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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
	for hook, event := range map[string]string{"SessionStart": "start", "UserPromptSubmit": "prompt", "Stop": "stop", "StopFailure": "failed"} {
		groups := settings.Hooks[hook]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Command != "borg hook claude "+event {
			t.Errorf("hook %s = %+v", hook, groups)
		}
	}

	if slices.Contains(c.Argv(Start{SessionID: sid, Name: "d", Prompt: "go"}), "--model") {
		t.Error("--model is passed without a model")
	}

	// Connectors are on only where they are asked for.
	if !slices.Contains(argv, "--no-chrome") {
		t.Errorf("argv lacks --no-chrome: %q", argv)
	}
	with := c.Argv(Start{SessionID: sid, Name: "d", Prompt: "go", Connectors: true})
	if slices.Contains(with, "--strict-mcp-config") || slices.Contains(with, "--no-chrome") || !slices.Contains(with, "--dangerously-skip-permissions") {
		t.Errorf("with connectors, argv = %q", with)
	}
}

func TestClaudeHooks(t *testing.T) {
	c := Claude{}
	h := c.ParseHook(EventPrompt, []byte(`{"session_id":"s1","transcript_path":"/t.jsonl","prompt":"hello","source":"compact"}`))
	if !reflect.DeepEqual(h, Hook{Event: EventPrompt, Source: "compact", Prompt: "hello", SessionID: "s1", Transcript: "/t.jsonl"}) {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := c.ParseHook(EventStop, []byte("not json")); !reflect.DeepEqual(h, Hook{Event: EventStop}) {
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

// The entries Claude Code 2.1.340 writes in place of the model's answer
// when the account ran out of quota, without the fields borg does not read.
const (
	claudeModelSpent = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your Fable limit · resets 9am (Europe/Berlin). /model to switch models."}]},"apiError":"usage_limit_reached","apiErrorParams":{"rate_limit_info":{"status":"rejected","resetsAt":1796889600,"rateLimitType":"seven_day_overage_included"}},"quotaLimits":{"status":"rejected","resetsAt":1796889600,"unifiedRateLimitFallbackAvailable":true,"rateLimitType":"seven_day_overage_included"},"error":"rate_limit","isApiErrorMessage":true}`
	claudeAllSpent   = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit · resets 9pm (Europe/Berlin)"}]},"apiError":"usage_limit_reached","apiErrorParams":{"rate_limit_info":{"status":"rejected","resetsAt":1796846400,"rateLimitType":"five_hour"}},"quotaLimits":{"status":"rejected","resetsAt":1796846400,"unifiedRateLimitFallbackAvailable":false,"rateLimitType":"five_hour"},"error":"rate_limit","isApiErrorMessage":true}`
	claudeAnswer     = `{"type":"assistant","message":{"model":"claude-fable-5-2","role":"assistant","content":[{"type":"text","text":"Done."}]}}`
	claudeSystem     = `{"type":"system","subtype":"turn_duration","durationMs":1200}`
	claudePrompt     = `{"type":"user","message":{"role":"user","content":"Go on."}}`
	claudeOverloaded = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"API Error: overloaded"}]},"apiError":"overloaded","error":"server_error","isApiErrorMessage":true}`
)

func TestClaudeSaysWhenTheQuotaRanOut(t *testing.T) {
	c := Claude{}
	dir := t.TempDir()
	transcript := func(name string, lines ...string) string {
		path := filepath.Join(dir, name+".jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	failed := func(path string) Hook {
		return c.ParseHook(EventFailed, []byte(`{"session_id":"s1","transcript_path":"`+path+`","hook_event_name":"StopFailure","error":"rate_limit"}`))
	}

	// What ran out is the last answer of the model.
	for name, want := range map[string]Spent{
		"model": {Until: time.Unix(1796889600, 0), OneModel: true},
		"all":   {Until: time.Unix(1796846400, 0)},
	} {
		lines := map[string]string{"model": claudeModelSpent, "all": claudeAllSpent}
		path := transcript(name, claudeAnswer, lines[name], claudeSystem)
		if got, out := OutOfQuota(c, failed(path)); !out || got != want {
			t.Errorf("with the %s spent, OutOfQuota = %+v, %v", name, got, out)
		}
	}
	for name, lines := range map[string][]string{
		"an answer after the limit":  {claudeModelSpent, claudeAnswer},
		"another error":              {claudeAnswer, claudeOverloaded},
		"the limit of a turn before": {claudeModelSpent, claudeSystem, claudePrompt},
		"no answer":                  {claudeSystem},
		"a line that is cut":         {claudeModelSpent[:200]},
	} {
		if got, out := OutOfQuota(c, failed(transcript("other", lines...))); out {
			t.Errorf("with %s, OutOfQuota = %+v", name, got)
		}
	}
	// Only a failed turn ran out, of a transcript that is there.
	path := transcript("model", claudeModelSpent)
	if _, out := OutOfQuota(c, Hook{Event: EventStop, Transcript: path}); out {
		t.Error("a turn that ended well ran out of quota")
	}
	if _, out := OutOfQuota(c, Hook{Event: EventFailed, Transcript: filepath.Join(dir, "none.jsonl")}); out {
		t.Error("a transcript that is not there ran out of quota")
	}
	// A long transcript is read from its end.
	long := strings.Repeat(claudeAnswer+"\n", 2*claudeTail/len(claudeAnswer))
	if got, out := OutOfQuota(c, failed(transcript("long", long+claudeAllSpent))); !out || !got.Until.Equal(time.Unix(1796846400, 0)) {
		t.Errorf("at the end of a long transcript, OutOfQuota = %+v, %v", got, out)
	}
	// Only Claude Code's transcript is read, also by the adapters that
	// speak its hooks.
	for _, a := range []Adapter{Codex{}, Fake{}, Pi{}} {
		if _, out := OutOfQuota(a, Hook{Event: EventFailed, Transcript: path}); out {
			t.Errorf("%T ran out of quota", a)
		}
	}
}

func TestClaudeToolHook(t *testing.T) {
	c := Claude{}
	argv := c.Argv(Start{SessionID: "s", Name: "d", Prompt: "go"})
	var settings struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Command string }
		}
	}
	if err := json.Unmarshal([]byte(argv[slices.Index(argv, "--settings")+1]), &settings); err != nil {
		t.Fatal(err)
	}
	if groups := settings.Hooks["PreToolUse"]; len(groups) != 1 || groups[0].Matcher != "Bash|WebFetch|WebSearch|mcp__.*|Edit|MultiEdit|Write|NotebookEdit" || groups[0].Hooks[0].Command != "borg hook claude tool" {
		t.Errorf("the tool hook = %+v", groups)
	}
	if groups := settings.Hooks["Stop"]; groups[0].Matcher != "" {
		t.Errorf("the stop hook has the matcher %q", groups[0].Matcher)
	}

	for input, want := range map[string]Hook{
		`{"session_id":"s1","tool_name":"Bash","tool_input":{"command":"git push","description":"Push"}}`: {Event: EventTool, Tool: "Bash", Command: "git push", SessionID: "s1"},
		`{"tool_name":"WebFetch","tool_input":{"url":"https://example.com/a","prompt":"read"}}`:           {Event: EventTool, Tool: "WebFetch", Target: "https://example.com/a"},
		`{"tool_name":"WebSearch","tool_input":{"query":"borg cube"}}`:                                    {Event: EventTool, Tool: "WebSearch", Target: "borg cube"},
		// Only the shell's command is a command line.
		`{"tool_name":"mcp__x__run","tool_input":{"command":"gh pr create"}}`: {Event: EventTool, Tool: "mcp__x__run"},
	} {
		if h := c.ParseHook(EventTool, []byte(input)); !reflect.DeepEqual(h, want) {
			t.Errorf("ParseHook(%s) = %+v", input, h)
		}
	}

	var deny struct {
		HookSpecificOutput struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
	}
	if err := json.Unmarshal([]byte(c.Reply(EventTool, Answer{Deny: "no"})), &deny); err != nil {
		t.Fatal(err)
	}
	if o := deny.HookSpecificOutput; o.HookEventName != "PreToolUse" || o.PermissionDecision != "deny" || o.PermissionDecisionReason != "no" {
		t.Errorf("the refusal = %+v", o)
	}
	if out := c.Reply(EventTool, Answer{}); out != "" {
		t.Errorf("a tool call that goes ahead printed %q", out)
	}
}

func TestClaudeSaysWhatItSubmitsAndWaitsForByItself(t *testing.T) {
	c := Claude{}
	notice := "<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"
	in, _ := json.Marshal(map[string]string{"prompt": notice})
	if h := c.ParseHook(EventPrompt, in); !h.Automatic || h.Prompt != notice {
		t.Errorf("a notice of background work is %+v", h)
	}
	if h := c.ParseHook(EventPrompt, []byte(`{"prompt":"What does <task-notification> mean?"}`)); h.Automatic {
		t.Errorf("a typed prompt is %+v", h)
	}

	h := c.ParseHook(EventStop, []byte(`{
	  "background_tasks": [{"id": "1", "type": "subagent", "status": "running", "agent_type": "general-purpose"}],
	  "session_crons": [
	    {"id": "c1", "schedule": "0 9 * * *", "recurring": true, "prompt": " check the build "},
	    {"id": "c2", "schedule": "5 10 9 12 *", "recurring": false, "prompt": "Look at every open pull request… [+1234 chars]"},
	    {"id": "c3", "schedule": "5 11 9 12 *", "recurring": false, "prompt": "   … [+1234 chars]"}]}`))
	if !reflect.DeepEqual(h.Scheduled, []Scheduled{{Prompt: "check the build"}, {Prompt: "Look at every open pull request", Cut: true}}) {
		t.Errorf("the scheduled prompts are %+v", h.Scheduled)
	}
	if !slices.Equal(h.Background, []string{"1"}) {
		t.Errorf("the work in the background is %q", h.Background)
	}
	for prompt, want := range map[string]bool{
		"check the build":     true,
		"check the build now": false,
		"Look at every open pull request, and say which can be merged.": true,
		"Look at the build": false,
	} {
		if got := slices.ContainsFunc(h.Scheduled, func(s Scheduled) bool { return s.Submits(prompt) }); got != want {
			t.Errorf("%q is scheduled: %v", prompt, got)
		}
	}
}

func TestAToolThatEditsFilesIsSaidToEdit(t *testing.T) {
	for _, tc := range []struct {
		adapter Adapter
		tool    string
		edits   bool
	}{
		{Claude{}, "Edit", true}, {Claude{}, "MultiEdit", true}, {Claude{}, "Write", true}, {Claude{}, "NotebookEdit", true},
		{Claude{}, "TodoWrite", false}, {Claude{}, "Bash", false}, {Claude{}, "Read", false},
		{Pi{}, "edit", true}, {Pi{}, "write", true}, {Pi{}, "bash", false}, {Pi{}, "read", false},
	} {
		h := tc.adapter.ParseHook(EventTool, []byte(`{"tool_name":"`+tc.tool+`","tool_input":{"file_path":"/w/a.go","path":"/w/a.go"}}`))
		if h.Edits != tc.edits {
			t.Errorf("%T says of %s that it edits: %v", tc.adapter, tc.tool, h.Edits)
		}
	}
	if h := (Claude{}).ParseHook(EventPrompt, []byte(`{"tool_name":"Edit"}`)); h.Edits {
		t.Error("a prompt is said to edit")
	}

	// It says which file, where it knows.
	for adapter, in := range map[Adapter]string{
		Claude{}: `{"tool_name":"Edit","tool_input":{"file_path":"/w/a.go"}}`,
		Pi{}:     `{"tool_name":"write","tool_input":{"path":"/w/a.go"}}`,
	} {
		if h := adapter.ParseHook(EventTool, []byte(in)); h.Path != "/w/a.go" {
			t.Errorf("%T says the file is %q", adapter, h.Path)
		}
	}
	if h := (Claude{}).ParseHook(EventTool, []byte(`{"tool_name":"NotebookEdit","tool_input":{"notebook_path":"/w/a.ipynb"}}`)); h.Path != "/w/a.ipynb" {
		t.Errorf("a notebook's file is %q", h.Path)
	}
	if h := (Claude{}).ParseHook(EventTool, []byte(`{"tool_name":"Read","tool_input":{"file_path":"/w/a.go"}}`)); h.Path != "" {
		t.Errorf("a tool that reads names the file %q", h.Path)
	}
}
