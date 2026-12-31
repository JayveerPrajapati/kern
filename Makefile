BIN := bin
# Default VERSION to the repo HEAD short hash so every `make build` produces
# a parity-checkable binary (north-star NS-7); an explicit VERSION (release
# tag) overrides it. Both the legacy main.version and the shared
# internal/version.Version are stamped.
VERSION ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
# -trimpath (a go-build flag, not an ld flag) keeps build-machine paths out
# of the binaries (LOW-15: 610 embedded /Users/... paths leaked provenance
# with no runtime dependence); -s -w in the LDFLAGS drop the symbol table
# and DWARF for the same reason.
GOFLAGS := -buildvcs=false -trimpath
LDFLAGS := -s -w -X main.version=$(VERSION) -X github.com/JayveerPrajapati/kern/internal/version.Version=$(VERSION)
RELEASE_LDFLAGS := -s -w -X main.version=$(VERSION) -X github.com/JayveerPrajapati/kern/internal/version.Version=$(VERSION)
# Checksum tool for the release manifest: prefer sha256sum (Linux), fall back
# to shasum -a 256 (macOS). Both emit "<hash>  <filename>" — the two-space
# separator that install.sh greps for when verifying a download.
SHA256SUM := $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo "shasum -a 256")

.PHONY: all build build-accel build-purego test test-short test-fresh test-touched test-race vet lint bench bench-gate cover cover-floor cover-risky docs-drift check verify check-launcher verify-launcher install install-purego hooks plugin-sync plugin-check release-manifest pre-release release dist release-smoke mcpb clean clean-artifacts help

all: build

# help lists every target declared in .PHONY — it cannot drift from the
# target list because it IS the target list (CONTRIBUTING.md points here).
help:
	@echo "kern Makefile targets:"
	@sed -n 's/^.PHONY: //p' $(MAKEFILE_LIST) | tr ' ' '\n' | sed '/^$$/d' | sed 's/^/  make /'

# check and verify are aliases for the comprehensive pre-release gate:
# build, generated artifacts, plugin parity, doctor, and benchmark checks.
check verify: pre-release

# build is the DEFAULT build: tree-sitter is compiled in (hard CGO — the
# grammar bindings compile C sources via `import "C"`). CGO_ENABLED=1 is
# explicit so the default stays deterministic on machines where CGO would
# otherwise be auto-disabled.
build: build-accel
	mkdir -p $(BIN)
	CGO_ENABLED=1 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN)/kern ./cmd/kern
	CGO_ENABLED=1 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN)/kern-mcp ./cmd/kern-mcp

build-accel:
	@mkdir -p $(BIN)
	@if [ "$${KERN_ACCEL:-1}" = "0" ]; then \
		echo "note: KERN_ACCEL=0; skipping required kern-accel build"; \
	elif command -v cargo >/dev/null 2>&1 && [ -f rust/kern-accel/Cargo.toml ]; then \
		cargo build --release --manifest-path rust/kern-accel/Cargo.toml; \
		if [ -f rust/kern-accel/target/release/kern-accel.exe ]; then \
			cp rust/kern-accel/target/release/kern-accel.exe $(BIN)/kern-accel.exe; \
		elif [ -f rust/kern-accel/target/release/kern-accel ]; then \
			cp rust/kern-accel/target/release/kern-accel $(BIN)/kern-accel; \
		else \
			echo "error: cargo build succeeded but kern-accel binary was not found"; exit 1; \
		fi; \
	else \
		echo "error: cargo not found — kern-accel is required (install Rust or set KERN_ACCEL=0 to bypass)"; exit 1; \
	fi

# build-purego is the documented pure-Go opt-out: -tags notreesitter swaps
# the tree-sitter grammars for regex-heuristic extraction, so no C toolchain
# is needed. Release tarballs are built this way (see `release` below).
build-purego: build-accel
	mkdir -p $(BIN)
	CGO_ENABLED=0 go build -tags notreesitter $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN)/kern ./cmd/kern
	CGO_ENABLED=0 go build -tags notreesitter $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN)/kern-mcp ./cmd/kern-mcp

