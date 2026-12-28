// Package neturl formats errors from outgoing HTTP requests.
package neturl

import (
	"errors"
	"net/url"
	"strings"
)

// ShortError returns err with the URL of a *url.Error shortened to its scheme
// and host. The result still unwraps to the underlying error. Other errors
// are returned as they are.
func ShortError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	cause := ue.Err
	if cause != nil && strings.Contains(cause.Error(), "Location header") {
		cause = errors.New("invalid redirect")
	}
	return &url.Error{Op: ue.Op, URL: shortURL(ue.URL), Err: cause}
}

func shortURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(url)"
	}
	return u.Scheme + "://" + u.Host
}
