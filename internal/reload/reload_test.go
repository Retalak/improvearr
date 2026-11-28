package reload

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/store"
)

const baseConfig = `
database: one.db
server: {listen: ":7979", api_key: key1-0123456789abcdefghijklmnopqrs}
download_clients:
  - {name: qb, type: qbittorrent, url: http://qb}
sonarr:
  - {name: tv, url: http://sonarr, api_key: k}
radarr:
  - {name: movies, url: http://radarr, api_key: k, mode: push}
rules:
  delay: 1h
`

type harness struct {
	r     *Reloader
	eng   *engine.Engine
	st    *store.Store
	act   *activity.Log
	path  string
	start *config.Config
}

func newHarness(t *testing.T, yml string) *harness {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	act, err := activity.Open(activity.Options{Path: filepath.Join(dir, "activity.log")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { act.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := NewBuilder()
	set, err := b.Build(cfg)
	if err != nil {
		t.Fatal(err)
	}
	eng := engine.New(st, set.Instances, set.Clients, set.Tracearr, log)
	r := &Reloader{Path: path, Log: log, Activity: act, Store: st, Engine: eng, Builder: b}
	r.Start(cfg, []byte(yml))
	return &harness{r: r, eng: eng, st: st, act: act, path: path, start: cfg}
}

func (h *harness) write(t *testing.T, yml string) {
	t.Helper()
	if err := os.WriteFile(h.path, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) reload(t *testing.T, yml string) error {
	t.Helper()
	h.write(t, yml)
	return h.r.Reload(context.Background())
}

func (h *harness) lastActivity() string {
	e := h.act.Recent(1)
	if len(e) == 0 {
		return ""
	}
	return e[0].Message
}

func TestReloadAppliesRulesAndKeepsClients(t *testing.T) {
	h := newHarness(t, baseConfig)
	before, _ := h.eng.Instance("tv")
	if err := h.reload(t, strings.Replace(baseConfig, "delay: 1h", "delay: 3h\n  max_upgrades: 2", 1)); err != nil {
		t.Fatal(err)
	}
	after, _ := h.eng.Instance("tv")
	if after.Config.Rules.Delay.D() != 3*time.Hour || after.Config.Rules.MaxUpgrades != 2 {
		t.Fatalf("rules not applied: %+v", after.Config.Rules)
	}
	if before.Config.Rules.Delay.D() != time.Hour {
		t.Fatal("the old instance was modified in place")
	}
	if after.Client != before.Client {
		t.Fatal("unchanged arr client should be reused")
	}
	if h.eng.DownloadClients()[0] == nil || !strings.Contains(h.lastActivity(), "tv: rules") {
		t.Fatalf("activity = %q", h.lastActivity())
	}
}

func TestReloadNewConnectionGetsNewClient(t *testing.T) {
	h := newHarness(t, baseConfig)
	before, _ := h.eng.Instance("movies")
	qb := h.eng.DownloadClients()[0]
	if err := h.reload(t, strings.Replace(baseConfig, "http://radarr", "http://radarr2", 1)); err != nil {
		t.Fatal(err)
	}
	after, _ := h.eng.Instance("movies")
	if after.Client == before.Client {
		t.Fatal("changed url should build a new arr client")
	}
	if h.eng.DownloadClients()[0] != qb {
		t.Fatal("unchanged download client should be reused")
	}
}

func TestReloadAddsAndRemovesInstances(t *testing.T) {
	h := newHarness(t, baseConfig)
	cfg := strings.Replace(baseConfig, "radarr:\n  - {name: movies, url: http://radarr, api_key: k, mode: push}",
		"radarr:\n  - {name: films, url: http://radarr, api_key: k, mode: push}", 1)
	if err := h.reload(t, cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.eng.Instance("movies"); ok {
		t.Fatal("movies should be gone")
	}
	if _, ok := h.eng.Instance("films"); !ok {
		t.Fatal("films should be added")
	}
}

func TestReloadRefusesRemovingInstanceWithQueue(t *testing.T) {
	h := newHarness(t, baseConfig)
	ctx := context.Background()
	now := time.Now()
	if err := h.st.Insert(ctx, &store.Candidate{Instance: "movies", Title: "M", Status: store.StatusHeld,
		GroupKey: "movies:1", FirstSeen: now, HoldUntil: now}); err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(baseConfig, "radarr:\n  - {name: movies, url: http://radarr, api_key: k, mode: push}", "", 1)
	err := h.reload(t, cfg)
	if err == nil || !strings.Contains(err.Error(), "instance movies has 1 queued") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := h.eng.Instance("movies"); !ok {
		t.Fatal("refused reload should change nothing")
	}
	if !strings.Contains(h.lastActivity(), "config reload failed") {
		t.Fatalf("activity = %q", h.lastActivity())
	}
}

func TestReloadRefusesRemovingDownloadClientInUse(t *testing.T) {
	h := newHarness(t, baseConfig)
	ctx := context.Background()
	now := time.Now()
	c := &store.Candidate{Instance: "tv", Title: "S", Status: store.StatusHeld, GroupKey: "tv:1", FirstSeen: now, HoldUntil: now}
	if err := h.st.Insert(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Status, c.DownloadClient, c.DownloadID = store.StatusDownloading, "qb", "abc"
	if err := h.st.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(baseConfig, "{name: qb, type: qbittorrent", "{name: qb2, type: qbittorrent", 1)
	err := h.reload(t, cfg)
	if err == nil || !strings.Contains(err.Error(), "download client qb has 1 release") {
		t.Fatalf("err = %v", err)
	}
	if h.eng.DownloadClients()[0].Name() != "qb" {
		t.Fatal("refused reload should change nothing")
	}
}

func TestReloadInvalidConfigKeepsCurrent(t *testing.T) {
	h := newHarness(t, baseConfig)
	if err := h.reload(t, baseConfig+"\n  missing: sometimes\n"); err == nil {
		t.Fatal("invalid config should fail")
	}
	if h.r.Current() != h.start {
		t.Fatal("config should not change")
	}
	if err := h.reload(t, "sonarr: [oops"); err == nil {
		t.Fatal("unparseable config should fail")
	}
}

func TestReloadRestartRequiredSettings(t *testing.T) {
	h := newHarness(t, baseConfig)
	cfg := strings.Replace(strings.Replace(baseConfig, "one.db", "two.db", 1), `":7979"`, `":8080", url_base: /x`, 1)
	if err := h.reload(t, cfg); err != nil {
		t.Fatal(err)
	}
	cur := h.r.Current()
	if cur.Database != "one.db" || cur.Server.Listen != ":7979" || cur.Server.URLBase != "" {
		t.Fatalf("running values should be kept: %q %q %q", cur.Database, cur.Server.Listen, cur.Server.URLBase)
	}
	var warned int
	for _, e := range h.act.Recent(10) {
		if strings.Contains(e.Message, "restart improvearr to apply") {
			warned++
		}
	}
	if warned != 3 {
		t.Fatalf("want 3 restart warnings, got %d: %v", warned, h.act.Recent(10))
	}
}

func TestReloadUnchanged(t *testing.T) {
	h := newHarness(t, baseConfig)
	if err := h.reload(t, baseConfig+"\n# just a comment\n"); !errors.Is(err, ErrUnchanged) {
		t.Fatalf("err = %v, want ErrUnchanged", err)
	}
}

func TestReloadUsesSavedAPIKey(t *testing.T) {
	t.Setenv("IMPROVEARR_API_KEY", "")
	yml := strings.Replace(baseConfig, ", api_key: key1-0123456789abcdefghijklmnopqrs", "", 1)
	h := newHarness(t, yml)
	if h.start.Server.APIKey != "" {
		t.Fatalf("Parse set a key: %q", h.start.Server.APIKey)
	}
	// What main does at start-up.
	if _, err := config.ResolveAPIKey(context.Background(), h.start, h.st); err != nil {
		t.Fatal(err)
	}
	key := h.start.Server.APIKey
	if err := h.reload(t, strings.Replace(yml, "delay: 1h", "delay: 2h", 1)); err != nil {
		t.Fatal(err)
	}
	if got := h.r.Current().Server.APIKey; got != key {
		t.Fatalf("saved key changed on reload: %q -> %q", key, got)
	}
}

func TestReloadRemovingAPIKeyUsesSavedKey(t *testing.T) {
	t.Setenv("IMPROVEARR_API_KEY", "")
	h := newHarness(t, baseConfig)
	// A key that is too short is ignored like a missing one.
	if err := h.reload(t, strings.Replace(baseConfig, "key1-0123456789abcdefghijklmnopqrs", "short", 1)); err != nil {
		t.Fatal(err)
	}
	cur := h.r.Current().Server
	saved, ok, err := h.st.GetString(context.Background(), config.StoredAPIKeyName)
	if err != nil || !ok {
		t.Fatalf("no saved key: %v", err)
	}
	if cur.APIKey != saved || !cur.APIKeyStored || len(cur.APIKeyIgnored) != 1 {
		t.Fatalf("server = %+v, saved key %q", cur, saved)
	}
}

func TestReloadActivityLogPath(t *testing.T) {
	h := newHarness(t, baseConfig)
	newPath := filepath.Join(filepath.Dir(h.path), "logs", "new.log")
	if err := h.reload(t, baseConfig+"activity_log: {file: "+newPath+", retain_days: 3}\n"); err != nil {
		t.Fatal(err)
	}
	if h.act.Path() != newPath {
		t.Fatalf("activity log path = %q", h.act.Path())
	}
	b, err := os.ReadFile(newPath)
	if err != nil || !strings.Contains(string(b), "config reloaded") {
		t.Fatalf("new log file = %q, %v", b, err)
	}
}

func TestWatchReloadsChangedFile(t *testing.T) {
	h := newHarness(t, baseConfig)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.r.Watch(ctx, 10*time.Millisecond)
	h.write(t, strings.Replace(baseConfig, "delay: 1h", "delay: 5h", 1))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if in, _ := h.eng.Instance("tv"); in.Config.Rules.Delay.D() == 5*time.Hour {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("watcher did not apply the change")
}

func TestChangesIgnoresRulesNodePositions(t *testing.T) {
	a, err := config.Parse([]byte(baseConfig+"\n"), "a")
	if err != nil {
		t.Fatal(err)
	}
	// Same settings, written differently: the instance's rules node moves.
	b, err := config.Parse([]byte("\n\n"+strings.Replace(baseConfig,
		"{name: tv, url: http://sonarr, api_key: k}", "{name: tv, url: http://sonarr, api_key: k, rules: {}}", 1)), "b")
	if err != nil {
		t.Fatal(err)
	}
	if c := Changes(a, b); len(c) != 0 {
		t.Fatalf("Changes = %v, want none", c)
	}
}

func TestWatchReloadsChangedSecretFile(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "sonarr_key")
	if err := os.WriteFile(keyFile, []byte("old-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, strings.Replace(baseConfig, "{name: tv, url: http://sonarr, api_key: k}", "{name: tv, url: http://sonarr, api_key_file: "+keyFile+"}", 1))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.r.Watch(ctx, 10*time.Millisecond)
	if err := os.WriteFile(keyFile, []byte("new-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if in, _ := h.eng.Instance("tv"); in.Config.APIKey == "new-key" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("watcher did not pick up the changed secret file")
}

// server.allowed_hosts applies without a restart.
func TestReloadAppliesAllowedHosts(t *testing.T) {
	h := newHarness(t, baseConfig)
	yml := strings.Replace(baseConfig, `server: {listen: ":7979",`, `server: {listen: ":7979", allowed_hosts: [Improvearr.Example.com],`, 1)
	if err := h.reload(t, yml); err != nil {
		t.Fatal(err)
	}
	if got := h.r.Current().Server.AllowedHosts; len(got) != 1 || got[0] != "improvearr.example.com" {
		t.Errorf("allowed hosts = %q", got)
	}
	if msg := h.lastActivity(); !strings.Contains(msg, "server.allowed_hosts") {
		t.Errorf("activity = %q", msg)
	}
}
