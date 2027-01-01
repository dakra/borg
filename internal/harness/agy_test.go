package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAgyPrepareWritesTheHooksFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "agy")
	a := Agy{Root: root}
	if err := a.Prepare(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".agents", "hooks.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var groups map[string]map[string][]struct{ Type, Command string }
	if err := json.Unmarshal(b, &groups); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	hooks := groups["borg"]
	for name, event := range map[string]string{"SessionStart": "start", "PreInvocation": "prompt", "Stop": "stop"} {
		if len(hooks[name]) != 1 || hooks[name][0].Type != "command" || !strings.Contains(hooks[name][0].Command, "borg hook agy "+event) {
			t.Errorf("hook %s = %+v", name, hooks[name])
		}
	}

	// A file that is as it should be is left alone; any other is replaced.
	before, _ := os.Stat(path)
	if err := a.Prepare(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Error("a second Prepare rewrote the file")
	}
	os.WriteFile(path, []byte("{}"), 0o644)
	if err := a.Prepare(); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(again, b) {
		t.Errorf("a changed file was not written again:\n%s", again)
	}
}

// The hook line prints what borg prints, and an empty object when borg
// prints nothing, as agy wants one from every hook.
func TestAgyHookLine(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "borg"), []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s' \"$BORG_SAYS\"\n"), 0o755)
	run := func(env ...string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", agyCommand("stop"))
		cmd.Env = append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}, env...)
		cmd.Stdin = strings.NewReader(`{"conversationId":"c"}`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	answer := `{"decision":"continue","reason":"a\nb \\ c"}`
	if got := run("BORG_SAYS=" + answer); got != answer+"\n" {
		t.Errorf("the line printed %q", got)
	}
	if got := run(); got != "{}\n" {
		t.Errorf("with nothing to say the line printed %q", got)
	}
}

func TestAgyArgvAndHooks(t *testing.T) {
	a := Agy{Root: "/cube/harness/agy"}
	argv := a.Argv(Start{Model: "gemini", Dir: "/work/dir", Name: "alpha-2", Prompt: "go"})
	if argv[0] != "agy" || argv[len(argv)-1] != "go" || argv[len(argv)-2] != "--prompt-interactive" ||
		!slices.Contains(argv, "--dangerously-skip-permissions") || argv[slices.Index(argv, "--model")+1] != "gemini" ||
		argv[slices.Index(argv, "--add-dir")+1] != "/cube/harness/agy" {
		t.Errorf("argv = %q", argv)
	}
	var settings struct{ TrustedWorkspaces []string }
	if err := json.Unmarshal([]byte(argv[slices.Index(argv, "--settings")+1]), &settings); err != nil || !slices.Equal(settings.TrustedWorkspaces, []string{"/work/dir", "/cube/harness/agy"}) {
		t.Errorf("settings = %+v, %v", settings, err)
	}
	if a.CanClone() || a.NewSessionID() != "" {
		t.Error("agy neither clones nor takes a session id")
	}

	first := a.ParseHook(EventPrompt, []byte(`{"conversationId":"c1","transcriptPath":"/t.jsonl","lastUserInput":"hello","invocationNum":0}`))
	if !reflect.DeepEqual(first, Hook{Event: EventPrompt, Prompt: "hello", SessionID: "c1", Transcript: "/t.jsonl"}) {
		t.Errorf("the first model call of a turn = %+v", first)
	}
	if later := a.ParseHook(EventPrompt, []byte(`{"conversationId":"c1","lastUserInput":"hello","invocationNum":2}`)); later.Event != "" || later.SessionID != "c1" {
		t.Errorf("a later model call of a turn = %+v", later)
	}
	for in, want := range map[string]int{`{"fullyIdle":false}`: 1, `{"fullyIdle":true}`: 0, `{}`: 0} {
		if h := a.ParseHook(EventStop, []byte(in)); len(h.Background) != want {
			t.Errorf("the end of a turn with %s names the work in the background %q", in, h.Background)
		}
	}

	var inject struct {
		InjectSteps []struct {
			SystemMessage struct{ SystemMessage string }
		}
	}
	if err := json.Unmarshal([]byte(a.Reply(EventPrompt, Answer{Add: "mail"})), &inject); err != nil || inject.InjectSteps[0].SystemMessage.SystemMessage != "mail" {
		t.Errorf("prompt reply = %+v, %v", inject, err)
	}
	var stop struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(a.Reply(EventStop, Answer{Continue: "more"})), &stop); err != nil || stop.Decision != "continue" || stop.Reason != "more" {
		t.Errorf("stop reply = %+v, %v", stop, err)
	}
	if out := a.Reply(EventStop, Answer{}); out != "" {
		t.Errorf("an empty answer printed %q", out)
	}
}

