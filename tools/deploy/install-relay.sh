#!/bin/sh
# LDQ Remote 中继服务跨 Linux 发行版自动部署 / 升级 / 卸载脚本
# 兼容 systemd (Debian/Ubuntu/CentOS/RHEL/Rocky/Fedora/Arch/openSUSE/Amazon Linux)、
# OpenRC (Alpine/Gentoo/Devuan)、SysVinit (update-rc.d/chkconfig) 及 OpenWrt procd。
# 用法示例：
#   sudo sh install-relay.sh
#   sudo sh install-relay.sh --port 34880 --token "MySecretKey" --mirror https://ghfast.top/
#   sudo sh install-relay.sh --binary ./ldq-remote-relay-v0.1.0-linux-amd64 --yes
#   sudo sh install-relay.sh --status
#   sudo sh install-relay.sh --uninstall

set -eu

REPO_SLUG="${LDQ_RELAY_REPO:-LDQONJ/ldq-remote}"
DEFAULT_MANIFEST_URL="https://github.com/${REPO_SLUG}/releases/download/latest-manifest/update-manifest.json"
DEFAULT_SCRIPT_URL="https://raw.githubusercontent.com/${REPO_SLUG}/main/tools/deploy/install-relay.sh"
DEFAULT_SERVICE_NAME="ldq-remote-relay"

INSTALL_DIR="${LDQ_RELAY_INSTALL_DIR:-/usr/local/bin}"
BIN_PATH="${INSTALL_DIR}/${DEFAULT_SERVICE_NAME}"
ENTRY_PATH="${INSTALL_DIR}/${DEFAULT_SERVICE_NAME}-entry"
CLI_PATH="${INSTALL_DIR}/ldq-relay"
CLI_FALLBACK_LINK="${LDQ_RELAY_CLI_FALLBACK_LINK:-/usr/bin/ldq-relay}"
SHARE_DIR="${LDQ_RELAY_SHARE_DIR:-/usr/local/share/${DEFAULT_SERVICE_NAME}}"
MANAGE_SCRIPT_PATH="${SHARE_DIR}/install-relay.sh"
CONFIG_DIR="${LDQ_RELAY_CONFIG_DIR:-/etc/${DEFAULT_SERVICE_NAME}}"
ENV_FILE="${CONFIG_DIR}/relay.env"
LOG_DIR="${LDQ_RELAY_LOG_DIR:-/var/log/${DEFAULT_SERVICE_NAME}}"
LOG_FILE="${LOG_DIR}/relay.log"
SYSTEMD_RUNTIME_DIR="${LDQ_RELAY_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}"
SYSTEMD_DIR="${LDQ_RELAY_SYSTEMD_DIR:-/etc/systemd/system}"
INIT_D_DIR="${LDQ_RELAY_INIT_D_DIR:-/etc/init.d}"
SYSCTL_CONF_FILE="${LDQ_RELAY_SYSCTL_FILE:-/etc/sysctl.d/99-ldq-remote-relay.conf}"
SERVICE_USER="ldq-relay"
INVOKED_SCRIPT_PATH="${0:-}"

ACTION="install"
PORT="34880"
LISTEN_ADDR=""
PROBE_LISTEN=""
TOKEN=""
PUBLIC_V4=""
PUBLIC_V6=""
MAX_RELAY_MBPS="200"
MAX_ROOMS="1024"
MAX_REPLAY_CACHE="65536"
MAX_REPLAY_PER_SCOPE="2048"
UDP_BUFFER_KB="7168"
P2P_ONLY="0"
MIRROR_PREFIX=""
MANIFEST_URL="$DEFAULT_MANIFEST_URL"
TARGET_TAG=""
LOCAL_BINARY=""
NON_INTERACTIVE="0"
SKIP_FIREWALL="0"
SKIP_SYSCTL="0"
PURGE="0"

PORT_SET="0"
LISTEN_SET="0"
PROBE_LISTEN_SET="0"
TOKEN_SET="0"
PUBLIC_V4_SET="0"
PUBLIC_V6_SET="0"
MAX_RELAY_SET="0"
MAX_ROOMS_SET="0"
MAX_REPLAY_CACHE_SET="0"
MAX_REPLAY_PER_SCOPE_SET="0"
UDP_BUFFER_KB_SET="0"
P2P_ONLY_SET="0"
MIRROR_SET="0"

log_info() {
  printf '[ldq-relay] %s\n' "$*" >&2
}

log_warn() {
  printf '[ldq-relay] [WARN] %s\n' "$*" >&2
}

die() {
  printf '[ldq-relay] [ERROR] %s\n' "$*" >&2
  exit 1
}

print_usage() {
  cat <<'EOF'
LDQ Remote 中继服务自动部署脚本 (支持 systemd / OpenRC / SysVinit / OpenWrt procd)

用法:
  sh install-relay.sh [选项]

操作模式:
  (默认)                  安装或平滑升级中继服务（保留已有密钥与配置）
  --status                查看当前安装版本、配置及服务运行状态
  --uninstall             停止并移除服务与二进制（默认保留 /etc/ldq-remote-relay 配置）
  --purge                 配合 --uninstall 使用，同时删除配置文件与日志

配置参数:
  --port <PORT>           UDP 监听端口（默认 34880；设置 --listen 后优先使用 --listen）
  --listen <ADDR>         自定义 UDP 监听地址（默认 :34880）
  --probe-listen <ADDR>   强力打洞双端口 NAT 探测辅助 UDP 监听地址（默认主端口+1，off 禁用）
  --token <SECRET>        服务端信令 HMAC 密钥（不填且无历史配置时自动生成随机密钥）
  --public-v4 <HOST:PORT> 可选公网 IPv4 通告地址
  --public-v6 <[IP6]:PORT> 可选公网 IPv6 通告地址
  --max-relay-mbps <N>        单房间中转限速 Mbps（默认 200，-1 为不限速）
  --max-rooms <N>             最大同时在线房间数（默认 1024）
  --max-replay-cache <N>      180 秒窗口防重放全局缓存上限（默认 65536）
  --max-replay-per-scope <N>  单源 IP 作用域 180 秒防重放上限（默认 2048）
  --udp-buffer-kb <N>         UDP 收发缓冲 KiB（默认 7168，-1 保持系统默认）
  --p2p-only                  仅提供 P2P 打洞/信令/配对/副屏协助，关闭中继转发服务
  --no-p2p-only           恢复完整中继转发服务（升级/改配时覆盖已有 -p2p-only）
  --mirror <URL>          GitHub 加速镜像前缀（如 https://ghfast.top/）
  --no-mirror             清除已保存的 GitHub 加速镜像前缀
  --tag <TAG>             指定 GitHub Release Tag（如 relay-v0.1.0 或 v0.1.0，默认查最新清单）
  --manifest-url <URL>    自定义 update-manifest.json 地址
  --binary <FILE>         使用本地已有二进制文件离线安装，不联网下载
  --skip-firewall         跳过自动放行 ufw / firewalld UDP 端口
  --skip-sysctl           跳过调整 UDP 内核缓冲区 sysctl 配置
  -y, --yes               非交互模式（自动确认，适合自动化/管道部署）
  -h, --help              显示此帮助信息
EOF
}

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --status)
        ACTION="status"
        shift
        ;;
      --uninstall)
        ACTION="uninstall"
        shift
        ;;
      --purge)
        PURGE="1"
        shift
        ;;
      --port)
        [ "$#" -ge 2 ] || die "--port 需要参数"
        PORT="$2"
        PORT_SET="1"
        shift 2
        ;;
      --listen)
        [ "$#" -ge 2 ] || die "--listen 需要参数"
        LISTEN_ADDR="$2"
        LISTEN_SET="1"
        shift 2
        ;;
      --probe-listen)
        [ "$#" -ge 2 ] || die "--probe-listen 需要参数"
        PROBE_LISTEN="$2"
        PROBE_LISTEN_SET="1"
        shift 2
        ;;
      --token)
        [ "$#" -ge 2 ] || die "--token 需要参数"
        TOKEN="$2"
        TOKEN_SET="1"
        shift 2
        ;;
      --public-v4)
        [ "$#" -ge 2 ] || die "--public-v4 需要参数"
        PUBLIC_V4="$2"
        PUBLIC_V4_SET="1"
        shift 2
        ;;
      --public-v6)
        [ "$#" -ge 2 ] || die "--public-v6 需要参数"
        PUBLIC_V6="$2"
        PUBLIC_V6_SET="1"
        shift 2
        ;;
      --max-relay-mbps)
        [ "$#" -ge 2 ] || die "--max-relay-mbps 需要参数"
        MAX_RELAY_MBPS="$2"
        MAX_RELAY_SET="1"
        shift 2
        ;;
      --max-rooms)
        [ "$#" -ge 2 ] || die "--max-rooms 需要参数"
        MAX_ROOMS="$2"
        MAX_ROOMS_SET="1"
        shift 2
        ;;
      --max-replay-cache)
        [ "$#" -ge 2 ] || die "--max-replay-cache 需要参数"
        MAX_REPLAY_CACHE="$2"
        MAX_REPLAY_CACHE_SET="1"
        shift 2
        ;;
      --max-replay-per-scope)
        [ "$#" -ge 2 ] || die "--max-replay-per-scope 需要参数"
        MAX_REPLAY_PER_SCOPE="$2"
        MAX_REPLAY_PER_SCOPE_SET="1"
        shift 2
        ;;
      --udp-buffer-kb)
        [ "$#" -ge 2 ] || die "--udp-buffer-kb 需要参数"
        UDP_BUFFER_KB="$2"
        UDP_BUFFER_KB_SET="1"
        shift 2
        ;;
      --p2p-only)
        P2P_ONLY="1"
        P2P_ONLY_SET="1"
        shift
        ;;
      --no-p2p-only|--enable-relay)
        P2P_ONLY="0"
        P2P_ONLY_SET="1"
        shift
        ;;
      --mirror)
        [ "$#" -ge 2 ] || die "--mirror 需要参数"
        MIRROR_PREFIX="$2"
        MIRROR_SET="1"
        shift 2
        ;;
      --no-mirror)
        MIRROR_PREFIX=""
        MIRROR_SET="1"
        shift
        ;;
      --tag|--version)
        [ "$#" -ge 2 ] || die "$1 需要参数"
        TARGET_TAG="$2"
        shift 2
        ;;
      --manifest-url)
        [ "$#" -ge 2 ] || die "--manifest-url 需要参数"
        MANIFEST_URL="$2"
        shift 2
        ;;
      --binary)
        [ "$#" -ge 2 ] || die "--binary 需要参数"
        LOCAL_BINARY="$2"
        shift 2
        ;;
      --skip-firewall)
        SKIP_FIREWALL="1"
        shift
        ;;
      --skip-sysctl)
        SKIP_SYSCTL="1"
        shift
        ;;
      -y|--yes)
        NON_INTERACTIVE="1"
        shift
        ;;
      -h|--help)
        print_usage
        exit 0
        ;;
      *)
        die "未知参数: $1（使用 --help 查看帮助）"
        ;;
    esac
  done
}

