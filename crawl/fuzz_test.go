package crawl

import (
	"encoding/xml"
	"net/url"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func FuzzSitemapAndLinks(f *testing.F) {
	f.Add(`<?xml version="1.0"?><urlset><url><loc>https://example.com/a</loc></url></urlset>`, `<html><body><a href="/docs/intro#top">Intro</a><a href="javascript:void(0)">JS</a></body></html>`, "https://example.com/docs/index.html")
	f.Add(`<?xml version="1.0"?><sitemapindex><sitemap><loc>https://example.com/s1.xml</loc></sitemap></sitemapindex>`, `<a href="mailto:a@b.com">m</a><a href="../other?x=1#frag">o</a>`, "https://example.com/a/b/")
	f.Add(`<broken xml`, `<<<not html`, "not a url")

	f.Fuzz(func(t *testing.T, xmlBody, rawHTML, pageURL string) {
		if len(xmlBody) > 32*1024 || len(rawHTML) > 32*1024 || len(pageURL) > 2048 {
			return
		}
		var idx sitemapIndex
		_ = xml.Unmarshal([]byte(xmlBody), &idx)
		var us urlSet
		_ = xml.Unmarshal([]byte(xmlBody), &us)

		norm := normalizeURL(pageURL)
		if norm != "" {
			if twice := normalizeURL(norm); twice != norm {
				t.Fatalf("normalizeURL not idempotent: %q -> %q -> %q", pageURL, norm, twice)
			}
		}

		doc, err := goquery.NewDocumentFromReader(strings.NewReader(rawHTML))
		if err != nil {
			return
		}
		links := extractLinks(pageURL, doc, rawHTML)
		for _, l := range links {
			u, err := url.Parse(l)
			if err != nil {
				continue
			}
			if u.Scheme == "javascript" || u.Scheme == "mailto" {
				t.Fatalf("extractLinks returned disallowed scheme %q in %q", u.Scheme, l)
			}
		}
	})
}
