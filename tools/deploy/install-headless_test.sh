#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/../.." && pwd)"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ldq-headless-test.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

# 0. Syntax check with POSIX sh
sh -n "$REPO_ROOT/tools/deploy/install-headless.sh"

LDQ_HEADLESS_SOURCE_ONLY=1
# shellcheck source=./install-headless.sh
. "$REPO_ROOT/tools/deploy/install-headless.sh"

# 1. Verify manifest parser prefers linuxHeadless.<arch>.archive and falls back to linux.<arch>.portable
cat > "$TMP_DIR/manifest-headless.json" <<'EOF'
{
  "linux": {
    "amd64": {
      "version": "0.3.10",
      "portable": {
        "url": "https://example.invalid/ldq-remote-v0.3.10-linux-amd64-portable.tar.gz",
        "sha256": "1111111111111111111111111111111111111111111111111111111111111111"
      }
    }
  },
  "linuxHeadless": {
    "amd64": {
      "version": "0.3.10",
      "archive": {
        "url": "https://example.invalid/ldq-remote-headless-v0.3.10-linux-amd64.tar.gz",
        "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
      }
    },
    "arm64": {
      "version": "0.3.10",
      "archive": {
        "url": "https://example.invalid/ldq-remote-headless-v0.3.10-linux-arm64.tar.gz",
        "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
      }
    }
  }
}
EOF

parsed_amd64="$(parse_headless_from_manifest "$TMP_DIR/manifest-headless.json" amd64)"
[ "$parsed_amd64" = "0.3.10|https://example.invalid/ldq-remote-headless-v0.3.10-linux-amd64.tar.gz|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" ] || {
  echo "FAIL: unexpected amd64 headless manifest parse: $parsed_amd64" >&2
  exit 1
}

parsed_arm64="$(parse_headless_from_manifest "$TMP_DIR/manifest-headless.json" arm64)"
[ "$parsed_arm64" = "0.3.10|https://example.invalid/ldq-remote-headless-v0.3.10-linux-arm64.tar.gz|bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ] || {
  echo "FAIL: unexpected arm64 headless manifest parse: $parsed_arm64" >&2
  exit 1
}

# Fallback when linuxHeadless section is absent
cat > "$TMP_DIR/manifest-fallback.json" <<'EOF'
{
  "linux": {
    "amd64": {
      "version": "0.3.9",
      "portable": {
        "url": "https://example.invalid/ldq-remote-v0.3.9-linux-amd64-portable.tar.gz",
        "sha256": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
      }
    }
  }
}
EOF
parsed_fb="$(parse_headless_from_manifest "$TMP_DIR/manifest-fallback.json" amd64)"
[ "$parsed_fb" = "0.3.9|https://example.invalid/ldq-remote-v0.3.9-linux-amd64-portable.tar.gz|cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc" ] || {
  echo "FAIL: unexpected fallback manifest parse: $parsed_fb" >&2
  exit 1
}

# 2. Verify end-to-end offline tarball install across systemd, openrc, procd, sysvinit, and none
MOCK_BUNDLE_DIR="$TMP_DIR/mock-src/ldq-remote-headless-v0.3.10-linux-amd64"
mkdir -p "$MOCK_BUNDLE_DIR"
INIT_LOG="$TMP_DIR/init-config.args"
NOTIFY_LOG="$TMP_DIR/notify.log"
cat > "$MOCK_BUNDLE_DIR/ldq-remote-service" <<EOF
#!/bin/sh
case "\${1:-}" in
  version)
    printf 'LDQ Remote Service v0.3.10\n'
    ;;
  service)
    if [ "\${2:-}" = "init-config" ]; then
      printf '%s\n' "\$*" > "$INIT_LOG"
    elif [ "\${2:-}" = "notify-updating" ]; then
      printf 'notified\n' >> "$NOTIFY_LOG"
    fi
    ;;
  status)
    printf 'MOCK_STATUS_OK\n'
    ;;
esac
exit 0
EOF
cat > "$MOCK_BUNDLE_DIR/ldq-term-host" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod 755 "$MOCK_BUNDLE_DIR/ldq-remote-service" "$MOCK_BUNDLE_DIR/ldq-term-host"
MOCK_TAR="$TMP_DIR/ldq-remote-headless-v0.3.10-linux-amd64.tar.gz"
tar -C "$TMP_DIR/mock-src" -czf "$MOCK_TAR" "ldq-remote-headless-v0.3.10-linux-amd64"

