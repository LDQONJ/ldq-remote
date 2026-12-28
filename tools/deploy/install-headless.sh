#!/bin/sh
# LDQ Remote 无桌面 Linux 仅被控端（远程终端 / 文件传输 / 端口映射）跨发行版一键部署脚本
# 兼容 systemd (Debian/Ubuntu/Fedora/RHEL/CentOS/Rocky/Alma/Arch/openSUSE/Amazon Linux/树莓派)、
# OpenRC (Alpine/Gentoo/Devuan)、OpenWrt procd、SysVinit 及无 Init 容器环境。
#
# 用法示例：
#   curl -fsSL https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/tools/deploy/install-headless.sh | sudo sh
#   sudo sh install-headless.sh --mirror https://ghfast.top/
#   sudo sh install-headless.sh --server 203.0.113.10:34880 --server-token "MyServerKey" --user ubuntu
#   sudo sh install-headless.sh --tarball ./ldq-remote-headless-v0.3.10-linux-amd64.tar.gz -y
#   sudo sh install-headless.sh --binary-dir ./bin -y
#   sudo sh install-headless.sh --status
#   sudo sh install-headless.sh --uninstall [--purge]

set -eu

REPO_SLUG="${LDQ_HEADLESS_REPO:-LDQONJ/ldq-remote}"
DEFAULT_MANIFEST_URL="https://github.com/${REPO_SLUG}/releases/download/latest-manifest/update-manifest.json"
DEFAULT_SCRIPT_URL="https://raw.githubusercontent.com/${REPO_SLUG}/main/tools/deploy/install-headless.sh"
DEFAULT_SERVICE_NAME="ldq-remote"

INSTALL_DIR="${LDQ_HEADLESS_INSTALL_DIR:-/opt/ldq-remote-headless}"
BIN_PATH="${INSTALL_DIR}/ldq-remote-service"
TERM_HOST_PATH="${INSTALL_DIR}/ldq-term-host"
ENTRY_PATH="${INSTALL_DIR}/ldq-remote-headless-entry"
CLI_INSTALL_DIR="${LDQ_HEADLESS_CLI_DIR:-/usr/local/bin}"
CLI_PATH="${CLI_INSTALL_DIR}/ldq"
CLI_LEGACY_LINK="${LDQ_HEADLESS_CLI_LEGACY_LINK:-${CLI_INSTALL_DIR}/ldq-agent}"
CLI_FALLBACK_LINK="${LDQ_HEADLESS_CLI_FALLBACK_LINK:-/usr/bin/ldq}"
SHARE_DIR="${LDQ_HEADLESS_SHARE_DIR:-/usr/local/share/ldq-remote-headless}"
MANAGE_SCRIPT_PATH="${SHARE_DIR}/install-headless.sh"
STATE_DIR="${LDQ_HEADLESS_STATE_DIR:-/var/lib/ldq-remote}"
ENV_FILE="${STATE_DIR}/install.env"
LOG_DIR="${LDQ_HEADLESS_LOG_DIR:-/var/log/ldq-remote}"
LOG_FILE="${LOG_DIR}/service.log"
PID_DIR="${LDQ_HEADLESS_PID_DIR:-/run}"
SYSTEMD_RUNTIME_DIR="${LDQ_HEADLESS_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}"
SYSTEMD_DIR="${LDQ_HEADLESS_SYSTEMD_DIR:-/etc/systemd/system}"
INIT_D_DIR="${LDQ_HEADLESS_INIT_D_DIR:-/etc/init.d}"
INVOKED_SCRIPT_PATH="${0:-}"

ACTION="install"
SERVER_ADDR=""
SERVER_TOKEN=""
ROOM=""
TOKEN=""
LOGIN_USER=""
MEM_LIMIT="128MiB"
FREE_NODES_URL=""
MIRROR_PREFIX=""
MANIFEST_URL="$DEFAULT_MANIFEST_URL"
TARGET_TAG=""
LOCAL_TARBALL=""
LOCAL_BINARY_DIR=""
NON_INTERACTIVE="0"
NO_PAIR="0"
NO_UPNP="0"
NO_OVERLAY="0"
REFRESH_FREE="0"
PURGE="0"

SERVER_SET="0"
SERVER_TOKEN_SET="0"
ROOM_SET="0"
TOKEN_SET="0"
LOGIN_USER_SET="0"
MEM_LIMIT_SET="0"
MIRROR_SET="0"
NO_UPNP_SET="0"
NO_OVERLAY_SET="0"

log_info() {
  printf '[ldq] %s\n' "$*" >&2
}

log_warn() {
  printf '[ldq] [WARN] %s\n' "$*" >&2
}

die() {
  printf '[ldq] [ERROR] %s\n' "$*" >&2
  exit 1
}