require_root() {
  if [ "$(id -u)" -ne 0 ]; then
    die "请使用 root 权限运行此脚本（例如 sudo sh $0）"
  fi
}

detect_arch() {
  raw_arch="$(uname -m)"
  case "$raw_arch" in
    x86_64|amd64)
      printf 'amd64\n'
      ;;
    aarch64|arm64)
      printf 'arm64\n'
      ;;
    *)
      die "当前 CPU 架构 ($raw_arch) 暂不支持，仅提供 linux-amd64 与 linux-arm64"
      ;;
  esac
}

detect_distro() {
  if [ -r /etc/os-release ]; then
    # shellcheck disable=SC1091
    . /etc/os-release
    printf '%s %s\n' "${ID:-linux}" "${VERSION_ID:-}"
  else
    uname -s
  fi
}

detect_init_system() {
  if [ -d "$SYSTEMD_RUNTIME_DIR" ] && command -v systemctl >/dev/null 2>&1; then
    printf 'systemd\n'
    return 0
  fi
  if command -v openrc-run >/dev/null 2>&1 || { command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1; }; then
    printf 'openrc\n'
    return 0
  fi
  if [ -f /etc/rc.common ] && command -v /sbin/procd >/dev/null 2>&1; then
    printf 'procd\n'
    return 0
  fi
  if [ -d "$INIT_D_DIR" ]; then
    printf 'sysvinit\n'
    return 0
  fi
  printf 'none\n'
}

normalize_mirror() {
  raw="$1"
  [ -n "$raw" ] || { printf '\n'; return 0; }
  case "$raw" in
    http://*|https://*) ;;
    *) raw="https://${raw}" ;;
  esac
  case "$raw" in
    */) printf '%s\n' "$raw" ;;
    *) printf '%s/\n' "$raw" ;;
  esac
}

wrap_mirror_url() {
  target_url="$1"
  mirror="$2"
  if [ -z "$mirror" ]; then
    printf '%s\n' "$target_url"
    return 0
  fi
  case "$target_url" in
    "${mirror}"*) printf '%s\n' "$target_url" ;;
    *) printf '%s%s\n' "$mirror" "$target_url" ;;
  esac
}

http_download() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fSL --connect-timeout 15 --max-time 300 --retry 3 -o "$out" "$url"
    return $?
  fi
  if command -v wget >/dev/null 2>&1; then
    wget -q --timeout=30 -O "$out" "$url"
    return $?
  fi
  die "未找到 curl 或 wget，请先安装其中之一后重试"
}

calc_sha256() {
  file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$file" | awk '{print tolower($NF)}'
    return 0
  fi
  return 1
}

verify_sha256() {
  file="$1"
  expected="$2"
  if [ -z "$expected" ]; then
    log_warn "未获取到预期 SHA-256，跳过校验"
    return 0
  fi
  actual="$(calc_sha256 "$file" || true)"
  if [ -z "$actual" ]; then
    log_warn "系统缺少 sha256sum / openssl，无法校验证书指纹"
    return 0
  fi
  expected_lower="$(printf '%s' "$expected" | tr 'A-F' 'a-f')"
  if [ "$actual" != "$expected_lower" ]; then
    die "SHA-256 校验失败！期望: ${expected_lower}，实际: ${actual}"
  fi
  log_info "SHA-256 校验通过 (${actual})"
}

generate_random_token() {
  if command -v openssl >/dev/null 2>&1; then
    tok="$(openssl rand -hex 16 2>/dev/null || true)"
    if [ -n "$tok" ]; then
      printf '%s\n' "$tok"
      return 0
    fi
  fi
  if [ -r /dev/urandom ]; then
    if command -v od >/dev/null 2>&1; then
      tok="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n\r\t')"
      if [ -n "$tok" ]; then
        printf '%s\n' "$tok"
        return 0
      fi
    fi
    if command -v sha256sum >/dev/null 2>&1; then
      head -c 64 /dev/urandom | sha256sum | cut -c1-32
      return 0
    fi
  fi
  printf '%s%s\n' "$(date +%s)" "$$"
}

