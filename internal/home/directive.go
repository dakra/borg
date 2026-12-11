package home

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// Directive states.
const (
	StateOpen = "open"
	// StateDelivered is a directive whose drone has reported its result.
	StateDelivered = "delivered"
	// StateClosed is a directive that is over.
	StateClosed = "closed"
	// StateUnreadable is listed for a directive whose directive.md cannot
	// be read; it is never written.
	StateUnreadable = "unreadable"
)

// AskerQueen is the asker of a directive the Queen started.
const AskerQueen = "queen"

// Directive is the header of a directive's directive.md.
type Directive struct {
	// ID is the directive's directory name: the date it was created and its name.
	ID string `toml:"-"`

	Name  string `toml:"name"`
	State string `toml:"state"`
	// Asker is who the directive's drone answers to: "queen", or the
	// designation of the drone that requested it.
	Asker string `toml:"asker"`
	// Parent is the directive this one was requested from; empty for a
	// directive the Queen started.
	Parent string `toml:"parent,omitempty"`
	Area   string `toml:"area,omitempty"`
	// Workspace is what a directive works in: a worktree of its own, the
	// asker's tree shared, or none for work that changes no files. Empty
	// for a directive the Queen started in her own tree.
	Workspace string `toml:"workspace,omitempty"`
	Branch    string `toml:"branch,omitempty"` // of its worktree
	// From is the directory the worktree was taken from: its branch lands
	// on what is checked out there.
	From string `toml:"from,omitempty"`
	Dir  string `toml:"dir"` // where its drones work
	// Host is the machine the directive's drones work on, and its
	// directories lie on, as Rex names it: a host's label or a server's
	// address. Empty for the Queen's machine.
	Host string `toml:"host,omitempty"`
	// Model is what the directive's drones run on when it was named
	// outright. Without it they run on a model of the size Size, picked
	// from the cube's subscriptions: from those of the harness Harness,
	// when one was named. Effort is the reasoning effort they run at.
	Harness string `toml:"harness,omitempty"`
	Model   string `toml:"model,omitempty"`
	Size    string `toml:"size,omitempty"`
	Effort  string `toml:"effort,omitempty"`
	// Avoid is the vendor a directive's drones do not run on: that of the
	// drone whose work they review.
	Avoid string `toml:"avoid,omitempty"`
	// Subscription is the one subscription a directive's drones run on,
	// where its review names one.
	Subscription string `toml:"subscription,omitempty"`
	// Review names the review that a requested directive is, as the
	// workflow or the top directive names it without the mark of an
	// optional one; empty for work of other kinds. Reviewed is when its
	// drone reported.
	Review   string    `toml:"review,omitempty"`
	Reviewed time.Time `toml:"reviewed,omitempty"`
	// Workflow names the workflow of a directive the Queen started; empty
	// for none.
	Workflow string `toml:"workflow,omitempty"`
	// Reviews names the reviews of a directive the Queen started, where she
	// named them for it: they take the place of those of its workflow. Each
	// is as a workflow names one, or ReviewsNone stands alone for none.
	Reviews []string `toml:"reviews,omitempty"`
	// Plan says where the plan of a directive the Queen started stands,
	// where its workflow has her accept the plan: PlanWaits until she
	// accepts it, PlanAccepted after. Empty where nothing waits for a
	// plan. Accepted is when she last accepted one.
	Plan     string    `toml:"plan,omitempty"`
	Accepted time.Time `toml:"accepted,omitempty"`
	// Grants are the lasting actions the vinculum performs without asking
	// the Queen, for a directive she started and all requested under it:
	// commit, land, push, pr, or run: and one exact command line.
	Grants  []string  `toml:"grants,omitempty"`
	Budget  *Budget   `toml:"budget,omitempty"` // on a top directive, over the cube's
	Created time.Time `toml:"created"`
}

// Where a directive's plan stands.
const (
	PlanWaits    = "waits"
	PlanAccepted = "accepted"
)

