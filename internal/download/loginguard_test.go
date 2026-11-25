package download

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/loginguard"
)

// After a rejected login a client sends nothing more; a new client (as built
// by a config reload or a restart) tries again.
func TestRejectedLoginIsNotRetried(t *testing.T) {
	cases := []struct {
		name    string
		cfg     config.DownloadClient
		handler func(w http.ResponseWriter, r *http.Request)
	}{
		{"qbittorrent fails", config.DownloadClient{Type: "qbittorrent", Username: "u", Password: "bad"},
			func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("Fails.")) }},
		{"qbittorrent 401", config.DownloadClient{Type: "qbittorrent", Username: "u", Password: "bad"},
			func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }},
		{"sabnzbd 403", config.DownloadClient{Type: "sabnzbd", APIKey: "bad"},
			func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }},
		{"sabnzbd api key error", config.DownloadClient{Type: "sabnzbd", APIKey: "bad"},
			func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"status":false,"error":"API Key Incorrect"}`))
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				tc.handler(w, r)
			}))
			defer srv.Close()
			cfg := tc.cfg
			cfg.Name, cfg.URL, cfg.Category = "dl", srv.URL, "improvearr"
			c, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			for i := 0; i < 3; i++ {
				if err := c.Ping(ctx); !errors.Is(err, loginguard.ErrSuspended) {
					t.Fatalf("ping %d: want a suspended login, got %v", i, err)
				}
			}
			if _, err := c.Status(ctx, "x"); !errors.Is(err, loginguard.ErrSuspended) {
				t.Fatalf("status: want a suspended login, got %v", err)
			}
			if n := hits.Load(); n != 1 {
				t.Fatalf("server contacted %d times, want 1", n)
			}
			c2, _ := New(cfg)
			_ = c2.Ping(ctx)
			if n := hits.Load(); n != 2 {
				t.Fatalf("new client: server contacted %d times, want 2", n)
			}
		})
	}
}

// A qBittorrent IP ban expires on its own, so it does not stop retries.
func TestQBittorrentBanIsRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	c, _ := New(config.DownloadClient{Name: "qb", Type: "qbittorrent", URL: srv.URL, Username: "u", Password: "p"})
	for i := 0; i < 2; i++ {
		if err := c.Ping(context.Background()); err == nil || errors.Is(err, loginguard.ErrSuspended) {
			t.Fatalf("ping %d: want a retryable ban error, got %v", i, err)
		}
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("server contacted %d times, want 2", n)
	}
}
