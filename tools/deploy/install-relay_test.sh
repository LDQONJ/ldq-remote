#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ldq-relay-test.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

LDQ_RELAY_SOURCE_ONLY=1
# shellcheck source=./install-relay.sh
. "$REPO_ROOT/tools/deploy/install-relay.sh"

ENV_FILE="$TMP_DIR/relay.env"
CONFIG_DIR="$TMP_DIR/cfg"
LOG_DIR="$TMP_DIR/log"
ENTRY_PATH="$TMP_DIR/ldq-remote-relay-entry"
ARGS_OUT="$TMP_DIR/captured.args"
BIN_PATH="$TMP_DIR/fake-relay-bin"
SERVICE_USER="root"

cat > "$BIN_PATH" <<EOF
#!/bin/sh
printf '%s\n' "\$*" > "$ARGS_OUT"
EOF
chmod 755 "$BIN_PATH"

# 1. Default mode omits -p2p-only when executed
TOKEN="test-tok-1"
LISTEN_ADDR=":34880"
MAX_RELAY_MBPS="200"
P2P_ONLY="0"
write_env_and_wrapper
grep -q "P2P_ONLY='0'" "$ENV_FILE"
"$ENTRY_PATH"
captured="$(cat "$ARGS_OUT")"
case " $captured " in
  *" -p2p-only "*)
    echo "FAIL: default mode should NOT pass -p2p-only, got: $captured" >&2
    exit 1
    ;;
esac

# 2. --p2p-only sets P2P_ONLY='1' and passes -p2p-only when executed
parse_args --p2p-only
write_env_and_wrapper
grep -q "P2P_ONLY='1'" "$ENV_FILE"
"$ENTRY_PATH"
captured="$(cat "$ARGS_OUT")"
case " $captured " in
  *" -p2p-only "*) ;;
  *)
    echo "FAIL: --p2p-only mode MUST pass -p2p-only, got: $captured" >&2
    exit 1
    ;;
esac

# 3. Reloading existing env preserves P2P_ONLY=1 when flag not passed
P2P_ONLY="0"
P2P_ONLY_SET="0"
load_existing_env
if [ "$P2P_ONLY" != "1" ]; then
  echo "FAIL: load_existing_env should preserve P2P_ONLY=1, got $P2P_ONLY" >&2
  exit 1
fi

# 4. --no-p2p-only overrides persisted P2P_ONLY=1 back to 0, while tuning flags persist & emit on CLI
parse_args --no-p2p-only --max-rooms 8192 --max-replay-cache 524288 --max-replay-per-scope 16384 --udp-buffer-kb 4096
load_existing_env
write_env_and_wrapper
grep -q "P2P_ONLY='0'" "$ENV_FILE"
grep -q "MAX_ROOMS='8192'" "$ENV_FILE"
grep -q "MAX_REPLAY_CACHE='524288'" "$ENV_FILE"
grep -q "MAX_REPLAY_PER_SCOPE='16384'" "$ENV_FILE"
grep -q "UDP_BUFFER_KB='4096'" "$ENV_FILE"
"$ENTRY_PATH"
captured="$(cat "$ARGS_OUT")"
case " $captured " in
  *" -p2p-only "*)
    echo "FAIL: --no-p2p-only should stop passing -p2p-only, got: $captured" >&2
    exit 1
    ;;
esac
for want in "-max-rooms 8192" "-max-replay-cache 524288" "-max-replay-per-scope 16384" "-udp-buffer-kb 4096"; do
  case " $captured " in
    *" $want "*) ;;
    *)
      echo "FAIL: wrapper missing '$want', got: $captured" >&2
      exit 1
      ;;
  esac
done

