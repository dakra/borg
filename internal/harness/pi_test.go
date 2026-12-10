package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPiArgvAndExtension(t *testing.T) {
	p := Pi{Root: filepath.Join(t.TempDir(), "pi")}
	extension := filepath.Join(p.Root, "borg.ts")
	sid := p.NewSessionID()
	if sid == "" || !p.CanClone() {
		t.Errorf("pi: session id %q, clones %v", sid, p.CanClone())
	}
	argv := p.Argv(Start{Model: "github-copilot/claude-haiku-5.5", SessionID: sid, Name: "alpha-2", Prompt: "go"})
	want := []string{"pi", "--model", "github-copilot/claude-haiku-5.5", "--no-mcp", "--no-approve", "--extension", extension, "--session-id", sid, "--name", "alpha-2", "go"}
	if !slices.Equal(argv, want) {
		t.Errorf("argv = %q\nwant   %q", argv, want)
	}
	with := p.Argv(Start{SessionID: sid, Name: "d", Prompt: "go", Connectors: true, CloneOf: "old"})
	if slices.Contains(with, "--no-mcp") || slices.Contains(with, "--model") || with[slices.Index(with, "--fork")+1] != "old" {
		t.Errorf("a clone with connectors starts as %q", with)
	}

	// The extension is written once, and written again when it differs.
	if err := p.Prepare(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(extension)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`["hook", "pi", event]`, `"session_start"`, `"session_compact"`, `"before_agent_start"`, `"tool_call"`, `"agent_before_settle"`} {
		if !strings.Contains(string(content), want) {
			t.Errorf("the extension lacks %s", want)
		}
	}
	// Each handler reads the key that Reply writes for its event.
	handlers := strings.Split(string(content), "pi.on(")
	for _, event := range []string{EventStart, EventPrompt, EventStop, EventTool} {
		var reply map[string]string
		if err := json.Unmarshal([]byte(p.Reply(event, Answer{Add: "x", Continue: "x", Deny: "x"})), &reply); err != nil || len(reply) != 1 {
			t.Fatalf("the reply to %s is %v, %v", event, reply, err)
		}
		for key := range reply {
			found := false
			for _, handler := range handlers {
				if strings.Contains(handler, `borg("`+event+`"`) {
					found = true
					if !strings.Contains(handler, "if (a."+key+")") {
						t.Errorf("the handler of %s does not read %q:\n%s", event, key, handler)
					}
				}
			}
			if !found {
				t.Errorf("no handler passes %s on", event)
			}
		}
	}
	before, _ := os.Stat(extension)
	if err := p.Prepare(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(extension); !after.ModTime().Equal(before.ModTime()) {
		t.Error("an extension that was up to date was written again")
	}
	if err := os.WriteFile(extension, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Prepare(); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(extension); string(again) != string(content) {
		t.Error("an old extension was left as it was")
	}
}

func TestPiHooks(t *testing.T) {
	p := Pi{}
	h := p.ParseHook(EventTool, []byte(`{"session_file":"/s/x.jsonl","tool_name":"bash","tool_input":{"command":"git push","timeout":60}}`))
	if !reflect.DeepEqual(h, Hook{Event: EventTool, Tool: "bash", Command: "git push", Transcript: "/s/x.jsonl"}) {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := p.ParseHook(EventTool, []byte(`{"tool_name":"fetch","tool_input":{"url":"https://example.com"}}`)); h.Command != "" || h.Target != "https://example.com" {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := p.ParseHook(EventStart, []byte(`{"session_file":"/s/x.jsonl","source":"compact"}`)); h.Event != EventStart || h.Source != "compact" {
		t.Errorf("ParseHook = %+v", h)
	}
	if h := p.ParseHook(EventPrompt, []byte(`{"type":"user","prompt":"hello"}`)); h.Event != EventPrompt || h.Prompt != "hello" {
		t.Errorf("ParseHook = %+v", h)
	}
	// A message borg added itself starts a turn as well, and is no prompt.
	if h := p.ParseHook(EventPrompt, []byte(`{"type":"borg","prompt":"mail"}`)); h.Event != "" {
		t.Errorf("a message that is no prompt parsed as %+v", h)
	}
	if h := p.ParseHook(EventStop, []byte(`not json`)); h.Event != EventStop {
		t.Errorf("ParseHook = %+v", h)
	}

	for _, c := range []struct {
		event string
		a     Answer
		want  string
	}{
		{EventStart, Answer{Add: "hi"}, `{"add":"hi"}`},
		{EventPrompt, Answer{Add: "mail"}, `{"add":"mail"}`},
		{EventStop, Answer{Continue: "more"}, `{"continue":"more"}`},
		{EventTool, Answer{Deny: "no"}, `{"deny":"no"}`},
		{EventTool, Answer{}, ""},
		{EventStop, Answer{}, ""},
	} {
		if got := p.Reply(c.event, c.a); got != c.want {
			t.Errorf("Reply(%s, %+v) = %q, want %q", c.event, c.a, got, c.want)
		}
	}
}