print_usage() {
  cat <<'EOF'
LDQ Remote 无桌面 Linux 仅被控端自动部署脚本 (支持 systemd / OpenRC / OpenWrt procd / SysVinit)

功能:
  在无桌面环境的 Linux 服务器 / 树莓派 / NAS / 容器中部署纯静态 Go 服务，
  支持远程终端（常驻保活）、双向文件传输与正/反向 TCP 端口映射，并自动配置开机自启。

用法:
  sh install-headless.sh [选项]

操作模式:
  (default)                   首次安装或平滑升级（保留已有证书、白名单、密钥与配置，终端会话不中断）
  --status                    查看当前安装版本、开机自启状态、房间指纹与运行信息
  --uninstall                 停止并移除开机自启与程序文件（默认保留 /var/lib/ldq-remote 配置与白名单）
  --purge                     配合 --uninstall 使用，同时删除状态目录、配置与日志

配置参数:
  --server <ADDR>             自定义信令/中继节点地址（逗号分隔；留空自动拉取云端免费 P2P 节点）
  --server-token <SECRET>     自定义信令服务器 HMAC 密钥
  --room <ROOM>               可选自定义主机房间标识（留空自动生成并持久化）
  --token <SECRET>            可选自定义房间端到端认证密钥（留空自动生成强随机密钥）
  --user <USERNAME>           指定非提权远程终端的默认登录用户（如 ubuntu；默认自动识别或 root）
  --mem-limit <LIMIT>         设置 Go 运行时内存软上限 GOMEMLIMIT（默认 128MiB，传 off 禁用）
  --no-upnp                   禁用路由器 UPnP 端口映射
  --no-overlay                禁用虚拟组网（EasyTier/WireGuard/Tailscale）自动发现
  --refresh-free-nodes        强制重新拉取云端免费 P2P 节点列表
  --free-nodes-url <URL>      自定义免费 P2P 节点清单 URL

下载与离线选项:
  --mirror <URL>              GitHub 加速镜像前缀（如 https://ghfast.top/）
  --no-mirror                 清除已保存的 GitHub 加速镜像前缀
  --tag <TAG>                 指定发布标签（如 v0.3.10 或 linux-v0.3.10）
  --manifest-url <URL>        自定义 update-manifest.json 地址
  --tarball <FILE>            使用本地离线安装包 (.tar.gz) 安装，不联网下载
  --binary-dir <DIR>          使用本地目录中的 ldq-remote-service / ldq-term-host 离线安装
  --no-pair                   安装完成后不自动提示进入配对流程
  -y, --yes                   非交互模式（自动确认，适合自动化部署）
  -h, --help                  显示帮助信息

安装完成后可使用全局命令 `ldq` 管理服务（同时保留 `ldq-agent` 兼容软链）:
  sudo ldq pair               生成终端二维码与配对码，供手机扫码或电脑添加
  sudo ldq status             查看在线状态、房间、指纹与活跃终端
  sudo ldq devices            统一管理已配对设备与双向权限
  sudo ldq logs               实时查看后台服务日志
  sudo ldq upgrade            在线平滑升级（保持正在运行的远程终端不断连）
EOF
}

shell_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

normalize_mirror() {
  m="$1"
  if [ -z "$m" ]; then
    printf ''
    return 0
  fi
  case "$m" in
    http://*|https://*) ;;
    *) m="https://${m}" ;;
  esac
  case "$m" in
    */) printf '%s' "$m" ;;
    *) printf '%s/' "$m" ;;
  esac
}

wrap_mirror_url() {
  url="$1"
  mirror="$(normalize_mirror "$2")"
  if [ -z "$mirror" ]; then
    printf '%s' "$url"
    return 0
  fi
  case "$url" in
    https://github.com/*|https://raw.githubusercontent.com/*)
      printf '%s%s' "$mirror" "$url"
      ;;
    *)
      printf '%s' "$url"
      ;;
  esac
}

require_root() {
  if [ "$(id -u)" -ne 0 ]; then
    die "请使用 root 权限运行本脚本，例如: sudo sh install-headless.sh"
  fi
}

detect_arch() {
  raw="$(uname -m 2>/dev/null || echo unknown)"
  case "$raw" in
    x86_64|amd64) printf 'amd64\n' ;;
    aarch64|arm64) printf 'arm64\n' ;;
    armv7l|armv7|armhf) printf 'armv7\n' ;;
    *) die "暂不支持的 CPU 架构: ${raw}（当前支持 x86_64/amd64、aarch64/arm64、armv7）" ;;
  esac
}

detect_distro() {
  if [ -r /etc/os-release ]; then
    name="$(awk -F= '/^ID=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)"
    ver="$(awk -F= '/^VERSION_ID=/{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)"
    printf '%s %s\n' "${name:-linux}" "${ver:-}"
    return 0
  fi
  uname -s 2>/dev/null || printf 'linux\n'
}

detect_init_system() {
  if [ -d "$SYSTEMD_RUNTIME_DIR" ] && command -v systemctl >/dev/null 2>&1; then
    printf 'systemd\n'
    return 0
  fi
  if command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1; then
    printf 'openrc\n'
    return 0
  fi
  if [ -f /etc/rc.common ] && { [ -x /sbin/procd ] || [ -x /usr/sbin/procd ]; }; then
    printf 'procd\n'
    return 0
  fi
  if [ -d "$INIT_D_DIR" ] && { command -v update-rc.d >/dev/null 2>&1 || command -v chkconfig >/dev/null 2>&1 || command -v service >/dev/null 2>&1; }; then
    printf 'sysvinit\n'
    return 0
  fi
  printf 'none\n'
}

http_download() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fSL --connect-timeout 15 --max-time 300 --retry 2 -o "$out" "$url"
    return $?
  fi
  if command -v wget >/dev/null 2>&1; then
    wget -q --timeout=30 -O "$out" "$url"
    return $?
  fi
  die "系统中未找到 curl 或 wget，无法下载安装包（可使用 --tarball 或 --binary-dir 离线安装）"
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

