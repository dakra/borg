package harness

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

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

// claudeTools matches the tools the tool hook runs for: the shell, those
// that read content from outside the machine, and those that edit files.
const claudeTools = "Bash|WebFetch|WebSearch|mcp__.*|" + claudeEdits

// claudeEdits are the tools that edit files.
const claudeEdits = "Edit|MultiEdit|Write|NotebookEdit"

func (Claude) Argv(s Start) []string {
	type command struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Matcher string    `json:"matcher,omitempty"`
		Hooks   []command `json:"hooks"`
	}
	// Of the harnesses that speak Claude Code's hooks, only Claude Code
	// runs StopFailure.
	events := maps.Clone(claudeHooks)
	events["StopFailure"] = EventFailed
	hooks := map[string][]group{}
	for name, event := range events {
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

// claudeNotice begins a prompt that Claude Code submits itself when work it
// ran in the background reports back.
const claudeNotice = "<task-notification>"

// claudeCut ends a text in a stop hook's input that Claude Code cut short.
var claudeCut = regexp.MustCompile(`\s*… \[\+\d+ chars\]$`)

func (Claude) ParseHook(event string, stdin []byte) Hook {
	var in struct {
		SessionID  string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		Source     string `json:"source"`
		Prompt     string `json:"prompt"`
		Tool       string `json:"tool_name"`
		Input      struct {
			Command  string `json:"command"`
			URL      string `json:"url"`
			Query    string `json:"query"`
			File     string `json:"file_path"`
			Notebook string `json:"notebook_path"`
		} `json:"tool_input"`
		Crons []struct {
			Prompt string `json:"prompt"`
		} `json:"session_crons"`
		Tasks []struct {
			ID string `json:"id"`
		} `json:"background_tasks"`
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
	if event == EventTool && slices.Contains(strings.Split(claudeEdits, "|"), in.Tool) {
		h.Edits, h.Path = true, cmp.Or(in.Input.File, in.Input.Notebook)
	}
	h.Automatic = event == EventPrompt && strings.HasPrefix(strings.TrimSpace(in.Prompt), claudeNotice)
	for _, cron := range in.Crons {
		text := strings.TrimSpace(cron.Prompt)
		cut := claudeCut.FindStringIndex(text)
		if cut != nil {
			// A cut inside a character leaves half of it, which no prompt
			// holds.
			text = strings.TrimRight(strings.TrimSpace(text[:cut[0]]), "\uFFFD")
		}
		if text == "" {
			continue // matches no prompt, or the start of every one
		}
		h.Scheduled = append(h.Scheduled, Scheduled{Prompt: text, Cut: cut != nil})
	}
	for _, task := range in.Tasks {
		h.Background = append(h.Background, task.ID)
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

// claudeTail is how much of the end of a transcript is read for the entry
// of a turn that failed.
const claudeTail = 64 << 10

// claudeOutOfQuota reads the last entry of the model in a transcript, after
// the last entry of the user's. When Claude Code ran out of the account's
// quota, that is the message it wrote in the model's place, with when the
// quota is back and whether a model other than the session's is left.
func claudeOutOfQuota(transcript string) (Spent, bool) {
	f, err := os.Open(transcript)
	if err != nil {
		return Spent{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Spent{}, false
	}
	from := max(0, info.Size()-claudeTail)
	tail := make([]byte, info.Size()-from)
	if _, err := f.ReadAt(tail, from); err != nil && !errors.Is(err, io.EOF) {
		return Spent{}, false
	}
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var entry struct {
			Type     string `json:"type"`
			APIError string `json:"apiError"`
			Quota    struct {
				ResetsAt int64 `json:"resetsAt"`
				Fallback bool  `json:"unifiedRateLimitFallbackAvailable"`
			} `json:"quotaLimits"`
		}
		if json.Unmarshal(lines[i], &entry) != nil || entry.Type != "assistant" && entry.Type != "user" {
			continue
		}
		if entry.Type == "user" || entry.APIError != "usage_limit_reached" || entry.Quota.ResetsAt == 0 {
			return Spent{}, false
		}
		return Spent{Until: time.Unix(entry.Quota.ResetsAt, 0), OneModel: entry.Quota.Fallback}, true
	}
	return Spent{}, false
}

func claudeContext(hook, text string) any {
	return map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":     hook,
		"additionalContext": text,
	}}
}
