package harness

import "encoding/json"

// Claude is the adapter for Claude Code.
type Claude struct{}

func (Claude) Prepare() error       { return nil }
func (Claude) NewSessionID() string { return uuid() }
func (Claude) CanClone() bool       { return true }

// claudeHooks maps Claude Code's hook names to borg's events.
var claudeHooks = map[string]string{
	"SessionStart":     EventStart,
	"UserPromptSubmit": EventPrompt,
	"Stop":             EventStop,
}

func (Claude) Argv(s Start) []string {
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Hooks []command `json:"hooks"`
	}
	hooks := map[string][]group{}
	for name, event := range claudeHooks {
		hooks[name] = []group{{Hooks: []command{{Type: "command", Command: "borg hook claude " + event}}}}
	}
	settings, _ := json.Marshal(map[string]any{"hooks": hooks})

	argv := []string{"claude"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	argv = append(argv,
		"--dangerously-skip-permissions",
		"--strict-mcp-config", "--no-chrome",
		"--settings", string(settings))
	if s.CloneOf != "" {
		argv = append(argv, "--resume", s.CloneOf, "--fork-session")
	}
	return append(argv,
		"--session-id", s.SessionID,
		"--name", s.Name,
		s.Prompt)
}

func (Claude) ParseHook(event string, stdin []byte) Hook {
	var in struct {
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		Source     string `json:"source"`
		Prompt     string `json:"prompt"`
	}
	_ = json.Unmarshal(stdin, &in) // a hook without usable input is still an event
	return Hook{
		Event:      event,
		Source:     in.Source,
		Prompt:     in.Prompt,
		SessionID:  in.SessionID,
		Transcript: in.Transcript,
	}
}

func (Claude) Reply(event string, a Answer) string {
	var out any
	switch {
	case event == EventStart && a.Add != "":
		out = claudeContext("SessionStart", a.Add)
	case event == EventPrompt && a.Add != "":
		out = claudeContext("UserPromptSubmit", a.Add)
	case event == EventStop && a.Continue != "":
		out = map[string]string{"decision": "block", "reason": a.Continue}
	default:
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func claudeContext(hook, text string) any {
	return map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":     hook,
		"additionalContext": text,
	}}
}