# 从 update-manifest.json 解析出 <version>|<url>|<sha256>
# 优先读取 linuxHeadless.<arch>.archive，若旧清单暂未发布该段则回退读取 linux.<arch>.portable
parse_headless_from_manifest() {
  manifest_file="$1"
  arch="$2"

  if command -v python3 >/dev/null 2>&1; then
    python3 - "$manifest_file" "$arch" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
arch = sys.argv[2]
hl = (data.get("linuxHeadless") or {}).get(arch) or {}
archive = hl.get("archive") or {}
if archive.get("url"):
    print(f"{str(hl.get('version') or '').strip()}|{str(archive.get('url') or '').strip()}|{str(archive.get('sha256') or '').strip().lower()}")
    sys.exit(0)
lx = (data.get("linux") or {}).get(arch) or {}
portable = lx.get("portable") or {}
if portable.get("url"):
    print(f"{str(lx.get('version') or '').strip()}|{str(portable.get('url') or '').strip()}|{str(portable.get('sha256') or '').strip().lower()}")
    sys.exit(0)
sys.exit(1)
PYEOF
    return $?
  fi

  if command -v node >/dev/null 2>&1; then
    node -e '
      const fs = require("fs");
      const m = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
      const arch = process.argv[2];
      const hl = (m.linuxHeadless || {})[arch];
      if (hl && hl.archive && hl.archive.url) {
        process.stdout.write(`${hl.version || ""}|${hl.archive.url}|${String(hl.archive.sha256 || "").toLowerCase()}\n`);
        process.exit(0);
      }
      const lx = (m.linux || {})[arch];
      if (lx && lx.portable && lx.portable.url) {
        process.stdout.write(`${lx.version || ""}|${lx.portable.url}|${String(lx.portable.sha256 || "").toLowerCase()}\n`);
        process.exit(0);
      }
      process.exit(1);
    ' "$manifest_file" "$arch"
    return $?
  fi

  if command -v jq >/dev/null 2>&1; then
    url="$(jq -r ".linuxHeadless.${arch}.archive.url // \"\"" "$manifest_file")"
    if [ -n "$url" ]; then
      ver="$(jq -r ".linuxHeadless.${arch}.version // \"\"" "$manifest_file")"
      sha="$(jq -r ".linuxHeadless.${arch}.archive.sha256 // \"\"" "$manifest_file" | tr 'A-F' 'a-f')"
      printf '%s|%s|%s\n' "$ver" "$url" "$sha"
      return 0
    fi
    url="$(jq -r ".linux.${arch}.portable.url // \"\"" "$manifest_file")"
    if [ -n "$url" ]; then
      ver="$(jq -r ".linux.${arch}.version // \"\"" "$manifest_file")"
      sha="$(jq -r ".linux.${arch}.portable.sha256 // \"\"" "$manifest_file" | tr 'A-F' 'a-f')"
      printf '%s|%s|%s\n' "$ver" "$url" "$sha"
      return 0
    fi
    return 1
  fi

  # 纯 POSIX awk 兜底解析（兼容无 python/node/jq 的 Alpine / OpenWrt）
  parse_section_awk() {
    sec_name="$1"
    sub_name="$2"
    awk -v sec="\"$sec_name\"" -v arch_key="\"$arch\"" -v sub_key="\"$sub_name\"" '
      index($0, sec) > 0 && $0 ~ /:[[:space:]]*\{/ { in_sec=1; depth=1; next }
      in_sec {
        line=$0
        if (in_arch == 0 && depth == 1 && index(line, arch_key) > 0 && line ~ /:[[:space:]]*\{/) {
          in_arch=1; arch_depth=depth
        }
        if (in_arch == 1 && in_sub == 0 && match(line, /"version"[[:space:]]*:[[:space:]]*"[^"]*"/)) {
          v = substr(line, RSTART, RLENGTH)
          sub(/.*"version"[[:space:]]*:[[:space:]]*"/, "", v)
          sub(/"$/, "", v)
          ver = v
        }
        if (in_arch == 1 && in_sub == 0 && index(line, sub_key) > 0 && line ~ /:[[:space:]]*\{/) {
          in_sub=1; sub_depth=depth
        }
        if (in_sub == 1) {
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
        depth += n_open - n_close
        if (in_sub == 1 && depth <= sub_depth) in_sub=0
        if (in_arch == 1 && depth <= arch_depth) in_arch=0
        if (depth <= 0) in_sec=0
      }
      END {
        if (url == "") exit 1
        printf "%s|%s|%s\n", ver, url, sha
      }
    ' "$manifest_file"
  }

  if parse_section_awk "linuxHeadless" "archive"; then
    return 0
  fi
  parse_section_awk "linux" "portable"
}

load_existing_env() {
  [ -r "$ENV_FILE" ] || return 0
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
      MIRROR)
        if [ "$MIRROR_SET" = "0" ]; then MIRROR_PREFIX="$v"; fi
        ;;
      MEM_LIMIT)
        if [ "$MEM_LIMIT_SET" = "0" ] && [ -n "$v" ]; then MEM_LIMIT="$v"; fi
        ;;
      LOGIN_USER)
        if [ "$LOGIN_USER_SET" = "0" ] && [ -n "$v" ]; then LOGIN_USER="$v"; fi
        ;;
    esac
  done < "$ENV_FILE"
}

save_install_env() {
  mkdir -p "$STATE_DIR"
  chmod 700 "$STATE_DIR" 2>/dev/null || true
  {
    printf '# LDQ Remote 无桌面仅被控端安装环境配置（由 install-headless.sh 维护）\n'
    printf 'MIRROR=%s\n' "$(shell_quote "$MIRROR_PREFIX")"
    printf 'MEM_LIMIT=%s\n' "$(shell_quote "$MEM_LIMIT")"
    printf 'LOGIN_USER=%s\n' "$(shell_quote "$LOGIN_USER")"
  } > "${ENV_FILE}.new"
  chmod 600 "${ENV_FILE}.new"
  mv -f "${ENV_FILE}.new" "$ENV_FILE"
}

extract_binaries_from_tarball() {
  tar_file="$1"
  out_dir="$2"
  mkdir -p "$out_dir/extract"
  tar -xzf "$tar_file" -C "$out_dir/extract"

  found_svc="$(find "$out_dir/extract" -type f -name 'ldq-remote-service' | head -n 1 || true)"
  if [ -z "$found_svc" ] || [ ! -f "$found_svc" ]; then
    die "安装包中未找到 ldq-remote-service 二进制: ${tar_file}"
  fi
  cp -f "$found_svc" "$out_dir/ldq-remote-service"
  chmod 755 "$out_dir/ldq-remote-service"

  found_term="$(find "$out_dir/extract" -type f -name 'ldq-term-host' | head -n 1 || true)"
  if [ -n "$found_term" ] && [ -f "$found_term" ]; then
    cp -f "$found_term" "$out_dir/ldq-term-host"
    chmod 755 "$out_dir/ldq-term-host"
  fi
  rm -rf "$out_dir/extract"
}

fetch_release_binaries() {
  arch="$1"
  work_dir="$(mktemp -d "${TMPDIR:-/tmp}/ldq-headless-dl.XXXXXX")"

  if [ -n "$LOCAL_BINARY_DIR" ]; then
    [ -f "${LOCAL_BINARY_DIR}/ldq-remote-service" ] || die "离线目录中缺少 ldq-remote-service: ${LOCAL_BINARY_DIR}"
    cp -f "${LOCAL_BINARY_DIR}/ldq-remote-service" "${work_dir}/ldq-remote-service"
    chmod 755 "${work_dir}/ldq-remote-service"
    if [ -f "${LOCAL_BINARY_DIR}/ldq-term-host" ]; then
      cp -f "${LOCAL_BINARY_DIR}/ldq-term-host" "${work_dir}/ldq-term-host"
      chmod 755 "${work_dir}/ldq-term-host"
    fi
    printf '%s\n' "$work_dir"
    return 0
  fi

  if [ -n "$LOCAL_TARBALL" ]; then
    [ -f "$LOCAL_TARBALL" ] || die "离线安装包不存在: ${LOCAL_TARBALL}"
    extract_binaries_from_tarball "$LOCAL_TARBALL" "$work_dir"
    printf '%s\n' "$work_dir"
    return 0
  fi

  dl_url=""
  expected_sha=""
  if [ -n "$TARGET_TAG" ]; then
    clean_tag="$TARGET_TAG"
    ver_tag="${clean_tag#linux-}"
    case "$ver_tag" in
      v*) ;;
      *) ver_tag="v${ver_tag}" ;;
    esac
    dl_url="https://github.com/${REPO_SLUG}/releases/download/${clean_tag}/ldq-remote-headless-${ver_tag}-linux-${arch}.tar.gz"
  else
    manifest_tmp="${work_dir}/manifest.json"
    manifest_dl="$(wrap_mirror_url "$MANIFEST_URL" "$MIRROR_PREFIX")"
    log_info "正在拉取最新版本清单: ${manifest_dl}"
    http_download "$manifest_dl" "$manifest_tmp" || die "拉取版本清单失败: ${manifest_dl}（国内网络可尝试加 --mirror https://ghfast.top/）"
    parsed="$(parse_headless_from_manifest "$manifest_tmp" "$arch" || true)"
    [ -n "$parsed" ] || die "版本清单中未找到 linux/${arch} 的无桌面安装包（可尝试通过 --tarball 或 --binary-dir 离线部署）"
    parsed_ver="$(printf '%s' "$parsed" | cut -d'|' -f1)"
    dl_url="$(printf '%s' "$parsed" | cut -d'|' -f2)"
    expected_sha="$(printf '%s' "$parsed" | cut -d'|' -f3)"
    [ -n "$parsed_ver" ] && log_info "检测到最新版本: v${parsed_ver} (linux/${arch})"
  fi

  wrapped_url="$(wrap_mirror_url "$dl_url" "$MIRROR_PREFIX")"
  tar_tmp="${work_dir}/bundle.tar.gz"
  log_info "正在下载无桌面安装包: ${wrapped_url}"
  http_download "$wrapped_url" "$tar_tmp" || die "下载安装包失败: ${wrapped_url}"

  if [ -n "$expected_sha" ]; then
    actual_sha="$(calc_sha256 "$tar_tmp" || true)"
    if [ -n "$actual_sha" ] && [ "$actual_sha" != "$expected_sha" ]; then
      rm -rf "$work_dir"
      die "安装包 SHA-256 校验失败: 期望 ${expected_sha}，实际 ${actual_sha}"
    fi
    [ -n "$actual_sha" ] && log_info "SHA-256 校验通过 (${actual_sha})"
  fi

  extract_binaries_from_tarball "$tar_tmp" "$work_dir"
  rm -f "$tar_tmp"
  printf '%s\n' "$work_dir"
}

write_entry_wrapper() {
  mkdir -p "$INSTALL_DIR" "$LOG_DIR"
  {
    printf '#!/bin/sh\n'
    printf 'set -eu\n'
    printf 'STATE_DIR=%s\n' "$(shell_quote "$STATE_DIR")"
    printf 'BIN_PATH=%s\n' "$(shell_quote "$BIN_PATH")"
    printf 'ENV_FILE=%s\n' "$(shell_quote "$ENV_FILE")"
    printf 'if [ -r "$ENV_FILE" ]; then\n'
    printf '  . "$ENV_FILE"\n'
    printf 'fi\n'
    printf 'case "${MEM_LIMIT:-}" in\n'
    printf '  ""|off|OFF|none|NONE) ;;\n'
    printf '  *) export GOMEMLIMIT="$MEM_LIMIT" ;;\n'
    printf 'esac\n'
    printf 'exec "$BIN_PATH" service run -state-dir="$STATE_DIR"\n'
  } > "${ENTRY_PATH}.new"
  chmod 755 "${ENTRY_PATH}.new"
  mv -f "${ENTRY_PATH}.new" "$ENTRY_PATH"
}

install_cli_and_manage_script() {
  mkdir -p "$SHARE_DIR" "$CLI_INSTALL_DIR"

  copied_self="0"
  if [ -n "$INVOKED_SCRIPT_PATH" ] && [ -r "$INVOKED_SCRIPT_PATH" ] && \
     grep -q 'LDQ_HEADLESS_SOURCE_ONLY:-0' "$INVOKED_SCRIPT_PATH" 2>/dev/null; then
    cp -f "$INVOKED_SCRIPT_PATH" "${MANAGE_SCRIPT_PATH}.new"
    chmod 755 "${MANAGE_SCRIPT_PATH}.new"
    mv -f "${MANAGE_SCRIPT_PATH}.new" "$MANAGE_SCRIPT_PATH"
    copied_self="1"
  fi
  if [ "$copied_self" = "0" ] && [ -z "$LOCAL_TARBALL" ] && [ -z "$LOCAL_BINARY_DIR" ]; then
    script_url="$(wrap_mirror_url "$DEFAULT_SCRIPT_URL" "$MIRROR_PREFIX")"
    if http_download "$script_url" "${MANAGE_SCRIPT_PATH}.new" >/dev/null 2>&1 && \
       grep -q 'LDQ_HEADLESS_SOURCE_ONLY:-0' "${MANAGE_SCRIPT_PATH}.new" 2>/dev/null; then
      chmod 755 "${MANAGE_SCRIPT_PATH}.new"
      mv -f "${MANAGE_SCRIPT_PATH}.new" "$MANAGE_SCRIPT_PATH"
      copied_self="1"
    else
      rm -f "${MANAGE_SCRIPT_PATH}.new"
    fi
  fi

  {
    printf '#!/bin/sh\n'
    printf 'set -eu\n\n'
    printf 'SERVICE_NAME=%s\n' "$(shell_quote "$DEFAULT_SERVICE_NAME")"
    printf 'INSTALL_DIR=%s\n' "$(shell_quote "$INSTALL_DIR")"
    printf 'BIN_PATH=%s\n' "$(shell_quote "$BIN_PATH")"
    printf 'CLI_INSTALL_DIR=%s\n' "$(shell_quote "$CLI_INSTALL_DIR")"
    printf 'CLI_FALLBACK_LINK=%s\n' "$(shell_quote "$CLI_FALLBACK_LINK")"
    printf 'SHARE_DIR=%s\n' "$(shell_quote "$SHARE_DIR")"
    printf 'MANAGE_SCRIPT=%s\n' "$(shell_quote "$MANAGE_SCRIPT_PATH")"
    printf 'STATE_DIR=%s\n' "$(shell_quote "$STATE_DIR")"
    printf 'ENV_FILE=%s\n' "$(shell_quote "$ENV_FILE")"
    printf 'LOG_DIR=%s\n' "$(shell_quote "$LOG_DIR")"
    printf 'LOG_FILE=%s\n' "$(shell_quote "$LOG_FILE")"
    printf 'DEFAULT_SCRIPT_URL=%s\n' "$(shell_quote "$DEFAULT_SCRIPT_URL")"
  } > "${CLI_PATH}.new"

  cat >> "${CLI_PATH}.new" <<'CLI_EOF'

show_help() {
  cat <<'HELP_EOF'
LDQ Remote 无桌面端管理工具 (ldq)

用法:
  ldq <命令> [参数...]

常用命令:
  pair [--no-qr] [--invert-qr]   生成终端二维码与配对码，等待对方配对
  pair-join <pin>                主动输入配对码发起双向配对
  status [--json]                查看服务运行状态
  devices [subcmd ...]           统一管理已配对设备、在线状态与双向权限
  term [peer] [options]          打开本机或远端设备的多标签持久化终端
  forward [subcmd ...]           管理前台或后台持久化 TCP 端口映射
  mount [peer] [dir] [opts]      通过 FUSE 挂载远端设备文件系统为本地目录
  umount <target|all>            卸载远程文件系统挂载点
  relay [list|set|sync-free]     查看或配置中继节点
  config [show|set ...]          查看或修改服务配置
  start | stop | restart         启动 / 停止 / 重启后台服务
  logs [-f | -n <lines>]         查看运行日志
  upgrade [options...]           在线升级（保持运行中的终端会话不断线）
  uninstall [--purge]            卸载服务（--purge 同时移除证书、配置与日志）
  version                        查看当前版本
  help | -h | --help             显示帮助信息

子命令:
  devices: list | show | rename | transport | control | file | terminal | remove（执行 ldq devices help）
  term:    [local|<peer>] | list | attach | kill（执行 ldq term help 查看详情）
  forward: list | run | add | remove | enable | disable | start | stop（执行 ldq forward help）
  mount:   list | run | add | remove | enable | disable | start | stop（执行 ldq mount help）
HELP_EOF
}

require_root_cli() {
  if [ "$(id -u)" -ne 0 ]; then
    printf '[ldq] [ERROR] 请使用 root 权限执行，例如: sudo ldq %s\n' "$*" >&2
    exit 1
  fi
}

service_ctl() {
  verb="$1"
  require_root_cli "$verb"
  if [ -d "${LDQ_HEADLESS_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}" ] && command -v systemctl >/dev/null 2>&1; then
    exec systemctl "$verb" "${SERVICE_NAME}.service"
  elif command -v rc-service >/dev/null 2>&1; then
    exec rc-service "$SERVICE_NAME" "$verb"
  elif [ -x "${LDQ_HEADLESS_INIT_D_DIR:-/etc/init.d}/${SERVICE_NAME}" ]; then
    exec "${LDQ_HEADLESS_INIT_D_DIR:-/etc/init.d}/${SERVICE_NAME}" "$verb"
  else
    printf '[ldq] [ERROR] 未检测到受支持的 init 服务管理器（容器环境请直接运行前台命令）\n' >&2
    exit 1
  fi
}

show_logs() {
  if [ -d "${LDQ_HEADLESS_SYSTEMD_RUNTIME_DIR:-/run/systemd/system}" ] && command -v journalctl >/dev/null 2>&1; then
    if [ "$#" -eq 0 ]; then
      exec journalctl -u "${SERVICE_NAME}.service" -n 80 -f --no-pager
    fi
    exec journalctl -u "${SERVICE_NAME}.service" --no-pager "$@"
  fi
  if [ ! -r "$LOG_FILE" ]; then
    printf '[ldq] [ERROR] 无法读取日志文件: %s（可尝试 sudo ldq logs）\n' "$LOG_FILE" >&2
    exit 1
  fi
  if [ "$#" -eq 0 ]; then
    exec tail -n 80 -f "$LOG_FILE"
  fi
  exec tail "$@" "$LOG_FILE"
}

run_manage_script() {
  if [ ! -x "$MANAGE_SCRIPT" ]; then
    printf '[ldq] [ERROR] 本地管理脚本不存在: %s\n' "$MANAGE_SCRIPT" >&2
    exit 1
  fi
  LDQ_HEADLESS_SOURCE_ONLY=0 \
  LDQ_HEADLESS_INSTALL_DIR="$INSTALL_DIR" \
  LDQ_HEADLESS_CLI_DIR="$CLI_INSTALL_DIR" \
  LDQ_HEADLESS_CLI_FALLBACK_LINK="$CLI_FALLBACK_LINK" \
  LDQ_HEADLESS_SHARE_DIR="$SHARE_DIR" \
  LDQ_HEADLESS_STATE_DIR="$STATE_DIR" \
  LDQ_HEADLESS_LOG_DIR="$LOG_DIR" \
  exec sh "$MANAGE_SCRIPT" "$@"
}

if [ "$#" -eq 0 ]; then
  show_help
  exit 0
fi

cmd="$1"
shift
case "$cmd" in
  help|-h|--help)
    show_help
    ;;
  version|-v|--version)
    exec "$BIN_PATH" version
    ;;
  status|--status)
    exec "$BIN_PATH" status "$@"
    ;;
  pair)
    require_root_cli "pair $*"
    exec "$BIN_PATH" pair "$@"
    ;;
  pair-join)
    require_root_cli "pair-join $*"
    exec "$BIN_PATH" pair-join "$@"
    ;;
  devices|device|dev)
    case "${1:-list}" in
      list|ls|show|info|-h|--help|help) ;;
      *) require_root_cli "devices $*" ;;
    esac
    exec "$BIN_PATH" devices "$@"
    ;;
  term|terminal)
    case "${1:-help}" in
      -h|--help|help) ;;
      *) require_root_cli "term $*" ;;
    esac
    exec "$BIN_PATH" term "$@"
    ;;
  forward|fwd)
    case "${1:-list}" in
      list|ls|status|-h|--help|help) ;;
      *) require_root_cli "forward $*" ;;
    esac
    exec "$BIN_PATH" forward "$@"
    ;;
  mount)
    case "${1:-list}" in
      list|ls|status|-h|--help|help) ;;
      *) require_root_cli "mount $*" ;;
    esac
    exec "$BIN_PATH" mount "$@"
    ;;
  umount|unmount)
    case "${1:-help}" in
      -h|--help|help) ;;
      *) require_root_cli "umount $*" ;;
    esac
    exec "$BIN_PATH" umount "$@"
    ;;
  relay)
    case "${1:-list}" in
      list|ls|-h|--help|help) ;;
      *) require_root_cli "relay $*" ;;
    esac
    exec "$BIN_PATH" relay "$@"
    ;;
  config)
    case "${1:-show}" in
      show|-h|--help|help) ;;
      *) require_root_cli "config $*" ;;
    esac
    exec "$BIN_PATH" config "$@"
    ;;
  start|stop|restart)
    service_ctl "$cmd"
    ;;
  logs|log)
    show_logs "$@"
    ;;
  upgrade|update)
    require_root_cli "upgrade $*"
    run_manage_script -y --no-pair "$@"
    ;;
  uninstall|--uninstall)
    require_root_cli "uninstall $*"
    run_manage_script --uninstall "$@"
    ;;
  *)
    printf '[ldq] [ERROR] 未知命令: %s（运行 ldq --help 查看帮助）\n' "$cmd" >&2
    exit 1
    ;;
