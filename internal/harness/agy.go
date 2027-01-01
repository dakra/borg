package harness

import (
	"encoding/json"
	"path/filepath"
	"slices"
)

// Agy is the adapter for the Antigravity CLI. It takes hooks only from the
// file .agents/hooks.json of a workspace directory, so borg keeps a directory
// of its own for that file and adds it to each drone's workspace.
type Agy struct {
	// Root is the directory that holds .agents/hooks.json.
	Root string
}

func (Agy) NewSessionID() string { return "" }
func (Agy) CanClone() bool       { return false }
func (Agy) ConfigEnv() string    { return "" }

func (Agy) SignedIn(string) []string { return nil }

// agyHooks maps agy's hook names to borg's events.
var agyHooks = map[string]string{
	"SessionStart":  EventStart,
	"PreInvocation": EventPrompt,
	"Stop":          EventStop,
	"PreToolUse":    EventTool,
}

// agyAllow is what a tool hook prints to let a call go ahead.
const agyAllow = `{"decision":"allow"}`

// agyCommand is the shell line of one hook. agy wants a JSON object from
// every hook, so the line prints one that changes nothing when borg has
// nothing to say.
func agyCommand(event string) string {
	nothing := "{}"
	if event == EventTool {
		nothing = agyAllow
	}
	return `o=$(borg hook agy ` + event + `); [ -n "$o" ] || o='` + nothing + `'; printf '%s\n' "$o"`
}

// Prepare writes the hooks file.
func (a Agy) Prepare() error {
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type matched struct {
		Matcher string    `json:"matcher"`
		Hooks   []command `json:"hooks"`
	}
	hooks := map[string]any{}
	for name, event := range agyHooks {
		run := []command{{Type: "command", Command: agyCommand(event)}}
		if event == EventTool {
			// The hooks for tools are grouped by the tools they match.
			hooks[name] = []matched{{Matcher: "*", Hooks: run}}
			continue
		}
		hooks[name] = run
	}
	want, err := json.MarshalIndent(map[string]any{"borg": hooks}, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(a.Root, ".agents", "hooks.json"), append(want, '\n'))
}

// agyTop names the highest effort of the models that agy does not run at
// every one.
var agyTop = map[string]string{"gemini-4-carbon": "high", "gemini-4-neon": "xhigh", "gemini-4-hydrogen": "xhigh"}

// Effort returns the highest effort a model has that is no higher than the
// one asked for.
func (Agy) Effort(model, effort string) string {
	if top, ok := agyTop[model]; ok && slices.Index(Efforts, effort) > slices.Index(Efforts, top) {
		return top
	}
	return effort
}

func (a Agy) Argv(s Start) []string {
	settings, _ := json.Marshal(map[string][]string{"trustedWorkspaces": {s.Dir, a.Root}})
	argv := []string{"agy"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.Effort != "" {
		argv = append(argv, "--effort", s.Effort)
	}
	return append(argv,
		"--add-dir", a.Root,
		"--dangerously-skip-permissions",
		"--settings", string(settings),
		"--prompt-interactive", s.Prompt)
}

func (Agy) ParseHook(event string, stdin []byte) Hook {
	var in struct {
		ConversationID string `json:"conversationId"`
		Transcript     string `json:"transcriptPath"`
		LastUserInput  string `json:"lastUserInput"`
		InvocationNum  int    `json:"invocationNum"`
		FullyIdle      *bool  `json:"fullyIdle"`
		ToolCall       struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"toolCall"`
	}
	_ = json.Unmarshal(stdin, &in) // a hook without usable input is still an event
	h := Hook{Event: event, SessionID: in.ConversationID, Transcript: in.Transcript, Tool: in.ToolCall.Name}
	if event == EventTool {
		if line, ok := in.ToolCall.Args["CommandLine"].(string); ok {
			h.Command = line
		}
		for _, name := range []string{"Url", "URL", "url", "Query", "query"} {
			if target, ok := in.ToolCall.Args[name].(string); ok {
				h.Target = target
				break
			}
		}
	}
	if event == EventPrompt {
		// PreInvocation runs before every model call; only the first of a
		// turn follows a submitted prompt.
		if in.InvocationNum != 0 {
			h.Event = ""
		}
		h.Prompt = in.LastUserInput
	}
	if event == EventStop && in.FullyIdle != nil && !*in.FullyIdle {
		// agy says that something runs, and not what.
		h.Background = []string{"agy"}
	}
	return h
}

func (Agy) Reply(event string, a Answer) string {
	var out any
	switch {
	case (event == EventStart || event == EventPrompt) && a.Add != "":
		out = map[string]any{"injectSteps": []any{
			map[string]any{"systemMessage": map[string]string{"systemMessage": a.Add}},
		}}
	case event == EventStop && a.Continue != "":
		out = map[string]string{"decision": "continue", "reason": a.Continue}
	case event == EventTool && a.Deny != "":
		out = map[string]string{"decision": "deny", "reason": a.Deny}
	case event == EventTool:
		return agyAllow
	default:
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}
