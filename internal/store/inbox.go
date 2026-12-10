package store

import (
	"database/sql"
	"errors"
	"time"
)

// Kinds of inbox item.
const (
	ItemQuestion = "question" // a drone's question to the Queen
	ItemApproval = "approval" // a lasting action that waits for her word
	ItemResult   = "result"   // the result of a directive she started
	ItemStuck    = "stuck"    // mail that could not be handed to a drone
	ItemBlocked  = "blocked"  // a drone that waits for a person in its terminal
	ItemGone     = "gone"     // an open directive she started that no drone holds
	ItemTurn     = "turn"     // a drone she started that rests and waits for her words
	ItemPlan     = "plan"     // a plan that waits for her to accept it
)

// How an item was closed.
const (
	VerdictAccepted = "accepted"
	VerdictRefused  = "refused"
	VerdictAnswered = "answered" // by the Queen, through the inbox
	VerdictSettled  = "settled"  // by the drone: she answered in its terminal
	VerdictFailed   = "failed"   // accepted, but the action did not succeed
	VerdictMoot     = "moot"     // what it was about is over
)

// Item is one thing in the Queen's inbox.
type Item struct {
	ID        int64
	Kind      string
	Directive string
	Drone     string // who raised it
	Title     string // one line
	Body      string // the question, the reason for a request, or the result
	// Draft is the exact thing an approval is for: the diff, the commits,
	// or the command line. Action is that action for the vinculum, as JSON.
	Draft  string
	Action string
	// Outside is what content from outside the machine the session had
	// read when it raised the item; empty for none.
	Outside   string
	CreatedAt time.Time
	ClosedAt  time.Time // zero while the item is open
	Verdict   string
	Answer    string // the Queen's words, or what became of the action
}

// ErrNoItem is returned when no inbox item matches.
var ErrNoItem = errors.New("no such inbox item")

const itemColumns = `id, kind, directive, drone, title, body, draft, action, outside, created_at, closed_at, verdict, answer`

func scanItem(row interface{ Scan(...any) error }) (Item, error) {
	var i Item
	var created, closed string
	err := row.Scan(&i.ID, &i.Kind, &i.Directive, &i.Drone, &i.Title, &i.Body, &i.Draft, &i.Action, &i.Outside,
		&created, &closed, &i.Verdict, &i.Answer)
	if errors.Is(err, sql.ErrNoRows) {
		return i, ErrNoItem
	}
	if err != nil {
		return i, err
	}
	i.CreatedAt, _ = time.Parse(time.RFC3339, created)
	if closed != "" {
		i.ClosedAt, _ = time.Parse(time.RFC3339, closed)
	}
	return i, nil
}

// AddItem puts an item in the inbox.
func (s *Store) AddItem(i Item) (Item, error) {
	res, err := s.db.Exec(`INSERT INTO inbox (kind, directive, drone, title, body, draft, action, outside, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		i.Kind, i.Directive, i.Drone, i.Title, i.Body, i.Draft, i.Action, i.Outside, i.CreatedAt.Format(time.RFC3339))
	if err != nil {
		return i, err
	}
	i.ID, err = res.LastInsertId()
	return i, err
}

// Item returns an inbox item by its id.
func (s *Store) Item(id int64) (Item, error) {
	return scanItem(s.db.QueryRow(`SELECT `+itemColumns+` FROM inbox WHERE id = ?`, id))
}

func (s *Store) items(query string, args ...any) ([]Item, error) {
	rows, err := s.db.Query(`SELECT `+itemColumns+` FROM inbox `+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Items lists the inbox, oldest first. With openOnly, closed items are left
// out.
func (s *Store) Items(openOnly bool) ([]Item, error) {
	if openOnly {
		return s.items(`WHERE closed_at = '' ORDER BY id`)
	}
	return s.items(`ORDER BY id`)
}

// OpenItems lists a directive's open items, oldest first.
func (s *Store) OpenItems(directive string) ([]Item, error) {
	return s.items(`WHERE directive = ? AND closed_at = '' ORDER BY id`, directive)
}

// CloseItem closes an item with a verdict and an answer, and reports whether
// this call was the one that did: an item is closed once.
func (s *Store) CloseItem(id int64, verdict, answer string, at time.Time) (bool, error) {
	res, err := s.db.Exec(`UPDATE inbox SET closed_at = ?, verdict = ?, answer = ? WHERE id = ? AND closed_at = ''`,
		at.Format(time.RFC3339), verdict, answer, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Redraft replaces what an open approval shows and would do.
func (s *Store) Redraft(id int64, title, draft, action string) error {
	return s.update(`UPDATE inbox SET title = ?, draft = ?, action = ? WHERE id = ? AND closed_at = ''`, title, draft, action, id)
}
