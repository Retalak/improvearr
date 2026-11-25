package tracearr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Retalak/improvearr/internal/loginguard"
)

// After the API key is rejected the client sends nothing more.
func TestRejectedAPIKeyIsNotRetried(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := New(srv.URL, "trr_pub_bad", "", 0)
	for i := 0; i < 3; i++ {
		if err := c.Ping(context.Background()); !errors.Is(err, loginguard.ErrSuspended) {
			t.Fatalf("ping %d: want a suspended login, got %v", i, err)
		}
	}
	if hits != 1 {
		t.Fatalf("server contacted %d times, want 1", hits)
	}
}
