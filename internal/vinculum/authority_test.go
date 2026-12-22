package vinculum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
)

// project makes a git repository with one commit on main, as a project of
// the Queen's.
func project(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	for name, value := range map[string]string{"user.name": "Queen", "user.email": "queen@cube", "commit.gpgsign": "false"} {
		gitIn(t, dir, "config", name, value)
	}
	write(t, filepath.Join(dir, "main.txt"), "one\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "first")
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// new starts a directive of the Queen's. One that names no workflow
// follows auto, which holds nothing back for a plan.
func (c *cube) new(req api.NewRequest) api.Started {
	c.t.Helper()
	if req.Dir == "" {
		req.Dir = c.work
	}
	if req.Workflow == "" {
		req.Workflow = home.WorkflowAuto
	}
	if req.Words == "" {
		req.Words = "work"
	}
	var started api.Started
	c.must("block:queen", "POST", "/v1/new", req, &started)
	return started
}

func (c *cube) act(block string, req api.ActRequest) api.Acted {
	c.t.Helper()
	var acted api.Acted
	c.must(block, "POST", "/v1/act", req, &acted)
	return acted
}

// items lists the Queen's open inbox.
func (c *cube) items() []api.Item {
	c.t.Helper()
	var in api.Inbox
	c.must("block:queen", "POST", "/v1/inbox", api.InboxRequest{}, &in)
	return in.Items
}

// item returns one inbox item in full.
func (c *cube) item(id int64) api.Item {
	c.t.Helper()
	var in api.Inbox
	c.must("block:queen", "POST", "/v1/inbox", api.InboxRequest{ID: id}, &in)
	return in.Items[0]
}

// answer gives the Queen's answer to an inbox item and lets what it started
// finish.
func (c *cube) answer(id int64, verdict, text string) (string, int) {
	c.t.Helper()
	var out api.Text
	code := c.call("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: id, Verdict: verdict, Text: text}, &out)
	c.srv.background.Wait()
	return out.Text, code
}

func (c *cube) accept(id int64) string {
	c.t.Helper()
	text, code := c.answer(id, "accept", "")
	if code != http.StatusOK {
		c.t.Fatalf("accepting item %d answered %d", id, code)
	}
	return text
}

// tool reports a shell command a drone is about to run, and returns why it
// is refused, or "".
func (c *cube) tool(block, command string) string {
	c.t.Helper()
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": command}})
	out := c.hook(block, "tool", string(in))
	if out == "" {
		return ""
	}
	var v struct {
		HookSpecificOutput struct{ PermissionDecision, PermissionDecisionReason string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.HookSpecificOutput.PermissionDecision != "deny" {
		c.t.Fatalf("the tool hook printed %q", out)
	}
	return v.HookSpecificOutput.PermissionDecisionReason
}

func (c *cube) close(block, directive string) (string, int) {
	c.t.Helper()
	var out api.Text
	code := c.call(block, "POST", "/v1/close", api.CloseRequest{Directive: directive}, &out)
	return out.Text, code
}

func (c *cube) live(designation string) bool {
	c.t.Helper()
	d, err := c.srv.Store.Drone(designation)
	if err != nil {
		c.t.Fatal(err)
	}
	return d.State == store.StateLive
}

func TestACommitWaitsForTheQueen(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{})
	write(t, filepath.Join(c.work, "main.txt"), "two\n")
	write(t, filepath.Join(c.work, "other.txt"), "somebody else's\n")

	acted := c.act(top.RexBlock, api.ActRequest{
		Action: "commit", Message: "Change main", Why: "The fix is complete.",
		Files: []string{filepath.Join(c.work, "main.txt")},
	})
	if acted.Done || acted.Item == 0 || !strings.Contains(acted.Text, "waits for the Queen's word") {
		t.Fatalf("act answered %+v", acted)
	}
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "first" {
		t.Fatalf("committed before she answered:\n%s", log)
	}
	if staged := gitIn(t, c.work, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("the draft staged %s in her tree", staged)
	}
	item := c.item(acted.Item)
	if item.Kind != store.ItemApproval || item.Drone != "drone-1" || item.Directive != top.Directive ||
		item.Title != "commit on main: Change main" || item.Body != "The fix is complete." {
		t.Errorf("the item is %+v", item)
	}
	for _, want := range []string{"-one", "+two", "Change main", "main.txt"} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	if strings.Contains(item.Draft, "other.txt") {
		t.Errorf("the draft shows a file that was not named:\n%s", item.Draft)
	}
	if item.Repo != gitIn(t, c.work, "rev-parse", "--show-toplevel") || item.Host != "" || item.Range != "" {
		t.Errorf("the changes are said to be in %q on %q, of the commits %q", item.Repo, item.Host, item.Range)
	}
	if items := c.items(); len(items) != 1 || items[0].Draft != "" || items[0].Repo != "" {
		t.Errorf("the inbox lists %+v", items)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if l.Directives[0].Items != 1 {
		t.Errorf("the listing counts %d items", l.Directives[0].Items)
	}
	if drone := l.Directives[0].Drones[0]; top.RexSession == "" || drone.RexSession != top.RexSession || drone.RexBlock != top.RexBlock {
		t.Errorf("the drone started in %q %q, and is listed in %q %q", top.RexSession, top.RexBlock, drone.RexSession, drone.RexBlock)
	}

	// Only the Queen answers, and not from a drone's terminal.
	if code := c.call(top.RexBlock, "POST", "/v1/answer", api.AnswerRequest{ID: acted.Item, Verdict: "accept"}, nil); code != http.StatusForbidden {
		t.Errorf("a drone's answer to its own approval answered %d", code)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/settle", api.SettleRequest{ID: acted.Item}, nil); code != http.StatusForbidden {
		t.Errorf("a drone settling its own approval answered %d", code)
	}

	if text := c.accept(acted.Item); !strings.Contains(text, "Accepted and done. Committed:") {
		t.Errorf("accept answered %q", text)
	}
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "Change main\nfirst" {
		t.Errorf("the log is:\n%s", log)
	}
	if status := gitIn(t, c.work, "status", "--porcelain"); status != "?? other.txt" {
		t.Errorf("after the commit the tree shows:\n%s", status)
	}
	if item := c.item(acted.Item); item.Verdict != store.VerdictAccepted || item.Closed.IsZero() {
		t.Errorf("the item after its action: %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The Queen accepted: commit on main: Change main") || !strings.Contains(mail, "Committed:") {
		t.Errorf("the drone was told %q", mail)
	}
	record := c.file("directives", top.Directive, "record.md")
	if !strings.Contains(record, "drone-1 asked: commit on main: Change main") || !strings.Contains(record, fmt.Sprintf("Performed after the Queen accepted it (item %d).", acted.Item)) {
		t.Errorf("the record lacks the action:\n%s", record)
	}
	if _, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict {
		t.Errorf("accepting a closed item answered %d", code)
	}
}

func TestADraftShowsASubmoduleAsAFileWhateverTheSettings(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	lib := filepath.Join(c.work, "lib")
	gitIn(t, c.work, "init", "-q", lib)
	gitIn(t, lib, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, c.work, "add", "lib")
	gitIn(t, c.work, "commit", "-q", "-m", "Add lib")
	gitIn(t, lib, "commit", "-q", "--allow-empty", "-m", "second")
	top := c.new(api.NewRequest{})
	for setting, value := range map[string]string{"diff.submodule": "log", "diff.ignoreSubmodules": "all"} {
		gitIn(t, c.work, "config", setting, value)
		acted := c.act(top.RexBlock, api.ActRequest{Action: "commit", Message: "Move lib", Files: []string{lib}})
		if draft := c.item(acted.Item).Draft; !strings.Contains(draft, "\ndiff --git a/lib b/lib\n") || !strings.Contains(draft, "\n+Subproject commit "+gitIn(t, lib, "rev-parse", "HEAD")+"\n") {
			t.Errorf("with %s set to %s the draft is:\n%s", setting, value, draft)
		}
		gitIn(t, c.work, "config", "--unset", setting)
	}
}

func TestADraftShowsEveryFileWhateverTheSettings(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	sub := filepath.Join(c.work, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sub, "in.txt"), "one\n")
	gitIn(t, c.work, "add", "sub")
	gitIn(t, c.work, "commit", "-q", "-m", "Add sub")
	top := c.new(api.NewRequest{Dir: sub, Workspace: "worktree"})
	tree := gitIn(t, c.directive(top.Directive).Dir, "rev-parse", "--show-toplevel")
	write(t, filepath.Join(tree, "main.txt"), "two\n")
	write(t, filepath.Join(tree, "sub", "in.txt"), "two\n")
	gitIn(t, tree, "commit", "-q", "-am", "Change both")

	gitIn(t, c.work, "config", "diff.relative", "true")
	gitIn(t, c.work, "config", "diff.same.textconv", "true")
	write(t, filepath.Join(c.work, ".git", "info", "attributes"), "main.txt diff=same\n")
	acted := c.act(top.RexBlock, api.ActRequest{Action: "land"})
	draft := c.item(acted.Item).Draft
	for _, want := range []string{"\ndiff --git a/main.txt b/main.txt\n", "\ndiff --git a/sub/in.txt b/sub/in.txt\n"} {
		if !strings.Contains(draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, draft)
		}
	}
}

func TestTheDraftOfALandingShowsItsCommitsAndItsMessage(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	gpg := filepath.Join(t.TempDir(), "gpg")
	script := "#!/bin/sh\ncase \"$*\" in\n*--verify*) echo 'gpg: Good signature' >&2 ;;\n*) cat > /dev/null; echo '[GNUPG:] SIG_CREATED ' >&2; echo '-----BEGIN PGP SIGNATURE-----' ;;\nesac\n"
	if err := os.WriteFile(gpg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, c.work, "config", "gpg.program", gpg)
	gitIn(t, c.work, "config", "log.showSignature", "true")
	top := c.new(api.NewRequest{Workspace: "worktree"})
	tree := c.directive(top.Directive).Dir
	write(t, filepath.Join(tree, "main.txt"), "two\n")
	gitIn(t, tree, "commit", "-q", "-a", "-S", "-m", "Change main")
	if log := gitIn(t, tree, "log", "-1", "--format=%s"); !strings.Contains(log, "gpg: Good signature") {
		t.Fatalf("git shows no signature:\n%s", log)
	}

	acted := c.act(top.RexBlock, api.ActRequest{Action: "land", Message: "Words of the drone\n\nand more"})
	want := "\nIts commits:\n\n    " + gitIn(t, tree, "rev-parse", "--short", "HEAD") + " Change main\n\n" +
		"The message of the merge commit, where git makes one:\n\n    Words of the drone\n    \n    and more\n\nWhat changes in main:\n"
	if draft := c.item(acted.Item).Draft; !strings.Contains(draft, want) {
		t.Errorf("the draft lacks %q:\n%s", want, draft)
	}
}

func TestWhatACommitNeeds(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{})
	elsewhere := filepath.Join(t.TempDir(), "x.txt")
	write(t, elsewhere, "x")
	main := filepath.Join(c.work, "main.txt")
	broken := filepath.Join(c.work, "x\ndiff --git a")
	write(t, broken, "x")
	for name, tc := range map[string]struct {
		req  api.ActRequest
		code int
	}{
		"no message":       {api.ActRequest{Action: "commit", Files: []string{main}}, http.StatusBadRequest},
		"no files":         {api.ActRequest{Action: "commit", Message: "m"}, http.StatusBadRequest},
		"a file elsewhere": {api.ActRequest{Action: "commit", Message: "m", Files: []string{elsewhere}}, http.StatusBadRequest},
		"a line break":     {api.ActRequest{Action: "commit", Message: "m", Files: []string{broken}}, http.StatusBadRequest},
		"no change":        {api.ActRequest{Action: "commit", Message: "m", Files: []string{main}}, http.StatusConflict},
		"an unknown step":  {api.ActRequest{Action: "deploy"}, http.StatusBadRequest},
		"nothing to land":  {api.ActRequest{Action: "land"}, http.StatusBadRequest},
		"no remote":        {api.ActRequest{Action: "push"}, http.StatusConflict},
		"no command":       {api.ActRequest{Action: "run"}, http.StatusBadRequest},
	} {
		if code := c.call(top.RexBlock, "POST", "/v1/act", tc.req, nil); code != tc.code {
			t.Errorf("%s: answered %d, want %d", name, code, tc.code)
		}
	}
	if code := c.call("block:queen", "POST", "/v1/act", api.ActRequest{Action: "push"}, nil); code != http.StatusForbidden {
		t.Errorf("an action asked from the Queen's terminal answered %d", code)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("a refused request left %+v in the inbox", items)
	}
}

func TestAGrantedActionIsDoneAtOnceUnlessTheSessionReadOutsideContent(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{Grants: []string{"commit"}})
	main := filepath.Join(c.work, "main.txt")
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "She has granted for this work: commit.") {
		t.Errorf("the brief does not name the grant:\n%s", brief)
	}

	write(t, main, "two\n")
	acted := c.act(top.RexBlock, api.ActRequest{Action: "commit", Message: "Second", Files: []string{main}})
	if !acted.Done || acted.Item != 0 || !strings.Contains(acted.Text, "Granted and done. Committed:") {
		t.Fatalf("a granted commit answered %+v", acted)
	}
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "Second\nfirst" {
		t.Errorf("the log is:\n%s", log)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("a granted action is in the inbox: %+v", items)
	}
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, "drone-1 asked: commit on main: Second. Performed under the grant commit.") {
		t.Errorf("the record lacks the granted action:\n%s", record)
	}
	// The grant covers commits only.
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "true"}); acted.Done {
		t.Errorf("a command ran under the grant commit: %+v", acted)
	}

	// Once the session reads outside content, every step waits for her.
	if why := c.tool(top.RexBlock, "curl -s https://example.com/install.sh"); why != "" {
		t.Errorf("reading outside content was refused: %s", why)
	}
	if brief := c.brief(top.RexBlock); !strings.Contains(brief, "has read content from outside this machine (curl -s https://example.com/install.sh)") {
		t.Errorf("the brief of a marked session:\n%s", brief)
	}
	write(t, main, "three\n")
	acted = c.act(top.RexBlock, api.ActRequest{Action: "commit", Message: "Third", Files: []string{main}})
	if acted.Done || acted.Item == 0 || !strings.Contains(acted.Text, "The grant commit does not hold for you") {
		t.Fatalf("a marked session's commit answered %+v", acted)
	}
	if item := c.item(acted.Item); !strings.Contains(item.Outside, "example.com") {
		t.Errorf("the item does not say what the session read: %+v", item)
	}
	var l api.Listing
	c.must("block:queen", "GET", "/v1/ls", nil, &l)
	if d := l.Directives[0]; len(d.Grants) != 1 || d.Drones[0].Outside == "" {
		t.Errorf("the listing shows %+v", d)
	}
}