esac
CLI_EOF

  chmod 755 "${CLI_PATH}.new"
  mv -f "${CLI_PATH}.new" "$CLI_PATH"

  # Maintain legacy `ldq-agent` compatibility symlink pointing to `ldq`.
  if [ -n "$CLI_LEGACY_LINK" ] && [ "$CLI_LEGACY_LINK" != "$CLI_PATH" ]; then
    legacy_dir="$(dirname "$CLI_LEGACY_LINK")"
    if [ -d "$legacy_dir" ] && [ -w "$legacy_dir" ]; then
      if [ "$legacy_dir" = "$CLI_INSTALL_DIR" ]; then
        ln -sfn "$(basename "$CLI_PATH")" "$CLI_LEGACY_LINK" 2>/dev/null || true
      else
        ln -sfn "$CLI_PATH" "$CLI_LEGACY_LINK" 2>/dev/null || true
      fi
    fi
  fi

  case ":${PATH:-}:" in
    *":${CLI_INSTALL_DIR}:"*) ;;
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

notify_running_service_updating() {
  if [ -x "$BIN_PATH" ]; then
    "$BIN_PATH" service notify-updating -state-dir="$STATE_DIR" >/dev/null 2>&1 || true
    sleep 1 2>/dev/null || true
  fi
}

