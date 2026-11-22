// Package config loads improvearr's YAML configuration.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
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
	// Rules are the global upgrade rules. Each instance may override any field.
	Rules Rules `yaml:"rules" json:"rules"`
	// Interval at which held candidates are re-checked.
	TickInterval Duration `yaml:"tick_interval" json:"tick_interval"`
}

type Server struct {
	Listen string `yaml:"listen" json:"listen"`
	// APIKey authenticates webhooks and API calls (X-Api-Key header or ?apikey=).
	APIKey string `yaml:"api_key" json:"-"`
	// Optional basic auth for the web UI. Strongly recommended if exposed.
	Username string `yaml:"username" json:"username,omitempty"`
	Password string `yaml:"password" json:"-"`
	// APIKeyGenerated is true when no key was configured and a random one was made.
	APIKeyGenerated bool `yaml:"-" json:"-"`
}

type ArrInstance struct {
	Name   string `yaml:"name" json:"name"`
	URL    string `yaml:"url" json:"url"`
	APIKey string `yaml:"api_key" json:"-"`
	// DownloadClientID optionally forces the download client used for pushes.
	DownloadClientID int `yaml:"download_client_id" json:"download_client_id,omitempty"`

	// Rules is the effective rule set (global rules with per-instance overrides applied).
	Rules     Rules     `yaml:"-" json:"rules"`
	RulesNode yaml.Node `yaml:"rules" json:"-"`
}

type Prowlarr struct {
	URL        string   `yaml:"url" json:"url"`
	APIKey     string   `yaml:"api_key" json:"-"`
	Interval   Duration `yaml:"interval" json:"interval"`
	IndexerIDs []int    `yaml:"indexer_ids" json:"indexer_ids,omitempty"`
}

type Tracearr struct {
	URL    string `yaml:"url" json:"url"`
	APIKey string `yaml:"api_key" json:"-"`
	// ServerID optionally restricts playback checks to one media server.
	ServerID string   `yaml:"server_id" json:"server_id,omitempty"`
	CacheTTL Duration `yaml:"cache_ttl" json:"cache_ttl"`
}

// Rules are the refinements improvearr layers on top of the *arr decision engine.
type Rules struct {
	// MaxUpgrades caps how many times improvearr will upgrade a single episode/movie. 0 = unlimited.
	MaxUpgrades int `yaml:"max_upgrades" json:"max_upgrades"`
	// Delay holds a qualifying upgrade this long (measured from the first qualifying
	// release for the item) so a better release can supersede it.
	Delay Duration `yaml:"delay" json:"delay"`
	// MaxHold drops held candidates that still could not be pushed (schedule/playback)
	// this long after their delay elapsed. 0 = keep forever.
	MaxHold Duration `yaml:"max_hold" json:"max_hold"`
	// MinFormatScoreGain requires a custom-format-only upgrade to beat the current
	// file's score by at least this much (on top of the profile's minUpgradeFormatScore).
	MinFormatScoreGain int `yaml:"min_format_score_gain" json:"min_format_score_gain"`
	// Schedule restricts when upgrades may be pushed. Empty = any time.
	Schedule Schedule `yaml:"schedule" json:"schedule"`
	// Playback configures the Tracearr "nobody is watching" gate.
	Playback Playback `yaml:"playback" json:"playback"`
	// Missing controls releases for items without a file: "passthrough" pushes
	// immediately (so improvearr can act as the *arr's only RSS feed), "ignore" drops them.
	Missing string `yaml:"missing" json:"missing"`
}

type Schedule struct {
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

// Load reads and validates a config file, applying defaults and per-instance overrides.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		Server:       Server{Listen: ":7979"},
		Database:     "improvearr.db",
		TickInterval: Duration(30 * time.Second),
		Rules:        Rules{Missing: "passthrough", Playback: Playback{Scope: "item"}},
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.Server.APIKey == "" {
		cfg.Server.APIKey = os.Getenv("IMPROVEARR_API_KEY")
	}
	if cfg.Server.APIKey == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		cfg.Server.APIKey = hex.EncodeToString(b)
		cfg.Server.APIKeyGenerated = true
	}
	if cfg.Prowlarr != nil && cfg.Prowlarr.Interval == 0 {
		cfg.Prowlarr.Interval = Duration(5 * time.Minute)
	}
	if cfg.Tracearr != nil && cfg.Tracearr.CacheTTL == 0 {
		cfg.Tracearr.CacheTTL = Duration(15 * time.Second)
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
			inst.Rules = cfg.Rules // start from the global rules...
			if !inst.RulesNode.IsZero() {
				// ...and decode the instance's overrides on top, field by field.
				if err := inst.RulesNode.Decode(&inst.Rules); err != nil {
					return nil, fmt.Errorf("instance %s rules: %w", inst.Name, err)
				}
			}
			if err := inst.Rules.Validate(); err != nil {
				return nil, fmt.Errorf("instance %s rules: %w", inst.Name, err)
			}
		}
	}
	return cfg, nil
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
	_, err := r.Schedule.compile()
	return err
}
