package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dakra/borg/internal/harness"
)

// Workflow is how the drone of a directive that the Queen starts works with
// her: a file in the workflows directory of borg's config directory, with a
// header the vinculum reads and a body that the drone is told. The Queen
// writes it. A directive follows the one that `borg new` names, else its
// area's, else the one that Subscriptions names.
type Workflow struct {
	Name string `toml:"-"`
	// Questions says where the drone puts a question to the Queen:
	// QuestionsReply or QuestionsInbox, which holds where the header names
	// neither.
	Questions string `toml:"questions"`
	// Plan has the drone put up its plan for the Queen to accept before it
	// builds.
	Plan bool `toml:"plan"`
	// Reviews names the reviews of the work before a lasting step that
	// stays: each "other", a subscription or a harness, as ParseReview
	// reads it.
	// ParsedReviews returns them read.
	Reviews []string `toml:"reviews"`

	Body string `toml:"-"`
}

// WorkflowsDir is the name of the directory of workflows in borg's config
// directory.
const WorkflowsDir = "workflows"

// Where a drone puts a question to the Queen.
const (
	// QuestionsReply is the drone's reply in its terminal: it asks there
	// and ends its turn.
	QuestionsReply = "reply"
	// QuestionsInbox is an item of its own in her inbox.
	QuestionsInbox = "inbox"
)

// The workflows that are built in. A file of the same name takes the place
// of one.
const (
	WorkflowTalk = "talk"
	WorkflowAuto = "auto"
)

var builtInWorkflows = map[string]Workflow{
	WorkflowTalk: {Name: WorkflowTalk, Questions: QuestionsReply, Plan: true, Reviews: []string{"other?"}, Body: `Talk the work through with the Queen before you build.

- Read what her request touches first. Look things up yourself, and ask her only what you cannot find out.
- Then give her your view in your reply: what you found, the ways to do it, the one you recommend and what speaks against it. Push back where the request has a weakness.
- Where a decision is hers, ask in a few questions, each with the answer you recommend.
- Until she accepts your plan, change no files and have none changed. A question from her, or a "what about X?", is no acceptance.
- When you agree, put up what was agreed with ` + "`borg plan`" + `, and build once she has accepted it.`},
	WorkflowAuto: {Name: WorkflowAuto, Questions: QuestionsInbox, Reviews: []string{"other?"}, Body: `Go ahead with what the Queen's words ask for, without waiting for her word first.

- What you can settle yourself, settle, and note the decision in the record.
- Bring her only what is hers to decide, and go on meanwhile with what does not depend on it.`},
}

// ReadWorkflow reads the workflow of the given name: its file in dir, else
// the one that is built in. An empty dir holds no files.
func ReadWorkflow(dir, name string) (Workflow, error) {
	if name == "" || Slug(name) != name {
		return Workflow{}, fmt.Errorf("the workflow name %q is not lower-case words joined by hyphens", name)
	}
	if dir != "" {
		path := filepath.Join(dir, name+".md")
		content, err := os.ReadFile(path)
		switch {
		case err == nil:
			w, err := parseWorkflow(string(content))
			if err != nil {
				return w, fmt.Errorf("%s: %w", path, err)
			}
			w.Name = name
			return w, nil
		case !errors.Is(err, fs.ErrNotExist):
			return Workflow{}, err
		}
	}
	if w, ok := builtInWorkflows[name]; ok {
		return w, nil
	}
	names, _ := Workflows(dir)
	return Workflow{}, fmt.Errorf("there is no workflow %s: there are %s. A workflow of your own is a file NAME.md in %s",
		name, strings.Join(names, ", "), workflowsPlace(dir))
}

// workflowsPlace names the directory of workflows in a sentence.
func workflowsPlace(dir string) string {
	if dir == "" {
		return "the " + WorkflowsDir + " directory of borg's config directory"
	}
	return dir
}

func parseWorkflow(content string) (Workflow, error) {
	var w Workflow
	header, body, err := splitHeader(content)
	if err != nil {
		return w, err
	}
	meta, err := toml.Decode(header, &w)
	if err != nil {
		return w, err
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return w, fmt.Errorf("%q is not a setting of a workflow", unknown[0].String())
	}
	switch w.Questions {
	case "":
		w.Questions = QuestionsInbox
	case QuestionsReply, QuestionsInbox:
	default:
		return w, fmt.Errorf("questions is %q, and not %s or %s", w.Questions, QuestionsReply, QuestionsInbox)
	}
	if len(w.Reviews) == 0 {
		w.Reviews = nil
	}
	if _, err := ParseReviews(w.Reviews); err != nil {
		return w, err
	}
	w.Body = strings.TrimSpace(body)
	return w, nil
}

// Workflows lists the names of the workflows: those with a file in dir and
// those that are built in, sorted.
func Workflows(dir string) ([]string, error) {
	names := make([]string, 0, len(builtInWorkflows))
	for name := range builtInWorkflows {
		names = append(names, name)
	}
	var failed error
	if dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = err
		}
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".md")
			if ok && !e.IsDir() && Slug(name) == name && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names, failed
}