// Workspaces a request can name.
const (
	WorkspaceWorktree = "worktree"
	WorkspaceShared   = "shared"
	WorkspaceNone     = "none"
)

const fence = "+++"

// splitHeader splits a file into its TOML header and its body.
func splitHeader(content string) (header, body string, err error) {
	rest, ok := strings.CutPrefix(content, fence+"\n")
	if !ok {
		return "", "", errors.New("no +++ header")
	}
	if body, ok := strings.CutPrefix(rest, fence+"\n"); ok {
		return "", body, nil
	}
	header, body, ok = strings.Cut(rest, "\n"+fence+"\n")
	if !ok {
		return "", "", errors.New("the +++ header is not closed")
	}
	return header, body, nil
}

func joinHeader(header any, body string) (string, error) {
	var buf bytes.Buffer
	buf.WriteString(fence + "\n")
	if err := toml.NewEncoder(&buf).Encode(header); err != nil {
		return "", err
	}
	buf.WriteString(fence + "\n")
	buf.WriteString(body)
	return buf.String(), nil
}

// Slug turns free text into a directive name: lower-case words joined by
// hyphens, at most five of them.
func Slug(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(words) > 5 {
		words = words[:5]
	}
	slug := strings.Join(words, "-")
	if len(slug) > 48 {
		cut := 48
		for !utf8.RuneStart(slug[cut]) {
			cut--
		}
		slug = strings.TrimRight(slug[:cut], "-")
	}
	return slug
}

func directiveFile(id string) string { return "directives/" + id + "/directive.md" }
func recordFile(id string) string    { return "directives/" + id + "/record.md" }

// CreateDirective makes a directive's directory with its header and, when
// words is not empty, its asker's first words. d.Name must be set; the ID is
// derived from it and the creation date.
func (h *Home) CreateDirective(d Directive, words string) (Directive, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if Slug(d.Name) != d.Name || d.Name == "" {
		return d, fmt.Errorf("directive name %q: %w", d.Name, ErrBadName)
	}
	d.Created = d.Created.Truncate(time.Second)
	base := d.Created.Format("2006-01-02") + "-" + d.Name
	d.ID = base
	for n := 2; ; n++ {
		_, err := os.Stat(h.Path("directives", d.ID))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return d, err
		}
		d.ID = fmt.Sprintf("%s-%d", base, n)
	}

	body := ""
	if words != "" {
		who := d.Asker
		if who == AskerQueen {
			who = "Queen"
		}
		body = entry(d.Created, who, words)
	}
	content, err := joinHeader(d, body)
	if err != nil {
		return d, err
	}
	if err := h.write(directiveFile(d.ID), content); err != nil {
		return d, err
	}
	return d, h.commit("Directive " + d.ID + ": created")
}

// Directive reads one directive's header by its ID.
func (h *Home) Directive(id string) (Directive, error) {
	d, _, err := h.readDirective(id)
	return d, err
}