test:
	go test ./...
# test-short runs the fast CI path (skips the deep nightly integration
# tests: resilience real-execution scenarios, long index builds).
test-short:
	go test -short ./...
# test-fresh is test-short in a throwaway worktree with no .kern store: the
# hermetic gate that catches tests depending on a warm local index (the
# 2026-10-28 guard regression passed warm and failed in a clean checkout).
test-fresh:
	bash scripts/test-fresh.sh
# test-touched runs ONLY the packages your current changes touch (working
# tree vs HEAD, or the last commit when clean), plus the gate packages that
# pin cross-package files — the plugin/AGENTS.md lesson (687ec36): those
# files are read by internal/setup AND internal/architecture, so touching
# them must run both. This is the iteration loop; `make test-short` stays
# the pre-merge ritual.
test-touched:
	@pkgs=$$(./scripts/touched-packages.sh); \
	if [ -n "$$pkgs" ]; then \
		echo "go test -count=1 $$pkgs"; \
		go test -count=1 $$pkgs; \
	else \
		echo "no touched packages — nothing to test"; \
	fi
# cover runs the short suite with coverage and prints the per-package
# summary. CI uploads coverage.out to Codecov; this is the local equivalent.
cover:
	go test -short -coverprofile=coverage.out -covermode=atomic ./...
	go tool cover -func=coverage.out | tail -1

# cover-floor enforces the aggregate statement-coverage floor from
# coverage.out (the enforceable gate; Codecov's status is advisory here).
cover-floor:
	@bash scripts/cover-floor.sh coverage.out

# cover-risky is the SECURITY-SURFACE coverage gate: exec/sandbox, evidence,
# memory, the external-MCP bridge, pipelines and the graph tool bodies must each
# stay >= 70% (behaviour-level tests). Runs without -short because the sandbox,
# validate and build paths are the point. Override the floor with
# KERN_RISKY_COVER_MIN. Wired into CI's unit job.
cover-risky:
	@bash scripts/cover-risky.sh

# docs-drift keeps the short README and architecture tour aligned with the
# live binary, command, package, and MCP counts.
docs-drift:
	python3 scripts/check-docs-drift.py

# test-race runs the test suite with the Go race detector. It is slower than
# `test` but catches data races in the event bus, gateway, stores, and loop.
# This is the deterministic-verification path for concurrency-sensitive code
# (Global Validation: go test -race ./...).
test-race:
	go test -race ./...

vet:
	go vet ./...

lint: vet
	@test -z "$$(gofmt -l . | grep -v '^\.kern/')" || { echo "gofmt needed on:"; gofmt -l . | grep -v '^\.kern/'; exit 1; }

bench:
	go test ./evaluate/bench/
	go run ./evaluate/bench
# bench-latency runs the deterministic cold/warm + query latency harness
# (`kern bench`) and publishes its JSON to .kern/bench.json — the document
# the web console /benchmarks page renders. Zero network by design.
bench-latency:
	go run ./cmd/kern bench --root .
# bench-gate is the benchmark regression gate (perfection plan B1): the
# same harness with --check, verifying the run against the versioned
# thresholds in cmd/kern/bench_thresholds.json. Fails (exit 1) on hard
# violations: the warm-load/query ceilings, the cold-vs-warm speedup floor
# (a warm Load that falls through to a full Build collapses it), or a
# zero-result query (wiring regression). Ceilings are deliberately generous
# so only real regressions fail, never machine noise.
bench-gate:
	go run ./cmd/kern bench --root . --check

# e2e-mcp runs the focused MCP end-to-end slice (one tool per test).
e2e-mcp:
	go test ./internal/mcp -run '^TestE2E' -count=1

# e2e-cli runs the focused CLI end-to-end slice (one command per test).
e2e-cli:
	go test ./cmd/kern -run '^TestCLI_' -count=1

