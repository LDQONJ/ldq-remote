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
FORMATS="dmg,pkg,zip"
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
  --formats <list>           Comma-separated: dmg,pkg,zip,tar (default: dmg,pkg,zip)
  --prebuilt-bin-dir <dir>   Optional dir with ldq-remote, ldq-remote-service, ldq-remote-streamer, ldq-remote-viewer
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
HELPERS_DIR="${APP_DIR}/Contents/Helpers"
RES_DIR="${APP_DIR}/Contents/Resources"
TERM_APP_DIR="${HELPERS_DIR}/LDQ远程终端.app"
TERM_APP_MACOS_DIR="${TERM_APP_DIR}/Contents/MacOS"
TERM_APP_RES_DIR="${TERM_APP_DIR}/Contents/Resources"
SVC_APP_DIR="${HELPERS_DIR}/LDQ远程后台服务.app"
SVC_APP_MACOS_DIR="${SVC_APP_DIR}/Contents/MacOS"
SVC_APP_RES_DIR="${SVC_APP_DIR}/Contents/Resources"
mkdir -p "$MACOS_DIR" "$HELPERS_DIR" "$SVC_APP_MACOS_DIR" "$SVC_APP_RES_DIR/zh_CN.lproj" "$SVC_APP_RES_DIR/en.lproj" "$RES_DIR/zh_CN.lproj" "$RES_DIR/en.lproj" "$OUT_DIR"

VERSION_TAG="v${CLEAN_SEMVER}"
GO_LDFLAGS="-s -w -X com.ldq/ldq-tunnel.AppVersion=${VERSION_TAG} -X main.appVersion=${VERSION_TAG}"

if [[ -n "$PREBUILT_BIN_DIR" ]]; then
  cp "${PREBUILT_BIN_DIR}/ldq-remote" "${MACOS_DIR}/ldq-remote"
  cp "${PREBUILT_BIN_DIR}/ldq-remote-service" "${SVC_APP_MACOS_DIR}/ldq-remote-service"
  cp "${PREBUILT_BIN_DIR}/ldq-remote-streamer" "${HELPERS_DIR}/ldq-remote-streamer"
  if [[ -f "${PREBUILT_BIN_DIR}/ldq-remote-viewer" ]]; then
    cp "${PREBUILT_BIN_DIR}/ldq-remote-viewer" "${HELPERS_DIR}/ldq-remote-viewer"
  fi
  if [[ -f "${PREBUILT_BIN_DIR}/ldq-term-viewer" ]]; then
    mkdir -p "$TERM_APP_MACOS_DIR"
    cp "${PREBUILT_BIN_DIR}/ldq-term-viewer" "${TERM_APP_MACOS_DIR}/ldq-term-viewer"
  fi
  if [[ -f "${PREBUILT_BIN_DIR}/ldq-term-host" ]]; then
    cp "${PREBUILT_BIN_DIR}/ldq-term-host" "${HELPERS_DIR}/ldq-term-host"
  fi
else
  echo "[pkg] Building ldq-remote-service & ldq-term-host (darwin/${GO_ARCH} ${VERSION_TAG})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$GO_ARCH" go build -ldflags="$GO_LDFLAGS" -o "${SVC_APP_MACOS_DIR}/ldq-remote-service" ./cmd/ldq-remote-service
    CGO_ENABLED=0 GOOS=darwin GOARCH="$GO_ARCH" go build -ldflags="-s -w -X main.daemonVersion=${VERSION_TAG}" -o "${HELPERS_DIR}/ldq-term-host" ./cmd/ldq-term-host
  )

  echo "[pkg] Building ldq-remote-streamer, ldq-remote-viewer & ldq-term-viewer (darwin/${SWIFT_ARCH})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-streamer-macos"
    # Swift 6.4's default swiftbuild engine stamps LC_BUILD_VERSION sdk = minos (13.0),
    # causing macOS 26/27 to apply legacy 28pt/12pt titlebar metrics; native preserves host SDK.
    SWIFT_BUILD_ARGS=()
    if swift build --help 2>/dev/null | grep -q -- '--build-system'; then
      SWIFT_BUILD_ARGS+=(--build-system native)
    fi
    swift build ${SWIFT_BUILD_ARGS[@]+"${SWIFT_BUILD_ARGS[@]}"} -c release --arch "$SWIFT_ARCH"
    BIN_DIR="$(swift build ${SWIFT_BUILD_ARGS[@]+"${SWIFT_BUILD_ARGS[@]}"} -c release --arch "$SWIFT_ARCH" --show-bin-path)"
    cp "${BIN_DIR}/ldq-remote-streamer" "${HELPERS_DIR}/ldq-remote-streamer"
    cp "${BIN_DIR}/ldq-remote-viewer" "${HELPERS_DIR}/ldq-remote-viewer"
    mkdir -p "$TERM_APP_MACOS_DIR"
    cp "${BIN_DIR}/ldq-term-viewer" "${TERM_APP_MACOS_DIR}/ldq-term-viewer"
  )

  echo "[pkg] Building ldq-remote desktop app (darwin/${GO_ARCH} ${VERSION_TAG})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote"
    CGO_ENABLED=1 GOOS=darwin GOARCH="$GO_ARCH" go build -tags desktop,production -ldflags="$GO_LDFLAGS" -o "${MACOS_DIR}/ldq-remote" .
  )
