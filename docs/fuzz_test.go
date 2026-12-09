package docs

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/1broseidon/ketch/internal/failure"
)

func FuzzParseLibSpec(f *testing.F) {
	f.Add("react")
	f.Add("npm:@tanstack/react-query@5")
	f.Add("pypi:fastapi@0.115")
	f.Add("go:github.com/spf13/cobra@v1.8.0")
	f.Add("gh:pallets/click")
	f.Add("https://docs.python.org/3/library/asyncio.html")
	f.Add("https://user:pass@docs.example.com/")
	f.Add("bad:prefix@")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 2048 {
			return
		}
		spec, err := parseLibSpec(raw)
		if err == nil && spec.url == "" && spec.name == "" {
			t.Fatalf("valid parseLibSpec(%q) returned empty url and name: %+v", raw, spec)
		}
		_ = splitLibraryQuery(raw)
	})
}

func FuzzSphinxAndLLMS(f *testing.F) {
	f.Add([]byte(`Search.setIndex({"docnames":["index","guide/intro"],"titles":["Home","Intro"],"filenames":["index.rst","guide/intro.rst"]})`))
	f.Add([]byte("# Sphinx inventory version 2\n# Project: Django\n# Version: 5.1\n# The remainder of this file is compressed using zlib.\n"))
	f.Add([]byte("# Example\n\n## Docs\n- [Intro](https://docs.example.com/intro): Getting started\n- [API](/api): Reference\n"))
	f.Add([]byte(`<?xml version="1.0"?><urlset><url><loc>https://docs.example.com/a</loc></url></urlset>`))
	f.Add([]byte("User-agent: *\nSitemap: https://docs.example.com/sitemap.xml\n"))
	f.Add([]byte{})

	base, _ := url.Parse("https://docs.example.com/llms.txt")
	root, _ := parseWebRoot("https://docs.example.com/")

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64*1024 {
			return
		}
		_, _ = parseSearchIndex(data)
		_, _, _ = parseObjectsInvHeader(data)
		_ = parseDocOptions(data)
		_ = parseLLMSTxt(string(data), base, root)
		_ = splitFullText(string(data))
		_, locs := parseSitemap(data, 25)
		if len(locs) > 25 {
			t.Fatalf("parseSitemap exceeded limit: %d > 25", len(locs))
		}
		_ = robotsSitemaps(data, root)
	})
}

func FuzzSplitSectionsAndVersions(f *testing.F) {
	f.Add("# Title\n\n## Usage {#usage}\n\n```go\n# not a heading\n```\n\n### Details\nBody text.\n", "v2.1.0", "2.1")
	f.Add("---\ntitle: Guide\n---\n## [Link](https://example.com) `code`\nBody", "5.1-rc1", "5")
	f.Add("", "latest", "stable")

	f.Fuzz(func(t *testing.T, md, a, b string) {
		if len(md) > 32*1024 || len(a) > 128 || len(b) > 128 {
			return
		}
		_ = splitSections(webPage{URL: "https://docs.example.com/guide", Title: "Guide", Markdown: md, markdown: true}, 0)

		va, oka := parseVerNum(a)
		vb, okb := parseVerNum(b)
		if oka && compareVer(va, va) != 0 {
			t.Fatalf("compareVer not reflexive for %q (%+v)", a, va)
		}
		if oka && okb {
			ab := compareVer(va, vb)
			ba := compareVer(vb, va)
			if ab != -ba {
				t.Fatalf("compareVer not antisymmetric for %q vs %q: %d vs %d", a, b, ab, ba)
			}
		}
		if u, err := url.Parse("https://docs.example.com/" + a + "/guide"); err == nil {
			_ = versionHolds(b, u)
		}
	})
}

func TestOutcomeInvariants(t *testing.T) {
	cases := []struct {
		name       string
		outcome    Outcome
		wantStatus Status
		wantErr    bool
		wantKind   failure.Kind
	}{
		{
			name:       "found answer",
			outcome:    Answer("web", []Result{{Title: "Intro", Snippet: "body"}}, nil),
			wantStatus: Found,
		},
		{
			name:       "empty answer becomes refused no_results",
			outcome:    Answer("web", nil, nil),
			wantStatus: Refused,
			wantErr:    true,
			wantKind:   failure.NotFound,
		},
		{
			name:       "validation error becomes refused",
			outcome:    Answer("web", nil, ErrLibraryRequired),
			wantStatus: Refused,
			wantErr:    true,
			wantKind:   failure.Validation,
		},
		{
			name:       "not found error becomes refused",
			outcome:    Answer("web", nil, ErrNoResults),
			wantStatus: Refused,
			wantErr:    true,
			wantKind:   failure.NotFound,
		},
		{
			name:       "cancelled error becomes failed",
			outcome:    Answer("web", nil, context.Canceled),
			wantStatus: Failed,
			wantErr:    true,
			wantKind:   failure.Cancelled,
		},
		{
			name:       "unclassified error becomes failed upstream",
			outcome:    Answer("context7", nil, errors.New("boom")),
			wantStatus: Failed,
			wantErr:    true,
			wantKind:   failure.Upstream,
		},
		{
			name:       "resolved matches found",
			outcome:    Resolved("web", []LibraryMatch{{ID: "https://docs.example.com/", Title: "Ex"}}, nil),
			wantStatus: Found,
		},
		{
			name:       "resolved empty becomes refused",
			outcome:    Resolved("web", nil, nil),
			wantStatus: Refused,
			wantErr:    true,
			wantKind:   failure.NotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := tc.outcome
			if o.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q", o.Status, tc.wantStatus)
			}
			if o.Results == nil {
				t.Fatal("Results must be non-nil slice so JSON never marshals null")
			}
			if tc.wantErr {
				if o.Err() == nil {
					t.Fatal("Err() = nil, want non-nil")
				}
				if o.Reason == "" {
					t.Fatal("Reason = empty on non-found outcome")
				}
				if o.Backend != "" {
					t.Fatalf("Backend = %q on non-found outcome, want empty", o.Backend)
				}
				if o.Kind() != tc.wantKind {
					t.Fatalf("Kind() = %v, want %v", o.Kind(), tc.wantKind)
				}
				if len(o.Failures()) != 1 {
					t.Fatalf("Failures() len = %d, want 1", len(o.Failures()))
				}
			} else {
				if o.Err() != nil {
					t.Fatalf("Err() = %v, want nil", o.Err())
				}
				if o.Reason != "" {
					t.Fatalf("Reason = %q on found outcome, want empty", o.Reason)
				}
				if o.Backend == "" {
					t.Fatal("Backend = empty on found outcome")
				}
				if o.Kind() != 0 {
					t.Fatalf("Kind() = %v on found outcome, want 0", o.Kind())
				}
				if len(o.Failures()) != 0 {
					t.Fatalf("Failures() len = %d, want 0", len(o.Failures()))
				}
			}
		})
	}
}