stop_service_if_active() {
  init_sys="$1"
  case "$init_sys" in
    systemd)
      if systemctl is-active --quiet "${DEFAULT_SERVICE_NAME}.service" 2>/dev/null; then
        systemctl stop "${DEFAULT_SERVICE_NAME}.service" || true
      fi
      ;;
    openrc)
      if rc-service "$DEFAULT_SERVICE_NAME" status >/dev/null 2>&1; then
        rc-service "$DEFAULT_SERVICE_NAME" stop || true
      fi
      ;;
    procd|sysvinit)
      if [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ]; then
        "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" stop >/dev/null 2>&1 || true
      fi
      ;;
  esac
}

install_service_unit() {
  init_sys="$1"
  case "$init_sys" in
    systemd)
      mkdir -p "$SYSTEMD_DIR"
      unit_path="${SYSTEMD_DIR}/${DEFAULT_SERVICE_NAME}.service"
      cat > "$unit_path" <<EOF
[Unit]
Description=LDQ Remote Headless Agent (Terminal, File Transfer & Port Forward)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${ENTRY_PATH}
Restart=always
RestartSec=3
KillMode=process
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF
      chmod 644 "$unit_path"
      systemctl daemon-reload
      systemctl enable "${DEFAULT_SERVICE_NAME}.service"
      systemctl restart "${DEFAULT_SERVICE_NAME}.service"
      ;;

    openrc)
      mkdir -p "$INIT_D_DIR" "$LOG_DIR"
      init_path="${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      cat > "$init_path" <<EOF
