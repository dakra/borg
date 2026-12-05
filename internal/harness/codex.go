package harness

import (
	"fmt"
	"sort"
	"strings"
)

// Codex is the adapter for the Codex CLI. Its hooks speak Claude Code's
// protocol. It takes them, and the trust of the directories a drone works
// in, as configuration overrides on its start line, and assigns the session
// id itself: each hook's input carries it. After a compact it runs a hook
// of its own, PostCompact.
type Codex struct{ Claude }

func (Codex) NewSessionID() string { return "" }
func (Codex) ConfigEnv() string    { return "CODEX_HOME" }

func (Codex) SignedIn(string) []string { return []string{"codex", "login", "status"} }

func (Codex) Argv(s Start) []string {
	argv := []string{"codex"}
	if s.CloneOf != "" {
		argv = append(argv, "fork")
	}
	if s.Model != "" {
		argv = append(argv, "-m", s.Model)
	}
	if s.Effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+tomlString(s.Effort))
	}
	argv = append(argv, "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust")
	if len(s.Trust) > 0 {
		trusted := make([]string, len(s.Trust))
		for i, dir := range s.Trust {
			trusted[i] = tomlString(dir) + `={trust_level="trusted"}`
		}
		argv = append(argv, "-c", "projects={"+strings.Join(trusted, ",")+"}")
	}
	hooks := map[string]string{"PostCompact": EventCompact}
	for name, event := range claudeHooks {
		hooks[name] = event
	}
	names := make([]string, 0, len(hooks))
	for name := range hooks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		argv = append(argv, "-c", "hooks."+name+`=[{hooks=[{type="command",command="borg hook codex `+hooks[name]+`"}]}]`)
	}
	if s.CloneOf != "" {
		argv = append(argv, s.CloneOf)
	}
	return append(argv, s.Prompt)
}

// tomlString writes text as a TOML basic string.
func tomlString(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range text {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
