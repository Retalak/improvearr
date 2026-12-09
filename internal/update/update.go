// Package update works out how improvearr was installed (Docker edge, Docker
// release, release binary or a source build) and checks GitHub, now and then,
// for something newer on the same channel: a newer commit on main for :edge,
// a newer release for a release, and a newer release or pre-release for a
// pre-release. Source builds are not checked.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repo is the GitHub repository releases and edge builds come from.
const Repo = "Retalak/improvearr"

// Channels a build can be on.
const (
	Stable     = "stable"     // a release, e.g. 0.3.0 (Docker :latest or a release binary)
	Prerelease = "prerelease" // e.g. 0.4.0-rc.1
	Edge       = "edge"       // Docker :edge, built from main: edge-<commit>
	Dev        = "dev"        // built from source: dev, a commit or git describe output
)

// Ways improvearr can be installed, set at build time (-X main.distribution=…).
const (
	Docker = "docker"
	Binary = "binary"
	Source = "source"
)

// Info is the running build and the result of the last check.
type Info struct {
	Version string `json:"version"`
	Channel string `json:"channel"`
	Install string `json:"install"`
	// Commit is the short commit an edge build was made from.
	Commit string `json:"commit,omitempty"`
	// Enabled is false when update checks are turned off or the build can't be
	// checked (a source build).
	Enabled bool      `json:"enabled"`
	Checked time.Time `json:"checked,omitzero"`
	// Available is true when something newer is out on this build's channel.
	Available bool `json:"available"`
	// Latest is the newest version (releases) or commit (edge) on the channel.
	Latest string `json:"latest,omitempty"`
	// Behind is how many commits main is ahead of an edge build.
	Behind int `json:"behind,omitempty"`
	// URL is the release page, or for edge the comparison with main.
	URL string `json:"url,omitempty"`
	// Upgrade is how to get the update, for this kind of install.
	Upgrade string `json:"upgrade,omitempty"`
	Error   string `json:"error,omitempty"`
}

var (
	edgeRE   = regexp.MustCompile(`^edge-([0-9a-f]{7,40})$`)
	semverRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	// git describe output past a tag: 0.3.0-4-gabc1234, maybe -dirty.
	describeRE = regexp.MustCompile(`-\d+-g[0-9a-f]{7,40}(-dirty)?$`)
)

// Describe works out a build's channel and install type from its version and
// the distribution it was built for ("docker", "binary" or "" for a source build).
func Describe(version, distribution string) Info {
	in := Info{Version: version, Install: distribution}
	if in.Install == "" {
		in.Install = Source
	}
	switch {
	case edgeRE.MatchString(version):
		in.Channel, in.Commit = Edge, edgeRE.FindStringSubmatch(version)[1]
	case strings.HasSuffix(version, "-dirty"), describeRE.MatchString(version), strings.HasSuffix(version, "-next"):
		in.Channel = Dev
	case semverRE.MatchString(version):
		if strings.Contains(strings.TrimPrefix(version, "v"), "-") {
			in.Channel = Prerelease
		} else {
			in.Channel = Stable
		}
	default:
		in.Channel = Dev
	}
	// A source build that happens to sit on a tag is still checked like a release.
	in.Enabled = in.Channel != Dev
	return in
}

// Checker checks for updates in the background and keeps the last result.
type Checker struct {
	// Interval between checks (default 6 hours).
	Interval time.Duration
	// API is the GitHub API base URL (default https://api.github.com).
	API    string
	Client *http.Client
	Log    *slog.Logger

	mu   sync.RWMutex
	info Info
}

// NewChecker returns a checker for the running build. enabled false turns
// checking off (the build is still described).
func NewChecker(version, distribution string, enabled bool, log *slog.Logger) *Checker {
	in := Describe(version, distribution)
	in.Enabled = in.Enabled && enabled
	return &Checker{Interval: 6 * time.Hour, API: "https://api.github.com", Log: log,
		Client: &http.Client{Timeout: 20 * time.Second}, info: in}
}

// Info returns the build and the last check's result.
func (c *Checker) Info() Info {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.info
}

