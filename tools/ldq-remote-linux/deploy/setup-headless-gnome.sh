#!/usr/bin/env bash
set -euo pipefail

# Provision a headless Ubuntu/Debian GNOME desktop (native Wayland by default for
# per-monitor fractional scaling like Windows/macOS, or legacy Xorg dummy with --mode x11)
# and wire systemd --user units for ldq-remote-service and the optional ldq-remote console.

TARGET_USER="${SUDO_USER:-$(id -un)}"
MODE="wayland"
DISPLAY_NUM="20"
VIRTUAL_MONITOR="1920x1080@60"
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
  --mode <mode>       无头会话后端: wayland（默认，推荐，支持原生小数缩放）或 x11
  --virtual-monitor <WxH@R>
                      Wayland 初始虚拟屏分辨率与刷新率（默认: 1920x1080@60）
  --display <N>       仅 --mode x11 时生效：虚拟 Xorg 显示号，支持 20 或 :20（默认: 20）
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
    --mode) MODE="$2"; shift 2 ;;
    --virtual-monitor) VIRTUAL_MONITOR="$2"; shift 2 ;;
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

case "$MODE" in
  wayland|x11) ;;
  *) echo "无效的 --mode: ${MODE}（仅支持 wayland 或 x11）" >&2; exit 2 ;;
esac

if [[ "$MODE" == "x11" && ! "$DISPLAY_NUM" =~ ^[0-9]+$ ]]; then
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
USER_SYSTEMD_DIR="${TARGET_HOME}/.config/systemd/user"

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

install_png_hicolor_icon() {
  local src="$1"
  local icon_name="$2"
  local primary_size="$3"
  [[ -f "$src" ]] || return 0
  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] install icon ${icon_name} from ${src} into /usr/share/icons/hicolor"
    return 0
  fi
  mkdir -p "/usr/share/icons/hicolor/${primary_size}x${primary_size}/apps"
  install -m 0644 "$src" "/usr/share/icons/hicolor/${primary_size}x${primary_size}/apps/${icon_name}.png"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$src" "$icon_name" "$primary_size" <<'PY' >/dev/null 2>&1 || true
import os, sys
from PIL import Image
src, name, primary = sys.argv[1], sys.argv[2], int(sys.argv[3])
im = Image.open(src).convert("RGBA")
resample = getattr(getattr(Image, "Resampling", Image), "LANCZOS", Image.LANCZOS)
for sz in (48, 64, 128, 256, 512):
    if sz >= primary:
        continue
    out_dir = f"/usr/share/icons/hicolor/{sz}x{sz}/apps"
    os.makedirs(out_dir, exist_ok=True)
    out_path = os.path.join(out_dir, f"{name}.png")
    im.resize((sz, sz), resample).save(out_path, "PNG")
    os.chmod(out_path, 0o644)
PY
  fi
}

install_desktop_assets() {
  if [[ "$DRY_RUN" != "true" ]]; then
    if [[ -f "${BIN_DIR}/ldq-remote.svg" ]]; then
      mkdir -p /usr/share/icons/hicolor/scalable/apps
      install -m 0644 "${BIN_DIR}/ldq-remote.svg" /usr/share/icons/hicolor/scalable/apps/ldq-remote.svg
    elif [[ -f "${BIN_DIR}/icon.png" ]]; then
      mkdir -p /usr/share/icons/hicolor/64x64/apps
      install -m 0644 "${BIN_DIR}/icon.png" /usr/share/icons/hicolor/64x64/apps/ldq-remote.png
    fi
  fi
  install_png_hicolor_icon "${BIN_DIR}/ldq-remote-viewer.png" "ldq-remote-viewer" 512
  install_png_hicolor_icon "${BIN_DIR}/ldq-term-viewer.png" "ldq-term-viewer" 256

  run_write /usr/share/applications/ldq-remote.desktop 0644 root:root <<EOF
[Desktop Entry]
Name=LDQ远程
Comment=LDQ Remote Desktop Console
Exec=env WEBKIT_DISABLE_DMABUF_RENDERER=1 ${BIN_DIR}/ldq-remote
Icon=ldq-remote
Terminal=false
Type=Application
Categories=Network;RemoteAccess;
StartupWMClass=ldq-remote
EOF
  run_write /usr/share/applications/ldq-remote-viewer.desktop 0644 root:root <<EOF
[Desktop Entry]
Name=LDQ远程串流
Comment=LDQ Remote Stream Viewer
Exec=${BIN_DIR}/ldq-remote-viewer
Icon=ldq-remote-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-remote-viewer
EOF
  run_write /usr/share/applications/ldq-term-viewer.desktop 0644 root:root <<EOF
[Desktop Entry]
Name=LDQ远程终端
Comment=LDQ Remote Terminal
Exec=${BIN_DIR}/ldq-term-viewer
Icon=ldq-term-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-term-viewer
EOF
  if [[ "$DRY_RUN" != "true" ]]; then
    gtk-update-icon-cache -f -t /usr/share/icons/hicolor >/dev/null 2>&1 || true
    update-desktop-database /usr/share/applications >/dev/null 2>&1 || true
  fi
}