// WorkflowFile returns the content of a workflow's file, with a comment on
// each setting.
func WorkflowFile(w Workflow) string {
	body := strings.TrimSpace(w.Body)
	if body != "" {
		body += "\n"
	}
	return fence + `
# A workflow: how the drone of a directive you start works with you. What
# follows this header is told to the drone as it stands.

# Where the drone puts a question to you: "reply" for its reply in its
# terminal, where it then waits for your words, or "inbox" for an item of its
# own in your inbox.
` + fmt.Sprintf("questions = %q\n", w.Questions) + `
# Whether the drone puts up its plan for you to accept before it builds.
# Until you accept it, the vinculum refuses what would change files.
` + fmt.Sprintf("plan = %t\n", w.Plan) + `
# The reviews of the work before a commit, a landing, a push or a pull
# request: "other" for a drone of another vendor than the one whose work it
# is, a subscription, such as "claude2", or a harness, such as "claude" or
# "codex": a name is the subscription where the cube uses one of that name,
# else the harness. Those steps wait until each has reported. A "?" after who reviews makes it a review the drone has by
# default and may leave out, for a small change or in a later round, and
# that holds nothing back. Each can have ":SIZE" for a size of model and
# ":EFFORT" for an effort after it, as in "claude:l", "codex?:xhigh" or
# "other:xl:max".
` + "reviews = [" + quoted(w.Reviews) + "]\n" + fence + "\n" + body
}

// quoted joins names as the items of a TOML array.
func quoted(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = strconv.Quote(name)
	}
	return strings.Join(out, ", ")
}

// Review is one review that a workflow names: by a drone of another vendor
// than the one whose work it reviews, or by a drone on a subscription or a
// harness, at a size of model and an effort, or at those of a request where
// none is named. An optional one is the drone's to leave out.
type Review struct {
	Name     string // as the workflow names it, without ReviewOptional
	Optional bool
	By       string // ReviewOther, or the name of a subscription or a harness
	Size     string
	Effort   string
}

// Other reports whether the review is by a drone of another vendor.
func (r Review) Other() bool { return r.By == ReviewOther }

// ReviewOther is the review by a drone of another vendor.
const ReviewOther = "other"

// ReviewOptional marks an optional review, after who reviews.
const ReviewOptional = "?"

// ReviewsNone stands alone in the reviews the Queen names for a directive,
// for none.
const ReviewsNone = "none"

// ParseReview reads a review as a workflow names it: "other", or the name
// of a subscription or a harness, with ReviewOptional after it for an
// optional one, and with ":SIZE", ":EFFORT" or both in that order after
// that, as in "claude:l", "codex?:xhigh" or "other:xl:max". Whether a name
// is that of a subscription or a harness, Subscriptions.Reviewer says.
func ParseReview(name string) (Review, error) {
	parts := strings.Split(name, ":")
	by, optional := strings.CutSuffix(parts[0], ReviewOptional)
	r := Review{Optional: optional, By: by}
	if by == "" || Slug(by) != by {
		return r, fmt.Errorf("the review %q is by neither %s, a subscription nor a harness", name, ReviewOther)
	}
	rest := parts[1:]
	if len(rest) > 0 && slices.Contains(Sizes, rest[0]) {
		r.Size, rest = rest[0], rest[1:]
	}
	if len(rest) > 0 && slices.Contains(harness.Efforts, rest[0]) {
		r.Effort, rest = rest[0], rest[1:]
	}
	switch {
	case len(rest) == 0:
		r.Name = strings.Join(append([]string{by}, parts[1:]...), ":")
		return r, nil
	case strings.HasSuffix(rest[0], ReviewOptional):
		return r, fmt.Errorf("the review %q has its %s out of place: it goes after who reviews, as in %s%s:xl", name, ReviewOptional, by, ReviewOptional)
	case slices.Contains(Sizes, rest[0]) || slices.Contains(harness.Efforts, rest[0]):
		return r, fmt.Errorf("the review %q names %q out of place: a review names one size, then one effort, as in %s:xl:high", name, rest[0], parts[0])
	default:
		return r, fmt.Errorf("the review %q names %q, which is neither a size, one of %s, nor an effort, one of %s",
			name, rest[0], strings.Join(Sizes, ", "), strings.Join(harness.Efforts, ", "))
	}
}

// ParseReviews reads the reviews that a list names, as ParseReview reads
// each. One name named twice is an error.
func ParseReviews(names []string) ([]Review, error) {
	out := make([]Review, 0, len(names))
	named := map[string]bool{}
	for _, name := range names {
		r, err := ParseReview(name)
		if err != nil {
			return nil, err
		}
		if named[r.Name] {
			return nil, fmt.Errorf("the review %q is named twice", r.Name)
		}
		named[r.Name] = true
		out = append(out, r)
	}
	return out, nil
}

// ParsedReviews returns the reviews the workflow names, as ParseReview
// reads them.
func (w Workflow) ParsedReviews() []Review {
	out := make([]Review, 0, len(w.Reviews))
	for _, name := range w.Reviews {
		if r, err := ParseReview(name); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// String says who reviews, for a sentence.
func (r Review) String() string {
	who := "a drone of another vendor"
	if !r.Other() {
		who = "a drone on " + r.By
	}
	if r.Size != "" {
		who += " of the size " + r.Size
	}
	if r.Effort != "" {
		who += " at the effort " + r.Effort
	}
	return who
}

// BuiltInWorkflows returns the workflows that are built in, by name.
func BuiltInWorkflows() []Workflow {
	out := make([]Workflow, 0, len(builtInWorkflows))
	for _, w := range builtInWorkflows {
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b Workflow) int { return strings.Compare(a.Name, b.Name) })
	return out
}
