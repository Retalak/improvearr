package config

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

type memKeys map[string]string

func (m memKeys) GetString(_ context.Context, k string) (string, bool, error) {
	v, ok := m[k]
	return v, ok, nil
}

func (m memKeys) SetString(_ context.Context, k, v string) error {
	m[k] = v
	return nil
}

const validKey = "0123456789abcdefghijklmnopqrstuv"

func TestCheckAPIKey(t *testing.T) {
	for k, ok := range map[string]bool{
		validKey:                            true,
		strings.Repeat("a", 32):             true,
		strings.Repeat("a", 31):             false,
		"":                                  false,
		"change-me-to-a-long-random-string": false,
	} {
		if err := CheckAPIKey(k); (err == nil) != ok {
			t.Errorf("CheckAPIKey(%q) = %v, want ok=%t", k, err, ok)
		}
	}
}

func TestGenerateAPIKey(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{32}$`)
	a, err := GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GenerateAPIKey()
	if !re.MatchString(a) || !re.MatchString(b) || a == b {
		t.Fatalf("keys %q, %q", a, b)
	}
	if err := CheckAPIKey(a); err != nil {
		t.Fatalf("generated key not valid: %v", err)
	}
}

func TestParseAPIKeySources(t *testing.T) {
	cases := []struct {
		name, yml, env string
		want           string
		ignored        int
		source         string
	}{
		{"config", "server: {api_key: " + validKey + "}", "", validKey, 0, APIKeyFromConfig},
		{"config trimmed", "server: {api_key: \" " + validKey + " \"}", "", validKey, 0, APIKeyFromConfig},
		{"env", "", "env-" + validKey, "env-" + validKey, 0, APIKeyFromEnv},
		{"config wins over env", "server: {api_key: " + validKey + "}", "env-" + validKey, validKey, 0, APIKeyFromConfig},
		{"short config falls back to env", "server: {api_key: short}", "env-" + validKey, "env-" + validKey, 1, APIKeyFromEnv},
		{"placeholder", "server: {api_key: change-me-to-a-long-random-string}", "", "", 1, ""},
		{"short env", "", "short", "", 1, ""},
		{"short both", "server: {api_key: short}", "short", "", 2, ""},
		{"none", "", "", "", 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("IMPROVEARR_API_KEY", c.env)
			cfg, err := Parse([]byte(c.yml), "test")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Server.APIKey != c.want || len(cfg.Server.APIKeyIgnored) != c.ignored || cfg.Server.APIKeyStored ||
				cfg.Server.APIKeySource != c.source {
				t.Fatalf("server = %+v", cfg.Server)
			}
		})
	}
}

func TestResolveAPIKey(t *testing.T) {
	ctx := context.Background()
	keys := memKeys{}

	// First start: a key is generated and saved.
	cfg := &Config{}
	gen, err := ResolveAPIKey(ctx, cfg, keys)
	if err != nil || !gen || !cfg.Server.APIKeyStored || keys[StoredAPIKeyName] != cfg.Server.APIKey ||
		cfg.Server.APIKeySource != APIKeyFromDatabase {
		t.Fatalf("first: gen=%t err=%v server=%+v saved=%q", gen, err, cfg.Server, keys[StoredAPIKeyName])
	}
	first := cfg.Server.APIKey

	// Restart: the saved key is reused.
	cfg = &Config{}
	if gen, err := ResolveAPIKey(ctx, cfg, keys); err != nil || gen || cfg.Server.APIKey != first {
		t.Fatalf("restart: gen=%t err=%v key=%q, want %q", gen, err, cfg.Server.APIKey, first)
	}

	// A configured key wins and leaves the saved one alone.
	cfg = &Config{Server: Server{APIKey: validKey}}
	if gen, err := ResolveAPIKey(ctx, cfg, keys); err != nil || gen || cfg.Server.APIKey != validKey ||
		cfg.Server.APIKeyStored || keys[StoredAPIKeyName] != first {
		t.Fatalf("configured: gen=%t err=%v server=%+v", gen, err, cfg.Server)
	}

	// A saved key that is not valid is replaced.
	keys[StoredAPIKeyName] = "bad"
	cfg = &Config{}
	if gen, err := ResolveAPIKey(ctx, cfg, keys); err != nil || !gen || CheckAPIKey(cfg.Server.APIKey) != nil {
		t.Fatalf("invalid saved: gen=%t err=%v key=%q", gen, err, cfg.Server.APIKey)
	}
}

type failKeys struct{ memKeys }

func (failKeys) SetString(context.Context, string, string) error { return errors.New("disk full") }

func TestResolveAPIKeySaveError(t *testing.T) {
	cfg := &Config{}
	if _, err := ResolveAPIKey(context.Background(), cfg, failKeys{memKeys{}}); err == nil || cfg.Server.APIKey != "" {
		t.Fatalf("err=%v key=%q, want an error and no key", err, cfg.Server.APIKey)
	}
}
