package config

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
)

// MinAPIKeyLength is the shortest server API key accepted. Shorter keys in the
// config or IMPROVEARR_API_KEY are ignored, as if none were set.
const MinAPIKeyLength = 32

// StoredAPIKeyName is the store key under which a generated API key is saved.
const StoredAPIKeyName = "api_key"

// Where the server API key in use came from (Server.APIKeySource).
const (
	APIKeyFromConfig   = "config"
	APIKeyFromFile     = "file"
	APIKeyFromEnv      = "env"
	APIKeyFromDatabase = "database"
)

// exampleAPIKey is the placeholder in config.example.yml. It is public, so it
// is never accepted as a key.
const exampleAPIKey = "change-me-to-a-long-random-string"

// CheckAPIKey reports why k cannot be used as the server API key, or nil if it can.
func CheckAPIKey(k string) error {
	switch {
	case k == exampleAPIKey:
		return errors.New("it is the placeholder from config.example.yml")
	case len(k) < MinAPIKeyLength:
		return fmt.Errorf("it is %d characters long; it needs at least %d", len(k), MinAPIKeyLength)
	}
	return nil
}

// GenerateAPIKey returns a new random key: 32 lowercase hex characters
// (128 bits from crypto/rand), the same format Sonarr and Radarr use.
func GenerateAPIKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating an API key: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// KeyStore saves the generated API key. *store.Store implements it.
type KeyStore interface {
	GetString(ctx context.Context, key string) (string, bool, error)
	SetString(ctx context.Context, key, v string) error
}

// ResolveAPIKey sets cfg.Server.APIKey from ks when the config and environment
// gave no valid key. The first time, it generates a key and saves it, so the
// same key is used after a restart. It reports whether a key was generated.
func ResolveAPIKey(ctx context.Context, cfg *Config, ks KeyStore) (generated bool, err error) {
	if cfg.Server.APIKey != "" {
		return false, nil
	}
	k, ok, err := ks.GetString(ctx, StoredAPIKeyName)
	if err != nil {
		return false, fmt.Errorf("reading the saved API key: %w", err)
	}
	if !ok || CheckAPIKey(k) != nil {
		if k, err = GenerateAPIKey(); err != nil {
			return false, err
		}
		if err := ks.SetString(ctx, StoredAPIKeyName, k); err != nil {
			return false, fmt.Errorf("saving the generated API key: %w", err)
		}
		generated = true
	}
	cfg.Server.APIKey = k
	cfg.Server.APIKeyStored = true
	cfg.Server.APIKeySource = APIKeyFromDatabase
	return generated, nil
}

// RegenerateAPIKey generates a new key and saves it in ks, replacing the
// saved one. It is only for keys from the database: one set in the config or
// IMPROVEARR_API_KEY would still take precedence over it.
func RegenerateAPIKey(ctx context.Context, ks KeyStore) (string, error) {
	k, err := GenerateAPIKey()
	if err != nil {
		return "", err
	}
	if err := ks.SetString(ctx, StoredAPIKeyName, k); err != nil {
		return "", fmt.Errorf("saving the new API key: %w", err)
	}
	return k, nil
}
