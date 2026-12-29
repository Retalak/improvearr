// Package config loads improvearr's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the root configuration document.
type Config struct {
	Server   Server        `yaml:"server" json:"server"`
	Database string        `yaml:"database" json:"database"`
	Sonarr   []ArrInstance `yaml:"sonarr" json:"sonarr"`
	Radarr   []ArrInstance `yaml:"radarr" json:"radarr"`
	Prowlarr *Prowlarr     `yaml:"prowlarr" json:"prowlarr,omitempty"`
	Tracearr *Tracearr     `yaml:"tracearr" json:"tracearr,omitempty"`
	// DownloadClients are used in "import" mode. Give them a category the *arrs do not watch.
	DownloadClients []DownloadClient `yaml:"download_clients" json:"download_clients"`
	// Rules are the global upgrade rules. Each instance may override any field.
	Rules Rules `yaml:"rules" json:"rules"`
	// DryRun evaluates and holds releases as usual but never downloads, pushes or
	// imports anything. Held releases stay held for as long as it is on.
	// Each instance can override it with its own dry_run.
	DryRun bool `yaml:"dry_run" json:"dry_run"`
	// Interval at which held candidates are re-checked.
	TickInterval Duration `yaml:"tick_interval" json:"tick_interval"`
	// ActivityLog is the timestamped log of queue, download, import, poll and
	// error events shown on the Logs page.
	ActivityLog ActivityLog `yaml:"activity_log" json:"activity_log"`

	// SecretFiles are the files secrets were read from (the *_file
	// settings), so a change to one can be noticed like a change to the config.
	SecretFiles []string `yaml:"-" json:"-"`
}

type ActivityLog struct {
	// File is the log file's path. It is rotated daily to <name>.YYYY-MM-DD.log.
	File string `yaml:"file" json:"file"`
	// RetainDays is how many rotated daily files are kept (0 = keep all).
	RetainDays int `yaml:"retain_days" json:"retain_days"`
}

type Server struct {
	Listen string `yaml:"listen" json:"listen"`
	// URLBase serves the UI and API under a sub path such as "/improvearr",
	// for a reverse proxy that forwards that path unchanged. Empty serves at "/".
	URLBase string `yaml:"url_base" json:"url_base,omitempty"`
	// AllowedHosts are the host names improvearr may be reached by (see
	// HostAllowed). Empty allows any.
	AllowedHosts []string `yaml:"allowed_hosts" json:"allowed_hosts,omitempty"`
	// TrustedProxies are the addresses or CIDR ranges of reverse proxies
	// whose X-Forwarded-For / X-Real-IP headers give the client's address
	// (see NormalizeTrustedProxies). Empty trusts none.
	TrustedProxies []string `yaml:"trusted_proxies" json:"trusted_proxies,omitempty"`
	// APIKey authenticates webhooks and API calls (X-Api-Key header or ?apikey=).
	APIKey     string `yaml:"api_key" json:"-"`
	APIKeyFile string `yaml:"api_key_file" json:"-"`
	// APIKeyStored is true when the key is the one saved in the database
	// (see ResolveAPIKey), because the config and environment gave no valid key.
	APIKeyStored bool `yaml:"-" json:"-"`
	// APIKeySource is where the key in use came from: APIKeyFromConfig,
	// APIKeyFromFile, APIKeyFromEnv or APIKeyFromDatabase.
	APIKeySource string `yaml:"-" json:"-"`
	// APIKeyIgnored explains each configured key that was not valid and so
	// was not used (see CheckAPIKey).
	APIKeyIgnored []string `yaml:"-" json:"-"`
}

