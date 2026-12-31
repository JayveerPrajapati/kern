#!/usr/bin/env bash
# scripts/build-release-local.sh — build release assets locally for any tag/version
#
# Usage:
#   scripts/build-release-local.sh [VERSION]
#
# Examples:
#   scripts/build-release-local.sh           # auto-detects current git tag or branch/commit
#   scripts/build-release-local.sh v0.9.12   # explicit version
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"
[ -d "$HOME/.cargo/bin" ] && export PATH="$HOME/.cargo/bin:$PATH"

# Determine target version/tag:
# 1. First positional argument ($1) if provided
# 2. Exact git tag at HEAD (git describe --exact-match --tags)
# 3. Fallback to latest tag or short commit SHA
if [ -n "${1:-}" ]; then
  TAG="$1"
elif git describe --exact-match --tags HEAD >/dev/null 2>&1; then
  TAG="$(git describe --exact-match --tags HEAD)"
else
  TAG="$(git describe --tags --always 2>/dev/null || echo "dev")"
fi

DIST_DIR="$REPO_ROOT/dist"

echo "==> Preparing release build for version: ${TAG}"
rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

TARGETS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
  "windows/arm64"
)

LDFLAGS="-s -w -X main.version=${TAG} -X github.com/JayveerPrajapati/kern/internal/version.Version=${TAG}"

HOST_OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$HOST_OS" in mingw*|msys*|cygwin*) HOST_OS="windows" ;; esac
HOST_ARCH="$(uname -m)"
case "$HOST_ARCH" in x86_64|amd64) HOST_ARCH="amd64" ;; aarch64|arm64) HOST_ARCH="arm64" ;; esac

rust_target_for() {
  case "$1/$2" in
    linux/amd64)   echo "x86_64-unknown-linux-gnu" ;;
    linux/arm64)   echo "aarch64-unknown-linux-gnu" ;;
    darwin/amd64)  echo "x86_64-apple-darwin" ;;
    darwin/arm64)  echo "aarch64-apple-darwin" ;;
    windows/amd64) echo "x86_64-pc-windows-gnu" ;;
    windows/arm64) echo "aarch64-pc-windows-msvc" ;;
    *)             echo "" ;;
  esac
}

MISSING_ACCEL=()

build_accel_into() {
  local os="$1" arch="$2" out_dir="$3"
  local ext=""
  [ "$os" = "windows" ] && ext=".exe"
  if ! command -v cargo >/dev/null 2>&1 || [ ! -f "$REPO_ROOT/rust/kern-accel/Cargo.toml" ]; then
    echo "    (skipping kern-accel: cargo not found)"
    MISSING_ACCEL+=("${os}/${arch}")
    return 0
  fi
  local rtarget
  rtarget="$(rust_target_for "$os" "$arch")"
  if [ "$os" = "$HOST_OS" ] && [ "$arch" = "$HOST_ARCH" ]; then
    if [ "$os" = "windows" ] && rustup toolchain list 2>/dev/null | grep -q "stable-x86_64-pc-windows-gnu"; then
      echo "    + building kern-accel (${os}/${arch}, gnu)..."
      cargo +stable-x86_64-pc-windows-gnu build --release --manifest-path "$REPO_ROOT/rust/kern-accel/Cargo.toml"
    else
      echo "    + building kern-accel (${os}/${arch}, native)..."
      cargo build --release --manifest-path "$REPO_ROOT/rust/kern-accel/Cargo.toml"
    fi
    cp "$REPO_ROOT/rust/kern-accel/target/release/kern-accel${ext}" "$out_dir/kern-accel${ext}"
  elif [ -n "$rtarget" ] && rustup target list --installed 2>/dev/null | grep -qx "$rtarget"; then
    echo "    + building kern-accel (${os}/${arch}, cross ${rtarget})..."
    local -a cargo_env=()
    if [ "$rtarget" = "aarch64-unknown-linux-gnu" ] && command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
      cargo_env+=("CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER=aarch64-linux-gnu-gcc" "CC_aarch64_unknown_linux_gnu=aarch64-linux-gnu-gcc")
    fi
    if [ "$rtarget" = "x86_64-pc-windows-gnu" ] && command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
      cargo_env+=("CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER=x86_64-w64-mingw32-gcc" "CC_x86_64_pc_windows_gnu=x86_64-w64-mingw32-gcc")
    fi
    if env ${cargo_env[@]+"${cargo_env[@]}"} cargo build --release --target "$rtarget" --manifest-path "$REPO_ROOT/rust/kern-accel/Cargo.toml"; then
      cp "$REPO_ROOT/rust/kern-accel/target/${rtarget}/release/kern-accel${ext}" "$out_dir/kern-accel${ext}"
    else
      echo "    (error: cross-build kern-accel for ${rtarget} failed)"
      MISSING_ACCEL+=("${os}/${arch}")
    fi
  else
    echo "    (note: kern-accel skipped for ${os}/${arch}; install Rust target '${rtarget}' or build on native runner)"
    MISSING_ACCEL+=("${os}/${arch}")
  fi
}

