<div align="center">

# kern

### The local, deterministic code-intelligence engine for AI agents

**Index · Graph · Guard · Audit · Optimize — one self-contained CLI/MCP pair. Local-first, zero telemetry.**

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Language: Go](https://img.shields.io/badge/Language-Go_1.27+-blue.svg)](https://go.dev/)
[![Telemetry: None](https://img.shields.io/badge/Telemetry-None-brightgreen.svg)](docs/security/overview.md)
[![Network: Zero](https://img.shields.io/badge/Network-100%25_Offline-brightgreen.svg)](docs/security/overview.md)
[![opencode](https://img.shields.io/badge/opencode-supported-blueviolet.svg)](docs/installation.md)
[![Claude Code](https://img.shields.io/badge/Claude_Code-supported-blueviolet.svg)](docs/installation.md)
[![Cursor](https://img.shields.io/badge/Cursor-supported-blueviolet.svg)](docs/installation.md)
[![Codex](https://img.shields.io/badge/Codex-supported-blueviolet.svg)](docs/installation.md)
[![Gemini](https://img.shields.io/badge/Gemini-supported-blueviolet.svg)](docs/installation.md)
[![+9 more](https://img.shields.io/badge/%2B9_more_surfaces-blueviolet.svg)](docs/installation.md)

**18 Languages · 76 CLI Commands · 11 Default / 35 in full mode · Rust `kern-accel` Sidecar · 100% Local**

[Quickstart](#quickstart) ·
[Why kern](#why-kern) ·
[MCP](#mcp-surface) ·
[CLI](#cli-highlights) ·
[Security](#security) ·
[Docs](docs/index.md)

</div>

---

## Quickstart

Pick your install method (all 5 include `kern`, `kern-mcp`, and the required Rust `kern-accel` sidecar):

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/JayveerPrajapati/kern/main/install.sh | sh

# Windows PowerShell
powershell -ExecutionPolicy Bypass -c "irm https://raw.githubusercontent.com/JayveerPrajapati/kern/main/install.ps1 | iex"

# Zero-install MCP launcher
npx @jayveer-prajapati/kern-mcp

# Package managers
brew install JayveerPrajapati/tap/kern   # macOS / Linux
scoop install kern                       # Windows
winget install JayveerPrajapati.kern     # Windows
```

Index once, then ask your agent:

```bash
kern index .
```

> *What breaks if I change `Server.dispatch`?*

Agent wiring is **opt-in** — pass `--wire` (PowerShell `-Wire`) or run `kern setup --global`. Preview writes anytime with `kern setup --dry-run`. Full details in [docs/installation.md](docs/installation.md).

---

## Why kern

Naive agents read whole files and grep strings — burning tokens, missing indirect callers, and risking secret leaks. `kern` gives them a **deterministic, AST-backed symbol graph**:

| Selling point | What you get |
|---|---|
| **Sub-100 ms agent loop** | Warm `kern_context`, `kern_graph`, `kern_search`, and `kern_explore` return in ~35–75 ms; cached `kern_buddy` digests return in ~1 ms, with proactive idle session revocation & SQLite slim mode |
| **Rust `kern-accel` sidecar** | Required, co-installed `~3.7 MB` sidecar (`KERN_ACCEL=0` bypass): hot `vec_search` cache, parallel `dirty_files`/`search_text`/`sec_scan_prefilter`, `effect_propagate`, `blast_radius`, and `communities` |
| **Surgical context & blast radius** | Exact definitions, callers, callees, transitive impact, `?`-opaque polymorphic safety, and semantic snapshot diffs without whole-file dumps |
| **Polyglot verify & safe edits** | Unified `.kern/architecture.yaml` + `.kern/boundaries.json` effect boundaries, multi-ecosystem lint/CVE (`--no-cve`), LSP diagnostics, Tree-sitter post-edit syntax gate in `kern_edit_symbol`, and `KERN_MAX_DIAG_TOKENS` compression |
| **100% local & auditable** | Zero telemetry, automatic secret/PII masking, SQLite/FTS persistence, and a tamper-evident audit chain |
| **Ecosystem ready** | SCIP import (`kern index --scip`), opt-in LSP enrichment, `kern doctor --fix`, and `server.json` for MCP registries |

All benchmark numbers and protocols are labeled `measured`, `synthetic`, `self-reported`, or `illustrative` in [docs/benchmarks/overview.md](docs/benchmarks/overview.md).

---

## MCP surface

By default, `kern` advertises **11 direct tools** (all returning typed `structuredContent` + `outputSchema`):

| Tool | Purpose |
|---|---|
| **`kern_buddy`** | 1-turn onboarding digest (+ optional `task` focus) |
| **`kern_search`** | Ranked AST/hybrid symbol search |
| **`kern_explore`** | Symbol, callers, callees, and blast radius |
| **`kern_context`** | Minimal relevant source slice |
| **`kern_probe`** | Task-driven multi-symbol context bundle |
| **`kern_research`** | Read-only multi-symbol research |
| **`kern_impact`** | Transitive change impact and risk |
| **`kern_graph`** | One-hop call graph |
| **`kern_review`** | Diff review context |
| **`kern_verify`** | Unified build/test/security verification |
| **`kern_meta`** | Natural-language router (respects active policy) |

- Supports **`roots/list`**, multi-root federation, **`resources/*`**, and **`elicitation/create`**.
- `KERN_MCP_FULL=1` exposes all **35 tools**; `KERN_MCP_PHASE=explore|plan|edit|verify` filters by phase (e.g. `kern_edit_symbol`).
- See [docs/mcp/overview.md](docs/mcp/overview.md) and [docs/tool-catalog.md](docs/tool-catalog.md).

---

## CLI highlights

```bash
# Explore
kern explore <symbol>   # definition, callers, callees, blast radius
kern context <symbol>   # smallest useful source slice
kern search <query>     # ranked symbol search

# Ship safely
kern impact <symbol>    # transitive impact and risk
kern review             # review changes against the index
kern guard              # architecture boundary check

# Operate
kern doctor --fix       # diagnose and auto-repair index/wiring
kern optimize --kind prompt <file>  # deterministic prompt compaction
kern optimize --kind log <file>     # deterministic offline log compaction & compression
kern stats              # local token-saving stats
```

Full reference: [docs/cli-reference.md](docs/cli-reference.md).

---

## Security & ecosystem

- **Defaults:** no telemetry, no background network calls, no unapproved machine-wide writes, workspace-confined reads, approval-gated HIGH/CRITICAL exec, automatic PII/secret masking. See [docs/security/overview.md](docs/security/overview.md) and [SECURITY.md](SECURITY.md).
- **18 languages:** Go (`go/ast`), 13 tree-sitter grammars in the default build (Go, Python, JavaScript, TypeScript/TSX, C, C++, Java, Rust, Ruby, PHP, Shell, CSS, Dart), plus heuristic support for C#, HTML, Markdown, JSON, YAML. **74 frameworks** recognized.
- **14 agent surfaces:** opencode, Claude Code, Cursor, Codex, Gemini CLI, VS Code, Windsurf, Zed, Antigravity, GitHub Copilot, Continue, Qwen, Qoder, Kiro.
- **License:** [MIT](LICENSE) © 2026 Jayveer Prajapati.