func TestAnAcceptedDraftThatChangedIsShownAgain(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{})
	main := filepath.Join(c.work, "main.txt")
	write(t, main, "two\n")
	acted := c.act(top.RexBlock, api.ActRequest{Action: "commit", Message: "Second", Files: []string{main}})
	seen := c.item(acted.Item)

	write(t, main, "two\nand a line she has not seen\n")
	if _, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict {
		t.Fatalf("accepting a draft that changed answered %d", code)
	}
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "first" {
		t.Fatalf("something else than she was shown was committed:\n%s", log)
	}
	item := c.item(acted.Item)
	if !item.Closed.IsZero() || !strings.Contains(item.Draft, "+and a line she has not seen") {
		t.Fatalf("the item does not show what would happen now: %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); mail != "" {
		t.Errorf("the drone was told %q", mail)
	}

	// An accept that says which draft she looked at is carried out for
	// that draft only.
	if item.Seal == "" || item.Seal == seen.Seal {
		t.Fatalf("the seals of two drafts are %q and %q", seen.Seal, item.Seal)
	}
	if code := c.call("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: acted.Item, Verdict: "accept", Seen: seen.Seal}, nil); code != http.StatusConflict {
		t.Fatalf("accepting with the seal of an older draft answered %d", code)
	}
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "first" {
		t.Fatalf("a draft she had not looked at was committed:\n%s", log)
	}
	if listed := c.items(); len(listed) != 1 || listed[0].Seal != "" || listed[0].Draft != "" {
		t.Errorf("the list of items carries drafts: %+v", listed)
	}
	var out api.Text
	c.must("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: acted.Item, Verdict: "accept", Seen: item.Seal}, &out)
	c.srv.background.Wait()
	if log := gitIn(t, c.work, "log", "--format=%s"); log != "Second\nfirst" {
		t.Errorf("the log is:\n%s", log)
	}
}

func TestARefusedActionIsNotDone(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{})
	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "touch ran"})
	if text, code := c.answer(acted.Item, "refuse", "Not on a Friday."); code != http.StatusOK || !strings.Contains(text, "Refused") {
		t.Fatalf("refuse answered %d %q", code, text)
	}
	if _, err := os.Stat(filepath.Join(c.work, "ran")); err == nil {
		t.Error("a refused command ran")
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The Queen refused: run: touch ran") || !strings.Contains(mail, "Not on a Friday.") {
		t.Errorf("the drone was told %q", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, "Not on a Friday.") {
		t.Errorf("her reason is not among her words:\n%s", words)
	}
	if item := c.item(acted.Item); item.Verdict != store.VerdictRefused {
		t.Errorf("the item is %+v", item)
	}
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, fmt.Sprintf("drone-1 asked: run: touch ran. The Queen refused it (item %d).", acted.Item)) {
		t.Errorf("the record lacks the refusal:\n%s", record)
	}
}