# 从 update-manifest.json 解析出 <version>|<url>|<sha256>
parse_relay_from_manifest() {
  manifest_file="$1"
  arch="$2"
  key="linuxAmd64"
  if [ "$arch" = "arm64" ]; then
    key="linuxArm64"
  fi

  if command -v python3 >/dev/null 2>&1; then
    python3 - "$manifest_file" "$key" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
relay = data.get("relay") or {}
asset = relay.get(sys.argv[2]) or {}
ver = str(relay.get("version") or "").strip()
url = str(asset.get("url") or "").strip()
sha = str(asset.get("sha256") or "").strip().lower()
if not url:
    sys.exit(1)
print(f"{ver}|{url}|{sha}")
PYEOF
    return $?
  fi

  if command -v node >/dev/null 2>&1; then
    node -e '
      const fs = require("fs");
      const m = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
      const r = m.relay || {};
      const a = r[process.argv[2]] || {};
      if (!a.url) process.exit(1);
      process.stdout.write(`${r.version || ""}|${a.url || ""}|${String(a.sha256 || "").toLowerCase()}\n`);
    ' "$manifest_file" "$key"
    return $?
  fi

  if command -v jq >/dev/null 2>&1; then
    ver="$(jq -r '.relay.version // ""' "$manifest_file")"
    url="$(jq -r ".relay.${key}.url // \"\"" "$manifest_file")"
    sha="$(jq -r ".relay.${key}.sha256 // \"\"" "$manifest_file" | tr 'A-F' 'a-f')"
    [ -n "$url" ] || return 1
    printf '%s|%s|%s\n' "$ver" "$url" "$sha"
    return 0
  fi

  # 纯 POSIX awk 兜底：兼容格式化后的多行 JSON
  awk -v target_key="\"$key\"" '
    /"relay"[[:space:]]*:[[:space:]]*\{/ { in_relay=1; relay_depth=1; next }
    in_relay {
      line=$0
      if (in_asset == 0 && relay_depth == 1 && match(line, /"version"[[:space:]]*:[[:space:]]*"[^"]*"/)) {
        v = substr(line, RSTART, RLENGTH)
        sub(/.*"version"[[:space:]]*:[[:space:]]*"/, "", v)
        sub(/"$/, "", v)
        ver = v
      }
      if (index(line, target_key) > 0 && line ~ /:[[:space:]]*\{/) {
        in_asset=1
        asset_depth=relay_depth
      }
      if (in_asset == 1) {
        if (match(line, /"url"[[:space:]]*:[[:space:]]*"[^"]*"/)) {
          u = substr(line, RSTART, RLENGTH)
          sub(/.*"url"[[:space:]]*:[[:space:]]*"/, "", u)
          sub(/"$/, "", u)
          url = u
        }
        if (match(line, /"sha256"[[:space:]]*:[[:space:]]*"[^"]*"/)) {
          s = substr(line, RSTART, RLENGTH)
          sub(/.*"sha256"[[:space:]]*:[[:space:]]*"/, "", s)
          sub(/"$/, "", s)
          sha = tolower(s)
        }
      }
      n_open = gsub(/\{/, "{", line)
      n_close = gsub(/\}/, "}", line)
      relay_depth += n_open - n_close
      if (in_asset == 1 && relay_depth <= asset_depth) {
        in_asset=0
      }
      if (relay_depth <= 0) {
        in_relay=0
      }
    }
    END {
      if (url == "") exit 1
      printf "%s|%s|%s\n", ver, url, sha
    }
  ' "$manifest_file"
}

load_existing_env() {
  if [ -r "$ENV_FILE" ]; then
    # 安全读取已有 KEY=VALUE，不覆盖命令行显式传入的参数
    while IFS='=' read -r k v || [ -n "$k" ]; do
      case "$k" in
        ""|\#*) continue ;;
      esac
      case "$v" in
        \'*\')
          v="${v#\'}"
          v="${v%\'}"
          v="$(printf '%s' "$v" | sed "s/'\\\\''/'/g")"
          ;;
        \"*\")
          v="${v#\"}"
          v="${v%\"}"
          ;;
      esac
      case "$k" in
        LISTEN)
          if [ "$LISTEN_SET" = "0" ] && [ "$PORT_SET" = "0" ] && [ -n "$v" ]; then LISTEN_ADDR="$v"; fi
          ;;
        PROBE_LISTEN)
          if [ "$PROBE_LISTEN_SET" = "0" ]; then PROBE_LISTEN="$v"; fi
          ;;
        TOKEN)
          if [ "$TOKEN_SET" = "0" ] && [ -n "$v" ]; then TOKEN="$v"; fi
          ;;
        PUBLIC_V4)
          if [ "$PUBLIC_V4_SET" = "0" ]; then PUBLIC_V4="$v"; fi
          ;;
        PUBLIC_V6)
          if [ "$PUBLIC_V6_SET" = "0" ]; then PUBLIC_V6="$v"; fi
          ;;
        MAX_RELAY_MBPS)
          if [ "$MAX_RELAY_SET" = "0" ] && [ -n "$v" ]; then MAX_RELAY_MBPS="$v"; fi
          ;;
        MAX_ROOMS)
          if [ "$MAX_ROOMS_SET" = "0" ] && [ -n "$v" ]; then MAX_ROOMS="$v"; fi
          ;;
        MAX_REPLAY_CACHE)
          if [ "$MAX_REPLAY_CACHE_SET" = "0" ] && [ -n "$v" ]; then MAX_REPLAY_CACHE="$v"; fi
          ;;
        MAX_REPLAY_PER_SCOPE)
          if [ "$MAX_REPLAY_PER_SCOPE_SET" = "0" ] && [ -n "$v" ]; then MAX_REPLAY_PER_SCOPE="$v"; fi
          ;;
        UDP_BUFFER_KB)
          if [ "$UDP_BUFFER_KB_SET" = "0" ] && [ -n "$v" ]; then UDP_BUFFER_KB="$v"; fi
          ;;
        P2P_ONLY)
          if [ "$P2P_ONLY_SET" = "0" ]; then
            case "$v" in
              1|true|TRUE|yes|YES) P2P_ONLY="1" ;;
              0|false|FALSE|no|NO|"") P2P_ONLY="0" ;;
            esac
          fi
          ;;
        MIRROR)
          if [ "$MIRROR_SET" = "0" ]; then MIRROR_PREFIX="$v"; fi
          ;;
      esac
      :
    done < "$ENV_FILE"
  fi
}

ensure_service_user() {
  if id "$SERVICE_USER" >/dev/null 2>&1; then
    return 0
  fi
  if command -v useradd >/dev/null 2>&1; then
    nologin_bin="/usr/sbin/nologin"
    [ -x "$nologin_bin" ] || nologin_bin="/sbin/nologin"
    [ -x "$nologin_bin" ] || nologin_bin="/bin/false"
    if useradd --system --no-create-home --shell "$nologin_bin" "$SERVICE_USER" >/dev/null 2>&1 || \
       useradd -r -M -s "$nologin_bin" "$SERVICE_USER" >/dev/null 2>&1; then
      return 0
    fi
  elif command -v adduser >/dev/null 2>&1; then
    # Alpine / BusyBox adduser 或 Debian adduser
    addgroup -S "$SERVICE_USER" >/dev/null 2>&1 || true
    if adduser -S -D -H -G "$SERVICE_USER" -s /sbin/nologin "$SERVICE_USER" >/dev/null 2>&1 || \
       adduser --system --no-create-home --group "$SERVICE_USER" >/dev/null 2>&1; then
      return 0
    fi
  fi
  log_warn "无法创建专用非特权用户 ${SERVICE_USER}，将回退使用 root 运行服务"
  SERVICE_USER="root"
}

extract_port_from_listen() {
  l="$1"
  p="${l##*:}"
  case "$p" in
    ""|*[!0-9]*) printf '%s\n' "$PORT" ;;
    *) printf '%s\n' "$p" ;;
  esac
}

validate_port() {
  p="$1"
  case "$p" in
    ""|*[!0-9]*) die "端口必须为 1-65535 的数字: $p" ;;
  esac
  if [ "$p" -lt 1 ] || [ "$p" -gt 65535 ]; then
    die "端口超出范围 (1-65535): $p"
  fi
}

resolve_probe_port() {
  main_p="$1"
  probe_raw="${2:-}"
  probe_lower="$(printf '%s' "$probe_raw" | tr 'A-Z' 'a-z')"
  case "$probe_lower" in
    off|none)
      printf '\n'
      return 0
      ;;
    "")
      if [ "$main_p" -ge 1 ] && [ "$main_p" -lt 65535 ]; then
        printf '%s\n' "$((main_p + 1))"
      else
        printf '\n'
      fi
      return 0
      ;;
  esac
  pp="${probe_raw##*:}"
  case "$pp" in
    ""|*[!0-9]*) die "--probe-listen 端口无效: $probe_raw（需为 :端口、IP:端口 或 off）" ;;
  esac
  validate_port "$pp"
  printf '%s\n' "$pp"
}

