package docs

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RateLimitError is Context7 refusing a request for its quota: a 429, or an
// error status with ratelimit-remaining 0, or a quota an earlier response
// already reported spent. Keyless use runs on Context7's anonymous quota
// (per IP, about 200 requests a month), so the fix it names is a key.
//
// It is an upstream failure under ADR-0002 (CLI exit 4, MCP [upstream]):
// nothing about the request was wrong, and it succeeds again after Reset.
type RateLimitError struct {
	Keyed bool      // the request carried an API key
	Limit int       // the quota's size, 0 when Context7 did not say
	Reset time.Time // when the quota renews, zero when Context7 did not say
}

func (e *RateLimitError) Error() string {
	var b strings.Builder
	b.WriteString("context7: rate limited")
	var about []string
	switch {
	case e.Keyed && e.Limit > 0:
		about = append(about, fmt.Sprintf("this key's quota of %d requests is used up", e.Limit))
	case e.Keyed:
		about = append(about, "this key's quota is used up")
	case e.Limit > 0:
		about = append(about, fmt.Sprintf("the keyless quota of %d requests is used up", e.Limit))
	default:
		about = append(about, "the keyless quota is used up")
	}
	if !e.Reset.IsZero() {
		about = append(about, "resets "+formatContext7Time(e.Reset))
	}
	b.WriteString(" (" + strings.Join(about, "; ") + ")")
	if e.Keyed {
		b.WriteString(". Use a key with a larger quota: ketch config set context7_api_key <key>")
	} else {
		b.WriteString(". Set a key to lift it: ketch config set context7_api_key <key>")
	}
	return b.String()
}

// formatContext7Time writes a reset time in UTC to the minute: the
// anonymous quota renews at the start of a month, so seconds say nothing.
func formatContext7Time(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

// context7Default429Cooldown bounds retries when Context7 returns HTTP 429
// without a ratelimit-reset or Retry-After header.
const context7Default429Cooldown = time.Minute

// quotaState is the explicit state of a Context7 quota observation.
type quotaState uint8

const (
	quotaUnknown quotaState = iota
	quotaOK
	quotaSpent
)

// context7Quota is the rate limit one Context7 response reported in its
// ratelimit-limit, ratelimit-remaining and ratelimit-reset headers (or a 429
// response even when headers are absent).
type context7Quota struct {
	state      quotaState
	known      bool // true whenever state != quotaUnknown
	limit      int
	remaining  int
	reset      time.Time
	observedAt time.Time // when the response arrived
}

func (q context7Quota) effectiveState() quotaState {
	if q.state != quotaUnknown {
		return q.state
	}
	if !q.known {
		return quotaUnknown
	}
	if q.remaining == 0 {
		return quotaSpent
	}
	return quotaOK
}

// parseContext7Quota reads a response's rate limit headers. ratelimit-reset
// is a Unix time (1796083200 is 2026-12-01 00:00 UTC); a small value is
// read as seconds from now, as the IETF RateLimit draft writes it, and
// Retry-After stands in when it is missing.
func parseContext7Quota(h http.Header, now time.Time) context7Quota {
	q := context7Quota{observedAt: now}
	if n, err := strconv.Atoi(strings.TrimSpace(h.Get("ratelimit-remaining"))); err == nil && n >= 0 {
		q.known, q.remaining = true, n
		if n == 0 {
			q.state = quotaSpent
		} else {
			q.state = quotaOK
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(h.Get("ratelimit-limit"))); err == nil && n > 0 {
		q.limit = n
	}
	q.reset = resetTime(h.Get("ratelimit-reset"), now)
	if q.reset.IsZero() {
		q.reset = resetTime(h.Get("Retry-After"), now)
	}
	return q
}

// parseContext7QuotaResponse combines HTTP status with rate-limit headers so a
// 429 without ratelimit-remaining still transitions the quota into quotaSpent.
func parseContext7QuotaResponse(status int, h http.Header, now time.Time) (context7Quota, time.Time) {
	q := parseContext7Quota(h, now)
	headerReset := q.reset
	if status == http.StatusTooManyRequests || (status >= 400 && q.effectiveState() == quotaSpent) {
		q.state = quotaSpent
		q.known = true
		q.remaining = 0
		if q.reset.IsZero() {
			q.reset = now.Add(context7Default429Cooldown)
		}
	}
	return q, headerReset
}

// resetTime reads a reset header: a Unix time, or delta seconds below a
// billion (2001), or an HTTP date (Retry-After). Zero when unreadable.
func resetTime(v string, now time.Time) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
		if n < 1_000_000_000 {
			return now.Add(time.Duration(n) * time.Second)
		}
		return time.Unix(n, 0)
	}
	if t, err := http.ParseTime(v); err == nil {
		return t
	}
	return time.Time{}
}