# 5. Reloading env without flags preserves custom scaling limits
MAX_ROOMS="1024"
MAX_REPLAY_CACHE="65536"
MAX_REPLAY_PER_SCOPE="2048"
UDP_BUFFER_KB="7168"
MAX_ROOMS_SET="0"
MAX_REPLAY_CACHE_SET="0"
MAX_REPLAY_PER_SCOPE_SET="0"
UDP_BUFFER_KB_SET="0"
load_existing_env
if [ "$MAX_ROOMS" != "8192" ] || [ "$MAX_REPLAY_CACHE" != "524288" ] || [ "$MAX_REPLAY_PER_SCOPE" != "16384" ] || [ "$UDP_BUFFER_KB" != "4096" ]; then
  echo "FAIL: load_existing_env lost custom scaling values: rooms=$MAX_ROOMS cache=$MAX_REPLAY_CACHE scope=$MAX_REPLAY_PER_SCOPE udp=$UDP_BUFFER_KB" >&2
  exit 1
fi

# 6. fetch_release_binary stdout must stay strictly clean (no log_info pollution) & run_install succeeds end-to-end
INSTALL_DIR="$TMP_DIR/usr-local-bin"
BIN_PATH="$INSTALL_DIR/ldq-remote-relay"
ENTRY_PATH="$INSTALL_DIR/ldq-remote-relay-entry"
CLI_PATH="$INSTALL_DIR/ldq-relay"
CLI_FALLBACK_LINK="$TMP_DIR/usr-bin/ldq-relay"
SHARE_DIR="$TMP_DIR/usr-local-share-relay"
MANAGE_SCRIPT_PATH="$SHARE_DIR/install-relay.sh"
CONFIG_DIR="$TMP_DIR/etc-relay"
LOG_DIR="$TMP_DIR/var-log-relay"
ENV_FILE="$CONFIG_DIR/relay.env"
LOG_FILE="$LOG_DIR/relay.log"
SYSTEMD_RUNTIME_DIR="$TMP_DIR/run-systemd-system"
SYSTEMD_DIR="$TMP_DIR/etc-systemd-system"
INIT_D_DIR="$TMP_DIR/etc-init.d"
SYSCTL_CONF_FILE="$TMP_DIR/etc-sysctl.d/99-ldq-remote-relay.conf"
mkdir -p "$TMP_DIR/usr-bin" "$SYSTEMD_RUNTIME_DIR" "$SYSTEMD_DIR" "$INIT_D_DIR" "$TMP_DIR/etc-sysctl.d"

MOCK_PAYLOAD="$TMP_DIR/ldq-remote-relay-v0.1.0-linux-amd64"
cat > "$MOCK_PAYLOAD" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "version" ]; then
  printf 'LDQ Remote Service v0.1.0\n'
  exit 0
fi
exit 0
EOF
chmod 755 "$MOCK_PAYLOAD"
MOCK_SHA="$(calc_sha256 "$MOCK_PAYLOAD" || true)"

cat > "$TMP_DIR/mock-manifest.json" <<EOF
{
  "relay": {
    "version": "0.1.0",
    "linuxAmd64": {
      "url": "https://example.invalid/ldq-remote-relay-v0.1.0-linux-amd64",
      "sha256": "${MOCK_SHA}"
    }
  }
}
EOF

http_download() {
  case "$1" in
    *update-manifest.json) cp "$TMP_DIR/mock-manifest.json" "$2" ;;
    *ldq-remote-relay-v0.1.0-linux-amd64) cp "$MOCK_PAYLOAD" "$2" ;;
    *install-relay.sh) cp "$SCRIPT_DIR/install-relay.sh" "$2" ;;
    *) return 1 ;;
  esac
}
require_root() { :; }
detect_arch() { printf 'amd64\n'; }
detect_init_system() { printf 'systemd\n'; }
detect_distro() { printf 'ubuntu 24.04\n'; }
ensure_service_user() { :; }
stop_service_if_active() { :; }
install_service_unit() { :; }
configure_firewall() { :; }
configure_sysctl() { :; }

fetched_path="$(fetch_release_binary amd64)"
case "$fetched_path" in
  *"
"*|*"[ldq-relay]"*)
    echo "FAIL: fetch_release_binary polluted stdout: $fetched_path" >&2
    exit 1
    ;;
esac
if [ ! -f "$fetched_path" ]; then
  echo "FAIL: fetch_release_binary did not return an existing file path: $fetched_path" >&2
  exit 1
fi
rm -rf "$(dirname "$fetched_path")"

