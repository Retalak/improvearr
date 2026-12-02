package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// starter is the config written when none exists: the built-in defaults,
// with dry_run on and every service left for the user to add.
//
//go:embed starter.yml
var starter []byte

// WriteStarter creates path with the starter config, readable only by its
// owner (mode). It never replaces an existing file, and it doesn't create
// missing directories: a config path in a folder that doesn't exist is more
// likely a typo than a place to start from, so that is reported instead.
func WriteStarter(path string, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if fi, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("config file %s not found, and its folder %s doesn't exist either: "+
				"check the path, or create the folder to have a default config written there", path, dir)
		}
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("config file %s: %s is not a folder", path, dir)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(starter); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}