// context7QuotaTracker remembers the last quota Context7 reported for one
// key (or for keyless use). A nil tracker remembers nothing. With a state
// file it also writes each reported quota there and, before a request,
// reads what another process saw, so a quota spent in one ketch process
// is not asked about again by the next (see context7State).
type context7QuotaTracker struct {
	mu    sync.Mutex
	last  context7Quota
	state func() *context7State // nil, or returning nil: this process only
	entry string                // the state file's entry for this key
}

// observe records a response's quota, when it transitioned to a known state.
func (t *context7QuotaTracker) observe(q context7Quota) {
	if t == nil || q.effectiveState() == quotaUnknown {
		return
	}
	t.mu.Lock()
	t.last = q
	t.mu.Unlock()
	if t.state != nil {
		t.state().save(t.entry, q)
	}
}

// current returns the freshest quota record, preferring the state file when
// present and at least as recent as the in-memory copy.
func (t *context7QuotaTracker) current() context7Quota {
	t.mu.Lock()
	q := t.last
	t.mu.Unlock()
	if t.state == nil {
		return q
	}
	if saved, ok := t.state().load(t.entry); ok && (q.effectiveState() == quotaUnknown || !saved.observedAt.Before(q.observedAt)) {
		return saved
	}
	return q
}

// spent is a *RateLimitError when the freshest quota record (state file as
// source of truth, falling back to in-memory) is in quotaSpent, within the
// context7StateTrust window (24h), and before its reset time.
func (t *context7QuotaTracker) spent(keyed bool, now time.Time) error {
	if t == nil {
		return nil
	}
	q := t.current()
	if q.effectiveState() != quotaSpent || q.reset.IsZero() || !now.Before(q.reset) {
		return nil
	}
	if !q.observedAt.IsZero() && now.Sub(q.observedAt) >= context7StateTrust {
		return nil
	}
	return &RateLimitError{Keyed: keyed, Limit: q.limit, Reset: q.reset}
}

var (
	context7QuotasMu sync.Mutex
	context7Quotas   = map[string]*context7QuotaTracker{}
)

// sharedContext7Quota is the process's tracker for apiKey ("" for keyless
// use), backed by the state file (found again on each use, so a changed
// cache directory is honoured). Each docs call builds its own client; the
// quota outlives them.
func sharedContext7Quota(apiKey string) *context7QuotaTracker {
	context7QuotasMu.Lock()
	defer context7QuotasMu.Unlock()
	t, ok := context7Quotas[apiKey]
	if !ok {
		t = &context7QuotaTracker{state: defaultContext7State, entry: context7StateEntry(apiKey)}
		context7Quotas[apiKey] = t
	}
	return t
}

// quotaDetail describes a reported quota for doctor: "189 of 200 requests
// left, resets 2026-12-01 00:00 UTC". Empty when the response reported none.
func (q context7Quota) detail() string {
	if !q.known {
		return ""
	}
	s := fmt.Sprintf("%d requests left", q.remaining)
	if q.limit > 0 {
		s = fmt.Sprintf("%d of %d requests left", q.remaining, q.limit)
	}
	if !q.reset.IsZero() {
		s += ", resets " + formatContext7Time(q.reset)
	}
	return s
}
