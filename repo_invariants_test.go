package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/1broseidon/ketch/code"
	"github.com/1broseidon/ketch/docs"
	"github.com/1broseidon/ketch/internal/configbase"
	"github.com/1broseidon/ketch/internal/testutil"
	"github.com/1broseidon/ketch/search"
)

const modulePrefix = "github.com/1broseidon/ketch/"

func walkProdGoFiles(t *testing.T, fn func(rel string)) {
	t.Helper()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".") && path != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fn(filepath.ToSlash(path))
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
}

// TestNoUnexpectedInitFunctions enforces explicit registration: init() is only
// allowed for Cobra subcommand wiring in cmd/ and the bench build-tag hook in
// httpx/bench.go.
func TestNoUnexpectedInitFunctions(t *testing.T) {
	fset := token.NewFileSet()
	walkProdGoFiles(t, func(rel string) {
		if strings.HasPrefix(rel, "cmd/") || rel == "httpx/bench.go" {
			return
		}
		f, err := parser.ParseFile(fset, rel, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if ok && fd.Recv == nil && fd.Name.Name == "init" {
				t.Errorf("%s: unexpected func init() (register explicitly instead)", rel)
			}
		}
	})
}

// TestImportBoundaries enforces the package layering rules under `go test` so
// surface isolation, configbase acyclicity, and MCP/leaf boundaries are checked
// even without running golangci-lint.
func TestImportBoundaries(t *testing.T) {
	deniedByDir := map[string][]string{
		"search":              {"config", "cmd", "mcp", "doctor", "code", "docs"},
		"code":                {"config", "cmd", "mcp", "doctor", "search", "docs"},
		"docs":                {"config", "cmd", "mcp", "doctor", "code"},
		"internal/configbase": {"config", "search", "code", "docs", "cmd", "mcp", "doctor"},
		"mcp":                 {"cmd", "doctor"},
		"health":              {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"httpx":               {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"urlrewrite":          {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"cookies":             {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"updatecheck":         {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"internal/failure":    {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
		"internal/boltfile":   {"cmd", "mcp", "doctor", "config", "search", "code", "docs", "scrape", "crawl", "cache"},
	}

	fset := token.NewFileSet()
	walkProdGoFiles(t, func(rel string) {
		dir := filepath.ToSlash(filepath.Dir(rel))
		denied := deniedByDir[dir]
		if len(denied) == 0 {
			return
		}
		f, err := parser.ParseFile(fset, rel, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports %s: %v", rel, err)
		}
		for _, imp := range f.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			checkDeniedImport(t, rel, pkg, denied)
		}
	})
}

func checkDeniedImport(t *testing.T, rel, pkg string, denied []string) {
	t.Helper()
	for _, bad := range denied {
		if pkg == modulePrefix+bad || strings.HasPrefix(pkg, modulePrefix+bad+"/") {
			t.Errorf("%s imports forbidden package %q", rel, pkg)
		}
	}
}

type denyNetworkTransport struct{ t *testing.T }

func (d denyNetworkTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	d.t.Errorf("provider performed network I/O during Usable/New: %s %s", req.Method, req.URL)
	return nil, errors.New("network disabled in construction test")
}

// TestProvidersConstructWithoutNetwork enforces the provider registry contract:
// Usable and New must never touch the network, and every provider Usable on an
// empty config must construct cleanly without credentials.
func TestProvidersConstructWithoutNetwork(t *testing.T) {
	testutil.SwapDefaultTransport(t, denyNetworkTransport{t: t})
	empty := &configbase.Config{}
	for _, p := range search.Providers() {
		usable := p.Usable(empty)
		if _, err := p.New(empty); usable && err != nil {
			t.Errorf("search provider %q is Usable on empty config but New failed: %v", p.ID, err)
		}
	}
	for _, p := range code.Providers() {
		usable := p.Usable(empty)
		if _, err := p.New(empty); usable && err != nil {
			t.Errorf("code provider %q is Usable on empty config but New failed: %v", p.ID, err)
		}
	}
	for _, p := range docs.Providers() {
		usable := p.Usable(empty)
		if _, err := p.New(empty, docs.Deps{}); usable && err != nil {
			t.Errorf("docs provider %q is Usable on empty config but New failed: %v", p.ID, err)
		}
	}
}