fi

chmod +x "${MACOS_DIR}/ldq-remote" "${SVC_APP_MACOS_DIR}/ldq-remote-service" "${HELPERS_DIR}/ldq-remote-streamer"
# Keep relative symlink in Contents/MacOS for backward compatibility with older self-updaters & CLI callers.
ln -sfn "../Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" "${MACOS_DIR}/ldq-remote-service"
ln -sfn "../Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" "${MACOS_DIR}/ldq"

cp "${REPO_ROOT}/tools/ldq-remote/assets/appicon.icns" "${SVC_APP_RES_DIR}/appicon.icns"
cat > "${SVC_APP_RES_DIR}/zh_CN.lproj/InfoPlist.strings" << 'EOF'
CFBundleName = "LDQ远程后台服务";
CFBundleDisplayName = "LDQ远程后台服务";
EOF
cp "${SVC_APP_RES_DIR}/zh_CN.lproj/InfoPlist.strings" "${SVC_APP_RES_DIR}/en.lproj/InfoPlist.strings"
cat > "${SVC_APP_DIR}/Contents/Info.plist" << EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>LDQ远程后台服务</string>
  <key>CFBundleExecutable</key>
  <string>ldq-remote-service</string>
  <key>CFBundleIconFile</key>
  <string>appicon</string>
  <key>CFBundleIdentifier</key>
  <string>com.ldq.remote.service</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>LDQ远程后台服务</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${CLEAN_SEMVER}</string>
  <key>CFBundleVersion</key>
  <string>${CLEAN_SEMVER}</string>
  <key>LSBackgroundOnly</key>
  <true/>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
</dict>
</plist>
EOF
if [[ -f "${HELPERS_DIR}/ldq-remote-viewer" ]]; then
  chmod +x "${HELPERS_DIR}/ldq-remote-viewer"
fi
if [[ -f "${TERM_APP_MACOS_DIR}/ldq-term-viewer" ]]; then
  chmod +x "${TERM_APP_MACOS_DIR}/ldq-term-viewer"
  mkdir -p "$TERM_APP_RES_DIR/zh_CN.lproj" "$TERM_APP_RES_DIR/en.lproj"
  cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/TermViewerInfo.plist" "${TERM_APP_DIR}/Contents/Info.plist"
  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString ${CLEAN_SEMVER}" "${TERM_APP_DIR}/Contents/Info.plist"
  /usr/libexec/PlistBuddy -c "Set :CFBundleVersion ${CLEAN_SEMVER}" "${TERM_APP_DIR}/Contents/Info.plist"
  cat > "${TERM_APP_RES_DIR}/zh_CN.lproj/InfoPlist.strings" << 'EOF'
CFBundleName = "LDQ远程终端";
CFBundleDisplayName = "LDQ远程终端";
EOF
  cp "${TERM_APP_RES_DIR}/zh_CN.lproj/InfoPlist.strings" "${TERM_APP_RES_DIR}/en.lproj/InfoPlist.strings"
  if [[ -f "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/termviewericon.icns" ]]; then
    cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/termviewericon.icns" "${TERM_APP_RES_DIR}/termviewericon.icns"
  fi
  if [[ -d "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Sources/ldq-term-viewer/Resources/fonts" ]]; then
    mkdir -p "${TERM_APP_RES_DIR}/fonts"
    cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Sources/ldq-term-viewer/Resources/fonts/"* "${TERM_APP_RES_DIR}/fonts/"
  fi
