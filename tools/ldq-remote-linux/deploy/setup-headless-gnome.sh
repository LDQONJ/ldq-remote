#!/usr/bin/env bash
set -euo pipefail

# Provision a headless Ubuntu/Debian GNOME desktop on a virtual Xorg dummy display
# (leaving existing local displays / XRDP sessions untouched) and wire systemd --user units
# for ldq-remote-service and the optional ldq-remote console.

TARGET_USER="${SUDO_USER:-$(id -un)}"
DISPLAY_NUM="20"
BIN_DIR="/opt/ldq-remote"
INSTALL_FCITX5="true"
INSTALL_GUI_UNIT="true"
DRY_RUN="false"
SKIP_APT="false"

usage() {
  cat <<'EOF'
用法: sudo bash setup-headless-gnome.sh [选项]

选项:
  --user <name>       目标桌面用户（默认: $SUDO_USER 或当前用户）
  --display <N>       虚拟 Xorg 显示号，支持 20 或 :20（默认: 20）
  --bin-dir <dir>     ldq-remote 二进制目录（默认: /opt/ldq-remote）
  --no-fcitx5         跳过安装和配置 fcitx5 中文输入法
  --no-gui            仅配置 ldq-remote.service，不创建 ldq-remote-gui.service
  --skip-apt          跳过 apt-get 安装依赖包
  --dry-run           仅打印将要执行的操作，不写入系统文件
  -h, --help          显示帮助
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --user) TARGET_USER="$2"; shift 2 ;;
    --display) DISPLAY_NUM="${2#:}"; DISPLAY_NUM="${DISPLAY_NUM%%.*}"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    --no-fcitx5) INSTALL_FCITX5="false"; shift ;;
    --no-gui) INSTALL_GUI_UNIT="false"; shift ;;
    --skip-apt) SKIP_APT="true"; shift ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数: $1" >&2; usage; exit 2 ;;
  esac
done

if [[ ! "$DISPLAY_NUM" =~ ^[0-9]+$ ]]; then
  echo "无效的显示号: ${DISPLAY_NUM}" >&2
  exit 2
fi
DISPLAY_TAG=":${DISPLAY_NUM}"
DISPLAY_DOT=":${DISPLAY_NUM}.0"

if ! id "$TARGET_USER" >/dev/null 2>&1; then
  echo "用户不存在: ${TARGET_USER}" >&2
  exit 1
fi
TARGET_UID="$(id -u "$TARGET_USER")"
TARGET_HOME="$(getent passwd "$TARGET_USER" | cut -d: -f6)"
RUNTIME_DIR="/run/user/${TARGET_UID}"

run_write() {
  local path="$1"
  local mode="$2"
  local owner="$3"
  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] write ${path} (mode=${mode}, owner=${owner})"
    cat >/dev/null
    return 0
  fi
  mkdir -p "$(dirname "$path")"
  cat > "$path"
  chmod "$mode" "$path"
  chown "$owner" "$path"
}

echo "[setup] user=${TARGET_USER}(uid=${TARGET_UID}) display=${DISPLAY_DOT} bin_dir=${BIN_DIR} fcitx5=${INSTALL_FCITX5} dry_run=${DRY_RUN}"

if [[ "$SKIP_APT" != "true" ]]; then
  PKGS=(xserver-xorg-video-dummy x11-xserver-utils x11-utils dbus-x11)
  if [[ "$INSTALL_FCITX5" == "true" ]]; then
    PKGS+=(fcitx5 fcitx5-pinyin fcitx5-config-qt fcitx5-frontend-gtk3 fcitx5-frontend-gtk4 fcitx5-frontend-qt5)
  fi
  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] apt-get install -y ${PKGS[*]}"
  else
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y --no-install-recommends "${PKGS[@]}"
  fi
fi

# NOTE: Do NOT define a Monitor-DUMMY0 section with a duplicate PreferredMode,
# otherwise mutter 46 asserts (crtc_mode != output_info->preferred_mode).
run_write "/etc/X11/xorg-ldq-dummy.conf" 0644 root:root <<'EOF'
Section "Device"
    Identifier "DummyDevice"
    Driver "dummy"
    VideoRam 256000
