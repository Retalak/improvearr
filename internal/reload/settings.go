package reload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/settings"
)

// The Reloader backs the Settings page: it reads config.yml for editing,
// writes the edited settings back and applies them, and replaces the API key
// saved in the database.

func version(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// Settings returns config.yml as the Settings page edits it.
func (r *Reloader) Settings(ctx context.Context) (*settings.Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, err := os.ReadFile(r.Path)
	if err != nil {
		return nil, err
	}
	doc, err := settings.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", r.Path, err)
	}
	js, err := settings.ToJSON(settings.Mask(doc))
	if err != nil {
		return nil, err
	}
	snap := &settings.Snapshot{Version: version(raw), Path: r.Path, Config: js, Restart: []string{},
		APIKey: r.apiKeyInfo()}
	// Settings saved to the file that the running app can't pick up yet.
	if cfg, err := config.Parse(raw, r.Path); err == nil {
		if restart := restartRequired(r.cur, cfg); restart != nil {
			snap.Restart = restart
		}
	}
	return snap, nil
}

func (r *Reloader) apiKeyInfo() settings.APIKey {
	srv := r.cur.Server
	return settings.APIKey{Source: srv.APIKeySource, Regenerable: srv.APIKeySource == config.APIKeyFromDatabase,
		Ignored: srv.APIKeyIgnored}
}

// SaveSettings merges an edited document (JSON, as Settings returned it) into
// config.yml, writes the file and applies it. ver is the Version the document
// was read at: if the file has changed since, nothing is saved and the error
// is settings.ErrConflict. A document that doesn't validate or can't be
// applied is a *settings.InvalidError, and the file is left as it is.
func (r *Reloader) SaveSettings(ctx context.Context, doc []byte, ver string) (*settings.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, err := os.ReadFile(r.Path)
	if err != nil {
		return nil, err
	}
	if ver != "" && ver != version(raw) {
		return nil, settings.ErrConflict
	}
	old, err := settings.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", r.Path, err)
	}
	updated, err := settings.FromJSON(doc)
	if err != nil {
		return nil, settings.Invalid(fmt.Errorf("the settings are not valid JSON: %w", err))
	}
	if err := settings.Unmask(updated, old); err != nil {
		return nil, err
	}
	out, err := settings.Encode(settings.Merge(old, updated))
	if err != nil {
		return nil, settings.Invalid(err)
	}

	var writeErr error
	write := func() error {
		if err := writeConfig(r.Path, raw, out); err != nil {
			writeErr = fmt.Errorf("saving %s: %w", r.Path, err)
			return writeErr
		}
		r.hash = fingerprint(out, secretFilesOf(r.cur)) // the watcher must not reload what was just applied
		return nil
	}
	changes, restart, err := r.applyLocked(ctx, out, write)
	if err != nil {
		var invalid *settings.InvalidError
		if writeErr == nil && !errors.As(err, &invalid) {
			err = settings.Invalid(err) // the settings were rejected; the file is unchanged
		}
		r.Log.Warn("settings not saved", "err", err)
		return nil, err
	}
	r.hash = fingerprint(out, secretFilesOf(r.cur)) // with the secret files of the new config
	r.Log.Info("settings saved from the web UI", "path", r.Path)
	if len(changes) == 0 {
		r.Activity.Printf(activity.Info, "settings saved from the web UI (no changes to apply)")
	}
	if changes == nil {
		changes = []string{}
	}
	if restart == nil {
		restart = []string{}
	}
	return &settings.Result{Version: version(out), Changes: changes, Restart: restart}, nil
}

// writeConfig replaces the config file with data, keeping its permissions.
// It writes a temporary file next to it and renames it into place, so the
// watcher never reads it half written. When the file is bind-mounted on its
// own (Docker), a rename can't replace it and it is overwritten in place.
// The previous content is kept as <path>.bak.
func writeConfig(path string, prev, data []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	_ = os.WriteFile(path+".bak", prev, mode) // best effort: the directory may be read-only
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err == nil {
		name := tmp.Name()
		_, err = tmp.Write(data)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(name, mode)
		}
		if err == nil {
			err = os.Rename(name, path)
		}
		if err == nil {
			return nil
		}
		os.Remove(name)
	}
	return os.WriteFile(path, data, mode)
}

// LegacyLoginKeys are the server settings that held the UI login before it
// moved to the database.
var LegacyLoginKeys = []string{"username", "password", "password_file", "password_hash", "password_hash_file"}

// RemoveLegacyLogin removes the old UI login settings (LegacyLoginKeys) from
// the config file at path, keeping everything else as it is. config.yml.bak
// is replaced too, so no copy of the password is left behind. It returns the
// file's new content, or nil if there was nothing to remove.
func RemoveLegacyLogin(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := settings.Parse(raw)
	if err != nil {
		return nil, err
	}
	if !settings.RemoveServerKeys(doc, LegacyLoginKeys...) {
		return nil, nil
	}
	out, err := settings.Encode(doc)
	if err != nil {
		return nil, err
	}
	// The backup gets the new content too: the old one holds the password.
	if err := writeConfig(path, out, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RegenerateAPIKey replaces the API key saved in the database with a new one
// and uses it from now on. A key from the config or IMPROVEARR_API_KEY can't
// be replaced this way: it would still take precedence over the saved one.
func (r *Reloader) RegenerateAPIKey(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.cur.Server.APIKeySource {
	case config.APIKeyFromDatabase:
	case config.APIKeyFromConfig:
		return "", settings.Invalid(errors.New("the API key is set by server.api_key in the config file; change it there"))
	case config.APIKeyFromFile:
		return "", settings.Invalid(fmt.Errorf("the API key is read from %s (server.api_key_file); change it there", r.cur.Server.APIKeyFile))
	case config.APIKeyFromEnv:
		return "", settings.Invalid(errors.New("the API key is set by the IMPROVEARR_API_KEY environment variable; change it there"))
	default:
		return "", settings.Invalid(errors.New("the API key can't be regenerated"))
	}
	if r.Store == nil {
		return "", errors.New("no database to save the API key in")
	}
	k, err := config.RegenerateAPIKey(ctx, r.Store)
	if err != nil {
		return "", err
	}
	cfg := *r.cur // the running config is shared read-only: replace it, don't change it
	cfg.Server.APIKey = k
	r.cur = &cfg
	if r.API != nil {
		r.API.SetConfig(&cfg)
	}
	r.Log.Info("API key regenerated from the web UI")
	r.Activity.Printf(activity.Info, "API key regenerated from the web UI; update autobrr and other webhooks to use the new key")
	return k, nil
}

// DecodeSettingsEntity decodes one entry of the Settings page's document (an
// instance, download client, Prowlarr or Tracearr, as JSON) into out, a
// pointer to its config type. Secret placeholders in it are replaced with the
// secrets saved in config.yml, so an entry can be tested before it is saved.
func (r *Reloader) DecodeSettingsEntity(ctx context.Context, doc []byte, out any) error {
	r.mu.Lock()
	raw, err := os.ReadFile(r.Path)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	old, err := settings.Parse(raw)
	if err != nil {
		return fmt.Errorf("reading %s: %w", r.Path, err)
	}
	n, err := settings.FromJSON(doc)
	if err != nil {
		return settings.Invalid(fmt.Errorf("not valid JSON: %w", err))
	}
	if err := settings.Unmask(n, old); err != nil {
		return err
	}
	if err := n.Decode(out); err != nil {
		return settings.Invalid(err)
	}
	if err := config.ReadSecretFiles(out); err != nil {
		return settings.Invalid(err)
	}
	return nil
}
