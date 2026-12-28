package auth

import (
	"sync"
	"time"
)

// Limiter limits sign-ins: once a client (an IP address) has failed to sign
// in MaxFailures times within Window, its attempts are refused until the
// oldest of those failures is Window old. A successful sign-in clears the
// client's failures. The zero value is not usable: use NewLimiter.
//
// Every attempt that Allow lets through must end with Fail or Succeed.
type Limiter struct {
	MaxFailures int
	Window      time.Duration

	mu      sync.Mutex
	done    *sync.Cond // signalled when an attempt ends
	fails   map[string][]time.Time
	pending map[string]int // attempts in progress
	now     func() time.Time
}

// maxClients bounds the memory a flood of addresses can take: beyond it,
// the failures of every client are forgotten.
const maxClients = 10000

// NewLimiter allows maxFailures failed sign-ins per client within window.
func NewLimiter(maxFailures int, window time.Duration) *Limiter {
	l := &Limiter{MaxFailures: maxFailures, Window: window, fails: map[string][]time.Time{},
		pending: map[string]int{}, now: time.Now}
	l.done = sync.NewCond(&l.mu)
	return l
}

// Allow starts a sign-in attempt by client, or reports how long until it may
// try again. Attempts in progress count toward MaxFailures: when they use up
// what is left of it, Allow waits for one to end.
func (l *Limiter) Allow(client string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for {
		fs := l.recentLocked(client)
		if len(fs) >= l.MaxFailures {
			return false, fs[len(fs)-l.MaxFailures].Add(l.Window).Sub(l.now())
		}
		if len(fs)+l.pending[client] < l.MaxFailures {
			l.pending[client]++
			return true, 0
		}
		l.done.Wait()
	}
}

// Fail ends an attempt by client that failed.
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
	l.endLocked(client)
}

// Succeed ends an attempt by client that succeeded, and clears its failures.
func (l *Limiter) Succeed(client string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, client)
	l.endLocked(client)
}

func (l *Limiter) endLocked(client string) {
	if l.pending[client]--; l.pending[client] <= 0 {
		delete(l.pending, client)
	}
	l.done.Broadcast()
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
