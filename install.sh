#!/bin/sh
# kern installer — step-by-step, verifiable, with lifecycle operations.
#
#   curl -fsSL https://raw.githubusercontent.com/JayveerPrajapati/kern/main/install.sh | sh
#
# Operations (first argument; default: install):
#   install.sh [install]   download + verify + install (fail-loud per step)
#   install.sh upgrade      compare installed vs target, swap if older
#   install.sh update       alias of upgrade
#   install.sh uninstall    the full reversal: agent/git hooks, MCP, rules,
#                           skills, editor wiring, ~/AGENTS.md kern block,
#                           ~/.kern, machine secrets, cache, binaries and
#                           this prefix's PATH lines; --prefix-only keeps it
#                           to binaries + PATH (CI/scratch installs);
#                           --machine is a compatibility alias of the
#                           default; --yes skips prompt
#   install.sh status       installed version, path, platform
#
# Every step prints a "✔ ..." line as it succeeds, so a `curl | sh` run
# shows exactly what happened (opencode-installer style). Any failure
# aborts with "✖" and a fix hint — never a silent partial install.
#
# Environment:
#   KERN_VERSION=v1.2.3     pin a release tag (default: latest; an explicit
#                           pin overrides KERN_CHANNEL entirely)
#   KERN_CHANNEL=stable     release channel for KERN_VERSION=latest (default:
#                           latest). latest = newest release, hotfixes
#                           included; stable = newest 3-component tag
#                           (4-component hotfixes like v0.9.9.1 excluded);
#                           any other value = a regex over release tag names
#                           (e.g. '^v0\.9\.' — newest match wins).
#                           Regex channels are matched with grep -E (POSIX
#                           ERE), the same semantics the Go side (kern update
#                           --channel, RE2) implements. KEEP REGEX CHANNELS IN
#                           THE COMMON SUBSET: RE2-only constructs — \d, \w,
#                           \s, \b and (?i)-style flags — resolve differently
#                           under ERE and are REJECTED with an error here and
#                           in the Go resolver. Use the ERE spelling instead:
#                           [0-9] for \d, [A-Za-z0-9_] for \w, case-insensitive
#                           classes like [A-Za-z] instead of (?i).
#   KERN_FORCE=1            override a refused upgrade (local-build overwrite,
#                           downgrade) — set by `kern update --force`
#   KERN_PIN=1              deliberate-pin consent for a downgrade (set by
#                           `kern update --pin <tag>`; honored by preflight)
#   KERN_INSTALL_DIR=dir    install prefix (default: ~/.local/bin)
#   KERN_REPO / KERN_REPO_OWNER   GitHub source (retarget for forks)
#   KERN_BASE_URL=url       release-download base (default: the GitHub repo
#                           URL; override to a mirror or file:// test fixture)
#   KERN_API_URL=url        GitHub API base for release resolution (default:
#                           https://api.github.com/repos/${REPO}; override to
#                           a mirror or file:// test fixture)
#   KERN_OS / KERN_ARCH     testing overrides for platform detection
#   KERN_SKIP_DISPATCH=1    load functions only, skip the operation dispatch
#                           (for sourcing the script in test harnesses)
#   KERN_NO_PATH=1          skip the shell-rc PATH management
#   KERN_PUREGO=1           build from source with -tags notreesitter (pure-Go,
#                           no C toolchain) when falling back to `go install`.
#                           The default go-install build compiles tree-sitter
#                           in (hard CGO) and needs a C compiler, so this only
#                           affects the go-install fallback path (prebuilt
#                           installs prefer the tree-sitter `-full` asset).
#   KERN_FORCE_PUREGO=1     skip the prebuilt `-full` (tree-sitter) asset probe
#                           and use the pure-Go prebuilt asset
#                           (kern-<os>-<arch>.tar.gz / .zip) instead.
#   KERN_AUTO_WIRE=1        opt in to machine-wide agent wiring after install;
#                           --wire does the same for one invocation. Wiring is
#                           never implicit: the default installs binaries only.
#
# Behavior kept from the previous installer: prebuilt tarballs with a
# `go install` fallback when no asset exists for the platform, both old
# (kern-<os>-<arch>/ subdirectory) and new (archive-root) layouts, and PATH
# rc management. Agent wiring is an explicit opt-in.
#
# macOS Gatekeeper: after every copy the installer re-signs (adhoc) and
# strips quarantine/provenance xattrs, then PROBES kern-mcp with a real
# MCP initialize handshake — a Gatekeeper kill (Killed: 9 / exit 137)
# becomes a deterministic per-install verdict instead of a dead MCP
# server at first agent launch.

set -u

OWNER="${KERN_REPO_OWNER:-JayveerPrajapati}"
REPO="${KERN_REPO:-${OWNER}/kern}"
VERSION="${KERN_VERSION:-latest}"
CHANNEL="${KERN_CHANNEL:-latest}"
PREFIX="${KERN_INSTALL_DIR:-${HOME}/.local/bin}"
BASE_URL="${KERN_BASE_URL:-https://github.com/${REPO}}"
API_URL="${KERN_API_URL:-https://api.github.com/repos/${REPO}}"

OP="install"
ASSUME_YES=0
MACHINE="${KERN_UNINSTALL_MACHINE:-0}"
PREFIX_ONLY="${KERN_UNINSTALL_PREFIX_ONLY:-0}"
WIRE="${KERN_AUTO_WIRE:-0}"
for arg in "$@"; do
  case "$arg" in
    install|upgrade|update|uninstall|status) OP="$arg" ;;
    --yes|-y) ASSUME_YES=1 ;;
    --machine) MACHINE=1 ;;
    --prefix-only) PREFIX_ONLY=1 ;;
    --wire) WIRE=1 ;;
    *) echo "kern: unknown argument '$arg' (operations: install | upgrade | update | uninstall | status)" >&2; exit 1 ;;
  esac
done
[ "$OP" = "update" ] && OP="upgrade"

# --- Output style -----------------------------------------------------------
# Colour only on a real terminal (NO_COLOR, KERN_PLAIN and TERM=dumb are
# respected). Glyphs stay unicode unless the locale is explicitly not UTF-8 or
# KERN_ASCII is set, so pipes and CI logs keep the historical "  ✔ ..." lines.
C_G=""; C_Y=""; C_R=""; C_B=""; C_D=""; C_C=""; C_0=""
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ -z "${KERN_PLAIN:-}" ] && [ "${TERM:-}" != "dumb" ]; then
  _esc="$(printf '\033')"
  C_G="${_esc}[32m"; C_Y="${_esc}[33m"; C_R="${_esc}[31m"
  C_B="${_esc}[1m"; C_D="${_esc}[2m"; C_C="${_esc}[36m"; C_0="${_esc}[0m"
fi
G_OK="✔"; G_WARN="⚠"; G_ERR="✖"; G_DOT="…"
B_TL="╭"; B_TR="╮"; B_BL="╰"; B_BR="╯"; B_H="─"; B_V="│"
_kern_loc="${LC_ALL:-${LC_CTYPE:-${LANG:-}}}"
_ascii_out=0
[ -n "${KERN_ASCII:-}" ] && _ascii_out=1
case "$_kern_loc" in
  ""|*[Uu][Tt][Ff]-8*|*[Uu][Tt][Ff]8*) ;;
  *) _ascii_out=1 ;;
esac
if [ "$_ascii_out" = "1" ]; then
  G_OK="ok"; G_WARN="!"; G_ERR="x"; G_DOT="..."
  B_TL="+"; B_TR="+"; B_BL="+"; B_BR="+"; B_H="-"; B_V="|"
