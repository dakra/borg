// Package store keeps a cube's moving state in SQLite: its drones and where
// each one runs, the mail between them, the Queen's inbox, and where she is.
// What must outlive the vinculum and is not a plain file is here.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

// Store is a cube's database.
type Store struct {
	db *sql.DB
}

// migrations are applied in order; PRAGMA user_version counts those done.
var migrations = []string{
	`CREATE TABLE drones (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		designation TEXT NOT NULL UNIQUE,
		directive   TEXT NOT NULL,
		harness     TEXT NOT NULL,
		model       TEXT NOT NULL DEFAULT '',
		dir         TEXT NOT NULL,
		rex_session TEXT NOT NULL DEFAULT '',
		rex_block   TEXT NOT NULL DEFAULT '',
		session_id  TEXT NOT NULL DEFAULT '',
		transcript  TEXT NOT NULL DEFAULT '',
		predecessor TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL,
		activity    TEXT NOT NULL,
		started_at  TEXT NOT NULL,
		ended_at    TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX drones_block ON drones (rex_block) WHERE state = 'live';`,

	`ALTER TABLE drones ADD COLUMN question INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE drones ADD COLUMN clone_of TEXT NOT NULL DEFAULT '';
	CREATE TABLE messages (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		kind           TEXT NOT NULL,
		sender         TEXT NOT NULL,
		from_directive TEXT NOT NULL DEFAULT '',
		to_directive   TEXT NOT NULL DEFAULT '',
		reply_to       INTEGER NOT NULL DEFAULT 0,
		body           TEXT NOT NULL,
		created_at     TEXT NOT NULL,
		delivered_at   TEXT NOT NULL DEFAULT '',
		delivered_by   TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX messages_waiting ON messages (to_directive) WHERE delivered_at = '';
	CREATE UNIQUE INDEX messages_answer ON messages (reply_to) WHERE kind = 'answer';
	CREATE TABLE presence (
		id    INTEGER PRIMARY KEY CHECK (id = 1),
		block TEXT NOT NULL,
		at    TEXT NOT NULL
	);`,

	`ALTER TABLE drones ADD COLUMN outside TEXT NOT NULL DEFAULT '';
	CREATE TABLE inbox (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		kind       TEXT NOT NULL,
		directive  TEXT NOT NULL,
		drone      TEXT NOT NULL DEFAULT '',
		title      TEXT NOT NULL,
		body       TEXT NOT NULL DEFAULT '',
		draft      TEXT NOT NULL DEFAULT '',
		action     TEXT NOT NULL DEFAULT '',
		outside    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		closed_at  TEXT NOT NULL DEFAULT '',
		verdict    TEXT NOT NULL DEFAULT '',
		answer     TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX inbox_open ON inbox (directive) WHERE closed_at = '';`,

	`ALTER TABLE drones ADD COLUMN subscription TEXT NOT NULL DEFAULT '';
	ALTER TABLE drones ADD COLUMN level TEXT NOT NULL DEFAULT '';
	ALTER TABLE drones ADD COLUMN config TEXT NOT NULL DEFAULT '';
	CREATE TABLE exhausted (
		subscription TEXT PRIMARY KEY,
		until        TEXT NOT NULL DEFAULT ''
	);`,

	`ALTER TABLE drones ADD COLUMN host TEXT NOT NULL DEFAULT '';`,

	`ALTER TABLE drones RENAME COLUMN level TO size;
	UPDATE drones SET size = '';
	ALTER TABLE drones ADD COLUMN effort TEXT NOT NULL DEFAULT '';`,

	`ALTER TABLE drones ADD COLUMN ended_why TEXT NOT NULL DEFAULT '';`,

	`CREATE TABLE exhausted_by_model (
		subscription TEXT NOT NULL,
		model        TEXT NOT NULL DEFAULT '',
		until        TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (subscription, model)
	);
	INSERT INTO exhausted_by_model (subscription, until) SELECT subscription, until FROM exhausted;
	DROP TABLE exhausted;
	ALTER TABLE exhausted_by_model RENAME TO exhausted;`,
}