type ArrInstance struct {
	Name       string `yaml:"name" json:"name"`
	URL        string `yaml:"url" json:"url"`
	APIKey     string `yaml:"api_key" json:"-"`
	APIKeyFile string `yaml:"api_key_file" json:"-"`
	// Mode is how upgrades reach the *arr:
	//   import (default): improvearr downloads to its own category, then triggers a
	//          manual import when the rules allow. Lets you turn "Upgrades Allowed"
	//          off in the quality profile, and gates the import itself.
	//   push:  hand the release to the *arr's /release/push (needs upgrades allowed).
	Mode string `yaml:"mode" json:"mode"`
	// ImportMode for manual imports: auto (copy/hardlink torrents, move usenet), copy or move.
	ImportMode string `yaml:"import_mode" json:"import_mode"`
	// TorrentClient / UsenetClient pick download clients by name (default: first of that kind).
	TorrentClient string `yaml:"torrent_client" json:"torrent_client,omitempty"`
	UsenetClient  string `yaml:"usenet_client" json:"usenet_client,omitempty"`
	// DownloadClientID optionally forces the *arr's download client in push mode.
	DownloadClientID int `yaml:"download_client_id" json:"download_client_id,omitempty"`

	// Rules is the effective rule set (global rules with per-instance overrides applied).
	Rules     Rules     `yaml:"-" json:"rules"`
	RulesNode yaml.Node `yaml:"rules" json:"-"`

	// DryRun is the effective setting (the instance's dry_run, else the global one).
	DryRun         bool  `yaml:"-" json:"dry_run"`
	DryRunOverride *bool `yaml:"dry_run" json:"-"`
}

type DownloadClient struct {
	Name         string `yaml:"name" json:"name"`
	Type         string `yaml:"type" json:"type"` // qbittorrent | sabnzbd
	URL          string `yaml:"url" json:"url"`
	Username     string `yaml:"username" json:"username,omitempty"`
	Password     string `yaml:"password" json:"-"`
	PasswordFile string `yaml:"password_file" json:"-"`
	APIKey       string `yaml:"api_key" json:"-"`
	APIKeyFile   string `yaml:"api_key_file" json:"-"`
	// Category must NOT be one Sonarr/Radarr watch, so they never auto-import it.
	Category     string        `yaml:"category" json:"category"`
	PathMappings []PathMapping `yaml:"path_mappings" json:"path_mappings,omitempty"`
}

// PathMapping translates a download client path into the path an *arr sees.
type PathMapping struct {
	From     string `yaml:"from" json:"from"`
	To       string `yaml:"to" json:"to"`
	Instance string `yaml:"instance" json:"instance,omitempty"` // optional: only for this *arr instance
}

// DefaultProwlarrInterval matches Sonarr/Radarr's default RSS sync interval.
const DefaultProwlarrInterval = 15 * time.Minute

// MinSafeProwlarrInterval is the interval below which improvearr warns that
// indexers may rate-limit or ban for polling too often.
const MinSafeProwlarrInterval = 10 * time.Minute

// DefaultProwlarrCategories are the Newznab categories polled by default: all
// movies (2000) and all TV (5000).
var DefaultProwlarrCategories = []int{2000, 5000}

// IsMovieCategory reports whether a Newznab category is a movie one (2xxx),
// whose releases go to Radarr.
func IsMovieCategory(id int) bool { return id >= 2000 && id < 3000 }

// IsTVCategory reports whether a Newznab category is a TV one (5xxx), whose
// releases go to Sonarr.
func IsTVCategory(id int) bool { return id >= 5000 && id < 6000 }

type Prowlarr struct {
	URL        string   `yaml:"url" json:"url"`
	APIKey     string   `yaml:"api_key" json:"-"`
	APIKeyFile string   `yaml:"api_key_file" json:"-"`
	Interval   Duration `yaml:"interval" json:"interval"`
	IndexerIDs []int    `yaml:"indexer_ids" json:"indexer_ids,omitempty"`
	// Categories are the Newznab categories to poll; empty = DefaultProwlarrCategories.
	Categories []int `yaml:"categories" json:"categories,omitempty"`
}

type Tracearr struct {
	URL        string `yaml:"url" json:"url"`
	APIKey     string `yaml:"api_key" json:"-"`
	APIKeyFile string `yaml:"api_key_file" json:"-"`
	// ServerID optionally restricts playback checks to one media server.
	ServerID string   `yaml:"server_id" json:"server_id,omitempty"`
	CacheTTL Duration `yaml:"cache_ttl" json:"cache_ttl"`
}