TOKEN=""
TOKEN_SET="0"
LISTEN_ADDR=""
LISTEN_SET="0"
PORT="34880"
PORT_SET="0"
NON_INTERACTIVE="1"
run_install >/dev/null
if [ ! -x "$BIN_PATH" ] || [ ! -x "$ENTRY_PATH" ] || [ ! -r "$ENV_FILE" ] || [ ! -x "$CLI_PATH" ] || [ ! -x "$MANAGE_SCRIPT_PATH" ]; then
  echo "FAIL: run_install failed to install binary, wrappers, env file, or cached manage script" >&2
  exit 1
fi
if [ ! -e "$CLI_FALLBACK_LINK" ]; then
  echo "FAIL: expected fallback symlink at $CLI_FALLBACK_LINK when INSTALL_DIR is outside PATH" >&2
  exit 1
fi
sh -n "$CLI_PATH"

# 7. Subprocess tests for ldq-relay CLI (status, offline config, mirror persistence, logs, restart, uninstall --purge)
FAKEBIN="$TMP_DIR/fakebin"
mkdir -p "$FAKEBIN"
cat > "$FAKEBIN/id" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "-u" ]; then
  printf '0\n'
  exit 0
fi
exit 1
EOF
cat > "$FAKEBIN/uname" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "-m" ]; then
  printf 'x86_64\n'
  exit 0
fi
printf 'Linux\n'
EOF
cat > "$FAKEBIN/systemctl" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${TMP_DIR}/systemctl.log"
if [ "\${1:-}" = "is-active" ]; then
  exit 1
fi
exit 0
EOF
cat > "$FAKEBIN/journalctl" <<'EOF'
#!/bin/sh
printf 'mock-journal: %s\n' "$*"
EOF
cat > "$FAKEBIN/sysctl" <<'EOF'
#!/bin/sh
exit 0
EOF
cat > "$FAKEBIN/curl" <<EOF
#!/bin/sh
out=""
url=""
while [ "\$#" -gt 0 ]; do
  case "\$1" in
    -o|--output) out="\$2"; shift 2 ;;
    *) url="\$1"; shift ;;
  esac
done
printf '%s\n' "\$url" >> "${TMP_DIR}/curl_urls.log"
[ -n "\$out" ] || exit 1
case "\$url" in
  *install-relay.sh) cp "${SCRIPT_DIR}/install-relay.sh" "\$out" ;;
  *update-manifest.json) cp "${TMP_DIR}/mock-manifest.json" "\$out" ;;
  *ldq-remote-relay-v0.1.0-linux-amd64) cp "${MOCK_PAYLOAD}" "\$out" ;;
  *) exit 1 ;;
esac
EOF
cat > "$FAKEBIN/ufw" <<EOF
#!/bin/sh
if [ "\${1:-}" = "status" ]; then
  printf 'Status: active\n'
  exit 0
fi
printf '%s\n' "\$*" >> "${TMP_DIR}/ufw.log"
exit 0
EOF
chmod 755 "$FAKEBIN/id" "$FAKEBIN/uname" "$FAKEBIN/systemctl" "$FAKEBIN/journalctl" "$FAKEBIN/sysctl" "$FAKEBIN/curl" "$FAKEBIN/ufw"

assert_contains() {
  case "$1" in
    *"$2"*) ;;
    *)
      echo "FAIL: expected '$2' in output" >&2
      exit 1
      ;;
  esac
}

saved_token="$(awk -F= '$1=="TOKEN"{print $2}' "$ENV_FILE")"
OLD_PATH="$PATH"
PATH="${FAKEBIN}:${PATH}"
export LDQ_RELAY_SYSTEMD_RUNTIME_DIR="$SYSTEMD_RUNTIME_DIR"
export LDQ_RELAY_SYSTEMD_DIR="$SYSTEMD_DIR"
export LDQ_RELAY_INIT_D_DIR="$INIT_D_DIR"
export LDQ_RELAY_SYSCTL_FILE="$SYSCTL_CONF_FILE"

sh "$CLI_PATH" --help | grep -q 'config'
sh "$CLI_PATH" config --help | grep -q -- '--p2p-only'
sh "$CLI_PATH" config --help | grep -q -- '--probe-listen'
status_out="$(sh "$CLI_PATH" status)"
assert_contains "$status_out" ":34880"
assert_contains "$status_out" ":34881"
assert_contains "$status_out" "LDQ Remote Relay"

