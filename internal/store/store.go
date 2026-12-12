// Package store persists candidates and upgrade history in SQLite.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Status string

const (
	StatusHeld        Status = "held"        // qualifies; waiting for the delay / download schedule
	StatusDownloading Status = "downloading" // sent to improvearr's download client category
	StatusDownloaded  Status = "downloaded"  // finished; waiting for schedule/playback to import
	StatusImporting   Status = "importing"   // manual import command running in the *arr
	StatusImported    Status = "imported"    // import mode: file replaced
	StatusPushed      Status = "pushed"      // push mode: handed to the *arr and approved
	StatusRejected    Status = "rejected"    // not an upgrade, limit reached, or the *arr rejected it
	StatusSuperseded  Status = "superseded"  // a better release for the same item won
	StatusExpired     Status = "expired"     // held longer than max_hold
	StatusFailed      Status = "failed"      // download or import failed, or an API error
)

// Active statuses are in flight between the download client and the *arr.
var Active = []Status{StatusDownloading, StatusDownloaded, StatusImporting}

func (s Status) Terminal() bool {
	switch s {
	case StatusHeld, StatusDownloading, StatusDownloaded, StatusImporting:
		return false
	}
	return true
}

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

	// Import-mode lifecycle.
	DownloadClient string    `json:"downloadClient,omitempty"`
	DownloadID     string    `json:"downloadId,omitempty"`
	DownloadPath   string    `json:"downloadPath,omitempty"` // as the *arr sees it
	Progress       float64   `json:"progress"`
	CommandID      int       `json:"-"`
	ImportPlan     string    `json:"-"`       // JSON, owned by the engine
	StageAt        time.Time `json:"stageAt"` // when the current status began
	// Manual is set once a user forces the release (Grab now / Import now). Such
	// releases are live even in dry run, including the cleanup that follows.
	Manual bool `json:"manual"`
	// SkipDelay marks a proper/repack queued without the delay
	// (repacks_skip_delay). It is due at once and does not set the group's
	// shared delay timer for other releases of the same item(s).
	SkipDelay bool `json:"skipDelay"`
	// DelayFactor is the delay_factor that scaled this release's hold, shared
	// by its group. 0 = the delay was not scaled.
	DelayFactor float64 `json:"delayFactor,omitempty"`
	// OwnedIDs are the items a grabbed release won among the releases of its
	// group (see Owned); its import leaves the files of other items alone.
	OwnedIDs []int `json:"ownedIds,omitempty"`
	// OwnedLabel names OwnedIDs ("S02E01–E02, S02E04") when they are not all
	// of the release's items.
	OwnedLabel string `json:"ownedLabel,omitempty"`
	// InflightWait is when a held release started waiting on another release
	// of its group for its items (zero: not waiting). max_hold doesn't count
	// the time since then.
	InflightWait time.Time `json:"inflightWait,omitzero"`
	// DownloadFailed marks a release that failed because of its download
	// client: it could not be added, vanished, failed or timed out there.
	// Fallbacks waiting on it take over only after fallback_delay.
	DownloadFailed bool `json:"downloadFailed,omitempty"`
	// Unmatched marks a release the *arr could not match to anything in its
	// library. It is purged sooner than other decided releases.
	Unmatched bool `json:"unmatched,omitempty"`

	// FilteredOut marks a release that doesn't match a page's Filter but is
	// returned with its group (see PageOpts.Grouped). Not stored.
	FilteredOut bool `json:"filteredOut,omitempty"`
}

// Owned returns the items a release is to import: OwnedIDs, or all its items
// when none were set (a forced, pushed or older release).
func (c *Candidate) Owned() []int {
	if c.OwnedIDs != nil {
		return c.OwnedIDs
	}
	return c.ItemIDs
}

type Store struct{ db *sql.DB }