validate_positive_int() {
  name="$1"
  val="$2"
  case "$val" in
    ""|*[!0-9]*) die "${name} 必须为正整数: $val" ;;
  esac
  if [ "$val" -le 0 ]; then
    die "${name} 必须大于 0: $val"
  fi
}

validate_udp_buffer_kb() {
  val="$1"
  if [ "$val" = "-1" ]; then
    return 0
  fi
  case "$val" in
    ""|*[!0-9]*) die "--udp-buffer-kb 必须为非负整数或 -1: $val" ;;
  esac
}

shell_quote() {
  printf "'"
  printf '%s' "$1" | sed "s/'/'\\\\''/g"
  printf "'"
}

write_env_and_wrapper() {
  mkdir -p "$CONFIG_DIR" "$LOG_DIR"
  chmod 755 "$CONFIG_DIR" "$LOG_DIR"

  {
    printf '# LDQ Remote 中继服务配置 (修改后请重启服务生效)\n'
    printf 'LISTEN=%s\n' "$(shell_quote "$LISTEN_ADDR")"
    printf 'PROBE_LISTEN=%s\n' "$(shell_quote "$PROBE_LISTEN")"
    printf 'TOKEN=%s\n' "$(shell_quote "$TOKEN")"
    printf 'PUBLIC_V4=%s\n' "$(shell_quote "$PUBLIC_V4")"
    printf 'PUBLIC_V6=%s\n' "$(shell_quote "$PUBLIC_V6")"
    printf 'MAX_RELAY_MBPS=%s\n' "$(shell_quote "$MAX_RELAY_MBPS")"
    printf 'MAX_ROOMS=%s\n' "$(shell_quote "$MAX_ROOMS")"
    printf 'MAX_REPLAY_CACHE=%s\n' "$(shell_quote "$MAX_REPLAY_CACHE")"
    printf 'MAX_REPLAY_PER_SCOPE=%s\n' "$(shell_quote "$MAX_REPLAY_PER_SCOPE")"
    printf 'UDP_BUFFER_KB=%s\n' "$(shell_quote "$UDP_BUFFER_KB")"
    printf 'P2P_ONLY=%s\n' "$(shell_quote "$P2P_ONLY")"
    printf 'MIRROR=%s\n' "$(shell_quote "$MIRROR_PREFIX")"
  } > "$ENV_FILE"

  if [ "$SERVICE_USER" != "root" ]; then
    chown root:"$SERVICE_USER" "$ENV_FILE" || chown "$SERVICE_USER" "$ENV_FILE" || true
    chown -R "$SERVICE_USER":"$SERVICE_USER" "$LOG_DIR" >/dev/null 2>&1 || chown -R "$SERVICE_USER" "$LOG_DIR" || true
    chmod 640 "$ENV_FILE"
  else
    chmod 600 "$ENV_FILE"
  fi

  cat > "$ENTRY_PATH" <<EOF
#!/bin/sh
set -eu
ENV_FILE=$(shell_quote "$ENV_FILE")
if [ -r "\$ENV_FILE" ]; then
  # shellcheck disable=SC1090
  . "\$ENV_FILE"
fi
set -- server -listen "\${LISTEN:-:34880}" -max-relay-mbps "\${MAX_RELAY_MBPS:-200}"
if [ -n "\${PROBE_LISTEN:-}" ]; then
  set -- "\$@" -probe-listen "\$PROBE_LISTEN"
fi
set -- "\$@" -max-rooms "\${MAX_ROOMS:-1024}" -max-replay-cache "\${MAX_REPLAY_CACHE:-65536}" -max-replay-per-scope "\${MAX_REPLAY_PER_SCOPE:-2048}" -udp-buffer-kb "\${UDP_BUFFER_KB:-7168}"
if [ -n "\${TOKEN:-}" ]; then
  set -- "\$@" -token "\$TOKEN"
fi
if [ -n "\${PUBLIC_V4:-}" ]; then
  set -- "\$@" -public-v4 "\$PUBLIC_V4"
fi
if [ -n "\${PUBLIC_V6:-}" ]; then
  set -- "\$@" -public-v6 "\$PUBLIC_V6"
fi
case "\${P2P_ONLY:-0}" in
  1|true|TRUE|yes|YES)
    set -- "\$@" -p2p-only
    ;;
esac
exec $(shell_quote "$BIN_PATH") "\$@"
EOF
  chmod 755 "$ENTRY_PATH"
}

write_cli_wrapper() {
  mkdir -p "$INSTALL_DIR" "$SHARE_DIR"
  chmod 755 "$SHARE_DIR"

  # 1. 持久化完整部署/管理脚本到 SHARE_DIR，供 ldq-relay 离线改配/查看状态/卸载使用
  dst_dir="$(CDPATH= cd -- "$(dirname -- "$MANAGE_SCRIPT_PATH")" 2>/dev/null && pwd || printf '%s' "$SHARE_DIR")"
  dst_file="${dst_dir}/$(basename -- "$MANAGE_SCRIPT_PATH")"
  copied_self="0"
  if [ -n "$INVOKED_SCRIPT_PATH" ] && [ -r "$INVOKED_SCRIPT_PATH" ] && grep -q 'LDQ_RELAY_SOURCE_ONLY:-0' "$INVOKED_SCRIPT_PATH" 2>/dev/null; then
    src_dir="$(CDPATH= cd -- "$(dirname -- "$INVOKED_SCRIPT_PATH")" 2>/dev/null && pwd || printf '')"
    src_file="${src_dir}/$(basename -- "$INVOKED_SCRIPT_PATH")"
    if [ -n "$src_dir" ] && [ "$src_file" = "$dst_file" ]; then
      copied_self="1"
    elif cp "$INVOKED_SCRIPT_PATH" "${MANAGE_SCRIPT_PATH}.new" 2>/dev/null; then
      chmod 755 "${MANAGE_SCRIPT_PATH}.new"
      mv -f "${MANAGE_SCRIPT_PATH}.new" "$MANAGE_SCRIPT_PATH"
      copied_self="1"
    fi
  fi

  if [ "$copied_self" = "0" ] && [ -z "$LOCAL_BINARY" ]; then
    mirror_norm="$(normalize_mirror "$MIRROR_PREFIX")"
    script_dl_url="$(wrap_mirror_url "$DEFAULT_SCRIPT_URL" "$mirror_norm")"
    if http_download "$script_dl_url" "${MANAGE_SCRIPT_PATH}.new" >/dev/null 2>&1 && \
       grep -q 'LDQ_RELAY_SOURCE_ONLY:-0' "${MANAGE_SCRIPT_PATH}.new" 2>/dev/null; then
      chmod 755 "${MANAGE_SCRIPT_PATH}.new"
      mv -f "${MANAGE_SCRIPT_PATH}.new" "$MANAGE_SCRIPT_PATH"
      copied_self="1"
    else
      rm -f "${MANAGE_SCRIPT_PATH}.new"
      log_warn "未能缓存本地管理脚本到 ${MANAGE_SCRIPT_PATH}（首次执行 ldq-relay config/upgrade 时将按需自动拉取）"
    fi
  fi

  # 2. 生成简洁入口 CLI 命令到 PATH（默认 /usr/local/bin/ldq-relay）
  {
    printf '#!/bin/sh\n'
    printf 'set -eu\n\n'
    printf 'SERVICE_NAME=%s\n' "$(shell_quote "$DEFAULT_SERVICE_NAME")"
    printf 'INSTALL_DIR=%s\n' "$(shell_quote "$INSTALL_DIR")"
    printf 'BIN_PATH=%s\n' "$(shell_quote "$BIN_PATH")"
    printf 'SHARE_DIR=%s\n' "$(shell_quote "$SHARE_DIR")"
    printf 'MANAGE_SCRIPT=%s\n' "$(shell_quote "$MANAGE_SCRIPT_PATH")"
    printf 'CONFIG_DIR=%s\n' "$(shell_quote "$CONFIG_DIR")"
    printf 'ENV_FILE=%s\n' "$(shell_quote "$ENV_FILE")"
    printf 'LOG_DIR=%s\n' "$(shell_quote "$LOG_DIR")"
    printf 'LOG_FILE=%s\n' "$(shell_quote "$LOG_FILE")"
    printf 'CLI_FALLBACK_LINK=%s\n' "$(shell_quote "$CLI_FALLBACK_LINK")"
    printf 'DEFAULT_SCRIPT_URL=%s\n' "$(shell_quote "$DEFAULT_SCRIPT_URL")"
  } > "${CLI_PATH}.new"

  cat >> "${CLI_PATH}.new" <<'CLI_EOF'

show_help() {
  cat <<'HELP_EOF'
LDQ Remote 中继服务管理工具 (ldq-relay)

用法:
  ldq-relay <命令|选项>

常用命令:
  status                    查看当前安装版本、参数配置与服务运行状态
  config [参数...]          离线调整参数并自动重启服务（无需重新下载，支持与安装脚本相同的参数）
                            示例: sudo ldq-relay config --p2p-only --max-rooms 4096
  start | stop | restart    启动 / 停止 / 重启中继服务
  logs [-f | -n <行数>]     查看运行日志（默认实时跟踪 -f）
  upgrade [参数...]         从 GitHub 在线拉取最新版本升级（保留已有密钥与配置）
  uninstall [--purge]       卸载中继服务（加 --purge 同时移除配置与日志）
  help | -h | --help        显示帮助信息

常用调参示例:
  sudo ldq-relay config --port 34880 --token "NewSecretKey"
  sudo ldq-relay config --p2p-only --max-rooms 4096 --max-replay-cache 262144
  sudo ldq-relay config --no-p2p-only --max-relay-mbps -1
  sudo ldq-relay --p2p-only          (也可省略 config 直接传调参选项)
HELP_EOF
}

require_root_cli() {
  if [ "$(id -u)" -ne 0 ]; then
    printf '[ldq-relay] [ERROR] 请使用 root 权限执行，例如: sudo ldq-relay %s\n' "$*" >&2
    exit 1
  fi
}

read_saved_mirror() {
  [ -r "$ENV_FILE" ] || return 0
  while IFS='=' read -r k v || [ -n "$k" ]; do
    [ "$k" = "MIRROR" ] || continue
    case "$v" in
      \'*\') v="${v#\'}"; v="${v%\'}"; v="$(printf '%s' "$v" | sed "s/'\\\\''/'/g")" ;;
      \"*\") v="${v#\"}"; v="${v%\"}" ;;
    esac
    printf '%s' "$v"
    return 0
  done < "$ENV_FILE"
  return 0
}

extract_mirror_override() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --no-mirror) printf '__NONE__'; return 0 ;;
      --mirror)
        if [ "$#" -ge 2 ]; then
          printf '%s' "$2"
          return 0
        fi
        ;;
    esac
    shift
  done
  return 0
}

