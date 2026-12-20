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

**18 Languages · 76 CLI Commands · 11 Default / 35 in full mode · Optional Rust `kern-accel` · 100% Local**

[Quickstart](#quickstart) ·
[Why kern](#why-kern) ·
[MCP](#mcp-surface) ·
[CLI](#cli-highlights) ·
[Security](#security) ·
[Docs](docs/index.md)

</div>

---

## Quickstart

Pick your install method (all 5 include `kern`, `kern-mcp`, and the optional Rust `kern-accel` sidecar):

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
| **Sub-100 ms agent loop** | Warm `kern_context`, `kern_graph`, `kern_search`, and `kern_explore` return in ~35–75 ms; native Windows & Unix daemons keep queries fast |
| **Optional Rust `kern-accel`** | Bundled `3.4 MB` sidecar: AVX2 vector search, **53× faster** Aho-Corasick secret prefilter, offline 256-dim embeddings — auto-fallback to pure Go |
| **Surgical context & blast radius** | Exact definitions, callers, callees, transitive impact, and covering tests without whole-file dumps |
| **Safe editing & governance** | Risk-gated execution, workspace confinement, approval gates, and syntax-checked `kern_edit_symbol` |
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
kern optimize --kind log <file>   # deterministic offline log compaction
kern stats              # local token-saving stats
```

Full reference: [docs/cli-reference.md](docs/cli-reference.md).

---

## Security & ecosystem

- **Defaults:** no telemetry, no background network calls, no unapproved machine-wide writes, workspace-confined reads, approval-gated HIGH/CRITICAL exec, automatic PII/secret masking. See [docs/security/overview.md](docs/security/overview.md) and [SECURITY.md](SECURITY.md).
- **18 languages:** Go (`go/ast`), plus 12 tree-sitter grammars in the default build (Java, Python, JS, TS, Rust, C, C++, C#, Ruby, PHP, Shell, Dart) and CSS, HTML, Markdown, JSON, YAML. **74 frameworks** recognized.
- **14 agent surfaces:** opencode, Claude Code, Cursor, Codex, Gemini CLI, VS Code, Windsurf, Zed, Antigravity, GitHub Copilot, Continue, Qwen, Qoder, Kiro.
- **License:** [MIT](LICENSE) © 2026 Jayveer Prajapati.