// Rules are the refinements improvearr layers on top of the *arr decision engine.
type Rules struct {
	// QualityProfiles limits upgrades to items whose quality profile is in this list,
	// by name (case-insensitive) or numeric ID. Empty = every profile.
	QualityProfiles []string `yaml:"quality_profiles" json:"quality_profiles,omitempty"`
	// MaxUpgrades caps how many times improvearr will upgrade a single episode/movie. 0 = unlimited.
	MaxUpgrades int `yaml:"max_upgrades" json:"max_upgrades"`
	// RepacksBypassMaxUpgrades lets a proper/repack of the existing file's quality
	// through even when max_upgrades has been reached, and leaves propers/repacks
	// out of the count.
	RepacksBypassMaxUpgrades bool `yaml:"repacks_bypass_max_upgrades" json:"repacks_bypass_max_upgrades"`
	// PacksBypassMaxUpgrades lets a season pack, grabbed for the episodes still
	// under max_upgrades, also replace the files of episodes that reached it
	// (import mode only; each file must still be an upgrade). Those episodes
	// don't count toward the pack qualifying, and the import is still counted.
	PacksBypassMaxUpgrades bool `yaml:"packs_bypass_max_upgrades" json:"packs_bypass_max_upgrades"`
	// RepacksSkipDelay grabs a proper/repack of the existing file's quality
	// without waiting for Delay. The schedule and playback gates still apply.
	RepacksSkipDelay bool `yaml:"repacks_skip_delay" json:"repacks_skip_delay"`
	// Delay holds a qualifying upgrade this long (measured from the first qualifying
	// release for the item) so a better release can supersede it.
	Delay Duration `yaml:"delay" json:"delay"`
	// DelayFactor scales Delay by the quality of the existing file: a file in the
	// profile's top enabled quality (or group) gets the full Delay, one in the
	// bottom enabled quality gets Delay × DelayFactor, and those in between are
	// spaced evenly, rounded down to the minute. Above 1 lower qualities wait
	// longer. 1 (default) = off. Must be between 0.01 and 10.
	DelayFactor float64 `yaml:"delay_factor" json:"delay_factor"`
	// DelayBypassQuality skips the delay for releases of this quality or better, ranked
	// by the item's quality profile. It names a quality ("Bluray-1080p") or a quality
	// group ("WEB 1080p") from the profile. Empty = off.
	DelayBypassQuality string `yaml:"delay_bypass_quality" json:"delay_bypass_quality,omitempty"`
	// DelayBypassFormatScore skips the delay for releases with at least this custom
	// format score. nil = off. With DelayBypassQuality also set, a release must meet both.
	DelayBypassFormatScore *int `yaml:"delay_bypass_format_score" json:"delay_bypass_format_score,omitempty"`
	// FallbackDelay is how long a release held as a fallback waits, after the
	// release that beat it failed or was rejected, before it takes over its
	// episodes (import mode). 0 = at once.
	FallbackDelay Duration `yaml:"fallback_delay" json:"fallback_delay"`
	// MaxHold drops held candidates that still could not be pushed (schedule/playback)
	// this long after their delay elapsed. 0 = keep forever.
	MaxHold Duration `yaml:"max_hold" json:"max_hold"`
	// MinFormatScoreGain requires a custom-format-only upgrade to beat the current
	// file's score by at least this much (on top of the profile's minUpgradeFormatScore).
	MinFormatScoreGain int `yaml:"min_format_score_gain" json:"min_format_score_gain"`
	// PackMinUpgradePercent is the share of a season pack's episodes, among
	// those with a file (or a first download in the *arr's queue), that it must
	// be an upgrade for. The others are left as they are when it is imported.
	// Import mode only: in push mode the *arr wants every episode upgraded.
	// 1 to 100; 100 = every episode; default 50.
	PackMinUpgradePercent int `yaml:"pack_min_upgrade_percent" json:"pack_min_upgrade_percent"`
	// Schedule restricts when upgrades may start downloading and/or be imported. Empty = any time.
	Schedule Schedule `yaml:"schedule" json:"schedule"`
	// Playback configures the Tracearr "nobody is watching" gate. In import mode it is
	// checked right before importing; in push mode, before pushing.
	Playback Playback `yaml:"playback" json:"playback"`
	// Missing controls releases for items without a file: "ignore" (default; let the
	// *arr's own RSS handle them) or "passthrough" (push them to the *arr immediately).
	Missing string `yaml:"missing" json:"missing"`
	// DownloadTimeout fails downloads that have not completed within this time. 0 = never.
	DownloadTimeout Duration `yaml:"download_timeout" json:"download_timeout"`
	// TorrentTimeoutAction is what happens to a torrent that reaches DownloadTimeout:
	// "delete" (remove and blocklist it), "delete_if_empty" (default; remove and
	// blocklist it only if stalled at 0%; otherwise keep waiting) or "none" (keep
	// waiting). Usenet downloads are always deleted.
	TorrentTimeoutAction string `yaml:"torrent_timeout_action" json:"torrent_timeout_action"`
	// RemoveAfterImport removes torrents from the client after a successful import
	// (usenet jobs are always cleaned up). Default false keeps torrents seeding.
	RemoveAfterImport bool `yaml:"remove_after_import" json:"remove_after_import"`
	// RejectAction is what rejecting a release by hand does to a download
	// improvearr already started: "keep" (default; leave it in the client) or
	// "delete" (remove it and its data).
	RejectAction string `yaml:"reject_action" json:"reject_action"`
}