fi
# Was the install dir already on PATH before ensure_path touches it?
PATH_WAS_SET=0
case ":${PATH}:" in *":${PREFIX}:"*) PATH_WAS_SET=1 ;; esac

step() { printf '  %s%s%s %s\n' "$C_G" "$G_OK" "$C_0" "$*"; }
warn() { printf '  %s%s%s %s\n' "$C_Y" "$G_WARN" "$C_0" "$*"; }
die()  { printf '  %s%s%s %s\n' "$C_R" "$G_ERR" "$C_0" "$*" >&2; exit 1; }
header() { printf '\n  %s%s%s\n' "$C_B" "$*" "$C_0"; }

# rep CHAR COUNT prints CHAR repeated COUNT times.
rep() {
  _r=""; _i=0
  while [ "$_i" -lt "$2" ]; do _r="${_r}$1"; _i=$((_i + 1)); done
  printf '%s' "$_r"
}
# Boxes are 62 columns wide; content must be ASCII and at most 58 columns.
box_top() {
  _t="$1"
  _n=$((57 - ${#_t}))
  printf '  %s%s%s %s%s%s %s%s%s\n' "$C_D" "${B_TL}${B_H}" "$C_0" "$C_B" "$_t" "$C_0" "$C_D" "$(rep "$B_H" "$_n")${B_TR}" "$C_0"
}
box_line() { printf '  %s%s%s %-58s %s%s%s\n' "$C_D" "$B_V" "$C_0" "$1" "$C_D" "$B_V" "$C_0"; }
box_bottom() { printf '  %s%s%s\n' "$C_D" "${B_BL}$(rep "$B_H" 60)${B_BR}" "$C_0"; }

# os_arch prints <os>-<arch> for the release-asset naming, or fails.
os_arch() {
  os="${KERN_OS:-$(uname -s | tr '[:upper:]' '[:lower:]')}"
  arch="${KERN_ARCH:-$(uname -m)}"
  # Windows under Git-Bash / MSYS / Cygwin reports MINGW64_NT / MSYS_NT /
  # CYGWIN_NT; map it to "windows". amd64 and arm64 have prebuilt assets.
  case "$os" in
    mingw*|msys*|cygwin*) os="windows" ;;
  esac
  case "$arch" in
    x86_64|amd64) arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
    *) return 1 ;;
  esac
  [ "$os" = "linux" ] || [ "$os" = "darwin" ] || [ "$os" = "windows" ] || return 1
  echo "${os}-${arch}"
}

# api_get fetches a GitHub API URL and prints the response body; curl first,
# wget fallback — the same pattern the rest of the script uses.
api_get() {
  url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" 2>/dev/null
  else
    wget -qO- "$url" 2>/dev/null
  fi
}

# tag_names extracts the "tag_name" fields from a GitHub releases API JSON
# response (single object or array), one per line, in API order (newest
# first).
tag_names() {
  grep -o '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' | sed 's/.*"\([^"]*\)".*/\1/'
}

# pick_highest [stable] reads release tag names (one per line) on stdin and
# prints the highest per the 4-component numeric tuple order (missing 4th =
# 0) — the same order the Go Compare uses. With "stable", only tags with
# exactly three numeric components qualify, so 4-component hotfixes like
# v0.9.9.1 are excluded (mirrors the Go ResolveChannel). Prerelease/build
# suffixes are stripped for the tuple compare; at a tuple tie the bare
# release beats its own prerelease, then the first-seen line wins (the API
# lists newest-first). Non-numeric bodies are skipped.
pick_highest() {
  stable="${1:-}"
  awk -v stable="$stable" '
    function num(s,   r) {
      if (s !~ /^[0-9]+$/) return -1
      r = s + 0
      return r
    }
    {
      t = $0
      sub(/^v/, "", t)
      sub(/\+.*$/, "", t)
      had_pre = index(t, "-") > 0
      sub(/-.*$/, "", t)
      n = split(t, f, ".")
      a = num(f[1]); b = num(f[2]); c = num(f[3]); d = (n >= 4 ? num(f[4]) : 0)
      if (a < 0 || b < 0 || c < 0 || d < 0) next
      if (stable == "stable" && n != 3) next
      if (best == "" || a > ba || (a == ba && (b > bb || (b == bb && (c > bc || (c == bc && d > bd)))))) {
        best = $0; ba = a; bb = b; bc = c; bd = d; best_pre = had_pre
      } else if (a == ba && b == bb && c == bc && d == bd && best_pre && !had_pre) {
        best = $0; best_pre = 0   # bare release beats its prerelease at a tie
      }
    }
    END { if (best != "") print best }
  '
}

# channel_re2_only reports whether a channel regex uses RE2-only constructs
# that POSIX ERE (grep -E) resolves differently — \d, \w, \s, \b and any
# (?...) form — so the installer fails loudly instead of silently resolving a
# different release set than the Go side. The ERE spellings are
# [0-9], [A-Za-z0-9_], [A-Za-z] etc.
channel_re2_only() {
  case "$1" in
    *'\'[dDwWsSbB]*|*'(?'*) return 0 ;;
  esac
  return 1
}

# get_version resolves the target release tag. An explicit KERN_VERSION pin
# always wins (the channel is ignored entirely). Otherwise the channel
# decides: "latest" keeps the /releases/latest endpoint behavior; "stable"
# and regex channels list up to 100 releases and pick the highest matching
# tag locally (the same semantics as the Go ResolveChannel). An empty result
# — no match, an invalid regex, or a fetch failure — is the caller's
# fail-closed signal (install_release falls back to go install or dies).
get_version() {
  if [ "$VERSION" != "latest" ]; then
    echo "$VERSION"
    return 0
  fi
  if [ "$CHANNEL" = "latest" ]; then
    api_get "${API_URL}/releases/latest" | tag_names | head -1
    return 0
  fi
  tags="$(api_get "${API_URL}/releases?per_page=100" | tag_names)"
  [ -n "$tags" ] || return 0
  if [ "$CHANNEL" = "stable" ]; then
    printf '%s\n' "$tags" | pick_highest stable
  else
    # RE2-only channel constructs are rejected EAGERLY at startup (see the
    # dispatch block) — a `die` inside this $(...) command substitution
    # would be swallowed and silently turn into an empty result. Reaching
    # here with an invalid ERE yields an empty match set, which the callers
    # treat as fail-closed (abort, never an @latest fallback).
    printf '%s\n' "$tags" | grep -E "$CHANNEL" 2>/dev/null | pick_highest
  fi
}

download() {
  url="$1"; out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$out"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$out" "$url"
  else
    return 1
  fi
}

# fetch_asset downloads $url to $out with HTTP-status awareness so a
# transient server error (5xx) is never mistaken for a missing asset (4xx):
#   0 = downloaded (2xx, or a non-HTTP URL like file:// that succeeded)
#   1 = no such asset (4xx / missing file) — caller may go-install fall back
#   2 = server error (5xx) — caller retries once, then aborts loudly
#   3 = other failure (no tool, network) — caller aborts
fetch_asset() {
  url="$1"; out="$2"
  if command -v curl >/dev/null 2>&1; then
    code="$(curl -sSL -w '%{http_code}' -o "$out" "$url" 2>/dev/null)"
    rc=$?
    if [ "$rc" = "0" ]; then
      case "$code" in
        2??) return 0 ;;
        000)
          # Non-HTTP URL (e.g. a file:// test fixture): no status code; the
          # transfer itself is the signal.
          [ -s "$out" ] && return 0
          return 3
          ;;
        4??) rm -f "$out"; return 1 ;;
        5??) rm -f "$out"; return 2 ;;
      esac
    fi
    rm -f "$out"
    [ "$rc" = "37" ] && return 1   # curl: could not read a file:// URL — "no asset"
    return 3
  fi
  if command -v wget >/dev/null 2>&1; then
    # wget cannot print the status code portably; HEAD the URL to classify
    # 4xx vs 5xx, then download on success.
    status="$(wget -S --spider "$url" 2>&1 | grep -o 'HTTP/[0-9.]* [0-9]*' | tail -1)"
    case "$status" in
      *" 2"*) ;;
      *" 4"*) return 1 ;;
      *" 5"*) return 2 ;;
      *) return 3 ;;
    esac
    wget -qO "$out" "$url" || { rm -f "$out"; return 3; }
    return 0
  fi
  return 3
}

