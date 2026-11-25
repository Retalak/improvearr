// Package loginguard stops a client from retrying a service that rejected its
// credentials. Retrying a wrong API key or password only adds failed logins on
// the other side (and can get improvearr's IP banned), so once a login fails
// the client fails fast without sending anything. A config reload that changes
// the client's settings builds a new client, and a restart starts over, so
// either one lifts the block.
package loginguard

import (
	"errors"
	"sync"
)

// ErrSuspended matches (with errors.Is) an error from a client that is no
// longer trying to log in.
var ErrSuspended = errors.New("login suspended")

// Guard records a client's first login failure. The zero value is ready to use.
type Guard struct {
	mu  sync.Mutex
	err error
}

// Check returns the recorded failure, or nil if logins are still allowed.
func (g *Guard) Check() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

// Fail records err as a login failure and returns the error to report: err,
// marked as suspended. Later calls to Check return the same error.
func (g *Guard) Fail(err error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err == nil {
		g.err = &suspendedError{cause: err}
	}
	return g.err
}

type suspendedError struct{ cause error }

func (e *suspendedError) Error() string {
	return e.cause.Error() + "; not trying again until its login details change in the config or improvearr restarts"
}

func (e *suspendedError) Unwrap() error { return e.cause }

func (e *suspendedError) Is(target error) bool { return target == ErrSuspended }
