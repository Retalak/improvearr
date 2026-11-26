package reload

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/settings"
)

// settingsDoc loads the Settings page's document as a map.
func settingsDoc(t *testing.T, h *harness) (*settings.Snapshot, map[string]any) {
	t.Helper()
	snap, err := h.r.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(snap.Config, &m); err != nil {
		t.Fatal(err)
	}
	return snap, m
}

func save(t *testing.T, h *harness, m map[string]any, ver string) (*settings.Result, error) {
	t.Helper()
	b, _ := json.Marshal(m)
	return h.r.SaveSettings(context.Background(), b, ver)
}

func TestSettingsMasksSecrets(t *testing.T) {
	h := newHarness(t, baseConfig)
	snap, m := settingsDoc(t, h)
	if strings.Contains(string(snap.Config), "key1-0123") {
		t.Fatalf("API key in the settings document: %s", snap.Config)
	}
	if got := m["server"].(map[string]any)["api_key"]; got != "<secret:server.api_key>" {
		t.Errorf("server.api_key = %v", got)
	}
	if snap.APIKey.Source != "" && snap.APIKey.Regenerable {
		t.Errorf("config key reported regenerable: %+v", snap.APIKey)
	}
}

func TestSaveSettingsWritesAndApplies(t *testing.T) {
	h := newHarness(t, "# my config\n"+baseConfig)
	snap, m := settingsDoc(t, h)
	m["rules"].(map[string]any)["delay"] = "2h"
	m["sonarr"].([]any)[0].(map[string]any)["rules"] = map[string]any{"max_upgrades": 1}
	res, err := save(t, h, m, snap.Version)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Changes) == 0 || len(res.Restart) != 0 {
		t.Errorf("result = %+v", res)
	}
	tv, _ := h.eng.Instance("tv")
	if tv.Config.Rules.Delay.D() != 2*time.Hour || tv.Config.Rules.MaxUpgrades != 1 {
		t.Errorf("rules not applied: %+v", tv.Config.Rules)
	}
	raw, _ := os.ReadFile(h.path)
	for _, want := range []string{"# my config", "delay: 2h", "max_upgrades: 1", "api_key: key1-0123456789abcdefghijklmnopqrs"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("saved file lacks %q:\n%s", want, raw)
		}
	}
	if bak, _ := os.ReadFile(h.path + ".bak"); !strings.Contains(string(bak), "delay: 1h") {
		t.Errorf("backup = %q", bak)
	}
	// The watcher must not see the saved file as a new change.
	if err := h.r.Reload(context.Background()); !errors.Is(err, ErrUnchanged) {
		t.Errorf("Reload after save = %v, want ErrUnchanged", err)
	}
}

func TestSaveSettingsConflict(t *testing.T) {
	h := newHarness(t, baseConfig)
	snap, m := settingsDoc(t, h)
	h.write(t, baseConfig+"\ndry_run: true\n")
	if _, err := save(t, h, m, snap.Version); !errors.Is(err, settings.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestSaveSettingsInvalidLeavesFile(t *testing.T) {
	h := newHarness(t, baseConfig)
	snap, m := settingsDoc(t, h)
	m["rules"].(map[string]any)["missing"] = "sometimes"
	_, err := save(t, h, m, snap.Version)
	var invalid *settings.InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err = %v, want an InvalidError about missing", err)
	}
	if raw, _ := os.ReadFile(h.path); string(raw) != baseConfig {
		t.Errorf("file changed:\n%s", raw)
	}
}

func TestSaveSettingsRestartRequired(t *testing.T) {
	h := newHarness(t, baseConfig)
	snap, m := settingsDoc(t, h)
	m["database"] = "two.db"
	res, err := save(t, h, m, snap.Version)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Restart) != 1 || !strings.Contains(res.Restart[0], "database") {
		t.Errorf("restart = %v", res.Restart)
	}
	// Still reported after a reload of the page.
	if snap, _ := settingsDoc(t, h); len(snap.Restart) != 1 {
		t.Errorf("snapshot restart = %v", snap.Restart)
	}
}

func TestRegenerateAPIKey(t *testing.T) {
	ctx := context.Background()
	noKey := strings.Replace(baseConfig, ", api_key: key1-0123456789abcdefghijklmnopqrs", "", 1)
	h := newHarness(t, noKey)
	if _, err := config.ResolveAPIKey(ctx, h.start, h.st); err != nil {
		t.Fatal(err)
	}
	old := h.start.Server.APIKey
	snap, _ := settingsDoc(t, h)
	if !snap.APIKey.Regenerable || snap.APIKey.Source != config.APIKeyFromDatabase {
		t.Fatalf("apiKey = %+v", snap.APIKey)
	}
	k, err := h.r.RegenerateAPIKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if k == old || config.CheckAPIKey(k) != nil || h.r.Current().Server.APIKey != k {
		t.Fatalf("new key %q (old %q, current %q)", k, old, h.r.Current().Server.APIKey)
	}
	if h.start.Server.APIKey != old {
		t.Error("the old config was modified in place")
	}
	if saved, _, _ := h.st.GetString(ctx, config.StoredAPIKeyName); saved != k {
		t.Errorf("saved key = %q", saved)
	}
	// A reload keeps using it.
	h.write(t, noKey+"\ntick_interval: 1m\n")
	if err := h.r.Reload(ctx); err != nil || h.r.Current().Server.APIKey != k {
		t.Errorf("after reload: key %q, err %v", h.r.Current().Server.APIKey, err)
	}
}