# e2e-daemon exercises the real per-project daemon lifecycle and transport.
e2e-daemon:
	go test ./cmd/kern -run '^TestE2E_daemon_' -count=1

# e2e-full is the deterministic local completion gate for the whole surface.
e2e-full: e2e-mcp e2e-cli e2e-daemon

# load-smoke runs the small concurrency/load harness without the full suite.
load-smoke:
	go test ./internal/mcp -run '^TestLoad_' -count=1

# load-gate runs the smoke load suite, writes a JSON+Markdown report, then
# enforces zero errors and broad latency ceilings.
load-gate:
	@mkdir -p .kern/load
	@rm -f .kern/load/load.json .kern/load/load.md
	KERN_LOAD_REPORT_DIR=$(CURDIR)/.kern/load go test ./internal/mcp -run '^TestLoad_' -count=1
	KERN_LOAD_REPORT_DIR=$(CURDIR)/.kern/load go test ./internal/mcp -run '^TestLoadGate$$' -count=1
	@mkdir -p docs/benchmarks
	@cp .kern/load/load.md docs/benchmarks/e2e-load.md

verify-launcher:
	@test -x ./kern || { echo "./kern launcher is missing or not executable"; exit 1; }
	@test -x $(BIN)/kern || { echo "$(BIN)/kern is missing; run make build"; exit 1; }
	@launcher_version=$$(./kern version); bin_version=$$($(BIN)/kern version); \
		if [ "$$launcher_version" != "$$bin_version" ]; then \
			echo "./kern $$launcher_version does not match $(BIN)/kern $$bin_version"; exit 1; \
		fi; \
		echo "./kern launcher matches $(BIN)/kern ($$bin_version)"

check-launcher: build verify-launcher

install: build verify-launcher
	mkdir -p $${HOME}/.local/bin
	install -m 755 $(BIN)/kern $(BIN)/kern-mcp $${HOME}/.local/bin/
	@if [ -f $(BIN)/kern-accel ]; then install -m 755 $(BIN)/kern-accel $${HOME}/.local/bin/; \
	elif [ -f $(BIN)/kern-accel.exe ]; then install -m 755 $(BIN)/kern-accel.exe $${HOME}/.local/bin/; \
	elif [ "$${KERN_ACCEL:-1}" = "0" ]; then echo "note: KERN_ACCEL=0; skipping kern-accel install"; \
	else echo "error: $(BIN)/kern-accel missing — required sidecar (set KERN_ACCEL=0 to bypass)"; exit 1; fi
# macOS Gatekeeper SIGKILLs adhoc-signed binaries carrying the
# com.apple.provenance xattr on first launch (exit 137, empty output).
# Re-sign after copy and strip both quarantine and provenance xattrs so
# agents can launch kern-mcp without a Gatekeeper kill.
ifeq ($(shell uname -s),Darwin)
	codesign --force --sign - $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && codesign --force --sign - $${HOME}/.local/bin/kern-accel 2>/dev/null || true
	xattr -dr com.apple.quarantine $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	xattr -dr com.apple.provenance $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && xattr -dr com.apple.quarantine $${HOME}/.local/bin/kern-accel 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && xattr -dr com.apple.provenance $${HOME}/.local/bin/kern-accel 2>/dev/null || true
endif

install-purego: build-purego verify-launcher
	mkdir -p $${HOME}/.local/bin
	install -m 755 $(BIN)/kern $(BIN)/kern-mcp $${HOME}/.local/bin/
	@if [ -f $(BIN)/kern-accel ]; then install -m 755 $(BIN)/kern-accel $${HOME}/.local/bin/; \
	elif [ -f $(BIN)/kern-accel.exe ]; then install -m 755 $(BIN)/kern-accel.exe $${HOME}/.local/bin/; \
	elif [ "$${KERN_ACCEL:-1}" = "0" ]; then echo "note: KERN_ACCEL=0; skipping kern-accel install"; \
	else echo "error: $(BIN)/kern-accel missing — required sidecar (set KERN_ACCEL=0 to bypass)"; exit 1; fi
