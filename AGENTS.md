# Ketch

Fast, stateless CLI and MCP server for agentic web search, code search, docs lookup, scraping, and crawling.
For CLI usage, flags, and config keys, see [MANUAL.md](MANUAL.md) or `ketch <cmd> --help`.
For architectural rationale and ADRs, see [design/DESIGN.md](design/DESIGN.md) and [design/adr/](design/adr/).

## Package Map

Reusable packages live at the module root (`github.com/1broseidon/ketch/<pkg>`); shared internals live under `internal/`.

```
main.go            Entry point → cmd.Execute()
cmd/               Cobra CLI commands, output formatting, detached background crawl
mcp/               Stdio MCP server (search, code, docs, scrape, crawl, tag)
search/            Web search Searcher interface, auto/multi chains, provider registry
code/              OSS code search Searcher interface and provider registry
docs/              Library docs Searcher (search-first local/live index + Context7), resolution, discovery
scrape/            Cache-aware HTTP fetch + JS shell detection + Rod browser fallback
extract/           Structural HTML → Markdown extractor (clean|complete), readability fallback, JS detector
crawl/             BFS/sitemap crawler, worker pool, background status
cookies/           Netscape cookies.txt jar (nil-safe; values never logged)
config/            JSON config (~/.config/ketch/)
doctor/            Concurrent read-only installation and provider health checks
health/            Shared bounded provider probe helpers and health.Status
cache/             TTL page cache + durable bookmarks (tags.db), per-op bbolt (ADR-0006)
httpx/             Shared tuned *http.Transport, per-request redirect checks, -tags bench recorder
updatecheck/       Throttled release check hint
internal/          configbase, failure, boltfile, docsfetch, docsindex, docsqa, testutil
skills/, plugins/  Bundled agent skill, Claude Code plugin, and pi extension
```

## Design Principles

- **Stateless**: no daemon or queue — call → result → done. Background crawls are detached processes.
- **Fast path first**: plain HTTP fetch by default; browser rendering kicks in only on JS shell detection or `--force-browser`.
- **Works before configuration**: `ketch search` and `ketch docs` answer on a fresh install via keyless defaults. Configuring keys or instances raises limits and promotes providers; it is never the price of a first result.
- **Three distinct search surfaces**: `search` (web), `code` (OSS code), and `docs` (library docs) own separate interfaces and `Result` types and never share backends (`docs`'s `search` backend calls `search.NewAutoFromConfig` as a client).
- **Operator configures, agent consumes**: credentials, cache TTL, browser binary, and backend selection belong in operator config — never as agent/tool parameters.
- **Context-aware interfaces**: all search/fetch entry points take `context.Context` first for cancellation and deadline propagation.

## MCP Server

- **Process vs per-op lifecycle**: go-sdk dispatches tool calls concurrently. Construct process-lifetime resources (shared browser scraper, compiled URL rewriter) once in `mcp.NewServer` and release them in `Server.Close`. Open bbolt stores (page cache, tag index) strictly per operation via `internal/boltfile` (ADR-0006); never hold a bbolt handle across calls, and release the tag index before checking page warmth.
- **Tool parity & operator boundary**: each tool exposes its CLI command's per-invocation flags; operator commands (`config`, `cache`, `doctor`) and config-level credentials stay out of MCP. (Tool set and read-only/open-world annotations are enforced by `mcp/server_test.go`.)
- **Error prefix contract**: every tool error begins with a stable machine-readable prefix matching CLI exit codes (`[validation]` 2, `[not_found]` 3, `[upstream]` 4, `[precondition]` 5, `[cancelled]` 6), owned by `internal/failure`.
- **Security posture**: after URL rewrites, `scrape` and `crawl` accept only absolute HTTP(S) URLs (rejecting `file://`, etc.) and do not filter private/internal IPs. Run `ketch mcp serve` with the network posture appropriate for the agent.
- **Live smoke**: `go test -tags mcpsmoke ./mcp/... -v` exercises the real binary over stdio (live network; not part of `go test ./...`).

## Quality Standards

- **Pure Go (`CGO_ENABLED=0`)**: cross-compile everywhere with no C dependencies.
- **Mechanical checks**: `make lint` (`.golangci.yml`) and `make test` (`repo_invariants_test.go`, `mcp/server_test.go`, unit/fuzz/property suites) enforce formatting, import boundaries, explicit registration (no unexpected `init()`), error/context/bodyclose hygiene, `gocyclo <= 15`, and MCP tool invariants.
- **Extraction regression gate**: changes to `extract/` must pass [ketch-bench](https://github.com/1broseidon/ketch-bench) in both modes (`go run . check` and `go run . check -extract-mode clean` from a sibling checkout).

## Adding a provider

Use the provider registry for new search, code, and docs backends. See [CONTRIBUTING.md](CONTRIBUTING.md#proposing-a-provider) for admission criteria and release docs checklist.

Place the implementation, descriptor, and health probe in one Go file under `search/`, `code/`, or `docs/` with tests alongside it, and append its descriptor to `providers` in `registry.go`. Config discovery, CLI/MCP descriptions, doctor, and search auto/multi/random eligibility derive from the descriptor — keep provider-specific branches out of shared consumers.

- Define `ID`, `Name`, `Settings`, `Usable`, `New`, and `Probe`.
- **`AutoRank` (search)**: `0` keeps a provider out of the default `auto` chain; lower non-zero ranks run first. Configured credentials promote a provider ahead of keyless ones; an operator's `search_order` overrides rank outright (checking only `Usable`). Use `AutoEligible` only when `Usable` must be broader than chain membership (e.g. SearXNG's localhost default).
- **No I/O at construction**: `Usable` and `New` must never contact the network, and `New` must accept empty credentials; `Probe` performs the bounded health check and returns `health.StatusRateLimited` on HTTP 429.
- **Settings**: declare with `config.KeyPool` (rotating keys), `config.Scalar` (URLs), or `config.Setting` (custom behavior). Read via `String`/`Strings` and use `SetProvider` for per-call overrides so shared MCP config is never mutated. Do not extend legacy provider-specific `*Keys()` helpers.
- **Doctor & code contracts**: gate doctor checks on selection or `GateDoctor` settings; set `MinProbeTimeout` for slow probes. Code providers declare regex support, `Qualifiers` (`repo:`/`lang:` handling), and `PartialIndex`; `Query.Repo` must match exactly one repository and return `code.ErrRepoNotFound` when missing. Docs providers implement `docs.LibraryResolver` for library operations.
- **Tests & goldens**: test requests, mapping, auth, cancellation, and retry/error handling offline. Regenerate config/doctor goldens with `UPDATE_REGISTRY_GOLDENS=1 go test ./cmd/ ./doctor/` when adding a provider (refactors must leave goldens unchanged). See [search/registry_test.go](search/registry_test.go).