fetch_manage_script() {
  dl_mirror="$1"
  if [ -n "$dl_mirror" ]; then
    case "$dl_mirror" in
      http://*|https://*) ;;
      *) dl_mirror="https://${dl_mirror}" ;;
    esac
    case "$dl_mirror" in
      */) ;;
      *) dl_mirror="${dl_mirror}/" ;;
    esac
  fi
  url="${dl_mirror}${DEFAULT_SCRIPT_URL}"
  mkdir -p "$(dirname "$MANAGE_SCRIPT")"
  tmp_script="${MANAGE_SCRIPT}.tmp.$$"
  if command -v curl >/dev/null 2>&1; then
    curl -fSL --connect-timeout 15 --max-time 120 --retry 2 -o "$tmp_script" "$url" || {
      rm -f "$tmp_script"
      return 1
    }
  elif command -v wget >/dev/null 2>&1; then
    wget -q --timeout=30 -O "$tmp_script" "$url" || {
      rm -f "$tmp_script"
      return 1
    }
  else
    rm -f "$tmp_script"
    printf '[ldq-relay] [ERROR] 未找到 curl 或 wget，无法拉取管理脚本\n' >&2
    return 1
  fi
  if ! grep -q 'LDQ_RELAY_SOURCE_ONLY:-0' "$tmp_script" 2>/dev/null; then
    rm -f "$tmp_script"
    printf '[ldq-relay] [ERROR] 下载的管理脚本内容异常: %s\n' "$url" >&2
    return 1
  fi
  chmod 755 "$tmp_script"
  mv -f "$tmp_script" "$MANAGE_SCRIPT"
}

ensure_manage_script() {
  force_refresh="${1:-0}"
  shift || true
  if [ "$force_refresh" = "0" ] && [ -x "$MANAGE_SCRIPT" ]; then
    return 0
  fi
  m="$(extract_mirror_override "$@")"
  if [ "$m" = "__NONE__" ]; then
    m=""
  elif [ -z "$m" ]; then
    m="$(read_saved_mirror)"
  fi
  if ! fetch_manage_script "$m"; then
    [ -x "$MANAGE_SCRIPT" ] && return 0
    return 1
  fi
}

run_manage_script() {
  LDQ_RELAY_SOURCE_ONLY=0 \
  LDQ_RELAY_INSTALL_DIR="$INSTALL_DIR" \
  LDQ_RELAY_SHARE_DIR="$SHARE_DIR" \
  LDQ_RELAY_CONFIG_DIR="$CONFIG_DIR" \
  LDQ_RELAY_LOG_DIR="$LOG_DIR" \
  LDQ_RELAY_CLI_FALLBACK_LINK="$CLI_FALLBACK_LINK" \
  exec sh "$MANAGE_SCRIPT" "$@"
}

fallback_status() {
  printf '=== LDQ Remote Relay 运行状态 (精简视图) ===\n'
  if [ -x "$BIN_PATH" ]; then
    ver="$("$BIN_PATH" version 2>/dev/null || echo '未知')"
    printf '安装路径 : %s (%s)\n' "$BIN_PATH" "$ver"
  else
    printf '安装路径 : 未安装\n'
  fi
  if [ -r "$ENV_FILE" ]; then
    printf '配置文件 : %s\n' "$ENV_FILE"
    cat "$ENV_FILE"
  elif [ -e "$ENV_FILE" ]; then
    printf '配置文件 : %s (无读取权限，请使用 sudo ldq-relay status)\n' "$ENV_FILE"
  else
    printf '配置文件 : 未创建\n'
  fi
}

service_ctl() {
  verb="$1"
  require_root_cli "$verb"
  if [ -d "${LDQ_RELAY_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}" ] && command -v systemctl >/dev/null 2>&1; then
    exec systemctl "$verb" "$SERVICE_NAME"
  elif command -v rc-service >/dev/null 2>&1; then
    exec rc-service "$SERVICE_NAME" "$verb"
  elif [ -x "${LDQ_RELAY_INIT_D_DIR:-/etc/init.d}/${SERVICE_NAME}" ]; then
    exec "${LDQ_RELAY_INIT_D_DIR:-/etc/init.d}/${SERVICE_NAME}" "$verb"
  else
    printf '[ldq-relay] [ERROR] 未检测到受支持的服务管理器，请检查服务是否已安装\n' >&2
    exit 1
  fi
}

show_logs() {
  if [ -d "${LDQ_RELAY_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}" ] && command -v journalctl >/dev/null 2>&1; then
    if [ "$#" -eq 0 ]; then
      exec journalctl -u "$SERVICE_NAME" -n 80 -f --no-pager
    fi
    exec journalctl -u "$SERVICE_NAME" --no-pager "$@"
  fi
  if [ ! -r "$LOG_FILE" ]; then
    printf '[ldq-relay] [ERROR] 无法读取日志文件: %s（可尝试 sudo ldq-relay logs）\n' "$LOG_FILE" >&2
    exit 1
  fi
  if [ "$#" -eq 0 ]; then
    exec tail -n 80 -f "$LOG_FILE"
  fi
  exec tail "$@" "$LOG_FILE"
}

has_source_override_flag() {
  for arg in "$@"; do
    case "$arg" in
      --binary|--tag|--version|--manifest-url) return 0 ;;
    esac
  done
  return 1
}

if [ "$#" -eq 0 ]; then
  show_help
  exit 0
fi

