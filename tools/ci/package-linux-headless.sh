#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ARCH="${ARCH:-amd64}"
ALL_ARCHES="false"
VERSION=""
TAG=""
OUT_DIR="dist"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) ARCH="$2"; shift 2 ;;
    --all-arches) ALL_ARCHES="true"; shift ;;
    --version) VERSION="$2"; shift 2 ;;
    --tag) TAG="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if [[ -z "$VERSION" ]]; then
  if [[ -f "${REPO_ROOT}/versions.json" ]]; then
    VERSION="$(node -e '
      const j = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
      process.stdout.write(String(j.linux || j.windows || "0.1.0").trim().replace(/^v/, ""));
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

build_one_arch() {
  local raw_arch="$1"
  local go_arch=""
  local go_arm=""
  local pkg_arch=""

  case "$raw_arch" in
    amd64|x86_64)
      go_arch="amd64"
      pkg_arch="amd64"
      ;;
    arm64|aarch64)
      go_arch="arm64"
      pkg_arch="arm64"
      ;;
    armv7|armv7l|armhf)
      go_arch="arm"
      go_arm="7"
      pkg_arch="armv7"
      ;;
    *)
      echo "[linux-headless-pkg] Unsupported Linux arch: ${raw_arch}" >&2
      exit 2
      ;;
  esac

  local bundle_name="ldq-remote-headless-${TAG}-linux-${pkg_arch}"
  local stage_dir="${REPO_ROOT}/build/stage/linux-headless-${pkg_arch}/${bundle_name}"
  local tar_out="${ABS_OUT_DIR}/${bundle_name}.tar.gz"

  rm -rf "$stage_dir" "$tar_out"
  mkdir -p "$stage_dir"

  echo "[linux-headless-pkg] Building ${bundle_name} (CGO_ENABLED=0, linux/${go_arch}${go_arm:+/v${go_arm}})..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    if [[ -n "$go_arm" ]]; then
      CGO_ENABLED=0 GOOS=linux GOARCH="$go_arch" GOARM="$go_arm" \
        go build -trimpath -ldflags="-s -w -X com.ldq/ldq-tunnel.AppVersion=${TAG}" \
        -o "${stage_dir}/ldq-remote-service" ./cmd/ldq-remote-service
      CGO_ENABLED=0 GOOS=linux GOARCH="$go_arch" GOARM="$go_arm" \
        go build -trimpath -ldflags="-s -w -X main.daemonVersion=${TAG}" \
        -o "${stage_dir}/ldq-term-host" ./cmd/ldq-term-host
    else
      CGO_ENABLED=0 GOOS=linux GOARCH="$go_arch" \
        go build -trimpath -ldflags="-s -w -X com.ldq/ldq-tunnel.AppVersion=${TAG}" \
        -o "${stage_dir}/ldq-remote-service" ./cmd/ldq-remote-service
      CGO_ENABLED=0 GOOS=linux GOARCH="$go_arch" \
        go build -trimpath -ldflags="-s -w -X main.daemonVersion=${TAG}" \
        -o "${stage_dir}/ldq-term-host" ./cmd/ldq-term-host
    fi
  )

  chmod 0755 "${stage_dir}/ldq-remote-service" "${stage_dir}/ldq-term-host"

  for doc in LICENSE THIRD_PARTY_NOTICES.md; do
    if [[ -f "${REPO_ROOT}/${doc}" ]]; then
      cp -f "${REPO_ROOT}/${doc}" "${stage_dir}/${doc}"
    fi
  done
  if [[ -f "${REPO_ROOT}/tools/deploy/install-headless.sh" ]]; then
    cp -f "${REPO_ROOT}/tools/deploy/install-headless.sh" "${stage_dir}/install-headless.sh"
    chmod 0755 "${stage_dir}/install-headless.sh"
  fi

  tar -C "$(dirname "$stage_dir")" -czf "$tar_out" "$bundle_name"
  echo "[linux-headless-pkg] Created ${tar_out}"
  ls -lh "$tar_out"
}

if [[ "$ALL_ARCHES" == "true" ]]; then
  build_one_arch amd64
  build_one_arch arm64
  build_one_arch armv7
else
  build_one_arch "$ARCH"
fi
