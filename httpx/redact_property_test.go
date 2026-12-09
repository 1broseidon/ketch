package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func assertFormRedacted(t *testing.T, r *Redactor, form, prefix, suffix string, maxBytes int) {
	t.Helper()
	if form == "" || strings.Contains(redacted, form) {
		return
	}
	sample := prefix + form + suffix
	if got := r.String(sample); strings.Contains(got, form) {
		t.Fatalf("String leaked %q in %q", form, got)
	}
	wrapped := fmt.Errorf("request %s: %w", sample, context.DeadlineExceeded)
	redErr := r.Error(wrapped)
	if strings.Contains(redErr.Error(), form) {
		t.Fatalf("Error leaked %q in %q", form, redErr.Error())
	}
	if !errors.Is(redErr, context.DeadlineExceeded) {
		t.Fatalf("Error lost sentinel cause via errors.Is")
	}
	capN := min(max(maxBytes, 0), 512)
	ex := r.Excerpt(strings.NewReader(sample), capN)
	if len(ex) > capN {
		t.Fatalf("Excerpt len %d > maxBytes %d", len(ex), capN)
	}
	if strings.Contains(ex, form) {
		t.Fatalf("Excerpt leaked %q in %q", form, ex)
	}
}

func FuzzRedactorNeverLeaks(f *testing.F) {
	f.Add("sk_live_9876543210", "upstream failed for ", " at hop 2", 40)
	f.Add("token with spaces & = ? /", "GET https://api.example/?key=", "&ok=1", 24)
	f.Add(`sec"ret\slash`, `body={"k":"`, `"}`, 16)
	f.Add("abcd1234", "", "", 5)

	f.Fuzz(func(t *testing.T, secret, prefix, suffix string, maxBytes int) {
		if len(secret) > 256 || len(prefix) > 1024 || len(suffix) > 1024 {
			return
		}
		trimmed := strings.TrimSpace(secret)
		if len(trimmed) < 4 {
			return
		}
		r := NewValueRedactor(secret)
		if r == nil {
			return
		}
		quoted := strconv.Quote(trimmed)
		for _, form := range []string{
			trimmed,
			url.QueryEscape(trimmed),
			url.PathEscape(trimmed),
			quoted[1 : len(quoted)-1],
		} {
			assertFormRedacted(t, r, form, prefix, suffix, maxBytes)
		}
	})
}