for target in "${TARGETS[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  dir="$REPO_ROOT/kern-${os}-${arch}"
  rm -rf "$dir"
  mkdir -p "$dir"

  echo "--> Compiling ${os}/${arch}..."
  if [ "$os" = "windows" ]; then
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 \
      go build -buildvcs=false -trimpath -tags "sqlite,notreesitter" \
      -ldflags "$LDFLAGS" -o "$dir/kern.exe" ./cmd/kern
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 \
      go build -buildvcs=false -trimpath -tags "sqlite,notreesitter" \
      -ldflags "$LDFLAGS" -o "$dir/kern-mcp.exe" ./cmd/kern-mcp
    build_accel_into "$os" "$arch" "$dir"

    python3 -c "import zipfile, os, sys; out, d = sys.argv[1], sys.argv[2]; z = zipfile.ZipFile(out, 'w', zipfile.ZIP_DEFLATED); [z.write(os.path.join(d, f), f) for f in os.listdir(d)]; z.close()" "$DIST_DIR/kern-${os}-${arch}.zip" "$dir"
  else
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 \
      go build -buildvcs=false -trimpath -tags "sqlite,notreesitter" \
      -ldflags "$LDFLAGS" -o "$dir/kern" ./cmd/kern
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 \
      go build -buildvcs=false -trimpath -tags "sqlite,notreesitter" \
      -ldflags "$LDFLAGS" -o "$dir/kern-mcp" ./cmd/kern-mcp
    build_accel_into "$os" "$arch" "$dir"

    tar -czf "$DIST_DIR/kern-${os}-${arch}.tar.gz" -C "$dir" .
  fi
  rm -rf "$dir"
done

echo "--> Generating dist/SHA256SUMS..."
(cd "$DIST_DIR" && sha256sum kern-*.tar.gz kern-*.zip) > "$DIST_DIR/SHA256SUMS"

# Optional: SPDX SBOMs per archive (requires syft)
if command -v syft >/dev/null 2>&1; then
  echo "--> Generating SPDX SBOMs (syft)..."
  for f in "$DIST_DIR"/kern-*.tar.gz "$DIST_DIR"/kern-*.zip; do
    [ -f "$f" ] || continue
    syft "file:${f}" -o "spdx-json=${f}.spdx.json"
  done
else
  echo "    (skipping SPDX SBOMs: syft not installed)"
fi

# Optional: Cosign blob signing (requires cosign + COSIGN_KEY env var)
if command -v cosign >/dev/null 2>&1 && [ -n "${COSIGN_KEY:-}" ]; then
  echo "--> Signing release assets with Cosign..."
  cosign sign-blob --yes --key "$COSIGN_KEY" --bundle "$DIST_DIR/SHA256SUMS.sigstore.json" "$DIST_DIR/SHA256SUMS"
  for f in "$DIST_DIR"/kern-*.tar.gz "$DIST_DIR"/kern-*.zip; do
    [ -f "$f" ] || continue
    cosign sign-blob --yes --key "$COSIGN_KEY" --bundle "${f}.sigstore.json" "$f"
  done
else
  echo "    (skipping Cosign signatures: install cosign and set COSIGN_KEY to sign locally)"
fi

# Package manifests: Scoop + WinGet (reuses scripts/update-package-manifests.py)
if command -v python3 >/dev/null 2>&1 && [ -f "$REPO_ROOT/scripts/update-package-manifests.py" ]; then
  echo "--> Generating Scoop + WinGet manifests..."
  mkdir -p "$DIST_DIR/manifests"
  python3 "$REPO_ROOT/scripts/update-package-manifests.py" --tag "$TAG" --dist "$DIST_DIR" --out "$DIST_DIR/manifests" || \
    echo "    (warn: manifest generation failed; check scripts/update-package-manifests.py)"
fi

# Homebrew formula (dist/kern.rb) using the GitHub source archive SHA-256
if command -v curl >/dev/null 2>&1 && [ -f "$REPO_ROOT/homebrew/kern.rb" ]; then
  REPO_SLUG="${KERN_REPO:-JayveerPrajapati/kern}"
  SRC_TAR="$(mktemp)"
  if curl -fsSL "https://github.com/${REPO_SLUG}/archive/refs/tags/${TAG}.tar.gz" -o "$SRC_TAR" 2>/dev/null; then
    SRC_SHA="$(sha256sum "$SRC_TAR" | awk '{print $1}')"
    sed -e "s|__KERN_VERSION__|${TAG}|g" \
        -e "s|__KERN_SHA256__|${SRC_SHA}|" \
        -e "s|JayveerPrajapati/kern|${REPO_SLUG}|g" \
        "$REPO_ROOT/homebrew/kern.rb" > "$DIST_DIR/kern.rb"
    echo "--> Generated dist/kern.rb (source sha256: ${SRC_SHA})"
  else
    echo "    (skipping dist/kern.rb: tag ${TAG} source archive not yet reachable on GitHub)"
  fi
  rm -f "$SRC_TAR"
fi

echo "==> Done building release assets for ${TAG}!"
echo "    Note: kern-accel is required by default in v0.10.0+; bundle missing"
echo "    per-OS kern-accel binaries (e.g. via scripts/bundle-release-accel.py"
echo "    or Kiri Linux build) before publishing manual release archives."
echo "Assets generated in: $DIST_DIR"
ls -lh "$DIST_DIR"

if [ "${#MISSING_ACCEL[@]}" -gt 0 ] && [ "${KERN_ALLOW_PARTIAL:-0}" != "1" ]; then
  echo ""
  echo "error: incomplete local release — missing kern-accel for: ${MISSING_ACCEL[*]}" >&2
  echo "       Bundle the missing sidecars via scripts/bundle-release-accel.py, or set" >&2
  echo "       KERN_ALLOW_PARTIAL=1 to acknowledge Go-only archives for those targets." >&2
  exit 1
fi