// schemaV1 is the schema of the first release (v0.1.0), schema version 1. It
// is frozen: later changes are new steps in migrations (migrate.go), never
// edits here, so databases from every release upgrade the same way.
const schemaV1 = `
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
	download_client TEXT NOT NULL DEFAULT '',
	download_id TEXT NOT NULL DEFAULT '',
	download_path TEXT NOT NULL DEFAULT '',
	progress REAL NOT NULL DEFAULT 0,
	command_id INTEGER NOT NULL DEFAULT 0,
	import_plan TEXT NOT NULL DEFAULT '',
	stage_at INTEGER NOT NULL DEFAULT 0,
	manual INTEGER NOT NULL DEFAULT 0,
	skip_delay INTEGER NOT NULL DEFAULT 0,
	queue_wait INTEGER NOT NULL DEFAULT 0,
	delay_factor REAL NOT NULL DEFAULT 0,
	owned_ids TEXT NOT NULL DEFAULT '',
	owned_label TEXT NOT NULL DEFAULT '',
	inflight_wait INTEGER NOT NULL DEFAULT 0,
	download_failed INTEGER NOT NULL DEFAULT 0,
	unmatched INTEGER NOT NULL DEFAULT 0,
	UNIQUE(instance, title, indexer)
);
CREATE INDEX IF NOT EXISTS idx_candidates_status ON candidates(status, hold_until);
CREATE INDEX IF NOT EXISTS idx_candidates_group ON candidates(group_key, status);

CREATE TABLE IF NOT EXISTS upgrades (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	instance TEXT NOT NULL,
	item_id INTEGER NOT NULL,
	candidate_id INTEGER NOT NULL REFERENCES candidates(id),
	at INTEGER NOT NULL,
	repack INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_upgrades_item ON upgrades(instance, item_id);

CREATE TABLE IF NOT EXISTS blocklist (
	instance TEXT NOT NULL,
	title TEXT NOT NULL,
	reason TEXT NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY (instance, title)
);

CREATE TABLE IF NOT EXISTS state (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// FileMode is the database file's permissions: it holds the login hash, the
// API key and the session list, so only improvearr's user can read it.
const FileMode = 0o600

func Open(path string) (*Store, error) {
	// Create the file with these permissions before SQLite does (with its
	// default 0644). SQLite gives the -wal and -shm files the database file's
	// permissions. A file improvearr can't write is reported here, as SQLite's
	// own error doesn't say why.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, FileMode)
	if errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("opening the database: %w", err)
	}
	if err == nil {
		_ = f.Close()
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db, path, migrations); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// GetString returns a value saved with SetString, and false if none is saved.
func (s *Store) GetString(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM state WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetString saves a value under key, replacing any earlier one.
func (s *Store) SetString(ctx context.Context, key, v string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO state (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		key, v)
	return err
}

// GetTime returns a timestamp saved with SetTime, and false if none is saved.
func (s *Store) GetTime(ctx context.Context, key string) (time.Time, bool, error) {
	v, ok, err := s.GetString(ctx, key)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, false, err
	}
	return t, true, nil
}

// SetTime saves a timestamp under key, replacing any earlier one.
func (s *Store) SetTime(ctx context.Context, key string, t time.Time) error {
	return s.SetString(ctx, key, t.UTC().Format(time.RFC3339Nano))
}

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
	if c.StageAt.IsZero() {
		c.StageAt = c.FirstSeen
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO candidates (instance, group_key, source, title, download_url, magnet_url, protocol,
			indexer, size, publish_date, media_title, item_ids, item_label, quality, quality_rank, revision,
			format_score, current_label, status, reason, first_seen, hold_until, decided_at, stage_at, skip_delay,
			delay_factor, unmatched)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(instance, title, indexer) DO NOTHING`,
		c.Instance, c.GroupKey, c.Source, c.Title, c.DownloadURL, c.MagnetURL, c.Protocol,
		c.Indexer, c.Size, unix(c.PublishDate), c.MediaTitle, string(ids), c.ItemLabel, c.Quality, c.QualityRank,
		c.Revision, c.FormatScore, c.CurrentLabel, c.Status, c.Reason, unix(c.FirstSeen), unix(c.HoldUntil),
		unixPtr(c.DecidedAt), unix(c.StageAt), c.SkipDelay, c.DelayFactor, c.Unmatched)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDuplicate
	}
	c.ID, _ = res.LastInsertId()
	return nil
}