echo "[setup] mode=${MODE} user=${TARGET_USER}(uid=${TARGET_UID}) bin_dir=${BIN_DIR} fcitx5=${INSTALL_FCITX5} dry_run=${DRY_RUN}"

if [[ "$SKIP_APT" != "true" ]]; then
  PKGS=()
  if [[ "$MODE" == "wayland" ]]; then
    PKGS+=(pipewire pipewire-pulse wireplumber xwayland xdg-desktop-portal-gnome)
    if [[ "$INSTALL_FCITX5" == "true" ]]; then
      # GNOME Wayland uses native zwp_text_input_v3 backed by built-in IBus (works in Snap Firefox/GTK/Qt without AppArmor conflicts).
      PKGS+=(ibus ibus-libpinyin ibus-gtk3 ibus-gtk4)
    fi
  else
    PKGS+=(xserver-xorg-video-dummy x11-xserver-utils x11-utils dbus-x11)
    if [[ "$INSTALL_FCITX5" == "true" ]]; then
      PKGS+=(fcitx5 fcitx5-pinyin fcitx5-config-qt fcitx5-frontend-gtk3 fcitx5-frontend-gtk4 fcitx5-frontend-qt5)
    fi
  fi
  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] apt-get install -y ${PKGS[*]}"
  else
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y --no-install-recommends "${PKGS[@]}"
  fi
fi

if [[ "$MODE" == "x11" && "$INSTALL_FCITX5" == "true" ]]; then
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

if [[ "$MODE" == "wayland" ]]; then
  run_write "/usr/local/bin/ldq-gnome-shell-headless.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ ! -e /dev/dri/renderD128 ]]; then
  export LIBGL_ALWAYS_SOFTWARE=1
fi
if [[ "${LDQ_HEADLESS_WAYLAND:-0}" == "1" || ! -e /dev/dri/card0 ]]; then
  exec /usr/bin/gnome-shell --headless --virtual-monitor "${LDQ_VIRTUAL_MONITOR:-1920x1080@60}"
fi
exec /usr/bin/gnome-shell
EOF

  run_write "${USER_SYSTEMD_DIR}/org.gnome.Shell@wayland.service.d/headless.conf" 0644 "${TARGET_USER}:${TARGET_USER}" <<'EOF'
[Service]
ExecStart=
ExecStart=/usr/local/bin/ldq-gnome-shell-headless.sh
EOF

  run_write "/usr/local/bin/ldq-start-headless-wayland.sh" 0755 root:root <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
UID_NUM="$(id -u)"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/${UID_NUM}}"
export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=${XDG_RUNTIME_DIR}/bus}"
export PULSE_SERVER="unix:${XDG_RUNTIME_DIR}/pulse/native"
export XDG_SESSION_TYPE="wayland"
export XDG_CURRENT_DESKTOP="ubuntu:GNOME"
export GNOME_SHELL_SESSION_MODE="ubuntu"
export XDG_SESSION_CLASS="user"
export XDG_CONFIG_DIRS="/etc/xdg/xdg-ubuntu:/etc/xdg"
export LDQ_HEADLESS_WAYLAND="1"
export LDQ_VIRTUAL_MONITOR="${1:-1920x1080@60}"
export MOZ_ENABLE_WAYLAND="1"

SW_ENVS=()
if [[ ! -e /dev/dri/renderD128 ]]; then
  export LIBGL_ALWAYS_SOFTWARE="1"
  export WEBKIT_DISABLE_DMABUF_RENDERER="1"
  SW_ENVS+=(LIBGL_ALWAYS_SOFTWARE=1 WEBKIT_DISABLE_DMABUF_RENDERER=1)
fi

# Do NOT force GTK_IM_MODULE on GNOME Wayland so GTK3/GTK4/Snap Firefox use native
# Wayland zwp_text_input_v3 backed by GNOME Shell's built-in IBus (ibus-libpinyin).
unset GTK_IM_MODULE SDL_IM_MODULE || true
export QT_IM_MODULE="ibus"
export XMODIFIERS="@im=ibus"

systemctl --user unset-environment GTK_IM_MODULE SDL_IM_MODULE 2>/dev/null || true
systemctl --user set-environment \
  XDG_SESSION_TYPE=wayland \
  XDG_CURRENT_DESKTOP=ubuntu:GNOME \
  GNOME_SHELL_SESSION_MODE=ubuntu \
  LDQ_HEADLESS_WAYLAND=1 \
  LDQ_VIRTUAL_MONITOR="$LDQ_VIRTUAL_MONITOR" \
  MOZ_ENABLE_WAYLAND=1 \
  PULSE_SERVER="$PULSE_SERVER" \
  QT_IM_MODULE=ibus \
  XMODIFIERS=@im=ibus \
  "${SW_ENVS[@]}" || true

