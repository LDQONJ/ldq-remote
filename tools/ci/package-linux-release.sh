#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ARCH="${ARCH:-amd64}"
VERSION=""
TAG=""
OUT_DIR="dist"
SKIP_CPP="false"
PREBUILT_BIN_DIR=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) ARCH="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --tag) TAG="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --skip-cpp) SKIP_CPP="true"; shift ;;
    --prebuilt-bin-dir) PREBUILT_BIN_DIR="$2"; shift 2 ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

case "$ARCH" in
  amd64|x86_64)
    GO_ARCH="amd64"
    DEB_ARCH="amd64"
    ;;
  arm64|aarch64)
    GO_ARCH="arm64"
    DEB_ARCH="arm64"
    ;;
  *)
    echo "Unsupported Linux arch: ${ARCH}" >&2
    exit 2
    ;;
esac

if [[ -z "$VERSION" ]]; then
  if [[ -f "${REPO_ROOT}/versions.json" ]]; then
    VERSION="$(node -e '
      const j = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
      process.stdout.write(String(j.linux || "0.1.0").trim().replace(/^v/, ""));
    ' "${REPO_ROOT}/versions.json")"
  else
    VERSION="0.1.0"
  fi
fi
VERSION="${VERSION#v}"
if [[ -z "$TAG" ]]; then
  TAG="v${VERSION}"
fi

ABS_OUT_DIR="$(cd "$REPO_ROOT" && mkdir -p "$OUT_DIR" && cd "$OUT_DIR" && pwd)"
BUNDLE_NAME="ldq-remote-${TAG}-linux-${GO_ARCH}"
STAGE_DIR="${REPO_ROOT}/build/stage/linux-${GO_ARCH}/${BUNDLE_NAME}"
rm -rf "$STAGE_DIR"
mkdir -p "$STAGE_DIR/deploy"

echo "[linux-pkg] Packaging ${BUNDLE_NAME} (version=${VERSION}, arch=${GO_ARCH})"

if [[ -n "$PREBUILT_BIN_DIR" ]]; then
  for bin in ldq-remote ldq-remote-service ldq-term-host ldq-remote-streamer ldq-remote-viewer ldq-term-viewer; do
    if [[ ! -f "${PREBUILT_BIN_DIR}/${bin}" ]]; then
      echo "[linux-pkg] Missing prebuilt binary: ${PREBUILT_BIN_DIR}/${bin}" >&2
      exit 1
    fi
    install -m 0755 "${PREBUILT_BIN_DIR}/${bin}" "${STAGE_DIR}/${bin}"
  done
else
  echo "[linux-pkg] Building ldq-remote-service (linux/${GO_ARCH}, CGO_ENABLED=0)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -ldflags="-s -w -X com.ldq/ldq-tunnel.AppVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-remote-service" ./cmd/ldq-remote-service
  )

  echo "[linux-pkg] Building ldq-term-host (linux/${GO_ARCH}, CGO_ENABLED=0)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -ldflags="-s -w -X main.daemonVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-term-host" ./cmd/ldq-term-host
  )

  echo "[linux-pkg] Building ldq-remote desktop console (linux/${GO_ARCH}, webkit2_41)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote"
    CGO_ENABLED=1 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -tags "desktop,production,webkit2_41" \
      -ldflags="-s -w -X main.appVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-remote" .
  )

  if [[ "$SKIP_CPP" != "true" ]]; then
    echo "[linux-pkg] Building ldq-remote-streamer, ldq-remote-viewer & ldq-term-viewer (CMake Release)..."
    CMAKE_BUILD_DIR="${REPO_ROOT}/build/linux-${GO_ARCH}"
    cmake -S "${REPO_ROOT}/tools/ldq-remote-linux" -B "$CMAKE_BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
    cmake --build "$CMAKE_BUILD_DIR" -j"$(nproc 2>/dev/null || echo 4)"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-remote-streamer" "${STAGE_DIR}/ldq-remote-streamer"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-remote-viewer" "${STAGE_DIR}/ldq-remote-viewer"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-term-viewer" "${STAGE_DIR}/ldq-term-viewer"
  fi
fi

for doc in LICENSE THIRD_PARTY_NOTICES.md; do
  if [[ -f "${REPO_ROOT}/${doc}" ]]; then
    cp -f "${REPO_ROOT}/${doc}" "${STAGE_DIR}/${doc}"
  fi
done

if [[ -f "${REPO_ROOT}/tools/ldq-remote/frontend/icon.png" ]]; then
  cp -f "${REPO_ROOT}/tools/ldq-remote/frontend/icon.png" "${STAGE_DIR}/icon.png"
fi

if [[ -f "${REPO_ROOT}/docs/logo.svg" ]]; then
  cp -f "${REPO_ROOT}/docs/logo.svg" "${STAGE_DIR}/ldq-remote.svg"
fi

for icon_name in ldq-remote-viewer.png ldq-term-viewer.png; do
  if [[ -f "${REPO_ROOT}/tools/ldq-remote-linux/assets/${icon_name}" ]]; then
    cp -f "${REPO_ROOT}/tools/ldq-remote-linux/assets/${icon_name}" "${STAGE_DIR}/${icon_name}"
  fi
done

if [[ -d "${REPO_ROOT}/tools/ldq-term-viewer/fonts" ]]; then
  mkdir -p "${STAGE_DIR}/fonts"
  cp -f "${REPO_ROOT}/tools/ldq-term-viewer/fonts/"* "${STAGE_DIR}/fonts/"
fi

cat > "${STAGE_DIR}/ldq-remote.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程
Comment=LDQ Remote Desktop Console
Exec=ldq-remote
Icon=ldq-remote
Terminal=false
Type=Application
Categories=Network;RemoteAccess;
StartupWMClass=ldq-remote
DESKTOP

cat > "${STAGE_DIR}/ldq-remote-viewer.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程串流
Comment=LDQ Remote Stream Viewer
Exec=ldq-remote-viewer
Icon=ldq-remote-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-remote-viewer
DESKTOP

cat > "${STAGE_DIR}/ldq-term-viewer.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程终端
Comment=LDQ Remote Terminal
Exec=ldq-term-viewer
Icon=ldq-term-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-term-viewer
DESKTOP

if [[ -d "${REPO_ROOT}/tools/ldq-remote-linux/deploy" ]]; then
  cp -f "${REPO_ROOT}/tools/ldq-remote-linux/deploy/"* "${STAGE_DIR}/deploy/"
  chmod 0755 "${STAGE_DIR}/deploy/"*.sh 2>/dev/null || true
fi

TAR_OUT="${ABS_OUT_DIR}/${BUNDLE_NAME}-portable.tar.gz"
rm -f "$TAR_OUT"
tar -C "$(dirname "$STAGE_DIR")" -czf "$TAR_OUT" "$BUNDLE_NAME"
echo "[linux-pkg] Created ${TAR_OUT}"
ls -lh "$TAR_OUT"