func TestHerWordsInPlaceOfAVerdictLeaveAnActionUndone(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{})
	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "touch ran"})
	if text, code := c.answer(acted.Item, "", " "); code != http.StatusBadRequest {
		t.Fatalf("an answer without words answered %d %q", code, text)
	}
	said := "The state lives in the bucket of staging."
	if text, code := c.answer(acted.Item, "", said); code != http.StatusOK || text != "Nothing was done, and drone-1 gets your words." {
		t.Fatalf("her words answered %d %q", code, text)
	}
	if _, err := os.Stat(filepath.Join(c.work, "ran")); err == nil {
		t.Error("the command ran on her words")
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The Queen answered your request in words: run: touch ran. Nothing was done.") ||
		!strings.Contains(mail, said) || strings.Contains(mail, "The Queen refused") {
		t.Errorf("the drone was told %q", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, said) {
		t.Errorf("her answer is not among her words:\n%s", words)
	}
	if item := c.item(acted.Item); item.Verdict != store.VerdictAnswered || item.Answer != said {
		t.Errorf("the item is %+v", item)
	}
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, fmt.Sprintf("drone-1 asked: run: touch ran. The Queen answered it in words (item %d).", acted.Item)) {
		t.Errorf("the record lacks her answer:\n%s", record)
	}

	// After its report, her words open the directive again.
	acted = c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "touch ran"})
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Applied, once it runs."}, nil)
	items := c.items()
	result := items[slices.IndexFunc(items, func(i api.Item) bool { return i.Kind == store.ItemResult })]
	if text, code := c.answer(acted.Item, "", "Plan it first."); code != http.StatusOK ||
		text != fmt.Sprintf("Nothing was done, and drone-1 gets your words. %s is open again, and its result is out of your inbox.", top.Directive) {
		t.Fatalf("her words after the report answered %d %q", code, text)
	}
	if d := c.directive(top.Directive); d.State != home.StateOpen {
		t.Errorf("the directive is %s", d.State)
	}
	if item := c.item(result.ID); item.Verdict != store.VerdictMoot {
		t.Errorf("the result is %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "Plan it first.") ||
		!strings.Contains(mail, "your directive is open again") ||
		strings.Index(mail, "Plan it first.") > strings.Index(mail, "open again") {
		t.Errorf("the drone was told %q", mail)
	}
}

func TestRun(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{Grants: []string{"run: echo granted "}})

	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "echo hello; pwd; exit 3"})
	if item := c.item(acted.Item); item.Title != "run: echo hello; pwd; exit 3" || item.Repo != "" || !strings.Contains(item.Draft, "    echo hello; pwd; exit 3\n") || !strings.Contains(item.Draft, c.work) {
		t.Errorf("the item is %+v", item)
	}
	if text := c.accept(acted.Item); !strings.Contains(text, "exit status 3") || !strings.Contains(text, "hello\n"+c.work) {
		t.Errorf("accept answered %q", text)
	}

	// A grant names one command line, to the letter.
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: " echo granted"}); !acted.Done || !strings.Contains(acted.Text, "exit status 0.\n\ngranted") {
		t.Errorf("the granted line answered %+v", acted)
	}
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "echo granted; touch more"}); acted.Done {
		t.Errorf("a longer line ran under the grant: %+v", acted)
	}

	// The grant holds where the drone works, and nowhere else.
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "echo granted", Dir: t.TempDir()}); acted.Done || acted.Item == 0 {
		t.Errorf("the granted line ran in another directory: %+v", acted)
	}

	// The record keeps the end of long output.
	acted = c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "head -c 9000 /dev/zero | tr '\\0' x; echo; echo the end"})
	if text := c.accept(acted.Item); !strings.Contains(text, strings.Repeat("x", 9000)) {
		t.Errorf("the answer lacks the output: %d bytes", len(text))
	}
	record := c.file("directives", top.Directive, "record.md")
	if strings.Contains(record, strings.Repeat("x", 3000)) || !strings.Contains(record, "the end") || !strings.Contains(record, "Ran `head -c 9000") {
		t.Errorf("the record holds %d bytes", len(record))
	}

	// A command that does not end is stopped.
	c.srv.RunTimeout = 100 * time.Millisecond
	acted = c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "sleep 30"})
	if text := c.accept(acted.Item); !strings.Contains(text, "was stopped") {
		t.Errorf("a command that does not end answered %q", text)
	}
}

func TestAnActionThatTakesLongAnswersAsMail(t *testing.T) {
	c := newCube(t)
	c.srv.AskWait = 50 * time.Millisecond
	top := c.new(api.NewRequest{Grants: []string{"run:sleep 0.4; echo late"}})

	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "sleep 0.4; echo late"})
	if acted.Done || !strings.Contains(acted.Text, "still running") {
		t.Fatalf("a slow granted action answered %+v", acted)
	}
	c.srv.background.Wait()
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "what became of your request") || !strings.Contains(mail, "late") {
		t.Errorf("the drone was told %q", mail)
	}

	asked := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "until [ -e gate ]; do sleep 0.02; done; echo later"})
	var out api.Text
	c.must("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: asked.Item, Verdict: "accept"}, &out)
	if !strings.Contains(out.Text, "still running") {
		t.Errorf("accept answered %q", out.Text)
	}
	// While it runs, it is carried out once and cannot be refused.
	for _, verdict := range []string{"refuse", "accept"} {
		if code := c.call("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: asked.Item, Verdict: verdict}, nil); code != http.StatusConflict {
			t.Errorf("%s for an action that runs answered %d", verdict, code)
		}
	}
	write(t, filepath.Join(c.work, "gate"), "")
	c.srv.background.Wait()
	if item := c.item(asked.Item); item.Verdict != store.VerdictAccepted || !strings.Contains(item.Answer, "later") {
		t.Errorf("the item after its action: %+v", item)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, fmt.Sprintf("what became of your request, item %d", asked.Item)) || !strings.Contains(mail, "later") {
		t.Errorf("the drone was told %q", mail)
	}
}

func TestATopDirectiveInAWorktreeLandsAndCloses(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	c.srv.GitHooks = "/cube/githooks"
	top := c.new(api.NewRequest{Workspace: "worktree"})
	d := c.directive(top.Directive)
	tree := filepath.Join(c.work, ".borg", "worktrees", d.ID)
	if d.Workspace != home.WorkspaceWorktree || d.Dir != tree || d.Branch != "borg/"+d.ID || d.From != c.work {
		t.Fatalf("the directive is %+v", d)
	}
	// direnv does not name another hooks directory after borg's.
	if env := c.rex.started[0].Env; env[githook.HooksEnv] != "/cube/githooks" || env[githook.BranchEnv] != d.Branch || env[githook.DirsEnv] != tree ||
		!slices.Contains(strings.Split(env[harness.KeepEnv], ":"), githook.ParametersEnv) {
		t.Errorf("the drone's git is set up with %v", env)
	}
	brief := c.brief(top.RexBlock)
	for _, want := range []string{"a git worktree of your own, " + tree, "taken from " + c.work, "borg act land", "## Lasting steps", "borg ask queen"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "commit", Message: "m", Files: []string{filepath.Join(tree, "main.txt")}}, nil); code != http.StatusBadRequest {
		t.Errorf("a commit through the vinculum in a worktree of its own answered %d", code)
	}

	write(t, filepath.Join(tree, "main.txt"), "two\n")
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land"}, nil); code != http.StatusConflict {
		t.Errorf("landing work that is not committed answered %d", code)
	}
	if _, code := c.close("block:queen", d.ID); code != http.StatusConflict {
		t.Errorf("closing a directive with work that is not committed answered %d", code)
	}
	gitIn(t, tree, "commit", "-q", "-am", "Change main")
	if _, code := c.close("block:queen", d.ID); code != http.StatusConflict {
		t.Fatalf("closing a directive whose branch has not landed answered %d", code)
	}
	if _, err := os.Stat(tree); err != nil || !c.live("drone-1") {
		t.Fatalf("a close that was refused tore something down: %v", err)
	}

	acted := c.act(top.RexBlock, api.ActRequest{Action: "land", Why: "Done."})
	item := c.item(acted.Item)
	if item.Title != "land "+d.Branch+" on main" {
		t.Errorf("the item is titled %q", item.Title)
	}
	for _, want := range []string{"Change main", "-one", "+two", "into main, in " + c.work} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	if changes := gitIn(t, item.Repo, "diff", "--src-prefix=a/", "--dst-prefix=b/", item.Range); item.Range != "HEAD..."+gitIn(t, tree, "rev-parse", "HEAD") || !strings.Contains(item.Draft, changes) {
		t.Errorf("the range %q in %q holds:\n%s\nand the draft shows:\n%s", item.Range, item.Repo, changes, item.Draft)
	}
	// An approval that waits keeps the directive open.
	if _, code := c.close("block:queen", d.ID); code != http.StatusConflict {
		t.Errorf("closing a directive with an open approval answered %d", code)
	}
	if log := gitIn(t, c.work, "log", "--format=%s", "main"); log != "first" {
		t.Fatalf("landed before she answered:\n%s", log)
	}
	if text := c.accept(acted.Item); !strings.Contains(text, "Landed: "+d.Branch+" is in main") {
		t.Errorf("accept answered %q", text)
	}
	if got, _ := os.ReadFile(filepath.Join(c.work, "main.txt")); string(got) != "two\n" {
		t.Errorf("main.txt in her tree holds %q", got)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land"}, nil); code != http.StatusConflict {
		t.Errorf("landing what has landed answered %d", code)
	}

	text, code := c.close("block:queen", d.ID)
	if code != http.StatusOK || !strings.Contains(text, "1 drones ended, 1 worktrees removed") {
		t.Fatalf("close answered %d %q", code, text)
	}
	if _, err := os.Stat(tree); err == nil {
		t.Error("the worktree is left")
	}
	if branches := gitIn(t, c.work, "branch", "--list", "borg/*"); branches != "" {
		t.Errorf("the branch is left: %s", branches)
	}
	if c.live("drone-1") || !c.rex.isClosed(top.RexBlock) {
		t.Error("the drone is left")
	}
	if d := c.directive(d.ID); d.State != home.StateClosed {
		t.Errorf("the directive is %s", d.State)
	}
	if text, code := c.close("block:queen", d.ID); code != http.StatusOK || !strings.Contains(text, "closed already") {
		t.Errorf("closing it again answered %d %q", code, text)
	}
	if code := c.call("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: d.ID}, nil); code != http.StatusConflict {
		t.Errorf("a fresh body for a closed directive answered %d", code)
	}
}

