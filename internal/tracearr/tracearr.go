// Package tracearr queries Tracearr's public API for active playback sessions.
//
// Endpoint: GET {url}/api/v2/public/streams, authenticated with
// "Authorization: Bearer trr_pub_..." (generate a key in Tracearr → Settings).
package tracearr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Retalak/improvearr/internal/loginguard"
)

type Stream struct {
	ID            string `json:"id"`
	ServerName    string `json:"server_name"`
	Username      string `json:"username"`
	MediaTitle    string `json:"media_title"`
	MediaType     string `json:"media_type"` // "movie", "episode", "track", ...
	ShowTitle     string `json:"show_title"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Year          int    `json:"year"`
	State         string `json:"state"`
	ImdbID        string `json:"imdb_id"`
	TmdbID        int    `json:"tmdb_id"`
	TvdbID        int    `json:"tvdb_id"`
}

type Client struct {
	base, key, serverID string
	ttl                 time.Duration
	http                *http.Client
	// auth stops all requests once the API key is rejected.
	auth loginguard.Guard

	mu     sync.Mutex
	cached []Stream
	at     time.Time
}

func New(baseURL, apiKey, serverID string, ttl time.Duration) *Client {
	return &Client{
		base: strings.TrimRight(baseURL, "/"), key: apiKey, serverID: serverID, ttl: ttl,
		http: &http.Client{Timeout: 10 * time.Second},
	}
}

// Streams returns the currently active streams, cached for the configured TTL.
func (c *Client) Streams(ctx context.Context) ([]Stream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.at) < c.ttl {
		return c.cached, nil
	}
	if err := c.auth.Check(); err != nil {
		return nil, err
	}
	u := c.base + "/api/v2/public/streams"
	if c.serverID != "" {
		u += "?server_id=" + url.QueryEscape(c.serverID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, c.auth.Fail(fmt.Errorf("tracearr streams: %s: login failed, check the api_key (trr_pub_…)", resp.Status))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tracearr streams: %s", resp.Status)
	}
	var body struct {
		Data []Stream `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	if body.Data == nil {
		body.Data = []Stream{}
	}
	c.cached, c.at = body.Data, time.Now()
	return c.cached, nil
}

// Ping checks that Tracearr is reachable and the API key is accepted. A
// successful response cached within the TTL counts as reachable.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.Streams(ctx)
	return err
}

// Normalize lowercases a title and strips punctuation for fuzzy comparisons.
func Normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
