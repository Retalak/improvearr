package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenSetsSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, s.db); got != SchemaVersion() {
		t.Fatalf("user_version = %d, want %d", got, SchemaVersion())
	}
	_ = s.Close()
	// Opening it again changes nothing and makes no backup.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if m, _ := filepath.Glob(path + ".v*.bak"); len(m) != 0 {
		t.Fatalf("unexpected backups: %v", m)
	}
}

// A database from before schema versioning (user_version 0, tables present)
// keeps its rows.
func TestOpenUnversionedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1 + `INSERT INTO state (key, value) VALUES ('k', 'v');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, ok, err := s.GetString(t.Context(), "k"); err != nil || !ok || v != "v" {
		t.Fatalf("GetString = %q, %v, %v", v, ok, err)
	}
	if got := userVersion(t, s.db); got != SchemaVersion() {
		t.Fatalf("user_version = %d, want %d", got, SchemaVersion())
	}
}

func TestMigrateStepsAndBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	steps := []func(*sql.Tx) error{
		func(tx *sql.Tx) error { _, err := tx.Exec(`CREATE TABLE t (a INTEGER)`); return err },
	}
	if err := migrate(db, path, steps); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".v0.bak"); !os.IsNotExist(err) {
		t.Fatal("a new database should not be backed up")
	}
	if _, err := db.Exec(`INSERT INTO t (a) VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	steps = append(steps, func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE t ADD COLUMN b TEXT NOT NULL DEFAULT 'x'`)
		return err
	})
	if err := migrate(db, path, steps); err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, db); got != 2 {
		t.Fatalf("user_version = %d, want 2", got)
	}
	var b string
	if err := db.QueryRow(`SELECT b FROM t`).Scan(&b); err != nil || b != "x" {
		t.Fatalf("b = %q, %v", b, err)
	}
	fi, err := os.Stat(path + ".v1.bak")
	if err != nil {
		t.Fatalf("backup of version 1: %v", err)
	}
	if fi.Mode().Perm() != FileMode {
		t.Fatalf("backup mode = %v, want %v", fi.Mode().Perm(), os.FileMode(FileMode))
	}
	bak, err := sql.Open("sqlite", "file:"+path+".v1.bak")
	if err != nil {
		t.Fatal(err)
	}
	defer bak.Close()
	if got := userVersion(t, bak); got != 1 {
		t.Fatalf("backup user_version = %d, want 1", got)
	}
}

func TestMigrateFailedStepRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	steps := []func(*sql.Tx) error{
		func(tx *sql.Tx) error {
			if _, err := tx.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
				return err
			}
			_, err := tx.Exec(`NOT SQL`)
			return err
		},
	}
	if err := migrate(db, path, steps); err == nil {
		t.Fatal("want an error")
	}
	if got := userVersion(t, db); got != 0 {
		t.Fatalf("user_version = %d, want 0", got)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='t'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("table t left behind: %d, %v", n, err)
	}
}

func TestOpenRefusesNewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 999`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "newer improvearr") {
		t.Fatalf("Open = %v, want a newer-database error", err)
	}
}