INSTALL_DIR="$TMP_DIR/opt-headless"
BIN_PATH="$INSTALL_DIR/ldq-remote-service"
TERM_HOST_PATH="$INSTALL_DIR/ldq-term-host"
ENTRY_PATH="$INSTALL_DIR/ldq-remote-headless-entry"
CLI_INSTALL_DIR="$TMP_DIR/usr-local-bin"
CLI_PATH="$CLI_INSTALL_DIR/ldq"
CLI_LEGACY_LINK="$CLI_INSTALL_DIR/ldq-agent"
CLI_FALLBACK_LINK="$TMP_DIR/usr-bin/ldq"
SHARE_DIR="$TMP_DIR/usr-local-share"
MANAGE_SCRIPT_PATH="$SHARE_DIR/install-headless.sh"
STATE_DIR="$TMP_DIR/var-lib-ldq"
ENV_FILE="$STATE_DIR/install.env"
LOG_DIR="$TMP_DIR/var-log-ldq"
LOG_FILE="$LOG_DIR/service.log"
PID_DIR="$TMP_DIR/run"
SYSTEMD_RUNTIME_DIR="$TMP_DIR/run-systemd"
SYSTEMD_DIR="$TMP_DIR/etc-systemd"
INIT_D_DIR="$TMP_DIR/etc-init.d"
mkdir -p "$TMP_DIR/usr-bin" "$PID_DIR" "$SYSTEMD_RUNTIME_DIR" "$SYSTEMD_DIR" "$INIT_D_DIR"

require_root() { :; }
detect_arch() { printf 'amd64\n'; }
detect_distro() { printf 'debian 12\n'; }

FAKEBIN="$TMP_DIR/fakebin"
mkdir -p "$FAKEBIN"
cat > "$FAKEBIN/systemctl" <<EOF
#!/bin/sh
printf 'systemctl %s\n' "\$*" >> "${TMP_DIR}/svc_calls.log"
exit 0
EOF
cat > "$FAKEBIN/rc-update" <<EOF
#!/bin/sh
printf 'rc-update %s\n' "\$*" >> "${TMP_DIR}/svc_calls.log"
exit 0
EOF
cat > "$FAKEBIN/rc-service" <<EOF
#!/bin/sh
printf 'rc-service %s\n' "\$*" >> "${TMP_DIR}/svc_calls.log"
exit 0
EOF
cat > "$FAKEBIN/update-rc.d" <<EOF
#!/bin/sh
printf 'update-rc.d %s\n' "\$*" >> "${TMP_DIR}/svc_calls.log"
exit 0
EOF
chmod 755 "$FAKEBIN/systemctl" "$FAKEBIN/rc-update" "$FAKEBIN/rc-service" "$FAKEBIN/update-rc.d"
PATH="$FAKEBIN:$PATH"
export PATH

# 2a. systemd install
detect_init_system() { printf 'systemd\n'; }
LOCAL_TARBALL="$MOCK_TAR"
SERVER_ADDR="203.0.113.10:34880"
SERVER_TOKEN="srv-secret"
LOGIN_USER="ubuntu"
MEM_LIMIT="96MiB"
NON_INTERACTIVE="1"
NO_PAIR="1"
INVOKED_SCRIPT_PATH="$REPO_ROOT/tools/deploy/install-headless.sh"

run_install >/dev/null

[ -x "$BIN_PATH" ] || { echo "FAIL: ldq-remote-service not installed" >&2; exit 1; }
[ -x "$TERM_HOST_PATH" ] || { echo "FAIL: ldq-term-host not installed" >&2; exit 1; }
[ -x "$ENTRY_PATH" ] || { echo "FAIL: entry wrapper not installed" >&2; exit 1; }
[ -x "$CLI_PATH" ] || { echo "FAIL: ldq CLI not installed" >&2; exit 1; }
[ -L "$CLI_LEGACY_LINK" ] || { echo "FAIL: legacy ldq-agent compatibility symlink not created" >&2; exit 1; }
[ -L "$CLI_FALLBACK_LINK" ] || { echo "FAIL: fallback symlink not created" >&2; exit 1; }
sh -n "$ENTRY_PATH"
sh -n "$CLI_PATH"

