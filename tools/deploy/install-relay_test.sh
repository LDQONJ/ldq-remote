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

echo "PASS: install-relay.sh P2P-only & capacity tuning tests succeeded"