// Run checks now and then every Interval, until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	if !c.Info().Enabled {
		return
	}
	t := time.NewTicker(c.Interval)
	defer t.Stop()
	for {
		c.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check checks GitHub once and stores the result. A failed check keeps the
// last good result and records the error.
func (c *Checker) Check(ctx context.Context) {
	in := c.Info()
	if !in.Enabled {
		return
	}
	next, err := c.check(ctx, in)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.info.Error = err.Error()
		if c.Log != nil {
			c.Log.Debug("update check failed", "err", err)
		}
		return
	}
	next.Checked, next.Error = time.Now(), ""
	if next.Available && !c.info.Available && c.Log != nil {
		c.Log.Info("an improvearr update is available", "running", in.Version, "latest", next.Latest, "url", next.URL)
	}
	c.info = next
}

func (c *Checker) check(ctx context.Context, in Info) (Info, error) {
	in.Available, in.Latest, in.Behind, in.URL, in.Upgrade = false, "", 0, "", ""
	if in.Channel == Edge {
		var cmp struct {
			Status  string `json:"status"`
			AheadBy int    `json:"ahead_by"`
			HTMLURL string `json:"html_url"`
		}
		// per_page=1: only the counts are needed, not the commit list.
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/compare/%s...main?per_page=1", Repo, in.Commit), &cmp); err != nil {
			return in, err
		}
		var head struct {
			SHA string `json:"sha"`
		}
		if cmp.AheadBy > 0 {
			if err := c.get(ctx, fmt.Sprintf("/repos/%s/commits/main", Repo), &head); err != nil {
				return in, err
			}
			in.Latest = "edge-" + short(head.SHA)
		} else {
			in.Latest = in.Version
		}
		in.Available, in.Behind, in.URL = cmp.AheadBy > 0, cmp.AheadBy, cmp.HTMLURL
		in.Upgrade = "docker compose pull && docker compose up -d"
		return in, nil
	}

	type release struct {
		Tag        string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	var best *release
	if in.Channel == Stable {
		var r release
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/releases/latest", Repo), &r); err != nil {
			return in, err
		}
		best = &r
	} else {
		// A pre-release build is told about newer pre-releases and releases.
		var rs []release
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/releases?per_page=30", Repo), &rs); err != nil {
			return in, err
		}
		for i := range rs {
			if rs[i].Draft || !semverRE.MatchString(rs[i].Tag) {
				continue
			}
			if best == nil || Compare(rs[i].Tag, best.Tag) > 0 {
				best = &rs[i]
			}
		}
		if best == nil {
			return in, errors.New("no releases found")
		}
	}
	in.Latest, in.URL = strings.TrimPrefix(best.Tag, "v"), best.HTMLURL
	in.Available = Compare(best.Tag, in.Version) > 0
	switch in.Install {
	case Docker:
		in.Upgrade = "docker compose pull && docker compose up -d (with a pinned tag, change it to " + in.Latest + " first)"
	case Binary:
		in.Upgrade = "download the new release, stop improvearr, replace the binary and start it again"
	default:
		in.Upgrade = "check out v" + in.Latest + " and rebuild"
	}
	return in, nil
}

func (c *Checker) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.API, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "improvearr/"+c.Info().Version)
	res, err := c.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		return fmt.Errorf("GitHub answered %s for %s", res.Status, path)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// Compare compares two semantic versions (a leading v is ignored): -1 when a
// is older than b, 1 when newer, 0 when equal. A version that doesn't parse
// is older than one that does.
func Compare(a, b string) int {
	ma, mb := semverRE.FindStringSubmatch(a), semverRE.FindStringSubmatch(b)
	switch {
	case ma == nil && mb == nil:
		return 0
	case ma == nil:
		return -1
	case mb == nil:
		return 1
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return cmpInt(x, y)
		}
	}
	// A pre-release is older than its release; pre-releases compare field by field.
	pa, pb := ma[4], mb[4]
	switch {
	case pa == pb:
		return 0
	case pa == "":
		return 1
	case pb == "":
		return -1
	}
	fa, fb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < len(fa) && i < len(fb); i++ {
		na, ea := strconv.Atoi(fa[i])
		nb, eb := strconv.Atoi(fb[i])
		switch {
		case ea == nil && eb == nil:
			if na != nb {
				return cmpInt(na, nb)
			}
		case ea == nil:
			return -1 // numeric fields sort before alphanumeric ones
		case eb == nil:
			return 1
		default:
			if c := strings.Compare(fa[i], fb[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(fa), len(fb))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
