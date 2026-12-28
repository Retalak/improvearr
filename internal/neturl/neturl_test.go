package neturl

import (
	"context"
	"errors"
	"net/url"
	"testing"
)

func TestShortError(t *testing.T) {
	for in, want := range map[string]string{
		"http://host:8080/a/b?c=d": `Get "http://host:8080": context deadline exceeded`,
		"https://u:p@host/a#b":     `Get "https://host": context deadline exceeded`,
		"http://host/a\x01?c=d":    `Get "(url)": context deadline exceeded`,
		"/only/a/path?c=d":         `Get "(url)": context deadline exceeded`,
	} {
		err := ShortError(&url.Error{Op: "Get", URL: in, Err: context.DeadlineExceeded})
		if err.Error() != want || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%q: got %q, want %q", in, err, want)
		}
	}
	err := ShortError(&url.Error{Op: "Get", URL: "http://host/", Err: errors.New(`failed to parse Location header "http://x/%zz?c=d": bad`)})
	if want := `Get "http://host": invalid redirect`; err.Error() != want {
		t.Errorf("got %q, want %q", err, want)
	}
	other := errors.New("other")
	if ShortError(other) != other || ShortError(nil) != nil {
		t.Error("other errors changed")
	}
}