cmd="$1"
case "$cmd" in
  help|-h|--help)
    show_help
    exit 0
    ;;
  status|--status)
    shift
    if ensure_manage_script 0 "$@" 2>/dev/null; then
      run_manage_script --status "$@"
    fi
    fallback_status
    exit 0
    ;;
  start|stop|restart)
    service_ctl "$cmd"
    ;;
  logs|log)
    shift
    show_logs "$@"
    ;;
  config|set|tune)
    shift
    case "${1:-}" in
      -h|--help)
        ensure_manage_script 0 "$@" || exit 1
        run_manage_script --help
        ;;
    esac
    require_root_cli "config $*"
    ensure_manage_script 0 "$@" || exit 1
    if ! has_source_override_flag "$@" && [ -x "$BIN_PATH" ]; then
      run_manage_script --binary "$BIN_PATH" -y "$@"
    fi
    run_manage_script -y "$@"
    ;;
  upgrade|update)
    shift
    require_root_cli "upgrade $*"
    ensure_manage_script 1 "$@" || exit 1
    run_manage_script -y "$@"
    ;;
  uninstall|--uninstall)
    shift
    require_root_cli "uninstall $*"
    ensure_manage_script 0 "$@" || exit 1
    run_manage_script --uninstall "$@"
    ;;
  -*)
    if has_source_override_flag "$@" || [ ! -x "$BIN_PATH" ]; then
      require_root_cli "$*"
      ensure_manage_script 0 "$@" || exit 1
      run_manage_script -y "$@"
    fi
    require_root_cli "$*"
    ensure_manage_script 0 "$@" || exit 1
    run_manage_script --binary "$BIN_PATH" -y "$@"
    ;;
  *)
    printf '[ldq-relay] [ERROR] 未知命令: %s（运行 ldq-relay --help 查看帮助）\n' "$cmd" >&2
    exit 1
    ;;
esac
CLI_EOF
  chmod 755 "${CLI_PATH}.new"
  mv -f "${CLI_PATH}.new" "$CLI_PATH"

  case ":${PATH:-}:" in
    *":${INSTALL_DIR}:"*) ;;
    *)
      if [ -n "$CLI_FALLBACK_LINK" ]; then
        link_dir="$(dirname "$CLI_FALLBACK_LINK")"
        if [ -d "$link_dir" ] && [ -w "$link_dir" ] && [ ! -e "$CLI_FALLBACK_LINK" ] && [ ! -L "$CLI_FALLBACK_LINK" ]; then
          ln -s "$CLI_PATH" "$CLI_FALLBACK_LINK" 2>/dev/null || true
        fi
      fi
      ;;
  esac
}

stop_service_if_active() {
  init_sys="$1"
  case "$init_sys" in
    systemd)
      if systemctl is-active --quiet "$DEFAULT_SERVICE_NAME" 2>/dev/null; then
        systemctl stop "$DEFAULT_SERVICE_NAME" || true
      fi
      ;;
    openrc)
      if rc-service "$DEFAULT_SERVICE_NAME" status >/dev/null 2>&1; then
        rc-service "$DEFAULT_SERVICE_NAME" stop || true
      fi
      ;;
    procd)
      if [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ]; then
        "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" stop >/dev/null 2>&1 || true
      fi
      ;;
    sysvinit)
      if [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ]; then
        "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" stop >/dev/null 2>&1 || true
      fi
      ;;
  esac
}

install_service_unit() {
  init_sys="$1"
  port_num="$(extract_port_from_listen "$LISTEN_ADDR")"

  case "$init_sys" in
    systemd)
      mkdir -p "$SYSTEMD_DIR"
      unit_path="${SYSTEMD_DIR}/${DEFAULT_SERVICE_NAME}.service"
      cap_line=""
      if [ "$SERVICE_USER" != "root" ] && [ "$port_num" -lt 1024 ]; then
        cap_line="AmbientCapabilities=CAP_NET_BIND_SERVICE"
      fi
      cat > "$unit_path" <<EOF
[Unit]
Description=LDQ Remote P2P Signaling & Transparent Relay Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
ExecStart=${ENTRY_PATH}
Restart=always
RestartSec=3
LimitNOFILE=65535
NoNewPrivileges=true
${cap_line}
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF
      systemctl daemon-reload
      systemctl enable "$DEFAULT_SERVICE_NAME"
      systemctl restart "$DEFAULT_SERVICE_NAME"
      ;;

    openrc)
      mkdir -p "$INIT_D_DIR"
      init_path="${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      cat > "$init_path" <<EOF
#!/sbin/openrc-run

name="LDQ Remote Relay"
description="LDQ Remote P2P Signaling & Transparent Relay Server"
command="${ENTRY_PATH}"
command_user="${SERVICE_USER}"
command_background=true
pidfile="/run/${DEFAULT_SERVICE_NAME}.pid"
output_log="${LOG_FILE}"
error_log="${LOG_FILE}"

depend() {
  need net
  after firewall
}
EOF
      chmod 755 "$init_path"
      rc-update add "$DEFAULT_SERVICE_NAME" default >/dev/null 2>&1 || true
      rc-service "$DEFAULT_SERVICE_NAME" restart
      ;;

    procd)
      mkdir -p "$INIT_D_DIR"
      init_path="${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      cat > "$init_path" <<EOF
#!/bin/sh /etc/rc.common

START=95
STOP=10
USE_PROCD=1

start_service() {
  procd_open_instance
  procd_set_param command ${ENTRY_PATH}
  procd_set_param respawn \${respawn_threshold:-3600} \${respawn_timeout:-5} \${respawn_retry:-0}
  procd_set_param stdout 1
  procd_set_param stderr 1
  procd_close_instance
}
EOF
      chmod 755 "$init_path"
      "$init_path" enable
      "$init_path" restart
      ;;

    sysvinit)
      mkdir -p "$INIT_D_DIR"
      init_path="${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      cat > "$init_path" <<EOF
#!/bin/sh
### BEGIN INIT INFO
# Provides:          ${DEFAULT_SERVICE_NAME}
# Required-Start:    \$network \$remote_fs
# Required-Stop:     \$network \$remote_fs
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: LDQ Remote Relay Server
### END INIT INFO

NAME="${DEFAULT_SERVICE_NAME}"
DAEMON="${ENTRY_PATH}"
PIDFILE="/var/run/${DEFAULT_SERVICE_NAME}.pid"
LOGFILE="${LOG_FILE}"

start_svc() {
  if [ -f "\$PIDFILE" ] && kill -0 "\$(cat "\$PIDFILE")" 2>/dev/null; then
    echo "\$NAME already running"
    return 0
  fi
  if command -v start-stop-daemon >/dev/null 2>&1; then
    start-stop-daemon --start --background --make-pidfile --pidfile "\$PIDFILE" --exec "\$DAEMON" --startas /bin/sh -- -c "exec \$DAEMON >>\"\$LOGFILE\" 2>&1"
  else
    nohup "\$DAEMON" >>"\$LOGFILE" 2>&1 </dev/null &
    echo "\$!" > "\$PIDFILE"
  fi
}

stop_svc() {
  if [ -f "\$PIDFILE" ]; then
    pid="\$(cat "\$PIDFILE")"
    kill "\$pid" 2>/dev/null || true
    rm -f "\$PIDFILE"
  fi
}

case "\${1:-}" in
  start) start_svc ;;
  stop) stop_svc ;;
  restart) stop_svc; sleep 1; start_svc ;;
  status)
    if [ -f "\$PIDFILE" ] && kill -0 "\$(cat "\$PIDFILE")" 2>/dev/null; then
      echo "\$NAME is running (PID \$(cat "\$PIDFILE"))"
    else
      echo "\$NAME is stopped"
      exit 1
    fi
    ;;
  *) echo "Usage: \$0 {start|stop|restart|status}"; exit 2 ;;
esac
EOF
      chmod 755 "$init_path"
      if command -v update-rc.d >/dev/null 2>&1; then
        update-rc.d "$DEFAULT_SERVICE_NAME" defaults >/dev/null 2>&1 || true
      elif command -v chkconfig >/dev/null 2>&1; then
        chkconfig --add "$DEFAULT_SERVICE_NAME" >/dev/null 2>&1 || true
        chkconfig "$DEFAULT_SERVICE_NAME" on >/dev/null 2>&1 || true
      fi
      "$init_path" restart
      ;;

    *)
      die "未能识别支持的系统服务管理器（systemd / OpenRC / SysVinit / procd），请直接手动运行: ${ENTRY_PATH}"
      ;;
  esac
}

