package search

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzCanonicalURLProperties(f *testing.F) {
	f.Add("http://WWW.Example.COM:80/docs/intro/?utm_source=google&id=42#top")
	f.Add("https://example.com:443/a/b/?fbclid=xyz&q=go&utm_medium=cpc")
	f.Add("https://example.com/")
	f.Add("https://example.com/?bad=%zz&a=1")
	f.Add("not a url")

	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 2048 {
			return
		}
		got := canonicalURL(raw)

		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return
		}
		// Rules 5 and 9 intentionally strip at most one leading "www." and one
		// trailing "/", so inputs without stacked "www.www." or "//" are idempotent.
		if !strings.HasPrefix(strings.ToLower(u.Host), "www.www.") && !strings.HasSuffix(u.Path, "//") {
			if twice := canonicalURL(got); twice != got {
				t.Fatalf("canonicalURL not idempotent: %q -> %q -> %q", raw, got, twice)
			}
		}

		// For well-formed http/https URLs with parseable queries, adding pure
		// tracking params or a fragment must yield the exact same key.
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return
		}
		if _, qerr := url.ParseQuery(u.RawQuery); qerr != nil {
			return
		}
		q := u.Query()
		q.Set("utm_source", "fuzz")
		q.Set("fbclid", "12345")
		u2 := *u
		u2.RawQuery = q.Encode()
		u2.Fragment = "section-1"
		if withTracking := canonicalURL(u2.String()); withTracking != got {
			t.Fatalf("tracking/fragment changed canonical key: base=%q (%q) vs tracked=%q (%q)", raw, got, u2.String(), withTracking)
		}
	})
}
