package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/1broseidon/ketch/config"
	"github.com/1broseidon/ketch/internal/testutil"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// allFiveInstructions is the generated instructions text with the five
// research tools published. It began as the static text mcp/server.go
// shipped before tool pruning (v0.14.0); the docs backend list in it is
// derived from the docs registry and is expected to grow, everything else is
// held fixed.
const allFiveInstructions = `ketch provides five read-only research tools: search (web search), code (grep public OSS repos for real-world usage), docs (library/API documentation via Search, Context7), scrape (fetch URLs as clean markdown), and crawl (bounded same-host multi-page crawl).
Prefer search for the open web, code for code examples, docs for library references, scrape when you already have the URL, and crawl only when one page is not enough.
Backend defaults and API keys come from the operator's ketch config; omit the backend argument to use them (on the CLI, ` + "`ketch config`" + ` shows the effective settings).
Tool errors start with a stable prefix: [validation] and [not_found] mean fix your input (retrying unchanged will not help); [upstream] is a backend/network failure or a timeout, where retrying may help; [precondition] means the operator must configure something (e.g. an API key or browser); [cancelled] means the call was cancelled.
When scraping unknown or potentially large pages, set max_chars (and optionally trim) to bound the response size.`

func TestBuildServerInstructionsAllFive(t *testing.T) {
	got := buildServerInstructions([]string{"search", "code", "docs", "scrape", "crawl"})
	if got != allFiveInstructions {
		t.Errorf("all-five instructions drifted (only the registry-derived docs backend list may change, here and in the fixture together):\n got: %q\nwant: %q", got, allFiveInstructions)
	}
}

func TestBuildServerInstructionsWithBookmarks(t *testing.T) {
	got := buildServerInstructions([]string{"tag"})
	if strings.Contains(got, "read-only") || !strings.Contains(got, "newest 50") || !strings.Contains(got, "cache_status") {
		t.Fatalf("bookmark instructions misrepresent the tool: %s", got)
	}
}

func TestBuildServerInstructionsPruned(t *testing.T) {
	cases := []struct {
		name   string
		tools  []string
		want   string
		absent []string
	}{
		{
			name:   "two tools route with an 'and', not an Oxford comma",
			tools:  []string{"search", "scrape"},
			want:   "Prefer search for the open web and scrape when you already have the URL",
			absent: []string{"code", "crawl", "docs"},
		},
		{
			name:   "one tool reads singular",
			tools:  []string{"search"},
			want:   "ketch provides one read-only research tool: search (web search).\nPrefer search for the open web.",
			absent: []string{"scrape (fetch URLs as clean markdown)"},
		},
		{
			name:   "search keeps the max_chars advice: it has a scrape option",
			tools:  []string{"search"},
			want:   "set max_chars (and optionally trim) to bound the response size",
			absent: []string{"scrape (fetch URLs as clean markdown)"},
		},
		{
			name:   "scrape-only keeps the max_chars advice",
			tools:  []string{"scrape"},
			want:   "set max_chars (and optionally trim)",
			absent: []string{"search (web search)"},
		},
		{
			name:   "crawl-only gets max_chars advice without trim",
			tools:  []string{"crawl"},
			want:   "When crawling, set max_chars to bound the response size",
			absent: []string{"trim", "search (web search)", "When scraping"},
		},
		{
			name:   "docs-only gets no advice (bounded output)",
			tools:  []string{"docs"},
			want:   "ketch provides one read-only research tool: docs",
			absent: []string{"max_chars"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildServerInstructions(tc.tools)
			if !strings.Contains(got, tc.want) {
				t.Errorf("instructions missing %q:\n%s", tc.want, got)
			}
			for _, absent := range tc.absent {
				if strings.Contains(got, absent) {
					t.Errorf("instructions for %v mention pruned tool: %q", tc.tools, absent)
				}
			}
		})
	}
}

func TestNewServerRejectsInvalidTools(t *testing.T) {
	cfg := config.Defaults()
	cfg.MCPTools = []string{"nope"}
	if _, err := NewServer(&cfg, "test"); err == nil {
		t.Fatal("expected NewServer to fail on an invalid mcp_tools config")
	} else if !strings.Contains(err.Error(), "valid: search, code, docs, scrape, crawl") {
		t.Fatalf("error should name the valid tools, got: %v", err)
	}
}

// newPublishedTools connects an in-memory client to a NewServer built from a
// modified config.Defaults() and returns the published tool names plus the
// initialize instructions. The isolated config home keeps the bbolt page
// cache off the developer's real cache directory.
func listPublishedTools(t *testing.T, mutate func(*config.Config)) ([]*mcpsdk.Tool, string) {
	t.Helper()
	testutil.SetIsolatedConfigHome(t)
	cfg := config.Defaults()
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := NewServer(&cfg, "test")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)

	ctx := context.Background()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "0"}, nil)
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, serverTransport) }()
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer session.Close()

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	init := session.InitializeResult()
	if init == nil {
		t.Fatal("no initialize result on session")
	}
	return toolsRes.Tools, init.Instructions
}

