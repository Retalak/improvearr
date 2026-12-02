package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The starter config must spell out the built-in defaults, so it changes
// nothing but dry_run compared with an empty file.
func TestStarterMatchesDefaults(t *testing.T) {
	got, err := Parse(starter, "starter.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !got.DryRun {
		t.Fatal("the starter config should have dry_run on")
	}
	want, err := Parse([]byte("dry_run: true\n"), "defaults")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("starter config differs from the defaults:\n got %+v\nwant %+v", got, want)
	}
}

func TestWriteStarter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := WriteStarter(path, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", fi.Mode().Perm())
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	// An existing file is never replaced.
	if err := os.WriteFile(path, []byte("dry_run: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteStarter(path, 0o600); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("err = %v, want ErrExist", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "dry_run: false\n" {
		t.Fatalf("existing file was changed: %q", b)
	}
}

func TestWriteStarterMissingFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "typo", "config.yml")
	if err := WriteStarter(path, 0o600); err == nil {
		t.Fatal("expected an error for a folder that doesn't exist")
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the missing folder should not be created")
	}
}