# Verify real configure_firewall opens both main port and auxiliary NAT probe port (or only main port when off)
(
  LDQ_RELAY_SOURCE_ONLY=1
  . "$REPO_ROOT/tools/deploy/install-relay.sh"
  SKIP_FIREWALL="0"
  LISTEN_ADDR=":34880"
  PROBE_LISTEN=""
  configure_firewall 2>/dev/null
)
assert_contains "$(cat "$TMP_DIR/ufw.log")" "allow 34880/udp"
assert_contains "$(cat "$TMP_DIR/ufw.log")" "allow 34881/udp"

: > "$TMP_DIR/ufw.log"
(
  LDQ_RELAY_SOURCE_ONLY=1
  . "$REPO_ROOT/tools/deploy/install-relay.sh"
  SKIP_FIREWALL="0"
  LISTEN_ADDR=":34880"
  PROBE_LISTEN="off"
  configure_firewall 2>/dev/null
)
assert_contains "$(cat "$TMP_DIR/ufw.log")" "allow 34880/udp"
if grep -q "34881/udp" "$TMP_DIR/ufw.log"; then
  echo "FAIL: configure_firewall should NOT open 34881/udp when PROBE_LISTEN=off" >&2
  exit 1
fi

sh "$CLI_PATH" config --p2p-only --max-rooms 4096 --mirror "https://ghfast.top/" --probe-listen "off" >/dev/null
assert_contains "$(cat "$ENV_FILE")" "P2P_ONLY='1'"
assert_contains "$(cat "$ENV_FILE")" "MAX_ROOMS='4096'"
assert_contains "$(cat "$ENV_FILE")" "MIRROR='https://ghfast.top/'"
assert_contains "$(cat "$ENV_FILE")" "PROBE_LISTEN='off'"
if [ "$(awk -F= '$1=="TOKEN"{print $2}' "$ENV_FILE")" != "$saved_token" ]; then
  echo "FAIL: ldq-relay config overwrote existing TOKEN" >&2
  exit 1
fi
if [ ! -f "$SYSTEMD_DIR/ldq-remote-relay.service" ]; then
  echo "FAIL: expected systemd unit written by ldq-relay config" >&2
  exit 1
fi
assert_contains "$(cat "$TMP_DIR/systemctl.log")" "restart ldq-remote-relay"

# Verify upgrade reuses persisted MIRROR automatically without passing --mirror
sh "$CLI_PATH" upgrade >/dev/null
assert_contains "$(cat "$TMP_DIR/curl_urls.log")" "https://ghfast.top/https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-relay.sh"
assert_contains "$(cat "$TMP_DIR/curl_urls.log")" "https://ghfast.top/https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/update-manifest.json"
assert_contains "$(cat "$ENV_FILE")" "MIRROR='https://ghfast.top/'"

sh "$CLI_PATH" --no-p2p-only --no-mirror --probe-listen "" >/dev/null
assert_contains "$(cat "$ENV_FILE")" "P2P_ONLY='0'"
assert_contains "$(cat "$ENV_FILE")" "MIRROR=''"
assert_contains "$(cat "$ENV_FILE")" "PROBE_LISTEN=''"

sh "$CLI_PATH" restart
logs_out="$(sh "$CLI_PATH" logs -n 5)"
assert_contains "$logs_out" "mock-journal:"

sh "$CLI_PATH" uninstall --purge >/dev/null
rm -f "$CLI_FALLBACK_LINK" 2>/dev/null || true
PATH="$OLD_PATH"
if [ -e "$BIN_PATH" ] || [ -e "$CLI_PATH" ] || [ -d "$SHARE_DIR" ] || [ -d "$CONFIG_DIR" ] || [ -e "$SYSTEMD_DIR/ldq-remote-relay.service" ]; then
  echo "FAIL: ldq-relay uninstall --purge left files behind" >&2
  exit 1
fi

echo "PASS: install-relay.sh P2P-only, capacity tuning & ldq-relay CLI tests succeeded"
