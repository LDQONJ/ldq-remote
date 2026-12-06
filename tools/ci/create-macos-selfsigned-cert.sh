#!/usr/bin/env bash
set -euo pipefail

# Generate a persistent RSA-2048 X.509 Code Signing certificate and PKCS#12 (.p12)
# for signing macOS releases so TCC (Screen Recording / Accessibility) remains
# pinned to "identifier + certificate leaf" across app updates instead of ad-hoc cdhash.

CN="LDQ Remote Code Signing"
DAYS=7300
OUT_DIR="${HOME}/.config/ldq-remote-signing"
P12_PASSWORD="${LDQ_MACOS_P12_PASSWORD:-}"
PREFIX="ldq-macos-codesign"
INSTALL_LOGIN_KEYCHAIN=0

usage() {
  cat << 'EOF'
Usage: create-macos-selfsigned-cert.sh [options]

Options:
  --cn <name>              Certificate Common Name (default: "LDQ Remote Code Signing")
  --days <days>            Validity days (default: 7300 / ~20 years)
  --out-dir <dir>          Output directory outside git repo (default: ~/.config/ldq-remote-signing)
  --prefix <name>          Output file basename (default: ldq-macos-codesign)
  --password <pass>        PKCS#12 export password (or set LDQ_MACOS_P12_PASSWORD; auto-generated if empty)
  --install-keychain       On macOS, import into current login keychain with codesign ACL
  -h, --help               Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --cn) CN="$2"; shift 2 ;;
    --days) DAYS="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    --password) P12_PASSWORD="$2"; shift 2 ;;
    --install-keychain) INSTALL_LOGIN_KEYCHAIN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ -z "$P12_PASSWORD" ]]; then
  P12_PASSWORD="$(openssl rand -base64 24 | tr -d '\r\n/+=')"
fi

umask 077
mkdir -p "$OUT_DIR"
chmod 700 "$OUT_DIR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ldq-cert-gen-XXXXXX")"
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

CNF_FILE="${WORK_DIR}/codesign.cnf"
cat > "$CNF_FILE" << EOF
[ req ]
distinguished_name = dn
x509_extensions = v3_codesign
prompt = no

[ dn ]
CN = ${CN}
O = LDQ Remote

[ v3_codesign ]
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
basicConstraints = critical, CA:false
subjectKeyIdentifier = hash
EOF

KEY_PEM="${WORK_DIR}/${PREFIX}.key.pem"
CERT_PEM="${OUT_DIR}/${PREFIX}.cer"
P12_FILE="${OUT_DIR}/${PREFIX}.p12"
SHA1_FILE="${OUT_DIR}/${PREFIX}.sha1"
B64_FILE="${OUT_DIR}/${PREFIX}.p12.b64"
PASS_FILE="${WORK_DIR}/p12.pass"

printf '%s' "$P12_PASSWORD" > "$PASS_FILE"
chmod 600 "$PASS_FILE"

openssl req -x509 -newkey rsa:2048 -nodes -days "$DAYS" \
  -keyout "$KEY_PEM" -out "$CERT_PEM" \
  -config "$CNF_FILE" >/dev/null 2>&1
chmod 600 "$CERT_PEM"

P12_FLAGS=()
if openssl pkcs12 -help 2>&1 | grep -q -- "-legacy"; then
  P12_FLAGS=(-legacy)
fi

openssl pkcs12 -export ${P12_FLAGS[@]+"${P12_FLAGS[@]}"} \
  -name "$CN" \
  -out "$P12_FILE" \
  -inkey "$KEY_PEM" \
  -in "$CERT_PEM" \
  -passout "file:${PASS_FILE}"
chmod 600 "$P12_FILE"

LEAF_SHA1="$(openssl x509 -in "$CERT_PEM" -noout -fingerprint -sha1 | sed 's/.*=//;s/://g' | tr 'A-F' 'a-f')"
printf '%s\n' "$LEAF_SHA1" > "$SHA1_FILE"
chmod 600 "$SHA1_FILE"

base64 < "$P12_FILE" | tr -d '\r\n' > "$B64_FILE"
printf '\n' >> "$B64_FILE"
chmod 600 "$B64_FILE"

if [[ "$INSTALL_LOGIN_KEYCHAIN" -eq 1 && "$(uname -s)" == "Darwin" ]]; then
  security import "$P12_FILE" -P "$P12_PASSWORD" -T /usr/bin/codesign >/dev/null
  echo "[cert] imported into current macOS login keychain"
fi

echo "=== Generated persistent macOS self-signed Code Signing certificate ==="
echo "Subject CN          : ${CN}"
echo "Leaf SHA-1          : ${LEAF_SHA1}"
echo "PKCS#12 (.p12)      : ${P12_FILE}"
echo "Certificate (.cer)  : ${CERT_PEM}"
echo "Base64 (.p12.b64)   : ${B64_FILE}"
echo "P12 Password        : ${P12_PASSWORD}"
echo ""
echo "GitHub Actions Secrets (for .github/workflows/release.yml & macos-ci.yml):"
echo "  LDQ_MACOS_P12_BASE64   = contents of ${B64_FILE}"
echo "  LDQ_MACOS_P12_PASSWORD = ${P12_PASSWORD}"
echo "  LDQ_MACOS_CERT_SHA1    = ${LEAF_SHA1}   (optional guard)"
echo ""
echo "IMPORTANT: Keep ${P12_FILE} backed up outside the git repository."
echo "Signing future updates with this exact .p12 keeps TCC permissions intact across upgrades."