# installed_version prints the version of the kern binary in $PREFIX
# (e.g. v0.9.7), or nothing when not installed.
installed_version() {
  [ -x "$PREFIX/kern" ] || return 0
  # "kern v0.9.7-..." -> "v0.9.7" (first version-shaped token)
  "$PREFIX/kern" version 2>/dev/null | sed -n 's/^kern[[:space:]]*\(v[0-9][^[:space:]]*\).*/\1/p' | head -1
}

# verify checks the downloaded archive against the release's SHA256SUMS
# asset. Fail-closed: a present-but-mismatched checksum is FATAL (tampering),
# and so is any state in which the checksum cannot be confirmed — a missing
# SHA256SUMS asset or entry (older releases) or a host without a sha256 tool
# aborts the install instead of warning and skipping. The
# go-install/source-build fallback path never calls verify, so it is
# unaffected by this fail-closed contract.
verify() {
  file="$1"; dir="$2"; tag="$3"
  if command -v sha256sum >/dev/null 2>&1; then
    sum="sha256sum"
  elif command -v shasum >/dev/null 2>&1; then
    sum="shasum -a 256"
  else
    die "no sha256 tool (sha256sum/shasum) on this machine — cannot verify ${file}; refusing to install an unverifiable download (build from source with 'go install github.com/${REPO}/cmd/kern@${VERSION}')"
  fi
  if ! download "${BASE_URL}/releases/download/${tag}/SHA256SUMS" "$dir/SHA256SUMS"; then
    die "no SHA256SUMS asset for ${tag} — cannot verify ${file}; refusing to install an unverifiable download (build from source with 'go install github.com/${REPO}/cmd/kern@${VERSION}', or pick a release that ships checksums)"
  fi
  expected=$(grep -F "  ${file}" "$dir/SHA256SUMS" | awk '{print $1}')
  if [ -z "$expected" ]; then
    die "${file} not listed in SHA256SUMS for ${tag} — cannot verify the download; refusing to install an unverifiable artifact (build from source with 'go install github.com/${REPO}/cmd/kern@${VERSION}', or pick a release that ships checksums)"
  fi
  actual=$($sum "$dir/$file" | awk '{print $1}')
  if [ "$actual" != "$expected" ]; then
    die "checksum mismatch for ${file} (expected ${expected}, got ${actual}) — download may be corrupted or tampered"
  fi
  step "Checksum verified (${actual})"
}

# gatekeeper_prepare re-signs and strips the Gatekeeper xattrs that make
# macOS SIGKILL freshly copied binaries (Killed: 9 / exit 137, empty
# output). Mirrors the Makefile install target. No-op elsewhere.
gatekeeper_prepare() {
  [ "$1" = "darwin" ] || return 0
  command -v codesign >/dev/null 2>&1 || { warn "codesign not found — skipping re-sign"; return 0; }
  codesign --force --sign - "$PREFIX/kern" "$PREFIX/kern-mcp" 2>/dev/null || true
  [ -f "$PREFIX/kern-accel" ] && codesign --force --sign - "$PREFIX/kern-accel" 2>/dev/null || true
  if command -v xattr >/dev/null 2>&1; then
    xattr -dr com.apple.quarantine "$PREFIX/kern" "$PREFIX/kern-mcp" 2>/dev/null || true
    xattr -dr com.apple.provenance "$PREFIX/kern" "$PREFIX/kern-mcp" 2>/dev/null || true
    [ -f "$PREFIX/kern-accel" ] && xattr -dr com.apple.quarantine "$PREFIX/kern-accel" 2>/dev/null || true
    [ -f "$PREFIX/kern-accel" ] && xattr -dr com.apple.provenance "$PREFIX/kern-accel" 2>/dev/null || true
  fi
}

# probe_mcp sends a one-shot MCP initialize handshake and asserts a JSON-RPC
# response — the deterministic verdict that Gatekeeper did not kill the
# binary. The pipe (printf | kern-mcp | head) closes on response so the
# server exits on stdin EOF; no hang.
probe_mcp() {
  mcp_bin="$1"
  [ -x "$mcp_bin" ] || return 1
  resp=$(printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"kern-installer","version":"1.0"}}}' \
    | "$mcp_bin" 2>/dev/null | head -c 400) || resp=""
  case "$resp" in
    *'"jsonrpc"'*) return 0 ;;
  esac
  return 1
}

# probe_with_retry probes kern-mcp once; on failure it re-runs the re-sign/
# xattr choreography and probes once more; a second failure prints the
# manual fix commands and aborts.
probe_with_retry() {
  os="$1"
  if probe_mcp "$PREFIX/kern-mcp"; then
    step "kern-mcp MCP handshake OK"
    return 0
  fi
  [ "$os" = "darwin" ] || die "kern-mcp did not answer the MCP initialize handshake"
  warn "kern-mcp probe failed — retrying after re-sign/xattr"
  gatekeeper_prepare darwin
  if probe_mcp "$PREFIX/kern-mcp"; then
    step "kern-mcp MCP handshake OK (after re-sign)"
    return 0
  fi
  cat >&2 <<EOF
  ✖ kern-mcp is being killed by macOS Gatekeeper. Run manually, then re-probe:
       codesign --force --sign - $PREFIX/kern $PREFIX/kern-mcp
       xattr -dr com.apple.quarantine $PREFIX/kern-mcp
       xattr -dr com.apple.provenance $PREFIX/kern-mcp
     then verify:  printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"probe","version":"1.0"}}}' | $PREFIX/kern-mcp
EOF
  exit 1
}