EndSection

Section "Monitor"
    Identifier "DummyMonitor"
    HorizSync 28.0-160.0
    VertRefresh 48.0-120.0
EndSection

Section "Screen"
    Identifier "DummyScreen"
    Device "DummyDevice"
    Monitor "DummyMonitor"
    DefaultDepth 24
    SubSection "Display"
        Depth 24
        Modes "1920x1080" "1440x900" "1280x720"
    EndSubSection
EndSection
EOF

run_write "/usr/local/bin/ldq-start-dummy-x11.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
DISP="${1:-:20}"
XAUTH="${XAUTHORITY:-$HOME/.Xauthority}"
touch "$XAUTH"
chmod 0600 "$XAUTH"
if ! xauth -f "$XAUTH" list "$DISP" | grep -q "MIT-MAGIC-COOKIE-1"; then
  COOKIE="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  xauth -f "$XAUTH" add "$DISP" . "$COOKIE"
fi
exec /usr/lib/xorg/Xorg "$DISP" \
  -config /etc/X11/xorg-ldq-dummy.conf \
  -auth "$XAUTH" \
  -nolisten tcp \
  -noreset \
  vt7
EOF

run_write "/usr/local/bin/ldq-post-dummy-x11.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
export DISPLAY="${1:-:20.0}"
export XAUTHORITY="${XAUTHORITY:-$HOME/.Xauthority}"
for _ in $(seq 1 40); do
  if xrandr --query >/dev/null 2>&1; then
    break
  fi
  sleep 0.25
done
add_mode() {
  local name="$1" clock="$2" h1="$3" h2="$4" h3="$5" h4="$6" v1="$7" v2="$8" v3="$9" v4="${10}"
  if ! xrandr --query | grep -q " ${name} "; then
    xrandr --newmode "$name" "$clock" "$h1" "$h2" "$h3" "$h4" "$v1" "$v2" "$v3" "$v4" -hsync +vsync || true
  fi
  xrandr --addmode DUMMY0 "$name" || true
}
add_mode "ldq_3840x2160" 533.00 3840 3888 3920 4000 2160 2163 2168 2222
add_mode "ldq_2560x1600" 268.50 2560 2608 2640 2720 1600 1603 1609 1646
add_mode "ldq_2560x1440" 241.50 2560 2608 2640 2720 1440 1443 1448 1481
EOF

run_write "/usr/local/bin/ldq-dummy-gnome-inner.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
export DISPLAY="${1:-:20.0}"
export XAUTHORITY="${XAUTHORITY:-$HOME/.Xauthority}"
export XDG_SESSION_TYPE=x11
export GDK_BACKEND=x11
export QT_QPA_PLATFORM=xcb
export CLUTTER_BACKEND=x11
export PULSE_SERVER="unix:${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/pulse/native"

if command -v fcitx5 >/dev/null 2>&1; then
  export GTK_IM_MODULE=fcitx
  export QT_IM_MODULE=fcitx
  export SDL_IM_MODULE=fcitx
  export XMODIFIERS=@im=fcitx
  systemctl --user set-environment GTK_IM_MODULE=fcitx QT_IM_MODULE=fcitx SDL_IM_MODULE=fcitx XMODIFIERS=@im=fcitx || true
  fcitx5 -d --replace >/dev/null 2>&1 || true
fi

# Disable screen lock inside the headless dummy session so login/lock never traps remote users.
gsettings set org.gnome.desktop.session idle-delay 0 >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.screensaver lock-enabled false >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.screensaver ubuntu-lock-on-suspend false >/dev/null 2>&1 || true

exec gnome-session --session=ubuntu
EOF

run_write "/usr/local/bin/ldq-start-headless-gnome.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
DISP="${1:-:20.0}"
UID_NUM="$(id -u)"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/${UID_NUM}}"
export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=${XDG_RUNTIME_DIR}/bus}"
exec /usr/local/bin/ldq-dummy-gnome-inner.sh "$DISP"
EOF

if [[ "$INSTALL_FCITX5" == "true" ]]; then
  run_write "${TARGET_HOME}/.config/fcitx5/profile" 0644 "${TARGET_USER}:${TARGET_USER}" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=pinyin

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=pinyin
Layout=