# Enable native Wayland fractional scaling and keep text-scaling-factor at 1.0 so apps
# scale uniformly like Windows/macOS instead of double-scaling fonts.
gsettings set org.gnome.mutter experimental-features "['scale-monitor-framebuffer']" >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.interface text-scaling-factor 1.0 >/dev/null 2>&1 || true
gsettings reset org.gnome.desktop.interface gtk-im-module >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.session idle-delay 0 >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.screensaver lock-enabled false >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.screensaver ubuntu-lock-on-suspend false >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.input-sources sources "[('xkb', 'us'), ('ibus', 'libpinyin')]" >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.wm.keybindings switch-input-source "['<Control>space', '<Super>space']" >/dev/null 2>&1 || true
gsettings set org.gnome.desktop.wm.keybindings switch-input-source-backward "['<Shift><Control>space', '<Shift><Super>space']" >/dev/null 2>&1 || true

exec gnome-session --session=ubuntu
EOF

  run_write "${USER_SYSTEMD_DIR}/ldq-headless-gnome.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Headless GNOME Wayland Session
After=pipewire-pulse.service dbus.service
Wants=pipewire-pulse.service

[Service]
Type=simple
ExecStart=/usr/local/bin/ldq-start-headless-wayland.sh ${VIRTUAL_MONITOR}
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
EOF

  run_write "${USER_SYSTEMD_DIR}/ldq-remote.service.d/display.conf" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
After=ldq-headless-gnome.service

[Service]
Environment=XDG_SESSION_TYPE=wayland
Environment=WAYLAND_DISPLAY=wayland-0
Environment=PULSE_SERVER=unix:${RUNTIME_DIR}/pulse/native
Environment=QT_IM_MODULE=ibus
Environment=XMODIFIERS=@im=ibus
EOF

  if [[ "$INSTALL_GUI_UNIT" == "true" ]]; then
    install_desktop_assets

    run_write "${USER_SYSTEMD_DIR}/ldq-remote-gui.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Remote Desktop Console (Wayland)
Requires=ldq-headless-gnome.service
After=ldq-headless-gnome.service ldq-remote.service

[Service]
Type=simple
Environment=XDG_SESSION_TYPE=wayland
Environment=GDK_BACKEND=wayland
Environment=WAYLAND_DISPLAY=wayland-0
Environment=PULSE_SERVER=unix:${RUNTIME_DIR}/pulse/native
Environment=QT_IM_MODULE=ibus
Environment=XMODIFIERS=@im=ibus
Environment=WEBKIT_DISABLE_DMABUF_RENDERER=1
ExecStartPre=/bin/sh -c 'for i in \$(seq 1 30); do [ -S "${RUNTIME_DIR}/wayland-0" ] && break; sleep 0.5; done; sleep 1'
ExecStart=${BIN_DIR}/ldq-remote
Restart=always
RestartSec=3

[Install]
WantedBy=default.target
EOF
  fi

  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] loginctl enable-linger ${TARGET_USER}"
    echo "[dry-run] systemctl --user disable --now ldq-dummy-x11.service ldq-dummy-gnome.service (if present)"
    echo "[dry-run] systemctl --user daemon-reload && enable --now ldq-headless-gnome.service"
    exit 0
  fi

  loginctl enable-linger "$TARGET_USER" || true
  chown -R "${TARGET_USER}:${TARGET_USER}" "${USER_SYSTEMD_DIR}"

  USER_ENV=(sudo -u "$TARGET_USER" XDG_RUNTIME_DIR="$RUNTIME_DIR" DBUS_SESSION_BUS_ADDRESS="unix:path=${RUNTIME_DIR}/bus")
  "${USER_ENV[@]}" systemctl --user disable --now ldq-dummy-gnome.service ldq-dummy-x11.service 2>/dev/null || true
  "${USER_ENV[@]}" systemctl --user daemon-reload
  "${USER_ENV[@]}" systemctl --user enable --now ldq-headless-gnome.service

  if [[ -x "${BIN_DIR}/ldq-remote-service" ]]; then
    echo "[setup] 检测到 ${BIN_DIR}/ldq-remote-service，请按需执行 systemctl --user enable --now ldq-remote.service"
  fi
  echo "[setup] 完成！原生 Wayland 无头 GNOME 会话已启动（默认虚拟屏 ${VIRTUAL_MONITOR}，已开启 scale-monitor-framebuffer 小数缩放）。"
  exit 0
fi

# ================= Legacy X11 dummy mode (--mode x11) =================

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
[Unit]
After=ldq-dummy-gnome.service

[Service]
Environment=DISPLAY=${DISPLAY_DOT}
Environment=XAUTHORITY=${TARGET_HOME}/.Xauthority
Environment=PULSE_SERVER=unix:${RUNTIME_DIR}/pulse/native
Environment=GTK_IM_MODULE=fcitx
Environment=QT_IM_MODULE=fcitx
Environment=XMODIFIERS=@im=fcitx
EOF

if [[ "$INSTALL_GUI_UNIT" == "true" ]]; then
  install_desktop_assets

  run_write "${USER_SYSTEMD_DIR}/ldq-remote-gui.service" 0644 "${TARGET_USER}:${TARGET_USER}" <<EOF
[Unit]
Description=LDQ Remote Desktop Console (${DISPLAY_DOT})
Requires=ldq-dummy-gnome.service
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

echo "[setup] 完成！无头 GNOME (X11) 会话运行于 ${DISPLAY_DOT}。"
