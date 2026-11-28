package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/loginguard"
)

type qbittorrent struct {
	baseClient
	url, user, pass, category string
	http                      *http.Client
	// auth stops all requests once the username or password is rejected.
	auth loginguard.Guard

	mu       sync.Mutex
	loggedIn bool
	catReady bool
}

func newQBittorrent(b baseClient, c config.DownloadClient) *qbittorrent {
	jar, _ := cookiejar.New(nil)
	return &qbittorrent{
		baseClient: b, url: strings.TrimRight(c.URL, "/"), user: c.Username, pass: c.Password,
		category: c.Category, http: &http.Client{Timeout: httpTimeout, Jar: jar},
	}
}

func (q *qbittorrent) Protocol() string { return "torrent" }

func (q *qbittorrent) login(ctx context.Context) error {
	form := url.Values{"username": {q.user}, "password": {q.pass}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", q.url)
	resp, err := q.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	// Older qBittorrent replies 200 "Ok." on success and 200 "Fails." on bad
	// credentials. WebAPI 2.11.8+ replies 204 No Content on success, and
	// WebAPI 2.14.0+ replies 401 on bad credentials, so accept any 2xx.
	if resp.StatusCode/100 != 2 || strings.TrimSpace(string(body)) == "Fails." {
		hint := "check the username and password"
		if resp.StatusCode == http.StatusForbidden {
			hint = "qBittorrent has banned improvearr's IP after too many failed logins"
		}
		err := fmt.Errorf("qbittorrent login failed (%s): %s %s", hint, resp.Status, strings.TrimSpace(string(body)))
		// A rejected username or password stops further logins. An IP ban
		// expires on its own, so keep trying; once it lifts, wrong credentials
		// are caught here.
		if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusUnauthorized {
			return q.auth.Fail(err)
		}
		return err
	}
	q.loggedIn = true
	return nil
}

// do sends a request, logging in first and once more if the session expired.
func (q *qbittorrent) do(ctx context.Context, method, path string, body func() (io.Reader, string), out any) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.auth.Check(); err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if !q.loggedIn {
			if err := q.login(ctx); err != nil {
				return err
			}
		}
		var rdr io.Reader
		ctype := ""
		if body != nil {
			rdr, ctype = body()
		}
		req, err := http.NewRequestWithContext(ctx, method, q.url+path, rdr)
		if err != nil {
			return err
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		req.Header.Set("Referer", q.url)
		resp, err := q.http.Do(req)
		if err != nil {
			return err
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden && attempt == 0 {
			q.loggedIn = false
			continue
		}
		if resp.StatusCode == http.StatusConflict && strings.HasSuffix(path, "/createCategory") {
			return nil // already exists
		}
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("qbittorrent %s: %s %s", path, resp.Status, strings.TrimSpace(string(data)))
		}
		if out != nil {
			return json.Unmarshal(data, out)
		}
		if s := strings.TrimSpace(string(data)); s == "Fails." {
			return fmt.Errorf("qbittorrent %s: request failed", path)
		}
		return nil
	}
	return errors.New("qbittorrent: authentication failed")
}

func formBody(v url.Values) func() (io.Reader, string) {
	return func() (io.Reader, string) {
		return strings.NewReader(v.Encode()), "application/x-www-form-urlencoded"
	}
}

func (q *qbittorrent) ensureCategory(ctx context.Context) error {
	if q.catReady {
		return nil
	}
	if err := q.do(ctx, http.MethodPost, "/api/v2/torrents/createCategory",
		formBody(url.Values{"category": {q.category}}), nil); err != nil {
		return err
	}
	q.catReady = true
	return nil
}

func (q *qbittorrent) Add(ctx context.Context, r Release) (string, error) {
	if err := q.ensureCategory(ctx); err != nil {
		return "", err
	}
	magnet, data := r.MagnetURL, []byte(nil)
	if r.DownloadURL != "" {
		var err error
		data, magnet, err = fetchTorrent(ctx, q.http, r.DownloadURL)
		if err != nil {
			if r.MagnetURL == "" {
				return "", err
			}
			magnet, data = r.MagnetURL, nil
		}
	}

	fields := map[string]string{"category": q.category, "tags": "improvearr", "rename": r.Title}
	var hash string
	var err error
	if data != nil {
		if hash, err = InfoHash(data); err != nil {
			return "", err
		}
	} else {
		if hash, err = MagnetHash(magnet); err != nil {
			return "", err
		}
		fields["urls"] = magnet
	}
	// qBittorrent won't add a torrent twice (older versions even answer "Ok."),
	// so a torrent it already has would be tracked as improvearr's own.
	var have []qbTorrent
	if err := q.do(ctx, http.MethodGet, "/api/v2/torrents/info?hashes="+url.QueryEscape(hash), nil, &have); err != nil {
		return "", err
	}
	if len(have) > 0 {
		if have[0].Category == q.category {
			return hash, nil // improvearr's own, e.g. kept after an earlier attempt
		}
		cat := have[0].Category
		if cat == "" {
			cat = "none"
		}
		return "", fmt.Errorf("%w: qbittorrent has this torrent in category %q", ErrAlreadyInClient, cat)
	}
	body := func() (io.Reader, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		if data != nil {
			fw, _ := mw.CreateFormFile("torrents", hash+".torrent")
			_, _ = fw.Write(data)
		}
		_ = mw.Close()
		return &buf, mw.FormDataContentType()
	}
	if err := q.do(ctx, http.MethodPost, "/api/v2/torrents/add", body, nil); err != nil {
		return "", err
	}
	return hash, nil
}

type qbTorrent struct {
	Hash        string  `json:"hash"`
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	State       string  `json:"state"`
	Progress    float64 `json:"progress"`
	ContentPath string  `json:"content_path"`
	SavePath    string  `json:"save_path"`
}

func (q *qbittorrent) Status(ctx context.Context, id string) (*Item, error) {
	var ts []qbTorrent
	if err := q.do(ctx, http.MethodGet, "/api/v2/torrents/info?hashes="+url.QueryEscape(id), nil, &ts); err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, nil
	}
	t := ts[0]
	it := &Item{ID: id, Name: t.Name, Progress: t.Progress, ContentPath: t.ContentPath, State: StateDownloading}
	if it.ContentPath == "" {
		it.ContentPath = strings.TrimRight(t.SavePath, "/") + "/" + t.Name
	}
	switch t.State {
	case "error", "missingFiles":
		it.State, it.Message = StateFailed, "qbittorrent reports state "+t.State
	case "uploading", "stalledUP", "pausedUP", "stoppedUP", "queuedUP", "forcedUP":
		it.State = StateCompleted
	case "checkingUP", "moving", "checkingResumeData":
		// still settling; report as downloading until it is done
	default:
		if t.Progress >= 1 && strings.HasSuffix(t.State, "UP") {
			it.State = StateCompleted
		}
	}
	return it, nil
}

func (q *qbittorrent) Remove(ctx context.Context, id string, deleteData bool) error {
	return q.do(ctx, http.MethodPost, "/api/v2/torrents/delete",
		formBody(url.Values{"hashes": {id}, "deleteFiles": {fmt.Sprint(deleteData)}}), nil)
}

func (q *qbittorrent) Ping(ctx context.Context) error {
	return q.do(ctx, http.MethodGet, "/api/v2/app/version", nil, nil)
}
