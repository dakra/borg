package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

// agyHooks maps agy's hook names to borg's events.
var agyHooks = map[string]string{
	"SessionStart":  EventStart,
	"PreInvocation": EventPrompt,
	"Stop":          EventStop,
}

// agyCommand is the shell line of one hook. agy wants a JSON object from
// every hook, so the line prints an empty one when borg has nothing to say.
func agyCommand(event string) string {
	return `o=$(borg hook agy ` + event + `); [ -n "$o" ] || o='{}'; printf '%s\n' "$o"`
}

// Prepare writes the hooks file.
func (a Agy) Prepare() error {
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	hooks := map[string][]command{}
	for name, event := range agyHooks {
		hooks[name] = []command{{Type: "command", Command: agyCommand(event)}}
	}
	want, err := json.MarshalIndent(map[string]any{"borg": hooks}, "", "  ")
	if err != nil {
		return err
	}
	want = append(want, '\n')
	dir := filepath.Join(a.Root, ".agents")
	path := filepath.Join(dir, "hooks.json")
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, want, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a Agy) Argv(s Start) []string {
	settings, _ := json.Marshal(map[string][]string{"trustedWorkspaces": {s.Dir, a.Root}})
	argv := []string{"agy"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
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
	}
	_ = json.Unmarshal(stdin, &in) // a hook without usable input is still an event
	h := Hook{Event: event, SessionID: in.ConversationID, Transcript: in.Transcript}
	if event == EventPrompt {
		// PreInvocation runs before every model call; only the first of a
		// turn follows a submitted prompt.
		if in.InvocationNum != 0 {
			h.Event = ""
		}
		h.Prompt = in.LastUserInput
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
	default:
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}