fi
if [[ -f "${HELPERS_DIR}/ldq-term-host" ]]; then
  chmod +x "${HELPERS_DIR}/ldq-term-host"
fi
cp "${REPO_ROOT}/tools/ldq-remote/assets/appicon.icns" "${RES_DIR}/appicon.icns"
cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/viewericon.icns" "${RES_DIR}/viewericon.icns"
if [[ -f "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/termviewericon.icns" ]]; then
  cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Support/termviewericon.icns" "${RES_DIR}/termviewericon.icns"
fi
if [[ -d "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Sources/ldq-term-viewer/Resources/fonts" ]]; then
  mkdir -p "${RES_DIR}/fonts"
  cp "${REPO_ROOT}/tools/ldq-remote-streamer-macos/Sources/ldq-term-viewer/Resources/fonts/"* "${RES_DIR}/fonts/"
fi
if [[ -f "${REPO_ROOT}/tools/ldq-remote-streamer-macos/AudioDriver/build_driver.sh" ]]; then
  echo "[pkg] Building LDQRemoteAudio.driver (CoreAudio HAL virtual microphone, universal)..."
  bash "${REPO_ROOT}/tools/ldq-remote-streamer-macos/AudioDriver/build_driver.sh" \
    --out-dir "${RES_DIR}" \
    --arch universal \
    --version "${CLEAN_SEMVER}"
fi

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
  <key>CFBundleDocumentTypes</key>
  <array>
    <dict>
      <key>CFBundleTypeName</key>
      <string>LDQ快速发送文件</string>
      <key>CFBundleTypeRole</key>
      <string>Viewer</string>
      <key>LSHandlerRank</key>
      <string>Alternate</string>
      <key>LSItemContentTypes</key>
      <array>
        <string>public.item</string>
      </array>
    </dict>
  </array>
  <key>NSMicrophoneUsageDescription</key>
  <string>开启麦克风重定向后，将本机麦克风声音传给当前远程电脑。</string>
  <key>NSScreenCaptureUsageDescription</key>
  <string>LDQ远程 需要屏幕录制权限以便远控端实时查看桌面画面并捕获系统音频。</string>
  <key>NSDesktopFolderUsageDescription</key>
  <string>LDQ远程 需要访问“桌面”文件夹以便远控端浏览和传输桌面文件。</string>
  <key>NSDocumentsFolderUsageDescription</key>
  <string>LDQ远程 需要访问“文稿”文件夹以便远控端浏览和传输文稿文件。</string>
  <key>NSDownloadsFolderUsageDescription</key>
  <string>LDQ远程 需要访问“下载”文件夹以便远控端浏览和传输下载文件。</string>
  <key>NSRemovableVolumesUsageDescription</key>
  <string>LDQ远程 需要访问可移动宗卷以便远控端浏览和传输外接存储设备文件。</string>
  <key>NSNetworkVolumesUsageDescription</key>
  <string>LDQ远程 需要访问网络宗卷以便远控端浏览和传输网络共享文件。</string>
</dict>
</plist>
EOF

SIGN_ARGS=(--app "$APP_DIR")
[[ -n "$P12_PATH" ]] && SIGN_ARGS+=(--p12 "$P12_PATH")
[[ -n "$IDENTITY" ]] && SIGN_ARGS+=(--identity "$IDENTITY")
[[ -n "$EXPECTED_SHA1" ]] && SIGN_ARGS+=(--expected-sha1 "$EXPECTED_SHA1")
[[ "$REQUIRE_CERT" -eq 1 ]] && SIGN_ARGS+=(--require-cert)

"${SCRIPT_DIR}/sign-macos-app.sh" "${SIGN_ARGS[@]}"
/usr/bin/codesign --verify --deep --strict "$APP_DIR"
if [[ ! -d "${APP_DIR}/Contents/_CodeSignature" ]]; then
  echo "ERROR: signed bundle is missing Contents/_CodeSignature: ${APP_DIR}" >&2
  exit 1
fi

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