// Limits of Rules.DelayFactor.
const (
	MinDelayFactor = 0.01
	MaxDelayFactor = 10.0
)

// TorrentTimeoutAction values.
const (
	TimeoutDelete        = "delete"
	TimeoutDeleteIfEmpty = "delete_if_empty"
	TimeoutNone          = "none"
)

// RejectAction values.
const (
	RejectKeep   = "keep"
	RejectDelete = "delete"
)

type Schedule struct {
	// Gate is what the windows restrict: import (default), download or both.
	Gate     string   `yaml:"gate" json:"gate"`
	Timezone string   `yaml:"timezone" json:"timezone"`
	Windows  []Window `yaml:"windows" json:"windows"`
}

type Window struct {
	Days  []string `yaml:"days" json:"days"`   // e.g. ["mon","tue"]; empty = every day
	Start string   `yaml:"start" json:"start"` // "01:00"
	End   string   `yaml:"end" json:"end"`     // "07:00"; may be earlier than Start to wrap midnight
}

type Playback struct {
	Enabled bool `yaml:"enabled" json:"enabled"`
	// Scope: "item" (that episode/movie), "series" (any episode of the show), "any" (anything at all).
	Scope string `yaml:"scope" json:"scope"`
}

// Duration is a time.Duration that (un)marshals as a Go duration string like "6h".
type Duration time.Duration

func (d Duration) D() time.Duration { return time.Duration(d) }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	if n.Value == "" || n.Value == "0" {
		*d = 0
		return nil
	}
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", n.Value, err)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }
func (d Duration) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Duration(d).String() + `"`), nil
}

// validAPIKey returns k trimmed, or "" (noting why in srv.APIKeyIgnored) if
// it is set but not valid. An unset key is left to ResolveAPIKey.
func validAPIKey(srv *Server, source, k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if err := CheckAPIKey(k); err != nil {
		srv.APIKeyIgnored = append(srv.APIKeyIgnored, fmt.Sprintf("%s ignored: %v", source, err))
		return ""
	}
	return k
}

// Load reads and validates a config file, applying defaults and per-instance overrides.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw, path)
}

