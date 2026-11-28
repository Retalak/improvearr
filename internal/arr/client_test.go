package arr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Retalak/improvearr/internal/loginguard"
)

func serve(t *testing.T, routes map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Radarr's /parse returns the movie without hasFile; the file must still be found.
func TestRadarrFileWithoutHasFile(t *testing.T) {
	srv := serve(t, map[string]string{
		"/api/v3/parse":     `{"movie":{"id":614,"title":"Zootopia 2","qualityProfileId":1,"movieFileId":973}}`,
		"/api/v3/moviefile": `[{"id":973,"quality":{"quality":{"id":7,"name":"Bluray-1080p"}},"customFormatScore":10}]`,
	})
	c := New("radarr", Radarr, srv.URL, "k")
	ctx := context.Background()
	p, err := c.Parse(ctx, "Zootopia 2 (2025) 1080p")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 1 || !p.Items[0].HasFile || p.Items[0].FileID != 973 {
		t.Fatalf("items = %+v", p.Items)
	}
	f, err := c.File(ctx, p.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || f.ID != 973 || f.Quality.Quality.Name != "Bluray-1080p" {
		t.Fatalf("file = %+v", f)
	}
}

// Even if the item claims no file, Radarr's file list is the source of truth.
func TestRadarrFileIgnoresHasFileFlag(t *testing.T) {
	srv := serve(t, map[string]string{
		"/api/v3/moviefile": `[{"id":5,"quality":{"quality":{"id":7,"name":"Bluray-1080p"}}}]`,
	})
	c := New("radarr", Radarr, srv.URL, "k")
	f, err := c.File(context.Background(), MediaItem{ID: 1})
	if err != nil || f == nil || f.ID != 5 {
		t.Fatalf("file = %+v, err = %v", f, err)
	}
}

func TestRadarrNoFile(t *testing.T) {
	srv := serve(t, map[string]string{"/api/v3/moviefile": `[]`})
	c := New("radarr", Radarr, srv.URL, "k")
	f, err := c.File(context.Background(), MediaItem{ID: 1})
	if err != nil || f != nil {
		t.Fatalf("file = %+v, err = %v", f, err)
	}
}

// A Sonarr episode with an episodeFileId but no hasFile still counts as having a file.
func TestSonarrFileFromEpisodeFileID(t *testing.T) {
	srv := serve(t, map[string]string{
		"/api/v3/parse":           `{"series":{"id":1,"title":"Show","qualityProfileId":1},"episodes":[{"id":10,"seasonNumber":1,"episodeNumber":2,"episodeFileId":100}]}`,
		"/api/v3/episodefile/100": `{"id":100,"quality":{"quality":{"id":5,"name":"WEBDL-720p"}}}`,
	})
	c := New("sonarr", Sonarr, srv.URL, "k")
	ctx := context.Background()
	p, err := c.Parse(ctx, "Show S01E02 720p")
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.File(ctx, p.Items[0])
	if err != nil || f == nil || f.ID != 100 {
		t.Fatalf("file = %+v, err = %v", f, err)
	}
}

func TestRadarrCurrentFilesWithoutHasFile(t *testing.T) {
	srv := serve(t, map[string]string{"/api/v3/movie/614": `{"id":614,"movieFile":{"id":973}}`})
	c := New("radarr", Radarr, srv.URL, "k")
	got, err := c.CurrentFiles(context.Background(), []int{614})
	if err != nil || got[614] != 973 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

// Sonarr rejects repeated episodeIds, so each is sent once even when several
// download files match the same episode.
func TestSonarrCurrentFilesDedupesIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["episodeIds"]
		seen := map[string]bool{}
		for _, id := range ids {
			if seen[id] {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"Expected query to return 2 rows but returned 1"}`))
				return
			}
			seen[id] = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":7,"hasFile":true,"episodeFileId":70}]`))
	}))
	defer srv.Close()
	c := New("sonarr", Sonarr, srv.URL, "k")
	got, err := c.CurrentFiles(context.Background(), []int{7, 7})
	if err != nil || got[7] != 70 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

// After the API key is rejected the client sends nothing more.
func TestRejectedAPIKeyIsNotRetried(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := New("sonarr", Sonarr, srv.URL, "bad")
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := c.Ping(ctx); !errors.Is(err, loginguard.ErrSuspended) {
			t.Fatalf("ping %d: want a suspended login, got %v", i, err)
		}
	}
	if _, err := c.Parse(ctx, "Show.S01E01"); !errors.Is(err, loginguard.ErrSuspended) {
		t.Fatalf("parse: want a suspended login, got %v", err)
	}
	if hits != 1 {
		t.Fatalf("server contacted %d times, want 1", hits)
	}
}

func TestQueued(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(`[
			{"episodeId":10,"movieId":0,"title":"A.720p","quality":{"quality":{"id":5,"name":"WEBDL-720p"}},"customFormatScore":20,"trackedDownloadState":"downloading"},
			{"episodeId":11,"title":"B.1080p","quality":{"quality":{"id":3,"name":"WEBDL-1080p"}},"trackedDownloadState":"failedPending"},
			{"episodeId":11,"title":"C.1080p","quality":{"quality":{"id":3,"name":"WEBDL-1080p"}},"trackedDownloadState":"importPending"}
		]`))
	}))
	t.Cleanup(srv.Close)
	q, err := New("sonarr", Sonarr, srv.URL, "k").Queued(context.Background(), 10, 11)
	if err != nil {
		t.Fatal(err)
	}
	if query != "episodeIds=10&episodeIds=11" {
		t.Fatalf("query = %s", query)
	}
	if len(q) != 2 || q[0].ItemID != 10 || q[0].CustomFormatScore != 20 || q[0].File().Quality.Quality.Name != "WEBDL-720p" ||
		q[1].Title != "C.1080p" {
		t.Fatalf("queued = %+v", q)
	}

	_, err = New("radarr", Radarr, srv.URL, "k").Queued(context.Background(), 614)
	if err != nil || query != "movieId=614" {
		t.Fatalf("radarr query = %s, err = %v", query, err)
	}
}
