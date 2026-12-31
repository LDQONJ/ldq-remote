#!/usr/bin/env bash
set -euo pipefail

# Inside-out code signer for LDQ远程.app on macOS.
# - Supports temporary isolated keychain from PKCS#12 file (--p12) or base64 env (--p12-b64-env)
# - Supports existing Keychain identity (--identity / APPLE_CODESIGN_IDENTITY)
# - For self-signed certificates, pins Designated Requirement to
#     designated => identifier "<id>" and certificate leaf = H"<sha1>"
#   so macOS TCC preserves Screen Recording / Accessibility across updates without cdhash churn.

APP_DIR=""
P12_PATH=""
P12_PASS_ENV="LDQ_MACOS_P12_PASSWORD"
P12_B64_ENV="LDQ_MACOS_P12_BASE64"
IDENTITY="${APPLE_CODESIGN_IDENTITY:-}"
EXPECTED_SHA1="${LDQ_MACOS_CERT_SHA1:-}"
REQUIRE_CERT=0
HARDENED_RUNTIME="${LDQ_MACOS_HARDENED_RUNTIME:-0}"

usage() {
  cat << 'EOF'
Usage: sign-macos-app.sh --app <path/to/LDQ远程.app> [options]

Options:
  --app <path>             Path to .app bundle (required)
  --p12 <file>             PKCS#12 (.p12) signing bundle path
  --p12-pass-env <var>     Env var containing .p12 password (default: LDQ_MACOS_P12_PASSWORD)
  --p12-b64-env <var>      Env var containing base64-encoded .p12 (default: LDQ_MACOS_P12_BASE64)
  --identity <name|sha1>   Existing Keychain signing identity (or APPLE_CODESIGN_IDENTITY)
  --expected-sha1 <hex>    Assert certificate leaf SHA-1 matches before signing
  --require-cert           Fail if no certificate identity is configured (no ad-hoc fallback)
  -h, --help               Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --app) APP_DIR="$2"; shift 2 ;;
    --p12) P12_PATH="$2"; shift 2 ;;
    --p12-pass-env) P12_PASS_ENV="$2"; shift 2 ;;
    --p12-b64-env) P12_B64_ENV="$2"; shift 2 ;;
    --identity) IDENTITY="$2"; shift 2 ;;
    --expected-sha1) EXPECTED_SHA1="$2"; shift 2 ;;
    --require-cert) REQUIRE_CERT=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ -z "$APP_DIR" || ! -d "$APP_DIR" ]]; then
  echo "ERROR: --app directory does not exist: ${APP_DIR}" >&2
  exit 2
fi

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "ERROR: sign-macos-app.sh must run on macOS" >&2
  exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ldq-codesign-XXXXXX")"
