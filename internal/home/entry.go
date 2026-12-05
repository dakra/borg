package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Date is a day, written in a header as a TOML date: 2026-12-04.
type Date string

const dateLayout = "2006-01-02"

// DateOf returns the day of t.
func DateOf(t time.Time) Date { return Date(t.Format(dateLayout)) }

// ParseDate reads a day written as 2026-12-04.
func ParseDate(text string) (Date, error) {
	if _, err := time.Parse(dateLayout, text); err != nil {
		return "", fmt.Errorf("%q is not a date like 2026-12-04", text)
	}
	return Date(text), nil
}

// AddDays returns the day n days after d.
func (d Date) AddDays(n int) Date {
	t, err := time.Parse(dateLayout, string(d))
	if err != nil {
		return d
	}
	return DateOf(t.AddDate(0, 0, n))
}

func (d Date) MarshalTOML() ([]byte, error) { return []byte(d), nil }

func (d *Date) UnmarshalTOML(value any) error {
	switch v := value.(type) {
	case time.Time:
		*d = DateOf(v)
		return nil
	case string:
		parsed, err := ParseDate(v)
		*d = parsed
		return err
	}
	return fmt.Errorf("%v is not a date", value)
}

// Entry is one thing an area knows: a small file of its own with a header
// and the text.
type Entry struct {
	// ID is the file's name without ".md": the entry's date and its first
	// words.
	ID   string `toml:"-"`
	Area string `toml:"-"`

	Date Date `toml:"date"`
	// Source says where the entry comes from: the directive and the drone,
	// or the entries it replaces.
	Source string `toml:"source"`
	// Checked lists what the entry was checked against: a file as its
	// absolute path, and the commit it was read at, as PATH@COMMIT.
	Checked []string `toml:"checked,omitempty"`
	// Host is the machine those files lie on, as Rex names it; empty for
	// the Queen's.
	Host string `toml:"host,omitempty"`
	// Expires is the last day the entry is shown.
	Expires Date `toml:"expires,omitempty"`
	// Pinned entries come first and do not expire. Only the Queen pins.
	Pinned bool `toml:"pinned,omitempty"`
	// Outside says what content from outside the machine the session that
	// wrote the entry had read.
	Outside string `toml:"outside,omitempty"`

	Text string `toml:"-"`
}

// Expired reports whether the entry is past its last day on the day today.
func (e Entry) Expired(today Date) bool {
	return !e.Pinned && e.Expires != "" && e.Expires < today
}

func entriesDir(area string) string { return "areas/" + area + "/entries" }
func entryFile(area, id string) string {
	return entriesDir(area) + "/" + id + ".md"
}

// validEntry reports whether area and id can name an entry's file: neither
// leads out of the area's entries.
func validEntry(area, id string) bool {
	return area != "" && Slug(area) == area &&
		id != "" && !strings.ContainsAny(id, "/\\") && !strings.HasPrefix(id, ".")
}

// Entry reads one entry of an area.
func (h *Home) Entry(area, id string) (Entry, error) {
	e := Entry{ID: id, Area: area}
	if !validEntry(area, id) {
		return e, fmt.Errorf("entry %q of the area %q: %w", id, area, ErrNotFound)
	}
	content, err := h.read(entryFile(area, id))
	if errors.Is(err, fs.ErrNotExist) {
		return e, fmt.Errorf("entry %s of the area %s: %w", id, area, ErrNotFound)
	}
	if err != nil {
		return e, err
	}
	header, body, err := splitHeader(content)
	if err != nil {
		return e, fmt.Errorf("%s: %w", entryFile(area, id), err)
	}
	if _, err := toml.Decode(header, &e); err != nil {
		return e, fmt.Errorf("%s: %w", entryFile(area, id), err)
	}
	e.Text = strings.TrimSpace(body)
	return e, nil
}

// Entries lists an area's entries: the pinned ones first, then by day, the
// newest first. An entry whose file cannot be read is listed with the error
// as its text, so one bad file does not hide the rest.
func (h *Home) Entries(area string) ([]Entry, error) {
	if _, err := h.Area(area); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(h.Path(entriesDir(area)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".md")
		if !ok || f.IsDir() || !validEntry(area, id) {
			continue
		}
		e, err := h.Entry(area, id)
		if err != nil {
			e = Entry{ID: id, Area: area, Source: "unreadable", Text: "unreadable: " + err.Error()}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.Date != b.Date {
			return a.Date > b.Date
		}
		return a.ID > b.ID
	})
	return out, nil
}

// AddEntry writes a new entry to its area and removes the entries it
// replaces, in one commit. e.Date, e.Source and e.Text must be set; the ID
// is derived from the date and the text. who is named in the commit.
func (h *Home) AddEntry(e Entry, replaces []string, who string) (Entry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.Area(e.Area); err != nil {
		return e, err
	}
	e.Text = strings.TrimSpace(e.Text)
	if e.Text == "" {
		return e, errors.New("the entry is empty")
	}
	var gone []string
	for _, id := range replaces {
		if slices.Contains(gone, id) {
			continue
		}
		old, err := h.Entry(e.Area, id)
		if err != nil {
			return e, err
		}
		if old.Pinned {
			return e, fmt.Errorf("entry %s is pinned: only the Queen changes it", id)
		}
		gone = append(gone, id)
	}
	slug := Slug(e.Text)
	if slug == "" {
		slug = "entry"
	}
	base := string(e.Date) + "-" + slug
	e.ID = base
	for n := 2; ; n++ {
		_, err := os.Stat(h.Path(entryFile(e.Area, e.ID)))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return e, err
		}
		e.ID = fmt.Sprintf("%s-%d", base, n)
	}
	content, err := joinHeader(e, e.Text+"\n")
	if err != nil {
		return e, err
	}
	if err := h.write(entryFile(e.Area, e.ID), content); err != nil {
		return e, err
	}
	message := "Area " + e.Area + ": entry " + e.ID + " by " + who
	if len(gone) > 0 {
		for _, id := range gone {
			if err := os.Remove(h.Path(entryFile(e.Area, id))); err != nil {
				// The area stays as it was committed.
				os.Remove(h.Path(entryFile(e.Area, e.ID)))
				h.git("checkout", "-q", "HEAD", "--", entriesDir(e.Area))
				return e, err
			}
		}
		message += ", in place of " + strings.Join(gone, ", ")
	}
	return e, h.commit(message)
}

// RemoveEntry takes an entry out of its area, also one whose file cannot be
// read. The file stays in the home's history. who and why are named in the
// commit.
func (h *Home) RemoveEntry(area, id, who, why string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !validEntry(area, id) {
		return fmt.Errorf("entry %q of the area %q: %w", id, area, ErrNotFound)
	}
	if err := os.Remove(h.Path(entryFile(area, id))); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("entry %s of the area %s: %w", id, area, ErrNotFound)
	} else if err != nil {
		return err
	}
	message := "Area " + area + ": entry " + id + " removed by " + who
	if why != "" {
		message += ": " + why
	}
	return h.commit(message)
}

// PinEntry pins an entry, or takes its pin away.
func (h *Home) PinEntry(area, id string, pinned bool) (Entry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, err := h.Entry(area, id)
	if err != nil {
		return e, err
	}
	e.Pinned = pinned
	content, err := joinHeader(e, e.Text+"\n")
	if err != nil {
		return e, err
	}
	if err := h.write(entryFile(area, id), content); err != nil {
		return e, err
	}
	what := "pinned"
	if !pinned {
		what = "no longer pinned"
	}
	return e, h.commit("Area " + area + ": entry " + id + " " + what)
}
