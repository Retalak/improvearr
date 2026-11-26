package reload

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/api"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/store"
)

// ErrUnchanged is returned by Reload when the file holds no setting changes.
var ErrUnchanged = errors.New("no settings changed")

// Reloader applies a changed config file to the running app.
//
// Applied live: rules, dry_run, instance and download client settings
// (including adding and removing them), Prowlarr, Tracearr, tick_interval,
// activity_log, and the server's API key and username/password.
//
// Not applied until a restart: database and server.listen. A reload that
// changes them logs a warning and keeps using the running values.
//
// A reload that fails validation, or that removes an instance or download
// client releases in the queue still depend on, changes nothing.
type Reloader struct {
	Path     string
	Log      *slog.Logger
	Activity *activity.Log
	Store    *store.Store
	Engine   *engine.Engine
	API      *api.Server
	Builder  *Builder
	Prowlarr *ProwlarrRunner

	mu   sync.Mutex
	cur  *config.Config
	hash [32]byte // fingerprint of the file content (and secret files) last loaded or tried
}

// fingerprint identifies a config file's content together with the content
// of the secret files it names, so that replacing a secret file (a rotated
// Docker or Kubernetes secret) reloads the config like editing it does.
func fingerprint(raw []byte, secretFiles []string) [32]byte {
	h := sha256.New()
	h.Write(raw)
	for _, p := range secretFiles {
		h.Write([]byte{0})
		h.Write([]byte(p))
		h.Write([]byte{0})
		if b, err := os.ReadFile(p); err == nil {
			h.Write(b)
		} else {
			h.Write([]byte{1}) // unreadable: reload once it can be read
		}
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func secretFilesOf(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	return cfg.SecretFiles
}

// Start records the config the app started with. raw is the file content it
// was parsed from, so the watcher does not reload it again.
func (r *Reloader) Start(cfg *config.Config, raw []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cur, r.hash = cfg, fingerprint(raw, cfg.SecretFiles)
}

// Current returns the config in use.
func (r *Reloader) Current() *config.Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// Reload reads the config file and applies it.
func (r *Reloader) Reload(ctx context.Context) error {
	raw, err := os.ReadFile(r.Path)
	if err != nil {
		r.Log.Error("config reload failed", "err", err)
		r.Activity.Errorf("config reload failed, keeping the current settings: %v", err)
		return err
	}
	return r.apply(ctx, raw)
}

func (r *Reloader) apply(ctx context.Context, raw []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _, err := r.applyLocked(ctx, raw, nil)
	// Secret files of the config now in use (the old one if this one failed).
	r.hash = fingerprint(raw, secretFilesOf(r.cur))
	switch {
	case errors.Is(err, ErrUnchanged):
		r.Log.Info("config file changed; no settings changed")
	case err != nil:
		r.Log.Error("config reload failed", "err", err)
		r.Activity.Errorf("config reload failed, keeping the current settings: %v", err)
	}
	return err
}

// applyLocked parses raw and applies it, returning what changed and the
// settings that need a restart. When commit is set, it runs once raw has
// passed every check and before anything is applied: an error from it
// leaves the running settings as they are.
func (r *Reloader) applyLocked(ctx context.Context, raw []byte, commit func() error) (changes, restart []string, err error) {
	old := r.cur
	cfg, err := config.Parse(raw, r.Path)
	if err != nil {
		return nil, nil, err
	}
	if err := r.resolveAPIKey(ctx, old, cfg); err != nil {
		return nil, nil, err
	}
	restart = restartRequired(old, cfg)
	changes = Changes(old, cfg)
	if len(changes) == 0 {
		if commit != nil {
			if err := commit(); err != nil {
				return nil, nil, err
			}
		}
		r.logRestart(restart)
		r.cur = cfg // keeps e.g. reformatted rules nodes; nothing else differs
		if len(restart) > 0 || commit != nil {
			return nil, restart, nil
		}
		return nil, nil, ErrUnchanged
	}

	if r.Store != nil {
		unfinished, err := r.Store.Unfinished(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("checking the queue: %w", err)
		}
		if err := unsafeRemovals(old, cfg, unfinished); err != nil {
			return nil, nil, err
		}
	}
	set, err := r.Builder.Build(cfg)
	if err != nil {
		return nil, nil, err
	}
	if commit != nil {
		if err := commit(); err != nil {
			return nil, nil, err
		}
	}
	r.logRestart(restart)

	if cfg.ActivityLog != old.ActivityLog {
		if err := r.Activity.Reconfigure(cfg.ActivityLog.File, cfg.ActivityLog.RetainDays); err != nil {
			r.Log.Error("activity log settings not applied", "err", err)
			r.Activity.Errorf("activity_log not changed: %v", err)
			cfg.ActivityLog = old.ActivityLog
		}
	}
	r.Engine.Update(set.Instances, set.Clients, set.Tracearr)
	if cfg.TickInterval != old.TickInterval {
		r.Engine.SetTickInterval(cfg.TickInterval.D())
	}
	if r.API != nil {
		r.API.SetConfig(cfg)
	}
	if r.Prowlarr != nil {
		r.Prowlarr.Apply(cfg.Prowlarr)
	}
	r.cur = cfg

	r.Log.Info("config reloaded", "changes", strings.Join(changes, "; "))
	r.Activity.Printf(activity.Info, "config reloaded: %s", strings.Join(changes, "; "))
	return changes, restart, nil
}

func (r *Reloader) logRestart(restart []string) {
	for _, msg := range restart {
		r.Log.Warn("config setting needs a restart", "change", msg)
		r.Activity.Printf(activity.Info, "warning: %s; restart improvearr to apply it (still using the running value)", msg)
	}
}

// resolveAPIKey uses the key saved in the database when the reloaded config
// gives no valid one (generating it if none is saved yet), and warns about a
// newly ignored key.
func (r *Reloader) resolveAPIKey(ctx context.Context, old, cfg *config.Config) error {
	if !slices.Equal(cfg.Server.APIKeyIgnored, old.Server.APIKeyIgnored) {
		LogIgnoredAPIKeys(r.Log, r.Activity, cfg)
	}
	if r.Store == nil {
		if cfg.Server.APIKey == "" {
			cfg.Server.APIKey, cfg.Server.APIKeyStored, cfg.Server.APIKeySource = old.Server.APIKey, old.Server.APIKeyStored, old.Server.APIKeySource
		}
		return nil
	}
	generated, err := config.ResolveAPIKey(ctx, cfg, r.Store)
	if err != nil {
		return err
	}
	if generated {
		LogGeneratedAPIKey(r.Log)
	}
	return nil
}

// LogIgnoredAPIKeys warns about each configured API key that was not valid.
func LogIgnoredAPIKeys(log *slog.Logger, act *activity.Log, cfg *config.Config) {
	for _, msg := range cfg.Server.APIKeyIgnored {
		log.Warn("invalid API key not used", "reason", msg)
		act.Printf(activity.Info, "warning: %s; using the API key saved in the database instead", msg)
	}
}

// LogGeneratedAPIKey notes that ResolveAPIKey has just generated a key. The
// key itself is never logged: the user can copy it from Settings → Security.
func LogGeneratedAPIKey(log *slog.Logger) {
	log.Warn("no valid server.api_key configured; generated one and saved it in the database (it is kept across restarts); copy it from Settings → Security in the UI")
}

// Watch checks the config file every interval and reloads it when its content
// changes. A change is applied once the file has read the same on two checks
// in a row, so a save that takes more than one write is not loaded half done.
// A file that cannot be read (for example while an editor replaces it) is
// skipped until it can. The secret files the config names (*_file settings)
// are watched too. Watch returns when ctx ends.
func (r *Reloader) Watch(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	var pending *[32]byte
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		raw, err := os.ReadFile(r.Path)
		if err != nil {
			continue
		}
		r.mu.Lock()
		files := secretFilesOf(r.cur)
		r.mu.Unlock()
		h := fingerprint(raw, files)
		r.mu.Lock()
		same := h == r.hash
		r.mu.Unlock()
		if same {
			pending = nil
			continue
		}
		if pending == nil || *pending != h {
			pending = &h // changed since the last check: wait for it to settle
			continue
		}
		pending = nil
		r.Log.Info("config file changed; reloading", "path", r.Path)
		_ = r.apply(ctx, raw)
	}
}
