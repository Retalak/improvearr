// Package auth keeps the web UI's login in the database.
//
// The username and password are never stored. The database holds one bcrypt
// hash of the two together, so it reveals neither the password nor the
// username, and a login is checked with a single bcrypt comparison. The
// login has three states:
//
//   - Unset: no login has been set up yet. The UI asks for one, and offers
//     to go on without one.
//   - Enabled: the UI asks for the username and password.
//   - Disabled: the user chose to run without a login.
package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Mode is the state of the login.
type Mode string

const (
	Unset    Mode = "unset"
	Enabled  Mode = "enabled"
	Disabled Mode = "disabled"
)

// Store keys. An empty value counts as not set.
const (
	modeKey = "auth_mode"
	hashKey = "auth_credentials"
)

// HashCost is the bcrypt cost of new credential hashes. Tests may lower it.
var HashCost = 12

// Store saves the login. *store.Store implements it.
type Store interface {
	GetString(ctx context.Context, key string) (string, bool, error)
	SetString(ctx context.Context, key, v string) error
}

// Manager holds the login in use and saves changes to it.
type Manager struct {
	st Store

	mu   sync.RWMutex
	mode Mode
	hash string
	// verified remembers credentials that recently matched, so a reverse
	// proxy that sends basic auth with every request doesn't cost a bcrypt
	// comparison (tens to hundreds of milliseconds) each time. Wrong
	// credentials are never remembered: each guess pays the full cost.
	verified map[[32]byte]bool
}

const maxVerified = 64

// Load reads the login saved in st.
func Load(ctx context.Context, st Store) (*Manager, error) {
	m := &Manager{st: st, verified: map[[32]byte]bool{}}
	mode, _, err := st.GetString(ctx, modeKey)
	if err != nil {
		return nil, fmt.Errorf("reading the login settings: %w", err)
	}
	hash, _, err := st.GetString(ctx, hashKey)
	if err != nil {
		return nil, fmt.Errorf("reading the login settings: %w", err)
	}
	switch Mode(mode) {
	case Enabled:
		if _, err := bcrypt.Cost([]byte(hash)); err != nil {
			// A login that can't be checked would lock everyone out: ask
			// for a new one instead.
			m.mode = Unset
		} else {
			m.mode, m.hash = Enabled, hash
		}
	case Disabled:
		m.mode = Disabled
	default:
		m.mode = Unset
	}
	return m, nil
}

// Mode returns the state of the login. A nil Manager has the login disabled.
func (m *Manager) Mode() Mode {
	if m == nil {
		return Disabled
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode
}

// Secret identifies the login in use: it changes whenever the username or
// password does, and is "" without a login. Session cookies are signed with
// it, so changing the login signs everyone out.
func (m *Manager) Secret() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hash
}

// Check reports whether user and pass are the login. It is false unless a
// login is enabled.
func (m *Manager) Check(user, pass string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	mode, hash := m.mode, m.hash
	k := sha256.Sum256([]byte(hash + "\x00" + user + "\x00" + pass))
	ok := m.verified[k]
	m.mu.RUnlock()
	if mode != Enabled {
		return false
	}
	if ok {
		return true
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), credentials(user, pass)) != nil {
		return false
	}
	m.mu.Lock()
	if m.hash == hash { // not changed meanwhile
		if len(m.verified) >= maxVerified {
			clear(m.verified)
		}
		m.verified[k] = true
	}
	m.mu.Unlock()
	return true
}

// Set saves a new login and turns the login on.
func (m *Manager) Set(ctx context.Context, user, pass string) error {
	if err := Validate(user, pass); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword(credentials(user, pass), HashCost)
	if err != nil {
		return err
	}
	return m.save(ctx, Enabled, string(h))
}

// Disable turns the login off. The UI is then open to anyone who can reach it.
func (m *Manager) Disable(ctx context.Context) error { return m.save(ctx, Disabled, "") }

func (m *Manager) save(ctx context.Context, mode Mode, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// The hash first: a failure in between must not enable a login without one.
	if err := m.st.SetString(ctx, hashKey, hash); err != nil {
		return fmt.Errorf("saving the login: %w", err)
	}
	if err := m.st.SetString(ctx, modeKey, string(mode)); err != nil {
		return fmt.Errorf("saving the login: %w", err)
	}
	m.mode, m.hash = mode, hash
	clear(m.verified)
	return nil
}

// Reset removes the saved login, so the UI asks for a new one when
// improvearr next starts. It is for when the login is forgotten.
func Reset(ctx context.Context, st Store) error {
	if err := st.SetString(ctx, modeKey, ""); err != nil {
		return err
	}
	return st.SetString(ctx, hashKey, "")
}

// MinPasswordLength is the fewest characters a new password can have.
const MinPasswordLength = 8

// Validate reports why user and pass can't be used as the login.
func Validate(user, pass string) error {
	switch {
	case strings.TrimSpace(user) == "":
		return errors.New("enter a username")
	case user != strings.TrimSpace(user):
		return errors.New("the username can't start or end with a space")
	case pass == "":
		return errors.New("enter a password")
	case utf8.RuneCountInString(pass) < MinPasswordLength:
		return fmt.Errorf("the password must be at least %d characters", MinPasswordLength)
	}
	return nil
}

// credentials is what is hashed: a SHA-256 of the username and password
// together, so the hash covers the username too, and long passwords aren't
// cut short by bcrypt's 72-byte limit.
func credentials(user, pass string) []byte {
	sum := sha256.Sum256([]byte("improvearr login\x00" + user + "\x00" + pass))
	return []byte(base64.StdEncoding.EncodeToString(sum[:]))
}