#!/sbin/openrc-run

name="LDQ Remote Headless Agent"
description="LDQ Remote Headless Agent (Terminal, File Transfer & Port Forward)"
command="${ENTRY_PATH}"
command_background=true
pidfile="${PID_DIR}/${DEFAULT_SERVICE_NAME}.pid"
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
      mkdir -p "$INIT_D_DIR" "$LOG_DIR"
      init_path="${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      cat > "$init_path" <<EOF
#!/bin/sh
### BEGIN INIT INFO
# Provides:          ${DEFAULT_SERVICE_NAME}
# Required-Start:    \$network \$remote_fs
# Required-Stop:     \$network \$remote_fs
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: LDQ Remote Headless Agent
### END INIT INFO

NAME="${DEFAULT_SERVICE_NAME}"
DAEMON="${ENTRY_PATH}"
PIDFILE="${PID_DIR}/${DEFAULT_SERVICE_NAME}.pid"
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
    pid="\$(cat "\$PIDFILE" 2>/dev/null || true)"
    if [ -n "\$pid" ] && kill -0 "\$pid" 2>/dev/null; then
      kill -TERM "\$pid" 2>/dev/null || true
      i=0
      while [ "\$i" -lt 20 ] && kill -0 "\$pid" 2>/dev/null; do
        sleep 0.1 2>/dev/null || sleep 1
        i=\$((i + 1))
      done
      kill -KILL "\$pid" 2>/dev/null || true
    fi
    rm -f "\$PIDFILE"
  fi
}

