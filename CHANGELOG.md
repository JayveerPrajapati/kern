# Changelog

All notable changes to kern are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.10.0] - 2026-12-31

### Added
- **First-Class `kern-accel` Sidecar**: required by default across `Makefile`, `install.sh`, and `install.ps1` with `ping` version parity and `kern doctor` verification; adds hot in-memory `vec_search` cache, `dirty_files`, `search_text`, `sec_scan_prefilter`, `effect_propagate`, `blast_radius`, and `communities`.
- **Unified Architecture & Effect Boundaries**: `VerifyArchitecture` evaluates both `.kern/architecture.yaml` and `.kern/boundaries.json` with `severity` (`warning`/`error`) support, curated per-language `effect_sinks` (`effect:fs`, `effect:net`, `effect:db`, `effect:env`, `effect:clock`, `effect:unsafe`), `forbids_effects`/`allows_effects`, and `?`-opaque polymorphic edge safety.
- **Polyglot Monorepo & LSP Diagnostics**: multi-ecosystem detection (`DetectAllKind`) with changed-file scoping, unlocked `VerifyStaticAnalysis`, `lspbridge` `textDocument/publishDiagnostics` & `textDocument/diagnostic` collection, and Tree-sitter post-edit validation + non-blocking LSP warnings in `kern_edit_symbol`.
- **Property-Test Counterexamples & Polyglot CVE Audit**: `foldTestOutcome` parses Cargo/Maven/Gradle/Jest/Vitest counts; `proptest.go` extracts shrunk counterexamples & replay seeds (`rapid`, `jqwik`, `hypothesis`, `fast-check`, `proptest`); `VerifyCVE` supports `npm audit`, `pip-audit`, `cargo audit`, and JVM (`trivy`) with `--no-cve` / `verify.cve=false` opt-out.
- **Diagnostic Compression, Semantic Snapshot Diff & Digest Caching**: `KERN_MAX_DIAG_TOKENS` severity sorting & duplicate collapsing (`EvidenceRetention == 1.0`), polyglot/LSP `ParseDiagnostics` in `internal/repair`, `DeclarationID`-keyed `DiffSemanticSnapshots` + overload disambiguation, `kern_buddy` digest caching (`<500ms` warm), per-phase `timings:` output, `mcpserve` -> `serveoutput` consolidation, and `kern doctor` config-hygiene checks.

## [0.9.15] - 2026-12-20

### Added
- **Typed MCP Responses**: every default-surface tool (`kern_buddy`, `kern_search`, `kern_explore`, `kern_context`, `kern_probe`, `kern_research`, `kern_impact`, `kern_graph`, `kern_review`, `kern_verify`, `kern_meta`) now advertises an `outputSchema` and returns `structuredContent` (`tool`, `lines`, `summary`, `symbols`) alongside the text payload; `kern_explore` advertises the lazy `lsp` enrichment flag.
- **Task-Aware Onboarding**: `kern_buddy` accepts a `task` parameter and appends a deterministic hybrid-ranked `## Task Focus` hit list.
- **Symbol-Scoped Safe Editing**: new full-surface `kern_edit_symbol` tool (edit phase / `KERN_MCP_FULL=1`) replaces a bounded declaration span, rejects ambiguous bare names with candidate lists, runs a `go/parser` (or delimiter-balance) syntax gate before writing, and prepends a deterministic `whatif` impact preview. All writes still flow through the governed `kern_apply` transaction.
- **Multi-Root Federation**: `kern_search` and `kern_impact` fan out across every plausible workspace root when `root` is omitted, tagging each slice with `## [repoName]`.
- **Self-Healing Misses**: ranked search misses now emit `Did you mean:` FTS5 candidates plus a next-tool suggestion.
- **Rust `kern-accel` Sidecar**: added `indexer`, `embedder`, `vecsearch`, and `scanner` modules implementing the NDJSON protocol (`index_delta`, `embed_batch`, `vec_search`, `scan_pii`) plus `--version`; the Go `internal/accel` bridge adds process timeouts/kill-on-hang, shared-client wrappers, and optional wiring into index building, embeddings, int8 vector search, and PII prefiltering with pure-Go fallback.
- **Universal Packaging**: added the tracked `npm/kern-mcp` launcher (`launcher.js`) that resolves or downloads + SHA256-verifies the matching release archive (bundling `kern-accel` when present), added its README, Scoop and WinGet manifest templates, and release automation to build `kern-accel` natively, bundle it into archives, and stamp real manifest hashes.

- **Release Supply Chain & CI Hardening**: every release now publishes keyless Sigstore/Cosign bundles (`*.sigstore.json`), per-archive SPDX SBOMs (`*.spdx.json`), and SLSA build provenance (`actions/attest-build-provenance`); `release.yml` pins all action SHAs, flips `fail-on-risk` to `"true"`, drops Linux UPX packing, pins `install.sh` release-note URLs to the tag, and adds a cross-OS `smoke-cross-os` matrix (Linux, macOS, Windows × pure-Go & `-full`). CodeQL now covers `go`, `rust`, `javascript-typescript`, and `python`; `ci.yml` adds `rust-accel` (`cargo test` + `cargo audit`) and `license-check`; `nightly-full.yml` adds fuzzing and makes `cross-os-full` blocking.
- **Security & Governance**: added `CODE_OF_CONDUCT.md` (Contributor Covenant v2.1), DCO (`Signed-off-by`) in `CONTRIBUTING.md`, updated `SECURITY.md`, zero-outbound-network privacy proof (`TestZeroOutboundNetworkByDefault`), 4 Go fuzz targets (`FuzzWithinRoot`, `FuzzReadLineLimit`, `FuzzCompressLog`, `FuzzCompressPrompt`), concurrent MCP soak test (`TestMCPConcurrentSoakNoGoroutineLeak`), and corrupt/truncated audit recovery tests.