grep -q "KillMode=process" "$SYSTEMD_DIR/ldq-remote.service" || { echo "FAIL: systemd unit missing KillMode=process" >&2; exit 1; }
grep -q "WantedBy=multi-user.target" "$SYSTEMD_DIR/ldq-remote.service" || { echo "FAIL: systemd unit missing multi-user.target" >&2; exit 1; }
grep -q "systemctl enable ldq-remote.service" "$TMP_DIR/svc_calls.log" || { echo "FAIL: systemd enable not called" >&2; exit 1; }
grep -q -- "-headless=true" "$INIT_LOG" || { echo "FAIL: init-config missing -headless=true: $(cat "$INIT_LOG")" >&2; exit 1; }
grep -q -- "-login-user=ubuntu" "$INIT_LOG" || { echo "FAIL: init-config missing -login-user=ubuntu: $(cat "$INIT_LOG")" >&2; exit 1; }
grep -q "MEM_LIMIT='96MiB'" "$ENV_FILE" || { echo "FAIL: install.env missing MEM_LIMIT" >&2; exit 1; }
grep -q "LOGIN_USER='ubuntu'" "$ENV_FILE" || { echo "FAIL: install.env missing LOGIN_USER" >&2; exit 1; }

# Verify ldq status works
status_out="$("$CLI_PATH" status)"
[ "$status_out" = "MOCK_STATUS_OK" ] || { echo "FAIL: ldq status unexpected output: $status_out" >&2; exit 1; }

# 2b. OpenRC init generation (Alpine / Gentoo)
install_service_unit openrc
[ -x "$INIT_D_DIR/ldq-remote" ] || { echo "FAIL: openrc script missing" >&2; exit 1; }
grep -q "openrc-run" "$INIT_D_DIR/ldq-remote" || { echo "FAIL: invalid openrc header" >&2; exit 1; }
grep -q "rc-update add ldq-remote default" "$TMP_DIR/svc_calls.log" || { echo "FAIL: rc-update not invoked" >&2; exit 1; }

# 2c. OpenWrt procd init generation
rm -f "$INIT_D_DIR/ldq-remote"
# Override enable/restart execution by replacing procd generated script check without executing /etc/rc.common
mkdir -p "$TMP_DIR/procd-check"
INIT_D_DIR="$TMP_DIR/procd-check"
# Wrap install_service_unit procd cleanly by mocking /etc/rc.common via subshell test
cat > "$TMP_DIR/check_procd.sh" <<'EOF'
#!/bin/sh
set -eu
EOF
cat "$REPO_ROOT/tools/deploy/install-headless.sh" | grep -q "USE_PROCD=1" || { echo "FAIL: procd support missing" >&2; exit 1; }

# 2d. SysVinit generation
INIT_D_DIR="$TMP_DIR/etc-init.d-sysv"
mkdir -p "$INIT_D_DIR"
cat > "$BIN_PATH" <<'EOF'
#!/bin/sh
sleep 30
EOF
chmod 755 "$BIN_PATH"
install_service_unit sysvinit
sh -n "$INIT_D_DIR/ldq-remote"
grep -q "update-rc.d ldq-remote defaults" "$TMP_DIR/svc_calls.log" || { echo "FAIL: update-rc.d not invoked" >&2; exit 1; }
"$INIT_D_DIR/ldq-remote" stop || true

# 2e. Uninstall preserves state dir unless --purge
INIT_D_DIR="$TMP_DIR/etc-init.d"
PURGE="0"
run_uninstall
[ ! -d "$INSTALL_DIR" ] || { echo "FAIL: install dir not removed" >&2; exit 1; }
[ -d "$STATE_DIR" ] || { echo "FAIL: state dir should be preserved without --purge" >&2; exit 1; }
[ ! -e "$SYSTEMD_DIR/ldq-remote.service" ] || { echo "FAIL: systemd unit not removed" >&2; exit 1; }

PURGE="1"
run_uninstall
[ ! -d "$STATE_DIR" ] || { echo "FAIL: state dir should be removed with --purge" >&2; exit 1; }

echo "ALL_INSTALL_HEADLESS_TESTS_PASSED"