// Parse validates a config document, applying defaults and per-instance
// overrides. name is used in error messages.
func Parse(raw []byte, name string) (*Config, error) {
	cfg := &Config{
		Server:       Server{Listen: ":7979"},
		Database:     "improvearr.db",
		TickInterval: Duration(30 * time.Second),
		ActivityLog:  ActivityLog{File: "improvearr.log", RetainDays: 14},
		Rules: Rules{Missing: "ignore", Playback: Playback{Scope: "item"}, DelayFactor: 1, PackMinUpgradePercent: 50,
			Schedule: Schedule{Gate: "import"}, DownloadTimeout: Duration(24 * time.Hour),
			TorrentTimeoutAction: TimeoutDeleteIfEmpty, RejectAction: RejectKeep,
			FallbackDelay: Duration(15 * time.Minute)},
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	if err := loadSecretFiles(cfg); err != nil {
		return nil, err
	}
	keyField := "server.api_key"
	if cfg.Server.APIKeyFile != "" {
		keyField = "server.api_key_file"
	}
	cfg.Server.APIKey = validAPIKey(&cfg.Server, keyField, cfg.Server.APIKey)
	switch {
	case cfg.Server.APIKey != "" && cfg.Server.APIKeyFile != "":
		cfg.Server.APIKeySource = APIKeyFromFile
	case cfg.Server.APIKey != "":
		cfg.Server.APIKeySource = APIKeyFromConfig
	default:
		cfg.Server.APIKey = validAPIKey(&cfg.Server, "IMPROVEARR_API_KEY", os.Getenv("IMPROVEARR_API_KEY"))
		if cfg.Server.APIKey != "" {
			cfg.Server.APIKeySource = APIKeyFromEnv
		}
	}
	if cfg.Server.URLBase == "" {
		cfg.Server.URLBase = os.Getenv("IMPROVEARR_URL_BASE")
	}
	base, err := normalizeURLBase(cfg.Server.URLBase)
	if err != nil {
		return nil, err
	}
	cfg.Server.URLBase = base
	if cfg.Server.AllowedHosts, err = NormalizeAllowedHosts(cfg.Server.AllowedHosts); err != nil {
		return nil, err
	}
	if cfg.Server.TrustedProxies, err = NormalizeTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return nil, err
	}
	if cfg.Prowlarr != nil {
		if cfg.Prowlarr.Interval == 0 {
			cfg.Prowlarr.Interval = Duration(DefaultProwlarrInterval)
		}
		if len(cfg.Prowlarr.Categories) == 0 {
			cfg.Prowlarr.Categories = slices.Clone(DefaultProwlarrCategories)
		}
		for _, id := range cfg.Prowlarr.Categories {
			if !IsMovieCategory(id) && !IsTVCategory(id) {
				return nil, fmt.Errorf("prowlarr: categories must be movie (2000-2999) or TV (5000-5999) categories, got %d", id)
			}
		}
	}
	if cfg.Tracearr != nil && cfg.Tracearr.CacheTTL == 0 {
		cfg.Tracearr.CacheTTL = Duration(15 * time.Second)
	}

	clients := map[string]string{} // name -> type
	for i := range cfg.DownloadClients {
		dc := &cfg.DownloadClients[i]
		dc.Type = strings.ToLower(dc.Type)
		if dc.Name == "" || dc.URL == "" {
			return nil, errors.New("every download client needs name and url")
		}
		if dc.Type != "qbittorrent" && dc.Type != "sabnzbd" {
			return nil, fmt.Errorf("download client %s: type must be qbittorrent or sabnzbd", dc.Name)
		}
		if dc.Category == "" {
			dc.Category = "improvearr"
		}
		clients[dc.Name] = dc.Type
	}

	seen := map[string]bool{}
	for _, list := range [][]ArrInstance{cfg.Sonarr, cfg.Radarr} {
		for i := range list {
			inst := &list[i]
			if inst.Name == "" || inst.URL == "" || inst.APIKey == "" {
				return nil, errors.New("every sonarr/radarr instance needs name, url and api_key")
			}
			if seen[inst.Name] {
				return nil, fmt.Errorf("duplicate instance name %q", inst.Name)
			}
			seen[inst.Name] = true
			inst.URL = strings.TrimRight(inst.URL, "/")
			inst.DryRun = cfg.DryRun
			if inst.DryRunOverride != nil {
				inst.DryRun = *inst.DryRunOverride
			}
			inst.Rules = cfg.Rules.clone() // start from the global rules...
			if !inst.RulesNode.IsZero() {
				// ...and decode the instance's overrides on top, field by field.
				if err := inst.RulesNode.Decode(&inst.Rules); err != nil {
					return nil, fmt.Errorf("instance %s rules: %w", inst.Name, err)
				}
			}
			if err := inst.Rules.Validate(); err != nil {
				return nil, fmt.Errorf("instance %s rules: %w", inst.Name, err)
			}
			if inst.Mode == "" {
				inst.Mode = "import"
			}
			if inst.ImportMode == "" {
				inst.ImportMode = "auto"
			}
			switch {
			case inst.Mode != "import" && inst.Mode != "push":
				return nil, fmt.Errorf("instance %s: mode must be import or push", inst.Name)
			case inst.ImportMode != "auto" && inst.ImportMode != "copy" && inst.ImportMode != "move":
				return nil, fmt.Errorf("instance %s: import_mode must be auto, copy or move", inst.Name)
			case inst.Mode == "import" && len(cfg.DownloadClients) == 0:
				return nil, fmt.Errorf("instance %s uses import mode but no download_clients are configured", inst.Name)
			}
			for _, n := range []string{inst.TorrentClient, inst.UsenetClient} {
				if _, ok := clients[n]; n != "" && !ok {
					return nil, fmt.Errorf("instance %s: unknown download client %q", inst.Name, n)
				}
			}
		}
	}
	return cfg, nil
}

