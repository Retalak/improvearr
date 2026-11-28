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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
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
	modeKey     = "auth_mode"
	hashKey     = "auth_credentials"
	sessionsKey = "auth_sessions"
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
	// rejected remembers credentials that recently failed, so the same wrong
	// credentials sent again and again (by a reverse proxy that forwards its
	// own basic auth, say) are refused without a bcrypt comparison, and
	// aren't taken for a new guess (see KnownWrong).
	rejected map[[32]byte]bool
	// sessions are the signed-in browsers: the SHA-256 of each session ID
	// (hex) and when it expires. Only the hashes are saved, so the database
	// doesn't hold anything a browser could sign in with.
	sessions map[string]int64
	now      func() time.Time
}

const maxVerified = 64

const maxRejected = 1024

// MaxSessions is the most sessions kept; the oldest are ended beyond it.
const MaxSessions = 100

// bcryptSlots caps the bcrypt comparisons run at once. Each one keeps a CPU
// busy for tens to hundreds of milliseconds, and anyone who can reach
// improvearr can ask for one by sending a wrong password.
var bcryptSlots = make(chan struct{}, max(1, runtime.NumCPU()/2))

// Load reads the login saved in st.
func Load(ctx context.Context, st Store) (*Manager, error) {
	m := &Manager{st: st, verified: map[[32]byte]bool{}, rejected: map[[32]byte]bool{}, sessions: map[string]int64{}, now: time.Now}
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
	if m.mode == Enabled {
		raw, _, err := st.GetString(ctx, sessionsKey)
		if err != nil {
			return nil, fmt.Errorf("reading the login sessions: %w", err)
		}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &m.sessions) // unreadable: everyone signs in again
		}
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
	m.mu.RLock()
	wrong := m.rejected[k]
	m.mu.RUnlock()
	if wrong {
		return false
	}
	bcryptSlots <- struct{}{}
	err := bcrypt.CompareHashAndPassword([]byte(hash), credentials(user, pass))
	<-bcryptSlots
	if err != nil {
		m.mu.Lock()
		if m.hash == hash {
			if len(m.rejected) >= maxRejected {
				clear(m.rejected)
			}
			m.rejected[k] = true
		}
		m.mu.Unlock()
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

// KnownWrong reports whether user and pass recently failed Check, so
// checking them again tells nothing new: they are not another guess.
func (m *Manager) KnownWrong(user, pass string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rejected[sha256.Sum256([]byte(m.hash+"\x00"+user+"\x00"+pass))]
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
	// A new login (or none) signs everyone out.
	if err := m.st.SetString(ctx, sessionsKey, ""); err != nil {
		return fmt.Errorf("saving the login: %w", err)
	}
	m.mode, m.hash = mode, hash
	clear(m.verified)
	clear(m.rejected)
	clear(m.sessions)
	return nil
}

// NewSession starts a session that lasts until expires, and returns its ID:
// a random value for the browser's session cookie. It fails unless a login
// is enabled.
func (m *Manager) NewSession(ctx context.Context, expires time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mode != Enabled {
		return "", errors.New("no login is enabled")
	}
	next := maps.Clone(m.sessions)
	now := m.now().Unix()
	for k, exp := range next {
		if exp <= now {
			delete(next, k)
		}
	}
	if len(next) >= MaxSessions {
		// End the sessions that expire soonest: they were started first.
		keys := make([]string, 0, len(next))
		for k := range next {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return next[keys[i]] < next[keys[j]] })
		for _, k := range keys[:len(next)-MaxSessions+1] {
			delete(next, k)
		}
	}
	next[sessionHash(id)] = expires.Unix()
	if err := m.saveSessions(ctx, next); err != nil {
		return "", err
	}
	return id, nil
}

// SessionValid reports whether id is a session that has not ended or expired.
func (m *Manager) SessionValid(id string) bool {
	if m == nil || id == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	exp, ok := m.sessions[sessionHash(id)]
	return ok && m.mode == Enabled && m.now().Unix() < exp
}

// EndSession ends the session id (signing out), if it exists.
func (m *Manager) EndSession(ctx context.Context, id string) error {
	if m == nil || id == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := sessionHash(id)
	if _, ok := m.sessions[k]; !ok {
		return nil
	}
	next := maps.Clone(m.sessions)
	delete(next, k)
	return m.saveSessions(ctx, next)
}

// saveSessions saves next as the sessions and, once saved, uses it. m.mu is held.
func (m *Manager) saveSessions(ctx context.Context, next map[string]int64) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := m.st.SetString(ctx, sessionsKey, string(raw)); err != nil {
		return fmt.Errorf("saving the login sessions: %w", err)
	}
	m.sessions = next
	return nil
}

func sessionHash(id string) string {
	sum := sha256.Sum256([]byte("improvearr session\x00" + id))
	return hex.EncodeToString(sum[:])
}

// Reset removes the saved login, so the UI asks for a new one when
// improvearr next starts. It is for when the login is forgotten.
func Reset(ctx context.Context, st Store) error {
	if err := st.SetString(ctx, modeKey, ""); err != nil {
		return err
	}
	if err := st.SetString(ctx, sessionsKey, ""); err != nil {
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
