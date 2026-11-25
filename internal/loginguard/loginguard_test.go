package loginguard

import (
	"errors"
	"strings"
	"testing"
)

func TestGuard(t *testing.T) {
	var g Guard
	if err := g.Check(); err != nil {
		t.Fatalf("new guard: %v", err)
	}
	cause := errors.New("login failed, check the api_key")
	err := g.Fail(cause)
	if !errors.Is(err, ErrSuspended) || !errors.Is(err, cause) {
		t.Fatalf("Fail returned %v", err)
	}
	if !strings.HasPrefix(err.Error(), cause.Error()) {
		t.Fatalf("message %q", err)
	}
	// The first failure sticks.
	g.Fail(errors.New("other"))
	if got := g.Check(); got != err {
		t.Fatalf("Check = %v, want %v", got, err)
	}
}
