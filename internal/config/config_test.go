package config

import (
	"os"
	"path/filepath"
	"reflect"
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
	if r.Delay.D() != 3*time.Hour || r.MaxUpgrades != 3 || r.MaxHold.D() != 72*time.Hour || r.Schedule.Gate != "import" {
		t.Fatalf("unexpected rules: %+v", r)
	}
	if !reflect.DeepEqual(r, cfg.Rules) {
		t.Fatalf("radarr has no rules override, so it should use the global rules:\n%+v\n%+v", r, cfg.Rules)
	}
}

func TestInstanceRulesOverride(t *testing.T) {
	cfg, err := Parse([]byte(`
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push, rules: {delay: 24h}}
rules:
  delay: 6h
  max_upgrades: 3
  schedule:
    gate: both
    windows: [{start: "22:00", end: "06:00"}, {days: [sat, sun], start: "10:00", end: "12:00"}]
`), "test")
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Sonarr[0].Rules
	if r.Delay.D() != 24*time.Hour || r.MaxUpgrades != 3 || r.Schedule.Gate != "both" || len(r.Schedule.Windows) != 2 {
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
	if _, err := Load(write(`rules: {torrent_timeout_action: sometimes}
sonarr: [{name: s, url: http://s, api_key: k, mode: push}]`)); err == nil {
		t.Fatal("unknown torrent_timeout_action should fail")
	}
	cfg, err := Load(write(`sonarr: [{name: s, url: http://s, api_key: k, mode: push, rules: {torrent_timeout_action: delete}}]`))
	if err != nil || cfg.Rules.TorrentTimeoutAction != TimeoutDeleteIfEmpty || cfg.Sonarr[0].Rules.TorrentTimeoutAction != TimeoutDelete {
		t.Fatalf("torrent_timeout_action default/override: %v %+v", err, cfg)
	}
	if _, err := Load(write(`rules: {reject_action: sometimes}
sonarr: [{name: s, url: http://s, api_key: k, mode: push}]`)); err == nil {
		t.Fatal("unknown reject_action should fail")
	}
	cfg, err = Load(write(`sonarr: [{name: s, url: http://s, api_key: k, mode: push, rules: {reject_action: delete}}]`))
	if err != nil || cfg.Rules.RejectAction != RejectKeep || cfg.Sonarr[0].Rules.RejectAction != RejectDelete {
		t.Fatalf("reject_action default/override: %v %+v", err, cfg)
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

func TestURLBase(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "/": "", "improvearr": "/improvearr", "/improvearr/": "/improvearr",
		" /a/b ": "/a/b",
	} {
		cfg, err := Parse([]byte("server: {url_base: \""+in+"\"}"), "test")
		if err != nil || cfg.Server.URLBase != want {
			t.Errorf("url_base %q = %q, %v; want %q", in, cfg.Server.URLBase, err, want)
		}
	}
	for _, in := range []string{"/a//b", "/a/../b", "/a?x", "/a#x", "/a b", "/a%2f"} {
		if _, err := Parse([]byte("server: {url_base: \""+in+"\"}"), "test"); err == nil {
			t.Errorf("url_base %q should be rejected", in)
		}
	}
	t.Setenv("IMPROVEARR_URL_BASE", "/env")
	if cfg, err := Parse(nil, "test"); err != nil || cfg.Server.URLBase != "/env" {
		t.Errorf("IMPROVEARR_URL_BASE not used: %v %v", cfg, err)
	}
}

func TestDelayBypassOverride(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yml")
	_ = os.WriteFile(p, []byte(`rules:
  delay_bypass_quality: Bluray-1080p
  delay_bypass_format_score: 100
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, rules: {delay_bypass_format_score: 50}}
  - {name: c, url: http://c, api_key: k, mode: push, rules: {delay_bypass_quality: "", delay_bypass_format_score: null}}
`), 0o600)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := cfg.Sonarr[0].Rules, cfg.Sonarr[1].Rules, cfg.Sonarr[2].Rules
	if *cfg.Rules.DelayBypassFormatScore != 100 || *a.DelayBypassFormatScore != 100 || a.DelayBypassQuality != "Bluray-1080p" {
		t.Fatalf("global/a: got %d, %d %q", *cfg.Rules.DelayBypassFormatScore, *a.DelayBypassFormatScore, a.DelayBypassQuality)
	}
	if *b.DelayBypassFormatScore != 50 || b.DelayBypassQuality != "Bluray-1080p" {
		t.Fatalf("b: got %d %q", *b.DelayBypassFormatScore, b.DelayBypassQuality)
	}
	if c.DelayBypassFormatScore != nil || c.DelayBypassQuality != "" {
		t.Fatalf("c: expected both off, got %v %q", c.DelayBypassFormatScore, c.DelayBypassQuality)
	}
}

func TestQualityProfiles(t *testing.T) {
	cfg, err := Parse([]byte(`rules:
  quality_profiles: [HD-1080p, "4"]
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, rules: {quality_profiles: []}}
`), "c.yml")
	if err != nil {
		t.Fatal(err)
	}
	a, b := cfg.Sonarr[0].Rules, cfg.Sonarr[1].Rules
	if !a.UpgradesProfile(1, "hd-1080p") || !a.UpgradesProfile(4, "Any") || a.UpgradesProfile(2, "Anime") {
		t.Fatalf("a should only upgrade HD-1080p and profile 4: %v", a.QualityProfiles)
	}
	if !b.UpgradesProfile(2, "Anime") {
		t.Fatalf("an empty override should upgrade every profile: %v", b.QualityProfiles)
	}
	if (Rules{}).UpgradesProfile(7, "Whatever") != true {
		t.Fatal("unset quality_profiles should upgrade every profile")
	}
	if _, err := Parse([]byte("rules: {quality_profiles: [\" \"]}\nsonarr: [{name: s, url: http://s, api_key: k, mode: push}]"), "c.yml"); err == nil {
		t.Fatal("blank quality_profiles entry should fail")
	}
}

func TestDelayFactor(t *testing.T) {
	load := func(s string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "c.yml")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	cfg, err := load(`rules: {delay_factor: 0.5}
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, rules: {delay_factor: 1}}
radarr: [{name: r, url: http://r, api_key: k, mode: push, rules: {delay_factor: 2.5}}]`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sonarr[0].Rules.DelayFactor != 0.5 || cfg.Sonarr[1].Rules.DelayFactor != 1 || cfg.Radarr[0].Rules.DelayFactor != 2.5 {
		t.Fatalf("delay_factor global/override: %+v %+v %+v", cfg.Sonarr[0].Rules, cfg.Sonarr[1].Rules, cfg.Radarr[0].Rules)
	}
	if cfg, err := load(`sonarr: [{name: a, url: http://a, api_key: k, mode: push}]`); err != nil || cfg.Sonarr[0].Rules.DelayFactor != 1 {
		t.Fatalf("delay_factor should default to 1: %v %+v", err, cfg)
	}
	for _, bad := range []string{"0", "-1", "0.009", "10.5"} {
		if _, err := load(`rules: {delay_factor: ` + bad + `}
sonarr: [{name: a, url: http://a, api_key: k, mode: push}]`); err == nil {
			t.Errorf("delay_factor %s should fail", bad)
		}
	}
	for _, ok := range []string{"0.01", "10"} {
		if _, err := load(`sonarr: [{name: a, url: http://a, api_key: k, mode: push, rules: {delay_factor: ` + ok + `}}]`); err != nil {
			t.Errorf("delay_factor %s should be allowed: %v", ok, err)
		}
	}
}

func TestPackMinUpgradePercent(t *testing.T) {
	load := func(s string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "c.yml")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	cfg, err := load(`rules: {pack_min_upgrade_percent: 80}
sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, rules: {pack_min_upgrade_percent: 100}}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sonarr[0].Rules.PackMinUpgradePercent != 80 || cfg.Sonarr[1].Rules.PackMinUpgradePercent != 100 {
		t.Fatalf("pack_min_upgrade_percent global/override: %+v %+v", cfg.Sonarr[0].Rules, cfg.Sonarr[1].Rules)
	}
	if cfg, err := load(`sonarr: [{name: a, url: http://a, api_key: k, mode: push}]`); err != nil || cfg.Sonarr[0].Rules.PackMinUpgradePercent != 50 {
		t.Fatalf("pack_min_upgrade_percent should default to 50: %v %+v", err, cfg)
	}
	for _, bad := range []string{"0", "-1", "101"} {
		if _, err := load(`rules: {pack_min_upgrade_percent: ` + bad + `}
sonarr: [{name: a, url: http://a, api_key: k, mode: push}]`); err == nil {
			t.Errorf("pack_min_upgrade_percent %s should fail", bad)
		}
	}
}

func TestFallbackDelay(t *testing.T) {
	load := func(s string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "c.yml")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	cfg, err := load(`sonarr:
  - {name: a, url: http://a, api_key: k, mode: push}
  - {name: b, url: http://b, api_key: k, mode: push, rules: {fallback_delay: 0}}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sonarr[0].Rules.FallbackDelay.D() != 15*time.Minute || cfg.Sonarr[1].Rules.FallbackDelay != 0 {
		t.Fatalf("fallback_delay default/override: %s %s", cfg.Sonarr[0].Rules.FallbackDelay.D(), cfg.Sonarr[1].Rules.FallbackDelay.D())
	}
	if _, err := load(`rules: {fallback_delay: -1m}
sonarr: [{name: a, url: http://a, api_key: k, mode: push}]`); err == nil {
		t.Error("a negative fallback_delay should fail")
	}
}

func TestProwlarrCategories(t *testing.T) {
	parse := func(extra string) (*Config, error) {
		return Parse([]byte("prowlarr: {url: http://p, api_key: k"+extra+"}"), "test")
	}
	for _, c := range []struct {
		name, extra string
		want        []int // nil = error
	}{
		{"unset", "", []int{2000, 5000}},
		{"empty", ", categories: []", []int{2000, 5000}},
		{"custom", ", categories: [2040, 5040]", []int{2040, 5040}},
		{"one kind", ", categories: [5070]", []int{5070}},
		{"range ends", ", categories: [2000, 2999, 5000, 5999]", []int{2000, 2999, 5000, 5999}},
		{"music", ", categories: [2000, 3000]", nil},
		{"past TV", ", categories: [6000]", nil},
		{"not a number", ", categories: [tv]", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := parse(c.extra)
			if c.want == nil {
				if err == nil {
					t.Fatalf("accepted: %v", cfg.Prowlarr.Categories)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.Prowlarr.Categories, c.want) {
				t.Fatalf("categories = %v, want %v", cfg.Prowlarr.Categories, c.want)
			}
		})
	}
}