if [[ ",${FORMATS}," == *",pkg,"* ]]; then
  PKG_STAGE="${STAGE_ROOT}/pkg"
  PKG_ROOT="${PKG_STAGE}/root"
  PKG_SCRIPTS="${PKG_STAGE}/scripts"
  mkdir -p "$PKG_ROOT" "$PKG_SCRIPTS"
  /usr/bin/ditto "$APP_DIR" "${PKG_ROOT}/LDQ远程.app"

  COMP_PLIST="${PKG_STAGE}/components.plist"
  /usr/bin/pkgbuild --analyze --root "$PKG_ROOT" "$COMP_PLIST" >/dev/null
  /usr/libexec/PlistBuddy -c "Set :0:BundleIsRelocatable false" "$COMP_PLIST" >/dev/null 2>&1 || true
  /usr/libexec/PlistBuddy -c "Set :0:BundleOverwriteAction upgrade" "$COMP_PLIST" >/dev/null 2>&1 || true

  cat > "${PKG_SCRIPTS}/preinstall" << 'EOF'
#!/bin/bash
set -u
if [ "${LDQ_PKG_FROM_SELF_UPDATER:-0}" = "1" ] || [ -f "/var/run/ldq-remote-self-updater.active" ]; then
  exit 0
fi

STATE_FILE="/var/run/ldq-remote-pkg-state.env"
rm -f "$STATE_FILE"

CONSOLE_USER="$(/usr/bin/stat -f '%Su' /dev/console 2>/dev/null || echo "")"
CONSOLE_UID=""
CONSOLE_HOME=""
if [ -n "$CONSOLE_USER" ] && [ "$CONSOLE_USER" != "root" ] && [ "$CONSOLE_USER" != "loginwindow" ]; then
  CONSOLE_UID="$(/usr/bin/id -u "$CONSOLE_USER" 2>/dev/null || echo "")"
  CONSOLE_HOME="$(/usr/bin/dscl . -read "/Users/$CONSOLE_USER" NFSHomeDirectory 2>/dev/null | /usr/bin/awk '{print $2}' || echo "/Users/$CONSOLE_USER")"
fi

SYS_DAEMON_PLIST="/Library/LaunchDaemons/com.ldq.remote.service.plist"
SYS_SVC_BIN="/Library/Application Support/ldq-remote/bin/ldq-remote-service"
USER_SVC_PLIST=""
if [ -n "$CONSOLE_HOME" ]; then
  USER_SVC_PLIST="$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.service.plist"
fi

WAS_INSTALLED=0
if [ -f "$SYS_DAEMON_PLIST" ] || { [ -n "$USER_SVC_PLIST" ] && [ -f "$USER_SVC_PLIST" ]; }; then
  WAS_INSTALLED=1
fi
WAS_RUNNING=0
if /bin/launchctl print "system/com.ldq.remote.service" 2>/dev/null | /usr/bin/grep -q "state = running"; then
  WAS_RUNNING=1
fi
if [ -n "$CONSOLE_UID" ] && /bin/launchctl print "gui/$CONSOLE_UID/com.ldq.remote.service" 2>/dev/null | /usr/bin/grep -q "state = running"; then
  WAS_RUNNING=1
fi
if /usr/bin/pgrep -x "ldq-remote-service" >/dev/null 2>&1; then
  WAS_RUNNING=1
fi

{
  printf 'WAS_INSTALLED=%s\n' "$WAS_INSTALLED"
  printf 'WAS_RUNNING=%s\n' "$WAS_RUNNING"
  printf 'CONSOLE_USER=%s\n' "$CONSOLE_USER"
  printf 'CONSOLE_UID=%s\n' "$CONSOLE_UID"
  printf 'CONSOLE_HOME=%s\n' "$CONSOLE_HOME"
} > "$STATE_FILE"
chmod 600 "$STATE_FILE"

