package download

import (
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Retalak/improvearr/internal/neturl"
)

// fetchTorrent downloads a .torrent file. Indexers (and Prowlarr) sometimes
// answer with a redirect to a magnet link instead, which is returned as magnet.
//
// hc's cookie jar is not used: the URL comes from an indexer or a release
// source, and must not be able to make an authenticated request to the
// download client (directly or by redirecting there) with the client's
// session cookie.
func fetchTorrent(ctx context.Context, hc *http.Client, u string) (data []byte, magnet string, err error) {
	c := *hc
	c.Jar = nil
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme == "magnet" {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", neturl.ShortError(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		// Go reports an unsupported-scheme error for magnet redirects on some paths.
		var ue *url.Error
		if errors.As(err, &ue) && strings.HasPrefix(ue.URL, "magnet:") {
			return nil, ue.URL, nil
		}
		return nil, "", neturl.ShortError(err)
	}
	defer resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && strings.HasPrefix(loc, "magnet:") {
		return nil, loc, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("fetching torrent: %s", resp.Status)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 || data[0] != 'd' {
		return nil, "", errors.New("fetching torrent: response is not a torrent file")
	}
	return data, "", nil
}

// InfoHash returns the lowercase hex v1 info-hash of a .torrent file.
func InfoHash(torrent []byte) (string, error) {
	if len(torrent) == 0 || torrent[0] != 'd' {
		return "", errors.New("torrent: not a dictionary")
	}
	i := 1
	for i < len(torrent) && torrent[i] != 'e' {
		key, next, err := bString(torrent, i)
		if err != nil {
			return "", err
		}
		end, err := bSkip(torrent, next, maxDepth)
		if err != nil {
			return "", err
		}
		if key == "info" {
			sum := sha1.Sum(torrent[next:end])
			return hex.EncodeToString(sum[:]), nil
		}
		i = end
	}
	return "", errors.New("torrent: no info dictionary")
}

func bString(b []byte, i int) (string, int, error) {
	j := i
	for j < len(b) && b[j] >= '0' && b[j] <= '9' {
		j++
	}
	if j == i || j >= len(b) || b[j] != ':' {
		return "", 0, fmt.Errorf("torrent: bad string at %d", i)
	}
	n := 0
	for _, c := range b[i:j] {
		n = n*10 + int(c-'0')
		if n > len(b) {
			return "", 0, errors.New("torrent: string too long")
		}
	}
	start := j + 1
	if start+n > len(b) {
		return "", 0, errors.New("torrent: truncated string")
	}
	return string(b[start : start+n]), start + n, nil
}

// maxDepth is how many levels of lists and dictionaries a torrent may have.
const maxDepth = 100

// bSkip returns the index just past the bencoded value starting at i, which
// may have up to depth levels.
func bSkip(b []byte, i, depth int) (int, error) {
	if i >= len(b) {
		return 0, errors.New("torrent: truncated")
	}
	switch c := b[i]; {
	case c == 'i':
		j := i + 1
		for j < len(b) && b[j] != 'e' {
			j++
		}
		if j >= len(b) {
			return 0, errors.New("torrent: truncated integer")
		}
		return j + 1, nil
	case c == 'l' || c == 'd':
		if depth <= 0 {
			return 0, fmt.Errorf("torrent: more than %d levels", maxDepth)
		}
		j := i + 1
		for j < len(b) && b[j] != 'e' {
			var err error
			if j, err = bSkip(b, j, depth-1); err != nil {
				return 0, err
			}
		}
		if j >= len(b) {
			return 0, errors.New("torrent: truncated container")
		}
		return j + 1, nil
	case c >= '0' && c <= '9':
		_, end, err := bString(b, i)
		return end, err
	default:
		return 0, fmt.Errorf("torrent: unexpected byte %q at %d", c, i)
	}
}

// MagnetHash extracts the lowercase hex info-hash from a magnet link.
func MagnetHash(magnet string) (string, error) {
	u, err := url.Parse(magnet)
	if err != nil {
		return "", err
	}
	for _, xt := range u.Query()["xt"] {
		h, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:")
		if !ok {
			continue
		}
		switch len(h) {
		case 40:
			if _, err := hex.DecodeString(h); err == nil {
				return h, nil
			}
		case 32:
			raw, err := base32.StdEncoding.DecodeString(strings.ToUpper(h))
			if err == nil {
				return hex.EncodeToString(raw), nil
			}
		}
	}
	return "", errors.New("magnet link has no btih info-hash")
}
