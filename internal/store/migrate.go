package store

import (
	"database/sql"
	"fmt"
	"os"
)

// migrations upgrade the database schema one step at a time: migrations[i]
// takes a database at schema version i to version i+1, and the schema version
// is kept in SQLite's user_version. A new database runs every step.
//
// To change the schema, append a step (ALTER TABLE, CREATE INDEX, copying data
// into a new table, ...). Never edit or remove a step that has been released:
// existing databases have already run it.
var migrations = []func(*sql.Tx) error{
	// 1: the v0.1.0 schema. Databases from before versioning (user_version 0)
	// already have most of it; CREATE ... IF NOT EXISTS leaves that in place.
	func(tx *sql.Tx) error {
		_, err := tx.Exec(schemaV1)
		return err
	},
}

// SchemaVersion is the database schema version this build writes.
func SchemaVersion() int { return len(migrations) }

// migrate brings the database at path up to len(steps). Before upgrading a
// database that already has a schema version, it saves a copy next to it
// (<path>.v<N>.bak), so going back to the previous release only needs that
// copy restored. A database newer than this build is refused rather than
// guessed at.
func migrate(db *sql.DB, path string, steps []func(*sql.Tx) error) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("reading the database schema version: %w", err)
	}
	latest := len(steps)
	if version > latest {
		return fmt.Errorf("the database has schema version %d, but this version of improvearr only knows up to %d: "+
			"it was used by a newer improvearr. Run that version again, or restore a backup of the database", version, latest)
	}
	if version == latest {
		return nil
	}
	if version > 0 {
		if err := backup(db, fmt.Sprintf("%s.v%d.bak", path, version)); err != nil {
			return err
		}
	}
	for v := version; v < latest; v++ {
		if err := step(db, v+1, steps[v]); err != nil {
			return fmt.Errorf("upgrading the database to schema version %d: %w", v+1, err)
		}
	}
	return nil
}

// step runs one migration and records its version in the same transaction, so
// a failed step leaves the database as it was.
func step(db *sql.DB, version int, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	// PRAGMA doesn't take parameters; version is an int.
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		return err
	}
	return tx.Commit()
}

// backup writes a consistent copy of the database to dst, replacing an older
// copy of the same version.
func backup(db *sql.DB, dst string) error {
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backing up the database: %w", err)
	}
	if _, err := db.Exec(`VACUUM INTO ?`, dst); err != nil {
		return fmt.Errorf("backing up the database to %s: %w", dst, err)
	}
	// It holds the same secrets as the database itself.
	if err := os.Chmod(dst, FileMode); err != nil {
		return fmt.Errorf("backing up the database: %w", err)
	}
	return nil
}
