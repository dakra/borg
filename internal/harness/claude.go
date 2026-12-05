package harness

import "encoding/json"

// Claude is the adapter for Claude Code.
type Claude struct{}

func (Claude) Prepare() error       { return nil }
func (Claude) NewSessionID() string { return uuid() }
func (Claude) CanClone() bool       { return true }
func (Claude) ConfigEnv() string    { return "CLAUDE_CONFIG_DIR" }

func (Claude) SignedIn(string) []string { return []string{"claude", "auth", "status"} }

// claudeHooks maps Claude Code's hook names to borg's events.
var claudeHooks = map[string]string{
	"SessionStart":     EventStart,
	"UserPromptSubmit": EventPrompt,
	"Stop":             EventStop,
	"PreToolUse":       EventTool,
}

// claudeTools matches the tools the tool hook runs for: the shell, and
// those that read content from outside the machine.
const claudeTools = "Bash|WebFetch|WebSearch|mcp__.*"

func (Claude) Argv(s Start) []string {
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Matcher string    `json:"matcher,omitempty"`
		Hooks   []command `json:"hooks"`
	}
	hooks := map[string][]group{}
	for name, event := range claudeHooks {
		g := group{Hooks: []command{{Type: "command", Command: "borg hook claude " + event}}}
		if event == EventTool {
			g.Matcher = claudeTools
		}
		hooks[name] = []group{g}
	}
	settings, _ := json.Marshal(map[string]any{"hooks": hooks})

	argv := []string{"claude"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.Effort != "" {
		argv = append(argv, "--effort", s.Effort)
	}
	argv = append(argv, "--dangerously-skip-permissions")
	if !s.Connectors {
		argv = append(argv, "--strict-mcp-config", "--no-chrome")
	}
	argv = append(argv, "--settings", string(settings))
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
		Tool       string `json:"tool_name"`
		Input      struct {
			Command string `json:"command"`
			URL     string `json:"url"`
			Query   string `json:"query"`
		} `json:"tool_input"`
	}
	_ = json.Unmarshal(stdin, &in) // a hook without usable input is still an event
	h := Hook{
		Event:      event,
		Source:     in.Source,
		Prompt:     in.Prompt,
		Tool:       in.Tool,
		Target:     in.Input.URL + in.Input.Query,
		SessionID:  in.SessionID,
		Transcript: in.Transcript,
	}
	if in.Tool == "Bash" {
		h.Command = in.Input.Command
	}
	return h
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
	case event == EventTool && a.Deny != "":
		out = map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "deny",
			"permissionDecisionReason": a.Deny,
		}}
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
