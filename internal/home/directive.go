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

	Name    string    `toml:"name"`
	State   string    `toml:"state"`
	Asker   string    `toml:"asker"`
	Dir     string    `toml:"dir"` // where its drones work
	Harness string    `toml:"harness"`
	Model   string    `toml:"model,omitempty"`
	Created time.Time `toml:"created"`
}

const fence = "+++"

// splitHeader splits a file into its TOML header and its body.
func splitHeader(content string) (header, body string, err error) {
	rest, ok := strings.CutPrefix(content, fence+"\n")
	if !ok {
		return "", "", errors.New("no +++ header")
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
// words is not empty, the Queen's first words. d.Name must be set; the ID is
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
		body = entry(d.Created, "Queen", words)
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

// Words returns everything the Queen said in a directive, with times.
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