TMP_KEYCHAIN=""
ORIG_KEYCHAINS=()
ORIG_DEFAULT_KC=""
KEYCHAIN_MODIFIED=0
cleanup() {
  if [[ "$KEYCHAIN_MODIFIED" -eq 1 ]]; then
    if [[ ${#ORIG_KEYCHAINS[@]} -gt 0 ]]; then
      security list-keychains -d user -s "${ORIG_KEYCHAINS[@]}" >/dev/null 2>&1 || true
    fi
    if [[ -n "$ORIG_DEFAULT_KC" ]]; then
      security default-keychain -d user -s "$ORIG_DEFAULT_KC" >/dev/null 2>&1 || true
    fi
  fi
  if [[ -n "$TMP_KEYCHAIN" ]]; then
    security delete-keychain "$TMP_KEYCHAIN" >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

P12_PASS="${!P12_PASS_ENV:-}"
P12_B64="${!P12_B64_ENV:-}"

ACTIVE_P12=""
if [[ -n "$P12_PATH" ]]; then
  if [[ ! -f "$P12_PATH" ]]; then
    echo "ERROR: --p12 file not found: $P12_PATH" >&2
    exit 1
  fi
  ACTIVE_P12="$P12_PATH"
elif [[ -n "${P12_B64//[[:space:]]/}" ]]; then
  ACTIVE_P12="${WORK_DIR}/signing.p12"
  printf '%s' "$P12_B64" | tr -d '\r\n ' | base64 -d > "$ACTIVE_P12"
  chmod 600 "$ACTIVE_P12"
fi

LEAF_SHA1=""
PIN_SELF_SIGNED_LEAF=0
KEYCHAIN_ARGS=()
SIGN_TARGET="-"

if [[ -n "$ACTIVE_P12" ]]; then
  if [[ -z "$P12_PASS" ]]; then
    echo "ERROR: .p12 provided but ${P12_PASS_ENV} is empty" >&2
    exit 1
  fi
  PASS_FILE="${WORK_DIR}/p12.pass"
  printf '%s' "$P12_PASS" > "$PASS_FILE"
  chmod 600 "$PASS_FILE"

  P12_READ_FLAGS=()
  if openssl pkcs12 -help 2>&1 | grep -q -- "-legacy"; then
    P12_READ_FLAGS=(-legacy)
  fi
  LEAF_PEM="${WORK_DIR}/leaf.pem"
  if ! openssl pkcs12 ${P12_READ_FLAGS[@]+"${P12_READ_FLAGS[@]}"} -in "$ACTIVE_P12" -clcerts -nokeys -passin "file:${PASS_FILE}" -out "$LEAF_PEM" >/dev/null 2>&1; then
    openssl pkcs12 -in "$ACTIVE_P12" -clcerts -nokeys -passin "file:${PASS_FILE}" -out "$LEAF_PEM" >/dev/null
  fi
  LEAF_SHA1="$(openssl x509 -in "$LEAF_PEM" -noout -fingerprint -sha1 | sed 's/.*=//;s/://g' | tr 'A-F' 'a-f')"
  if [[ ${#LEAF_SHA1} -ne 40 ]]; then
    echo "ERROR: failed extracting valid SHA-1 fingerprint from .p12" >&2
    exit 1
  fi

  KC_PASS="$(openssl rand -hex 24)"
  TMP_KEYCHAIN="${WORK_DIR}/build.keychain-db"
  while IFS= read -r kc_line; do
    kc_trimmed="$(printf '%s' "$kc_line" | sed -e 's/^[[:space:]]*"//' -e 's/"[[:space:]]*$//')"
    [[ -n "$kc_trimmed" ]] && ORIG_KEYCHAINS+=("$kc_trimmed")
  done < <(security list-keychains -d user 2>/dev/null || true)
  ORIG_DEFAULT_KC="$(security default-keychain -d user 2>/dev/null | sed -e 's/^[[:space:]]*"//' -e 's/"[[:space:]]*$//' || true)"

  echo "[sign] creating temporary keychain..."
  security create-keychain -p "$KC_PASS" "$TMP_KEYCHAIN"
  security set-keychain-settings -lut 3600 "$TMP_KEYCHAIN"
  security unlock-keychain -p "$KC_PASS" "$TMP_KEYCHAIN"
  KEYCHAIN_MODIFIED=1
  security list-keychains -d user -s "$TMP_KEYCHAIN" ${ORIG_KEYCHAINS[@]+"${ORIG_KEYCHAINS[@]}"}
  security default-keychain -d user -s "$TMP_KEYCHAIN"

  echo "[sign] importing PKCS#12 identity into temporary keychain..."
  security import "$ACTIVE_P12" -f pkcs12 -k "$TMP_KEYCHAIN" -P "$P12_PASS" -T /usr/bin/codesign -T /usr/bin/security >/dev/null
  echo "[sign] configuring key partition list..."
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KC_PASS" "$TMP_KEYCHAIN" >/dev/null
  echo "[sign] identities in temporary keychain:"
  security find-identity -p codesigning "$TMP_KEYCHAIN" || true

  KEYCHAIN_ARGS=(--keychain "$TMP_KEYCHAIN")
  SIGN_TARGET="$(echo "$LEAF_SHA1" | tr 'a-f' 'A-F')"

  ISSUER="$(openssl x509 -in "$LEAF_PEM" -noout -issuer)"
  if ! printf '%s' "$ISSUER" | grep -qi "Apple"; then
    PIN_SELF_SIGNED_LEAF=1
  fi
elif [[ -n "$IDENTITY" ]]; then
  SIGN_TARGET="$IDENTITY"
  LEAF_PEM="${WORK_DIR}/leaf.pem"
  if security find-certificate -c "$IDENTITY" -p > "$LEAF_PEM" 2>/dev/null && [[ -s "$LEAF_PEM" ]]; then
    LEAF_SHA1="$(openssl x509 -in "$LEAF_PEM" -noout -fingerprint -sha1 | sed 's/.*=//;s/://g' | tr 'A-F' 'a-f')"
    ISSUER="$(openssl x509 -in "$LEAF_PEM" -noout -issuer)"
    if ! printf '%s' "$ISSUER" | grep -qi "Apple"; then
      PIN_SELF_SIGNED_LEAF=1
    fi
  elif [[ "$IDENTITY" =~ ^[0-9a-fA-F]{40}$ ]]; then
    LEAF_SHA1="$(echo "$IDENTITY" | tr 'A-F' 'a-f')"
    PIN_SELF_SIGNED_LEAF=1
  fi
elif [[ "$REQUIRE_CERT" -eq 1 ]]; then
  echo "ERROR: --require-cert set, but neither .p12 nor --identity was provided" >&2
  exit 1
fi

if [[ -n "$EXPECTED_SHA1" ]]; then
  CLEAN_EXPECTED="$(echo "$EXPECTED_SHA1" | sed 's/://g' | tr 'A-F' 'a-f')"
  if [[ -z "$LEAF_SHA1" || "$LEAF_SHA1" != "$CLEAN_EXPECTED" ]]; then
    echo "ERROR: expected cert SHA-1 '${CLEAN_EXPECTED}', got '${LEAF_SHA1}'" >&2
    exit 1
  fi
fi

sign_item() {
  local ident="$1"
  local target="$2"
  local args=(${KEYCHAIN_ARGS[@]+"${KEYCHAIN_ARGS[@]}"} --force --sign "$SIGN_TARGET" -i "$ident")
  if [[ "$HARDENED_RUNTIME" == "1" ]]; then
    args+=(--options runtime)
    if [[ "$ident" == "com.ldq.remote.viewer" || "$target" == "$APP_DIR" ]]; then
      args+=(--entitlements "$(dirname "$0")/../ldq-remote-streamer-macos/Support/Microphone.entitlements")
    fi
  fi
  if [[ "$PIN_SELF_SIGNED_LEAF" -eq 1 && -n "$LEAF_SHA1" ]]; then
    args+=(-r="designated => identifier \"${ident}\" and certificate leaf = H\"${LEAF_SHA1}\"")
  fi
  echo "[sign] signing ${ident} -> ${target}"
  codesign "${args[@]}" "$target"
}

xattr -cr "$APP_DIR" 2>/dev/null || true

MACOS_DIR="${APP_DIR}/Contents/MacOS"
HELPERS_DIR="${APP_DIR}/Contents/Helpers"
SVC_APP_BUNDLE="${HELPERS_DIR}/LDQ远程后台服务.app"
if [[ -d "${SVC_APP_BUNDLE}" ]]; then
  if [[ -f "${SVC_APP_BUNDLE}/Contents/MacOS/ldq-remote-service" ]]; then
    chmod +x "${SVC_APP_BUNDLE}/Contents/MacOS/ldq-remote-service"
  fi
  sign_item "com.ldq.remote.service" "${SVC_APP_BUNDLE}"
fi
if [[ -f "${MACOS_DIR}/ldq-remote-service" && ! -L "${MACOS_DIR}/ldq-remote-service" ]]; then
  chmod +x "${MACOS_DIR}/ldq-remote-service"
  sign_item "com.ldq.remote.service" "${MACOS_DIR}/ldq-remote-service"
fi

sign_helper_if_present() {
  local ident="$1"
  local bin_name="$2"
  for dir in "${HELPERS_DIR}" "${MACOS_DIR}"; do
    if [[ -f "${dir}/${bin_name}" ]]; then
      chmod +x "${dir}/${bin_name}"
      sign_item "$ident" "${dir}/${bin_name}"
    fi
  done
}

sign_helper_if_present "com.ldq.remote.streamer" "ldq-remote-streamer"
sign_helper_if_present "com.ldq.remote.viewer" "ldq-remote-viewer"
TERM_APP_BUNDLE="${HELPERS_DIR}/LDQ远程终端.app"
if [[ -d "${TERM_APP_BUNDLE}" ]]; then
  if [[ -f "${TERM_APP_BUNDLE}/Contents/MacOS/ldq-term-viewer" ]]; then
    chmod +x "${TERM_APP_BUNDLE}/Contents/MacOS/ldq-term-viewer"
  fi
  sign_item "com.ldq.remote.termviewer" "${TERM_APP_BUNDLE}"
fi
sign_helper_if_present "com.ldq.remote.termviewer" "ldq-term-viewer"
sign_helper_if_present "com.ldq.remote.termhost" "ldq-term-host"

AUDIO_DRIVER_BUNDLE="${APP_DIR}/Contents/Resources/LDQRemoteAudio.driver"
if [[ -d "${AUDIO_DRIVER_BUNDLE}" ]]; then
  if [[ -f "${AUDIO_DRIVER_BUNDLE}/Contents/MacOS/LDQRemoteAudio" ]]; then
    chmod +x "${AUDIO_DRIVER_BUNDLE}/Contents/MacOS/LDQRemoteAudio"
  fi
  sign_item "com.ldq.remote.audio" "${AUDIO_DRIVER_BUNDLE}"
fi

BUNDLE_ID="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "${APP_DIR}/Contents/Info.plist" 2>/dev/null || echo 'com.ldq.remote.desktop')"
if [[ -f "${MACOS_DIR}/ldq-remote" ]]; then
  chmod +x "${MACOS_DIR}/ldq-remote"
fi
sign_item "$BUNDLE_ID" "$APP_DIR"

codesign --verify --deep --strict "$APP_DIR"

if [[ "$PIN_SELF_SIGNED_LEAF" -eq 1 && -n "$LEAF_SHA1" ]]; then
  for check_target in \
    "${HELPERS_DIR}/LDQ远程后台服务.app" \
    "${MACOS_DIR}/ldq-remote-service" \
    "${HELPERS_DIR}/ldq-remote-streamer" \
    "${MACOS_DIR}/ldq-remote-streamer" \
    "${HELPERS_DIR}/ldq-remote-viewer" \
    "${MACOS_DIR}/ldq-remote-viewer" \
    "${HELPERS_DIR}/LDQ远程终端.app" \
    "${HELPERS_DIR}/ldq-term-viewer" \
    "${MACOS_DIR}/ldq-term-viewer" \
    "${HELPERS_DIR}/ldq-term-host" \
    "${MACOS_DIR}/ldq-term-host" \
    "${APP_DIR}/Contents/Resources/LDQRemoteAudio.driver" \
    "$APP_DIR"; do
    [[ -e "$check_target" ]] || continue
    [[ -L "$check_target" ]] && continue
    REQ_OUT="$(codesign -d -r- "$check_target" 2>&1)"
    if ! printf '%s' "$REQ_OUT" | grep -qi "certificate leaf = H\"${LEAF_SHA1}\""; then
      echo "ERROR: ${check_target} Designated Requirement missing pinned leaf SHA-1:" >&2
      printf '%s\n' "$REQ_OUT" >&2
      exit 1
    fi
    if printf '%s' "$REQ_OUT" | grep -qi "cdhash H"; then
      echo "ERROR: ${check_target} unexpectedly fell back to cdhash DR:" >&2
      printf '%s\n' "$REQ_OUT" >&2
      exit 1
    fi
  done
  echo "[sign] ✅ Signed with persistent certificate leaf SHA-1=${LEAF_SHA1} (TCC preserved across updates)"
elif [[ "$SIGN_TARGET" == "-" ]]; then
  echo "[sign] ⚠️ Signed ad-hoc (no certificate provided; TCC resets on binary changes)"
else
  echo "[sign] ✅ Signed with identity '${SIGN_TARGET}'"
fi
