#!/usr/bin/env bash
# scripts/build-accel-target.sh — build kern-accel for one <os>/<arch> target
# and write dist/kern-accel-<os>-<arch>[.exe] for scripts/bundle-release-accel.py.
#
# Usage:
#   scripts/build-accel-target.sh <os/arch> [dist_dir]
#
# Examples:
#   scripts/build-accel-target.sh linux/amd64 dist
#   scripts/build-accel-target.sh linux/arm64 dist
#   scripts/build-accel-target.sh windows/amd64 dist
#   scripts/build-accel-target.sh darwin/arm64 dist   # run on macOS
#   scripts/build-accel-target.sh windows/arm64 dist  # run with MSVC ARM64 tools
set -euo pipefail

if [ $# -lt 1 ]; then
  echo "usage: $0 <os/arch> [dist_dir]" >&2
  exit 2
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[ -d "$HOME/.cargo/bin" ] && export PATH="$HOME/.cargo/bin:$PATH"

TARGET="$1"
OS="${TARGET%/*}"
ARCH="${TARGET#*/}"
DIST_DIR="${2:-$REPO_ROOT/dist}"
EXT=""
[ "$OS" = "windows" ] && EXT=".exe"

mkdir -p "$DIST_DIR"

HOST_OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$HOST_OS" in mingw*|msys*|cygwin*) HOST_OS="windows" ;; esac
HOST_ARCH="$(uname -m)"
case "$HOST_ARCH" in x86_64|amd64) HOST_ARCH="amd64" ;; aarch64|arm64) HOST_ARCH="arm64" ;; esac

case "$OS/$ARCH" in
  linux/amd64)   RTARGET="x86_64-unknown-linux-gnu" ;;
  linux/arm64)   RTARGET="aarch64-unknown-linux-gnu" ;;
  darwin/amd64)  RTARGET="x86_64-apple-darwin" ;;
  darwin/arm64)  RTARGET="aarch64-apple-darwin" ;;
  windows/amd64) RTARGET="x86_64-pc-windows-gnu" ;;
  windows/arm64) RTARGET="aarch64-pc-windows-msvc" ;;
  *)
    echo "error: unsupported target '${OS}/${ARCH}'" >&2
    exit 2
    ;;
esac

if ! command -v cargo >/dev/null 2>&1; then
  echo "error: cargo not found on PATH" >&2
  exit 1
fi

OUT_BIN="$DIST_DIR/kern-accel-${OS}-${ARCH}${EXT}"
MANIFEST="$REPO_ROOT/rust/kern-accel/Cargo.toml"

if [ "$OS" = "$HOST_OS" ] && [ "$ARCH" = "$HOST_ARCH" ]; then
  if [ "$OS" = "windows" ] && rustup toolchain list 2>/dev/null | grep -q "stable-x86_64-pc-windows-gnu"; then
    cargo +stable-x86_64-pc-windows-gnu build --release --manifest-path "$MANIFEST"
  else
    cargo build --release --manifest-path "$MANIFEST"
  fi
  cp "$REPO_ROOT/rust/kern-accel/target/release/kern-accel${EXT}" "$OUT_BIN"
else
  if ! rustup target list --installed 2>/dev/null | grep -qx "$RTARGET"; then
    echo "error: Rust target '${RTARGET}' is not installed (run: rustup target add ${RTARGET})" >&2
    exit 1
  fi
  local_env=()
  if [ "$RTARGET" = "aarch64-unknown-linux-gnu" ] && command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
    local_env+=("CARGO_TARGET_AARCH64_UNKNOWN_LINUX_GNU_LINKER=aarch64-linux-gnu-gcc" "CC_aarch64_unknown_linux_gnu=aarch64-linux-gnu-gcc")
  fi
  if [ "$RTARGET" = "x86_64-pc-windows-gnu" ] && command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
    local_env+=("CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER=x86_64-w64-mingw32-gcc" "CC_x86_64_pc_windows_gnu=x86_64-w64-mingw32-gcc")
  fi
  env ${local_env[@]+"${local_env[@]}"} cargo build --release --target "$RTARGET" --manifest-path "$MANIFEST"
  cp "$REPO_ROOT/rust/kern-accel/target/${RTARGET}/release/kern-accel${EXT}" "$OUT_BIN"
fi

echo "built: $OUT_BIN"
