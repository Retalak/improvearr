package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Clusters: held and in-flight releases of one instance that share an item
// (a season pack and single episodes of that season, say) form a cluster. A
// cluster's releases share one group key, so they share the delay timer and
// are handled together when it ends. A release whose items overlap no
// unfinished release starts a cluster of its own, keyed as before by its item
// IDs. Releases passed through for missing items ("missing:" keys) are never
// clustered.

// unfinishedSQL matches the statuses of releases that still take part in a cluster.
const unfinishedSQL = `status IN ('held','downloading','downloaded','importing')`

// RelatedGroups returns the group keys of an instance's held or in-flight
// releases that share an item with itemIDs, oldest group first.
func (s *Store) RelatedGroups(ctx context.Context, instance string, itemIDs []int) ([]string, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	args := []any{instance}
	for _, id := range itemIDs {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.group_key, MIN(c.id) AS oldest
		FROM candidates c, json_each(c.item_ids) j
		WHERE c.instance=? AND `+unfinishedSQL+` AND c.group_key<>'' AND c.group_key NOT LIKE 'missing:%'
			AND j.value IN (`+placeholders(len(itemIDs))+`)
		GROUP BY c.group_key ORDER BY oldest`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		var oldest int64
		if err := rows.Scan(&k, &oldest); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// FreeGroupKey returns key, or key with a "#n" suffix if held or in-flight
// releases already use key. That happens when a cluster outlives the release
// it was named after, and a new release for the same items overlaps none of
// the cluster's remaining releases.
func (s *Store) FreeGroupKey(ctx context.Context, key string) (string, error) {
	base, k := key, key
	for n := 2; ; n++ {
		var used int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM candidates WHERE group_key=? AND `+unfinishedSQL,
			k).Scan(&used); err != nil {
			return "", err
		}
		if used == 0 {
			return k, nil
		}
		k = fmt.Sprintf("%s#%d", base, n)
	}
}

// MergeGroups moves the held and in-flight releases of the groups in others
// into group into. The merged group's held releases that share the delay
// timer (all but those queued with SkipDelay) get the earliest deadline among
// them, and the delay factor that set it: the delay runs from the cluster's
// first release.
func (s *Store) MergeGroups(ctx context.Context, into string, others []string) error {
	others = slices.DeleteFunc(slices.Clone(others), func(k string) bool { return k == into })
	if len(others) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mergeGroups(ctx, tx, into, others); err != nil {
		return err
	}
	return tx.Commit()
}

func mergeGroups(ctx context.Context, tx *sql.Tx, into string, others []string) error {
	args := []any{into}
	for _, k := range others {
		args = append(args, k)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE candidates SET group_key=? WHERE group_key IN (`+
		placeholders(len(others))+`) AND `+unfinishedSQL, args...); err != nil {
		return err
	}
	var t int64
	var f float64
	err := tx.QueryRowContext(ctx, `SELECT hold_until, delay_factor FROM candidates
		WHERE group_key=? AND status=? AND skip_delay=0 ORDER BY hold_until LIMIT 1`, into, StatusHeld).Scan(&t, &f)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE candidates SET hold_until=?, delay_factor=?
		WHERE group_key=? AND status=? AND skip_delay=0`, t, f, into, StatusHeld)
	return err
}