[GroupOrder]
0=Default
EOF
fi

USER_SYSTEMD_DIR="${TARGET_HOME}/.config/systemd/user"
run_write "${USER_SYSTEMD_DIR}/ldq-dummy-x11.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Headless Dummy Xorg (${DISPLAY_TAG})
Before=ldq-dummy-gnome.service

[Service]
Type=simple
Environment=XAUTHORITY=${TARGET_HOME}/.Xauthority
ExecStart=/usr/local/bin/ldq-start-dummy-x11.sh ${DISPLAY_TAG}
ExecStartPost=/usr/local/bin/ldq-post-dummy-x11.sh ${DISPLAY_DOT}
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
EOF

run_write "${USER_SYSTEMD_DIR}/ldq-dummy-gnome.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Headless GNOME Session (${DISPLAY_DOT})
Requires=ldq-dummy-x11.service
After=ldq-dummy-x11.service

[Service]
Type=simple
Environment=DISPLAY=${DISPLAY_DOT}
Environment=XAUTHORITY=${TARGET_HOME}/.Xauthority
ExecStart=/usr/local/bin/ldq-start-headless-gnome.sh ${DISPLAY_DOT}
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
EOF

run_write "${USER_SYSTEMD_DIR}/ldq-remote.service.d/display.conf" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Service]
Environment=DISPLAY=${DISPLAY_DOT}
Environment=XAUTHORITY=${TARGET_HOME}/.Xauthority
Environment=PULSE_SERVER=unix:${RUNTIME_DIR}/pulse/native
Environment=GTK_IM_MODULE=fcitx
Environment=QT_IM_MODULE=fcitx
Environment=XMODIFIERS=@im=fcitx
EOF

if [[ "$INSTALL_GUI_UNIT" == "true" ]]; then
  run_write "${USER_SYSTEMD_DIR}/ldq-remote-gui.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Remote Desktop Console (${DISPLAY_DOT})
After=ldq-dummy-gnome.service ldq-remote.service

[Service]
Type=simple
Environment=DISPLAY=${DISPLAY_DOT}
Environment=XAUTHORITY=${TARGET_HOME}/.Xauthority
Environment=GTK_IM_MODULE=fcitx
Environment=QT_IM_MODULE=fcitx
Environment=XMODIFIERS=@im=fcitx
ExecStart=${BIN_DIR}/ldq-remote
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
EOF
fi

if [[ "$DRY_RUN" == "true" ]]; then
  echo "[dry-run] loginctl enable-linger ${TARGET_USER}"
  echo "[dry-run] systemctl --user daemon-reload && enable --now ldq-dummy-x11.service ldq-dummy-gnome.service"
  exit 0
fi

loginctl enable-linger "$TARGET_USER" || true
chown -R "${TARGET_USER}:${TARGET_USER}" "${USER_SYSTEMD_DIR}"

sudo -u "$TARGET_USER" XDG_RUNTIME_DIR="$RUNTIME_DIR" DBUS_SESSION_BUS_ADDRESS="unix:path=${RUNTIME_DIR}/bus" \
  systemctl --user daemon-reload
sudo -u "$TARGET_USER" XDG_RUNTIME_DIR="$RUNTIME_DIR" DBUS_SESSION_BUS_ADDRESS="unix:path=${RUNTIME_DIR}/bus" \
  systemctl --user enable --now ldq-dummy-x11.service ldq-dummy-gnome.service

if [[ -x "${BIN_DIR}/ldq-remote-service" ]]; then
  sudo -u "$TARGET_USER" XDG_RUNTIME_DIR="$RUNTIME_DIR" DBUS_SESSION_BUS_ADDRESS="unix:path=${RUNTIME_DIR}/bus" \
    gsettings set org.gnome.desktop.wm.keybindings switch-input-source-backward "[]" 2>/dev/null || true
  echo "[setup] 检测到 ${BIN_DIR}/ldq-remote-service，请按需执行 systemctl --user enable --now ldq-remote.service"
fi

echo "[setup] 完成！无头 GNOME 会话运行于 ${DISPLAY_DOT}。"