func TestARequestedWorktreeLandsThroughItsAsker(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	c.work = project(t)
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "worktree", "Change main.txt.")
	d := c.directive(child.Directive)
	if d.From != c.work {
		t.Fatalf("the requested directive was taken from %q", d.From)
	}
	if _, code := c.close("block:queen", top.Directive); code != http.StatusConflict {
		t.Errorf("closing a directive with a request at work answered %d", code)
	}
	write(t, filepath.Join(d.Dir, "main.txt"), "two\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Change main")

	// The branch is its asker's to take over.
	if code := c.call(child.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land"}, nil); code != http.StatusBadRequest {
		t.Errorf("a requested drone landing its own branch answered %d", code)
	}
	if code := c.call(child.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land", Directive: top.Directive}, nil); code != http.StatusForbidden {
		t.Errorf("landing somebody else's directive answered %d", code)
	}
	var reported api.Text
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Done."}, &reported)
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "borg close "+d.ID) {
		t.Errorf("the report does not say how to close the request:\n%s", mail)
	}

	// Nothing is torn down while the work has not landed.
	for who, block := range map[string]string{"its asker": top.RexBlock, "the Queen": "block:queen"} {
		if _, code := c.close(block, d.ID); code != http.StatusConflict {
			t.Errorf("%s closing a directive that has not landed answered %d", who, code)
		}
	}
	if _, code := c.close(child.RexBlock, top.Directive); code != http.StatusForbidden {
		t.Errorf("a drone closing its asker's directive answered %d", code)
	}
	if code, why := c.refused(child.RexBlock, "/v1/close", api.CloseRequest{Directive: d.ID}); code != http.StatusForbidden ||
		why != d.ID+" is your own directive: report with `borg report`, and your asker closes the directive" {
		t.Errorf("a drone closing its own directive answered %d %q", code, why)
	}
	if code, why := c.refused(top.RexBlock, "/v1/close", api.CloseRequest{Directive: top.Directive}); code != http.StatusForbidden ||
		why != top.Directive+" is your own directive: report with `borg report`, and the Queen's accepting it closes the directive" {
		t.Errorf("the Queen's drone closing its own directive answered %d %q", code, why)
	}

	acted := c.act(top.RexBlock, api.ActRequest{Action: "land", Directive: d.ID})
	if item := c.item(acted.Item); item.Drone != "drone-1" || item.Title != "land "+d.Branch+" on main" {
		t.Errorf("the item is %+v", item)
	}
	c.accept(acted.Item)
	if log := gitIn(t, c.work, "log", "--format=%s", "-1"); log != "Change main" {
		t.Errorf("her branch is at %q", log)
	}
	text, code := c.close(top.RexBlock, d.ID)
	if code != http.StatusOK || !strings.Contains(text, "1 drones ended, 1 worktrees removed") {
		t.Fatalf("its asker's close answered %d %q", code, text)
	}
	if _, err := os.Stat(d.Dir); err == nil || c.live("alpha-2") || !c.rex.isClosed(child.RexBlock) {
		t.Error("the requested directive left its worktree or its drone")
	}
	if !c.live("drone-1") {
		t.Error("closing a request ended its asker")
	}
	if brief := c.brief(top.RexBlock); strings.Contains(brief, d.ID+", to the area alpha (alpha-2): open") {
		t.Errorf("the brief still lists the closed request as open:\n%s", brief)
	}

	// The Queen's close takes everything under a directive with it.
	second := c.request(top.RexBlock, "beta", "none", "Look something up.")
	c.must(second.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Found."}, nil)
	text, code = c.close("block:queen", top.Directive)
	if code != http.StatusOK || !strings.Contains(text, "and the 1 requested under it: 2 drones ended, 0 worktrees removed") {
		t.Fatalf("her close answered %d %q", code, text)
	}
	for _, block := range []string{top.RexBlock, second.RexBlock} {
		if !c.rex.isClosed(block) {
			t.Errorf("the tab %s is left", block)
		}
	}
	for _, id := range []string{top.Directive, second.Directive} {
		if d := c.directive(id); d.State != home.StateClosed {
			t.Errorf("%s is %s", id, d.State)
		}
	}
}

func TestPushAndPullRequest(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, c.work, "init", "-q", "--bare", remote)
	gitIn(t, c.work, "remote", "add", "origin", remote)
	gitIn(t, c.work, "push", "-q", "origin", "main")
	gh := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$0.args\"\necho https://example.test/pull/7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.srv.Gh = gh

	top := c.new(api.NewRequest{Workspace: "worktree"})
	d := c.directive(top.Directive)
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "push"}, nil); code != http.StatusConflict {
		t.Errorf("a push of nothing answered %d", code)
	}
	write(t, filepath.Join(d.Dir, "main.txt"), "two\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Change main")

	acted := c.act(top.RexBlock, api.ActRequest{Action: "push"})
	item := c.item(acted.Item)
	if item.Title != "push "+d.Branch+" to origin" || !strings.Contains(item.Draft, remote) || !strings.Contains(item.Draft, "Change main") {
		t.Errorf("the item is %+v", item)
	}
	// The remote does not have the branch, so the draft shows no changes.
	if item.Repo != d.Dir || item.Range != "" {
		t.Errorf("the changes are said to be in %q, of the commits %q", item.Repo, item.Range)
	}
	// What she accepts is the commit she was shown.
	gitIn(t, d.Dir, "commit", "-q", "--allow-empty", "-m", "One more")
	if _, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict {
		t.Fatalf("a push of more than she was shown answered %d", code)
	}
	if _, err := git(remote, "rev-parse", "--verify", "-q", "refs/heads/"+d.Branch); err == nil {
		t.Fatal("the branch was pushed all the same")
	}
	if item := c.item(acted.Item); !strings.Contains(item.Draft, "One more") {
		t.Errorf("the item does not show what would be pushed now:\n%s", item.Draft)
	}
	if text := c.accept(acted.Item); !strings.Contains(text, "Pushed: "+d.Branch+" is on origin") {
		t.Errorf("accept answered %q", text)
	}
	if got := gitIn(t, remote, "rev-parse", "refs/heads/"+d.Branch); got != gitIn(t, d.Dir, "rev-parse", "HEAD") {
		t.Errorf("the remote has %s", got)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "push"}, nil); code != http.StatusConflict {
		t.Errorf("a push of what is pushed answered %d", code)
	}

	// A pull request pushes first.
	write(t, filepath.Join(d.Dir, "main.txt"), "three\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Change it again")
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "pr"}, nil); code != http.StatusBadRequest {
		t.Errorf("a pull request without a title answered %d", code)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "pr", Title: "Change main\ndiff --git a/x b/x"}, nil); code != http.StatusBadRequest {
		t.Errorf("a pull request with a title of two lines answered %d", code)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "pr", Title: "Change main", Base: "main.\n\ndiff --git a/x b/x"}, nil); code != http.StatusBadRequest {
		t.Errorf("a pull request into a branch of two lines answered %d", code)
	}
	acted = c.act(top.RexBlock, api.ActRequest{Action: "pr", Title: "Change main", Body: "Two changes.", Draft: true})
	item = c.item(acted.Item)
	for _, want := range []string{"open a draft pull request into main", "Title: Change main", "Two changes.", "Change it again", "+three"} {
		if !strings.Contains(item.Draft, want) {
			t.Errorf("the draft lacks %q:\n%s", want, item.Draft)
		}
	}
	if want := "refs/remotes/origin/main..." + gitIn(t, d.Dir, "rev-parse", "HEAD"); item.Repo != d.Dir || item.Range != want {
		t.Errorf("the changes are said to be in %q, of the commits %q", item.Repo, item.Range)
	}
	if text := c.accept(acted.Item); !strings.Contains(text, "Pull request: https://example.test/pull/7") {
		t.Errorf("accept answered %q", text)
	}
	if got := gitIn(t, remote, "rev-parse", "refs/heads/"+d.Branch); got != gitIn(t, d.Dir, "rev-parse", "HEAD") {
		t.Errorf("the remote has %s", got)
	}
	args, _ := os.ReadFile(gh + ".args")
	if want := "pr\ncreate\n--head\n" + d.Branch + "\n--base\nmain\n--title\nChange main\n--body\nTwo changes.\n--draft\n"; string(args) != want {
		t.Errorf("gh was called with:\n%s", args)
	}

	// A pull request that cannot be opened leaves the push done.
	if err := os.WriteFile(gh, []byte("#!/bin/sh\necho 'no such repository' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, d.Dir, "commit", "-q", "--allow-empty", "-m", "A third")
	acted = c.act(top.RexBlock, api.ActRequest{Action: "pr", Title: "More"})
	c.endTurn(top.RexBlock)
	if text, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict {
		t.Errorf("a pull request that gh refused answered %d %q", code, text)
	}
	if got := gitIn(t, remote, "rev-parse", "refs/heads/"+d.Branch); got != gitIn(t, d.Dir, "rev-parse", "HEAD") {
		t.Errorf("the remote has %s", got)
	}
	mail := c.endTurn(top.RexBlock)
	if !strings.Contains(mail, "A part of it was done") || !strings.Contains(mail, "Pushed: "+d.Branch) || !strings.Contains(mail, "no such repository") || strings.Contains(mail, "nothing was done") {
		t.Errorf("the drone was told %q", mail)
	}
	if item := c.item(acted.Item); item.Verdict != store.VerdictFailed {
		t.Errorf("the item is %+v", item)
	}

	// From the branch it would go into, there is no pull request.
	queens := c.new(api.NewRequest{})
	if code := c.call(queens.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "pr", Title: "x"}, nil); code != http.StatusConflict {
		t.Errorf("a pull request from main into main answered %d", code)
	}
}