func (h *Home) readDirective(id string) (Directive, string, error) {
	var d Directive
	content, err := h.read(directiveFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return d, "", fmt.Errorf("directive %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return d, "", err
	}
	header, body, err := splitHeader(content)
	if err != nil {
		return d, "", fmt.Errorf("%s: %w", directiveFile(id), err)
	}
	if _, err := toml.Decode(header, &d); err != nil {
		return d, "", fmt.Errorf("%s: %w", directiveFile(id), err)
	}
	d.ID = id
	return d, body, nil
}

// UpdateDirective changes a directive's header. what says what changed, for
// the commit.
func (h *Home) UpdateDirective(id, what string, change func(*Directive)) (Directive, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, body, err := h.readDirective(id)
	if err != nil {
		return d, err
	}
	change(&d)
	content, err := joinHeader(d, body)
	if err != nil {
		return d, err
	}
	if err := h.write(directiveFile(id), content); err != nil {
		return d, err
	}
	return d, h.commit("Directive " + id + ": " + what)
}

// Directives lists every directive, oldest first. A directive whose file
// cannot be read is listed in the state unreadable, so one bad file does not
// hide the rest.
func (h *Home) Directives() ([]Directive, error) {
	entries, err := os.ReadDir(h.Path("directives"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Directive
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		d, err := h.Directive(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			d = Directive{ID: e.Name(), Name: e.Name(), State: StateUnreadable}
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// FindDirective resolves what a person typed: a directive's ID, or its name
// when only one directive has it.
func (h *Home) FindDirective(ref string) (Directive, error) {
	if d, err := h.Directive(ref); err == nil {
		return d, nil
	}
	all, err := h.Directives()
	if err != nil {
		return Directive{}, err
	}
	var match []Directive
	for _, d := range all {
		if d.Name == ref {
			match = append(match, d)
		}
	}
	switch len(match) {
	case 0:
		return Directive{}, fmt.Errorf("directive %s: %w", ref, ErrNotFound)
	case 1:
		return match[0], nil
	}
	ids := make([]string, len(match))
	for i, d := range match {
		ids[i] = d.ID
	}
	return Directive{}, fmt.Errorf("directive %s is ambiguous: %s", ref, strings.Join(ids, ", "))
}

// entry formats one dated addition to a directive file.
func entry(at time.Time, who, text string) string {
	return fmt.Sprintf("#### %s %s\n\n%s\n\n", at.Format(time.RFC3339), who, strings.TrimSpace(text))
}

// DirectiveEntry is one dated addition to a directive file. Who is "Queen", "Queen
// to DRONE" or the asker in the words of a directive, and a drone or
// "vinculum", a comma and the kind of the entry in its record.
type DirectiveEntry struct {
	At   time.Time
	Who  string
	Text string
}

// DirectiveEntries splits what Words or Record returned into its entries. A
// heading that does not start with a time is a line of the entry it is in.
func DirectiveEntries(text string) []DirectiveEntry {
	var out []DirectiveEntry
	for line := range strings.SplitAfterSeq(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "#### "); ok {
			stamp, who, _ := strings.Cut(strings.TrimSpace(rest), " ")
			if at, err := time.Parse(time.RFC3339, stamp); err == nil {
				out = append(out, DirectiveEntry{At: at, Who: who})
				continue
			}
		}
		if len(out) > 0 {
			out[len(out)-1].Text += line
		}
	}
	for i := range out {
		out[i].Text = strings.TrimSpace(out[i].Text)
	}
	return out
}

// AppendWords adds words the Queen said to the directive, verbatim. to names
// the drone she said them to.
func (h *Home) AppendWords(id, to, words string, at time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	content, err := h.read(directiveFile(id))
	if err != nil {
		return err
	}
	who := "Queen"
	if to != "" {
		who += " to " + to
	}
	if err := h.write(directiveFile(id), content+entry(at, who, words)); err != nil {
		return err
	}
	return h.commit("Directive " + id + ": the Queen's words")
}

// Words returns everything a directive's asker and the Queen said in it,
// with times.
func (h *Home) Words(id string) (string, error) {
	_, body, err := h.readDirective(id)
	return strings.TrimSpace(body), err
}

// AppendRecord adds an entry to the directive's record. kind says what the
// entry is, such as "note", "decision" or "hand over".
func (h *Home) AppendRecord(id, who, kind, text string, at time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := os.Stat(h.Path(directiveFile(id))); err != nil {
		return fmt.Errorf("directive %s: %w", id, ErrNotFound)
	}
	content, err := h.read(recordFile(id))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := h.write(recordFile(id), content+entry(at, who+", "+kind, text)); err != nil {
		return err
	}
	return h.commit("Directive " + id + ": " + kind + " by " + who)
}

// Record returns the directive's record. It is empty until the first entry.
func (h *Home) Record(id string) (string, error) {
	content, err := h.read(recordFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(content), err
}