configure_firewall() {
  [ "$SKIP_FIREWALL" = "0" ] || return 0
  port_num="$(extract_port_from_listen "$LISTEN_ADDR")"
  probe_port_num="$(resolve_probe_port "$port_num" "$PROBE_LISTEN")"
  fw_ports="$port_num"
  if [ -n "$probe_port_num" ] && [ "$probe_port_num" != "$port_num" ]; then
    fw_ports="${fw_ports} ${probe_port_num}"
  fi

  if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -qi "Status: active"; then
    for fw_p in $fw_ports; do
      log_info "检测到 UFW 已开启，正在放行 ${fw_p}/udp ..."
      ufw allow "${fw_p}/udp" >/dev/null 2>&1 || log_warn "UFW 添加规则失败，请手动执行: ufw allow ${fw_p}/udp"
    done
  elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    fw_changed="0"
    for fw_p in $fw_ports; do
      log_info "检测到 firewalld 运行中，正在放行 ${fw_p}/udp ..."
      if firewall-cmd --permanent --add-port="${fw_p}/udp" >/dev/null 2>&1; then
        fw_changed="1"
      else
        log_warn "firewalld 添加规则失败，请手动放行 ${fw_p}/udp"
      fi
    done
    if [ "$fw_changed" = "1" ]; then
      firewall-cmd --reload >/dev/null 2>&1 || log_warn "firewall-cmd --reload 执行失败"
    fi
  fi
}

configure_sysctl() {
  [ "$SKIP_SYSCTL" = "0" ] || return 0
  sysctl_dir="$(dirname "$SYSCTL_CONF_FILE")"
  if [ -n "$SYSCTL_CONF_FILE" ] && [ -d "$sysctl_dir" ] && command -v sysctl >/dev/null 2>&1; then
    cat > "$SYSCTL_CONF_FILE" 2>/dev/null <<'EOF' || return 0
net.core.rmem_max=7500000
net.core.wmem_max=7500000
EOF
    sysctl -p "$SYSCTL_CONF_FILE" >/dev/null 2>&1 || true
  fi
}

fetch_release_binary() {
  arch="$1"
  mirror="$(normalize_mirror "$MIRROR_PREFIX")"
  tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/ldq-relay-deploy.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  if [ -n "$LOCAL_BINARY" ]; then
    [ -f "$LOCAL_BINARY" ] || die "指定的本地二进制文件不存在: $LOCAL_BINARY"
    cp "$LOCAL_BINARY" "${tmp_dir}/relay.bin"
    chmod 755 "${tmp_dir}/relay.bin"
    printf '%s\n' "${tmp_dir}/relay.bin"
    # 清除 EXIT trap 以免误删（由调用方负责清理 tmp_dir）
    trap - EXIT
    return 0
  fi

  dl_url=""
  expected_sha=""
  resolved_ver=""

  if [ -n "$TARGET_TAG" ]; then
    art_tag="$TARGET_TAG"
    case "$art_tag" in
      relay-v*) art_tag="v${art_tag#relay-v}" ;;
      windows-v*) art_tag="v${art_tag#windows-v}" ;;
      android-v*) art_tag="v${art_tag#android-v}" ;;
      v*) ;;
      *) art_tag="v${art_tag}" ;;
    esac
    tag_name="$TARGET_TAG"
    case "$tag_name" in
      relay-v*|v*) ;;
      *) tag_name="v${tag_name}" ;;
    esac
    bin_name="ldq-remote-relay-${art_tag}-linux-${arch}"
    dl_url="https://github.com/${REPO_SLUG}/releases/download/${tag_name}/${bin_name}"
    sums_url="https://github.com/${REPO_SLUG}/releases/download/${tag_name}/SHA256SUMS.txt"

    log_info "正在拉取指定版本校验文件: ${tag_name} ..."
    if http_download "$(wrap_mirror_url "$sums_url" "$mirror")" "${tmp_dir}/SHA256SUMS.txt" >/dev/null 2>&1; then
      expected_sha="$(awk -v name="$bin_name" '{f=$NF; sub(/^\*/, "", f); if (f == name) {print tolower($1); exit}}' "${tmp_dir}/SHA256SUMS.txt")"
    fi
    resolved_ver="$art_tag"
  else
    m_url="$(wrap_mirror_url "$MANIFEST_URL" "$mirror")"
    log_info "正在拉取中继发布清单: ${m_url}"
    http_download "$m_url" "${tmp_dir}/update-manifest.json" >&2 || \
      die "下载更新清单失败。如国内网络受限，可加参数 --mirror https://ghfast.top/ 重试"
    parsed="$(parse_relay_from_manifest "${tmp_dir}/update-manifest.json" "$arch" || true)"
    [ -n "$parsed" ] || die "更新清单中未找到 linux-${arch} 的发布信息，请检查是否已发布过 Linux 中继产物，或使用 --tag / --binary 指定安装"
    resolved_ver="$(printf '%s' "$parsed" | cut -d'|' -f1)"
    dl_url="$(printf '%s' "$parsed" | cut -d'|' -f2)"
    expected_sha="$(printf '%s' "$parsed" | cut -d'|' -f3)"
  fi

  final_dl_url="$(wrap_mirror_url "$dl_url" "$mirror")"
  log_info "正在下载中继二进制 (${resolved_ver:-latest}, linux/${arch}): ${final_dl_url}"
  http_download "$final_dl_url" "${tmp_dir}/relay.bin" >&2 || die "下载中继二进制失败: ${final_dl_url}"
  verify_sha256 "${tmp_dir}/relay.bin" "$expected_sha"
  chmod 755 "${tmp_dir}/relay.bin"
  trap - EXIT
  printf '%s\n' "${tmp_dir}/relay.bin"
}

run_status() {
  init_sys="$(detect_init_system)"
  printf '=== LDQ Remote Relay 运行状态 ===\n'
  printf '系统环境 : %s (%s, init=%s)\n' "$(detect_distro)" "$(detect_arch)" "$init_sys"
  if [ -x "$BIN_PATH" ]; then
    ver="$("$BIN_PATH" version 2>/dev/null || echo '未知')"
    printf '安装路径 : %s (%s)\n' "$BIN_PATH" "$ver"
  else
    printf '安装路径 : 未安装\n'
  fi
  if [ -r "$ENV_FILE" ]; then
    load_existing_env
    printf '配置文件 : %s\n' "$ENV_FILE"
    status_port="$(extract_port_from_listen "${LISTEN_ADDR:-:34880}")"
    status_probe_port="$(resolve_probe_port "$status_port" "${PROBE_LISTEN:-}")"
    printf '监听地址 : %s\n' "${LISTEN_ADDR:-:34880}"
    if [ -n "$status_probe_port" ]; then
      printf '辅助探测 : :%s (UDP，强力打洞双端口 NAT 检测)\n' "$status_probe_port"
    else
      printf '辅助探测 : 已禁用 (-probe-listen off)\n'
    fi
    if [ "${P2P_ONLY:-0}" = "1" ]; then
      printf '运行模式 : 仅 P2P 打洞信令模式 (-p2p-only，无中继)\n'
    else
      printf '运行模式 : 完整中继 + P2P 打洞模式\n'
    fi
    printf '限速上限 : %s Mbps\n' "${MAX_RELAY_MBPS:-200}"
    printf '容量参数 : maxRooms=%s | replayCache=%s | perScope=%s | udpBufKB=%s\n' \
      "${MAX_ROOMS:-1024}" "${MAX_REPLAY_CACHE:-65536}" "${MAX_REPLAY_PER_SCOPE:-2048}" "${UDP_BUFFER_KB:-7168}"
    printf '服务端密钥: %s\n' "${TOKEN:-<未配置>}"
  elif [ -e "$ENV_FILE" ]; then
    printf '配置文件 : %s (无读取权限，请使用 sudo ldq-relay status 查看密钥与完整配置)\n' "$ENV_FILE"
  else
    printf '配置文件 : 未创建\n'
  fi
  case "$init_sys" in
    systemd) systemctl status "$DEFAULT_SERVICE_NAME" --no-pager || true ;;
    openrc) rc-service "$DEFAULT_SERVICE_NAME" status || true ;;
    procd|sysvinit)
      [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ] && "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" status || true
      ;;
  esac
}