# post_install_verify runs the steps shared by BOTH install paths (prebuilt
# and go-install fallback): macOS Gatekeeper re-sign, a `kern version` check,
# the real MCP initialize handshake probe, and PATH rc wiring. Factored so
# the go-install fallback can no longer skip the safety net (F7b).
# mode=prebuilt asserts the stamped "kern v*" version string; mode=go-install
# asserts the resolved tag via `go version -m` instead (a source build has no
# ldflags stamp and always reports a dev-shaped version string).
post_install_verify() {
  os="$1"
  mode="${2:-prebuilt}"
  [ -n "$os" ] || os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  exe=""
  case "$os" in
    mingw*|msys*|cygwin*) exe=".exe" ;;
  esac
  if [ "$os" = "darwin" ]; then
    gatekeeper_prepare darwin
    step "Re-signed for macOS Gatekeeper (codesign + xattr strip)"
  fi
  got="$("$PREFIX/kern${exe}" version 2>/dev/null | head -1)"
  case "$got" in
    kern\ v*)
      step "Verified: ${got}"
      ;;
    kern\ *)
      if [ "$mode" = "go-install" ]; then
        # Source build via `go install pkg@tag`: no ldflags stamp, so the
        # version string is dev-shaped; prove the resolved tag instead by
        # reading the module version the go toolchain embedded. The module
        # proxy may serve the tag as its commit's pseudo-version (same
        # source tree — the go toolchain pins `pkg@tag` to that commit, or
        # fails), so both forms are accepted.
        mod="$(go version -m "$PREFIX/kern${exe}" 2>/dev/null | awk -v m="github.com/${REPO}" '$1 == "mod" && $2 == m { print $3; exit }')"
        case "$mod" in
          "$tag")
            step "Verified: ${got} (module ${mod})"
            ;;
          v[0-9]*.[0-9]*.[0-9]*-0.[0-9]*-[0-9a-f]*)
            step "Verified: ${got} (module ${mod} — tag ${tag} resolved to its commit)"
            ;;
          *)
            die "'$PREFIX/kern${exe}' was built from source but carries module version '${mod:-?}' instead of the resolved tag '${tag}' — install failed"
            ;;
        esac
      else
        die "'$PREFIX/kern${exe} version' did not report a release version (got: '${got}') — install failed (the upgrade backup trap restores the previous binaries)"
      fi
      ;;
    *)
      die "'$PREFIX/kern${exe} version' did not run cleanly (got: '${got:-empty}') — install failed (the upgrade backup trap restores the previous binaries)"
      ;;
  esac
  probe_with_retry "$os"
  if [ -f "$PREFIX/kern-accel${exe}" ]; then
    accel_ver="$("$PREFIX/kern-accel${exe}" --version 2>/dev/null | head -1)"
    if [ -n "$accel_ver" ]; then
      step "Verified sidecar: ${accel_ver}"
    else
      warn "kern-accel present at $PREFIX/kern-accel${exe} but --version returned empty output"
    fi
  elif [ "${KERN_ACCEL:-1}" = "0" ] || [ "${KERN_ACCEL_DISABLE:-0}" = "1" ]; then
    warn "kern-accel${exe} not found in $PREFIX (KERN_ACCEL=0 bypass)"
  elif [ "$mode" != "go-install" ]; then
    warn "kern-accel${exe} not bundled for this platform — running in pure-Go mode (install Rust or use Homebrew for kern-accel)"
  else
    warn "kern-accel${exe} not installed by go-install fallback (build rust/kern-accel with cargo or use a release archive)"
  fi
  if [ "${KERN_NO_PATH:-0}" != "1" ]; then
    ensure_path "$PREFIX"
  else
    case ":$PATH:" in
      *":$PREFIX:"*) ;;
      *) echo "  note: add $PREFIX to your PATH:  export PATH=\"$PREFIX:\$PATH\"" ;;
    esac
  fi
}

# go_install builds kern from source at the RESOLVED release tag — never a
# bare @latest (F7b) — then runs the same post-install verification as the
# prebuilt path via post_install_verify. `go install` fetches module source
# through the Go module proxy and checksum database (GOSUMDB), which is why
# no download checksum applies on this path. If the tag cannot be honored
# (no resolved release), go_install refuses loudly instead of installing
# something else.
go_install() {
  tag="$1"
  if [ -z "$tag" ]; then
    echo "kern: cannot fall back to 'go install' without a resolved release tag — refusing to install an arbitrary @latest build." >&2
    return 1
  fi
  if ! command -v go >/dev/null 2>&1; then
    echo "kern: prebuilt asset for this platform is unavailable and 'go' is not installed." >&2
    echo "kern: install Go (https://go.dev/dl/) or download a release from https://github.com/${REPO}/releases" >&2
    return 1
  fi
  # The default `go install` build compiles tree-sitter in, which is hard-CGO
  # (grammar C sources). KERN_PUREGO=1 opts out to the pure-Go regex-heuristic
  # build — the same shape as the prebuilt release tarballs.
  if [ "${KERN_PUREGO:-0}" = "1" ]; then
    ts_tags="-tags notreesitter"
    warn "KERN_PUREGO=1 — installing the pure-Go build (-tags notreesitter)"
  else
    ts_tags=""
  fi
  warn "falling back to 'go install github.com/${REPO}/cmd/kern@${tag}'"
  # Stamp the version like the release builds do: without the ldflags the
  # binary reports "dev" (internal/version.Version's default) even though it
  # is built from a release tag — `kern version`, installed_version and
  # upgrade's version comparison all misread it. The two stamps mirror
  # release.yml exactly (-X main.version=<tag> and
  # -X .../internal/version.Version=<tag>), so the go-install fallback and a
  # downloaded release binary report the same version string.
  stamp_flags="-X main.version=${tag} -X github.com/${REPO}/internal/version.Version=${tag}"
  go install $ts_tags -ldflags "$stamp_flags" "github.com/${REPO}/cmd/kern@${tag}" &&
    go install $ts_tags -ldflags "$stamp_flags" "github.com/${REPO}/cmd/kern-mcp@${tag}" || return 1
  gobin="$(go env GOPATH)/bin"
  if [ -f "$gobin/kern" ] && [ -f "$gobin/kern-mcp" ]; then
    mkdir -p "$PREFIX"
    cp "$gobin/kern" "$PREFIX/kern"
    cp "$gobin/kern-mcp" "$PREFIX/kern-mcp"
    chmod +x "$PREFIX/kern" "$PREFIX/kern-mcp"
    step "Installed kern kern-mcp to $PREFIX (go install fallback at ${tag})"
    post_install_verify "" go-install
    return 0
  fi
  echo "kern: installed via go install, but could not find binaries in $gobin." >&2
  echo "kern: ensure \$(go env GOPATH)/bin is on your PATH and run 'kern setup' in your project." >&2
  return 1
}

# next_steps prints what to do after a fresh install that wired nothing.
next_steps() {
  echo
  box_top "kern is installed"
  box_line "Nothing was wired into your agents or git yet."
  box_line ""
  box_line "1. kern doctor          check install and index health"
  box_line "2. kern setup --dry-run preview what wiring would write"
  box_line "3. kern setup           wire detected agents (asks first)"
  box_line ""
  box_line "Wire all agents machine-wide: kern setup --global-only"
  if [ "$PATH_WAS_SET" != "1" ]; then
    box_line ""
    box_line "Open a NEW terminal so the updated PATH applies."
  fi
  box_bottom
}

# wired_summary prints what a successful global wiring means.
wired_summary() {
  echo
  box_top "kern is wired globally"
  box_line "Every agent now has kern (MCP + hooks), machine-wide."
  box_line "No repo was touched. A repo initializes itself the first"
  box_line "time an agent works in it (kern_buddy builds the index)."
  box_line ""
  box_line "Restart your agent to load kern."
  box_line ""
  box_line "kern setup --dry-run preview what wiring would write"
  box_line "kern doctor       check wiring and index health"
  box_line "kern setup        add shared config to a team repo"
  box_line ""
  box_line "Opt in to wiring: rerun install with --wire"
  if [ "$PATH_WAS_SET" != "1" ]; then
    box_line ""
    box_line "Open a NEW terminal so the updated PATH applies."
  fi
  box_bottom
}

