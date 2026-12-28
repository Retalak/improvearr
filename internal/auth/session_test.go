package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestSessions(t *testing.T) {
	HashCost = bcrypt.MinCost
	ctx := context.Background()
	st := memStore{}
	m, _ := Load(ctx, st)
	if _, err := m.NewSession(ctx, time.Now().Add(time.Hour)); err == nil {
		t.Error("a session started without a login")
	}
	if err := m.Set(ctx, "admin", "password"); err != nil {
		t.Fatal(err)
	}
	id, err := m.NewSession(ctx, time.Now().Add(time.Hour))
	if err != nil || !m.SessionValid(id) || m.SessionValid(id+"x") {
		t.Fatalf("new session %q valid %t, err %v", id, m.SessionValid(id), err)
	}
	if strings.Contains(st[sessionsKey], id) {
		t.Error("the session ID itself is saved")
	}
	old, _ := m.NewSession(ctx, time.Now().Add(-time.Second))
	if m.SessionValid(old) {
		t.Error("expired session valid")
	}
	if err := m.EndSession(ctx, id); err != nil || m.SessionValid(id) {
		t.Errorf("ended session valid %t, err %v", m.SessionValid(id), err)
	}
	if m2, _ := Load(ctx, st); m2.SessionValid(id) {
		t.Error("ended session valid after a restart")
	}
	id, _ = m.NewSession(ctx, time.Now().Add(time.Hour))
	if err := m.Set(ctx, "admin", "password2"); err != nil || m.SessionValid(id) {
		t.Errorf("session survived a login change (err %v)", err)
	}
	for range MaxSessions + 5 {
		if _, err := m.NewSession(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(m.sessions); n != MaxSessions {
		t.Errorf("%d sessions kept, want %d", n, MaxSessions)
	}
}

func TestKnownWrong(t *testing.T) {
	HashCost = bcrypt.MinCost
	ctx := context.Background()
	m, _ := Load(ctx, memStore{})
	_ = m.Set(ctx, "admin", "password")
	if m.KnownWrong("admin", "nope1234") {
		t.Error("untried credentials known wrong")
	}
	m.Check("admin", "nope1234")
	if !m.KnownWrong("admin", "nope1234") || m.Check("admin", "nope1234") {
		t.Error("failed credentials not remembered")
	}
	_ = m.Set(ctx, "admin", "nope1234")
	if m.KnownWrong("admin", "nope1234") || !m.Check("admin", "nope1234") {
		t.Error("rejection outlived a login change")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter(3, time.Minute)
	l.now = func() time.Time { return now }
	for range 3 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatal("refused early")
		}
		l.Fail("a")
		now = now.Add(time.Second)
	}
	if ok, wait := l.Allow("a"); ok || wait != 57*time.Second {
		t.Errorf("after 3 failures: allowed %t, wait %s", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Error("another client refused")
	}
	now = now.Add(57 * time.Second)
	if ok, _ := l.Allow("a"); !ok {
		t.Error("still refused once the oldest failure aged out")
	}
	l.Fail("a")
	l.Succeed("a")
	if ok, _ := l.Allow("a"); !ok {
		t.Error("refused after a success")
	}
}

func TestLimiterCountsAttemptsInProgress(t *testing.T) {
	for _, succeed := range []bool{false, true} {
		l := NewLimiter(3, time.Minute)
		for range 3 {
			if ok, _ := l.Allow("a"); !ok {
				t.Fatal("refused early")
			}
		}
		next := make(chan bool, 1)
		go func() {
			ok, _ := l.Allow("a")
			next <- ok
		}()
		select {
		case ok := <-next:
			t.Fatalf("a 4th attempt didn't wait (allowed %t)", ok)
		case <-time.After(50 * time.Millisecond):
		}
		if ok, _ := l.Allow("b"); !ok {
			t.Error("another client refused")
		}
		l.Fail("a")
		l.Fail("a")
		if succeed {
			l.Succeed("a")
		} else {
			l.Fail("a")
		}
		select {
		case ok := <-next:
			if ok != succeed {
				t.Errorf("last attempt succeeded %t: next allowed %t", succeed, ok)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting after the attempts ended")
		}
	}
}
