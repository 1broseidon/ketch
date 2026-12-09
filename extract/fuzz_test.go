package extract

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzExtractHTML(f *testing.F) {
	f.Add("https://example.com/docs/intro", "<html><head><title>Intro</title></head><body><main><h1 id=\"top\">Intro</h1><p>Hello world.</p></main></body></html>", "text/html; charset=utf-8")
	f.Add("https://example.com/", "<html><body><div id=\"root\"></div><script>window.__NEXT_DATA__={}</script></body></html>", "text/html")
	f.Add("not-a-url", "<<<broken><script>alert(1)</script><p>hi", "text/html; charset=iso-8859-1")
	f.Add("", "", "")

	sem := NewWithMode(ModeClean)
	rd := NewWithMode(ModeComplete)

	f.Fuzz(func(t *testing.T, pageURL, rawHTML, contentType string) {
		if len(rawHTML) > 64*1024 {
			return
		}
		decoded := DecodeHTMLBytes([]byte(rawHTML), contentType)
		_ = DetectJSShell(decoded)
		_ = Anchors(decoded)
		_ = Title(decoded)

		for _, ex := range []*Extractor{sem, rd} {
			res, err := ex.Extract(pageURL, decoded)
			if err != nil || res == nil {
				continue
			}
			got := PostProcess(res.Markdown, true, 120)
			if utf8.ValidString(res.Markdown) && !utf8.ValidString(got) {
				t.Fatalf("PostProcess produced invalid UTF-8")
			}
			trimmed := strings.TrimSuffix(got, "\n\n[truncated]")
			if utf8.RuneCountInString(trimmed) > 120 {
				t.Fatalf("PostProcess exceeded rune cap: %d > 120", utf8.RuneCountInString(trimmed))
			}
		}
	})
}

func FuzzExtractSelector(f *testing.F) {
	f.Add("https://example.com/p", "<article><h2>One</h2><p>Body</p></article>", "article p")
	f.Add("https://example.com/p", "<div>text</div>", "div > :not(.missing)")
	f.Add("https://example.com/p", "<p>x</p>", "[[[bad selector")
	f.Add("", "", "")

	f.Fuzz(func(t *testing.T, pageURL, rawHTML, selector string) {
		if len(rawHTML) > 32*1024 || len(selector) > 512 {
			return
		}
		_, _ = ExtractSelectorWithURL(pageURL, rawHTML, selector)
	})
}
