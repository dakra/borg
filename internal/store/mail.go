package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Kinds of message.
const (
	KindAsk    = "ask"    // a question
	KindAnswer = "answer" // the answer to one
	KindReport = "report" // a directive's result, to its asker
	KindWords  = "words"  // what the Queen said to a drone, passed to its asker
	// KindQueen is the Queen's answer to an inbox item, and KindOutcome
	// what became of a request to act; ReplyTo names the item.
	KindQueen   = "queen"
	KindOutcome = "outcome"
	// KindNews is a new entry in the area a drone works in. It waits for
	// the drone's next turn.
	KindNews = "news"
	// KindConsolidate is the vinculum's call for a body that consolidates
	// an area; Body names the area. The body's last line answers it.
	KindConsolidate = "consolidate"
	// KindVinculum is what the vinculum tells a drone of its own accord.
	KindVinculum = "vinculum"
)

// Message is one piece of mail. Mail is addressed to a directive and
// reaches whichever drone holds it, so it survives a hand over.
type Message struct {
	ID     int64
	Kind   string
	Sender string // a drone's designation
	// FromDirective is the sender's directive: where the answer to a
	// question goes.
	FromDirective string
	// ToDirective is empty for a question that a body of its own answers.
	ToDirective string
	ReplyTo     int64 // for an answer: the question
	Body        string
	CreatedAt   time.Time
	DeliveredAt time.Time // zero while the message waits
	DeliveredBy string    // what handed it over
}

// ErrNoMessage is returned when no message matches.
var ErrNoMessage = errors.New("no such message")

const messageColumns = `id, kind, sender, from_directive, to_directive, reply_to, body, created_at, delivered_at, delivered_by`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var created, delivered string
	err := row.Scan(&m.ID, &m.Kind, &m.Sender, &m.FromDirective, &m.ToDirective, &m.ReplyTo, &m.Body,
		&created, &delivered, &m.DeliveredBy)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNoMessage
	}
	if err != nil {
		return m, err
	}
	m.CreatedAt, _ = time.Parse(time.RFC3339, created)
	if delivered != "" {
		m.DeliveredAt, _ = time.Parse(time.RFC3339, delivered)
	}
	return m, nil
}

// AddMessage stores a message that waits to be delivered.
func (s *Store) AddMessage(m Message) (Message, error) {
	res, err := s.db.Exec(`INSERT INTO messages (kind, sender, from_directive, to_directive, reply_to, body, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.Kind, m.Sender, m.FromDirective, m.ToDirective, m.ReplyTo, m.Body, m.CreatedAt.Format(time.RFC3339))
	if err != nil {
		return m, err
	}
	m.ID, err = res.LastInsertId()
	return m, err
}

// Message returns a message by its id.
func (s *Store) Message(id int64) (Message, error) {
	return scanMessage(s.db.QueryRow(`SELECT `+messageColumns+` FROM messages WHERE id = ?`, id))
}

// Search returns the messages whose text holds every one of the words, the
// newest first and at most limit of them; all of them for a negative limit.
// ASCII letters match in either case.
func (s *Store) Search(words []string, limit int) ([]Message, error) {
	escape := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	query, args := `WHERE kind != ?`, []any{KindConsolidate}
	for _, w := range words {
		query += ` AND body LIKE ? ESCAPE '\'`
		args = append(args, "%"+escape.Replace(w)+"%")
	}
	return s.messages(query+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
}

func (s *Store) messages(query string, args ...any) ([]Message, error) {
	rows, err := s.db.Query(`SELECT `+messageColumns+` FROM messages `+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Waiting returns the mail that waits for a directive's drone, oldest first.
func (s *Store) Waiting(directive string) ([]Message, error) {
	if directive == "" {
		return nil, nil
	}
	return s.messages(`WHERE to_directive = ? AND delivered_at = '' ORDER BY id`, directive)
}

// WaitingDirectives lists the directives that have mail waiting.
func (s *Store) WaitingDirectives() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT to_directive FROM messages
		WHERE delivered_at = '' AND to_directive != '' ORDER BY to_directive`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Deliver marks a message as handed over by the named way, and reports
// whether this call was the one that did: a message is delivered once.
func (s *Store) Deliver(id int64, by string, at time.Time) (bool, error) {
	res, err := s.db.Exec(`UPDATE messages SET delivered_at = ?, delivered_by = ? WHERE id = ? AND delivered_at = ''`,
		at.Format(time.RFC3339), by, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Readdress sends a waiting message to a directive's drone.
func (s *Store) Readdress(id int64, directive string) error {
	return s.update(`UPDATE messages SET to_directive = ? WHERE id = ? AND delivered_at = ''`, directive, id)
}

// Answer returns the answer to a question, or ErrNoMessage while there is
// none.
func (s *Store) Answer(question int64) (Message, error) {
	return scanMessage(s.db.QueryRow(`SELECT `+messageColumns+` FROM messages
		WHERE reply_to = ? AND kind = 'answer' ORDER BY id LIMIT 1`, question))
}

// Unanswered returns the questions put to a directive's drone that have no
// answer yet, oldest first.
func (s *Store) Unanswered(directive string) ([]Message, error) {
	if directive == "" {
		return nil, nil
	}
	return s.messages(`WHERE to_directive = ? AND kind = 'ask'
		AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.reply_to = messages.id AND a.kind = 'answer')
		ORDER BY id`, directive)
}

// Asked returns the questions a directive's drone put to others that have
// no answer yet, oldest first.
func (s *Store) Asked(directive string) ([]Message, error) {
	if directive == "" {
		return nil, nil
	}
	return s.messages(`WHERE from_directive = ? AND kind = 'ask'
		AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.reply_to = messages.id AND a.kind = 'answer')
		ORDER BY id`, directive)
}

// SetPresence records the Rex block of the terminal the Queen is in; "" when
// she is in none.
func (s *Store) SetPresence(block string, at time.Time) error {
	return s.update(`INSERT INTO presence (id, block, at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET block = excluded.block, at = excluded.at`,
		block, at.Format(time.RFC3339Nano))
}

// Presence returns the block last recorded with SetPresence and when.
func (s *Store) Presence() (string, time.Time, error) {
	var block, at string
	err := s.db.QueryRow(`SELECT block, at FROM presence WHERE id = 1`).Scan(&block, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	when, _ := time.Parse(time.RFC3339Nano, at)
	return block, when, nil
}
