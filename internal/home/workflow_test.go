package home

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAWorkflowIsItsFileOrTheOneBuiltIn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WorkflowsDir)
	write := func(name, content string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Two are built in, also where there is no directory for files.
	for _, in := range []string{"", dir} {
		talk, err := ReadWorkflow(in, WorkflowTalk)
		if err != nil || talk.Name != "talk" || talk.Questions != QuestionsReply || !talk.Plan || !strings.HasPrefix(talk.Body, "Talk the work through with the Queen before you build.") {
			t.Errorf("talk in %q is %+v, %v", in, talk, err)
		}
		auto, err := ReadWorkflow(in, WorkflowAuto)
		if err != nil || auto.Questions != QuestionsInbox || auto.Plan || !strings.HasPrefix(auto.Body, "Go ahead with what the Queen's words ask for") {
			t.Errorf("auto in %q is %+v, %v", in, auto, err)
		}
		if names, err := Workflows(in); err != nil || !slices.Equal(names, []string{"auto", "talk"}) {
			t.Errorf("the workflows in %q are %v, %v", in, names, err)
		}
	}

	// A file is a workflow of its name, and takes the place of one that is
	// built in. A header that leaves questions out sends them to the inbox,
	// and one that leaves the plan out has none accepted.
	write("careful.md", "+++\n+++\n\nPlan on paper first.\n\n- Then ask.\n")
	write("talk.md", "+++\nquestions = \"reply\"\nplan = true\nreviews = [\"other\", \"claude:l\"]\n+++\nJust talk.\n")
	write("notes.txt", "no workflow")
	write("Not A Name.md", "no workflow")
	if w, err := ReadWorkflow(dir, "careful"); err != nil || !reflect.DeepEqual(w, Workflow{Name: "careful", Questions: QuestionsInbox, Body: "Plan on paper first.\n\n- Then ask."}) {
		t.Errorf("careful is %+v, %v", w, err)
	}
	if w, err := ReadWorkflow(dir, "talk"); err != nil ||
		!reflect.DeepEqual(w, Workflow{Name: "talk", Questions: QuestionsReply, Plan: true, Reviews: []string{"other", "claude:l"}, Body: "Just talk."}) {
		t.Errorf("talk with a file is %+v, %v", w, err)
	}
	if names, err := Workflows(dir); err != nil || !slices.Equal(names, []string{"auto", "careful", "talk"}) {
		t.Errorf("the workflows are %v, %v", names, err)
	}

	// What a workflow's file is written as, is read back as that workflow.
	for _, w := range BuiltInWorkflows() {
		path := write("copy.md", WorkflowFile(w))
		got, err := ReadWorkflow(dir, "copy")
		if w.Name = "copy"; err != nil || !reflect.DeepEqual(got, w) {
			t.Errorf("%s was read back as %+v, %v", path, got, err)
		}
		os.Remove(path)
	}

	// A workflow that is not there, and a file that cannot be read, are
	// errors that say what is wrong.
	for name, want := range map[string]string{
		"none-such":  "there is no workflow none-such: there are auto, careful, talk. A workflow of your own is a file NAME.md in " + dir,
		"Not A Name": `the workflow name "Not A Name" is not lower-case words joined by hyphens`,
		"":           `the workflow name "" is not lower-case words joined by hyphens`,
	} {
		if _, err := ReadWorkflow(dir, name); err == nil || err.Error() != want {
			t.Errorf("the workflow %q: %v\nwant: %s", name, err, want)
		}
	}
	if _, err := ReadWorkflow("", "careful"); err == nil ||
		err.Error() != "there is no workflow careful: there are auto, talk. A workflow of your own is a file NAME.md in the workflows directory of borg's config directory" {
		t.Errorf("a workflow with no directory for files: %v", err)
	}
	for content, want := range map[string]string{
		"Just prose.\n":                               "no +++ header",
		"+++\nquestions = \"aloud\"\n+++\n":           `questions is "aloud", and not reply or inbox`,
		"+++\ngate = \"ask\"\n+++\n":                  `"gate" is not a setting of a workflow`,
		"+++\nplan = \"ask\"\n+++\n":                  "toml:",
		"+++\nreviews = [\"Friend\"]\n+++\n":          `the review "Friend" is by neither other, a subscription nor a harness`,
		"+++\nreviews = [\"codex:huge\"]\n+++\n":      `the review "codex:huge" names "huge", which is neither a size, one of s, m, l, xl, nor an effort, one of low, medium, high, xhigh, max`,
		"+++\nreviews = [\"codex:xl:lots\"]\n+++\n":   `the review "codex:xl:lots" names "lots", which is neither a size, one of s, m, l, xl, nor an effort, one of low, medium, high, xhigh, max`,
		"+++\nreviews = [\"codex:\"]\n+++\n":          `the review "codex:" names "", which is neither a size, one of s, m, l, xl, nor an effort, one of low, medium, high, xhigh, max`,
		"+++\nreviews = [\"other:max:xl\"]\n+++\n":    `the review "other:max:xl" names "xl" out of place: a review names one size, then one effort, as in other:xl:high`,
		"+++\nreviews = [\"claude:l:l\"]\n+++\n":      `the review "claude:l:l" names "l" out of place: a review names one size, then one effort, as in claude:xl:high`,
		"+++\nreviews = [\"pi\", \"pi\"]\n+++\n":      `the review "pi" is named twice`,
		"+++\nreviews = [\"pi:l\", \"pi?:l\"]\n+++\n": `the review "pi:l" is named twice`,
		"+++\nreviews = [\"claude:xl?\"]\n+++\n":      `the review "claude:xl?" has its ? out of place: it goes after who reviews, as in claude?:xl`,
		"+++\nreviews = [\"?\"]\n+++\n":               `the review "?" is by neither other, a subscription nor a harness`,
		"+++\nquestions = \"reply\"\nTalk.\n":         "the +++ header is not closed",
		"+++\nquestions = reply\n+++\nTalk.\n":        "toml:",
	} {
		path := write("bad.md", content)
		if _, err := ReadWorkflow(dir, "bad"); err == nil || !strings.HasPrefix(err.Error(), path+": "+want) {
			t.Errorf("the file %q: %v\nwant: %s: %s", content, err, path, want)
		}
	}
}

