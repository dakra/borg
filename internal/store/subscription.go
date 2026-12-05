package store

import (
	"sort"
	"time"
)

// SetExhausted marks a subscription as having no quota left. until is when
// its quota is back; the zero time for until the Queen says so.
func (s *Store) SetExhausted(subscription string, until time.Time) error {
	stamp := ""
	if !until.IsZero() {
		stamp = until.Format(time.RFC3339)
	}
	return s.update(`INSERT INTO exhausted (subscription, until) VALUES (?, ?)
		ON CONFLICT (subscription) DO UPDATE SET until = excluded.until`, subscription, stamp)
}

// SetAvailable takes the mark off a subscription.
func (s *Store) SetAvailable(subscription string) error {
	return s.update(`DELETE FROM exhausted WHERE subscription = ?`, subscription)
}

// Exhausted returns the subscriptions that have no quota left at the time
// now, each with when its quota is back; the zero time for one that stays
// marked until the Queen says so.
func (s *Store) Exhausted(now time.Time) (map[string]time.Time, error) {
	rows, err := s.db.Query(`SELECT subscription, until FROM exhausted`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var name, stamp string
		if err := rows.Scan(&name, &stamp); err != nil {
			return nil, err
		}
		var until time.Time
		if stamp != "" {
			if until, err = time.Parse(time.RFC3339, stamp); err != nil || !until.After(now) {
				continue
			}
		}
		out[name] = until
	}
	return out, rows.Err()
}

// Lapsed takes the mark off the subscriptions whose quota is back at the
// time now, and returns their names.
func (s *Store) Lapsed(now time.Time) ([]string, error) {
	rows, err := s.db.Query(`SELECT subscription, until FROM exhausted WHERE until != ''`)
	if err != nil {
		return nil, err
	}
	back := map[string]string{}
	for rows.Next() {
		var name, stamp string
		if err := rows.Scan(&name, &stamp); err != nil {
			rows.Close()
			return nil, err
		}
		if until, err := time.Parse(time.RFC3339, stamp); err != nil || !until.After(now) {
			back[name] = stamp
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var names []string
	for name, stamp := range back {
		// A mark that was set anew in between stays.
		res, err := s.db.Exec(`DELETE FROM exhausted WHERE subscription = ? AND until = ?`, name, stamp)
		if err != nil {
			return names, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}