func TestCloneAndFakeArgv(t *testing.T) {
	argv := Claude{}.Argv(Start{SessionID: "new", Name: "alpha-3", Prompt: "go", CloneOf: "old"})
	i := slices.Index(argv, "--resume")
	if i < 0 || argv[i+1] != "old" || argv[i+2] != "--fork-session" || argv[slices.Index(argv, "--session-id")+1] != "new" {
		t.Errorf("a clone's argv = %q", argv)
	}

	all := Adapters("/cube/harness", "/bin/fakeharness")
	fake, ok := all["fake"]
	if !ok || len(Adapters("/cube/harness", "")) != len(all)-1 {
		t.Fatalf("Adapters with a fake harness = %v", all)
	}
	if all["agy"] != (Agy{Root: "/cube/harness/agy"}) || all["pi"] != (Pi{Root: "/cube/harness/pi"}) {
		t.Errorf("the adapters keep their files in %v and %v", all["agy"], all["pi"])
	}
	for name, env := range map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "pi": "PI_CODING_AGENT_DIR", "agy": "", "fake": "CLAUDE_CONFIG_DIR"} {
		if got := all[name].ConfigEnv(); got != env {
			t.Errorf("the config directory of %s is named by %q, want %q", name, got, env)
		}
	}
	if got := fake.Argv(Start{SessionID: "s", Prompt: "go", CloneOf: "old"}); !slices.Equal(got, []string{"/bin/fakeharness", "--session", "s", "--clone-of", "old", "go"}) {
		t.Errorf("the fake's argv = %q", got)
	}
}

func TestAgyToolHook(t *testing.T) {
	a := Agy{Root: t.TempDir()}
	if err := a.Prepare(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(a.Root, ".agents", "hooks.json"))
	var file struct {
		Borg struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct{ Type, Command string }
			}
		}
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if groups := file.Borg.PreToolUse; len(groups) != 1 || groups[0].Matcher != "*" || len(groups[0].Hooks) != 1 ||
		groups[0].Hooks[0].Type != "command" || !strings.Contains(groups[0].Hooks[0].Command, "borg hook agy tool") {
		t.Errorf("the tool hook = %+v", groups)
	}

	for input, want := range map[string]Hook{
		`{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"git push","Cwd":"/w"}}}`: {Event: EventTool, Tool: "run_command", Command: "git push", SessionID: "c1"},
		`{"toolCall":{"name":"read_url_content","args":{"Url":"https://example.com/a"}}}`:                        {Event: EventTool, Tool: "read_url_content", Target: "https://example.com/a"},
		`{"toolCall":{"name":"search_web","args":{"query":"borg cube"}}}`:                                        {Event: EventTool, Tool: "search_web", Target: "borg cube"},
		`{"toolCall":{"name":"view_file","args":{"AbsolutePath":"/w/a.go"}}}`:                                    {Event: EventTool, Tool: "view_file"},
	} {
		if h := a.ParseHook(EventTool, []byte(input)); !reflect.DeepEqual(h, want) {
			t.Errorf("ParseHook(%s) = %+v", input, h)
		}
	}

	var deny struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(a.Reply(EventTool, Answer{Deny: "no"})), &deny); err != nil || deny.Decision != "deny" || deny.Reason != "no" {
		t.Errorf("the refusal = %+v, %v", deny, err)
	}
	if out := a.Reply(EventTool, Answer{}); out != `{"decision":"allow"}` {
		t.Errorf("a tool call that goes ahead printed %q", out)
	}

	// With nothing from borg, the hook line lets the call go ahead.
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "borg"), []byte("#!/bin/sh\ncat >/dev/null\n"), 0o755)
	cmd := exec.Command("sh", "-c", agyCommand(EventTool))
	cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader(`{}`)
	if out, err := cmd.Output(); err != nil || string(out) != "{\"decision\":\"allow\"}\n" {
		t.Errorf("the hook line printed %q, %v", out, err)
	}
}

func TestAHarnessHasACommandThatSaysWhetherItIsSignedIn(t *testing.T) {
	all := Adapters("/cube/harness", "/bin/fakeharness")
	// Names holds every harness but the fake one.
	if named := slices.Sorted(slices.Values(Names)); !slices.Equal(named, []string{"agy", "claude", "codex", "pi"}) || len(Names) != len(all)-1 {
		t.Errorf("the harnesses are named %q, and the adapters are %v", Names, all)
	}
	for name, command := range map[string][]string{
		"claude": {"claude", "auth", "status"}, "codex": {"codex", "login", "status"},
		"pi": {"/bin/sh", "-c", piLists, "pi", "m"}, "agy": nil, "fake": nil,
	} {
		if got := all[name].SignedIn("m"); !slices.Equal(got, command) {
			t.Errorf("%s says whether it is signed in with %q, want %q", name, got, command)
		}
	}
}
