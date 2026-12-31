#!/usr/bin/env bash
set -euo pipefail

# Build LDQRemoteAudio.driver (CoreAudio HAL AudioServerPlugIn) as a universal
# (arm64 + x86_64) or single-arch macOS bundle.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_DIR=""
ARCH="universal"
VERSION="1.0.0"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --arch) ARCH="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    -h|--help)
      echo "Usage: build_driver.sh --out-dir <dir> [--arch universal|arm64|x86_64] [--version <semver>]"
      exit 0
      ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "$OUT_DIR" ]]; then
  echo "ERROR: --out-dir is required" >&2
  exit 2
fi

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "ERROR: build_driver.sh must run on macOS" >&2
  exit 1
fi

ARCH_FLAGS=()
case "$ARCH" in
  universal|all)
    ARCH_FLAGS=(-arch arm64 -arch x86_64)
    ;;
  arm64)
    ARCH_FLAGS=(-arch arm64)
    ;;
  x86_64|amd64)
    ARCH_FLAGS=(-arch x86_64)
    ;;
  *)
    echo "ERROR: unsupported arch: $ARCH" >&2
    exit 2
    ;;
esac

BUNDLE_DIR="${OUT_DIR}/LDQRemoteAudio.driver"
rm -rf "$BUNDLE_DIR"
mkdir -p "${BUNDLE_DIR}/Contents/MacOS"
cp "${SCRIPT_DIR}/Info.plist" "${BUNDLE_DIR}/Contents/Info.plist"

CLEAN_VER="${VERSION#v}"
if [[ -n "$CLEAN_VER" ]]; then
  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString ${CLEAN_VER}" "${BUNDLE_DIR}/Contents/Info.plist" >/dev/null 2>&1 || true
  /usr/libexec/PlistBuddy -c "Set :CFBundleVersion ${CLEAN_VER}" "${BUNDLE_DIR}/Contents/Info.plist" >/dev/null 2>&1 || true
fi

clang -std=c11 -O2 -Wall -Wextra -Werror \
  -bundle "${ARCH_FLAGS[@]}" -mmacosx-version-min=13.0 \
  -framework CoreAudio -framework CoreFoundation \
  "${SCRIPT_DIR}/LDQRemoteAudio.c" \
  -o "${BUNDLE_DIR}/Contents/MacOS/LDQRemoteAudio"

chmod 0755 "${BUNDLE_DIR}/Contents/MacOS/LDQRemoteAudio"
echo "[audio-driver] Built ${BUNDLE_DIR} (${ARCH}, version=${CLEAN_VER})"
