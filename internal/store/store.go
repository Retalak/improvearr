// Package store persists candidates and upgrade history in SQLite.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

type Status string

const (
	StatusHeld       Status = "held"       // qualifies; waiting for delay / schedule / playback
	StatusPushed     Status = "pushed"     // sent to the *arr and approved
	StatusRejected   Status = "rejected"   // not an upgrade, limit reached, or *arr rejected it
	StatusSuperseded Status = "superseded" // a better release for the same item won
	StatusExpired    Status = "expired"    // held longer than max_hold
	StatusFailed     Status = "failed"     // error talking to the *arr
)

type Candidate struct {
	ID          int64     `json:"id"`
	Instance    string    `json:"instance"`
	GroupKey    string    `json:"groupKey"`
	Source      string    `json:"source"`
	Title       string    `json:"title"`
	DownloadURL string    `json:"-"`
	MagnetURL   string    `json:"-"`
	Protocol    string    `json:"protocol"`
	Indexer     string    `json:"indexer"`
	Size        int64     `json:"size"`
	PublishDate time.Time `json:"publishDate"`

	MediaTitle   string `json:"mediaTitle"`
	ItemIDs      []int  `json:"itemIds"`
	ItemLabel    string `json:"itemLabel"`
	Quality      string `json:"quality"`
	QualityRank  int    `json:"qualityRank"`
	Revision     int    `json:"revision"`
	FormatScore  int    `json:"formatScore"`
	CurrentLabel string `json:"current"`

	Status    Status     `json:"status"`
	Reason    string     `json:"reason"`
	FirstSeen time.Time  `json:"firstSeen"`
	HoldUntil time.Time  `json:"holdUntil"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
}

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS candidates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	instance TEXT NOT NULL,
	group_key TEXT NOT NULL,
	source TEXT NOT NULL,
	title TEXT NOT NULL,
	download_url TEXT NOT NULL DEFAULT '',
	magnet_url TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL,
	indexer TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	publish_date INTEGER,
	media_title TEXT NOT NULL DEFAULT '',
	item_ids TEXT NOT NULL DEFAULT '[]',
	item_label TEXT NOT NULL DEFAULT '',
	quality TEXT NOT NULL DEFAULT '',
	quality_rank INTEGER NOT NULL DEFAULT 0,
	revision INTEGER NOT NULL DEFAULT 0,
	format_score INTEGER NOT NULL DEFAULT 0,
	current_label TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	first_seen INTEGER NOT NULL,
	hold_until INTEGER NOT NULL,
	decided_at INTEGER,
	UNIQUE(instance, title, indexer)
);
CREATE INDEX IF NOT EXISTS idx_candidates_status ON candidates(status, hold_until);
CREATE INDEX IF NOT EXISTS idx_candidates_group ON candidates(group_key, status);

CREATE TABLE IF NOT EXISTS upgrades (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	instance TEXT NOT NULL,
	item_id INTEGER NOT NULL,
	candidate_id INTEGER NOT NULL REFERENCES candidates(id),
	at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_upgrades_item ON upgrades(instance, item_id);
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// ErrDuplicate is returned when the same release was already recorded for an instance.
var ErrDuplicate = errors.New("release already seen")

func (s *Store) Seen(ctx context.Context, instance, title, indexer string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM candidates WHERE instance=? AND title=? AND indexer=?`,
		instance, title, indexer).Scan(&n)
	return n > 0, err
}