func newPublishedTools(t *testing.T, mutate func(*config.Config)) ([]string, string) {
	t.Helper()
	tools, instructions := listPublishedTools(t, mutate)
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names, instructions
}

// TestNewServerToolInvariants guards the published MCP tool boundary:
// only research tools plus local tag (never operator CLI commands), each with
// explicit readOnlyHint/openWorldHint annotations, description, and schema.
func TestNewServerToolInvariants(t *testing.T) {
	want := map[string]struct {
		readOnly  bool
		openWorld bool
	}{
		"search": {readOnly: true, openWorld: true},
		"code":   {readOnly: true, openWorld: true},
		"docs":   {readOnly: true, openWorld: true},
		"scrape": {readOnly: true, openWorld: true},
		"crawl":  {readOnly: true, openWorld: true},
		"tag":    {readOnly: false, openWorld: false},
	}
	operatorTools := map[string]bool{
		"config": true, "cache": true, "doctor": true, "version": true,
		"browser": true, "extract": true, "update": true, "mcp": true,
	}

	tools, _ := listPublishedTools(t, nil)
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if operatorTools[tool.Name] {
			t.Errorf("operator tool %q must not be published over MCP", tool.Name)
		}
		exp, ok := want[tool.Name]
		if !ok {
			t.Errorf("unexpected MCP tool %q (update TestNewServerToolInvariants if intentional)", tool.Name)
			continue
		}
		seen[tool.Name] = true
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("tool %q has empty description", tool.Name)
		}
		if tool.InputSchema == nil {
			t.Errorf("tool %q has nil InputSchema", tool.Name)
		}
		if tool.Annotations == nil {
			t.Errorf("tool %q has nil Annotations", tool.Name)
			continue
		}
		if tool.Annotations.ReadOnlyHint != exp.readOnly {
			t.Errorf("tool %q ReadOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, exp.readOnly)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint != exp.openWorld {
			t.Errorf("tool %q OpenWorldHint = %v, want %v", tool.Name, tool.Annotations.OpenWorldHint, exp.openWorld)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("expected MCP tool %q was not published", name)
		}
	}
}

func TestNewServerPrunesTools(t *testing.T) {
	names, instructions := newPublishedTools(t, func(c *config.Config) {
		c.MCPTools = []string{"search", "crawl"}
	})
	joined := strings.Join(names, ",")
	if joined != "crawl,search" && joined != "search,crawl" {
		// tools/list order is the SDK's, not ours; the contract is the set.
		t.Errorf("published tools = [%s], want exactly {search, crawl}", joined)
	}
	// The instructions must route only to what exists — and still carry
	// size advice, since search and crawl both accept max_chars.
	if !strings.Contains(instructions, "search (web search)") || !strings.Contains(instructions, "crawl (bounded same-host multi-page crawl)") {
		t.Errorf("instructions missing enabled tools:\n%s", instructions)
	}
	if !strings.Contains(instructions, "max_chars") {
		t.Errorf("instructions lost max_chars guidance for search+crawl:\n%s", instructions)
	}
	for _, absent := range []string{"code (", "docs (", "scrape ("} {
		if strings.Contains(instructions, absent) {
			t.Errorf("instructions mention pruned tool text %q:\n%s", absent, instructions)
		}
	}
	// Every tool published (the default) keeps the server whole. Asserted
	// against the registry rather than a literal so adding a tool does not
	// silently need this number edited.
	namesAll, _ := newPublishedTools(t, nil)
	if len(namesAll) != len(config.MCPToolNames()) {
		t.Errorf("published tools with no allowlist = [%s], want all %d", strings.Join(namesAll, ","), len(config.MCPToolNames()))
	}
	set := map[string]bool{}
	for _, n := range namesAll {
		set[n] = true
	}
	for _, want := range config.MCPToolNames() {
		if !set[want] {
			t.Errorf("unconfigured server missing tool %q", want)
		}
	}
}

// docs with resolve returns library IDs, not URLs, so a tag has nothing to
// record: the combination is a validation error rather than a silent no-op.
func TestDocsToolRejectsTagWithResolve(t *testing.T) {
	cfg := config.Defaults()
	srv, err := NewServer(&cfg, "test")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)

	ctx := context.Background()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "0"}, nil)
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, serverTransport) }()
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "docs",
		Arguments: map[string]any{"query": "react", "resolve": true, "tag": "libs"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.IsError {
		t.Fatal("docs resolve with tag should be a tool error")
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcpsdk.TextContent); ok {
			text += tc.Text
		}
	}
	if !strings.HasPrefix(text, "[validation]") || !strings.Contains(text, "tag cannot be combined with resolve") {
		t.Fatalf("error = %q, want a [validation] error naming the conflict", text)
	}
}