ifeq ($(shell uname -s),Darwin)
	codesign --force --sign - $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && codesign --force --sign - $${HOME}/.local/bin/kern-accel 2>/dev/null || true
	xattr -dr com.apple.quarantine $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	xattr -dr com.apple.provenance $${HOME}/.local/bin/kern $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && xattr -dr com.apple.quarantine $${HOME}/.local/bin/kern-accel 2>/dev/null || true
	[ -f $${HOME}/.local/bin/kern-accel ] && xattr -dr com.apple.provenance $${HOME}/.local/bin/kern-accel 2>/dev/null || true
endif

# opencode hooks: MCP server + config + auto-discovered plugin + agent rules.
# This is the opencode-only convenience; `kern setup --global` (or
# `kern setup --detect` in a project) is the full path — it wires every
# detected agent (Claude, Codex, Cursor, ...), not just opencode.
hooks: build
	mkdir -p $${HOME}/.local/bin
	cp $(BIN)/kern-mcp $${HOME}/.local/bin/
# Same macOS Gatekeeper handling as `make install` (see the note there):
# re-sign after copy and strip quarantine/provenance xattrs.
ifeq ($(shell uname -s),Darwin)
	codesign --force --sign - $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	xattr -dr com.apple.quarantine $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
	xattr -dr com.apple.provenance $${HOME}/.local/bin/kern-mcp 2>/dev/null || true
endif
	mkdir -p $${HOME}/.config/opencode
	cp opencode.json .opencode/plugins/kern.ts $${HOME}/.config/opencode/ 2>/dev/null || true
	cp AGENTS.md $${HOME}/.config/opencode/AGENTS.md

