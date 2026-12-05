#!/usr/bin/env bash
set -euo pipefail

# Build, version-stamp, sign, and package LDQ远程.app into macOS release artifacts
# (.dmg, -portable.zip, and optional .tar.gz) matching tools/ci/build-manifest.mjs.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

ARCH="arm64"
SEMVER="0.1.9"
ARTIFACT_TAG=""
OUT_DIR="${REPO_ROOT}/dist"
FORMATS="dmg,zip"
P12_PATH=""
IDENTITY="${APPLE_CODESIGN_IDENTITY:-}"
EXPECTED_SHA1="${LDQ_MACOS_CERT_SHA1:-}"
REQUIRE_CERT=0
PREBUILT_BIN_DIR=""

usage() {
  cat << 'EOF'
Usage: package-macos-release.sh [options]

Options:
  --arch <arm64|amd64>       Target macOS architecture (default: arm64)
  --version <semver>         Semantic version e.g. 0.2.0 (default: 0.1.9)
  --tag <artifact_tag>       Filename version tag (default: v<version>)
  --out-dir <dir>            Output directory (default: dist)
  --formats <list>           Comma-separated: dmg,zip,tar (default: dmg,zip)
  --prebuilt-bin-dir <dir>   Optional dir with ldq-remote, ldq-remote-service, ldq-remote-streamer
  --p12 <file>               Optional .p12 file (otherwise reads LDQ_MACOS_P12_BASE64 env)
  --identity <name|sha1>     Optional Keychain identity
  --expected-sha1 <hex>      Optional expected cert SHA-1
  --require-cert             Fail if no persistent signing certificate is configured
  -h, --help                 Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) ARCH="$2"; shift 2 ;;
    --version) SEMVER="$2"; shift 2 ;;
    --tag) ARTIFACT_TAG="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --formats) FORMATS="$2"; shift 2 ;;
    --prebuilt-bin-dir) PREBUILT_BIN_DIR="$2"; shift 2 ;;
    --p12) P12_PATH="$2"; shift 2 ;;
    --identity) IDENTITY="$2"; shift 2 ;;
    --expected-sha1) EXPECTED_SHA1="$2"; shift 2 ;;
    --require-cert) REQUIRE_CERT=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

CLEAN_SEMVER="${SEMVER#v}"
CLEAN_SEMVER="${CLEAN_SEMVER#darwin-v}"
if [[ -z "$ARTIFACT_TAG" ]]; then
  ARTIFACT_TAG="v${CLEAN_SEMVER}"
fi

SWIFT_ARCH="$ARCH"
GO_ARCH="$ARCH"
if [[ "$ARCH" == "x86_64" || "$ARCH" == "amd64" ]]; then
  ARCH="amd64"
  GO_ARCH="amd64"
  SWIFT_ARCH="x86_64"
elif [[ "$ARCH" == "arm64" ]]; then
  GO_ARCH="arm64"
  SWIFT_ARCH="arm64"
else
  echo "ERROR: unsupported arch: $ARCH (expected arm64 or amd64)" >&2
  exit 2
fi

STAGE_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/ldq-mac-pkg-XXXXXX")"
cleanup() {
  rm -rf "$STAGE_ROOT"
}
trap cleanup EXIT

APP_STAGE="${STAGE_ROOT}/bundle"
APP_DIR="${APP_STAGE}/LDQ远程.app"
MACOS_DIR="${APP_DIR}/Contents/MacOS"
RES_DIR="${APP_DIR}/Contents/Resources"
mkdir -p "$MACOS_DIR" "$RES_DIR/zh_CN.lproj" "$RES_DIR/en.lproj" "$OUT_DIR"

VERSION_TAG="v${CLEAN_SEMVER}"
GO_LDFLAGS="-s -w -X com.ldq/ldq-tunnel.AppVersion=${VERSION_TAG} -X main.appVersion=${VERSION_TAG}"

if [[ -n "$PREBUILT_BIN_DIR" ]]; then
  cp "${PREBUILT_BIN_DIR}/ldq-remote" "${MACOS_DIR}/ldq-remote"
  cp "${PREBUILT_BIN_DIR}/ldq-remote-service" "${MACOS_DIR}/ldq-remote-service"
  cp "${PREBUILT_BIN_DIR}/ldq-remote-streamer" "${MACOS_DIR}/ldq-remote-streamer"