OLD_SVC_BIN=""
if [ -x "/Applications/LDQ远程.app/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Applications/LDQ远程.app/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "$SYS_SVC_BIN" ]; then
  OLD_SVC_BIN="$SYS_SVC_BIN"
elif [ -x "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service"
fi

if [ "$WAS_RUNNING" = "1" ] && [ -n "$OLD_SVC_BIN" ]; then
  "$OLD_SVC_BIN" service notify-updating >/dev/null 2>&1 || true
  /bin/sleep 0.35
fi

if [ -n "$CONSOLE_UID" ]; then
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.service" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.desktop" >/dev/null 2>&1 || true
fi
/bin/launchctl bootout "loginwindow/com.ldq.remote.agent" >/dev/null 2>&1 || true
/bin/launchctl bootout "system/com.ldq.remote.agent" >/dev/null 2>&1 || true
/bin/launchctl bootout "system/com.ldq.remote.service" >/dev/null 2>&1 || true

/usr/bin/pkill -TERM -x "ldq-remote" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-term-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-streamer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-service" >/dev/null 2>&1 || true
/bin/sleep 0.5
/usr/bin/pkill -KILL -x "ldq-remote" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-term-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-streamer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-service" >/dev/null 2>&1 || true

/bin/rm -rf "/Applications/LDQ远程.app"
exit 0
EOF

  cat > "${PKG_SCRIPTS}/postinstall" << 'EOF'
#!/bin/bash
set -u
TARGET_APP="/Applications/LDQ远程.app"
/usr/bin/xattr -dr com.apple.quarantine "$TARGET_APP" >/dev/null 2>&1 || true
/bin/chmod +x "$TARGET_APP/Contents/MacOS/"* >/dev/null 2>&1 || true
if [ -d "$TARGET_APP/Contents/Helpers" ]; then
  /bin/chmod +x "$TARGET_APP/Contents/Helpers/"* >/dev/null 2>&1 || true
fi
if [ -d "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS" ]; then
  /bin/chmod +x "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/"* >/dev/null 2>&1 || true
fi
if [ -d "$TARGET_APP/Contents/Helpers/LDQ远程终端.app/Contents/MacOS" ]; then
  /bin/chmod +x "$TARGET_APP/Contents/Helpers/LDQ远程终端.app/Contents/MacOS/"* >/dev/null 2>&1 || true
fi
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$TARGET_APP" >/dev/null 2>&1 || true
if [ -d "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app" ]; then
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app" >/dev/null 2>&1 || true
fi
if [ -d "$TARGET_APP/Contents/Helpers/LDQ远程终端.app" ]; then
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$TARGET_APP/Contents/Helpers/LDQ远程终端.app" >/dev/null 2>&1 || true
fi

# Install or update bundled CoreAudio HAL virtual microphone driver (no reboot required;
# compares deterministic LDQDriverContentSHA256 to avoid restarting coreaudiod when only
# app version or code-signature timestamp changed, and restarts AirPlayXPCHelper alongside
# coreaudiod to avoid macOS 26.x exponential interruption handler duplication).
AUDIO_DRV_SRC="$TARGET_APP/Contents/Resources/LDQRemoteAudio.driver"
AUDIO_DRV_DST="/Library/Audio/Plug-Ins/HAL/LDQRemoteAudio.driver"
if [ -d "$AUDIO_DRV_SRC" ] && [ -f "$AUDIO_DRV_SRC/Contents/MacOS/LDQRemoteAudio" ]; then
  SRC_ID=""
  SRC_CONTENT_SHA="$(/usr/libexec/PlistBuddy -c 'Print :LDQDriverContentSHA256' "$AUDIO_DRV_SRC/Contents/Info.plist" 2>/dev/null | /usr/bin/tr -d '[:space:]' || true)"
  if [ -n "$SRC_CONTENT_SHA" ]; then
    SRC_ID="content:${SRC_CONTENT_SHA}"
  else
    SRC_BIN_SHA="$(/usr/bin/shasum -a 256 "$AUDIO_DRV_SRC/Contents/MacOS/LDQRemoteAudio" 2>/dev/null | /usr/bin/awk '{print $1}' || true)"
    [ -n "$SRC_BIN_SHA" ] && SRC_ID="bin:${SRC_BIN_SHA}"
  fi
  DST_ID=""
  if [ -f "$AUDIO_DRV_DST/Contents/MacOS/LDQRemoteAudio" ]; then
    DST_CONTENT_SHA="$(/usr/libexec/PlistBuddy -c 'Print :LDQDriverContentSHA256' "$AUDIO_DRV_DST/Contents/Info.plist" 2>/dev/null | /usr/bin/tr -d '[:space:]' || true)"
    if [ -n "$DST_CONTENT_SHA" ]; then
      DST_ID="content:${DST_CONTENT_SHA}"
    else
      DST_BIN_SHA="$(/usr/bin/shasum -a 256 "$AUDIO_DRV_DST/Contents/MacOS/LDQRemoteAudio" 2>/dev/null | /usr/bin/awk '{print $1}' || true)"
      [ -n "$DST_BIN_SHA" ] && DST_ID="bin:${DST_BIN_SHA}"
    fi
  fi
  if [ -n "$SRC_ID" ] && [ "$SRC_ID" != "$DST_ID" ]; then
    /bin/mkdir -p "/Library/Audio/Plug-Ins/HAL" >/dev/null 2>&1 || true
    /bin/rm -rf "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
    if /usr/bin/ditto "$AUDIO_DRV_SRC" "$AUDIO_DRV_DST" >/dev/null 2>&1; then
      /usr/sbin/chown -R root:wheel "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
      /usr/bin/xattr -cr "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
      /usr/bin/killall -9 AirPlayXPCHelper >/dev/null 2>&1 || true
      /usr/bin/killall -9 coreaudiod >/dev/null 2>&1 || true
    fi
  fi
fi

if [ "${LDQ_PKG_FROM_SELF_UPDATER:-0}" = "1" ] || [ -f "/var/run/ldq-remote-self-updater.active" ]; then
  exit 0
fi

WAS_INSTALLED=0
WAS_RUNNING=0
CONSOLE_USER=""
CONSOLE_UID=""
CONSOLE_HOME=""
STATE_FILE="/var/run/ldq-remote-pkg-state.env"
if [ -f "$STATE_FILE" ]; then
  # shellcheck disable=SC1090
  . "$STATE_FILE"
  rm -f "$STATE_FILE"
  if [ -z "${CONSOLE_USER:-}" ]; then
    CONSOLE_USER="$(/usr/bin/stat -f '%Su' /dev/console 2>/dev/null || echo "")"
    if [ "$CONSOLE_USER" = "root" ] || [ "$CONSOLE_USER" = "loginwindow" ]; then
      CONSOLE_USER=""
    fi
  fi
else
  CONSOLE_USER="$(/usr/bin/stat -f '%Su' /dev/console 2>/dev/null || echo "")"
  if [ -n "$CONSOLE_USER" ] && [ "$CONSOLE_USER" != "root" ] && [ "$CONSOLE_USER" != "loginwindow" ]; then
    CONSOLE_UID="$(/usr/bin/id -u "$CONSOLE_USER" 2>/dev/null || echo "")"
    CONSOLE_HOME="$(/usr/bin/dscl . -read "/Users/$CONSOLE_USER" NFSHomeDirectory 2>/dev/null | /usr/bin/awk '{print $2}' || echo "/Users/$CONSOLE_USER")"
  fi
  [ -f "/Library/LaunchDaemons/com.ldq.remote.service.plist" ] && WAS_INSTALLED=1
  [ "$WAS_INSTALLED" = "1" ] && WAS_RUNNING=1
fi

RESTORE_STREAMER=""
if [ -x "$TARGET_APP/Contents/Helpers/ldq-remote-streamer" ]; then
  RESTORE_STREAMER="$TARGET_APP/Contents/Helpers/ldq-remote-streamer"
elif [ -x "$TARGET_APP/Contents/MacOS/ldq-remote-streamer" ]; then
  RESTORE_STREAMER="$TARGET_APP/Contents/MacOS/ldq-remote-streamer"
fi
if [ -n "$CONSOLE_UID" ] && [ -n "$RESTORE_STREAMER" ]; then
  if [ -n "$CONSOLE_HOME" ]; then
    /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/env -u TMPDIR HOME="$CONSOLE_HOME" "$RESTORE_STREAMER" --restore-displays --restore-audio >/dev/null 2>&1 || true
  else
    /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/env -u TMPDIR "$RESTORE_STREAMER" --restore-displays --restore-audio >/dev/null 2>&1 || true
  fi
fi

NEW_SVC_BIN=""
if [ -x "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  NEW_SVC_BIN="$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "$TARGET_APP/Contents/MacOS/ldq-remote-service" ]; then
  NEW_SVC_BIN="$TARGET_APP/Contents/MacOS/ldq-remote-service"
fi

if [ "$WAS_INSTALLED" = "1" ] && [ -n "$NEW_SVC_BIN" ]; then
  START_FLAG="false"
  [ "$WAS_RUNNING" = "1" ] && START_FLAG="true"
  /usr/bin/env -u TMPDIR "$NEW_SVC_BIN" service sync-installed -notify-updating=false -start="$START_FLAG" >/dev/null 2>&1 || true
elif [ -n "$NEW_SVC_BIN" ]; then
  BOOTSTRAP_ARGS=(service bootstrap-default -timeout-sec=10 -start=true -app-exe-dir "$TARGET_APP/Contents/MacOS")
  if [ -n "${CONSOLE_USER:-}" ] && [ "$CONSOLE_USER" != "root" ] && [ "$CONSOLE_USER" != "loginwindow" ]; then
    BOOTSTRAP_ARGS+=(-login-user "$CONSOLE_USER")
  fi
  /usr/bin/env -u TMPDIR "$NEW_SVC_BIN" "${BOOTSTRAP_ARGS[@]}" >/dev/null 2>&1 || true
fi

if [ -n "$CONSOLE_UID" ]; then
  LDQ_CLI_LINK="/usr/local/bin/ldq"
  LDQ_CLI_TARGET="$TARGET_APP/Contents/MacOS/ldq"
  if [ -x "$LDQ_CLI_TARGET" ]; then
    /bin/mkdir -p /usr/local/bin 2>/dev/null || true
    if [ ! -e "$LDQ_CLI_LINK" ] && [ ! -L "$LDQ_CLI_LINK" ]; then
      /bin/ln -s "$LDQ_CLI_TARGET" "$LDQ_CLI_LINK" 2>/dev/null || true
    elif [ -L "$LDQ_CLI_LINK" ]; then
      CUR_LINK_TGT="$(/usr/bin/readlink "$LDQ_CLI_LINK" 2>/dev/null || true)"
      case "$CUR_LINK_TGT" in
        *"LDQ远程.app/Contents/MacOS/ldq"|*"LDQ远程.app/Contents/MacOS/ldq-remote-service"|*"LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service")
          /bin/ln -sfn "$LDQ_CLI_TARGET" "$LDQ_CLI_LINK" 2>/dev/null || true
          ;;
      esac
    fi
  fi
  DOCK_TMP="/tmp/ldq-dock-$$.plist"
  if /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/defaults export com.apple.dock "$DOCK_TMP" >/dev/null 2>&1; then
    LDQ_RECENT_MATCHES=()
    DOCK_IDX=0
    while /usr/libexec/PlistBuddy -c "Print :recent-apps:${DOCK_IDX}" "$DOCK_TMP" >/dev/null 2>&1; do
      BID="$(/usr/libexec/PlistBuddy -c "Print :recent-apps:${DOCK_IDX}:tile-data:bundle-identifier" "$DOCK_TMP" 2>/dev/null || echo "")"
      LBL="$(/usr/libexec/PlistBuddy -c "Print :recent-apps:${DOCK_IDX}:tile-data:file-label" "$DOCK_TMP" 2>/dev/null || echo "")"
      if [ "$BID" = "com.ldq.remote.desktop" ] || [ "$LBL" = "LDQ远程" ]; then
        LDQ_RECENT_MATCHES+=("$DOCK_IDX")
      fi
      DOCK_IDX=$((DOCK_IDX + 1))
    done
    LDQ_PERSIST_MATCH=0
    P_IDX=0
    while /usr/libexec/PlistBuddy -c "Print :persistent-apps:${P_IDX}" "$DOCK_TMP" >/dev/null 2>&1; do
      PBID="$(/usr/libexec/PlistBuddy -c "Print :persistent-apps:${P_IDX}:tile-data:bundle-identifier" "$DOCK_TMP" 2>/dev/null || echo "")"
      PLBL="$(/usr/libexec/PlistBuddy -c "Print :persistent-apps:${P_IDX}:tile-data:file-label" "$DOCK_TMP" 2>/dev/null || echo "")"
      if [ "$PBID" = "com.ldq.remote.desktop" ] || [ "$PLBL" = "LDQ远程" ] || [ "$PBID" = "com.ldq.remote.termviewer" ] || [ "$PLBL" = "LDQ远程终端" ] || [ "$PLBL" = "ldq-term-viewer" ]; then
        LDQ_PERSIST_MATCH=1
        break
      fi
      P_IDX=$((P_IDX + 1))
    done
    if [ "${#LDQ_RECENT_MATCHES[@]}" -gt 1 ]; then
      K=$((${#LDQ_RECENT_MATCHES[@]} - 1))
      while [ "$K" -ge 1 ]; do
        /usr/libexec/PlistBuddy -c "Delete :recent-apps:${LDQ_RECENT_MATCHES[$K]}" "$DOCK_TMP" >/dev/null 2>&1 || true
        K=$((K - 1))
      done
      /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/defaults import com.apple.dock "$DOCK_TMP" >/dev/null 2>&1 || true
    fi
    # Restart Dock whenever an existing Dock tile was kept across rm -rf overwrite so stale bookmarks re-resolve cleanly.
    if [ "${#LDQ_RECENT_MATCHES[@]}" -ge 1 ] || [ "$LDQ_PERSIST_MATCH" = "1" ]; then
      /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/killall Dock >/dev/null 2>&1 || true
      /bin/sleep 0.3
    fi
    rm -f "$DOCK_TMP"
  fi
  OPEN_USER="${CONSOLE_USER:-}"
  if [ -z "$OPEN_USER" ]; then
    OPEN_USER="$(/usr/bin/id -un "$CONSOLE_UID" 2>/dev/null || echo "")"
  fi
  OPEN_HOME="${CONSOLE_HOME:-}"
  if [ -z "$OPEN_HOME" ] && [ -n "$OPEN_USER" ]; then
    OPEN_HOME="$(/usr/bin/dscl . -read "/Users/$OPEN_USER" NFSHomeDirectory 2>/dev/null | /usr/bin/awk '{print $2}' || echo "/Users/$OPEN_USER")"
  fi
  OPEN_ENV=("/usr/bin/env" "-i" "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
  [ -n "$OPEN_HOME" ] && OPEN_ENV+=("HOME=$OPEN_HOME")
  [ -n "$OPEN_USER" ] && OPEN_ENV+=("USER=$OPEN_USER" "LOGNAME=$OPEN_USER")
  if [ "$WAS_RUNNING" = "1" ]; then
    /bin/launchctl asuser "$CONSOLE_UID" "${OPEN_ENV[@]}" /usr/bin/open "$TARGET_APP" --args -minimized >/dev/null 2>&1 || true
  else
    /bin/launchctl asuser "$CONSOLE_UID" "${OPEN_ENV[@]}" /usr/bin/open "$TARGET_APP" >/dev/null 2>&1 || true
  fi
fi
exit 0
EOF

  chmod 755 "${PKG_SCRIPTS}/preinstall" "${PKG_SCRIPTS}/postinstall"

  COMPONENT_PKG="${PKG_STAGE}/component.pkg"
  /usr/bin/pkgbuild \
    --root "$PKG_ROOT" \
    --component-plist "$COMP_PLIST" \
    --scripts "$PKG_SCRIPTS" \
    --identifier "com.ldq.remote.desktop.pkg" \
    --version "${CLEAN_SEMVER}" \
    --install-location "/Applications" \
    "$COMPONENT_PKG" >/dev/null

  DIST_XML="${PKG_STAGE}/distribution.xml"
  cat > "$DIST_XML" << EOF
<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
  <title>LDQ远程 v${CLEAN_SEMVER}</title>
  <options customize="never" require-scripts="false" hostArchitectures="${SWIFT_ARCH}"/>
  <domains enable_anywhere="false" enable_currentUserHome="false" enable_localSystem="true"/>
  <choices-outline>
    <line choice="default">
      <line choice="com.ldq.remote.desktop.pkg"/>
    </line>
  </choices-outline>
  <choice id="default"/>
  <choice id="com.ldq.remote.desktop.pkg" visible="false">
    <pkg-ref id="com.ldq.remote.desktop.pkg"/>
  </choice>
  <pkg-ref id="com.ldq.remote.desktop.pkg" version="${CLEAN_SEMVER}" onConclusion="none">component.pkg</pkg-ref>
</installer-gui-script>
EOF

  PKG_OUT="${OUT_DIR}/ldq-remote-${ARTIFACT_TAG}-darwin-${ARCH}.pkg"
  rm -f "$PKG_OUT"
  /usr/bin/productbuild \
    --distribution "$DIST_XML" \
    --package-path "$PKG_STAGE" \
    "$PKG_OUT" >/dev/null
  echo "[pkg] Created installer pkg: ${PKG_OUT}"
fi

if [[ ",${FORMATS}," == *",tar,"* ]]; then
  TAR_OUT="${OUT_DIR}/ldq-remote-${ARTIFACT_TAG}-darwin-${ARCH}.tar.gz"
  rm -f "$TAR_OUT"
  tar -czf "$TAR_OUT" -C "$APP_STAGE" "LDQ远程.app"
  echo "[pkg] Created tarball: ${TAR_OUT}"
fi
