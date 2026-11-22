package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadExample(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config.example.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.DownloadClients) != 2 || cfg.Sonarr[0].Mode != "import" || cfg.Sonarr[0].ImportMode != "auto" {
		t.Fatalf("unexpected defaults: %+v %+v", cfg.DownloadClients, cfg.Sonarr[0])
	}
	r := cfg.Radarr[0].Rules
	if r.Delay.D() != 24*time.Hour || r.MaxUpgrades != 3 || r.Schedule.Gate != "import" || len(r.Schedule.Windows) != 2 {
		t.Fatalf("per-instance override should only replace delay: %+v", r)
	}
}

func TestLoadValidation(t *testing.T) {
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "c.yml")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := Load(write("sonarr: [{name: s, url: http://s, api_key: k}]")); err == nil {
		t.Fatal("import mode without download clients should fail")
	}
	if _, err := Load(write("sonarr: [{name: s, url: http://s, api_key: k, mode: push}]")); err != nil {
		t.Fatalf("push mode needs no download clients: %v", err)
	}
	if _, err := Load(write(`download_clients: [{name: q, type: qbittorrent, url: http://q}]
sonarr: [{name: s, url: http://s, api_key: k, usenet_client: nope}]`)); err == nil {
		t.Fatal("unknown client name should fail")
	}
}

func TestDryRunOverride(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yml")
	_ = os.WriteFile(p, []byte(`dry_run: true
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, dry_run: false}
`), 0o600)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Sonarr[0].DryRun || cfg.Sonarr[1].DryRun {
		t.Fatalf("expected a=dry, b=live; got %v %v", cfg.Sonarr[0].DryRun, cfg.Sonarr[1].DryRun)
	}
}