# Cross-compile release tarballs into dist/ (used by the release workflow).
# Usage: make release VERSION=v1.0.0
# Binaries match release.yml: built with -tags sqlite,notreesitter (pure-Go,
# CGO_ENABLED=0 safe). Tree-sitter is hard-CGO, so the release MUST opt out
# with notreesitter — cross-compiling the grammar C sources per target would
# need per-target C toolchains.
release: clean
	$(eval VERSION := $(if $(filter v%,$(VERSION)),$(VERSION),v$(VERSION)))
	mkdir -p $(BIN)
	@set -e; for target in "linux amd64" "linux arm64" "darwin amd64" "darwin arm64"; do \
		set -- $$target; os=$$1; arch=$$2; \
		echo "==> building kern-$$os-$$arch"; \
		mkdir -p $(BIN)/kern-$$os-$$arch; \
		GOOS=$$os GOARCH=$$arch go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-$$os-$$arch/kern ./cmd/kern; \
		GOOS=$$os GOARCH=$$arch go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-$$os-$$arch/kern-mcp ./cmd/kern-mcp; \
		tar -C $(BIN)/kern-$$os-$$arch -czf $(BIN)/kern-$$os-$$arch.tar.gz .; \
		rm -rf $(BIN)/kern-$$os-$$arch; \
	done; \
	mkdir -p $(BIN)/kern-windows-amd64; \
	GOOS=windows GOARCH=amd64 go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-windows-amd64/kern.exe ./cmd/kern; \
	GOOS=windows GOARCH=amd64 go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-windows-amd64/kern-mcp.exe ./cmd/kern-mcp; \
	cd $(BIN)/kern-windows-amd64 && zip -q -r ../kern-windows-amd64.zip . && cd .. && rm -rf kern-windows-amd64
	mkdir -p $(BIN)/kern-windows-arm64; \
	GOOS=windows GOARCH=arm64 go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-windows-arm64/kern.exe ./cmd/kern; \
	GOOS=windows GOARCH=arm64 go build -tags sqlite,notreesitter $(GOFLAGS) -ldflags "$(RELEASE_LDFLAGS)" -o $(BIN)/kern-windows-arm64/kern-mcp.exe ./cmd/kern-mcp; \
	cd $(BIN)/kern-windows-arm64 && zip -q -r ../kern-windows-arm64.zip . && cd .. && rm -rf kern-windows-arm64
	# Checksum manifest for every release archive (same format the release
	# workflow ships): shasum -a 256 (macOS) and sha256sum (Linux) both emit
	# "<hash>  <filename>" — the two-space separator install.sh greps for.
	# Verify with: cd $(BIN) && shasum -a 256 -c SHA256SUMS
	cd $(BIN) && $(SHA256SUM) kern-*.tar.gz kern-*.zip > SHA256SUMS
	@echo "release assets in $(BIN):"; ls $(BIN)/*.tar.gz $(BIN)/*.zip

dist: release

# release-smoke verifies the PACKAGED artifacts (plan B3), not the dev
# binary: SHA256SUMS verification, current-platform archive extraction,
# version stamps, a live MCP stdio handshake (32 tools on both default and
# KERN_MCP_FULL=1 surfaces), a real index+search run on this repo, and
# `kern doctor` with zero [fail] findings. Run it after `make release VERSION=<tag>`;
# point SMOKE_DIR at a downloaded release directory to smoke a published release the same way.
release-smoke:
	./scripts/release-smoke.sh --dir $(BIN) --repo . $(if $(VERSION),--version $(VERSION),)

# release-manifest prevents stale packaging metadata from reaching a tag:
# server.json, CHANGELOG.md, Go/Homebrew toolchains, command count, and the
# advertised/full MCP surfaces must agree at HEAD.
release-manifest:
	python3 scripts/check-release-manifest.py
	python3 -m unittest discover -s python/tests

# pre-release validates all release gates and generated artifacts before tagging:
# documentation freshness, plugin sync, catalog/contract parity, diagnostics, and bench gates.
pre-release: build release-manifest docs-drift
	./$(BIN)/kern gen-catalog --check
	./$(BIN)/kern gen-contracts --check
	./$(BIN)/kern gen-docs --doc schemas --check
	./$(BIN)/kern gen-docs --doc selection --check
	./$(BIN)/kern gen-docs --doc site --check
	./$(BIN)/kern gen-plugin --check
	./$(BIN)/kern doctor
	./$(BIN)/kern bench --root . --check

# Build a .mcpb bundle for MCP registry distribution (future releases).
# Usage: make mcpb VERSION=v0.1.0
# plugin-sync copies the canonical .opencode/plugins/kern.ts into the
# embedded asset (go:embed in internal/agentwire/shared.go) so `kern setup`
# deploys identical bytes everywhere, AND registers the new sha256 in
# internal/pluginhash's shipped registry (idempotent). One command, after
# editing the plugin. `make plugin-check` verifies byte-parity + registry
# freshness without writing, for CI.
plugin-sync: build
	./$(BIN)/kern gen-plugin --root .

plugin-check: build
	./$(BIN)/kern gen-plugin --check --root .
mcpb: build
	@mkdir -p dist
	@echo '{"manifest":{"name":"kern","version":"$(VERSION)","transport":{"type":"stdio"},"command":"kern","args":["mcp"]}}' > dist/manifest.json
	@cp $(BIN)/kern dist/
	@cd dist && zip -j kern-$(VERSION).mcpb manifest.json kern
	@echo "Built dist/kern-$(VERSION).mcpb"
	@echo "SHA256: $$(openssl dgst -sha256 dist/kern-$(VERSION).mcpb | awk '{print $$2}')"
	@rm dist/manifest.json dist/kern

clean:
	rm -rf $(BIN)
	rm -rf dist

# clean-artifacts removes stray build/test binaries and bytecode caches left
# at the repo root by ad-hoc builds (go build without -o, go test -c, pip
# imports). All targets are gitignored, so this only reclaims disk space.
clean-artifacts:
	rm -f kern kern-mcp
	rm -f *.test
	rm -f bench
	rm -rf __pycache__