// Save writes a candidate's mutable lifecycle fields.
func (s *Store) Save(ctx context.Context, c *Candidate) error {
	if c.Status.Terminal() && c.DecidedAt == nil {
		now := time.Now()
		c.DecidedAt = &now
	}
	owned := ""
	if c.OwnedIDs != nil {
		b, _ := json.Marshal(c.OwnedIDs)
		owned = string(b)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET status=?, reason=?, decided_at=?, download_client=?,
		download_id=?, download_path=?, progress=?, command_id=?, import_plan=?, stage_at=?, manual=?, owned_ids=?,
		owned_label=?, download_failed=? WHERE id=?`,
		c.Status, c.Reason, unixPtr(c.DecidedAt), c.DownloadClient, c.DownloadID, c.DownloadPath, c.Progress,
		c.CommandID, c.ImportPlan, unix(c.StageAt), c.Manual, owned, c.OwnedLabel, c.DownloadFailed, c.ID)
	return err
}

const cols = `id, instance, group_key, source, title, download_url, magnet_url, protocol, indexer, size,
	publish_date, media_title, item_ids, item_label, quality, quality_rank, revision, format_score,
	current_label, status, reason, first_seen, hold_until, decided_at, download_client, download_id,
	download_path, progress, command_id, import_plan, stage_at, manual, skip_delay, delay_factor, owned_ids, owned_label, inflight_wait, download_failed, unmatched`

func scan(rows *sql.Rows) ([]Candidate, error) {
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var ids, owned string
		var pub sql.NullInt64
		var first, hold, stage, wait int64
		var decided sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Instance, &c.GroupKey, &c.Source, &c.Title, &c.DownloadURL,
			&c.MagnetURL, &c.Protocol, &c.Indexer, &c.Size, &pub, &c.MediaTitle, &ids, &c.ItemLabel,
			&c.Quality, &c.QualityRank, &c.Revision, &c.FormatScore, &c.CurrentLabel, &c.Status,
			&c.Reason, &first, &hold, &decided, &c.DownloadClient, &c.DownloadID, &c.DownloadPath,
			&c.Progress, &c.CommandID, &c.ImportPlan, &stage, &c.Manual, &c.SkipDelay, &c.DelayFactor, &owned, &c.OwnedLabel, &wait, &c.DownloadFailed, &c.Unmatched); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &c.ItemIDs)
		c.InflightWait = fromUnix(wait)
		if owned != "" {
			_ = json.Unmarshal([]byte(owned), &c.OwnedIDs)
		}
		c.PublishDate, c.FirstSeen, c.HoldUntil, c.StageAt = fromUnix(pub.Int64), fromUnix(first), fromUnix(hold), fromUnix(stage)
		if decided.Valid {
			t := fromUnix(decided.Int64)
			c.DecidedAt = &t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Candidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM candidates `+where, args...)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

// List returns candidates, newest first, optionally filtered by statuses.
func (s *Store) List(ctx context.Context, statuses []Status, limit int) ([]Candidate, error) {
	cs, _, err := s.Page(ctx, PageOpts{Statuses: statuses, Limit: limit})
	return cs, err
}

// PageOpts selects one page of candidates for Page.
type PageOpts struct {
	Statuses []Status // empty: every status
	Limit    int      // entries per page; <= 0 or > 1000 means 200
	Offset   int      // entries to skip
	// Grouped counts and pages by entry rather than by release: the releases
	// sharing a group key are one entry, and a page never splits a group.
	// With a Filter, an entry is on the page when any of its releases match,
	// and all of its releases with one of Statuses are returned, those that
	// don't match marked FilteredOut, so the UI can tell which of them the
	// engine would pick.
	Grouped bool
	Filter
}

// Filter narrows a page of candidates. The zero value matches everything.
type Filter struct {
	// Search matches, case-insensitively, a substring of the release title,
	// media title, item label, indexer, source or reason.
	Search    string
	Instances []string // empty: every instance
	Protocols []string // empty: every protocol
	// Unmatched selects by whether the *arr matched the release to anything in
	// its library (see Candidate.Unmatched).
	Unmatched UnmatchedFilter
}

// UnmatchedFilter is Filter.Unmatched.
type UnmatchedFilter string

const (
	UnmatchedAny     UnmatchedFilter = ""
	UnmatchedExclude UnmatchedFilter = "exclude" // only releases that matched something
	UnmatchedOnly    UnmatchedFilter = "only"    // only releases that matched nothing
)

func (f Filter) isZero() bool {
	return f.Search == "" && len(f.Instances) == 0 && len(f.Protocols) == 0 && f.Unmatched == UnmatchedAny
}

// ids runs a query selecting candidate ids and returns them as a set.
func (s *Store) ids(ctx context.Context, q string, args ...any) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// searchCols are the columns Filter.Search looks in.
var searchCols = []string{"title", "media_title", "item_label", "indexer", "source", "reason"}

// likeEscaper escapes LIKE wildcards in a search term (ESCAPE '\').
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// pageWhere is the WHERE clause (empty, or starting with "WHERE ") and its
// arguments for statuses and f.
func pageWhere(statuses []Status, f Filter) (string, []any) {
	var conds []string
	var args []any
	in := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		conds = append(conds, col+` IN (`+placeholders(len(vals))+`)`)
		for _, v := range vals {
			args = append(args, v)
		}
	}
	sts := make([]string, len(statuses))
	for i, st := range statuses {
		sts[i] = string(st)
	}
	in("status", sts)
	in("instance", f.Instances)
	in("protocol", f.Protocols)
	switch f.Unmatched {
	case UnmatchedExclude:
		conds = append(conds, `unmatched=0`)
	case UnmatchedOnly:
		conds = append(conds, `unmatched=1`)
	}
	for _, term := range strings.Fields(f.Search) {
		// Every word must appear, in any of the columns.
		like := "%" + likeEscaper.Replace(term) + "%"
		ors := make([]string, len(searchCols))
		for i, col := range searchCols {
			ors[i] = col + ` LIKE ? ESCAPE '\'`
			args = append(args, like)
		}
		conds = append(conds, `(`+strings.Join(ors, ` OR `)+`)`)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return `WHERE ` + strings.Join(conds, ` AND `), args
}

// entryKey is the SQL for a candidate's entry: its group, or the release alone
// when it has no group key (as the web UI groups the queue).
const entryKey = `CASE WHEN group_key='' THEN '#'||id ELSE group_key END`

// entryDue is the SQL for an entry's due time, for use with GROUP BY entryKey:
// the earliest hold of its releases that share the delay timer, or of all of
// them when every one skips the delay. It is the time the web UI counts down to.
const entryDue = `COALESCE(MIN(CASE WHEN skip_delay=0 THEN hold_until END), MIN(hold_until))`

// Page returns one page of candidates, newest first (by decision time when
// every status is final, else by when first seen), and the total number of
// entries (releases, or groups and lone releases when Grouped) matching opts.
// Grouped, the releases of an entry are adjacent and entries are ordered by
// their due time (entryDue), soonest first, then by age, oldest first.
func (s *Store) Page(ctx context.Context, opts PageOpts) ([]Candidate, int, error) {
	limit := opts.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	offset := max(opts.Offset, 0)
	where, args := pageWhere(opts.Statuses, opts.Filter)
	total, err := s.countEntries(ctx, where, args, opts.Grouped)
	if err != nil {
		return nil, 0, err
	}
	var cs []Candidate
	if opts.Grouped {
		// Entries are picked by the filter; their releases only by status.
		swhere, sargs := pageWhere(opts.Statuses, Filter{})
		// The due time counts all of an entry's releases with one of the
		// statuses, filtered out or not, as the UI's countdown does.
		page := `WITH due AS (SELECT ` + entryKey + ` AS k, ` + entryDue + ` AS due, MIN(id) AS oldest FROM candidates ` +
			swhere + ` GROUP BY k), ` +
			`page AS (SELECT k, due, oldest FROM due WHERE k IN (SELECT ` + entryKey + ` FROM candidates ` + where +
			`) ORDER BY due, oldest LIMIT ? OFFSET ?) `
		pargs := append(append(append([]any{}, sargs...), args...), limit, offset)
		q := page + `SELECT ` + cols + ` FROM candidates JOIN page ON ` + entryKey + `=page.k ` + swhere +
			` ORDER BY page.due, page.oldest, id DESC`
		rows, err := s.db.QueryContext(ctx, q, append(append([]any{}, pargs...), sargs...)...)
		if err != nil {
			return nil, 0, err
		}
		cs, err = scan(rows)
		if err != nil {
			return nil, 0, err
		}
		if !opts.Filter.isZero() {
			match, err := s.ids(ctx, page+`SELECT id FROM candidates JOIN page ON `+entryKey+`=page.k `+where,
				append(append([]any{}, pargs...), args...)...)
			if err != nil {
				return nil, 0, err
			}
			for i := range cs {
				cs[i].FilteredOut = !match[cs[i].ID]
			}
		}
	} else {
		// Final releases (the Upgraded and Rejected tabs) are listed by when
		// they were decided, the time the UI shows: a release first seen long
		// ago can be imported or rejected after newer ones.
		order := `id DESC`
		if allTerminal(opts.Statuses) {
			order = `COALESCE(NULLIF(decided_at, 0), first_seen) DESC, id DESC`
		}
		cs, err = s.query(ctx, where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
		if err != nil {
			return nil, 0, err
		}
	}
	return cs, total, nil
}

// allTerminal reports whether statuses is non-empty and every one is final.
func allTerminal(statuses []Status) bool {
	for _, st := range statuses {
		if !st.Terminal() {
			return false
		}
	}
	return len(statuses) > 0
}

// CountEntries returns the number of entries with one of statuses (every
// status if empty): groups count once, and releases without a group key count
// alone.
func (s *Store) CountEntries(ctx context.Context, statuses ...Status) (int, error) {
	where, args := pageWhere(statuses, Filter{})
	return s.countEntries(ctx, where, args, true)
}

func (s *Store) countEntries(ctx context.Context, where string, args []any, grouped bool) (int, error) {
	what := `COUNT(*)`
	if grouped {
		what = `COUNT(DISTINCT ` + entryKey + `)`
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT `+what+` FROM candidates `+where, args...).Scan(&n)
	return n, err
}

func placeholders(n int) string {
	b := make([]byte, 0, n*2)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}

func (s *Store) Get(ctx context.Context, id int64) (*Candidate, error) {
	cs, err := s.query(ctx, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, sql.ErrNoRows
	}
	return &cs[0], nil
}

// GroupHoldUntil returns the hold deadline already set for a group's held
// candidates, and the delay factor that set it. Releases queued with SkipDelay
// don't count: they don't start the shared delay timer.
func (s *Store) GroupHoldUntil(ctx context.Context, groupKey string) (time.Time, float64, bool, error) {
	var t int64
	var f float64
	err := s.db.QueryRowContext(ctx,
		`SELECT hold_until, delay_factor FROM candidates WHERE group_key=? AND status=? AND skip_delay=0
		ORDER BY hold_until LIMIT 1`,
		groupKey, StatusHeld).Scan(&t, &f)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, false, nil
	}
	return fromUnix(t), f, err == nil, err
}

// SetGroupHoldUntil moves the hold deadline of a group's held candidates. The
// delay is no longer the one delay_factor scaled, so their factor is cleared.
func (s *Store) SetGroupHoldUntil(ctx context.Context, groupKey string, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET hold_until=?, delay_factor=0 WHERE group_key=? AND status=?`,
		unix(t), groupKey, StatusHeld)
	return err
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

// Held returns a group's held candidates, best first. On a tie the release
// covering more items (a season pack over a single episode) comes first.
func (s *Store) Held(ctx context.Context, groupKey string) ([]Candidate, error) {
	return s.query(ctx, `WHERE group_key=? AND status=?
		ORDER BY quality_rank DESC, format_score DESC, revision DESC, json_array_length(item_ids) DESC, first_seen ASC`,
		groupKey, StatusHeld)
}

// InFlight returns candidates that are downloading, downloaded or importing, oldest first.
func (s *Store) InFlight(ctx context.Context) ([]Candidate, error) {
	return s.query(ctx, `WHERE status IN (?,?,?) ORDER BY id`, Active[0], Active[1], Active[2])
}

// Unfinished returns candidates that are held or in flight, oldest first.
func (s *Store) Unfinished(ctx context.Context) ([]Candidate, error) {
	return s.query(ctx, `WHERE status IN (?,?,?,?) ORDER BY id`, StatusHeld, Active[0], Active[1], Active[2])
}

func (s *Store) SetStatus(ctx context.Context, id int64, st Status, reason string) error {
	var decided any
	if st.Terminal() {
		decided = unix(time.Now())
	}
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET status=?, reason=?, decided_at=?, stage_at=? WHERE id=?`,
		st, reason, decided, unix(time.Now()), id)
	return err
}

// Queue waits: a group is held while the *arr is still downloading a release
// for one of its items that has no file yet. queue_wait records when each held
// candidate started waiting, so the time spent waiting can be left out of max_hold.

// QueueWaiting reports whether a group's held candidates are waiting on the *arr's queue.
func (s *Store) QueueWaiting(ctx context.Context, groupKey string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM candidates WHERE group_key=? AND status=? AND queue_wait>0`,
		groupKey, StatusHeld).Scan(&n)
	return n > 0, err
}

// StartQueueWait marks a group's held candidates as waiting on the *arr's queue
// from now on. It reports whether any candidate started waiting.
func (s *Store) StartQueueWait(ctx context.Context, groupKey string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE candidates SET queue_wait=? WHERE group_key=? AND status=? AND queue_wait=0`,
		unix(now), groupKey, StatusHeld)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// EndQueueWait ends a group's queue wait. Each candidate's hold deadline moves
// on by the time it spent waiting after it was due, which pauses max_hold for
// the wait; a candidate whose delay is still running is left as it is.
func (s *Store) EndQueueWait(ctx context.Context, groupKey string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates
		SET hold_until = hold_until + MAX(0, ? - MAX(hold_until, queue_wait)), queue_wait=0
		WHERE group_key=? AND status=? AND queue_wait>0`,
		unix(now), groupKey, StatusHeld)
	return err
}

// SetGroupReason annotates a group's held candidates whose hold ended by due
// (e.g. "outside schedule"); those still waiting out their delay keep theirs.
func (s *Store) SetGroupReason(ctx context.Context, groupKey, reason string, due time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET reason=? WHERE group_key=? AND status=? AND hold_until<=?`,
		reason, groupKey, StatusHeld, unix(due))
	return err
}

// RecordUpgrade records that candidateID upgraded itemIDs. Items also in
// repacks were a proper/repack of the existing file's quality.
func (s *Store) RecordUpgrade(ctx context.Context, instance string, itemIDs, repacks []int, candidateID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range itemIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO upgrades (instance, item_id, candidate_id, at, repack) VALUES (?,?,?,?,?)`,
			instance, id, candidateID, unix(time.Now()), slices.Contains(repacks, id)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpgradeCount returns how many times an item was upgraded, leaving out
// propers/repacks when excludeRepacks is set.
func (s *Store) UpgradeCount(ctx context.Context, instance string, itemID int, excludeRepacks bool) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM upgrades WHERE instance=? AND item_id=? AND (repack=0 OR NOT ?)`,
		instance, itemID, excludeRepacks).Scan(&n)
	return n, err
}

// Block records a release that failed so it is not tried again.
func (s *Store) Block(ctx context.Context, instance, title, reason string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO blocklist (instance, title, reason, at) VALUES (?,?,?,?)
		ON CONFLICT(instance, title) DO UPDATE SET reason=excluded.reason, at=excluded.at`,
		instance, title, reason, unix(time.Now()))
	return err
}