func TestRegenerateAPIKeyRefusesConfiguredKey(t *testing.T) {
	h := newHarness(t, baseConfig)
	_, err := h.r.RegenerateAPIKey(context.Background())
	var invalid *settings.InvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want an InvalidError", err)
	}
}

func TestDecodeSettingsEntityFillsSavedSecrets(t *testing.T) {
	h := newHarness(t, baseConfig)
	var ic config.ArrInstance
	doc := `{"name":"tv2","url":"http://other","api_key":"<secret:radarr.0.api_key>"}`
	if err := h.r.DecodeSettingsEntity(context.Background(), []byte(doc), &ic); err != nil {
		t.Fatal(err)
	}
	if ic.Name != "tv2" || ic.URL != "http://other" || ic.APIKey != "k" {
		t.Errorf("decoded %+v", ic)
	}
	bad := `{"api_key":"<secret:prowlarr.api_key>"}` // nothing saved there
	if err := h.r.DecodeSettingsEntity(context.Background(), []byte(bad), &ic); err == nil {
		t.Error("an unresolvable placeholder decoded")
	}
}

func TestSaveSettingsHashesNewPassword(t *testing.T) {
	h := newHarness(t, strings.Replace(baseConfig, "server: {", "server: {username: admin, password: old, ", 1))
	snap, m := settingsDoc(t, h)
	// Saving other settings leaves the saved plain text password alone.
	m["rules"].(map[string]any)["delay"] = "2h"
	res, err := save(t, h, m, snap.Version)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(h.path); !strings.Contains(string(raw), "password: old") {
		t.Fatalf("plain text password changed:\n%s", raw)
	}

	_, m = settingsDoc(t, h)
	m["server"].(map[string]any)["password"] = "new password"
	if _, err := save(t, h, m, res.Version); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(h.path)
	if strings.Contains(string(raw), "new password") || strings.Contains(string(raw), "password: old") ||
		!strings.Contains(string(raw), "password_hash: $2a$") {
		t.Fatalf("password not saved as a hash:\n%s", raw)
	}
	srv := h.r.Current().Server
	if srv.Password != "" || !srv.PasswordOK("new password") || srv.PasswordOK("old") {
		t.Errorf("running config: password %q, hash %q", srv.Password, srv.PasswordHash)
	}

	// Saving again keeps the same hash (a new one would sign everyone out).
	snap, m = settingsDoc(t, h)
	if got := m["server"].(map[string]any)["password_hash"]; got != "<secret:server.password_hash>" {
		t.Errorf("password_hash in the settings document = %v", got)
	}
	m["rules"].(map[string]any)["delay"] = "3h"
	if _, err := save(t, h, m, snap.Version); err != nil {
		t.Fatal(err)
	}
	if got := h.r.Current().Server.PasswordHash; got != srv.PasswordHash {
		t.Errorf("hash changed from %q to %q", srv.PasswordHash, got)
	}
}

func TestSettingsKeepSecretFiles(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "sonarr_key")
	if err := os.WriteFile(keyFile, []byte("from-file\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	yml := strings.Replace(baseConfig, "{name: tv, url: http://sonarr, api_key: k}", "{name: tv, url: http://sonarr, api_key_file: "+keyFile+"}", 1)
	h := newHarness(t, yml)
	if in, _ := h.eng.Instance("tv"); in.Config.APIKey != "from-file" {
		t.Fatalf("api key = %q", in.Config.APIKey)
	}
	snap, m := settingsDoc(t, h)
	tv := m["sonarr"].([]any)[0].(map[string]any)
	if tv["api_key_file"] != keyFile || tv["api_key"] != nil {
		t.Errorf("sonarr entry in the settings document: %v", tv)
	}
	m["rules"].(map[string]any)["delay"] = "2h"
	if _, err := save(t, h, m, snap.Version); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(h.path); strings.Contains(string(raw), "from-file") || !strings.Contains(string(raw), "api_key_file: "+keyFile) {
		t.Errorf("config after save:\n%s", raw)
	}

	// A connection test reads the key from the file too.
	var ic config.ArrInstance
	b, _ := json.Marshal(tv)
	if err := h.r.DecodeSettingsEntity(context.Background(), b, &ic); err != nil || ic.APIKey != "from-file" {
		t.Errorf("decoded key %q, err %v", ic.APIKey, err)
	}
}

func TestRegenerateAPIKeyRefusesKeyFromFile(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("0123456789abcdef0123456789abcdef"), 0o400); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, strings.Replace(baseConfig, "api_key: key1-0123456789abcdefghijklmnopqrs", "api_key_file: "+keyFile, 1))
	_, err := h.r.RegenerateAPIKey(context.Background())
	var invalid *settings.InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), keyFile) {
		t.Errorf("err = %v", err)
	}
}
