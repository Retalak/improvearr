// Package arr is a minimal client for the Sonarr and Radarr v3 APIs, normalising
// the two apps behind one interface.
package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/Retalak/improvearr/internal/loginguard"
)

type Kind string

const (
	Sonarr Kind = "sonarr"
	Radarr Kind = "radarr"
)

type Client struct {
	Name string
	Kind Kind
	base string
	key  string
	http *http.Client
	// auth stops all requests once the API key is rejected.
	auth loginguard.Guard

	mu       sync.Mutex
	profiles map[int]cachedProfile
	propers  cachedPropers
}

type cachedPropers struct {
	v  string
	at time.Time
}

// Values of the *arr's "Propers and Repacks" media management setting.
const (
	PropersPreferAndUpgrade = "preferAndUpgrade"
	PropersDoNotUpgrade     = "doNotUpgrade"
	PropersDoNotPrefer      = "doNotPrefer"
)

type cachedProfile struct {
	p  *QualityProfile
	at time.Time
}

func New(name string, kind Kind, baseURL, apiKey string) *Client {
	return &Client{
		Name: name, Kind: kind, base: baseURL, key: apiKey,
		http:     &http.Client{Timeout: 30 * time.Second},
		profiles: map[int]cachedProfile{},
	}
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	if err := c.auth.Check(); err != nil {
		return err
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return c.auth.Fail(fmt.Errorf("%s %s %s: %s: login failed, check the api_key", c.Kind, method, path, resp.Status))
	}
	if resp.StatusCode >= 300 {
		return &HTTPError{StatusCode: resp.StatusCode,
			msg: fmt.Sprintf("%s %s %s: %s: %s", c.Kind, method, path, resp.Status, truncate(string(data), 300))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// ErrNotFound matches (with errors.Is) an *arr response of 404 Not Found.
var ErrNotFound = errors.New("not found")

// HTTPError is an *arr response with a non-success status.
type HTTPError struct {
	StatusCode int
	msg        string
}

func (e *HTTPError) Error() string { return e.msg }

func (e *HTTPError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ---- shared resource types ----

type Quality struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
}

type Revision struct {
	Version  int  `json:"version"`
	Real     int  `json:"real"`
	IsRepack bool `json:"isRepack"`
}

type QualityModel struct {
	Quality  Quality  `json:"quality"`
	Revision Revision `json:"revision"`
}

type CustomFormat struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type ProfileItem struct {
	ID      int           `json:"id"`
	Name    string        `json:"name"`
	Quality *Quality      `json:"quality"`
	Items   []ProfileItem `json:"items"`
	Allowed bool          `json:"allowed"`
}

type FormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

type QualityProfile struct {
	ID                    int           `json:"id"`
	Name                  string        `json:"name"`
	UpgradeAllowed        bool          `json:"upgradeAllowed"`
	Cutoff                int           `json:"cutoff"`
	Items                 []ProfileItem `json:"items"`
	MinFormatScore        int           `json:"minFormatScore"`
	CutoffFormatScore     int           `json:"cutoffFormatScore"`
	MinUpgradeFormatScore int           `json:"minUpgradeFormatScore"`
	FormatItems           []FormatItem  `json:"formatItems"`
}

// MediaRef identifies the series or movie a release belongs to.
type MediaRef struct {
	ID               int    `json:"id"`
	Title            string `json:"title"`
	Year             int    `json:"year"`
	TvdbID           int    `json:"tvdbId,omitempty"`
	TmdbID           int    `json:"tmdbId,omitempty"`
	ImdbID           string `json:"imdbId,omitempty"`
	QualityProfileID int    `json:"qualityProfileId"`
}

// MediaItem is a single episode (Sonarr) or the movie itself (Radarr).
type MediaItem struct {
	ID      int    `json:"id"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
	Title   string `json:"title,omitempty"`
	HasFile bool   `json:"hasFile"`
	FileID  int    `json:"fileId,omitempty"`
}

type MediaFile struct {
	ID                int            `json:"id"`
	Quality           QualityModel   `json:"quality"`
	CustomFormats     []CustomFormat `json:"customFormats"`
	CustomFormatScore int            `json:"customFormatScore"`
	Size              int64          `json:"size"`
	RelativePath      string         `json:"relativePath"`
	ReleaseGroup      string         `json:"releaseGroup"`
	// Queued marks a download in the *arr's queue judged as if it were a file.
	// Its release group is unknown, and the *arrs' proper/repack rules only
	// look at real files.
	Queued bool `json:"-"`
}

// ParsedRelease is the *arr's interpretation of a release title.
type ParsedRelease struct {
	Title             string         `json:"title"`
	Quality           QualityModel   `json:"quality"`
	CustomFormats     []CustomFormat `json:"customFormats"`
	CustomFormatScore int            `json:"customFormatScore"`
	ReleaseGroup      string         `json:"releaseGroup"`
	Media             *MediaRef      `json:"media"`
	Items             []MediaItem    `json:"items"`
	// Pack is true for a Sonarr season pack (full, partial or multi-season):
	// one file per episode, so each episode can be imported, or not, on its own.
	Pack bool `json:"pack"`
}

// ---- API calls ----

// Parse asks the *arr to parse a release title, returning the matched media,
// detected quality and the custom formats/score it would assign.
//
// Note: custom formats evaluated by /parse only see the title, so formats that
// depend on size or indexer flags are not reflected (the *arr re-checks on push).
func (c *Client) Parse(ctx context.Context, title string) (*ParsedRelease, error) {
	q := url.Values{"title": {title}}
	out := &ParsedRelease{Title: title}
	switch c.Kind {
	case Sonarr:
		var r struct {
			Info *struct {
				Quality         QualityModel `json:"quality"`
				ReleaseGroup    string       `json:"releaseGroup"`
				FullSeason      bool         `json:"fullSeason"`
				IsPartialSeason bool         `json:"isPartialSeason"`
				IsMultiSeason   bool         `json:"isMultiSeason"`
			} `json:"parsedEpisodeInfo"`
			Series   *MediaRef `json:"series"`
			Episodes []struct {
				ID            int    `json:"id"`
				SeasonNumber  int    `json:"seasonNumber"`
				EpisodeNumber int    `json:"episodeNumber"`
				Title         string `json:"title"`
				HasFile       bool   `json:"hasFile"`
				EpisodeFileID int    `json:"episodeFileId"`
			} `json:"episodes"`
			CustomFormats     []CustomFormat `json:"customFormats"`
			CustomFormatScore int            `json:"customFormatScore"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v3/parse", q, nil, &r); err != nil {
			return nil, err
		}
		if r.Info != nil {
			out.Quality, out.ReleaseGroup = r.Info.Quality, r.Info.ReleaseGroup
			out.Pack = r.Info.FullSeason || r.Info.IsPartialSeason || r.Info.IsMultiSeason
		}
		out.Media, out.CustomFormats, out.CustomFormatScore = r.Series, r.CustomFormats, r.CustomFormatScore
		for _, e := range r.Episodes {
			out.Items = append(out.Items, MediaItem{
				ID: e.ID, Season: e.SeasonNumber, Episode: e.EpisodeNumber, Title: e.Title,
				HasFile: e.HasFile || e.EpisodeFileID > 0, FileID: e.EpisodeFileID,
			})
		}
	case Radarr:
		var r struct {
			Info *struct {
				Quality      QualityModel `json:"quality"`
				ReleaseGroup string       `json:"releaseGroup"`
			} `json:"parsedMovieInfo"`
			Movie *struct {
				MediaRef
				HasFile     bool `json:"hasFile"`
				MovieFileID int  `json:"movieFileId"`
			} `json:"movie"`
			CustomFormats     []CustomFormat `json:"customFormats"`
			CustomFormatScore int            `json:"customFormatScore"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v3/parse", q, nil, &r); err != nil {
			return nil, err
		}
		if r.Info != nil {
			out.Quality, out.ReleaseGroup = r.Info.Quality, r.Info.ReleaseGroup
		}
		out.CustomFormats, out.CustomFormatScore = r.CustomFormats, r.CustomFormatScore
		if r.Movie != nil {
			m := r.Movie.MediaRef
			out.Media = &m
			// Radarr's /parse omits hasFile on the movie, so movieFileId is the signal.
			out.Items = []MediaItem{{
				ID: m.ID, Title: m.Title,
				HasFile: r.Movie.HasFile || r.Movie.MovieFileID > 0, FileID: r.Movie.MovieFileID,
			}}
		}
	}
	return out, nil
}

// File returns the existing file for an item, or nil if it has none.
//
// For Radarr the movie's files are always looked up rather than trusting the
// hasFile flag from /parse, which Radarr does not reliably populate.
func (c *Client) File(ctx context.Context, item MediaItem) (*MediaFile, error) {
	switch c.Kind {
	case Sonarr:
		if !item.HasFile || item.FileID == 0 {
			return nil, nil
		}
		var f MediaFile
		if err := c.do(ctx, http.MethodGet, "/api/v3/episodefile/"+strconv.Itoa(item.FileID), nil, nil, &f); err != nil {
			return nil, err
		}
		return &f, nil
	default:
		var files []MediaFile
		q := url.Values{"movieId": {strconv.Itoa(item.ID)}}
		if err := c.do(ctx, http.MethodGet, "/api/v3/moviefile", q, nil, &files); err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, nil
		}
		return &files[0], nil
	}
}

// QueuedRelease is a download in the *arr's queue for one item.
type QueuedRelease struct {
	ItemID            int // episode (Sonarr) or movie (Radarr) ID
	Title             string
	Quality           QualityModel
	CustomFormatScore int
}

// File returns the queued release as a stand-in for the file it will become.
func (q QueuedRelease) File() *MediaFile {
	return &MediaFile{Quality: q.Quality, CustomFormatScore: q.CustomFormatScore, Queued: true}
}

// Queued returns the *arr's queued downloads for the given items. Downloads
// that failed or that the *arr ignores are left out: they will not become a file.
func (c *Client) Queued(ctx context.Context, itemIDs ...int) ([]QueuedRelease, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	q := url.Values{}
	if c.Kind == Sonarr {
		for _, id := range itemIDs {
			q.Add("episodeIds", strconv.Itoa(id))
		}
	} else {
		q.Set("movieId", strconv.Itoa(itemIDs[0]))
	}
	var recs []struct {
		EpisodeID            int          `json:"episodeId"`
		MovieID              int          `json:"movieId"`
		Title                string       `json:"title"`
		Quality              QualityModel `json:"quality"`
		CustomFormatScore    int          `json:"customFormatScore"`
		TrackedDownloadState string       `json:"trackedDownloadState"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v3/queue/details", q, nil, &recs); err != nil {
		return nil, err
	}
	var out []QueuedRelease
	for _, r := range recs {
		switch r.TrackedDownloadState {
		case "failed", "failedPending", "ignored":
			continue
		}
		id := r.MovieID
		if c.Kind == Sonarr {
			id = r.EpisodeID
		}
		out = append(out, QueuedRelease{ItemID: id, Title: r.Title, Quality: r.Quality, CustomFormatScore: r.CustomFormatScore})
	}
	return out, nil
}

// QualityProfile fetches (and briefly caches) a quality profile.
func (c *Client) QualityProfile(ctx context.Context, id int) (*QualityProfile, error) {
	c.mu.Lock()
	if cp, ok := c.profiles[id]; ok && time.Since(cp.at) < 5*time.Minute {
		c.mu.Unlock()
		return cp.p, nil
	}
	c.mu.Unlock()
	var p QualityProfile
	if err := c.do(ctx, http.MethodGet, "/api/v3/qualityprofile/"+strconv.Itoa(id), nil, nil, &p); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.profiles[id] = cachedProfile{p: &p, at: time.Now()}
	c.mu.Unlock()
	return &p, nil
}

// PropersAndRepacks fetches (and briefly caches) the *arr's "Propers and
// Repacks" media management setting: one of the Propers* constants.
func (c *Client) PropersAndRepacks(ctx context.Context) (string, error) {
	c.mu.Lock()
	if cp := c.propers; cp.v != "" && time.Since(cp.at) < 5*time.Minute {
		c.mu.Unlock()
		return cp.v, nil
	}
	c.mu.Unlock()
	var m struct {
		DownloadPropersAndRepacks string `json:"downloadPropersAndRepacks"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v3/config/mediamanagement", nil, nil, &m); err != nil {
		return "", err
	}
	v := m.DownloadPropersAndRepacks
	if v == "" {
		v = PropersPreferAndUpgrade // the *arr default
	}
	c.mu.Lock()
	c.propers = cachedPropers{v: v, at: time.Now()}
	c.mu.Unlock()
	return v, nil
}

type PushRelease struct {
	Title            string    `json:"title"`
	DownloadURL      string    `json:"downloadUrl,omitempty"`
	MagnetURL        string    `json:"magnetUrl,omitempty"`
	Protocol         string    `json:"protocol"`
	Indexer          string    `json:"indexer,omitempty"`
	PublishDate      time.Time `json:"publishDate"`
	Size             int64     `json:"size,omitempty"`
	DownloadClientID int       `json:"downloadClientId,omitempty"`
}

type PushResult struct {
	Approved   bool
	Rejections []string
}

// Push hands a release to the *arr's /release/push endpoint. The *arr runs its
// own decision engine again and grabs the release if it approves.
func (c *Client) Push(ctx context.Context, r PushRelease) (*PushResult, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, "/api/v3/release/push", nil, r, &raw); err != nil {
		return nil, err
	}
	type item struct {
		Approved   bool              `json:"approved"`
		Rejections []json.RawMessage `json:"rejections"`
	}
	var items []item
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
	} else {
		var one item
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		items = []item{one}
	}
	res := &PushResult{}
	for _, it := range items {
		res.Approved = res.Approved || it.Approved
		for _, rj := range it.Rejections {
			var s string
			if json.Unmarshal(rj, &s) != nil {
				var o struct {
					Reason string `json:"reason"`
				}
				_ = json.Unmarshal(rj, &o)
				s = o.Reason
			}
			res.Rejections = append(res.Rejections, s)
		}
	}
	return res, nil
}

// ItemExists reports whether an episode (Sonarr) or movie (Radarr) is still in
// the library. Deleting a series also deletes its episodes, so an episode ID
// stops existing when its show is removed. Only a 404 counts as missing; any
// other failure is returned as an error.
func (c *Client) ItemExists(ctx context.Context, id int) (bool, error) {
	path := "/api/v3/movie/"
	if c.Kind == Sonarr {
		path = "/api/v3/episode/"
	}
	err := c.do(ctx, http.MethodGet, path+strconv.Itoa(id), nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Ping checks connectivity.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/v3/system/status", nil, nil, nil)
}

// SystemStatus is the part of /api/v3/system/status improvearr reports.
type SystemStatus struct {
	AppName string `json:"appName"`
	Version string `json:"version"`
}

// Status returns the *arr's name and version.
func (c *Client) Status(ctx context.Context) (*SystemStatus, error) {
	var s SystemStatus
	if err := c.do(ctx, http.MethodGet, "/api/v3/system/status", nil, nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// QualityProfiles lists the *arr's quality profiles (uncached).
func (c *Client) QualityProfiles(ctx context.Context) ([]QualityProfile, error) {
	var ps []QualityProfile
	if err := c.do(ctx, http.MethodGet, "/api/v3/qualityprofile", nil, nil, &ps); err != nil {
		return nil, err
	}
	return ps, nil
}