case "\${1:-}" in
  start)   start_svc ;;
  stop)    stop_svc ;;
  restart) stop_svc; start_svc ;;
  status)
    if [ -f "\$PIDFILE" ] && kill -0 "\$(cat "\$PIDFILE")" 2>/dev/null; then
      echo "\$NAME is running (pid \$(cat "\$PIDFILE"))"
      exit 0
    fi
    echo "\$NAME is stopped"
    exit 3
    ;;
  *)
    echo "Usage: \$0 {start|stop|restart|status}"
    exit 2
    ;;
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

    none)
      log_warn "未检测到 systemd / OpenRC / procd / SysVinit（可能处于精简容器环境），已跳过开机自启注册。"
      log_warn "可在容器启动命令中直接运行前台服务: exec ${ENTRY_PATH}"
      ;;
  esac
}

run_init_config() {
  set -- service init-config -headless=true "-state-dir=${STATE_DIR}"
  [ -n "$SERVER_ADDR" ] && set -- "$@" "-server=${SERVER_ADDR}"
  [ -n "$SERVER_TOKEN" ] && set -- "$@" "-server-token=${SERVER_TOKEN}"
  [ -n "$ROOM" ] && set -- "$@" "-room=${ROOM}"
  [ -n "$TOKEN" ] && set -- "$@" "-token=${TOKEN}"
  [ -n "$LOGIN_USER" ] && set -- "$@" "-login-user=${LOGIN_USER}"
  [ -n "$FREE_NODES_URL" ] && set -- "$@" "-free-nodes-url=${FREE_NODES_URL}"
  if [ "$NO_UPNP" = "1" ]; then
    set -- "$@" "-upnp=false"
  fi
  if [ "$NO_OVERLAY" = "1" ]; then
    set -- "$@" "-disable-overlay-discovery=true"
  fi
  if [ "$REFRESH_FREE" = "1" ]; then
    set -- "$@" "-refresh-free-nodes=true"
  fi
  "$BIN_PATH" "$@"
}

run_install() {
  require_root
  load_existing_env

  arch="$(detect_arch)"
  distro="$(detect_distro)"
  init_sys="$(detect_init_system)"
  log_info "系统环境: ${distro} | 架构: linux/${arch} | Init: ${init_sys}"

  dl_dir="$(fetch_release_binaries "$arch")"
  trap 'rm -rf "$dl_dir"' EXIT

  # 平滑升级：先通知已在线的主控端进入无感重连等待（不中断 ldq-term-host 会话）
  notify_running_service_updating

  mkdir -p "$INSTALL_DIR" "$STATE_DIR" "$LOG_DIR"
  chmod 700 "$STATE_DIR" 2>/dev/null || true

  cp -f "${dl_dir}/ldq-remote-service" "${BIN_PATH}.new"
  chmod 755 "${BIN_PATH}.new"
  mv -f "${BIN_PATH}.new" "$BIN_PATH"

  if [ -f "${dl_dir}/ldq-term-host" ]; then
    cp -f "${dl_dir}/ldq-term-host" "${TERM_HOST_PATH}.new"
    chmod 755 "${TERM_HOST_PATH}.new"
    mv -f "${TERM_HOST_PATH}.new" "$TERM_HOST_PATH"
  else
    log_warn "安装包中未包含 ldq-term-host，将回退使用服务内建 PTY（重启服务时终端会话不会保留）"
  fi

  rm -rf "$dl_dir"
  trap - EXIT

  save_install_env
  run_init_config
  write_entry_wrapper
  install_cli_and_manage_script
  install_service_unit "$init_sys"

  ver="$("$BIN_PATH" version 2>/dev/null || echo 'LDQ Remote Service')"
  printf '\n'
  printf '============================================================\n'
  printf '  ✅ LDQ Remote 无桌面端部署完成！\n'
  printf '============================================================\n'
  printf '  版本信息 : %s (linux/%s)\n' "$ver" "$arch"
  printf '  支持功能 : 远程终端（被控+控制） / 双向文件传输 / TCP 端口映射\n'
  printf '  开机自启 : %s\n' "$init_sys"
  printf '  状态目录 : %s\n' "$STATE_DIR"
  printf '  管理命令 : ldq pair | devices | term | forward | status | upgrade\n'
  printf '============================================================\n'

  if [ "$NO_PAIR" = "0" ] && [ "$NON_INTERACTIVE" = "0" ] && [ -t 0 ] && [ "$init_sys" != "none" ]; then
    printf '\n是否立即生成配对二维码与配对码？[Y/n]: '
    read -r ans || ans=""
    case "$ans" in
      n|N|no|NO)
        printf '稍后可随时执行: sudo ldq pair\n'
        ;;
      *)
        sleep 1
        "$BIN_PATH" pair || true
        ;;
    esac
  else
    printf '下一步: 执行 `sudo ldq pair` 生成配对二维码与配对码。\n'
  fi
}

