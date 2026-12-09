package code

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/1broseidon/ketch/health"
	"github.com/1broseidon/ketch/httpx"
	config "github.com/1broseidon/ketch/internal/configbase"
)

// githubAPI is the GitHub REST and GraphQL API root.
const githubAPI = "https://api.github.com"

// githubUnsearchable is how GitHub's search API rejects (422) a query whose
// repo:, user: or org: qualifier names something that does not exist or that
// the token cannot read.
const githubUnsearchable = "cannot be searched"

// GitHub searches code via the GitHub Code Search REST API.
type GitHub struct {
	token   string
	client  *http.Client
	apiBase string
}

// NewGitHub creates a new GitHub code search backend.
func NewGitHub(token string) *GitHub {
	return &GitHub{
		token:   token,
		client:  httpx.Default(),
		apiBase: githubAPI,
	}
}

type ghSearchResponse struct {
	TotalCount int      `json:"total_count"`
	Items      []ghItem `json:"items"`
}

type ghItem struct {
	Path        string        `json:"path"`
	HTMLURL     string        `json:"html_url"`
	Repository  ghRepo        `json:"repository"`
	TextMatches []ghTextMatch `json:"text_matches"`
}

type ghRepo struct {
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
	NodeID   string `json:"node_id"`
}

type ghTextMatch struct {
	Fragment string         `json:"fragment"`
	Matches  []ghMatchRange `json:"matches"`
}

type ghMatchRange struct {
	Indices []int  `json:"indices"`
	Text    string `json:"text"`
}

// Search queries GitHub Code Search and returns up to q.Limit results.
// GitHub's /search/code REST API does not support regular expressions
// (only literal terms plus qualifiers), so regex requests are rejected.
func (g *GitHub) Search(ctx context.Context, q Query) ([]Result, error) {
	if g.token == "" {
		return nil, fmt.Errorf("github: token required")
	}
	if q.Regexp {
		return nil, ErrRegexpUnsupported
	}
	repo, err := q.repo()
	if err != nil {
		return nil, err
	}

	sr, err := g.searchCode(ctx, g.buildQuery(q.Term, q.Lang, repo), q.Limit, repo)
	if err != nil {
		return nil, err
	}

	results := make([]Result, 0, len(sr.Items))
	nodeIDs := make([]string, 0, len(sr.Items))
	for _, item := range sr.Items {
		snippet := ""
		if len(item.TextMatches) > 0 {
			tm := item.TextMatches[0]
			snippet = extractMatchedLine(tm.Fragment, tm.Matches)
		}
		results = append(results, Result{
			Repo:    item.Repository.FullName,
			Path:    item.Path,
			Snippet: snippet,
			URL:     item.HTMLURL,
			Source:  "github",
		})
		if item.Repository.NodeID != "" {
			nodeIDs = append(nodeIDs, item.Repository.NodeID)
		}
		if len(results) >= q.Limit {
			break
		}
	}

	// Stars are not present in /search/code responses; fetch them in one
	// GraphQL batch call. Failure here is non-fatal — results stay usable.
	if stars, err := g.fetchStars(ctx, nodeIDs); err == nil {
		for i := range results {
			if n, ok := stars[sr.Items[i].Repository.NodeID]; ok {
				results[i].Stars = n
			}
		}
	}
	return results, nil
}

// searchCode performs the raw /search/code REST call and decodes the response.
// When repo names the repository the query is scoped to, GitHub's refusal to
// search it is ErrRepoNotFound rather than a failure worth retrying.
func (g *GitHub) searchCode(ctx context.Context, full string, limit int, repo string) (*ghSearchResponse, error) {
	perPage := limit
	if perPage <= 0 || perPage > 100 {
		perPage = 30
	}

	u := fmt.Sprintf("%s/search/code?q=%s&per_page=%d",
		g.apiBase, url.QueryEscape(full), perPage)

	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github.text-match+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("github: invalid token (token must have 'repo' scope; check: gh auth status)")
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, g.rateLimitError(resp)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusUnprocessableEntity && repo != "" && strings.Contains(string(body), githubUnsearchable) {
			return nil, fmt.Errorf("%w: %s does not exist on GitHub, or the token cannot read it", ErrRepoNotFound, repo)
		}
		return nil, fmt.Errorf("github returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var sr ghSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		return nil, fmt.Errorf("failed to decode github response: %w", err)
	}
	return &sr, nil
}

