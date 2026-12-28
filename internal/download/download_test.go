package download

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Retalak/improvearr/internal/config"
)

const info = "d6:lengthi1024e4:name8:file.mkv12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae"

var torrentFile = []byte("d8:announce14:http://tracker4:info" + info + "e")

func TestInfoHash(t *testing.T) {
	sum := sha1.Sum([]byte(info))
	want := hex.EncodeToString(sum[:])
	got, err := InfoHash(torrentFile)
	if err != nil || got != want {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
	if _, err := InfoHash([]byte("d4:spami1ee")); err == nil {
		t.Fatal("expected error for torrent without info dict")
	}
	if _, err := InfoHash([]byte("d4:info")); err == nil {
		t.Fatal("expected error for truncated torrent")
	}
}

func TestInfoHashLevels(t *testing.T) {
	nested := func(open string, n int) []byte {
		return []byte("d1:a" + strings.Repeat(open, n) + strings.Repeat("e", n) + "4:info" + info + "e")
	}
	for _, open := range []string{"l", "d1:k"} {
		if _, err := InfoHash(nested(open, maxDepth)); err != nil {
			t.Errorf("%d levels of %q: %v", maxDepth, open, err)
		}
		for _, n := range []int{maxDepth + 1, 5 << 20 / len(open)} {
			if _, err := InfoHash(nested(open, n)); err == nil || !strings.Contains(err.Error(), "levels") {
				t.Errorf("%d levels of %q: err = %v", n, open, err)
			}
		}
	}
}

func TestRequestErrorsNameHostOnly(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close() // nothing listens there now
	c, err := New(config.DownloadClient{Name: "sab", Type: "sabnzbd", URL: base, APIKey: "value1"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, fetchErr := fetchTorrent(context.Background(), &http.Client{}, base+"/value1/file?k=value1")
	_, _, parseErr := fetchTorrent(context.Background(), &http.Client{}, base+"/\x01?k=value1")
	for name, err := range map[string]error{"ping": c.Ping(context.Background()), "fetch": fetchErr, "parse": parseErr} {
		if err == nil || strings.Contains(err.Error(), "value1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if !strings.Contains(fetchErr.Error(), base) {
		t.Errorf("fetch: %v doesn't name %s", fetchErr, base)
	}
}

func TestMagnetHash(t *testing.T) {
	hexHash := "c12fe1c06bba254a9dc9f519b335aa7c1367a88a"
	if h, err := MagnetHash("magnet:?xt=urn:btih:" + strings.ToUpper(hexHash) + "&dn=x"); err != nil || h != hexHash {
		t.Fatalf("hex: got %q %v", h, err)
	}
	if h, err := MagnetHash("magnet:?xt=urn:btih:YEX6DQDLXISUVHOJ6UM3GNNKPQJWPKEK"); err != nil || h != hexHash {
		t.Fatalf("base32: got %q %v", h, err)
	}
	if _, err := MagnetHash("magnet:?dn=nohash"); err == nil {
		t.Fatal("expected error without btih")
	}
}

func TestMapPath(t *testing.T) {
	b := baseClient{mappings: []config.PathMapping{
		{From: "/downloads", To: "/data/downloads"},
		{From: "/downloads/improvearr", To: "/mnt/radarr-dl", Instance: "radarr"},
	}}
	cases := map[[2]string]string{
		{"/downloads/improvearr/x.mkv", "sonarr"}: "/data/downloads/improvearr/x.mkv",
		{"/downloads/improvearr/x.mkv", "radarr"}: "/mnt/radarr-dl/x.mkv",
		{"/downloadsX/x.mkv", "sonarr"}:           "/downloadsX/x.mkv",
		{"/elsewhere/x", "sonarr"}:                "/elsewhere/x",
	}
	for in, want := range cases {
		if got := b.MapPath(in[0], in[1]); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestQBittorrent(t *testing.T) {
	hash, _ := InfoHash(torrentFile)
	var added struct{ category, tags string }
	adds := 0
	torrents := map[string]string{} // hash → category
	loggedIn := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/torrent":
			_, _ = w.Write(torrentFile)
			return
		case "/magnet-redirect":
			http.Redirect(w, r, "magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a", http.StatusFound)
			return
		case "/api/v2/auth/login":
			_ = r.ParseForm()
			if r.Form.Get("password") != "pw" {
				_, _ = w.Write([]byte("Fails."))
				return
			}
			loggedIn = true
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s", Path: "/"})
			_, _ = w.Write([]byte("Ok."))
			return
		}
		if c, err := r.Cookie("SID"); err != nil || c.Value != "s" || !loggedIn {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v2/torrents/createCategory":
			w.WriteHeader(http.StatusConflict) // already exists
		case "/api/v2/torrents/add":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
			}
			adds++
			added.category, added.tags = r.FormValue("category"), r.FormValue("tags")
			if f, _, err := r.FormFile("torrents"); err == nil {
				b, _ := io.ReadAll(f)
				if string(b) != string(torrentFile) {
					t.Error("uploaded torrent differs")
				}
				torrents[hash] = added.category
			} else if h, err := MagnetHash(r.FormValue("urls")); err == nil {
				torrents[h] = added.category
			} else {
				t.Error("expected a torrent file or magnet url")
			}
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/info":
			h := r.URL.Query().Get("hashes")
			cat, ok := torrents[h]
			if !ok {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"hash": h, "name": "Show.S01E01", "state": "stalledUP", "progress": 1.0, "category": cat,
				"content_path": "/downloads/improvearr/Show.S01E01",
			}})
		case "/api/v2/torrents/delete":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(config.DownloadClient{Name: "qb", Type: "qbittorrent", URL: srv.URL, Username: "u", Password: "pw", Category: "improvearr"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := c.Add(ctx, Release{Title: "Show.S01E01", DownloadURL: srv.URL + "/torrent"})
	if err != nil || id != hash {
		t.Fatalf("add: got %q %v, want %q", id, err, hash)
	}
	if added.category != "improvearr" || added.tags != "improvearr" {
		t.Fatalf("wrong category/tags: %+v", added)
	}
	id, err = c.Add(ctx, Release{Title: "Show.S01E02", DownloadURL: srv.URL + "/magnet-redirect"})
	if err != nil || id != "c12fe1c06bba254a9dc9f519b335aa7c1367a88a" {
		t.Fatalf("magnet redirect: got %q %v", id, err)
	}
	it, err := c.Status(ctx, hash)
	if err != nil || it.State != StateCompleted || it.ContentPath != "/downloads/improvearr/Show.S01E01" {
		t.Fatalf("status: %+v %v", it, err)
	}
	if err := c.Remove(ctx, hash, true); err != nil {
		t.Fatal(err)
	}

	// A torrent already in improvearr's category is its own: tracked, not re-added.
	if id, err := c.Add(ctx, Release{Title: "Show.S01E01", DownloadURL: srv.URL + "/torrent"}); err != nil || id != hash || adds != 2 {
		t.Fatalf("own torrent: got %q %v after %d adds", id, err, adds)
	}
	// One in another category is someone else's, e.g. the *arr's own grab.
	torrents[hash] = "sonarr"
	if _, err := c.Add(ctx, Release{Title: "Show.S01E01", DownloadURL: srv.URL + "/torrent"}); !errors.Is(err, ErrAlreadyInClient) || adds != 2 {
		t.Fatalf("someone else's torrent: got %v after %d adds", err, adds)
	}
}

// TestQBittorrentLoginResponses covers the login replies of older and newer
// qBittorrent releases: 200 "Ok."/"Fails." and 204 No Content/401.
func TestQBittorrentLoginResponses(t *testing.T) {
	cases := []struct {
		name    string
		reply   func(w http.ResponseWriter, ok bool)
		pass    string
		wantErr bool
	}{
		{"legacy ok", legacyLogin, "pw", false},
		{"legacy fails", legacyLogin, "bad", true},
		{"no content ok", modernLogin, "pw", false},
		{"unauthorized", modernLogin, "bad", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v2/auth/login":
					_ = r.ParseForm()
					ok := r.Form.Get("password") == "pw"
					if ok {
						http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s", Path: "/"})
					}
					tc.reply(w, ok)
				case "/api/v2/app/version":
					if c, err := r.Cookie("SID"); err != nil || c.Value != "s" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					_, _ = w.Write([]byte("v5.1.0"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c, err := New(config.DownloadClient{Name: "qb", Type: "qbittorrent", URL: srv.URL, Username: "u", Password: tc.pass, Category: "improvearr"})
			if err != nil {
				t.Fatal(err)
			}
			err = c.Ping(context.Background())
			if tc.wantErr != (err != nil) {
				t.Fatalf("ping: wantErr=%v, got %v", tc.wantErr, err)
			}
			if tc.wantErr && !strings.Contains(err.Error(), "login failed") {
				t.Fatalf("expected login failure, got %v", err)
			}
		})
	}
}

func legacyLogin(w http.ResponseWriter, ok bool) {
	if ok {
		_, _ = w.Write([]byte("Ok."))
	} else {
		_, _ = w.Write([]byte("Fails."))
	}
}

func modernLogin(w http.ResponseWriter, ok bool) {
	if ok {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusUnauthorized)
	}
}

func TestSABnzbd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("apikey") != "key" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": false, "error": "API Key Incorrect"})
			return
		}
		switch q.Get("mode") {
		case "addurl":
			if q.Get("cat") != "improvearr" || q.Get("nzbname") != "Show.S01E01" {
				t.Errorf("unexpected addurl params: %v", q)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "nzo_ids": []string{"SABnzbd_nzo_1"}})
		case "queue":
			slots := []any{}
			if q.Get("nzo_ids") == "SABnzbd_nzo_2" {
				slots = append(slots, map[string]any{"nzo_id": "SABnzbd_nzo_2", "status": "Downloading", "percentage": "42"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"queue": map[string]any{"slots": slots}})
		case "history":
			_ = json.NewEncoder(w).Encode(map[string]any{"history": map[string]any{"slots": []any{
				map[string]any{"nzo_id": "SABnzbd_nzo_1", "status": "Completed", "storage": "/downloads/improvearr/Show.S01E01"},
			}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": true})
		}
	}))
	defer srv.Close()

	c, _ := New(config.DownloadClient{Name: "sab", Type: "sabnzbd", URL: srv.URL, APIKey: "key", Category: "improvearr"})
	ctx := context.Background()
	id, err := c.Add(ctx, Release{Title: "Show.S01E01", DownloadURL: "http://indexer/nzb"})
	if err != nil || id != "SABnzbd_nzo_1" {
		t.Fatalf("add: %q %v", id, err)
	}
	if it, err := c.Status(ctx, "SABnzbd_nzo_2"); err != nil || it.State != StateDownloading || it.Progress != 0.42 {
		t.Fatalf("queue status: %+v %v", it, err)
	}
	if it, err := c.Status(ctx, "SABnzbd_nzo_1"); err != nil || it.State != StateCompleted || it.ContentPath == "" {
		t.Fatalf("history status: %+v %v", it, err)
	}
	if it, err := c.Status(ctx, "SABnzbd_nzo_9"); err != nil || it != nil {
		t.Fatalf("missing job should be nil: %+v %v", it, err)
	}
	bad, _ := New(config.DownloadClient{Name: "sab", Type: "sabnzbd", URL: srv.URL, APIKey: "wrong"})
	if err := bad.Ping(ctx); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("expected api key error, got %v", err)
	}
}

// A torrent URL must not get the download client's session cookie, even when
// it points (or redirects) at the download client itself.
func TestFetchTorrentSendsNoCookies(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/file.torrent", http.StatusFound)
			return
		}
		got = r.Header.Get("Cookie")
		_, _ = w.Write([]byte("d4:infod4:name1:xee"))
	}))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "SID", Value: "session", Path: "/"}})
	if _, _, err := fetchTorrent(context.Background(), &http.Client{Jar: jar}, srv.URL+"/redirect"); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("torrent request sent cookies %q", got)
	}
}