# wire registers kern ONCE, machine-wide: user-level MCP for every agent,
# global hooks, global rules and global git ignore (`kern setup --global-only
# --global-rules`). It writes NO file in any repo — a repo initializes itself
# when an agent first works in it (the global rules tell the agent to call
# kern_buddy, and the MCP server builds the index on first use). Wiring is
# opt-in via --wire or KERN_AUTO_WIRE=1. Idempotent; an upgrade
# refreshes the same user-level assets (plugin and hook scripts ship inside
# the binary). $1 = kern binary, $2 = install | upgrade.
wire() {
  kern_bin="$1"
  wire_mode="${2:-install}"
  if [ ! -x "$kern_bin" ]; then
    warn "binary not executable at $kern_bin; skipping auto-wire — run 'kern setup --global-only' manually"
    return 0
  fi
  if [ "$WIRE" != "1" ]; then
    next_steps
    return 0
  fi
  header "Wiring kern for every agent (user-level, no repo files)"
  if "$kern_bin" setup --global-only --global-rules --yes 2>&1; then
    step "global wiring complete — 'kern setup --check' shows current wiring"
    wired_summary
  else
    warn "global wiring failed — run 'kern setup --global-only' to see why"
    next_steps
  fi
}

# install_release performs the full download → verify → install → probe
# flow. When $1 = "upgrade", existing binaries are backed up first and
# restored if any later step fails.
install_release() {
  mode="$1"
  header "kern installer (${mode})"

  platform="$(os_arch)" || platform=""

  tag="$(get_version)"
  [ -n "$tag" ] || die "could not resolve a release version (pin '$VERSION', channel '$CHANNEL') — refusing to fall back to an unverified @latest build; check your network or the channel regex"
  step "Target release: ${tag}"

  # Upgrade safety FIRST, before ANY path can overwrite the binaries: the
  # go-install fallbacks run before the prebuilt path's old backup point, so
  # a failed fallback during an upgrade must also restore the previous
  # binaries. exe mirrors the platform branch below (windows -> .exe).
  exe=""
  case "${platform%-*}" in windows) exe=".exe" ;; esac
  tmpdir="$(mktemp -d)"
  install_ok=0
  backup_dir=""
  trap 'if [ "${install_ok:-0}" != "1" ] && [ -n "${backup_dir:-}" ]; then restore_backup 2>/dev/null; fi; rm -rf "$tmpdir"' EXIT
  if [ "$mode" = "upgrade" ] && [ -x "$PREFIX/kern" ]; then
    backup_dir="$tmpdir/backup"
    mkdir -p "$backup_dir"
    for b in kern kern-mcp; do
      [ -f "$PREFIX/$b${exe}" ] && cp "$PREFIX/$b${exe}" "$backup_dir/$b${exe}"
    done
  fi

  if [ -z "$platform" ]; then
    warn "no prebuilt asset pattern for $(uname -s)/$(uname -m)"
    go_install "$tag" || die "no prebuilt asset and go-install fallback failed"
    install_ok=1
    wire "$PREFIX/kern" "$mode"
    return 0
  fi
  os="${platform%-*}"
  step "Detected ${platform}"

  if [ "$os" = "windows" ]; then
    file="kern-${platform}.zip"
    exe=".exe"
  else
    file="kern-${platform}.tar.gz"
    exe=""
  fi

  # Prefer the tree-sitter-enabled native build: the release ships a `-full`
  # asset per native platform (linux/darwin amd64+arm64, windows amd64), so
  # probe for it FIRST. A clean miss (rc=1, 4xx) falls back to the pure-Go
  # cross-compiled asset; a server error (rc=2, 5xx) retries once then aborts
  # (never a silent downgrade); any other probe failure falls back with a
  # warning. KERN_FORCE_PUREGO=1 skips the probe entirely. The selected file
  # is verified against SHA256SUMS below, so whichever asset is chosen is
  # checksum-checked exactly the same way.
  if [ "${KERN_FORCE_PUREGO:-0}" = "1" ]; then
    warn "KERN_FORCE_PUREGO=1 — using the pure-Go build (${file})"
  else
    case "$os" in
      windows) full_file="kern-${platform}-full.zip" ;;
      *)       full_file="kern-${platform}-full.tar.gz" ;;
    esac
    full_url="${BASE_URL}/releases/download/${tag}/${full_file}"
    printf '  %s probing for tree-sitter build %s\n' "$G_DOT" "$full_file"
    fetch_asset "$full_url" "$tmpdir/${full_file}"
    dl_rc=$?
    if [ "$dl_rc" = "2" ]; then
      warn "server error probing ${full_file} at ${tag} — retrying once"
      fetch_asset "$full_url" "$tmpdir/${full_file}"
      dl_rc=$?
    fi
    case "$dl_rc" in
      0)
        file="$full_file"
        step "Using tree-sitter build: ${file}"
        ;;
      1)
        warn "no -full (tree-sitter) asset for ${platform} at ${tag} — using the pure-Go build (${file})"
        ;;
      2)
        die "the -full asset probe failed with a server error after one retry (${full_url}) — refusing to silently downgrade to the pure-Go build; retry the install later, or pin KERN_VERSION to a release that ships the asset"
        ;;
      *)
        warn "could not probe ${full_file} — using the pure-Go build (${file})"
        ;;
    esac
  fi
  url="${BASE_URL}/releases/download/${tag}/${file}"

  printf '  %s downloading %s\n' "$G_DOT" "$file"
  fetch_asset "$url" "$tmpdir/${file}"
  dl_rc=$?
  if [ "$dl_rc" = "2" ]; then
    warn "server error downloading ${file} at ${tag} — retrying once"
    fetch_asset "$url" "$tmpdir/${file}"
    dl_rc=$?
  fi
  case "$dl_rc" in
    0) ;;
    1)
      warn "no prebuilt asset for ${platform} at ${tag}"
      go_install "$tag" || die "no prebuilt asset and go-install fallback failed"
      install_ok=1
      wire "$PREFIX/kern" "$mode"
      return 0
      ;;
    2)
      die "the prebuilt asset download failed with a server error after one retry (${url}) — refusing to silently swap in a source build; retry the install later, or pin KERN_VERSION to a release that ships the asset"
      ;;
    *)
      die "could not download ${file} from ${url}"
      ;;
  esac
  size=$(wc -c < "$tmpdir/${file}" | tr -d ' ')
  step "Downloaded ${file} ($((size / 1024 / 1024)) MB)"

  verify "$file" "$tmpdir" "$tag"

  mkdir -p "$PREFIX"
  if [ "$os" = "windows" ]; then
    if command -v unzip >/dev/null 2>&1; then
      (cd "$tmpdir" && unzip -q "$file")
    elif command -v powershell >/dev/null 2>&1; then
      powershell -NoProfile -Command "Expand-Archive -LiteralPath '$tmpdir/$file' -DestinationPath '$tmpdir' -Force"
    elif command -v pwsh >/dev/null 2>&1; then
      pwsh -NoProfile -Command "Expand-Archive -LiteralPath '$tmpdir/$file' -DestinationPath '$tmpdir' -Force"
    else
      die "no unzip/powershell available to extract $file"
    fi
  else
    tar -xzf "$tmpdir/${file}" -C "$tmpdir" || die "extracting ${file} failed"
  fi
  # Release archives have used two layouts: <=v0.9.4 packaged a
  # kern-<os>-<arch>/ subdirectory; >=v0.9.5.2 ships binaries at the
  # archive root. Detect which one we extracted.
  src="$tmpdir"
  if [ -f "$tmpdir/kern-${platform}/kern${exe}" ]; then
    src="$tmpdir/kern-${platform}"
  fi
  if [ ! -f "$src/kern${exe}" ] || [ ! -f "$src/kern-mcp${exe}" ]; then
    die "extracted ${file} but expected binaries not found (looked in $src) — refusing to report success with nothing copied"
  fi
  step "Extracted kern, kern-mcp"

  # Copy to a sibling temp file and mv -f so replacing a running binary during
  # `kern update` does not fail with ETXTBSY ("Text file busy") on Linux.
  install_bin() {
    _ib_src="$1"; _ib_dst="$2"; _ib_name="$3"
    _ib_tmp="${_ib_dst}.new.$$"
    cp "$_ib_src" "$_ib_tmp" || { rm -f "$_ib_tmp"; die "copying $_ib_name to $PREFIX failed"; }
    chmod +x "$_ib_tmp" || { rm -f "$_ib_tmp"; die "chmod $_ib_name failed"; }
    mv -f "$_ib_tmp" "$_ib_dst" || { rm -f "$_ib_tmp"; die "installing $_ib_name to $PREFIX failed"; }
  }
  install_bin "$src/kern${exe}" "$PREFIX/kern${exe}" "kern"
  install_bin "$src/kern-mcp${exe}" "$PREFIX/kern-mcp${exe}" "kern-mcp"
  if [ -f "$src/kern-accel${exe}" ]; then
    install_bin "$src/kern-accel${exe}" "$PREFIX/kern-accel${exe}" "kern-accel"
    step "Installed kern, kern-mcp, kern-accel to $PREFIX"
  elif [ "${KERN_ACCEL:-1}" = "0" ] || [ "${KERN_ACCEL_DISABLE:-0}" = "1" ]; then
    warn "kern-accel${exe} not in archive (KERN_ACCEL=0)"
  else
    [ -d "$HOME/.cargo/bin" ] && PATH="$HOME/.cargo/bin:$PATH"
    if command -v cargo >/dev/null 2>&1; then
      step "kern-accel${exe} not in archive — building locally from ${tag} with cargo..."
      _accel_tmp="$(mktemp -d)"
      if curl -fsSL "https://github.com/${REPO}/archive/refs/tags/${tag}.tar.gz" -o "$_accel_tmp/src.tar.gz" \
        && tar -xzf "$_accel_tmp/src.tar.gz" -C "$_accel_tmp" \
        && _accel_src="$(find "$_accel_tmp" -mindepth 1 -maxdepth 1 -type d | head -1)" \
        && [ -f "$_accel_src/rust/kern-accel/Cargo.toml" ] \
        && cargo build --release --locked --manifest-path "$_accel_src/rust/kern-accel/Cargo.toml" \
        && [ -f "$_accel_src/rust/kern-accel/target/release/kern-accel${exe}" ]; then
        install_bin "$_accel_src/rust/kern-accel/target/release/kern-accel${exe}" "$PREFIX/kern-accel${exe}" "kern-accel"
        step "Built and installed kern-accel${exe} to $PREFIX"
      else
        warn "on-the-fly kern-accel build failed — continuing in pure-Go mode"
      fi
      rm -rf "$_accel_tmp"
    else
      warn "kern-accel${exe} not bundled for ${os}/${arch} and cargo not found — continuing in pure-Go mode (install Rust or use Homebrew for kern-accel)"
    fi
  fi

  post_install_verify "$os"

  install_ok=1
  wire "$PREFIX/kern${exe}" "$mode"
}

