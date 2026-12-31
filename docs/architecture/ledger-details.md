# Architecture ledger — part 2: allowed deps

This file is the second half of the machine-read subsystem ledger that
`go test ./internal/architecture/` (TestArchitectureDocParity) parses.
Part 1 is [`ARCHITECTURE.md`](../../ARCHITECTURE.md): every subsystem's dir,
informational LOC baseline, and **cap** (the LOC drift gate). This part
carries the other enforcement half — each subsystem's **allowed deps**
column, copied verbatim from the single-file ledger. Change history lives
in `git log`, not in this file.

Both halves are parsed by the same test with the same row sanity:

- every row in ARCHITECTURE.md must have exactly one matching row here and
  vice versa (matched by the subsystem dir) — divergence fails;
- every kern-internal import of a subsystem must lie within its allowed deps
  ∪ its own subpackages — the import drift gate;
- every Go package directory under internal/, cmd/ and evaluate/ must be
  governed by a row — its own, or an ancestor's whose subtree measurement
  includes it. An ungoverned package dir fails the gate (the check that
  would have caught internal/duplication shipping rowless).

Each allowed-dep entry is a subtree root: `internal/foo` permits
`internal/foo/**`. Stdlib and third-party (e.g. build-tagged tree-sitter)
imports are always allowed; a subsystem's own subpackages are always allowed.