// MergeOverlapping merges groups of held and in-flight releases that share an
// item into clusters. Databases from before clusters, where only releases for
// exactly the same items were grouped, need it once; it is cheap and safe to
// run on every start.
func (s *Store) MergeOverlapping(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id, instance, group_key, item_ids FROM candidates
		WHERE `+unfinishedSQL+` AND group_key<>'' AND group_key NOT LIKE 'missing:%' ORDER BY id`)
	if err != nil {
		return err
	}
	// Union-find over group keys: groups sharing an item are one cluster.
	parent := map[string]string{}
	var find func(string) string
	find = func(k string) string {
		if parent[k] != k {
			parent[k] = find(parent[k])
		}
		return parent[k]
	}
	var order []string           // group keys, oldest first
	owner := map[string]string{} // "instance/item" -> a group holding it
	for rows.Next() {
		var id int64
		var inst, key, ids string
		if err := rows.Scan(&id, &inst, &key, &ids); err != nil {
			rows.Close()
			return err
		}
		if _, ok := parent[key]; !ok {
			parent[key] = key
			order = append(order, key)
		}
		var items []int
		_ = json.Unmarshal([]byte(ids), &items)
		for _, it := range items {
			k := fmt.Sprintf("%s/%d", inst, it)
			if o, ok := owner[k]; ok {
				a, b := find(o), find(key)
				if a != b {
					// The older group names the cluster.
					if slices.Index(order, a) > slices.Index(order, b) {
						a, b = b, a
					}
					parent[b] = a
				}
			} else {
				owner[k] = key
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	members := map[string][]string{}
	for _, k := range order {
		if r := find(k); r != k {
			members[r] = append(members[r], k)
		}
	}
	for into, others := range members {
		if err := mergeGroups(ctx, tx, into, others); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GroupInFlight returns a group's releases that are downloading, downloaded or importing.
func (s *Store) GroupInFlight(ctx context.Context, groupKey string) ([]Candidate, error) {
	return s.query(ctx, `WHERE group_key=? AND status IN (?,?,?) ORDER BY id`,
		groupKey, Active[0], Active[1], Active[2])
}

// SupersedeCovered marks a group's held releases whose items are all among
// winner's itemIDs as superseded: winner covers them and was preferred. With
// dueBy set, only releases whose hold ended by then are superseded; those
// still waiting out their delay stay held, to be re-checked against the
// library once the winner is done.
func (s *Store) SupersedeCovered(ctx context.Context, groupKey string, winner int64, itemIDs []int, dueBy *time.Time, reason string) error {
	held, err := s.Held(ctx, groupKey)
	if err != nil {
		return err
	}
	var ids []any
	for _, c := range held {
		if c.ID == winner || (dueBy != nil && c.HoldUntil.After(*dueBy)) {
			continue
		}
		if !slices.ContainsFunc(c.ItemIDs, func(id int) bool { return !slices.Contains(itemIDs, id) }) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `UPDATE candidates SET status=?, reason=?, decided_at=? WHERE status=? AND id IN (`+
		placeholders(len(ids))+`)`, append([]any{StatusSuperseded, reason, unix(time.Now()), StatusHeld}, ids...)...)
	return err
}

// RecentlyPushed returns the title of a release of the group pushed to the
// *arr since then, if there is one.
func (s *Store) RecentlyPushed(ctx context.Context, groupKey string, since time.Time) (string, bool, error) {
	var title string
	err := s.db.QueryRowContext(ctx, `SELECT title FROM candidates WHERE group_key=? AND status=? AND decided_at>=?
		ORDER BY decided_at DESC LIMIT 1`, groupKey, StatusPushed, unix(since)).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return title, err == nil, err
}

// ImportedOverlapping returns the title of the release of a group most
// recently imported since since that imported one of itemIDs, or "".
func (s *Store) ImportedOverlapping(ctx context.Context, groupKey string, itemIDs []int, since time.Time) (string, error) {
	cs, err := s.query(ctx, `WHERE group_key=? AND status=? AND decided_at>=? ORDER BY decided_at DESC, id DESC`,
		groupKey, StatusImported, unix(since))
	if err != nil {
		return "", err
	}
	for _, c := range cs {
		if slices.ContainsFunc(c.Owned(), func(id int) bool { return slices.Contains(itemIDs, id) }) {
			return c.Title, nil
		}
	}
	return "", nil
}

// StartInflightWait records that a held release started waiting on another
// release of its group at now, unless it already was.
func (s *Store) StartInflightWait(ctx context.Context, id int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET inflight_wait=? WHERE id=? AND status=? AND inflight_wait=0`,
		unix(now), id, StatusHeld)
	return err
}

// EndInflightWait ends a held release's wait on another release. Its hold
// deadline moves on by the time it spent waiting after it was due, so the
// wait doesn't count toward max_hold.
func (s *Store) EndInflightWait(ctx context.Context, c *Candidate, now time.Time) error {
	if c.InflightWait.IsZero() {
		return nil
	}
	from := c.InflightWait
	if c.HoldUntil.After(from) {
		from = c.HoldUntil
	}
	if now.After(from) {
		c.HoldUntil = c.HoldUntil.Add(now.Sub(from))
	}
	c.InflightWait = time.Time{}
	_, err := s.db.ExecContext(ctx, `UPDATE candidates SET hold_until=?, inflight_wait=0 WHERE id=?`, unix(c.HoldUntil), c.ID)
	return err
}

// LastEndedOverlapping returns when a grabbed release of a group that was to
// import one of itemIDs last failed or was rejected, since since.
func (s *Store) LastEndedOverlapping(ctx context.Context, groupKey string, itemIDs []int, since time.Time) (time.Time, string, bool, error) {
	cs, err := s.query(ctx, `WHERE group_key=? AND status IN (?,?) AND decided_at>=?
		AND (owned_ids<>'' OR download_id<>'') ORDER BY decided_at DESC, id DESC`,
		groupKey, StatusFailed, StatusRejected, unix(since))
	if err != nil {
		return time.Time{}, "", false, err
	}
	for _, c := range cs {
		if slices.ContainsFunc(c.Owned(), func(id int) bool { return slices.Contains(itemIDs, id) }) {
			return *c.DecidedAt, c.Title, true, nil
		}
	}
	return time.Time{}, "", false, nil
}