func (s *Store) Insert(ctx context.Context, c *Candidate) error {
	ids, _ := json.Marshal(c.ItemIDs)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO candidates (instance, group_key, source, title, download_url, magnet_url, protocol,
			indexer, size, publish_date, media_title, item_ids, item_label, quality, quality_rank, revision,
			format_score, current_label, status, reason, first_seen, hold_until, decided_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(instance, title, indexer) DO NOTHING`,
		c.Instance, c.GroupKey, c.Source, c.Title, c.DownloadURL, c.MagnetURL, c.Protocol,
		c.Indexer, c.Size, unix(c.PublishDate), c.MediaTitle, string(ids), c.ItemLabel, c.Quality, c.QualityRank,
		c.Revision, c.FormatScore, c.CurrentLabel, c.Status, c.Reason, unix(c.FirstSeen), unix(c.HoldUntil), unixPtr(c.DecidedAt))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDuplicate
	}
	c.ID, _ = res.LastInsertId()
	return nil
}

const cols = `id, instance, group_key, source, title, download_url, magnet_url, protocol, indexer, size,
	publish_date, media_title, item_ids, item_label, quality, quality_rank, revision, format_score,
	current_label, status, reason, first_seen, hold_until, decided_at`

func scan(rows *sql.Rows) ([]Candidate, error) {
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var ids string
		var pub, first, hold int64
		var decided sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Instance, &c.GroupKey, &c.Source, &c.Title, &c.DownloadURL,
			&c.MagnetURL, &c.Protocol, &c.Indexer, &c.Size, &pub, &c.MediaTitle, &ids, &c.ItemLabel,
			&c.Quality, &c.QualityRank, &c.Revision, &c.FormatScore, &c.CurrentLabel, &c.Status,
			&c.Reason, &first, &hold, &decided); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &c.ItemIDs)
		c.PublishDate, c.FirstSeen, c.HoldUntil = fromUnix(pub), fromUnix(first), fromUnix(hold)
		if decided.Valid {
			t := fromUnix(decided.Int64)
			c.DecidedAt = &t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// List returns candidates, newest first, optionally filtered by status.
func (s *Store) List(ctx context.Context, status Status, limit int) ([]Candidate, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT ` + cols + ` FROM candidates`
	args := []any{}
	if status != "" {
		q += ` WHERE status=?`
		args = append(args, status)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

func (s *Store) Get(ctx context.Context, id int64) (*Candidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM candidates WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	cs, err := scan(rows)
	if err != nil || len(cs) == 0 {
		return nil, errors.Join(err, sql.ErrNoRows)
	}
	return &cs[0], nil
}

// GroupHoldUntil returns the hold deadline already set for a group's held candidates.
func (s *Store) GroupHoldUntil(ctx context.Context, groupKey string) (time.Time, bool, error) {
	var t sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT MIN(hold_until) FROM candidates WHERE group_key=? AND status=?`, groupKey, StatusHeld).Scan(&t)
	return fromUnix(t.Int64), t.Valid, err
}

// DueGroups returns group keys with held candidates whose delay has elapsed.
func (s *Store) DueGroups(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT group_key FROM candidates WHERE status=? AND hold_until<=?`, StatusHeld, unix(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Held returns a group's held candidates, best first.
func (s *Store) Held(ctx context.Context, groupKey string) ([]Candidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM candidates WHERE group_key=? AND status=?
		ORDER BY quality_rank DESC, format_score DESC, revision DESC, first_seen ASC`, groupKey, StatusHeld)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

func (s *Store) SetStatus(ctx context.Context, id int64, st Status, reason string) error {
	var decided any
	if st != StatusHeld {
		decided = unix(time.Now())
	}
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET status=?, reason=?, decided_at=? WHERE id=?`,
		st, reason, decided, id)
	return err
}

// SetGroupReason annotates every held candidate in a group (e.g. "outside schedule").
func (s *Store) SetGroupReason(ctx context.Context, groupKey, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET reason=? WHERE group_key=? AND status=?`,
		reason, groupKey, StatusHeld)
	return err
}

// SupersedeGroup marks all other held candidates in a group as superseded.
func (s *Store) SupersedeGroup(ctx context.Context, groupKey string, winner int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET status=?, reason=?, decided_at=?
		WHERE group_key=? AND status=? AND id<>?`,
		StatusSuperseded, "a better release was pushed", unix(time.Now()), groupKey, StatusHeld, winner)
	return err
}

func (s *Store) RecordUpgrade(ctx context.Context, instance string, itemIDs []int, candidateID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range itemIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO upgrades (instance, item_id, candidate_id, at) VALUES (?,?,?,?)`,
			instance, id, candidateID, unix(time.Now())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UpgradeCount(ctx context.Context, instance string, itemID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM upgrades WHERE instance=? AND item_id=?`,
		instance, itemID).Scan(&n)
	return n, err
}

// Counts returns the number of candidates per status.
func (s *Store) Counts(ctx context.Context) (map[Status]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM candidates GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Status]int{}
	for rows.Next() {
		var st Status
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// Timestamps are stored as Unix milliseconds so they sort and compare correctly in SQL.
func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func unixPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return unix(*t)
}

func fromUnix(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