| subsystem | dir | allowed deps |
|---|---|---|
| `cmd/kern` | `cmd/kern` | `internal/agent` `internal/agents` `internal/agentwire` `internal/app` `internal/approvalcli` `internal/architecture` `internal/astrefs` `internal/apply` `internal/brief` `internal/budget` `internal/cache` `internal/calibrate` `internal/clietag` `internal/cliflags` `internal/cliout` `internal/code` `internal/commitmsg` `internal/config` `internal/context` `internal/contextcli` `internal/daemon` `internal/diff` `internal/docsearch` `internal/doctor` `internal/domain` `internal/enterprise` `internal/eval` `internal/eventbus` `internal/evidence` `internal/execution` `internal/fetch` `internal/fit` `internal/flight` `internal/fw` `internal/governance` `internal/govaudit` `internal/graphcli` `internal/guard` `internal/guardrule` `internal/guardrulecache` `internal/heal` `internal/hook` `internal/host` `internal/incident` `internal/index` `internal/intel` `internal/lenses` `internal/llm` `internal/lock` `internal/loop` `internal/lsp` `internal/lspbridge` `internal/mcp` `internal/mcp/exec` `internal/mcpcatalog` `internal/mcpcli` `internal/mcpclient` `internal/refscan` `internal/research` `internal/mcpguide` `internal/memory` `internal/metrics` `internal/mutation` `internal/optimize` `internal/ownership` `internal/pack` `internal/pii` `internal/precache` `internal/profiles` `internal/project` `internal/projectstate` `internal/prompt` `internal/refactor` `internal/relay` `internal/rename` `internal/repair` `internal/retrieval` `internal/reviewpack` `internal/runtime` `internal/sandbox` `internal/schema` `internal/script` `internal/sec` `internal/secscan` `internal/semcache` `internal/setup` `internal/setupundo` `internal/skills` `internal/stats` `internal/storage` `internal/strutil` `internal/swap` `internal/tasklife` `internal/terse` `internal/tokenize` `internal/tokstats` `internal/topology` `internal/transform` `internal/twin` `internal/typealias` `internal/validate` `internal/verdict` `internal/verification` `internal/version` `internal/verifycmd` `internal/whatif` `internal/diffgate`|
| `cmd/kern-mcp` | `cmd/kern-mcp` | `internal/accel` `internal/index` `internal/mcp` `internal/mcp/transport` `internal/optimize` `internal/version`|
| `internal/agent` | `internal/agent` | `internal/cache` `internal/context` `internal/domain` `internal/eventbus` `internal/governance` `internal/fsutil` `internal/llm` `internal/metrics` `internal/verdict` `internal/verification` `internal/whatif`|
| `internal/agents` | `internal/agents` | `internal/agent` `internal/config` `internal/domain` `internal/eventbus` `internal/governance`|
| `internal/agentwire` | `internal/agentwire` | `internal/configstrip` `internal/pluginhash` `internal/rulesblock` `internal/skills` `internal/strutil` `internal/version`|
| `internal/app` | `internal/app` | `internal/agent` `internal/agents` `internal/budget` `internal/cache` `internal/calibrate` `internal/coder` `internal/context` `internal/deployment` `internal/domain` `internal/eventbus` `internal/execution` `internal/flight` `internal/fsutil` `internal/graphcache` `internal/governance` `internal/govaudit` `internal/guard` `internal/incident` `internal/index` `internal/intel` `internal/learning` `internal/lenses` `internal/loop` `internal/memory` `internal/modernization` `internal/orgapprovals` `internal/planner` `internal/profiles` `internal/prprovider` `internal/runtime` `internal/storage` `internal/tasklife` `internal/tokenize` `internal/twin` `internal/verdict` `internal/verification` `internal/whatif`|
| `internal/apply` | `internal/apply` | `internal/fsutil` `internal/refactor` |
| `internal/approvalcli` | `internal/approvalcli` | `internal/app` `internal/approvalkeycli` `internal/approvalqueue` `internal/approvalsign` `internal/cliflags` `internal/cliout` `internal/context` `internal/domain` `internal/governance` `internal/govaudit` `internal/memory` `internal/storage` `internal/tasklife`|
| `internal/approvalkeycli` | `internal/approvalkeycli` | `internal/approvalsign` `internal/cliflags` `internal/governance`|
| `internal/approvalqueue` | `internal/approvalqueue` | `internal/governance`|
| `internal/approvalsign` | `internal/approvalsign` | `internal/domain`|
| `internal/accel` | `internal/accel` | `internal/version` |
| `internal/architecture` | `internal/architecture` | `internal/accel` `internal/index` `internal/domain` `internal/intel` `internal/guard` `internal/diffgate`|
| `internal/asttypes` | `internal/asttypes` | |
| `internal/astrefs` | `internal/astrefs` | `internal/index` `internal/indexmem` `internal/refscan` |
| `internal/auditdiag` | `internal/auditdiag` | |
| `internal/auditrot` | `internal/auditrot` | |
| `internal/brief` | `internal/brief` | `internal/clip` `internal/code` `internal/domain` `internal/index` `internal/intel` `internal/memory` `internal/stats` `internal/topology`|
| `internal/budget` | `internal/budget` | `internal/code` `internal/tokenize`|
| `internal/cache` | `internal/cache` | `internal/config` `internal/flock`|
| `internal/calibrate` | `internal/calibrate` | `internal/fsutil` `internal/index` `internal/intel` `internal/version`|
| `internal/calleefilter` | `internal/calleefilter` | |
| `internal/ci` | `internal/ci` | |
| `internal/claims` | `internal/claims` | `internal/app` `internal/astrefs` `internal/classparity` `internal/eventbus` `internal/governance` `internal/govaudit` `internal/index` `internal/intel` `internal/mcpcatalog` `internal/refscan` `internal/storage` `internal/tasklife` `internal/verdict` `internal/verification`|
| `internal/classparity` | `internal/classparity` | `internal/execclassify` `internal/guardrule`|
| `internal/clietag` | `internal/clietag` | `internal/index` `internal/mcp/etag` `internal/mcp/provenance` `internal/mcpcatalog`|
| `internal/cliflags` | `internal/cliflags` | |
| `internal/clip` | `internal/clip` | |
| `internal/clihints` | `internal/clihints` | `internal/cliout` `internal/index` `internal/intel`|
| `internal/cliout` | `internal/cliout` | `internal/strutil`|
| `internal/code` | `internal/code` | `internal/cache` `internal/filecache` `internal/fsutil` `internal/ignore`|
| `internal/coder` | `internal/coder` | `internal/agent` `internal/agents` `internal/llm` `internal/metrics` `internal/pii` `internal/tokenize` `internal/verdict` `internal/verification`|
| `internal/commitmsg` | `internal/commitmsg` | `internal/cliflags` `internal/code`|
| `internal/compress` | `internal/compress` | `internal/semcache` `internal/terse`|
| `internal/configstrip` | `internal/configstrip` | |
| `internal/config` | `internal/config` | |
| `internal/context` | `internal/context` | `internal/budget` `internal/config` `internal/domain` `internal/eventbus` `internal/evidence` `internal/governance` `internal/guard` `internal/index` `internal/intel` `internal/lenses` `internal/memory` `internal/metrics` `internal/runtime` `internal/skills` `internal/tokenize` `internal/whatif`|
| `internal/contextcli` | `internal/contextcli` | `internal/classparity` `internal/clietag` `internal/clihints` `internal/cliflags` `internal/cliout` `internal/code` `internal/context` `internal/domain` `internal/eventbus` `internal/execclassify` `internal/governance` `internal/guard` `internal/guardhook` `internal/guardpause` `internal/guardpaths` `internal/guardrule` `internal/index` `internal/intel` `internal/lenses` `internal/lock` `internal/profiles` `internal/relay` `internal/strutil` `internal/tokenize` `internal/topology` `internal/version`|
| `internal/daemon` | `internal/daemon` | |
| `internal/deployment` | `internal/deployment` | `internal/config` `internal/execshell`|
| `internal/diff` | `internal/diff` | `internal/index`|
| `internal/docbudget` | `internal/docbudget` | |
| `internal/diffgate` | `internal/diffgate` | `internal/docbudget` `internal/secscan`|
| `internal/docsearch` | `internal/docsearch` | `internal/cache` `internal/index`|
| `internal/diagnostics/repolaunch` | `internal/diagnostics/repolaunch` | |
| `internal/doctor` | `internal/doctor` | `internal/accel` `internal/agentwire` `internal/auditdiag` `internal/daemon` `internal/cache` `internal/diagnostics/repolaunch` `internal/guardpause` `internal/guardstats` `internal/index` `internal/indexdb` `internal/intel` `internal/llm` `internal/metrics` `internal/projectstate` `internal/runtime` `internal/script` `internal/setup` `internal/stats` `internal/version`|
| `internal/guardstats` | `internal/guardstats` | |
| `internal/domain` | `internal/domain` | `internal/index` `internal/sec` `internal/secscan` |
| `internal/duplication` | `internal/duplication` | |
| `internal/eval` | `internal/eval` | `internal/budget` `internal/llm` `internal/tokenize`|
| `internal/eventbus` | `internal/eventbus` | |
| `internal/evidence` | `internal/evidence` | `internal/domain` `internal/governance` `internal/govaudit` `internal/index` `internal/sec` `internal/secscan` `internal/storage`|
| `internal/execution` | `internal/execution` | `internal/cliflags` `internal/cliout` `internal/diff` `internal/governance` `internal/ignore` `internal/index` `internal/metrics` `internal/optimize` `internal/pii` `internal/sandbox` `internal/script` `internal/strutil` `internal/validate`|
| `internal/execapproval` | `internal/execapproval` | `internal/domain`|
| `internal/execclassify` | `internal/execclassify` | `internal/destrules` `internal/destructive` `internal/execinterp` `internal/execwin` |
| `internal/execinterp` | `internal/execinterp` | |
| `internal/execshell` | `internal/execshell` | |
| `internal/execwin` | `internal/execwin` | |
| `internal/fetch` | `internal/fetch` | |
| `internal/filecache` | `internal/filecache` | |
| `internal/fit` | `internal/fit` | `internal/code` `internal/index` `internal/tokenize`|
| `internal/flight` | `internal/flight` | `internal/storage`|
| `internal/flock` | `internal/flock` | |
| `internal/fsutil` | `internal/fsutil` | |
| `internal/fw` | `internal/fw` | `internal/ignore` `internal/index`|
| `internal/explorebudget` | `internal/explorebudget` | `internal/budget` `internal/calleefilter` `internal/intel` `internal/tokenize`|
| `internal/gitrun` | `internal/gitrun` | |
| `internal/graphcache` | `internal/graphcache` | |
| `internal/destructive` | `internal/destructive` | |
| `internal/gitblocks` | `internal/gitblocks` | `internal/strutil`|
| `internal/governance` | `internal/governance` | `internal/cache` `internal/config` `internal/auditrot` `internal/approvalsign` `internal/domain` `internal/eventbus` `internal/execclassify` `internal/execapproval` `internal/flock` `internal/govaudit` `internal/guardrule` `internal/index` `internal/merkle` `internal/metrics` `internal/storage`|
| `internal/govaudit` | `internal/govaudit` | `internal/auditdiag` `internal/auditrot` `internal/domain` `internal/flock` `internal/merkle` `internal/storage`|
| `internal/govtoken` | `internal/govtoken` | `internal/governance`|
| `internal/graphcli` | `internal/graphcli` | `internal/app` `internal/cache` `internal/clietag` `internal/clihints` `internal/cliflags` `internal/cliout` `internal/context` `internal/doctor` `internal/explorebudget` `internal/grepscope` `internal/index` `internal/mermaid` `internal/intel` `internal/llm` `internal/precache` `internal/project` `internal/research` `internal/strutil` `internal/topology` `internal/twin` `internal/version`|
| `internal/guard` | `internal/guard` | `internal/domain` `internal/eventbus` `internal/index` `internal/intel`|
| `internal/guardrule` | `internal/guardrule` | `internal/execclassify` `internal/guardpaths` `internal/guardread` `internal/inplaceedit`|
| `internal/guardrulecache` | `internal/guardrulecache` | `internal/guardrule`|
| `internal/guardread` | `internal/guardread` | `internal/execclassify` `internal/grepscope` `internal/guardpaths`|
| `internal/inplaceedit` | `internal/inplaceedit` | `internal/execclassify` `internal/guardpaths`|
| `internal/grepscope` | `internal/grepscope` | |
| `internal/guardpause` | `internal/guardpause` | `internal/flock` |
| `internal/guardhook` | `internal/guardhook` | `internal/governance` `internal/guardpaths` `internal/guardpause` `internal/guardrule` `internal/guardrulecache` `internal/guardserve` `internal/guardtelemetry` `internal/projectstate` `internal/toolkind`|
| `internal/guardtelemetry` | `internal/guardtelemetry` | `internal/projectstate`|
| `internal/guardserve` | `internal/guardserve` | `internal/guardrule`|
| `internal/guardpaths` | `internal/guardpaths` | `internal/execclassify`|
| `internal/heal` | `internal/heal` | `internal/cliflags` `internal/diff` `internal/incident` `internal/index` `internal/intel` `internal/llm` `internal/sandbox` `internal/validate`|
| `internal/hook` | `internal/hook` | `internal/cliflags` `internal/memory` `internal/optimize` `internal/setup`|
| `internal/host` | `internal/host` | `internal/budget` `internal/domain`|
| `internal/ignore` | `internal/ignore` | |
| `internal/incident` | `internal/incident` | `internal/cache` `internal/domain` `internal/eventbus` `internal/evidence` `internal/execution` `internal/fsutil` `internal/governance` `internal/index` `internal/intel` `internal/memory` `internal/metrics` `internal/prprovider` `internal/runtime` `internal/verdict` `internal/verification`|
| `internal/index` | `internal/index` | `internal/accel` `internal/asttypes` `internal/cache` `internal/calleefilter` `internal/filecache` `internal/fsutil` `internal/graphcache` `internal/ignore` `internal/clip` `internal/indexdb` `internal/indexmem` `internal/indexwatch` `internal/langparse` `internal/lock` `internal/metrics` `internal/saferoot` `internal/tokenize` `internal/tokstats`|
| `internal/indexmem` | `internal/indexmem` | |
| `internal/indexwatch` | `internal/indexwatch` | `internal/cache` `internal/ignore` `internal/langparse` |
| `internal/destrules` | `internal/destrules` | |
| `internal/indexdb` | `internal/indexdb` | `internal/accel` |
| `internal/integration` | `internal/integration` | |
| `internal/intel` | `internal/intel` | `internal/accel` `internal/astrefs` `internal/budget` `internal/cache` `internal/calleefilter` `internal/code` `internal/domain` `internal/eventbus` `internal/index` `internal/langparse` `internal/qualify` `internal/refscan` `internal/tokenize` `internal/tokstats` `internal/topology` `internal/typealias`|
| `internal/research` | `internal/research` | `internal/budget` `internal/index` `internal/intel` `internal/tokenize`|
| `internal/learnclaim` | `internal/learnclaim` | `internal/domain`|
| `internal/learning` | `internal/learning` | `internal/cache` `internal/domain` `internal/learnclaim` `internal/memory`|
| `internal/lenses` | `internal/lenses` | `internal/domain`|
| `internal/licensescan` | `internal/licensescan` | `internal/fsutil`|
| `internal/langparse` | `internal/langparse` | `internal/asttypes` `internal/calleefilter`|
| `internal/llm` | `internal/llm` | `internal/accel` `internal/config`|
| `internal/lock` | `internal/lock` | `internal/flock`|
| `internal/loop` | `internal/loop` | `internal/coder` `internal/deployment` `internal/domain` `internal/eventbus` `internal/execution` `internal/flight` `internal/governance` `internal/incident` `internal/learning` `internal/memory` `internal/planner` `internal/runtime` `internal/verdict` `internal/verification`|
| `internal/lspbridge` | `internal/lspbridge` | `internal/fsutil` |
| `internal/mcp` | `internal/mcp` | `internal/accel` `internal/agent` `internal/app` `internal/apply` `internal/brief` `internal/budget` `internal/cache` `internal/clip` `internal/cliflags` `internal/code` `internal/config` `internal/context` `internal/diff` `internal/docsearch` `internal/domain` `internal/explorebudget` `internal/enterprise` `internal/evidence` `internal/execshell` `internal/execution` `internal/fetch` `internal/fit` `internal/flight` `internal/fsutil` `internal/fw` `internal/governance` `internal/govaudit` `internal/govrbac` `internal/govtoken` `internal/guard` `internal/heal` `internal/incident` `internal/index` `internal/indexdb` `internal/intel` `internal/lenses` `internal/llm` `internal/lock` `internal/loop` `internal/lspbridge` `internal/mcp/apply` `internal/mcp/bridge` `internal/mcp/compose` `internal/mcp/context` `internal/mcp/contextwatch` `internal/mcp/crossrepo` `internal/mcp/doc` `internal/mcp/envelope` `internal/mcp/evidence` `internal/mcp/exec` `internal/mcp/explain` `internal/mcp/fingerprint` `internal/mcp/flight` `internal/mcp/gov` `internal/mcp/governance` `internal/mcp/graph` `internal/mcp/health` `internal/mcp/highlevel` `internal/mcp/lsp` `internal/mcp/mcpargs` `internal/mcp/memory` `internal/mcp/merge` `internal/mcp/mutation` `internal/mcp/optimize` `internal/mcp/orchestrate` `internal/mcp/org` `internal/orgapprovals` `internal/mcp/planner` `internal/mcp/policydsl` `internal/mcp/preedit` `internal/mcp/prompt` `internal/mcp/prose` `internal/mcp/provenance` `internal/mcp/rbac` `internal/mcp/refactor` `internal/mcp/retrieve` `internal/mcp/research` `internal/mcp/review` `internal/mcp/root` `internal/mcp/runtime` `internal/mcp/security` `internal/mcp/skill` `internal/mcp/stream` `internal/mcp/synthtest` `internal/mcp/toolsurface` `internal/mcp/transform` `internal/mcp/transport` `internal/mcp/watcher` `internal/mcp/verifyorchestration` `internal/mcpcatalog` `internal/mcpmeta` `internal/mcpclient` `internal/mcpgate` `internal/mcpguide` `internal/mcphints` `internal/mcpserve` `internal/serveoutput` `internal/memory` `internal/metaroute` `internal/metrics` `internal/mutation` `internal/optimize` `internal/pack` `internal/pii` `internal/policy` `internal/precache` `internal/profiles` `internal/project` `internal/prompt` `internal/research` `internal/refactor` `internal/relay` `internal/rename` `internal/repair` `internal/retrieval` `internal/runtime` `internal/sandbox` `internal/schema` `internal/script` `internal/sec` `internal/secscan` `internal/semcache` `internal/servedledger` `internal/session` `internal/skills` `internal/stats` `internal/storage` `internal/strutil` `internal/swap` `internal/synthtest` `internal/tasklife` `internal/terse` `internal/tokenize` `internal/topology` `internal/transform` `internal/twin` `internal/validate` `internal/verdict` `internal/verification` `internal/version` `internal/verifycmd` `internal/whatif`|
| `internal/mcp/apply` | `internal/mcp/apply` | `internal/apply` `internal/mcp/mcpargs` `internal/mcp/root` `internal/refactor`|
| `internal/mcp/bridge` | `internal/mcp/bridge` | `internal/mcp/mcpargs` `internal/mcp/root` `internal/mcpclient`|
| `internal/mcp/compose` | `internal/mcp/compose` | `internal/cliflags` `internal/mcp/mcpargs`|
| `internal/mcp/context` | `internal/mcp/context` | `internal/accel` `internal/brief` `internal/code` `internal/context` `internal/fit` `internal/fsutil` `internal/clip` `internal/index` `internal/intel` `internal/mcp/mcpargs` `internal/pack` `internal/verification`|
| `internal/mcp/contextwatch` | `internal/mcp/contextwatch` | `internal/cliflags` `internal/tokenize`|
| `internal/mcp/crossrepo` | `internal/mcp/crossrepo` | `internal/intel`|
| `internal/mcp/doc` | `internal/mcp/doc` | `internal/cache` `internal/docsearch` `internal/fetch` `internal/index` `internal/intel` `internal/llm` `internal/mcp/gov` `internal/mcp/mcpargs` `internal/precache` `internal/strutil`|
| `internal/mcp/envelope` | `internal/mcp/envelope` | `internal/app` `internal/budget` `internal/context` `internal/domain` `internal/index` `internal/mcp/mcpargs` `internal/tokenize`|
| `internal/mcp/etag` | `internal/mcp/etag` | |
| `internal/mcp/evidence` | `internal/mcp/evidence` | `internal/cliflags` `internal/evidence` `internal/fetch` `internal/fsutil` `internal/governance` `internal/govaudit` `internal/index` `internal/mcp/mcpargs` `internal/mcp/root` `internal/pii` `internal/storage`|
| `internal/mcp/exec` | `internal/mcp/exec` | `internal/diff` `internal/execution` `internal/fsutil` `internal/governance` `internal/heal` `internal/incident` `internal/index` `internal/mcp/mcpargs` `internal/mcp/root` `internal/optimize` `internal/pii` `internal/sandbox` `internal/script` `internal/strutil` `internal/validate`|
| `internal/mcp/explain` | `internal/mcp/explain` | `internal/index` `internal/intel`|
| `internal/mcp/fingerprint` | `internal/mcp/fingerprint` | `internal/governance` `internal/govaudit` `internal/mcp/mcpargs`|
| `internal/mcp/flight` | `internal/mcp/flight` | `internal/flight` `internal/mcp/mcpargs` `internal/mcp/root`|
| `internal/mcp/gov` | `internal/mcp/gov` | `internal/domain` `internal/governance` `internal/govtoken` `internal/index` `internal/mcp/mcpargs` `internal/mcp/provenance`|
| `internal/mcp/governance` | `internal/mcp/governance` | `internal/governance` `internal/govtoken` `internal/index` `internal/intel` `internal/lock` `internal/mcp/gov` `internal/mcp/mcpargs` `internal/mcp/provenance` `internal/mcp/root` `internal/rename`|
| `internal/mcp/graph` | `internal/mcp/graph` | `internal/budget` `internal/context` `internal/explorebudget` `internal/fw` `internal/index` `internal/intel` `internal/lenses` `internal/llm` `internal/mcp/gov` `internal/mcp/lsp` `internal/mcp/mcpargs` `internal/mcp/provenance` `internal/profiles` `internal/project` `internal/retrieval` `internal/topology` `internal/twin`|
| `internal/mcp/research` | `internal/mcp/research` | `internal/index` `internal/intel` `internal/research` `internal/mcp/gov` `internal/mcp/mcpargs` `internal/mcp/provenance`|
| `internal/mcp/health` | `internal/mcp/health` | `internal/index` `internal/mcp/mcpargs` `internal/metrics`|
| `internal/mcp/highlevel` | `internal/mcp/highlevel` | `internal/agent` `internal/app` `internal/domain` `internal/governance` `internal/govaudit` `internal/intel` `internal/llm` `internal/loop` `internal/mcpcatalog` `internal/mcp/mcpargs` `internal/mcp/root` `internal/mcp/toolsurface` `internal/mcp/verifyorchestration` `internal/metrics` `internal/pii` `internal/profiles` `internal/runtime` `internal/tasklife` `internal/verdict` `internal/verification` `internal/whatif`|
| `internal/mcp/lsp` | `internal/mcp/lsp` | `internal/lspbridge` `internal/mcp/mcpargs` `internal/mcp/root`|
| `internal/mcp/mcpargs` | `internal/mcp/mcpargs` | |
| `internal/mcp/memory` | `internal/mcp/memory` | `internal/mcp/mcpargs` `internal/mcp/root` `internal/memory`|
| `internal/mcp/merge` | `internal/mcp/merge` | `internal/cliflags` `internal/diff` `internal/fsutil` `internal/index` `internal/intel` `internal/mcp/mcpargs` `internal/mcp/root`|
| `internal/mcp/mutation` | `internal/mcp/mutation` | `internal/governance` `internal/mcp/mcpargs` `internal/mcp/root` `internal/mutation`|
| `internal/mcp/optimize` | `internal/mcp/optimize` | `internal/budget` `internal/mcp/mcpargs` `internal/mcp/root` `internal/optimize` `internal/semcache` `internal/strutil` `internal/swap` `internal/terse` `internal/tokenize`|
| `internal/mcp/orchestrate` | `internal/mcp/orchestrate` | `internal/app` `internal/context` `internal/mcp/mcpargs`|
| `internal/mcp/planner` | `internal/mcp/planner` | `internal/app` `internal/context` `internal/mcp/mcpargs`|
| `internal/mcp/policydsl` | `internal/mcp/policydsl` | `internal/intel` `internal/mcp/mcpargs` `internal/mcp/root` `internal/policy`|
| `internal/mcp/preedit` | `internal/mcp/preedit` | `internal/cliflags` `internal/index` `internal/intel` `internal/guard`|
| `internal/mcp/prompt` | `internal/mcp/prompt` | `internal/cliflags` `internal/code` `internal/mcp/mcpargs` `internal/mcp/root` `internal/memory` `internal/prompt`|
| `internal/mcp/prose` | `internal/mcp/prose` | `internal/index`|
| `internal/mcp/provenance` | `internal/mcp/provenance` | `internal/governance` `internal/index`|
| `internal/mcp/refactor` | `internal/mcp/refactor` | `internal/governance` `internal/mcp/mcpargs` `internal/mcp/root` `internal/refactor`|
| `internal/mcp/retrieve` | `internal/mcp/retrieve` | `internal/index` `internal/mcp/graph` `internal/mcp/gov` `internal/mcp/mcpargs` `internal/mcp/provenance` `internal/retrieval`|
| `internal/mcp/review` | `internal/mcp/review` | `internal/index` `internal/intel` `internal/lenses` `internal/mcp/mcpargs` `internal/profiles` `internal/runtime` `internal/topology`|
| `internal/mcp/root` | `internal/mcp/root` | `internal/indexdb`|
| `internal/mcp/runtime` | `internal/mcp/runtime` | `internal/domain` `internal/index` `internal/mcp/mcpargs` `internal/mcp/root` `internal/runtime`|
| `internal/mcp/security` | `internal/mcp/security` | `internal/mcp/mcpargs` `internal/pii`|
| `internal/mcp/skill` | `internal/mcp/skill` | `internal/mcp/mcpargs` `internal/mcp/root` `internal/skills`|
| `internal/mcp/stream` | `internal/mcp/stream` | `internal/mcp/mcpargs`|
| `internal/mcp/synthtest` | `internal/mcp/synthtest` | `internal/index` `internal/mcp/mcpargs` `internal/mcp/root` `internal/sec` `internal/secscan` `internal/synthtest`|
| `internal/mcp/toolsurface` | `internal/mcp/toolsurface` | `internal/mcpcatalog`|
| `internal/mcp/transform` | `internal/mcp/transform` | `internal/cliflags` `internal/index` `internal/mcp/mcpargs` `internal/mcp/root` `internal/transform`|
| `internal/mcp/transport` | `internal/mcp/transport` | |
| `internal/mcp/watcher` | `internal/mcp/watcher` | `internal/index`|
| `internal/mcp/verifyorchestration` | `internal/mcp/verifyorchestration` | `internal/index` `internal/verdict`|
| `internal/mcpcatalog` | `internal/mcpcatalog` | `internal/diffgate`|
| `internal/mcpcli` | `internal/mcpcli` | `internal/cliflags` `internal/index` `internal/mcp/compose` `internal/mcp/contextwatch` `internal/mcp/evidence` `internal/mcp/merge` `internal/mcp/preedit` `internal/mcp/prompt` `internal/mcp/transform`|
| `internal/mcpmeta` | `internal/mcpmeta` | `internal/mcpcatalog` `internal/mcp/mcpargs` `internal/metaroute`|
| `internal/mcpclient` | `internal/mcpclient` | |
| `internal/mcpgate` | `internal/mcpgate` | `internal/config` `internal/domain` `internal/governance`|
| `internal/mcpguide` | `internal/mcpguide` | |
| `internal/mcphints` | `internal/mcphints` | |
| `internal/mcpserve` | `internal/mcpserve` | `internal/config` `internal/serveoutput` `internal/tokenize` |
| `internal/serveoutput` | `internal/serveoutput` | `internal/mcp/mcpargs` `internal/mcp/toolsurface` `internal/optimize` `internal/stats` `internal/tokenize` |
| `internal/memory` | `internal/memory` | `internal/cache` `internal/domain` `internal/fsutil` `internal/metrics` `internal/storage`|
| `internal/mermaid` | `internal/mermaid` | `internal/index` |
| `internal/merkle` | `internal/merkle` | |
| `internal/metaroute` | `internal/metaroute` | `internal/mcpcatalog` `internal/skills`|
| `internal/metrics` | `internal/metrics` | |
| `internal/modernization` | `internal/modernization` | `internal/index` `internal/intel` `internal/topology`|
| `internal/mutation` | `internal/mutation` | `internal/execution` `internal/fsutil`|
| `internal/optimize` | `internal/optimize` | `internal/cache` `internal/compress` `internal/config` `internal/llm` `internal/memory` `internal/pii` `internal/semcache` `internal/stats` `internal/tokenize`|
| `internal/ownership` | `internal/ownership` | |
| `internal/pack` | `internal/pack` | `internal/budget` `internal/code` `internal/ignore` `internal/index` `internal/sec` `internal/secscan` `internal/tokenize`|
| `internal/pii` | `internal/pii` | `internal/accel` |
| `internal/planner` | `internal/planner` | `internal/agent` `internal/agents` `internal/llm` `internal/pii`|
| `internal/policy` | `internal/policy` | |
| `internal/pluginhash` | `internal/pluginhash` | |
| `internal/precache` | `internal/precache` | `internal/brief` `internal/cache` `internal/code` `internal/docsearch` `internal/index` `internal/langparse` `internal/semcache`|
| `internal/processgroup` | `internal/processgroup` | |
| `internal/profiles` | `internal/profiles` | `internal/terse` `internal/tokenize`|
| `internal/project` | `internal/project` | `internal/index` `internal/intel` `internal/stats` `internal/topology`|
| `internal/projectstate` | `internal/projectstate` | `internal/configstrip` |
| `internal/prompt` | `internal/prompt` | |
| `internal/prprovider` | `internal/prprovider` | |
| `internal/qualify` | `internal/qualify` | `internal/index`|
| `internal/relay` | `internal/relay` | `internal/eventbus`|
| `internal/rename` | `internal/rename` | `internal/filecache` `internal/index`|
| `internal/refactor` | `internal/refactor` | `internal/diff` `internal/fsutil`|
| `internal/refscan` | `internal/refscan` | `internal/code` `internal/index`|
| `internal/repair` | `internal/repair` | |
| `internal/retrieval` | `internal/retrieval` | `internal/budget` `internal/context` `internal/evidence` `internal/index` `internal/intel` `internal/tokenize`|
| `internal/rulesblock` | `internal/rulesblock` | |
| `internal/runtime` | `internal/runtime` | `internal/config` `internal/domain`|
| `internal/saferoot` | `internal/saferoot` | |
| `internal/sandbox` | `internal/sandbox` | `internal/cliflags` `internal/cliout` `internal/fsutil` `internal/governance` `internal/index` `internal/intel` `internal/processgroup`|
| `internal/sandbox/landlock` | `internal/sandbox/landlock` | |
| `internal/schema` | `internal/schema` | |
| `internal/script` | `internal/script` | `internal/governance` `internal/processgroup`|
| `internal/sdk` | `internal/sdk` | `internal/domain` `internal/mcp` `internal/mcpcatalog`|
| `internal/sec` | `internal/sec` | `internal/index` `internal/pii` `internal/secscan`|
| `internal/secscan` | `internal/secscan` | `internal/accel` `internal/ignore` `internal/index` `internal/langparse` `internal/pii`|
| `internal/semcache` | `internal/semcache` | `internal/cache`|
| `internal/servedledger` | `internal/servedledger` | |
| `internal/session` | `internal/session` | `internal/project`|
| `internal/setup` | `internal/setup` | `internal/agentwire` `internal/cliflags` `internal/configstrip` `internal/gitblocks` `internal/mcp/toolsurface` `internal/mcpcatalog` `internal/projectstate` `internal/skills` `internal/strutil` `internal/version`|
| `internal/setupundo` | `internal/setupundo` | `internal/agentwire` `internal/cache` `internal/cliflags` `internal/configstrip` `internal/gitblocks` `internal/setup` `internal/skills` `internal/strutil`|
| `internal/skills` | `internal/skills` | `internal/governance`|
| `internal/stats` | `internal/stats` | `internal/cache` `internal/context`|
| `internal/storage` | `internal/storage` | |
| `internal/strutil` | `internal/strutil` | |
| `internal/swap` | `internal/swap` | `internal/budget` `internal/code` `internal/tokenize`|
| `internal/tasklife` | `internal/tasklife` | `internal/agent` `internal/astrefs` `internal/agents` `internal/cache` `internal/calibrate` `internal/coder` `internal/context` `internal/deployment` `internal/domain` `internal/eventbus` `internal/execution` `internal/flight` `internal/fsutil` `internal/governance` `internal/govaudit` `internal/incident` `internal/index` `internal/intel` `internal/learning` `internal/lenses` `internal/loop` `internal/mcpcatalog` `internal/memory` `internal/metrics` `internal/modernization` `internal/orgapprovals` `internal/planner` `internal/prprovider` `internal/qualify` `internal/refscan` `internal/runtime` `internal/storage` `internal/twin` `internal/typealias` `internal/typeimpact` `internal/verdict` `internal/verification` `internal/whatif`|
| `internal/synthtest` | `internal/synthtest` | `internal/diff` `internal/fsutil` `internal/index` `internal/intel`|
| `internal/terse` | `internal/terse` | `internal/tokenize`|
| `internal/testfixture` | `internal/testfixture` | |
| `internal/toolkind` | `internal/toolkind` | |
| `internal/tokenize` | `internal/tokenize` | `internal/config`|
| `internal/tokstats` | `internal/tokstats` | `internal/tokenize`|
| `internal/topology` | `internal/topology` | `internal/code` `internal/index`|
| `internal/transform` | `internal/transform` | `internal/diff` `internal/fsutil` `internal/index`|
| `internal/typealias` | `internal/typealias` | `internal/astrefs` `internal/index` `internal/refscan` |
| `internal/typeimpact` | `internal/typeimpact` | `internal/index` `internal/typealias` |
| `internal/twin` | `internal/twin` | `internal/domain` `internal/index` `internal/intel` `internal/runtime` `internal/twinindex`|
| `internal/twinindex` | `internal/twinindex` | `internal/domain` `internal/index` `internal/intel` `internal/twin`|
| `internal/validate` | `internal/validate` | `internal/index` `internal/processgroup`|
| `internal/verdict` | `internal/verdict` | `internal/domain`|
| `internal/verifycmd` | `internal/verifycmd` | `internal/app` `internal/claims` `internal/cliflags` `internal/cliout` `internal/compress` `internal/config` `internal/eval` `internal/execshell` `internal/governance` `internal/govaudit` `internal/index` `internal/mcp/mcpargs` `internal/mcpcatalog` `internal/metrics` `internal/optimize` `internal/skills` `internal/storage` `internal/tasklife` `internal/verdict` `internal/verification` `internal/version` `internal/gitrun`|
| `internal/verification` | `internal/verification` | `internal/architecture` `internal/auditdiag` `internal/budget` `internal/calibrate` `internal/ci` `internal/config` `internal/context` `internal/domain` `internal/eval` `internal/eventbus` `internal/evidence` `internal/fsutil` `internal/governance` `internal/guard` `internal/host` `internal/index` `internal/intel` `internal/langparse` `internal/licensescan` `internal/lspbridge` `internal/memory` `internal/metrics` `internal/retrieval` `internal/sandbox` `internal/secscan` `internal/tokenize` `internal/validate` `internal/verdict` `internal/version` `internal/gitrun` `internal/duplication`|
| `internal/version` | `internal/version` | |
| `internal/webhook` | `internal/webhook` | `internal/eventbus`|
| `internal/whatif` | `internal/whatif` | `internal/domain` `internal/evidence` `internal/index` `internal/intel`|
| `evaluate/agentic` | `evaluate/agentic` |  `evaluate/agentbench`|
| `evaluate/agentbench` | `evaluate/agentbench` | |
| `evaluate/bench` | `evaluate/bench` | `internal/budget` `internal/docsearch` `internal/optimize` `internal/terse` `internal/tokenize`|
| `evaluate/calibration` | `evaluate/calibration` | `internal/calibrate`|