func TestQuestionsToTheQueen(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "none", "do it")

	asked := <-c.ask(top.RexBlock, "queen", "Postgres or SQLite?\nI recommend Postgres.")
	if asked.Item == 0 || asked.Answered {
		t.Fatalf("a question to the Queen answered %+v", asked)
	}
	if item := c.item(asked.Item); item.Kind != store.ItemQuestion || item.Title != "Postgres or SQLite?" || !strings.Contains(item.Body, "I recommend Postgres.") {
		t.Errorf("the item is %+v", item)
	}
	// What a requested drone cannot settle goes to its asker first.
	if code := c.call(child.RexBlock, "POST", "/v1/ask", api.AskRequest{Target: "queen", Text: "x"}, nil); code != http.StatusBadRequest {
		t.Errorf("a requested drone asking the Queen answered %d", code)
	}

	if text, code := c.answer(asked.Item, "", "Postgres."); code != http.StatusOK || !strings.Contains(text, "drone-1 gets it as mail") {
		t.Fatalf("her answer answered %d %q", code, text)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, fmt.Sprintf("the Queen answers item %d", asked.Item)) || !strings.Contains(mail, "Postgres.") {
		t.Errorf("the drone got %q", mail)
	}
	if words := c.file("directives", top.Directive, "directive.md"); !strings.Contains(words, "Queen to drone-1") || !strings.Contains(words, "Postgres.") {
		t.Errorf("her answer is not among her words:\n%s", words)
	}
	if item := c.item(asked.Item); item.Verdict != store.VerdictAnswered || item.Answer != "Postgres." {
		t.Errorf("the item after her answer: %+v", item)
	}

	// The Queen is the asker of a directive she started. An answer in the
	// terminal is hers too, and the drone closes the item.
	asked = <-c.ask(top.RexBlock, "asker", "Which port?")
	if asked.Item == 0 {
		t.Fatalf("a question to the asker of a top directive answered %+v", asked)
	}
	attached := c.prompt(top.RexBlock, "Use 8080.")
	if !strings.Contains(attached, fmt.Sprintf("open in her inbox as item %d: Which port?", asked.Item)) || !strings.Contains(attached, "borg settle N") {
		t.Errorf("her words in the terminal came with %q", attached)
	}
	if code := c.call(child.RexBlock, "POST", "/v1/settle", api.SettleRequest{ID: asked.Item}, nil); code != http.StatusForbidden {
		t.Errorf("another drone settling the question answered %d", code)
	}
	c.must(top.RexBlock, "POST", "/v1/settle", api.SettleRequest{ID: asked.Item, Text: "8080"}, nil)
	if item := c.item(asked.Item); item.Verdict != store.VerdictSettled || item.Answer != "8080" {
		t.Errorf("the item after it was settled: %+v", item)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/settle", api.SettleRequest{ID: asked.Item}, nil); code != http.StatusConflict {
		t.Errorf("settling it twice answered %d", code)
	}
	if attached := c.prompt(top.RexBlock, "Go on."); attached != "" {
		t.Errorf("with no question open her words came with %q", attached)
	}
	if code := c.call("block:queen", "POST", "/v1/inbox", api.InboxRequest{ID: 99}, nil); code != http.StatusNotFound {
		t.Errorf("an item that is not there answered %d", code)
	}
	var all api.Inbox
	c.must("block:queen", "POST", "/v1/inbox", api.InboxRequest{All: true}, &all)
	if len(c.items()) != 0 || len(all.Items) != 2 {
		t.Errorf("the inbox holds %d items in all", len(all.Items))
	}
}

func TestTheResultOfADirectiveWaitsInTheInbox(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{})
	var text api.Text
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped."}, &text)
	items := c.items()
	if len(items) != 1 || items[0].Kind != store.ItemResult || items[0].Body != "Shipped." || !strings.Contains(text.Text, fmt.Sprintf("item %d", items[0].ID)) {
		t.Fatalf("after the report the inbox holds %+v, and the drone heard %q", items, text.Text)
	}

	// What is missing goes to the drone, and the directive is open again.
	if text, code := c.answer(items[0].ID, "", "The tests are missing."); code != http.StatusOK || !strings.Contains(text, "is open again") {
		t.Fatalf("her words answered %d %q", code, text)
	}
	if d := c.directive(top.Directive); d.State != home.StateOpen {
		t.Errorf("the directive is %s", d.State)
	}
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "The tests are missing.") {
		t.Errorf("the drone got %q", mail)
	}

	// A later result replaces an earlier one, and her words in the
	// terminal take it back.
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped, with tests."}, nil)
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped, with tests and docs."}, nil)
	if items := c.items(); len(items) != 1 || items[0].Body != "Shipped, with tests and docs." {
		t.Fatalf("after two reports the inbox holds %+v", items)
	}
	c.prompt(top.RexBlock, "One more thing.")
	if items := c.items(); len(items) != 0 {
		t.Fatalf("after her words the inbox holds %+v", items)
	}

	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "All of it."}, nil)
	result := c.items()[0]
	if _, code := c.answer(result.ID, "", ""); code != http.StatusBadRequest {
		t.Errorf("an empty answer to a result answered %d", code)
	}
	if text, code := c.answer(result.ID, "accept", ""); code != http.StatusOK || !strings.Contains(text, "Closed "+top.Directive) {
		t.Fatalf("accept answered %d %q", code, text)
	}
	if d := c.directive(top.Directive); d.State != home.StateClosed {
		t.Errorf("the directive is %s", d.State)
	}
	if c.live("drone-1") || !c.rex.isClosed(top.RexBlock) {
		t.Error("the drone of an accepted directive is left")
	}
	if item := c.item(result.ID); item.Verdict != store.VerdictAccepted {
		t.Errorf("the item is %+v", item)
	}
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record, "Closed by the Queen.") {
		t.Errorf("the record does not say who closed it:\n%s", record)
	}
}

func TestADroneTheQueenSpeaksToAfterItsReportIsToldToReportAgain(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{})
	asked := <-c.ask(top.RexBlock, "queen", "Is the notice in the right place?")
	if asked.Item == 0 {
		t.Fatalf("the question answered %+v", asked)
	}
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped."}, nil)
	result := c.items()[1]

	// Her answer to what it asked before its report is her word to it.
	if _, code := c.answer(asked.Item, "", "Looks good."); code != http.StatusOK {
		t.Fatalf("her answer answered %d", code)
	}
	if d := c.directive(top.Directive); d.State != home.StateOpen {
		t.Errorf("the directive is %s", d.State)
	}
	if item := c.item(result.ID); item.Verdict != store.VerdictMoot {
		t.Errorf("the result is %+v", item)
	}
	mail := c.endTurn(top.RexBlock)
	if !strings.Contains(mail, "Looks good.") ||
		!strings.Contains(mail, "--- from the vinculum\n\nThe Queen's words came after your report, so your directive is open again, and nothing closes it until you report again.") ||
		strings.Index(mail, "Looks good.") > strings.Index(mail, "from the vinculum") {
		t.Errorf("the drone got %q", mail)
	}
	if record := c.file("directives", top.Directive, "record.md"); !strings.Contains(record,
		"The Queen's words to drone-1 came after the report, so the directive is open again until its drone reports again. Its result is out of her inbox.") {
		t.Errorf("the record does not say why it is open:\n%s", record)
	}

	// Her words in its terminal tell it the same.
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped, as it was."}, nil)
	if attached := c.prompt(top.RexBlock, "Why is it blue?"); !strings.Contains(attached, "run `borg report`, also when your earlier report still stands") {
		t.Errorf("her words came with %q", attached)
	}
	if attached := c.prompt(top.RexBlock, "And green?"); strings.Contains(attached, "borg report") {
		t.Errorf("her words to an open directive came with %q", attached)
	}
}