### Changed
- **MCP Catalog (35 tools)**: the full catalog now contains 35 tools; the default advertised surface remains 11 and `kern_edit_symbol` is full-surface (also selectable via `KERN_MCP_PHASE=edit`). Docs, plugin surface pins, release scripts, and generated catalog/contract docs were aligned to 35.
- **Bounded PageRank Fusion**: seeded `PersonalizedPageRank` now walks a bounded bidirectional neighborhood (at most 512 nodes), keeping ranked-search PPR fusion proportional to the seed neighborhood instead of the whole repository.
- **Doctor `--fix` Polish**: `kern doctor --fix` is documented in the command help, reports when there is nothing to repair, and no longer piggybacks on `kern pack --fix`.

### Fixed
- **SCIP Binary Relationships**: the protobuf `SymbolInformation` decoder now reads `relationships` from field 4 (field 3 is documentation), so binary `.scip` inheritance edges import correctly; covered by a binary protobuf relationship fixture.
- **Windows Daemon Validation**: AF_UNIX daemon lifecycle, stale-socket recovery, idle exit, and autostart tests pass natively on Windows.
- **Release Manifest Drift**: `check-release-manifest.py` now also pins the npm package, Rust crate version, and Scoop/WinGet template URLs/placeholders; Homebrew Go toolchain pins remain checked.
- **Cross-OS & Security Gate Fixes**: fixed `CGO_ENABLED=0` build tags (`cgo && !notreesitter` / `notreesitter || !cgo`) across all 15 tree-sitter/stub files, replaced Windows lockfiles with kernel-released `LockFileEx`, implemented Windows process-tree kills (`taskkill /T /F /PID`), normalized `semcache` log namespaces from `log:` to NTFS-safe `log-`, registered `kern audit verify --strict` in the CLI dispatch table, fixed Windows `core.hooksPath` slashes (`filepath.ToSlash` + `sameHooksPath`), fixed `internal/brief` path separators and `internal/stats` file-handle close on error, and replaced the `rust/kern-accel/src/scanner.rs` test-fixture string that triggered `kern`'s own `hardcoded-secret` rule.
- **Test Build**: removed a duplicate `isolatedHome` helper from `internal/setup/remove_test.go` so the package compiles with `-tags sqlite,notreesitter`.

## [0.9.14] - 2026-11-23

### Added
- **Concise Read & Query Modes**: added opt-in `--mode concise|evidence|full` across read paths (`kern why`, `kern refs`, `kern probe`, and symbol exploration) with fast-path summary projection.
- **Governed Code-Mode Orchestration**: end-to-end task pipeline orchestration via `kern run` with task, workflow, risk classification, approval hooks, and capability resolution.
- **Enhanced MCP Surface**: direct core MCP tool surface (32 tools advertised) including `kern_apply`, `kern_arch`, `kern_evidence`, `kern_plan_context`, `kern_path`, `kern_heal`, and `kern_project_map`.
- **Fast Full-Surface Verification & Load Gates**: end-to-end reliability and chaos load test suites, race-safe recorders, and warm daemon reuse gates.
- **Clean Tool Management**: full two-phase `kern uninstall` (repo/wiring cleanup followed by prefix-scoped binary/PATH retirement) with `--prefix-only` and `--project-only` flags.

### Changed
- **Index & Graph Performance**: parallelized freshness index walks, persisted derived graph and export catalogs as sidecars, memoized catalog owner resolution, and zero-allocation edge sorting.
- **FTS5 Compaction**: automated SQLite full-text search compaction (`indexdb.OptimizeFTS`) and churn-budgeted delta compaction.
- **Default Posture Alignment**: updated exec posture defaults to ask/risk-assessment with resolvable approval tokens and single-command daemon sweeps.
- **Architecture Ratchet**: bidirectional ledger enforcement covering duplication, MCP layers, and evaluated agentic bounds; refined LOC baselines across core packages.

### Fixed
- **Call-Binding & Identity Resolution**: restored primary catalog declaration binding for Python/FastAPI unsourced call edges; disambiguated Rust `impl` identities and qualified cross-package call targets.
- **Audit & Governance Hygiene**: fixed audit chain replay to exclude zero-identity head stamps, deduped identical approval requests, and added stale-approval pruning.
- **Read & Guard Serving**: hardened read serving pipelines against un-governed command execution while running allow-verdict probes directly.
- **Doc & Tool Drift**: reconciled MCP schemas, unified configuration escape hatches, and updated CLI documentation parity across all commands.
