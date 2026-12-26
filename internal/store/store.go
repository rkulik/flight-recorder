// Package store keeps the recording in a SQLite database.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // registers the database driver

	"github.com/rkulik/flight-recorder/internal/source"
)

const schemaVersion = 1

// Times are Unix milliseconds in UTC. The id of a change gives the order, because the clock may jump.
const schema = `
CREATE TABLE sessions (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	boot_id   TEXT NOT NULL,
	started   INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	ended     TEXT NOT NULL DEFAULT ''
);
CREATE TABLE changes (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	session INTEGER NOT NULL REFERENCES sessions (id),
	time    INTEGER NOT NULL,
	area    TEXT NOT NULL,
	subject TEXT NOT NULL,
	before  TEXT,
	after   TEXT,
	kind    TEXT NOT NULL
);
CREATE TABLE measurements (
	session     INTEGER NOT NULL REFERENCES sessions (id),
	time        INTEGER NOT NULL,
	processor   REAL,
	memory      REAL NOT NULL,
	disk        REAL NOT NULL,
	temperature REAL
);
CREATE INDEX measurements_by_time ON measurements (time);
CREATE INDEX measurements_by_session ON measurements (session);
CREATE INDEX changes_by_session ON changes (session);
CREATE INDEX changes_by_time ON changes (time);
CREATE INDEX changes_by_subject ON changes (area, subject, id);
`

const (
	// ClockSubject names the changes that describe a jump of the clock.
	ClockSubject = "clock"
	// BootSubject names the changes that describe a start of the server.
	BootSubject = "boot"
	// RecordingSubject names the changes that say that an area is not being recorded.
	RecordingSubject = "recording"
)

// RecordingStatus is the value of RecordingSubject.
type RecordingStatus struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type Kind string

const (
	Initial       Kind = "initial"
	Observed      Kind = "observed"
	FoundAfterGap Kind = "found_after_gap"
)

// End says why a session ended. It stays empty if the recorder had no chance to note it.
type End string

const (
	Unexpected   End = ""
	Stopped      End = "stopped"
	ShutDown     End = "shut_down"
	EventsLost   End = "events_lost"
	WriteFailed  End = "write_failed"
	ClockJumped  End = "clock_jumped"
	WasSuspended End = "suspended"
)

// Session is a period of uninterrupted recording.
type Session struct {
	ID       int64
	BootID   string
	Started  time.Time
	LastSeen time.Time
	End      End
}

type Change struct {
	ID      int64
	Session int64
	Time    time.Time
	Area    source.Area
	Subject string
	Before  json.RawMessage
	After   json.RawMessage
	Kind    Kind
}

type Store struct {
	database *sql.DB
}

func Open(ctx context.Context, path string) (*Store, error) {
	opened, err := open(path, "rwc")
	if err != nil {
		return nil, err
	}
	if err := opened.createSchema(ctx); err != nil {
		_ = opened.Close()

		return nil, err
	}

	return opened, nil
}

func OpenReadOnly(path string) (*Store, error) {
	return open(path, "ro")
}

func open(path string, mode string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("open recording: %w", err)
	}
	options := url.Values{"mode": {mode}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)"}, "_txlock": {"deferred"}}
	if mode == "ro" {
		options.Add("_pragma", "query_only(1)")
	} else {
		options.Set("_txlock", "immediate")
	}
	database, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: options.Encode()}).String())
	if err != nil {
		return nil, fmt.Errorf("open recording: %w", err)
	}
	database.SetMaxOpenConns(1)

	return &Store{database: database}, nil
}

func (s *Store) Close() error {
	return s.database.Close()
}

func (s *Store) createSchema(ctx context.Context) error {
	var version int
	if err := s.database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version == schemaVersion {
		return nil
	}
	if version != 0 {
		return fmt.Errorf("the recording has schema version %d, this program knows %d", version, schemaVersion)
	}

	return s.write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx, fmt.Sprintf("%s PRAGMA user_version = %d;", schema, schemaVersion))

		return err
	})
}

