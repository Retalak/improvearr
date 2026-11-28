// Package download talks to download clients directly. improvearr sends
// upgrades to a dedicated category that Sonarr/Radarr do not watch, so the
// *arrs never see them until improvearr triggers a manual import.
package download

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/config"
)

type State string

const (
	StateDownloading State = "downloading" // queued, downloading or post-processing
	StateCompleted   State = "completed"
	StateFailed      State = "failed"
)

// Item is a download's current state as reported by the client.
type Item struct {
	ID       string
	Name     string
	State    State
	Progress float64 // 0..1
	// ContentPath is the finished file or folder, as the download client sees it.
	ContentPath string
	Message     string
}

// Release is what improvearr asks a client to download.
type Release struct {
	Title       string
	DownloadURL string
	MagnetURL   string
}

// ErrAlreadyInClient means the download client already has the release outside
// improvearr's category: someone else's download, usually the *arr's own grab.
// improvearr must not take it over, or it would import and remove what the
// *arr is still tracking.
var ErrAlreadyInClient = errors.New("already in the download client")

type Client interface {
	Name() string
	Protocol() string // "torrent" or "usenet"
	// Add starts a download in improvearr's category and returns the client's ID for it.
	Add(ctx context.Context, r Release) (string, error)
	// Status returns the download, or nil if the client no longer has it.
	Status(ctx context.Context, id string) (*Item, error)
	// Remove deletes the download, optionally with its data.
	Remove(ctx context.Context, id string, deleteData bool) error
	Ping(ctx context.Context) error
	// MapPath translates a client path into the path the given *arr instance sees.
	MapPath(p, instance string) string
}

// New builds a client from config.
func New(c config.DownloadClient) (Client, error) {
	base := baseClient{name: c.Name, mappings: c.PathMappings}
	switch strings.ToLower(c.Type) {
	case "qbittorrent":
		return newQBittorrent(base, c), nil
	case "sabnzbd":
		return newSABnzbd(base, c), nil
	default:
		return nil, fmt.Errorf("download client %s: unsupported type %q (supported: qbittorrent, sabnzbd)", c.Name, c.Type)
	}
}

type baseClient struct {
	name     string
	mappings []config.PathMapping
}

func (b baseClient) Name() string { return b.name }

// MapPath applies the longest matching path mapping. Mappings with an instance
// set only apply to that instance.
func (b baseClient) MapPath(p, instance string) string {
	best, bestLen := "", -1
	for _, m := range b.mappings {
		if m.Instance != "" && m.Instance != instance {
			continue
		}
		from := strings.TrimRight(m.From, "/\\")
		if (p == from || strings.HasPrefix(p, from+"/") || strings.HasPrefix(p, from+`\`)) && len(from) > bestLen {
			best, bestLen = strings.TrimRight(m.To, "/\\")+p[len(from):], len(from)
		}
	}
	if bestLen < 0 {
		return p
	}
	if !strings.Contains(best, `\`) {
		best = path.Clean(best)
	}
	return best
}

const httpTimeout = 60 * time.Second