restore_backup() {
  [ -n "${backup_dir:-}" ] || return 0
  for b in kern kern-mcp kern-accel; do
    [ -f "$backup_dir/$b${exe}" ] && cp "$backup_dir/$b${exe}" "$PREFIX/$b${exe}" && chmod +x "$PREFIX/$b${exe}"
  done
}

# remove_kern_section excises EXACTLY the kern-managed block(s) from $1,
# preserving every non-kern byte. It mirrors what internal/setup actually
# writes into ~/AGENTS.md, in both formats:
#   - the marker format ("<!-- kern:global-rules begin ... -->" through its
#     matching "<!-- kern:global-rules end -->" line), written by `kern
#     setup --global-rules`, and
#   - the unmarked format written by `kern setup --global` ("# kern usage
#     rules" heading through the next H1). Because that block is only
#     bounded by the next H1 *or EOF*, and user content after it may have
#     no H1 of its own, the excise also honors the kern rules asset's own
#     tail line as the block's end anchor (the global-omit close, or the
#     older pure-Go note) so trailing user content is never swallowed.
# An unbalanced marker block (open without close) exits 2 so the caller can
# abort rather than destroy the file. Prints the cleaned content on stdout.
remove_kern_section() {
  awk '
    mode != "marker" && ($0 ~ /^# kern usage rules/ || $0 ~ /^<!-- kern:global-rules begin/) {
      mode = ($0 ~ /^<!-- kern:global-rules begin/) ? "marker" : "unmarked"
      anchored = 0
      nb = 0
      next
    }
    mode == "marker" {
      if ($0 ~ /^<!-- kern:global-rules end -->/) mode = ""
      next
    }
    mode == "unmarked" {
      if ($0 ~ /^# /) { mode = ""; print; next }
      if ($0 ~ /^<!-- kern:global-omit:end -->[\r]?$/ || $0 ~ /^\(`KERN_MCP_FULL=1` only\)[\r]?\.$/) {
        anchored = 1
        nb = 0
        next
      }
      buf[++nb] = $0
      next
    }
    { print }
    END {
      if (mode == "marker") {
        print "kern: unbalanced kern-managed marker block (no closing \"<!-- kern:global-rules end -->\") in " ARGV[1] > "/dev/stderr"
        exit 2
      }
      if (mode == "unmarked" && anchored) {
        start = 1
        while (start <= nb && buf[start] ~ /^[[:space:]]*$/) start++
        for (i = start; i <= nb; i++) print buf[i]
      }
    }
  ' "$1"
}

# ensure_path appends `export PATH="$PREFIX:$PATH"` to the user's shell rc
# files (idempotently — one line per rc, only when the dir is not already
# present). Best-effort: files that cannot be written are skipped with a
# note, never fatal.
ensure_path() {
  prefix="$1"
  case ":$PATH:" in
    *":$prefix:"*) return 0 ;;
  esac
  line="export PATH=\"$prefix:\$PATH\""
  marker="# added by kern installer"
  for rc in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    [ -f "$rc" ] || [ "$rc" = "$HOME/.profile" ] || continue
    if [ ! -f "$rc" ]; then
      if ! touch "$rc" 2>/dev/null; then continue; fi
    fi
    if grep -qF "PATH=\"$prefix" "$rc" 2>/dev/null; then
      step "$prefix already on PATH in $rc"
      continue
    fi
    {
      printf '\n%s\n' "$marker"
      printf '%s\n' "$line"
    } >> "$rc" 2>/dev/null && {
      step "added $prefix to PATH in $rc (open a new shell to pick it up)"
      export PATH="$prefix:$PATH"
    } || warn "could not write $rc (add '$line' to your PATH manually)"
  done
  return 0
}

cmd_status() {
  platform="$(os_arch 2>/dev/null || echo "$(uname -s)-$(uname -m) (no prebuilt asset)")"
  echo "kern installer status"
  echo "  platform:      ${platform}"
  echo "  channel:       ${CHANNEL}"
  echo "  install dir:   $PREFIX"
  iv="$(installed_version)"
  if [ -n "$iv" ]; then
    echo "  installed:     $iv ($PREFIX/kern)"
  else
    echo "  installed:     (not installed in $PREFIX)"
  fi
  latest="$(get_version 2>/dev/null)"
  [ -n "$latest" ] && echo "  latest release: ${latest}"
  for b in kern kern-mcp; do
    if [ -x "$PREFIX/$b" ]; then
      echo "  $b: present"
    else
      echo "  $b: MISSING"
    fi
  done
}

