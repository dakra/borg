package store

import (
	"cmp"
	"slices"
	"time"
)

// Mark names what is marked as having no quota left: a subscription, or
// one model of it.
type Mark struct {
	Subscription string
	Model        string // empty for every model of the subscription
}

// SetExhausted marks a subscription, or one model of it, as having no quota
// left. until is when its quota is back; the zero time for until the Queen
// says so.
func (s *Store) SetExhausted(m Mark, until time.Time) error {
	stamp := ""
	if !until.IsZero() {
		stamp = until.Format(time.RFC3339)
	}
	return s.update(`INSERT INTO exhausted (subscription, model, until) VALUES (?, ?, ?)
		ON CONFLICT (subscription, model) DO UPDATE SET until = excluded.until`, m.Subscription, m.Model, stamp)
}

// SetAvailable takes the mark off one model of a subscription, or, for a
// Mark without a model, every mark off the subscription.
func (s *Store) SetAvailable(m Mark) error {
	if m.Model == "" {
		return s.update(`DELETE FROM exhausted WHERE subscription = ?`, m.Subscription)
	}
	return s.update(`DELETE FROM exhausted WHERE subscription = ? AND model = ?`, m.Subscription, m.Model)
}

// Exhausted returns what has no quota left at the time now, each with when
// its quota is back; the zero time for what stays marked until the Queen
// says so.
func (s *Store) Exhausted(now time.Time) (map[Mark]time.Time, error) {
	rows, err := s.db.Query(`SELECT subscription, model, until FROM exhausted`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Mark]time.Time{}
	for rows.Next() {
		var m Mark
		var stamp string
		if err := rows.Scan(&m.Subscription, &m.Model, &stamp); err != nil {
			return nil, err
		}
		var until time.Time
		if stamp != "" {
			if until, err = time.Parse(time.RFC3339, stamp); err != nil || !until.After(now) {
				continue
			}
		}
		out[m] = until
	}
	return out, rows.Err()
}

// Lapsed takes off the marks whose quota is back at the time now, and
// returns them.
func (s *Store) Lapsed(now time.Time) ([]Mark, error) {
	rows, err := s.db.Query(`SELECT subscription, model, until FROM exhausted WHERE until != ''`)
	if err != nil {
		return nil, err
	}
	back := map[Mark]string{}
	for rows.Next() {
		var m Mark
		var stamp string
		if err := rows.Scan(&m.Subscription, &m.Model, &stamp); err != nil {
			rows.Close()
			return nil, err
		}
		if until, err := time.Parse(time.RFC3339, stamp); err != nil || !until.After(now) {
			back[m] = stamp
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var marks []Mark
	for m, stamp := range back {
		// A mark that was set anew in between stays.
		res, err := s.db.Exec(`DELETE FROM exhausted WHERE subscription = ? AND model = ? AND until = ?`, m.Subscription, m.Model, stamp)
		if err != nil {
			return marks, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			marks = append(marks, m)
		}
	}
	slices.SortFunc(marks, func(a, b Mark) int {
		return cmp.Or(cmp.Compare(a.Subscription, b.Subscription), cmp.Compare(a.Model, b.Model))
	})
	return marks, nil
}