func (s *Store) Blocked(ctx context.Context, instance, title string) (string, bool, error) {
	var reason string
	err := s.db.QueryRowContext(ctx, `SELECT reason FROM blocklist WHERE instance=? AND title=?`, instance, title).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return reason, err == nil, err
}

// PurgeDecided deletes candidates in a final status that were decided before
// cutoff, or before unmatchedCutoff for unmatched releases, and returns how
// many matched and unmatched releases were removed. Upgrades (imported or
// pushed) are never removed here: they stay until their media leaves the
// library (see Upgraded and DeleteUpgraded).
func (s *Store) PurgeDecided(ctx context.Context, cutoff, unmatchedCutoff time.Time) (matched, unmatched int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	purge := func(isUnmatched int, before time.Time) (int64, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM candidates
			WHERE status NOT IN (?,?,?,?,?,?)
			AND unmatched=?
			AND COALESCE(NULLIF(decided_at, 0), NULLIF(stage_at, 0), first_seen) < ?
			AND id NOT IN (SELECT candidate_id FROM upgrades)`,
			StatusHeld, StatusDownloading, StatusDownloaded, StatusImporting, StatusImported, StatusPushed,
			isUnmatched, unix(before))
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	if matched, err = purge(0, cutoff); err != nil {
		return 0, 0, err
	}
	if unmatched, err = purge(1, unmatchedCutoff); err != nil {
		return 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	return matched, unmatched, nil
}

// Upgraded returns an instance's imported and pushed candidates, oldest first.
func (s *Store) Upgraded(ctx context.Context, instance string) ([]Candidate, error) {
	return s.query(ctx, `WHERE instance=? AND status IN (?,?) ORDER BY id`, instance, StatusImported, StatusPushed)
}

// DeleteUpgraded removes an imported or pushed candidate together with its
// upgrade history rows.
func (s *Store) DeleteUpgraded(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM upgrades WHERE candidate_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM candidates WHERE id=? AND status IN (?,?)`,
		id, StatusImported, StatusPushed); err != nil {
		return err
	}
	return tx.Commit()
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