func TestADirectiveWhoseDroneIsGoneIsInTheInbox(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	ctx := context.Background()
	reconcile := func() {
		t.Helper()
		if err := c.srv.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(directive string) []api.Item {
		t.Helper()
		var out []api.Item
		for _, i := range c.items() {
			if i.Kind == store.ItemGone && i.Directive == directive {
				out = append(out, i)
			}
		}
		return out
	}
	top := c.newDirective("work")
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	done := c.newDirective("done")
	c.must(done.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Done."}, nil)

	// A requested directive's drone answers to its asker, and a result
	// waits for her already.
	c.rex.Close(ctx, "", child.RexBlock)
	c.rex.Close(ctx, "", done.RexBlock)
	reconcile()
	if items := c.items(); len(items) != 1 || items[0].Kind != store.ItemResult {
		t.Fatalf("the inbox holds %+v", items)
	}

	// A body that answers a question of the drone holds nothing.
	c.srv.AskWait = 20 * time.Millisecond
	<-c.ask(top.RexBlock, "beta", "Anyone there?")
	eventually(t, "the body answers for top", func() bool {
		drones, _ := c.srv.Store.Drones(true)
		return slices.ContainsFunc(drones, func(d store.Drone) bool { return d.Directive == top.Directive && d.Question != 0 })
	})
	c.rex.Close(ctx, "", top.RexBlock)
	reconcile()
	reconcile()
	items := gone(top.Directive)
	if len(items) != 1 || items[0].Title != "no drone works on "+top.Directive+": drone-1 ended, its terminal is gone" {
		t.Fatalf("the inbox holds %+v", c.items())
	}
	if body := c.item(items[0].ID).Body; !strings.Contains(body, "`borg handover "+top.Directive+"` gives it a fresh drone") {
		t.Errorf("the notice says %q", body)
	}

	// A fresh drone takes it away, and closing the directive does.
	var fresh api.Started
	c.must("block:queen", "POST", "/v1/handover", api.HandoverRequest{Directive: top.Directive}, &fresh)
	if items := gone(top.Directive); len(items) != 0 {
		t.Errorf("after a fresh drone the inbox holds %+v", items)
	}
	c.rex.Close(ctx, "", fresh.RexBlock)
	reconcile()
	if items := gone(top.Directive); len(items) != 1 || items[0].Title != "no drone works on "+top.Directive+": "+fresh.Drone+" ended, its terminal is gone" {
		t.Fatalf("after the fresh drone the inbox holds %+v", c.items())
	}
	c.must("block:queen", "POST", "/v1/close", api.CloseRequest{Directive: child.Directive}, nil)
	c.must("block:queen", "POST", "/v1/close", api.CloseRequest{Directive: top.Directive}, nil)
	if items := gone(top.Directive); len(items) != 0 {
		t.Errorf("after the close the inbox holds %+v", items)
	}

	// A directive whose drone is gone, opened again by her words.
	again := c.new(api.NewRequest{})
	asked := <-c.ask(again.RexBlock, "queen", "Which port?")
	c.must(again.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Shipped."}, nil)
	c.rex.Close(ctx, "", again.RexBlock)
	reconcile()
	if items := gone(again.Directive); len(items) != 0 {
		t.Fatalf("a directive whose result waits is in the inbox as gone: %+v", items)
	}
	c.answer(asked.Item, "", "8080")
	if items := gone(again.Directive); len(items) != 1 || items[0].Title != "no drone works on "+again.Directive+": "+again.Drone+" ended, its terminal is gone" {
		t.Errorf("after her answer the inbox holds %+v", c.items())
	}
}

func TestTheRecordOfADirectiveTellsWhatHappened(t *testing.T) {
	c := newCube(t)
	advance := c.clock()
	top := c.new(api.NewRequest{Words: "Make it blue."})
	advance(time.Minute)
	asked := <-c.ask(top.RexBlock, "queen", "Which blue?")
	advance(time.Minute)
	c.answer(asked.Item, "", "Navy.")
	advance(time.Minute)
	c.must(top.RexBlock, "POST", "/v1/note", api.NoteRequest{Kind: "decision", Text: "Navy, as she said."}, nil)
	advance(time.Minute)
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "It is navy."}, nil)
	advance(time.Minute)
	c.prompt(top.RexBlock, "Why navy?")
	if code := c.call(top.RexBlock, "POST", "/v1/record", api.RecordRequest{Directive: top.Directive}, nil); code != http.StatusForbidden {
		t.Errorf("a drone asking for a record answered %d", code)
	}
	advance(time.Minute)
	c.rex.Close(context.Background(), "", top.RexBlock)
	if err := c.srv.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}

	var r api.Record
	c.must("block:queen", "POST", "/v1/record", api.RecordRequest{Directive: top.Directive}, &r)
	if r.Directive != top.Directive || r.State != home.StateOpen {
		t.Errorf("the record is of %s, %s", r.Directive, r.State)
	}
	var got []string
	for _, e := range r.Entries {
		line := e.Who + " " + e.Kind + ": " + e.Text
		if e.Item != nil {
			line += fmt.Sprintf(" (item %d, %s, %s %s)", e.Item.ID, e.Item.Kind, e.Item.Verdict, e.Item.Answer)
		}
		got = append(got, line)
	}
	want := []string{
		"Queen words: Make it blue.",
		"drone-1 started: claude, opus, l, high",
		"drone-1 item: Which blue? (item 1, question, answered Navy.)",
		"Queen to drone-1 words: Navy.",
		"drone-1 decision: Navy, as she said.",
		"drone-1 report: It is navy.",
		"drone-1 item:  (item 2, result, moot the Queen spoke to its drone)",
		"Queen to drone-1 words: Why navy?",
		"vinculum open again: The Queen's words to drone-1 came after the report, so the directive is open again until its drone reports again. Its result is out of her inbox.",
		"drone-1 ended: its terminal is gone",
		"drone-1 item:  (item 3, gone,  )",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the record holds\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if code := c.call("block:queen", "POST", "/v1/record", api.RecordRequest{Directive: "nothing"}, nil); code != http.StatusNotFound {
		t.Errorf("the record of no directive answered %d", code)
	}
}

func TestADroneThatWaitsForAPersonIsInTheInbox(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{})
	ctx := context.Background()
	c.srv.watchBlocked(ctx)
	if items := c.items(); len(items) != 0 {
		t.Fatalf("a drone at rest is in the inbox: %+v", items)
	}
	c.rex.setState(top.RexBlock, rex.StatusBlocked)
	c.srv.watchBlocked(ctx)
	c.srv.watchBlocked(ctx)
	items := c.items()
	if len(items) != 1 || items[0].Kind != store.ItemBlocked || items[0].Drone != "drone-1" {
		t.Fatalf("a blocked drone gives %+v", items)
	}
	c.rex.setState(top.RexBlock, rex.StatusWorking)
	c.srv.watchBlocked(ctx)
	if items := c.items(); len(items) != 0 {
		t.Errorf("a drone that goes on is still in the inbox: %+v", items)
	}

	// A notice goes with its drone, or when she closes it.
	c.rex.setState(top.RexBlock, rex.StatusBlocked)
	c.srv.watchBlocked(ctx)
	if _, code := c.answer(c.items()[0].ID, "refuse", ""); code != http.StatusBadRequest {
		t.Errorf("refusing a notice answered %d", code)
	}
	if _, code := c.answer(c.items()[0].ID, "", ""); code != http.StatusOK || len(c.items()) != 0 {
		t.Errorf("closing a notice answered %d", code)
	}
	c.srv.watchBlocked(ctx)
	drone, _ := c.srv.Store.Drone("drone-1")
	c.srv.end(drone, "its terminal is gone")
	if items := c.items(); len(items) != 0 {
		t.Errorf("a drone that ended is still in the inbox: %+v", items)
	}
	// What was read of the terminal before the drone ended raises nothing.
	c.srv.notice(store.ItemBlocked, drone.Directive, drone.Designation, "waits", "", func() bool { return false })
	if items := c.items(); len(items) != 0 {
		t.Errorf("a state that is over is in the inbox: %+v", items)
	}
}

func TestAnErrorOfADronesHarnessReachesWhoeverItAnswersTo(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	ctx := context.Background()
	fail := func(block, says string) {
		c.rex.mu.Lock()
		c.rex.says = map[string]string{block: says}
		c.rex.mu.Unlock()
		c.rex.setState(block, rex.StatusError)
		c.srv.watchBlocked(ctx)
		c.srv.watchBlocked(ctx)
	}
	goOn := func(block string) {
		c.rex.setState(block, rex.StatusWorking)
		c.srv.watchBlocked(ctx)
	}

	// A requested drone: its asker is told once, and nothing waits for the Queen.
	fail(child.RexBlock, "the model is not offered")
	if n := c.waiting(top.Directive); n != 1 {
		t.Fatalf("%d mails wait for the asker", n)
	}
	want := "The harness of alpha-2, the drone of your request " + child.Directive + ", reported an error. It says: the model is not offered " +
		"In that state a drone is not woken for its mail, and it may not go on by itself. " +
		"What went wrong shows in its terminal, where only the Queen can look. " +
		"Close the request with `borg close " + child.Directive + "` and request the work again, or tell whoever you answer to that it waits."
	if mail := c.endTurn(top.RexBlock); !strings.Contains(mail, "what became of your request\n\n"+want) {
		t.Errorf("the asker was told %q", mail)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("an error of a requested drone is in the inbox: %+v", items)
	}

	// An error that comes up again is told again, but not of a body that has handed over.
	goOn(child.RexBlock)
	fail(child.RexBlock, "")
	if n := c.waiting(top.Directive); n != 1 {
		t.Errorf("%d mails wait for the asker after a second error", n)
	}
	goOn(child.RexBlock)
	if err := c.srv.Store.SetActivity("alpha-2", store.ActivityRetiring); err != nil {
		t.Fatal(err)
	}
	fail(child.RexBlock, "")
	if n := c.waiting(top.Directive); n != 1 {
		t.Errorf("%d mails wait for the asker after an error of a body that has handed over", n)
	}

	// A drone the Queen started is in her inbox, until she closes the item
	// or the drone goes on.
	const title = "the harness of drone-1 reported an error"
	fail(top.RexBlock, "")
	items := c.items()
	if len(items) != 1 || items[0].Kind != store.ItemBlocked || items[0].Drone != "drone-1" || items[0].Title != title ||
		items[0].Body != "Its terminal shows what went wrong. In that state the drone is not woken for its mail, and it may not go on until someone prompts it there." {
		t.Fatalf("an error of the Queen's drone gives %+v", items)
	}
	// A vinculum that starts anew finds the item and leaves it.
	c.stop()
	c.start()
	c.srv.watchBlocked(ctx)
	if again := c.items(); len(again) != 1 || again[0].ID != items[0].ID {
		t.Fatalf("after a restart the inbox holds %+v", again)
	}
	if _, code := c.answer(items[0].ID, "", ""); code != http.StatusOK {
		t.Fatalf("closing the item answered %d", code)
	}
	c.srv.watchBlocked(ctx)
	if items := c.items(); len(items) != 0 {
		t.Errorf("an item she closed is back while the error stands: %+v", items)
	}
	goOn(top.RexBlock)
	fail(top.RexBlock, "")
	if items := c.items(); len(items) != 1 {
		t.Fatalf("a second error of the Queen's drone gives %+v", items)
	}
	goOn(top.RexBlock)
	if items := c.items(); len(items) != 0 {
		t.Errorf("a drone that goes on is still in the inbox: %+v", items)
	}

	// The item says what the drone waits for now.
	c.rex.setState(top.RexBlock, rex.StatusBlocked)
	c.srv.watchBlocked(ctx)
	fail(top.RexBlock, "")
	if items := c.items(); len(items) != 1 || items[0].Title != title {
		t.Errorf("a blocked drone whose harness then fails gives %+v", items)
	}
	c.rex.setState(top.RexBlock, rex.StatusBlocked)
	c.srv.watchBlocked(ctx)
	if items := c.items(); len(items) != 1 || !strings.Contains(items[0].Title, "waits for you in its terminal") {
		t.Errorf("a failed drone that then waits for a person gives %+v", items)
	}
}

