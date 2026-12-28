package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/loginguard"
	"github.com/Retalak/improvearr/internal/neturl"
)

type sabnzbd struct {
	baseClient
	url, key, category string
	http               *http.Client
	// auth stops all requests once the API key is rejected.
	auth loginguard.Guard
}

func newSABnzbd(b baseClient, c config.DownloadClient) *sabnzbd {
	return &sabnzbd{baseClient: b, url: strings.TrimRight(c.URL, "/"), key: c.APIKey, category: c.Category,
		http: &http.Client{Timeout: httpTimeout}}
}

func (s *sabnzbd) Protocol() string { return "usenet" }

func (s *sabnzbd) api(ctx context.Context, q url.Values, out any) error {
	if err := s.auth.Check(); err != nil {
		return err
	}
	q.Set("apikey", s.key)
	q.Set("output", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url+"/api?"+q.Encode(), nil)
	if err != nil {
		return neturl.ShortError(err)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return neturl.ShortError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return s.auth.Fail(fmt.Errorf("sabnzbd %s: %s: login failed, check the api_key", q.Get("mode"), resp.Status))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sabnzbd %s: %s", q.Get("mode"), resp.Status)
	}
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return err
	}
	var e struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		if strings.Contains(strings.ToLower(e.Error), "api key") {
			return s.auth.Fail(fmt.Errorf("sabnzbd %s: login failed, check the api_key: %s", q.Get("mode"), e.Error))
		}
		return fmt.Errorf("sabnzbd %s: %s", q.Get("mode"), e.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Add asks SABnzbd to fetch the NZB itself. nzbname is set to the release
// title so the job folder (and therefore the *arr's parsing) uses it.
func (s *sabnzbd) Add(ctx context.Context, r Release) (string, error) {
	if r.DownloadURL == "" {
		return "", errors.New("sabnzbd: release has no download url")
	}
	var out struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
	}
	q := url.Values{"mode": {"addurl"}, "name": {r.DownloadURL}, "nzbname": {r.Title}, "cat": {s.category}}
	if err := s.api(ctx, q, &out); err != nil {
		return "", err
	}
	if !out.Status || len(out.IDs) == 0 {
		return "", errors.New("sabnzbd did not accept the nzb")
	}
	return out.IDs[0], nil
}

func (s *sabnzbd) Status(ctx context.Context, id string) (*Item, error) {
	var queue struct {
		Queue struct {
			Slots []struct {
				ID         string `json:"nzo_id"`
				Filename   string `json:"filename"`
				Status     string `json:"status"`
				Percentage string `json:"percentage"`
			} `json:"slots"`
		} `json:"queue"`
	}
	if err := s.api(ctx, url.Values{"mode": {"queue"}, "nzo_ids": {id}}, &queue); err != nil {
		return nil, err
	}
	for _, sl := range queue.Queue.Slots {
		if sl.ID == id {
			pct, _ := strconv.ParseFloat(sl.Percentage, 64)
			return &Item{ID: id, Name: sl.Filename, State: StateDownloading, Progress: pct / 100, Message: sl.Status}, nil
		}
	}

	var hist struct {
		History struct {
			Slots []struct {
				ID          string `json:"nzo_id"`
				Name        string `json:"name"`
				Status      string `json:"status"`
				Storage     string `json:"storage"`
				FailMessage string `json:"fail_message"`
			} `json:"slots"`
		} `json:"history"`
	}
	if err := s.api(ctx, url.Values{"mode": {"history"}, "nzo_ids": {id}}, &hist); err != nil {
		return nil, err
	}
	for _, sl := range hist.History.Slots {
		if sl.ID != id {
			continue
		}
		it := &Item{ID: id, Name: sl.Name, ContentPath: sl.Storage, Progress: 1, Message: sl.Status}
		switch sl.Status {
		case "Completed":
			it.State = StateCompleted
		case "Failed":
			it.State, it.Message = StateFailed, sl.FailMessage
		default: // Queued, Verifying, Repairing, Extracting, Moving, Running, Fetching
			it.State = StateDownloading
		}
		return it, nil
	}
	return nil, nil
}

func (s *sabnzbd) Remove(ctx context.Context, id string, deleteData bool) error {
	del := "0"
	if deleteData {
		del = "1"
	}
	for _, mode := range []string{"queue", "history"} {
		q := url.Values{"mode": {mode}, "name": {"delete"}, "value": {id}, "del_files": {del}}
		if err := s.api(ctx, q, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *sabnzbd) Ping(ctx context.Context) error {
	return s.api(ctx, url.Values{"mode": {"version"}}, nil)
}