func (s *Store) write(ctx context.Context, apply func(*sql.Tx) error) error {
	transaction, err := s.database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("write recording: %w", err)
	}
	if err := apply(transaction); err != nil {
		return fmt.Errorf("write recording: %w", errors.Join(err, ignoreDone(transaction.Rollback())))
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("write recording: %w", errors.Join(err, ignoreDone(transaction.Rollback())))
	}

	return nil
}

func ignoreDone(err error) error {
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}

	return err
}

// BeginSession also notes why the session before it ended, which that session often could not do itself.
// The first changes are stored together with the session, so that neither exists without the other.
func (s *Store) BeginSession(ctx context.Context, bootID string, now time.Time, previousEnd End, first []Change) (int64, error) {
	var id int64
	err := s.write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx,
			"UPDATE sessions SET ended = ? WHERE id = (SELECT max(id) FROM sessions) AND ended = ''", previousEnd)
		if err != nil {
			return err
		}

		err = transaction.QueryRowContext(ctx,
			"INSERT INTO sessions (boot_id, started, last_seen) VALUES (?, ?, ?) RETURNING id",
			bootID, now.UnixMilli(), now.UnixMilli()).Scan(&id)
		if err != nil {
			return err
		}

		return insertChanges(ctx, transaction, id, first)
	})

	return id, err
}

func (s *Store) EndSession(ctx context.Context, session int64, now time.Time, end End) error {
	return s.write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx, "UPDATE sessions SET last_seen = ?, ended = ? WHERE id = ?", now.UnixMilli(), end, session)

		return err
	})
}

func (s *Store) ReadSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.database.QueryContext(ctx, "SELECT id, boot_id, started, last_seen, ended FROM sessions ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("read recording: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sessions []Session
	for rows.Next() {
		var session Session
		var started, lastSeen int64
		if err := rows.Scan(&session.ID, &session.BootID, &started, &lastSeen, &session.End); err != nil {
			return nil, fmt.Errorf("read recording: %w", err)
		}
		session.Started, session.LastSeen = time.UnixMilli(started), time.UnixMilli(lastSeen)
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read recording: %w", err)
	}

	return sessions, nil
}