// Open opens the database at path, creating and migrating it as needed.
func Open(path string) (*Store, error) {
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	// One connection: the vinculum is the only writer, and it keeps
	// transactions simple.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("database is at version %d, this borg knows %d", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Drone states.
const (
	StateLive  = "live"
	StateEnded = "ended"
)

// What a live drone is doing, as its hooks report it.
const (
	ActivityStarting = "starting"
	ActivityWorking  = "working"
	ActivityIdle     = "idle"
	// ActivityRetiring marks a drone that is done and finishing its last
	// turn: it handed its directive over, or answered the question it was
	// started for.
	ActivityRetiring = "retiring"
)

// Drone is one harness session.
type Drone struct {
	ID          int64  `json:"-"`
	Designation string `json:"designation"`
	Directive   string `json:"directive"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	// Subscription says which of the cube's subscriptions the drone runs
	// on, and Size at which size its model was picked; Size is empty for
	// a drone whose model was named outright. Effort is the reasoning
	// effort it was started at. Config is the config directory of the
	// subscription's account as the drone was started with it; empty for
	// the harness's own.
	Subscription string `json:"subscription,omitempty"`
	Size         string `json:"size,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Config       string `json:"config,omitempty"`
	Dir          string `json:"dir"`
	// Host is the machine the drone runs on, as Rex names it: its
	// directory lies there, and its block is one of the Rex server
	// there. Empty for the Queen's machine.
	Host        string `json:"host,omitempty"`
	RexSession  string `json:"rex_session"`
	RexBlock    string `json:"rex_block"`
	SessionID   string `json:"session_id,omitempty"`
	Transcript  string `json:"transcript,omitempty"`
	Predecessor string `json:"predecessor,omitempty"`
	// Question is the id of the question this body was started to answer.
	// Zero for a drone that holds its directive: does its work and
	// receives its mail.
	Question int64 `json:"question,omitempty"`
	// CloneOf is the drone whose conversation this body started from.
	CloneOf string `json:"clone_of,omitempty"`
	// Outside says what content from outside the machine the session read
	// first, such as a web page; empty while it has read none. A session
	// that has is marked: no grant holds for it.
	Outside   string    `json:"outside,omitempty"`
	State     string    `json:"state"`
	Activity  string    `json:"activity"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	EndedWhy  string    `json:"ended_why,omitempty"` // why it ended, where that was recorded
}

// ErrNoDrone is returned when no drone matches.
var ErrNoDrone = errors.New("no such drone")

const droneColumns = `id, designation, directive, harness, model, subscription, size, effort, config, dir, host, rex_session, rex_block,
	session_id, transcript, predecessor, question, clone_of, outside, state, activity, started_at, ended_at, ended_why`

func scanDrone(row interface{ Scan(...any) error }) (Drone, error) {
	var d Drone
	var started, ended string
	err := row.Scan(&d.ID, &d.Designation, &d.Directive, &d.Harness, &d.Model, &d.Subscription, &d.Size, &d.Effort, &d.Config, &d.Dir, &d.Host,
		&d.RexSession, &d.RexBlock, &d.SessionID, &d.Transcript, &d.Predecessor,
		&d.Question, &d.CloneOf, &d.Outside, &d.State, &d.Activity, &started, &ended, &d.EndedWhy)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNoDrone
	}
	if err != nil {
		return d, err
	}
	d.StartedAt, _ = time.Parse(time.RFC3339, started)
	if ended != "" {
		d.EndedAt, _ = time.Parse(time.RFC3339, ended)
	}
	return d, nil
}

// NewDrone records a drone that is about to start and gives it its
// designation: prefix and a number that no other drone of the cube has or
// had. d.RexBlock is filled in later with Attach.
func (s *Store) NewDrone(prefix string, d Drone) (Drone, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return d, err
	}
	defer tx.Rollback()

	d.State, d.Activity = StateLive, ActivityStarting
	res, err := tx.Exec(`INSERT INTO drones
		(designation, directive, harness, model, subscription, size, effort, config, dir, host, session_id, predecessor, question, clone_of, outside, state, activity, started_at)
		VALUES ('', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Directive, d.Harness, d.Model, d.Subscription, d.Size, d.Effort, d.Config, d.Dir, d.Host, d.SessionID, d.Predecessor, d.Question, d.CloneOf, d.Outside,
		d.State, d.Activity, d.StartedAt.Format(time.RFC3339))
	if err != nil {
		return d, err
	}
	if d.ID, err = res.LastInsertId(); err != nil {
		return d, err
	}
	d.Designation = fmt.Sprintf("%s-%d", prefix, d.ID)
	if _, err := tx.Exec(`UPDATE drones SET designation = ? WHERE id = ?`, d.Designation, d.ID); err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// Attach records the Rex session and block a drone runs in.
func (s *Store) Attach(designation, rexSession, rexBlock string) error {
	return s.update(`UPDATE drones SET rex_session = ?, rex_block = ? WHERE designation = ?`,
		rexSession, rexBlock, designation)
}

// SetSession records the harness's session id and transcript path. An empty
// value leaves what is stored.
func (s *Store) SetSession(designation, sessionID, transcript string) error {
	return s.update(`UPDATE drones SET
		session_id = CASE WHEN ? = '' THEN session_id ELSE ? END,
		transcript = CASE WHEN ? = '' THEN transcript ELSE ? END
		WHERE designation = ?`, sessionID, sessionID, transcript, transcript, designation)
}

// SetActivity records what a live drone is doing. A retiring drone stays
// retiring.
func (s *Store) SetActivity(designation, activity string) error {
	return s.update(`UPDATE drones SET activity = ? WHERE designation = ? AND state = 'live' AND activity != 'retiring'`,
		activity, designation)
}

// Mark records the first content from outside the machine that a drone's
// session read, and reports whether this call was the one that marked it.
func (s *Store) Mark(designation, what string) (bool, error) {
	res, err := s.db.Exec(`UPDATE drones SET outside = ? WHERE designation = ? AND outside = ''`, what, designation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// End marks a drone as ended, for the reason why, and reports whether it
// was live until now.
func (s *Store) End(designation, why string, at time.Time) (bool, error) {
	res, err := s.db.Exec(`UPDATE drones SET state = 'ended', ended_at = ?, ended_why = ? WHERE designation = ? AND state = 'live'`,
		at.Format(time.RFC3339), why, designation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) update(query string, args ...any) error {
	_, err := s.db.Exec(query, args...)
	return err
}

// Drone returns a drone by its designation.
func (s *Store) Drone(designation string) (Drone, error) {
	return scanDrone(s.db.QueryRow(`SELECT `+droneColumns+` FROM drones WHERE designation = ?`, designation))
}

// DroneByBlock returns the live drone that runs in a Rex block.
func (s *Store) DroneByBlock(rexBlock string) (Drone, error) {
	if rexBlock == "" {
		return Drone{}, ErrNoDrone
	}
	return scanDrone(s.db.QueryRow(`SELECT `+droneColumns+` FROM drones
		WHERE rex_block = ? AND state = 'live'`, rexBlock))
}

// DroneStarting returns the live drone with the given designation whose Rex
// block is not recorded yet: its terminal is being started.
func (s *Store) DroneStarting(designation string) (Drone, error) {
	if designation == "" {
		return Drone{}, ErrNoDrone
	}
	return scanDrone(s.db.QueryRow(`SELECT `+droneColumns+` FROM drones
		WHERE designation = ? AND state = 'live' AND rex_block = ''`, designation))
}

// Holder returns the drone that holds a directive: the live one that does
// its work and receives its mail. A body that answers a question and a
// drone that handed over hold nothing.
func (s *Store) Holder(directive string) (Drone, error) {
	return scanDrone(s.db.QueryRow(`SELECT `+droneColumns+` FROM drones
		WHERE directive = ? AND state = 'live' AND question = 0 AND activity != 'retiring'
		ORDER BY id DESC LIMIT 1`, directive))
}

// Drones lists drones in the order they started. With liveOnly, ended drones
// are left out.
func (s *Store) Drones(liveOnly bool) ([]Drone, error) {
	query := `SELECT ` + droneColumns + ` FROM drones`
	if liveOnly {
		query += ` WHERE state = 'live'`
	}
	rows, err := s.db.Query(query + ` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Drone
	for rows.Next() {
		d, err := scanDrone(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