// clone copies r so decoding instance overrides into the copy can't change r
// through a shared pointer.
func (r Rules) clone() Rules {
	if r.DelayBypassFormatScore != nil {
		v := *r.DelayBypassFormatScore
		r.DelayBypassFormatScore = &v
	}
	r.QualityProfiles = slices.Clone(r.QualityProfiles)
	return r
}

// Validate checks rule values that would otherwise fail at runtime.
func (r Rules) Validate() error {
	switch r.Missing {
	case "passthrough", "ignore":
	default:
		return fmt.Errorf("missing must be passthrough or ignore, got %q", r.Missing)
	}
	switch r.Playback.Scope {
	case "item", "series", "any":
	default:
		return fmt.Errorf("playback.scope must be item, series or any, got %q", r.Playback.Scope)
	}
	switch r.Schedule.Gate {
	case "import", "download", "both":
	default:
		return fmt.Errorf("schedule.gate must be import, download or both, got %q", r.Schedule.Gate)
	}
	switch r.TorrentTimeoutAction {
	case "", TimeoutDelete, TimeoutDeleteIfEmpty, TimeoutNone:
	default:
		return fmt.Errorf("torrent_timeout_action must be delete, delete_if_empty or none, got %q", r.TorrentTimeoutAction)
	}
	switch r.RejectAction {
	case "", RejectKeep, RejectDelete:
	default:
		return fmt.Errorf("reject_action must be keep or delete, got %q", r.RejectAction)
	}
	if r.DelayFactor < MinDelayFactor || r.DelayFactor > MaxDelayFactor {
		return fmt.Errorf("delay_factor must be between %g and %g, got %g", MinDelayFactor, MaxDelayFactor, r.DelayFactor)
	}
	if r.FallbackDelay < 0 {
		return fmt.Errorf("fallback_delay must not be negative, got %s", r.FallbackDelay.D())
	}
	if r.PackMinUpgradePercent < 1 || r.PackMinUpgradePercent > 100 {
		return fmt.Errorf("pack_min_upgrade_percent must be between 1 and 100, got %d", r.PackMinUpgradePercent)
	}
	for _, p := range r.QualityProfiles {
		if strings.TrimSpace(p) == "" {
			return errors.New("quality_profiles entries must not be empty")
		}
	}
	_, err := r.Schedule.compile()
	return err
}

// UpgradesProfile reports whether upgrades are enabled for the quality profile
// with this ID and name: QualityProfiles is empty, or lists its name or ID.
func (r Rules) UpgradesProfile(id int, name string) bool {
	if len(r.QualityProfiles) == 0 {
		return true
	}
	for _, p := range r.QualityProfiles {
		p = strings.TrimSpace(p)
		if strings.EqualFold(p, strings.TrimSpace(name)) || p == strconv.Itoa(id) {
			return true
		}
	}
	return false
}

// normalizeURLBase turns "improvearr", "/improvearr/" and so on into
// "/improvearr", and "" or "/" into "".
func normalizeURLBase(s string) (string, error) {
	s = strings.Trim(strings.TrimSpace(s), "/")
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "?#%\\ \"'<>") {
		return "", fmt.Errorf("server.url_base %q: must be a plain path such as /improvearr", s)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("server.url_base %q: must be a plain path such as /improvearr", s)
		}
	}
	return "/" + s, nil
}