// DeleteBefore keeps the last known value of everything that still exists,
// moved to the cutoff, because a state cannot be worked out without it.
func (s *Store) DeleteBefore(ctx context.Context, cutoff time.Time) error {
	return s.write(ctx, func(transaction *sql.Tx) error {
		statements := []string{
			// The end of something must stay as long as an earlier record of it does, which a clock that was behind can cause.
			`DELETE FROM changes WHERE time < @cutoff AND (
				id NOT IN (SELECT max(id) FROM changes WHERE time < @cutoff GROUP BY area, subject)
				OR after IS NULL AND NOT EXISTS (SELECT 1 FROM changes earlier WHERE earlier.area = changes.area
					AND earlier.subject = changes.subject AND earlier.id < changes.id AND earlier.time >= @cutoff))`,
			`UPDATE changes SET kind = @initial, before = CASE WHEN after IS NULL THEN before END, time = @cutoff,
				session = max(session, (SELECT min(id) FROM sessions WHERE last_seen >= @cutoff)) WHERE time < @cutoff`,
			`DELETE FROM measurements WHERE time < @cutoff`,
			`DELETE FROM sessions WHERE last_seen < @cutoff AND id NOT IN (SELECT session FROM changes UNION SELECT session FROM measurements)`,
			`UPDATE sessions SET started = @cutoff WHERE started < @cutoff AND last_seen >= @cutoff`,
		}
		for _, statement := range statements {
			_, err := transaction.ExecContext(ctx, statement,
				sql.Named("cutoff", cutoff.UnixMilli()), sql.Named("initial", Initial))
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// Add stores what was observed at one moment, which is also a sign of life. The measurement may be nil.
func (s *Store) Add(ctx context.Context, session int64, now time.Time, changes []Change, measurement *source.Measurement) error {
	return s.write(ctx, func(transaction *sql.Tx) error {
		if measurement != nil {
			_, err := transaction.ExecContext(ctx,
				"INSERT INTO measurements (session, time, processor, memory, disk, temperature) VALUES (?, ?, ?, ?, ?, ?)",
				session, now.UnixMilli(), measurement.ProcessorPercent, measurement.MemoryPercent,
				measurement.DiskPercent, measurement.TemperatureCelsius)
			if err != nil {
				return err
			}
		}
		if err := insertChanges(ctx, transaction, session, changes); err != nil {
			return err
		}
		_, err := transaction.ExecContext(ctx, "UPDATE sessions SET last_seen = ? WHERE id = ?", now.UnixMilli(), session)

		return err
	})
}

func insertChanges(ctx context.Context, transaction *sql.Tx, session int64, changes []Change) error {
	for _, change := range changes {
		_, err := transaction.ExecContext(ctx,
			"INSERT INTO changes (session, time, area, subject, before, after, kind) VALUES (?, ?, ?, ?, ?, ?, ?)",
			session, change.Time.UnixMilli(), change.Area, change.Subject,
			encodeValue(change.Before), encodeValue(change.After), change.Kind)
		if err != nil {
			return err
		}
	}

	return nil
}

// ReadLatest returns the newest change of everything, including what is gone.
func (s *Store) ReadLatest(ctx context.Context) ([]Change, error) {
	return s.readChanges(ctx, `SELECT id, session, time, area, subject, before, after, kind FROM changes
		WHERE id IN (SELECT max(id) FROM changes GROUP BY area, subject) ORDER BY id`)
}

// ReadStateAt returns the newest change of everything up to a moment of a session, including what is gone.
func (s *Store) ReadStateAt(ctx context.Context, session int64, moment time.Time) ([]Change, error) {
	return s.readChanges(ctx, `SELECT id, session, time, area, subject, before, after, kind FROM changes
		WHERE id IN (SELECT max(id) FROM changes WHERE session < ? OR (session = ? AND time <= ?) GROUP BY area, subject)
		ORDER BY area, subject`, session, session, moment.UnixMilli())
}

// ReadMeasurement returns the last measurement of a session up to a moment, or nil if there is none yet.
func (s *Store) ReadMeasurement(ctx context.Context, session int64, moment time.Time) (*source.Measurement, time.Time, error) {
	var measurement source.Measurement
	var milliseconds int64
	err := s.database.QueryRowContext(ctx, `SELECT time, processor, memory, disk, temperature FROM measurements
		WHERE session = ? AND time <= ? ORDER BY rowid DESC LIMIT 1`, session, moment.UnixMilli()).
		Scan(&milliseconds, &measurement.ProcessorPercent, &measurement.MemoryPercent, &measurement.DiskPercent, &measurement.TemperatureCelsius)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read recording: %w", err)
	}

	return &measurement, time.UnixMilli(milliseconds), nil
}

// Period selects changes. Only those with an id above After are read, and no more than Limit.
type Period struct {
	From  time.Time
	To    time.Time
	Area  source.Area // empty for all areas
	After int64
	Limit int
}

func (s *Store) ReadPeriod(ctx context.Context, period Period) ([]Change, error) {
	return s.readChanges(ctx, `SELECT id, session, time, area, subject, before, after, kind FROM changes
		WHERE time >= ? AND time <= ? AND kind != ? AND id > ? AND (? = '' OR area = ?) ORDER BY id LIMIT ?`,
		period.From.UnixMilli(), period.To.UnixMilli(), Initial, period.After, period.Area, period.Area, period.Limit)
}

func (s *Store) readChanges(ctx context.Context, query string, arguments ...any) ([]Change, error) {
	rows, err := s.database.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("read recording: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var changes []Change
	for rows.Next() {
		var change Change
		var milliseconds int64
		var before, after sql.NullString
		if err := rows.Scan(&change.ID, &change.Session, &milliseconds, &change.Area, &change.Subject, &before, &after, &change.Kind); err != nil {
			return nil, fmt.Errorf("read recording: %w", err)
		}
		change.Time = time.UnixMilli(milliseconds)
		change.Before, change.After = decodeValue(before), decodeValue(after)
		changes = append(changes, change)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read recording: %w", err)
	}

	return changes, nil
}

func encodeValue(value json.RawMessage) sql.NullString {
	return sql.NullString{String: string(value), Valid: value != nil}
}

func decodeValue(value sql.NullString) json.RawMessage {
	if !value.Valid {
		return nil
	}

	return json.RawMessage(value.String)
}