run_status() {
  init_sys="$(detect_init_system)"
  printf 'Init 系统 : %s\n' "$init_sys"
  if [ -x "$BIN_PATH" ]; then
    "$BIN_PATH" status || true
  else
    printf '安装状态 : 未安装 (%s 不存在)\n' "$BIN_PATH"
  fi
}

run_uninstall() {
  require_root
  init_sys="$(detect_init_system)"
  stop_service_if_active "$init_sys"

  case "$init_sys" in
    systemd)
      systemctl disable "${DEFAULT_SERVICE_NAME}.service" >/dev/null 2>&1 || true
      rm -f "${SYSTEMD_DIR}/${DEFAULT_SERVICE_NAME}.service"
      systemctl daemon-reload >/dev/null 2>&1 || true
      ;;
    openrc)
      rc-update del "$DEFAULT_SERVICE_NAME" default >/dev/null 2>&1 || true
      rm -f "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      ;;
    procd)
      if [ -x "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" ]; then
        "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}" disable >/dev/null 2>&1 || true
      fi
      rm -f "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      ;;
    sysvinit)
      if command -v update-rc.d >/dev/null 2>&1; then
        update-rc.d -f "$DEFAULT_SERVICE_NAME" remove >/dev/null 2>&1 || true
      elif command -v chkconfig >/dev/null 2>&1; then
        chkconfig --del "$DEFAULT_SERVICE_NAME" >/dev/null 2>&1 || true
      fi
      rm -f "${INIT_D_DIR}/${DEFAULT_SERVICE_NAME}"
      ;;
  esac

  rm -rf "$INSTALL_DIR" "$SHARE_DIR"
  rm -f "$CLI_PATH"
  if [ -n "$CLI_LEGACY_LINK" ] && [ -L "$CLI_LEGACY_LINK" ]; then
    rm -f "$CLI_LEGACY_LINK"
  fi
  if [ -n "$CLI_FALLBACK_LINK" ] && [ -L "$CLI_FALLBACK_LINK" ]; then
    rm -f "$CLI_FALLBACK_LINK"
  fi

  if [ "$PURGE" = "1" ]; then
    rm -rf "$STATE_DIR" "$LOG_DIR"
    log_info "已卸载 LDQ Remote 无桌面服务，并清理状态目录 (${STATE_DIR}) 与日志 (${LOG_DIR})。"
  else
    log_info "已卸载 LDQ Remote 无桌面服务（已保留配置与白名单: ${STATE_DIR}；如需彻底清理请加 --purge）。"
  fi
}

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --status) ACTION="status"; shift ;;
      --uninstall) ACTION="uninstall"; shift ;;
      --purge) PURGE="1"; shift ;;
      --server)
        [ "$#" -ge 2 ] || die "--server 缺少参数"
        SERVER_ADDR="$2"; SERVER_SET="1"; shift 2 ;;
      --server-token)
        [ "$#" -ge 2 ] || die "--server-token 缺少参数"
        SERVER_TOKEN="$2"; SERVER_TOKEN_SET="1"; shift 2 ;;
      --room)
        [ "$#" -ge 2 ] || die "--room 缺少参数"
        ROOM="$2"; ROOM_SET="1"; shift 2 ;;
      --token)
        [ "$#" -ge 2 ] || die "--token 缺少参数"
        TOKEN="$2"; TOKEN_SET="1"; shift 2 ;;
      --user|--login-user)
        [ "$#" -ge 2 ] || die "--user 缺少参数"
        LOGIN_USER="$2"; LOGIN_USER_SET="1"; shift 2 ;;
      --mem-limit)
        [ "$#" -ge 2 ] || die "--mem-limit 缺少参数"
        MEM_LIMIT="$2"; MEM_LIMIT_SET="1"; shift 2 ;;
      --free-nodes-url)
        [ "$#" -ge 2 ] || die "--free-nodes-url 缺少参数"
        FREE_NODES_URL="$2"; shift 2 ;;
      --refresh-free-nodes)
        REFRESH_FREE="1"; shift ;;
      --no-upnp)
        NO_UPNP="1"; NO_UPNP_SET="1"; shift ;;
      --no-overlay)
        NO_OVERLAY="1"; NO_OVERLAY_SET="1"; shift ;;
      --mirror)
        [ "$#" -ge 2 ] || die "--mirror 缺少参数"
        MIRROR_PREFIX="$2"; MIRROR_SET="1"; shift 2 ;;
      --no-mirror)
        MIRROR_PREFIX=""; MIRROR_SET="1"; shift ;;
      --tag)
        [ "$#" -ge 2 ] || die "--tag 缺少参数"
        TARGET_TAG="$2"; shift 2 ;;
      --manifest-url)
        [ "$#" -ge 2 ] || die "--manifest-url 缺少参数"
        MANIFEST_URL="$2"; shift 2 ;;
      --tarball)
        [ "$#" -ge 2 ] || die "--tarball 缺少参数"
        LOCAL_TARBALL="$2"; shift 2 ;;
      --binary-dir)
        [ "$#" -ge 2 ] || die "--binary-dir 缺少参数"
        LOCAL_BINARY_DIR="$2"; shift 2 ;;
      --no-pair)
        NO_PAIR="1"; shift ;;
      -y|--yes)
        NON_INTERACTIVE="1"; shift ;;
      -h|--help)
        print_usage
        exit 0
        ;;
      *)
        die "未知选项: $1（运行 --help 查看用法）"
        ;;
    esac
  done
}

main() {
  parse_args "$@"
  case "$ACTION" in
    install) run_install ;;
    status) run_status ;;
    uninstall) run_uninstall ;;
    *) die "未知操作: ${ACTION}" ;;
  esac
}

if [ "${LDQ_HEADLESS_SOURCE_ONLY:-0}" != "1" ]; then
  main "$@"
fi
