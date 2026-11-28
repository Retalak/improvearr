package arr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ImportRejection is one reason the *arr would not import a file.
type ImportRejection struct {
	Reason string          `json:"reason"`
	Type   json.RawMessage `json:"type"` // "permanent"/"temporary" (or 0/1 on older versions)
}

// Temporary reports whether the rejection may clear on its own (e.g. still unpacking).
func (r ImportRejection) Temporary() bool {
	t := strings.Trim(strings.ToLower(string(r.Type)), `"`)
	return t == "temporary" || t == "1"
}

// ImportItem is one file from a manual-import preview. Quality, languages and
// release type are kept raw so they can be passed back to the *arr unchanged.
type ImportItem struct {
	Path       string `json:"path"`
	FolderName string `json:"folderName"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Series     *struct {
		ID int `json:"id"`
	} `json:"series,omitempty"`
	Movie *struct {
		ID int `json:"id"`
	} `json:"movie,omitempty"`
	Episodes []struct {
		ID int `json:"id"`
	} `json:"episodes,omitempty"`
	Quality           json.RawMessage   `json:"quality"`
	Languages         json.RawMessage   `json:"languages"`
	ReleaseGroup      string            `json:"releaseGroup"`
	IndexerFlags      int               `json:"indexerFlags"`
	ReleaseType       json.RawMessage   `json:"releaseType,omitempty"`
	CustomFormatScore int               `json:"customFormatScore"`
	Rejections        []ImportRejection `json:"rejections"`
}

// MediaID is the series (Sonarr) or movie (Radarr) the file was matched to, or 0.
func (it ImportItem) MediaID() int {
	switch {
	case it.Series != nil:
		return it.Series.ID
	case it.Movie != nil:
		return it.Movie.ID
	}
	return 0
}

// ItemIDs are the episode IDs (Sonarr) or the movie ID (Radarr) the file covers.
func (it ImportItem) ItemIDs() []int {
	if it.Movie != nil {
		return []int{it.Movie.ID}
	}
	ids := make([]int, 0, len(it.Episodes))
	for _, e := range it.Episodes {
		ids = append(ids, e.ID)
	}
	return ids
}

func (it ImportItem) QualityModel() QualityModel {
	var q QualityModel
	_ = json.Unmarshal(it.Quality, &q)
	return q
}

// ManualImportPreview asks the *arr what it would import from a folder or file,
// including detected quality, custom format score and any rejections.
//
// Only the folder is passed: with seriesId/movieId but no downloadId the *arr
// would list the media's existing files instead.
func (c *Client) ManualImportPreview(ctx context.Context, folder string) ([]ImportItem, error) {
	var items []ImportItem
	q := url.Values{"folder": {folder}, "filterExistingFiles": {"true"}}
	err := c.do(ctx, http.MethodGet, "/api/v3/manualimport", q, nil, &items)
	return items, err
}

// ImportFile is one file in a ManualImport command.
type ImportFile struct {
	Path         string          `json:"path"`
	FolderName   string          `json:"folderName"`
	SeriesID     int             `json:"seriesId,omitempty"`
	EpisodeIDs   []int           `json:"episodeIds,omitempty"`
	MovieID      int             `json:"movieId,omitempty"`
	Quality      json.RawMessage `json:"quality"`
	Languages    json.RawMessage `json:"languages"`
	ReleaseGroup string          `json:"releaseGroup"`
	IndexerFlags int             `json:"indexerFlags"`
	ReleaseType  json.RawMessage `json:"releaseType,omitempty"`
}

// FileFromPreview builds a command entry from a preview item, using the release
// title as the folder name so the *arr records the right scene name.
func (c *Client) FileFromPreview(it ImportItem, releaseTitle string) ImportFile {
	f := ImportFile{
		Path: it.Path, FolderName: releaseTitle, Quality: it.Quality, Languages: it.Languages,
		ReleaseGroup: it.ReleaseGroup, IndexerFlags: it.IndexerFlags, ReleaseType: it.ReleaseType,
	}
	if len(f.Languages) == 0 {
		f.Languages = json.RawMessage("[]")
	}
	if c.Kind == Sonarr {
		f.SeriesID, f.EpisodeIDs = it.MediaID(), it.ItemIDs()
	} else {
		f.MovieID = it.MediaID()
	}
	return f
}

// ManualImport starts a ManualImport command and returns its command ID.
// The *arr imports these files without re-checking them, so callers must
// validate them first (see ManualImportPreview).
func (c *Client) ManualImport(ctx context.Context, files []ImportFile, importMode string) (int, error) {
	body := map[string]any{"name": "ManualImport", "files": files, "importMode": importMode}
	var out struct {
		ID int `json:"id"`
	}
	err := c.do(ctx, http.MethodPost, "/api/v3/command", nil, body, &out)
	return out.ID, err
}

// CommandStatus returns a command's status ("queued", "started", "completed",
// "failed", "aborted", "cancelled", "orphaned") and message.
func (c *Client) CommandStatus(ctx context.Context, id int) (status, message string, err error) {
	var out struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	err = c.do(ctx, http.MethodGet, "/api/v3/command/"+strconv.Itoa(id), nil, nil, &out)
	return strings.ToLower(out.Status), out.Message, err
}

// CurrentFiles returns the current file ID (0 = no file) for each episode/movie ID.
// Duplicate IDs are fine: they are asked for once.
func (c *Client) CurrentFiles(ctx context.Context, itemIDs []int) (map[int]int, error) {
	out := map[int]int{}
	// Sonarr's /episode?episodeIds= fails with "Expected query to return N rows
	// but returned M" when an ID repeats, which happens when several files in a
	// download match the same episode.
	seen := map[int]bool{}
	unique := itemIDs[:0:0]
	for _, id := range itemIDs {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	itemIDs = unique
	if len(itemIDs) == 0 {
		return out, nil
	}
	if c.Kind == Sonarr {
		q := url.Values{}
		for _, id := range itemIDs {
			q.Add("episodeIds", strconv.Itoa(id))
		}
		var eps []struct {
			ID            int  `json:"id"`
			HasFile       bool `json:"hasFile"`
			EpisodeFileID int  `json:"episodeFileId"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v3/episode", q, nil, &eps); err != nil {
			return nil, err
		}
		for _, e := range eps {
			if e.HasFile || e.EpisodeFileID > 0 {
				out[e.ID] = e.EpisodeFileID
			} else {
				out[e.ID] = 0
			}
		}
		return out, nil
	}
	for _, id := range itemIDs {
		var m struct {
			HasFile   bool `json:"hasFile"`
			MovieFile *struct {
				ID int `json:"id"`
			} `json:"movieFile"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v3/movie/"+strconv.Itoa(id), nil, nil, &m); err != nil {
			return nil, err
		}
		out[id] = 0
		if m.MovieFile != nil {
			out[id] = m.MovieFile.ID
		}
	}
	return out, nil
}

// FileByID fetches an episode file (Sonarr) or movie file (Radarr) by ID.
func (c *Client) FileByID(ctx context.Context, fileID int) (*MediaFile, error) {
	path := "/api/v3/episodefile/"
	if c.Kind == Radarr {
		path = "/api/v3/moviefile/"
	}
	var f MediaFile
	if err := c.do(ctx, http.MethodGet, path+strconv.Itoa(fileID), nil, nil, &f); err != nil {
		return nil, err
	}
	return &f, nil
}