cmd_uninstall() {
  # Call-time env re-read: sourcing harnesses invoke `KERN_UNINSTALL_MACHINE=1
  # cmd_uninstall` the same way they use ASSUME_YES (the arg parser only runs
  # when the script is dispatched, not sourced). --machine is a compatibility
  # alias: the full uninstall below is the default now.
  if [ "${KERN_UNINSTALL_MACHINE:-0}" = "1" ]; then MACHINE=1; fi
  if [ "${KERN_UNINSTALL_PREFIX_ONLY:-0}" = "1" ]; then PREFIX_ONLY=1; fi
  platform="$(os_arch 2>/dev/null)" || platform=""
  os="${platform%-*}"
  if [ "$os" = "windows" ]; then
    exe=".exe"
  else
    exe=""
  fi
  # Locate the kern binary BEFORE anything else: the wiring and data removal
  # must run while it still exists (command -v first, then this prefix).
  kern_bin=""
  if ! kern_bin="$(command -v kern 2>/dev/null)"; then
    [ -x "$PREFIX/kern" ] && kern_bin="$PREFIX/kern"
  fi
  echo "kern uninstall — removes:"
  for b in kern kern-mcp; do
    [ -f "$PREFIX/$b${exe}" ] && echo "  $PREFIX/$b${exe}"
  done
  if [ "$PREFIX_ONLY" = "1" ]; then
    echo "  PATH rc lines for this prefix only"
    echo "  (CI/scratch mode: agent wiring, ~/.kern, machine secrets and caches stay —"
    echo "   removing those is the default uninstall)"
  else
    if [ -n "$kern_bin" ]; then
      echo "  global agent/git hooks, MCP, rules, skills, editor wiring"
      echo "  kern-managed block in ~/AGENTS.md (non-kern content preserved, backup first)"
    fi
    [ -d "$HOME/.kern" ] && echo "  ~/.kern (indexes, approvals, audit, memory)"
    [ -d "${XDG_CONFIG_HOME:-$HOME/.config}/kern" ] && echo "  ${XDG_CONFIG_HOME:-$HOME/.config}/kern"
    [ -d "$HOME/.cache/kern" ] && echo "  ~/.cache/kern"
    [ -d "$HOME/Library/Application Support/kern" ] && echo "  ~/Library/Application Support/kern (machine secrets)"
    echo "  PATH rc lines for this prefix only (another prefix's lines always survive)"
    echo ""
    echo "requires separate project cleanup (never auto-discovered):"
    echo "  each repository's .kern/, .mcp.json and AGENTS.md wiring — e.g. this one:"
    echo "    kern setup --remove --project --root \"$PWD\""
  fi
  if [ "$ASSUME_YES" != "1" ]; then
    printf 'Proceed? [y/N] '
    read -r answer
    case "$answer" in
      y|Y|yes|YES) ;;
      *) echo "aborted — nothing removed"; exit 0 ;;
    esac
  fi
  if [ "$PREFIX_ONLY" != "1" ]; then
    # Wiring + user data BEFORE deleting the binary: hooks that outlive the
    # binary block every agent session, and `kern setup` needs the binary.
    # Fail-closed: a failed removal aborts before anything is deleted, with
    # the repair command — never a half-uninstall without its repair tool.
    # A binary that predates --data falls back to plain wiring removal; the
    # direct data cleanup below then guarantees the end state either way.
    if [ -n "$kern_bin" ]; then
      if "$kern_bin" setup --remove --data --yes --plain; then
        step "removed kern wiring and user data"
      elif "$kern_bin" setup --remove --yes --plain; then
        warn "installed kern predates --data — wiring removed; removing user data directly"
      else
        die "kern setup --remove failed — nothing was deleted; repair with: $kern_bin setup --remove --data --yes (then re-run this uninstall)"
      fi
    else
      warn "no kern binary found — removing user data directly (agent wiring edits are skipped; re-run this uninstall after a fresh install if any remain)"
    fi
  fi
  for b in kern kern-mcp; do
    rm -f "$PREFIX/$b${exe}" && step "removed $PREFIX/$b${exe}"
  done
  if [ "$PREFIX_ONLY" != "1" ]; then
    # ~/AGENTS.md: back up first, then excise EXACTLY the kern-managed block
    # (both formats), preserving every non-kern byte. Messages are honest: the
    # file is only deleted when it contained nothing but the kern block, and
    # the backup path is always reported. (A modern `setup --remove --data`
    # above already did this — the guards make it a quiet no-op then; this
    # direct pass guarantees the end state for old and missing binaries.)
    if [ -f "$HOME/AGENTS.md" ]; then
      if grep -qE "^# kern usage rules|^<!-- kern:global-rules begin" "$HOME/AGENTS.md" 2>/dev/null; then
        if ! cp "$HOME/AGENTS.md" "$HOME/AGENTS.md.kern-uninstall.bak"; then
          die "could not back up ~/AGENTS.md to ~/AGENTS.md.kern-uninstall.bak — aborting the AGENTS.md edit (the file was left untouched)"
        fi
        step "backed up ~/AGENTS.md to ~/AGENTS.md.kern-uninstall.bak"
        cleaned="$(remove_kern_section "$HOME/AGENTS.md")" || die "could not excise the kern-managed block from ~/AGENTS.md — the file was left untouched; original backup at ~/AGENTS.md.kern-uninstall.bak"
        if [ -n "$(printf '%s' "$cleaned" | tr -d '[:space:]')" ]; then
          printf '%s\n' "$cleaned" > "$HOME/AGENTS.md"
          step "removed kern-managed block from ~/AGENTS.md (other content preserved; backup at ~/AGENTS.md.kern-uninstall.bak)"
        else
          rm -f "$HOME/AGENTS.md"
          step "removed ~/AGENTS.md (it contained only the kern-managed block; backup at ~/AGENTS.md.kern-uninstall.bak)"
        fi
      else
        step "no kern-managed block in ~/AGENTS.md — left untouched"
      fi
    else
      step "no ~/AGENTS.md — nothing to remove"
    fi
    # Machine secrets live under os.UserConfigDir(), which is NOT ~/.config on
    # macOS (it is ~/Library/Application Support) and can be relocated by
    # XDG_CONFIG_HOME on Linux. Remove every location: the audit-chain key, the
    # approval signing key/HMAC, and the consumed-approval ledger all live here.
    for cfg in "${XDG_CONFIG_HOME:-$HOME/.config}/kern" "$HOME/Library/Application Support/kern"; do
      if [ -d "$cfg" ]; then
        rm -rf "$cfg" && step "removed $cfg (machine secrets)"
      fi
    done
    if [ -d "$HOME/.cache/kern" ]; then
      rm -rf "$HOME/.cache/kern" && step "removed ~/.cache/kern"
    fi
    # ~/.kern: the state home (indexes, approvals, audit, memory, git hooks).
    # Same belt-and-braces contract as the blocks above: `setup --remove
    # --data` removes it first when it can; this direct pass guarantees the
    # end state regardless of the installed binary's vintage.
    if [ -d "$HOME/.kern" ]; then
      rm -rf "$HOME/.kern" && step "removed ~/.kern (kern state home)"
    fi
  fi
  # PATH rc lines — best-effort, idempotent. F4 (2026-10-28): the uninstall
  # only removes the marker/export pair that names THIS prefix (a scratch
  # KERN_INSTALL_DIR uninstall previously stripped marker lines belonging to
  # the real install, orphaning its exports). This holds in full mode too:
  # another prefix's lines always survive.
  pfx_line_prefix="export PATH=\"$PREFIX:"
  for rc in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    [ -f "$rc" ] || continue
    # Scoped: only rewrite an rc that actually references this prefix, and
    # drop a marker line only when its adjacent export names this prefix.
    if grep -qF "$pfx_line_prefix" "$rc" 2>/dev/null; then
      awk -v pfx="$pfx_line_prefix" '
        { L[NR] = $0 }
        END {
          for (i = 1; i <= NR; i++) {
            if (substr(L[i], 1, length(pfx)) == pfx) continue
            if (L[i] == "# added by kern installer" && substr(L[i+1], 1, length(pfx)) == pfx) continue
            print L[i]
          }
        }' "$rc" > "$rc.kern-new" 2>/dev/null \
        && mv "$rc.kern-new" "$rc" \
        && step "removed kern PATH lines for $PREFIX from $rc"
    fi
  done
  if [ "$PREFIX_ONLY" = "1" ]; then
    echo "kern prefix removed (binaries + PATH lines only — agent wiring and machine state untouched)."
  else
    echo "kern uninstalled. Per-project cleanup (each repo): kern setup --remove --project --root <dir>."
    echo "Re-install any time: the install.sh one-liner, then kern setup."
  fi
}