// fetchStars batch-fetches stargazer counts for the given repo node IDs
// via a single GraphQL call. Returns a map keyed by node ID.
func (g *GitHub) fetchStars(ctx context.Context, nodeIDs []string) (map[string]int, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}

	body, _ := json.Marshal(map[string]any{
		"query": `query($ids: [ID!]!) {
  nodes(ids: $ids) {
    ... on Repository {
      id
      stargazerCount
    }
  }
}`,
		"variables": map[string]any{"ids": nodeIDs},
	})

	req, err := http.NewRequestWithContext(ctx, "POST", g.apiBase+"/graphql", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("graphql status %d", resp.StatusCode)
	}

	var gr struct {
		Data struct {
			Nodes []struct {
				ID             string `json:"id"`
				StargazerCount int    `json:"stargazerCount"`
			} `json:"nodes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&gr); err != nil {
		return nil, err
	}

	stars := make(map[string]int, len(gr.Data.Nodes))
	for _, n := range gr.Data.Nodes {
		if n.ID != "" {
			stars[n.ID] = n.StargazerCount
		}
	}
	return stars, nil
}

// extractMatchedLine returns the single line within fragment that contains
// the first match. Falls back to the first non-empty line if no usable match
// indices are present.
func extractMatchedLine(fragment string, matches []ghMatchRange) string {
	if len(matches) > 0 && len(matches[0].Indices) >= 1 {
		offset := matches[0].Indices[0]
		if offset >= 0 && offset < len(fragment) {
			start := strings.LastIndex(fragment[:offset], "\n") + 1
			end := strings.Index(fragment[offset:], "\n")
			if end == -1 {
				end = len(fragment)
			} else {
				end += offset
			}
			return strings.TrimSpace(fragment[start:end])
		}
	}
	for _, line := range strings.Split(fragment, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return strings.TrimSpace(fragment)
}

// buildQuery applies GitHub's code search query dialect: a language: filter
// and a repo: filter, which GitHub already matches exactly.
// Note: GitHub's code-search endpoint does not accept archived: or fork:
// qualifiers (those are repo-search only), so we cannot filter them at query
// time. Users who care can scope with org:/user:/repo: instead.
func (g *GitHub) buildQuery(query, lang, repo string) string {
	if lang != "" && !strings.Contains(query, "language:") {
		query += " language:" + lang
	}
	if repo != "" {
		query += " repo:" + repo
	}
	return query
}

// rateLimitError formats a friendly rate-limit error using GitHub's
// X-RateLimit-Reset header (Unix epoch seconds).
func (g *GitHub) rateLimitError(resp *http.Response) error {
	reset := resp.Header.Get("X-RateLimit-Reset")
	if reset != "" {
		if n, err := strconv.ParseInt(reset, 10, 64); err == nil {
			t := time.Unix(n, 0)
			wait := time.Until(t).Round(time.Second)
			return fmt.Errorf("github: rate limited (30 req/min on code search). Resets in %s at %s",
				wait, t.Format("15:04:05"))
		}
	}
	return fmt.Errorf("github: rate limited (status %d)", resp.StatusCode)
}

// ProbeGitHub checks the provider using a caller-supplied client and endpoint.
func ProbeGitHub(ctx context.Context, client *http.Client, apiBase string, resolve func() (token, source string)) (health.Status, string) {
	token, source := resolve()
	if token == "" {
		return health.StatusNoKey, "no token (ketch config set github_token <token>, $GITHUB_TOKEN, or gh auth login)"
	}
	resp, err := health.Get(ctx, client, apiBase+"/rate_limit", map[string]string{
		"Authorization":        "Bearer " + token,
		"X-GitHub-Api-Version": "2022-11-28",
	})
	if err != nil {
		return health.StatusUnreachable, health.ErrorDetail(err)
	}
	defer resp.Body.Close()
	defer health.Drain(resp)

	switch resp.StatusCode {
	case http.StatusOK:
		return health.StatusOK, "token via " + source
	case http.StatusUnauthorized:
		return health.StatusMisconfigured, fmt.Sprintf("token rejected (source: %s; check: gh auth status)", source)
	default:
		return health.StatusUnreachable, fmt.Sprintf("returned status %d", resp.StatusCode)
	}
}

func githubProvider() Provider {
	return Provider{Qualifiers: true, Setup: `github code search: no token found.
  - explicit:   ketch config set github_token <token>
  - env var:    export GITHUB_TOKEN=<token>
  - or run:     gh auth login`,
		Settings: []config.Setting{{Key: "github_token", ValidationOrder: 22, Secret: true, Token: true, ManualEnv: true, FileOrder: 22, DiscoveryOrder: 25, Resolve: func(c *config.Config) (string, string) { return c.ResolveGithubToken() }}},
		ID:       "github",
		Name:     "GitHub Code Search",
		Usable:   func(c *config.Config) bool { k, _ := c.ResolveGithubToken(); return k != "" },
		New: func(c *config.Config) (Searcher, error) {
			token, _ := c.ResolveGithubToken()
			return NewGitHub(token), nil
		},
		Probe: func(ctx context.Context, client *http.Client, c *config.Config) (health.Status, string) {
			return ProbeGitHub(ctx, client, githubAPI, c.ResolveGithubToken)
		},
	}
}
