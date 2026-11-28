package auth

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

type memStore map[string]string

func (m memStore) GetString(_ context.Context, k string) (string, bool, error) {
	v, ok := m[k]
	return v, ok, nil
}

func (m memStore) SetString(_ context.Context, k, v string) error {
	m[k] = v
	return nil
}

func TestLifecycle(t *testing.T) {
	HashCost = bcrypt.MinCost
	ctx := context.Background()
	st := memStore{}
	m, err := Load(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if m.Mode() != Unset || m.Check("", "") || m.Secret() != "" {
		t.Fatal("a new database has a login")
	}
	if err := m.Set(ctx, "Admin", "password"); err != nil {
		t.Fatal(err)
	}
	if h := st[hashKey]; !strings.HasPrefix(h, "$2a$") || strings.Contains(h, "Admin") {
		t.Errorf("saved %q, want a bcrypt hash without the username", h)
	}
	if !m.Check("Admin", "password") || m.Check("admin", "password") || m.Check("Admin", "passworD") || m.Check("Admin", "") {
		t.Error("Check is wrong")
	}

	// It is read back from the database.
	m2, err := Load(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Mode() != Enabled || !m2.Check("Admin", "password") || m2.Secret() != m.Secret() {
		t.Error("login not loaded")
	}

	secret := m.Secret()
	if err := m.Set(ctx, "Admin", "password"); err != nil || m.Secret() == secret {
		t.Error("setting the login again keeps the same secret, so sessions would survive it")
	}

	if err := m.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Mode() != Disabled || m.Check("Admin", "password") || m.Secret() != "" {
		t.Error("disabled login still checks")
	}
	if m3, _ := Load(ctx, st); m3.Mode() != Disabled {
		t.Error("disabled login not loaded")
	}

	if err := Reset(ctx, st); err != nil {
		t.Fatal(err)
	}
	if m4, _ := Load(ctx, st); m4.Mode() != Unset {
		t.Error("reset login is not unset")
	}
}

func TestLongPasswords(t *testing.T) {
	HashCost = bcrypt.MinCost
	m, _ := Load(context.Background(), memStore{})
	long := strings.Repeat("x", 100)
	if err := m.Set(context.Background(), "u", long); err != nil {
		t.Fatal(err)
	}
	if m.Check("u", long[:72]) || !m.Check("u", long) {
		t.Error("characters after bcrypt's 72-byte limit are ignored")
	}
}

func TestBrokenHashAsksForNewLogin(t *testing.T) {
	m, _ := Load(context.Background(), memStore{modeKey: "enabled", hashKey: "garbage"})
	if m.Mode() != Unset {
		t.Errorf("mode = %s, want unset", m.Mode())
	}
}

func TestValidate(t *testing.T) {
	for _, c := range [][2]string{{"", "p"}, {" ", "p"}, {" u", "p"}, {"u", ""}, {"u", "1234567"}, {"u", "ééééééé"}} {
		if Validate(c[0], c[1]) == nil {
			t.Errorf("%q/%q accepted", c[0], c[1])
		}
	}
	for _, pass := range []string{"12345678", "éééééééé"} {
		if err := Validate("u", pass); err != nil {
			t.Errorf("%q refused: %v", pass, err)
		}
	}
}

func TestNilManagerIsOpen(t *testing.T) {
	var m *Manager
	if m.Mode() != Disabled || m.Check("a", "b") || m.Secret() != "" {
		t.Error("nil manager")
	}
}
