package harness

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Pi is the adapter for pi. pi takes hooks as an extension, so borg keeps
// one in a directory of its own and names it on each drone's start line.
// The extension passes pi's events to `borg hook pi` and carries out the
// answer, which is a JSON object with one of add, continue and deny.
type Pi struct {
	// Root is the directory that holds the extension.
	Root string
}

func (Pi) NewSessionID() string { return uuid() }
func (Pi) CanClone() bool       { return true }
func (Pi) ConfigEnv() string    { return "PI_CODING_AGENT_DIR" }

// piLists exits with 0 when pi lists the model $1, by its name alone or
// with its provider's before it.
const piLists = `pi --list-models "$1" | {
	while read -r provider model rest; do
		case "$1" in "$model" | "$provider/$model") exit 0 ;; esac
	done
	exit 1
}`

// pi signs in to each provider by itself, and lists the models of those it
// is signed in to.
func (Pi) SignedIn(model string) []string {
	return []string{"/bin/sh", "-c", piLists, "pi", model}
}

const piExtension = `// Written by borg, which passes pi's events to its vinculum.
import { spawnSync } from "node:child_process";

function borg(event: string, input: unknown): { add?: string; continue?: string; deny?: string } {
	const r = spawnSync("borg", ["hook", "pi", event], {
		input: JSON.stringify(input),
		encoding: "utf8",
		timeout: 30000,
	});
	try {
		return JSON.parse(r.stdout || "{}");
	} catch {
		return {};
	}
}

export default function (pi: any) {
	const session = (ctx: any) => ({ session_file: ctx.sessionManager.getSessionFile() });
	const say = (text: string) =>
		pi.sendMessage({ customType: "borg", content: text, display: true }, { deliverAs: "nextTurn" });

	pi.on("session_start", async (event: any, ctx: any) => {
		const a = borg("start", { ...session(ctx), source: event.reason });
		if (a.add) say(a.add);
	});

	pi.on("session_compact", async (_event: any, ctx: any) => {
		const a = borg("start", { ...session(ctx), source: "compact" });
		if (a.add) say(a.add);
	});

	pi.on("before_agent_start", async (event: any, ctx: any) => {
		const a = borg("prompt", { ...session(ctx), type: event.messageType, prompt: event.prompt });
		if (a.add) return { message: { customType: "borg", content: a.add, display: true } };
	});

	pi.on("tool_call", async (event: any, ctx: any) => {
		const a = borg("tool", { ...session(ctx), tool_name: event.toolName, tool_input: event.input });
		if (a.deny) return { block: true, reason: a.deny };
	});

	pi.on("agent_before_settle", async (event: any, ctx: any) => {
		const a = borg("stop", session(ctx));
		if (a.continue) {
			return {
				entries: [
					...event.entries,
					{ type: "custom_message", customType: "borg", content: a.continue, display: true },
				],
				continue: true,
			};
		}
	});
}
`

func (p Pi) extension() string { return filepath.Join(p.Root, "borg.ts") }

// Prepare writes the extension.
func (p Pi) Prepare() error {
	return writeFile(p.extension(), []byte(piExtension))
}

func (p Pi) Argv(s Start) []string {
	argv := []string{"pi"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.Effort != "" {
		argv = append(argv, "--thinking", s.Effort)
	}
	if !s.Connectors {
		argv = append(argv, "--no-mcp")
	}
	argv = append(argv, "--no-approve", "--extension", p.extension())
	if s.CloneOf != "" {
		argv = append(argv, "--fork", s.CloneOf)
	}
	return append(argv, "--session-id", s.SessionID, "--name", s.Name, s.Prompt)
}

func (Pi) ParseHook(event string, stdin []byte) Hook {
	var in struct {
		File   string `json:"session_file"`
		Source string `json:"source"`
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
		Tool   string `json:"tool_name"`
		Input  struct {
			Command string `json:"command"`
			URL     string `json:"url"`
			Query   string `json:"query"`
			Path    string `json:"path"`
			File    string `json:"file_path"`
		} `json:"tool_input"`
	}
	_ = json.Unmarshal(stdin, &in) // a hook without usable input is still an event
	h := Hook{
		Event:      event,
		Source:     in.Source,
		Prompt:     in.Prompt,
		Tool:       in.Tool,
		Target:     in.Input.URL + in.Input.Query,
		Transcript: in.File,
	}
	if strings.EqualFold(in.Tool, "bash") {
		h.Command = in.Input.Command
	}
	if event == EventTool && (strings.EqualFold(in.Tool, "edit") || strings.EqualFold(in.Tool, "write")) {
		h.Edits, h.Path = true, cmp.Or(in.Input.Path, in.Input.File)
	}
	// A turn also starts for a message that is not a submitted prompt.
	if event == EventPrompt && in.Type != "" && in.Type != "user" {
		h.Event = ""
	}
	return h
}

func (Pi) Reply(event string, a Answer) string {
	out := map[string]string{}
	switch {
	case (event == EventStart || event == EventPrompt) && a.Add != "":
		out["add"] = a.Add
	case event == EventStop && a.Continue != "":
		out["continue"] = a.Continue
	case event == EventTool && a.Deny != "":
		out["deny"] = a.Deny
	default:
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// writeFile makes a file hold content, in one step, and leaves a file that
// holds it already alone.
func writeFile(path string, content []byte) error {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