func TestTheWorkflowIsTheOneTheFirstFileNames(t *testing.T) {
	dir := t.TempDir()
	cube, shared := filepath.Join(dir, CubeFile), filepath.Join(dir, SubscriptionsFile)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	workflow := func() string {
		t.Helper()
		s, err := ReadSubscriptions(cube, shared)
		if err != nil {
			t.Fatal(err)
		}
		return s.Workflow
	}
	if got := workflow(); got != WorkflowTalk {
		t.Errorf("without a file the workflow is %q", got)
	}
	write(shared, "workflow = \"auto\"\n")
	if got := workflow(); got != WorkflowAuto {
		t.Errorf("with the shared file's workflow it is %q", got)
	}
	write(cube, "name = \"t\"\nworkflow = \"mine\"\n")
	if got := workflow(); got != "mine" {
		t.Errorf("with the cube's workflow it is %q", got)
	}
	write(cube, "name = \"t\"\nworkflow = \"Not A Name\"\n")
	if _, err := ReadSubscriptions(cube, shared); err == nil ||
		err.Error() != cube+`: the workflow name "Not A Name" is not lower-case words joined by hyphens` {
		t.Errorf("a workflow that is no name: %v", err)
	}
}

func TestAReviewNamesWhoReviewsAtWhatSizeAndEffort(t *testing.T) {
	for name, want := range map[string]Review{
		"other":          {Name: "other", By: "other"},
		"claude:l":       {Name: "claude:l", By: "claude", Size: "l"},
		"codex:xhigh":    {Name: "codex:xhigh", By: "codex", Effort: "xhigh"},
		"other:xl:max":   {Name: "other:xl:max", By: "other", Size: "xl", Effort: "max"},
		"pi:s:low":       {Name: "pi:s:low", By: "pi", Size: "s", Effort: "low"},
		"other?":         {Name: "other", Optional: true, By: "other"},
		"claude?:xl:max": {Name: "claude:xl:max", Optional: true, By: "claude", Size: "xl", Effort: "max"},
		"claude-enbw":    {Name: "claude-enbw", By: "claude-enbw"},
	} {
		if r, err := ParseReview(name); err != nil || r != want {
			t.Errorf("%s reads as %+v, %v", name, r, err)
		}
	}
	r, _ := ParseReview("other:xl:max")
	if said := r.String(); said != "a drone of another vendor of the size xl at the effort max" {
		t.Errorf("the review says %q", said)
	}
}