else
  echo "[pkg] Building ldq-remote-service (darwin/${GO_ARCH} ${VERSION_TAG})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$GO_ARCH" go build -ldflags="$GO_LDFLAGS" -o "${MACOS_DIR}/ldq-remote-service" ./cmd/ldq-remote-service
  )

  echo "[pkg] Building ldq-remote-streamer (darwin/${SWIFT_ARCH})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-streamer-macos"
    swift build -c release --arch "$SWIFT_ARCH"
    BIN_DIR="$(swift build -c release --arch "$SWIFT_ARCH" --show-bin-path)"
    cp "${BIN_DIR}/ldq-remote-streamer" "${MACOS_DIR}/ldq-remote-streamer"
  )

  echo "[pkg] Building ldq-remote desktop app (darwin/${GO_ARCH} ${VERSION_TAG})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote"
    CGO_ENABLED=1 GOOS=darwin GOARCH="$GO_ARCH" go build -tags desktop,production -ldflags="$GO_LDFLAGS" -o "${MACOS_DIR}/ldq-remote" .
  )
fi

chmod +x "${MACOS_DIR}/ldq-remote" "${MACOS_DIR}/ldq-remote-service" "${MACOS_DIR}/ldq-remote-streamer"
cp "${REPO_ROOT}/tools/ldq-remote/assets/appicon.icns" "${RES_DIR}/appicon.icns"

cat > "${RES_DIR}/zh_CN.lproj/InfoPlist.strings" << 'EOF'
CFBundleName = "LDQ远程";
CFBundleDisplayName = "LDQ远程";
EOF
cp "${RES_DIR}/zh_CN.lproj/InfoPlist.strings" "${RES_DIR}/en.lproj/InfoPlist.strings"

cat > "${APP_DIR}/Contents/Info.plist" << EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>LDQ远程</string>
  <key>CFBundleExecutable</key>
  <string>ldq-remote</string>
  <key>CFBundleIconFile</key>
  <string>appicon</string>
  <key>CFBundleIdentifier</key>
  <string>com.ldq.remote.desktop</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>LDQ远程</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${CLEAN_SEMVER}</string>
  <key>CFBundleVersion</key>
  <string>${CLEAN_SEMVER}</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSPrincipalClass</key>
  <string>NSApplication</string>
  <key>NSScreenCaptureUsageDescription</key>
  <string>LDQ远程 需要屏幕录制权限以便远控端实时查看桌面画面并捕获系统音频。</string>
</dict>
</plist>
EOF

SIGN_ARGS=(--app "$APP_DIR")
[[ -n "$P12_PATH" ]] && SIGN_ARGS+=(--p12 "$P12_PATH")
[[ -n "$IDENTITY" ]] && SIGN_ARGS+=(--identity "$IDENTITY")
[[ -n "$EXPECTED_SHA1" ]] && SIGN_ARGS+=(--expected-sha1 "$EXPECTED_SHA1")
[[ "$REQUIRE_CERT" -eq 1 ]] && SIGN_ARGS+=(--require-cert)

"${SCRIPT_DIR}/sign-macos-app.sh" "${SIGN_ARGS[@]}"

if [[ ",${FORMATS}," == *",zip,"* ]]; then
  ZIP_OUT="${OUT_DIR}/ldq-remote-${ARTIFACT_TAG}-darwin-${ARCH}-portable.zip"
  rm -f "$ZIP_OUT"
  /usr/bin/ditto -c -k --norsrc --keepParent "$APP_DIR" "$ZIP_OUT"
  echo "[pkg] Created portable zip: ${ZIP_OUT}"
fi

if [[ ",${FORMATS}," == *",dmg,"* ]]; then
  DMG_STAGE="${STAGE_ROOT}/dmg-src"
  mkdir -p "$DMG_STAGE"
  /usr/bin/ditto "$APP_DIR" "${DMG_STAGE}/LDQ远程.app"
  ln -s /Applications "${DMG_STAGE}/Applications"
  DMG_OUT="${OUT_DIR}/ldq-remote-${ARTIFACT_TAG}-darwin-${ARCH}.dmg"
  rm -f "$DMG_OUT"
  /usr/bin/hdiutil create -volname "LDQ远程" -srcfolder "$DMG_STAGE" -ov -format UDZO "$DMG_OUT" >/dev/null
  echo "[pkg] Created disk image: ${DMG_OUT}"
fi

if [[ ",${FORMATS}," == *",tar,"* ]]; then
  TAR_OUT="${OUT_DIR}/ldq-remote-${ARTIFACT_TAG}-darwin-${ARCH}.tar.gz"
  rm -f "$TAR_OUT"
  tar -czf "$TAR_OUT" -C "$APP_STAGE" "LDQ远程.app"
  echo "[pkg] Created tarball: ${TAR_OUT}"
fi
