package urlrewrite

import "testing"

func FuzzRewriterApply(f *testing.F) {
	f.Add(`^https://(www\.)?reddit\.com/(.*)$`, "https://old.reddit.com/$2", "https://www.reddit.com/r/golang/comments/1")
	f.Add(`^http://([^/]+)(.*)$`, "https://$1$2", "http://example.com/a?b=1")
	f.Add(`[invalid`, "$1", "https://example.com")
	f.Add("", "", "")

	f.Fuzz(func(t *testing.T, pattern, replace, rawURL string) {
		if len(pattern) > 256 || len(replace) > 256 || len(rawURL) > 2048 {
			return
		}
		rw, err := NewRewriter([]Rule{{Match: pattern, Replace: replace}})
		if err != nil {
			return
		}
		_ = rw.Apply(rawURL)
	})
}

func TestRewriterProperties(t *testing.T) {
	var nilRW *Rewriter
	emptyRW, err := NewRewriter(nil)
	if err != nil || emptyRW != nil {
		t.Fatalf("empty NewRewriter = (%v, %v), want (nil, nil)", emptyRW, err)
	}
	for _, u := range []string{"", "https://example.com/a", "http://localhost:8080/x?y=1#z"} {
		if got := nilRW.Apply(u); got != u {
			t.Errorf("nil Rewriter.Apply(%q) = %q, want identity", u, got)
		}
	}

	rw, err := NewRewriter([]Rule{
		{Match: `^https://www\.example\.com/(.*)$`, Replace: "https://old.example.com/$1"},
		{Match: `^https://.*\.example\.com/(.*)$`, Replace: "https://fallback.example.com/$1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := "https://www.example.com/docs/page"
	once := rw.Apply(in)
	if once != "https://old.example.com/docs/page" {
		t.Fatalf("first match must win: got %q", once)
	}
	// First-match rule must not loop back to itself when it only matches www.
	rwSingle, err := NewRewriter([]Rule{{Match: `^https://www\.example\.com/(.*)$`, Replace: "https://old.example.com/$1"}})
	if err != nil {
		t.Fatal(err)
	}
	if twice := rwSingle.Apply(rwSingle.Apply(in)); twice != once {
		t.Fatalf("non-overlapping rewrite not idempotent: once=%q twice=%q", once, twice)
	}
}