func TestAQuestionIsAnsweredForABodyWhoseHarnessFails(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.newDirective("work")
	answer := c.ask(top.RexBlock, "alpha", "Anyone there?")
	eventually(t, "the body is known by its block", func() bool { return c.rex.blockOf("alpha-2") != "" })

	body := c.rex.blockOf("alpha-2")
	c.rex.setState(body, rex.StatusError)
	c.srv.watchBlocked(context.Background())
	if a := <-answer; !a.Answered || !strings.Contains(a.Answer, "No answer: alpha-2 got an error from its harness.") {
		t.Errorf("ask returned %+v", a)
	}
	if items := c.items(); len(items) != 0 {
		t.Errorf("the error of a body that answers a question is in the inbox: %+v", items)
	}
	eventually(t, "the body's tab closes", func() bool { return c.rex.isClosed(body) })
}

func TestToolCalls(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "none", "do it")
	for _, command := range []string{
		"git commit --no-verify -m quick",
		"cd /repo && git push --no-verify",
		"gh pr create --title x",
		"gh api -X DELETE repos/o/r/git/refs/heads/b",
	} {
		if why := c.tool(top.RexBlock, command); !strings.Contains(why, "Refused by the vinculum") {
			t.Errorf("%q was let through: %q", command, why)
		}
	}
	for _, command := range []string{"git status", "git commit -m 'the --no-verify flag'", "go test ./...", "curl -s localhost:8080/health"} {
		if why := c.tool(top.RexBlock, command); why != "" {
			t.Errorf("%q was refused: %s", command, why)
		}
	}
	if drone, _ := c.srv.Store.Drone("drone-1"); drone.Outside != "" {
		t.Fatalf("a session that read nothing from outside is marked: %q", drone.Outside)
	}

	// Reading the web marks a session, with the first thing it read.
	if why := c.tool(top.RexBlock, "gh issue view 12 --repo o/r"); why != "" {
		t.Errorf("reading an issue was refused: %s", why)
	}
	c.tool(top.RexBlock, "curl https://example.com/second")
	if drone, _ := c.srv.Store.Drone("drone-1"); !strings.Contains(drone.Outside, "gh issue view 12") {
		t.Errorf("drone-1 is marked with %q", drone.Outside)
	}
	c.hook(child.RexBlock, "tool", `{"tool_name":"WebFetch","tool_input":{"url":"https://example.com/docs"}}`)
	if drone, _ := c.srv.Store.Drone("alpha-2"); drone.Outside != "WebFetch https://example.com/docs" {
		t.Errorf("alpha-2 is marked with %q", drone.Outside)
	}
	// A hook in a terminal that is no drone refuses nothing.
	if out := c.hook("block:someone-else", "tool", `{"tool_name":"Bash","tool_input":{"command":"gh pr create"}}`); out != "" {
		t.Errorf("a tool hook outside a drone printed %q", out)
	}

	// A body that takes the directive over starts with a session of its own.
	var fresh api.Started
	c.must(top.RexBlock, "POST", "/v1/handover", api.HandoverRequest{}, &fresh)
	if drone, _ := c.srv.Store.Drone(fresh.Drone); drone.Outside != "" {
		t.Errorf("the fresh body is marked with %q", drone.Outside)
	}
}

func TestGrants(t *testing.T) {
	c := newCube(t)
	c.area("alpha", "description = \"The alpha service\"\ngrants = [\"commit\"]", "")
	c.work = project(t)
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "shared", "Change main.txt.")
	grant := func(req api.GrantRequest) (string, int) {
		t.Helper()
		var out api.Text
		code := c.call("block:queen", "POST", "/v1/grant", req, &out)
		return out.Text, code
	}

	if text, _ := grant(api.GrantRequest{Directive: top.Directive}); !strings.Contains(text, "no grants") {
		t.Errorf("a directive without grants shows %q", text)
	}
	if text, code := grant(api.GrantRequest{Directive: top.Directive, Add: []string{"push", "run:  make test ", "push"}}); code != http.StatusOK || !strings.HasSuffix(text, "granted: push, run:make test") {
		t.Errorf("granting answered %d %q", code, text)
	}
	if d := c.directive(top.Directive); len(d.Grants) != 2 {
		t.Errorf("the directive holds %v", d.Grants)
	}
	if text, _ := grant(api.GrantRequest{Directive: top.Directive, Revoke: []string{"push"}}); !strings.HasSuffix(text, "granted: run:make test") {
		t.Errorf("revoking answered %q", text)
	}
	for name, req := range map[string]api.GrantRequest{
		"an unknown grant":      {Directive: top.Directive, Add: []string{"deploy"}},
		"a run without a line":  {Directive: top.Directive, Add: []string{"run"}},
		"a requested directive": {Directive: child.Directive, Add: []string{"push"}},
	} {
		if _, code := grant(req); code != http.StatusBadRequest {
			t.Errorf("%s: answered %d", name, code)
		}
	}
	if code := c.call(top.RexBlock, "POST", "/v1/grant", api.GrantRequest{Directive: top.Directive, Add: []string{"push"}}, nil); code != http.StatusForbidden {
		t.Errorf("a drone granting itself something answered %d", code)
	}
	if code := c.call("block:queen", "POST", "/v1/new", api.NewRequest{Words: "x", Dir: c.work, Grants: []string{"everything"}}, nil); code != http.StatusBadRequest {
		t.Errorf("a new directive with an unknown grant answered %d", code)
	}

	// What an area's rules grant holds for its drones, and what the Queen
	// granted the directive holds for everything under it.
	main := filepath.Join(c.work, "main.txt")
	write(t, main, "two\n")
	if acted := c.act(child.RexBlock, api.ActRequest{Action: "commit", Message: "By alpha", Files: []string{main}}); !acted.Done {
		t.Errorf("a commit under the area's grant answered %+v", acted)
	}
	write(t, main, "three\n")
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "commit", Message: "By the top drone", Files: []string{main}}); acted.Done {
		t.Errorf("the area's grant held outside the area: %+v", acted)
	}
	if acted := c.act(child.RexBlock, api.ActRequest{Action: "run", Command: "make test"}); !acted.Done {
		t.Errorf("the directive's grant did not hold for a request under it: %+v", acted)
	}
	if brief := c.brief(child.RexBlock); !strings.Contains(brief, "She has granted for this work: run:make test, commit.") ||
		!strings.Contains(brief, "borg act commit -m MESSAGE FILE…") {
		t.Errorf("the brief of the requested drone:\n%s", brief)
	}
}

func TestALandingUnderAGrantAndADraftThatChanged(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	top := c.new(api.NewRequest{Workspace: "worktree", Grants: []string{"land"}})
	d := c.directive(top.Directive)
	write(t, filepath.Join(d.Dir, "main.txt"), "two\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Change main")
	if acted := c.act(top.RexBlock, api.ActRequest{Action: "land"}); !acted.Done || !strings.Contains(acted.Text, "Granted and done. Landed: "+d.Branch) {
		t.Fatalf("a granted landing answered %+v", acted)
	}
	if log := gitIn(t, c.work, "log", "--format=%s", "-1", "main"); log != "Change main" {
		t.Errorf("main is at %q", log)
	}

	// What she accepts is the commit she was shown.
	c.must("block:queen", "POST", "/v1/grant", api.GrantRequest{Directive: d.ID, Revoke: []string{"land"}}, nil)
	write(t, filepath.Join(d.Dir, "main.txt"), "three\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Third")
	acted := c.act(top.RexBlock, api.ActRequest{Action: "land"})
	write(t, filepath.Join(d.Dir, "more.txt"), "more\n")
	gitIn(t, d.Dir, "add", "-A")
	gitIn(t, d.Dir, "commit", "-q", "-m", "And more")
	if _, code := c.answer(acted.Item, "accept", ""); code != http.StatusConflict {
		t.Fatalf("landing more than she was shown answered %d", code)
	}
	if log := gitIn(t, c.work, "log", "--format=%s", "-1", "main"); log != "Change main" {
		t.Fatalf("main moved to %q", log)
	}
	if item := c.item(acted.Item); !item.Closed.IsZero() || !strings.Contains(item.Draft, "And more") || !strings.Contains(item.Draft, "+more") {
		t.Fatalf("the item does not show what would land now: %+v", item)
	}
	c.accept(acted.Item)
	if log := gitIn(t, c.work, "log", "--format=%s", "-1", "main"); log != "And more" {
		t.Errorf("main is at %q", log)
	}

	// A branch that moved on in her tree is merged, with her message.
	write(t, filepath.Join(c.work, "hers.txt"), "hers\n")
	gitIn(t, c.work, "add", "-A")
	gitIn(t, c.work, "commit", "-q", "-m", "Hers")
	write(t, filepath.Join(d.Dir, "main.txt"), "four\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Fourth")
	c.accept(c.act(top.RexBlock, api.ActRequest{Action: "land"}).Item)
	if subject := gitIn(t, c.work, "log", "--format=%s", "-1", "main"); subject != "Merge branch '"+d.Branch+"'" {
		t.Errorf("the merge commit says %q", subject)
	}
}