run_uninstall() {
  require_root
  init_sys="$(detect_init_system)"
  log_info "正在停止并卸载 ${DEFAULT_SERVICE_NAME} (${init_sys}) ..."
  stop_service_if_active "$init_sys"

  case "$init_sys" in
    systemd)
      systemctl disable "$DEFAULT_SERVICE_NAME" >/dev/null 2>&1 || true
      rm -f "${SYSTEMD_DIR}/${DEFAULT_SERVICE_NAME}.service"
      systemctl daemon-reload >/dev/null 2>&1 || true
      ;;
    openrc)
      rc-update del "$DEFAULT_SERVICE_NAME" default >/dev/null 2>&1 || true
      rm -f "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      ;;
    procd|sysvinit)
      if [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ]; then
        if [ "$init_sys" = "procd" ]; then
          "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" disable >/dev/null 2>&1 || true
        elif command -v update-rc.d >/dev/null 2>&1; then
          update-rc.d -f "$DEFAULT_SERVICE_NAME" remove >/dev/null 2>&1 || true
        elif command -v chkconfig >/dev/null 2>&1; then
          chkconfig "$DEFAULT_SERVICE_NAME" off >/dev/null 2>&1 || true
          chkconfig --del "$DEFAULT_SERVICE_NAME" >/dev/null 2>&1 || true
        fi
        rm -f "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      fi
      ;;
  esac

  if [ -n "$CLI_FALLBACK_LINK" ] && [ -L "$CLI_FALLBACK_LINK" ]; then
    rm -f "$CLI_FALLBACK_LINK"
  fi
  rm -f "$BIN_PATH" "$ENTRY_PATH" "$CLI_PATH" "$SYSCTL_CONF_FILE"
  rm -rf "$SHARE_DIR"
  if [ "$PURGE" = "1" ]; then
    rm -rf "$CONFIG_DIR" "$LOG_DIR"
    log_info "已清除所有配置文件与日志"
  else
    log_info "已卸载服务程序（配置文件保留在 ${ENV_FILE}，如需彻底清除请加 --purge）"
  fi
}

run_install() {
  require_root
  arch="$(detect_arch)"
  init_sys="$(detect_init_system)"
  distro="$(detect_distro)"

  load_existing_env
  if [ -z "$LISTEN_ADDR" ]; then
    LISTEN_ADDR=":${PORT}"
  elif [ "$PORT_SET" = "1" ] && [ "$LISTEN_SET" = "0" ]; then
    LISTEN_ADDR=":${PORT}"
  fi
  port_num="$(extract_port_from_listen "$LISTEN_ADDR")"
  validate_port "$port_num"
  probe_port_num="$(resolve_probe_port "$port_num" "$PROBE_LISTEN")"
  validate_positive_int "--max-rooms" "$MAX_ROOMS"
  validate_positive_int "--max-replay-cache" "$MAX_REPLAY_CACHE"
  validate_positive_int "--max-replay-per-scope" "$MAX_REPLAY_PER_SCOPE"
  validate_udp_buffer_kb "$UDP_BUFFER_KB"

  if [ "$TOKEN_SET" = "0" ] && [ -z "$TOKEN" ]; then
    if [ "$NON_INTERACTIVE" = "0" ] && [ -t 0 ]; then
      printf '[ldq-relay] 请输入服务端信令密钥 (-token，直接回车自动生成强随机密钥): '
      IFS= read -r user_tok || true
      TOKEN="$(printf '%s' "$user_tok" | tr -d '\r\n')"
    fi
    if [ -z "$TOKEN" ]; then
      TOKEN="$(generate_random_token)"
      log_info "已生成持久化服务端密钥: ${TOKEN}"
    fi
  fi

  log_info "检测到系统: ${distro} | 架构: linux/${arch} | 服务管理器: ${init_sys}"

  downloaded_bin="$(fetch_release_binary "$arch")"
  [ -n "$downloaded_bin" ] && [ -f "$downloaded_bin" ] || die "下载中继二进制失败：未获取到有效文件"
  dl_tmp_dir="$(dirname "$downloaded_bin")"

  mkdir -p "$INSTALL_DIR"
  cp "$downloaded_bin" "${BIN_PATH}.new"
  chmod 755 "${BIN_PATH}.new"
  rm -rf "$dl_tmp_dir"

  # 基本可执行性与架构自检（在 INSTALL_DIR 中执行，避免 /tmp 挂载 noexec 导致误报）
  if ! check_out="$("${BIN_PATH}.new" version 2>&1)"; then
    rm -f "${BIN_PATH}.new"
    die "下载的二进制无法在当前系统运行，请确认架构匹配 (linux/${arch}): ${check_out:-exec failed}"
  fi

  ensure_service_user
  stop_service_if_active "$init_sys"
  mv -f "${BIN_PATH}.new" "$BIN_PATH"

  write_env_and_wrapper
  write_cli_wrapper
  configure_sysctl
  install_service_unit "$init_sys"
  configure_firewall

  installed_ver="$("$BIN_PATH" version 2>/dev/null || echo '未知')"
  printf '\n========================================================\n'
  printf 'LDQ Remote 中继服务部署成功！\n'
  printf '  程序版本 : %s\n' "$installed_ver"
  printf '  运行用户 : %s\n' "$SERVICE_USER"
  printf '  监听端口 : %s (UDP)\n' "$LISTEN_ADDR"
  if [ -n "${probe_port_num:-}" ]; then
    printf '  辅助探测 : :%s (UDP，强力打洞双端口 NAT 检测)\n' "$probe_port_num"
  else
    printf '  辅助探测 : 已禁用 (-probe-listen off)\n'
  fi
  if [ "${P2P_ONLY:-0}" = "1" ]; then
    printf '  服务模式 : 仅 P2P 模式 (-p2p-only，不提供中继服务)\n'
  else
    printf '  服务模式 : 完整中继 + P2P 打洞\n'
  fi
  printf '  服务端密钥: %s\n' "$TOKEN"
  printf '  容量配置 : maxRooms=%s | replayCache=%s | perScope=%s | udpBufKB=%s\n' \
    "$MAX_ROOMS" "$MAX_REPLAY_CACHE" "$MAX_REPLAY_PER_SCOPE" "$UDP_BUFFER_KB"
  printf '  配置文件 : %s\n' "$ENV_FILE"
  printf '  管理命令 : %s\n' "$CLI_PATH"
  if [ -n "${probe_port_num:-}" ] && [ "$probe_port_num" != "$port_num" ]; then
    printf '\n请务必在云服务器安全组 / 防火墙放行 UDP %s 与 %s 端口！\n' "$port_num" "$probe_port_num"
  else
    printf '\n请务必在云服务器安全组 / 防火墙放行 UDP %s 端口！\n' "$port_num"
  fi
  printf 'Windows/Android 客户端填写此服务器 IP:%s 与上述密钥即可。\n' "$port_num"
  printf '常用命令:\n'
  printf '  查看配置与状态 : sudo ldq-relay status\n'
  printf '  离线修改参数   : sudo ldq-relay config --p2p-only --max-rooms 4096\n'
  printf '  查看实时日志   : sudo ldq-relay logs\n'
  printf '  在线升级服务   : sudo ldq-relay upgrade\n'
  printf '  启停/卸载服务  : sudo ldq-relay restart | sudo ldq-relay uninstall\n'
  printf '========================================================\n'
}

main() {
  parse_args "$@"
  case "$ACTION" in
    status) run_status ;;
    uninstall) run_uninstall ;;
    install) run_install ;;
  esac
}

if [ "${LDQ_RELAY_SOURCE_ONLY:-0}" != "1" ]; then
  main "$@"
fi