# preflight_shim is the deliberately dumb fallback for OLD kern binaries
# that predate the hidden `update --preflight` subcommand (curl|sh users on
# a previous release). It can only PROVE "target is newer" via a strict
# 4-component numeric tuple compare; anything it cannot prove — a
# local-build-shaped installed version (Makefile short-hash stamp, "dev",
# or an installed binary whose version is unreadable), a prerelease/build
# suffix, a non-numeric field — is refused unless KERN_FORCE=1. Fail-closed:
# an unprovable upgrade is an aborted upgrade, never a silent overwrite.
preflight_shim() {
pf_cur="$1"
pf_tgt="$2"
if [ "${KERN_FORCE:-0}" = "1" ]; then
warn "preflight (shim): KERN_FORCE=1 — proceeding with ${pf_cur} -> ${pf_tgt}"
return 0
fi
# An installed binary whose version is not readable (installed_version
# found nothing, e.g. a Makefile short-hash stamp) is the #561 overwrite
# class: refuse instead of reinstalling over it.
if [ -z "$pf_cur" ]; then
die "refusing to overwrite an unidentifiable installed build — rebuild via 'make build && make install', or re-run with --force"
fi
# Release-shaped check: a version not starting with 'v' + digits is a
# local build (or unverifiable) — refuse. The trailing '*' lets
# prerelease/build shapes through to the numeric check below, which
# refuses them with the accurate "cannot verify" reason.
case "$pf_cur" in
v[0-9]*.[0-9]*.[0-9]*)
;;
*)
die "refusing to overwrite a local build ('${pf_cur}') — rebuild via 'make build && make install', or re-run with --force"
;;
esac
pf_c="${pf_cur#v}"
pf_t="${pf_tgt#v}"
case "$pf_t" in
[0-9]*.[0-9]*.[0-9]*)
;;
*)
die "cannot verify target '${pf_tgt}' against '${pf_cur}' — re-run with --force to override"
;;
esac
pf_i=0
while [ "$pf_i" -lt 4 ]; do
pf_n=$((pf_i + 1))
pf_cf="$(printf '%s' "$pf_c" | cut -d. -f"$pf_n")"
pf_tf="$(printf '%s' "$pf_t" | cut -d. -f"$pf_n")"
[ -n "$pf_cf" ] || pf_cf=0
[ -n "$pf_tf" ] || pf_tf=0
# Strict numeric fields only: a prerelease/build suffix ("3-rc1",
# "3+build") makes the tuple incomparable — refuse rather than guess.
case "$pf_cf" in
*[!0-9]*) die "cannot verify installed version '${pf_cur}' — re-run with --force to override" ;;
esac
case "$pf_tf" in
*[!0-9]*) die "cannot verify target '${pf_tgt}' — re-run with --force to override" ;;
esac
if [ "$pf_cf" -gt "$pf_tf" ]; then
die "downgrade refused: ${pf_cur} -> ${pf_tgt} — pass --pin ${pf_tgt} to downgrade deliberately"
fi
if [ "$pf_cf" -lt "$pf_tf" ]; then
return 0 # target strictly newer — allow
fi
pf_i=$((pf_i + 1))
done
step "already at ${pf_tgt} — nothing to do"
return 0
}
cmd_upgrade() {
target="$(get_version)"
[ -n "$target" ] || die "could not resolve the target version"
# Fresh install only when nothing is installed: a present-but-unreadable
# installed version (the #561 hash-stamp case) must NOT be treated as
# "not installed" — the preflight gate below decides it instead.
if [ ! -x "$PREFIX/kern" ]; then
warn "kern is not installed in $PREFIX — running a fresh install"
install_release upgrade
return 0
fi
current="$(installed_version)"
# Preflight gate (Stage A release-channel policy): the installed binary —
# when it carries the hidden `update --preflight` subcommand — decides
# (installed, target) itself: exit 0 = allow/no-op, 3 = deny (abort unless
# KERN_FORCE=1), 2 = old binary without the subcommand (fall back to the
# dumb shim above). The verdict output is captured so a deny's reason is
# surfaced to the user instead of swallowed. Every use of $target/$current
# is quoted: they arrive from the network (tag) or `kern version` output
# and must never be word-split or re-interpreted (hostile-input discipline).
pf_out="$("$PREFIX/kern" update --preflight "$target" 2>&1)"
pf_rc=$?
if [ "$pf_rc" = "0" ]; then
[ -n "$pf_out" ] && printf '%s\n' "$pf_out"
else
if [ "$pf_rc" = "3" ]; then
if [ "${KERN_FORCE:-0}" != "1" ]; then
printf '%s\n' "$pf_out" >&2
die "update refused by kern preflight (reason above); re-run with --force to overwrite"
fi
warn "preflight refused — continuing because KERN_FORCE=1"
elif [ "$pf_rc" = "2" ]; then
preflight_shim "$current" "$target"
else
die "kern preflight failed (exit $pf_rc); re-run with --force to override"
fi
fi
# Normalize (strip leading v) for the no-op equality check below.
cur="${current#v}"; tgt="${target#v}"
if [ "$cur" = "$tgt" ]; then
step "already at ${target} — nothing to do"
return 0
fi
echo
box_top "kern upgrade"
box_line "transition: ${current} -> ${target}"
box_bottom
install_release upgrade
}

# The dispatch runs when the script is executed as a program. Sourcing the
# script with KERN_SKIP_DISPATCH=1 (a testing override, like KERN_OS/KERN_ARCH)
# loads the functions only, so a harness can exercise get_version /
# pick_highest / tag_names against a fixed tag list without side effects.
if [ "${KERN_SKIP_DISPATCH:-0}" != "1" ]; then
  # F7(c): reject RE2-only channel regexes EAGERLY, once, OUTSIDE any $(...)
  # command substitution — a `die` inside get_version's substitution used to
  # be swallowed, letting the install proceed via `go install @latest` with
  # exit 0. A pinned KERN_VERSION ignores the channel entirely, so it is
  # exempt.
  if [ "$VERSION" = "latest" ] && channel_re2_only "$CHANNEL"; then
    die "channel '$CHANNEL' uses RE2-only regex syntax (\\d, \\w, \\s, \\b, (?i), ...) that this installer's POSIX-ERE grep does not support; use the ERE spelling instead — [0-9] for \\d, [A-Za-z0-9_] for \\w, case-insensitive classes like [A-Za-z]"
  fi
  case "$OP" in
  status)    cmd_status ;;
  uninstall) cmd_uninstall ;;
  upgrade)   cmd_upgrade ;;
  install)   install_release install ;;
esac
fi