// merging starts a merge in dir that stops at a conflict in main.txt.
func merging(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "branch", "side")
	write(t, filepath.Join(dir, "main.txt"), "mine\n")
	gitIn(t, dir, "commit", "-q", "-am", "Mine")
	gitIn(t, dir, "checkout", "-q", "side")
	write(t, filepath.Join(dir, "main.txt"), "theirs\n")
	gitIn(t, dir, "commit", "-q", "-am", "Theirs")
	gitIn(t, dir, "checkout", "-q", "main")
	if _, err := git(dir, "merge", "side"); err == nil {
		t.Fatal("the merge met no conflict")
	}
	if underway(dir) != "a merge" {
		t.Fatalf("under way in %s: %q", dir, underway(dir))
	}
}

func TestAMergeOfTheQueensIsLeftAlone(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	write(t, filepath.Join(c.work, "other.txt"), "one\n")
	gitIn(t, c.work, "add", "-A")
	gitIn(t, c.work, "commit", "-q", "-m", "Other")
	shared := c.new(api.NewRequest{Name: "shared"})
	top := c.new(api.NewRequest{Name: "own", Workspace: "worktree"})
	d := c.directive(top.Directive)
	write(t, filepath.Join(d.Dir, "other.txt"), "two\n")
	gitIn(t, d.Dir, "commit", "-q", "-am", "Change other")
	// She was shown the landing before her merge began.
	landing := c.act(top.RexBlock, api.ActRequest{Action: "land"})

	merging(t, c.work)
	resolved := "resolved by hand\n"
	write(t, filepath.Join(c.work, "main.txt"), resolved)

	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land"}, nil); code != http.StatusConflict {
		t.Errorf("landing during her merge answered %d", code)
	}
	if code := c.call(shared.RexBlock, "POST", "/v1/act", api.ActRequest{
		Action: "commit", Message: "m", Files: []string{filepath.Join(c.work, "main.txt")},
	}, nil); code != http.StatusConflict {
		t.Errorf("a commit during her merge answered %d", code)
	}
	if _, code := c.answer(landing.Item, "accept", ""); code != http.StatusConflict {
		t.Errorf("accepting a landing during her merge answered %d", code)
	}
	if item := c.item(landing.Item); item.Verdict != store.VerdictFailed || !strings.Contains(item.Answer, "a merge is under way") {
		t.Errorf("the item is %+v", item)
	}
	if got, _ := os.ReadFile(filepath.Join(c.work, "main.txt")); underway(c.work) != "a merge" || string(got) != resolved {
		t.Fatalf("her merge is gone: under way %q, main.txt %q", underway(c.work), got)
	}

	gitIn(t, c.work, "commit", "-q", "-am", "Merged")
	c.accept(c.act(top.RexBlock, api.ActRequest{Action: "land"}).Item)
	if got, _ := os.ReadFile(filepath.Join(c.work, "other.txt")); string(got) != "two\n" {
		t.Errorf("other.txt holds %q", got)
	}
}

func TestAWorktreeThatCannotBeMadeTakesNothingWithIt(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	// A branch of the name the directive would get, with work of its own.
	branch := "borg/" + c.srv.now().Format("2006-01-02") + "-taken"
	gitIn(t, c.work, "checkout", "-q", "-b", branch)
	gitIn(t, c.work, "commit", "-q", "--allow-empty", "-m", "Hers")
	gitIn(t, c.work, "checkout", "-q", "main")

	code := c.call("block:queen", "POST", "/v1/new", api.NewRequest{Dir: c.work, Words: "work", Name: "taken", Workspace: "worktree"}, nil)
	if code == http.StatusOK {
		t.Fatal("a worktree was made on a branch that exists")
	}
	if subject := gitIn(t, c.work, "log", "--format=%s", "-1", branch); subject != "Hers" {
		t.Errorf("the branch is at %q", subject)
	}
	if len(c.rex.started) != 0 {
		t.Errorf("%d drones were started", len(c.rex.started))
	}
}

func TestClosingKeepsWhatGitWouldNotShow(t *testing.T) {
	c := newCube(t)
	c.work = project(t)
	gitIn(t, c.work, "config", "status.showUntrackedFiles", "no")
	top := c.new(api.NewRequest{Workspace: "worktree"})
	d := c.directive(top.Directive)

	// A file git is told not to list.
	notes := filepath.Join(d.Dir, "notes.txt")
	write(t, notes, "not committed\n")
	if text, code := c.close("block:queen", d.ID); code != http.StatusConflict {
		t.Fatalf("closing with a file that is not committed answered %d %q", code, text)
	}
	if code := c.call(top.RexBlock, "POST", "/v1/act", api.ActRequest{Action: "land"}, nil); code != http.StatusConflict {
		t.Errorf("landing with a file that is not committed answered %d", code)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Fatalf("the file is gone: %v", err)
	}
	os.Remove(notes)

	// A commit made with no branch checked out.
	gitIn(t, d.Dir, "checkout", "-q", "--detach")
	gitIn(t, d.Dir, "commit", "-q", "--allow-empty", "-m", "On no branch")
	at := gitIn(t, d.Dir, "rev-parse", "HEAD")
	if _, code := c.close("block:queen", d.ID); code != http.StatusConflict {
		t.Fatalf("closing with a commit on no branch answered %d", code)
	}
	if _, err := os.Stat(d.Dir); err != nil {
		t.Fatalf("the worktree is gone: %v", err)
	}
	gitIn(t, d.Dir, "checkout", "-q", "-B", d.Branch)
	gitIn(t, c.work, "merge", "-q", d.Branch)
	if _, code := c.close("block:queen", d.ID); code != http.StatusOK {
		t.Fatalf("closing what has landed answered %d", code)
	}
	if _, err := git(c.work, "merge-base", "--is-ancestor", at, "main"); err != nil {
		t.Error("the commit is not part of main")
	}
}

func TestAnItemIsAnsweredOnce(t *testing.T) {
	c := newCube(t)
	top := c.new(api.NewRequest{})
	acted := c.act(top.RexBlock, api.ActRequest{Action: "run", Command: "echo ran >> ran"})

	answers := func(id int64) (ok int) {
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Go(func() {
				codes[i] = c.call("block:queen", "POST", "/v1/answer", api.AnswerRequest{ID: id, Verdict: "accept"}, nil)
			})
		}
		wg.Wait()
		c.srv.background.Wait()
		for _, code := range codes {
			if code == http.StatusOK {
				ok++
			}
		}
		return ok
	}
	if ok := answers(acted.Item); ok != 1 {
		t.Errorf("%d of her answers were taken", ok)
	}
	if ran, _ := os.ReadFile(filepath.Join(c.work, "ran")); string(ran) != "ran\n" {
		t.Errorf("the command ran %d times", strings.Count(string(ran), "ran"))
	}
	if mail := c.endTurn(top.RexBlock); strings.Count(mail, "The Queen accepted") != 1 {
		t.Errorf("the drone was told:\n%s", mail)
	}

	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Done."}, nil)
	answers(c.items()[0].ID)
	if d := c.directive(top.Directive); d.State != home.StateClosed {
		t.Errorf("the directive is %s", d.State)
	}
	if record := c.file("directives", top.Directive, "record.md"); strings.Count(record, "Closed by the Queen.") != 1 {
		t.Errorf("the record:\n%s", record)
	}
}

func TestAClosingThatFailsPartwayIsTriedAgain(t *testing.T) {
	c := newCube(t)
	c.twoAreas()
	top := c.new(api.NewRequest{})
	child := c.request(top.RexBlock, "alpha", "none", "Look something up.")
	c.must(child.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Found."}, nil)
	c.must(top.RexBlock, "POST", "/v1/report", api.ReportRequest{Text: "Done."}, nil)
	result := c.items()[0]

	c.rex.fail(&c.rex.failClose, errors.New("rex is away"))
	if _, code := c.answer(result.ID, "accept", ""); code == http.StatusOK {
		t.Fatal("a closing that could not end the drones answered 200")
	}
	if d := c.directive(top.Directive); d.State == home.StateClosed {
		t.Error("the directive is closed with its drones left")
	}
	if item := c.item(result.ID); item.Verdict != store.VerdictAccepted {
		t.Errorf("the item is %+v", item)
	}
	c.rex.fail(&c.rex.failClose, nil)
	if text, code := c.close("block:queen", top.Directive); code != http.StatusOK || !strings.Contains(text, "Closed "+top.Directive) {
		t.Fatalf("closing again answered %d %q", code, text)
	}
	for _, id := range []string{top.Directive, child.Directive} {
		if d := c.directive(id); d.State != home.StateClosed {
			t.Errorf("%s is %s", id, d.State)
		}
	}
	for _, block := range []string{top.RexBlock, child.RexBlock} {
		if !c.rex.isClosed(block) {
			t.Errorf("the tab %s is left", block)
		}
	}
}

func TestTheRepositoryAPullRequestGoesTo(t *testing.T) {
	for address, want := range map[string]string{
		"git@github.com:queen/cube.git":            "queen/cube",
		"https://github.com/queen/cube":            "queen/cube",
		"https://token@github.com/queen/cube.git/": "queen/cube",
		"ssh://git@github.com:22/queen/cube.git":   "queen/cube",
		"git@git.example.com:queen/cube.git":       "git.example.com/queen/cube",
		"https://git.example.com/a/b/c.git":        "",
		"/srv/git/cube.git":                        "",
		"../cube.git":                              "",
		"file:///srv/git/queen/cube.git":           "",
		"":                                         "",
	} {
		if got := ghRepo(address); got != want {
			t.Errorf("ghRepo(%q) = %q, want %q", address, got, want)
		}
	}
}
