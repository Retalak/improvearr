package auth

import (
	"sync"
	"time"
)

// Limiter slows down password guessing: once a client (an IP address) has
// failed to sign in MaxFailures times within Window, its attempts are
// refused unchecked until the oldest of those failures is Window old.
// A successful sign-in clears the client's failures. The zero value is not
// usable: use NewLimiter.
type Limiter struct {
	MaxFailures int
	Window      time.Duration

	mu    sync.Mutex
	fails map[string][]time.Time
	now   func() time.Time
}

// maxClients bounds the memory a flood of addresses can take: beyond it,
// the failures of every client are forgotten.
const maxClients = 10000

// NewLimiter allows maxFailures failed sign-ins per client within window.
func NewLimiter(maxFailures int, window time.Duration) *Limiter {
	return &Limiter{MaxFailures: maxFailures, Window: window, fails: map[string][]time.Time{}, now: time.Now}
}

// Allow reports whether client may try to sign in now, and if not, how long
// until it may.
func (l *Limiter) Allow(client string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fs := l.recentLocked(client)
	if len(fs) < l.MaxFailures {
		return true, 0
	}
	return false, fs[len(fs)-l.MaxFailures].Add(l.Window).Sub(l.now())
}

// Fail records a failed sign-in by client.
func (l *Limiter) Fail(client string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fs := l.recentLocked(client)
	if _, ok := l.fails[client]; !ok && len(l.fails) >= maxClients {
		clear(l.fails)
	}
	l.fails[client] = append(fs, l.now())
}

// Succeed clears client's failures.
func (l *Limiter) Succeed(client string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, client)
}

// recentLocked drops client's failures older than Window and returns the rest.
func (l *Limiter) recentLocked(client string) []time.Time {
	fs := l.fails[client]
	cut := l.now().Add(-l.Window)
	i := 0
	for i < len(fs) && !fs[i].After(cut) {
		i++
	}
	fs = fs[i:]
	if len(fs) == 0 {
		delete(l.fails, client)
		return nil
	}
	l.fails[client] = fs
	return fs
}
