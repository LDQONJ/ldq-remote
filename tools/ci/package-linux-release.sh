#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ARCH="${ARCH:-amd64}"
VERSION=""
TAG=""
OUT_DIR="dist"
SKIP_CPP="false"
PREBUILT_BIN_DIR=""
BUNDLE_LIBS="true"
MAX_GLIBC="2.35"
FORMATS="tar.gz,deb,rpm"
INSTALL_PREFIX="/opt/ldq-remote"
PKG_RELEASE="1"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) ARCH="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --tag) TAG="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --formats) FORMATS="$2"; shift 2 ;;
    --install-prefix) INSTALL_PREFIX="$2"; shift 2 ;;
    --release) PKG_RELEASE="$2"; shift 2 ;;
    --skip-cpp) SKIP_CPP="true"; shift ;;
    --prebuilt-bin-dir) PREBUILT_BIN_DIR="$2"; shift 2 ;;
    --bundle-libs) BUNDLE_LIBS="true"; shift ;;
    --no-bundle-libs) BUNDLE_LIBS="false"; shift ;;
    --max-glibc) MAX_GLIBC="$2"; shift 2 ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

case "$ARCH" in
  amd64|x86_64)
    GO_ARCH="amd64"
    DEB_ARCH="amd64"
    RPM_ARCH="x86_64"
    ;;
  arm64|aarch64)
    GO_ARCH="arm64"
    DEB_ARCH="arm64"
    RPM_ARCH="aarch64"
    ;;
  *)
    echo "Unsupported Linux arch: ${ARCH}" >&2
    exit 2
    ;;
esac

if [[ -z "$VERSION" ]]; then
  if [[ -f "${REPO_ROOT}/versions.json" ]]; then
    VERSION="$(node -e '
      const j = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
      process.stdout.write(String(j.linux || "0.1.0").trim().replace(/^v/, ""));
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
BUNDLE_NAME="ldq-remote-${TAG}-linux-${GO_ARCH}"
STAGE_DIR="${REPO_ROOT}/build/stage/linux-${GO_ARCH}/${BUNDLE_NAME}"
rm -rf "$STAGE_DIR"
mkdir -p "$STAGE_DIR/deploy"

echo "[linux-pkg] Packaging ${BUNDLE_NAME} (version=${VERSION}, arch=${GO_ARCH})"

if [[ -n "$PREBUILT_BIN_DIR" ]]; then
  for bin in ldq-remote ldq-remote-service ldq-term-host ldq-remote-streamer ldq-remote-viewer ldq-term-viewer ldq-privacy-curtain ldq-vdd-keeper; do
    if [[ ! -f "${PREBUILT_BIN_DIR}/${bin}" ]]; then
      echo "[linux-pkg] Missing prebuilt binary: ${PREBUILT_BIN_DIR}/${bin}" >&2
      exit 1
    fi
    install -m 0755 "${PREBUILT_BIN_DIR}/${bin}" "${STAGE_DIR}/${bin}"
  done
else
  echo "[linux-pkg] Building ldq-remote-service (linux/${GO_ARCH}, CGO_ENABLED=0)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -ldflags="-s -w -X com.ldq/ldq-tunnel.AppVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-remote-service" ./cmd/ldq-remote-service
  )

  echo "[linux-pkg] Building ldq-term-host (linux/${GO_ARCH}, CGO_ENABLED=0)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote-service"
    CGO_ENABLED=0 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -ldflags="-s -w -X main.daemonVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-term-host" ./cmd/ldq-term-host
  )

  echo "[linux-pkg] Building ldq-remote desktop console (linux/${GO_ARCH}, webkit2_41)..."
  (
    cd "${REPO_ROOT}/tools/ldq-remote"
    CGO_ENABLED=1 GOOS=linux GOARCH="$GO_ARCH" \
      go build -trimpath -tags "desktop,production,webkit2_41" \
      -ldflags="-s -w -X main.appVersion=${TAG}" \
      -o "${STAGE_DIR}/ldq-remote" .
  )

  if [[ "$SKIP_CPP" != "true" ]]; then
    echo "[linux-pkg] Building ldq-remote-streamer, ldq-remote-viewer & ldq-term-viewer (CMake Release)..."
    CMAKE_BUILD_DIR="${REPO_ROOT}/build/linux-${GO_ARCH}"
    cmake -S "${REPO_ROOT}/tools/ldq-remote-linux" -B "$CMAKE_BUILD_DIR" -DCMAKE_BUILD_TYPE=Release
    cmake --build "$CMAKE_BUILD_DIR" -j"$(nproc 2>/dev/null || echo 4)"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-remote-streamer" "${STAGE_DIR}/ldq-remote-streamer"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-remote-viewer" "${STAGE_DIR}/ldq-remote-viewer"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-term-viewer" "${STAGE_DIR}/ldq-term-viewer"
    install -m 0755 "${CMAKE_BUILD_DIR}/ldq-privacy-curtain" "${STAGE_DIR}/ldq-privacy-curtain"
    if [[ -f "${CMAKE_BUILD_DIR}/ldq-vdd-keeper" ]]; then
      install -m 0755 "${CMAKE_BUILD_DIR}/ldq-vdd-keeper" "${STAGE_DIR}/ldq-vdd-keeper"
    fi
  fi
fi

for doc in LICENSE THIRD_PARTY_NOTICES.md; do
  if [[ -f "${REPO_ROOT}/${doc}" ]]; then
    cp -f "${REPO_ROOT}/${doc}" "${STAGE_DIR}/${doc}"
  fi
done

if [[ -f "${REPO_ROOT}/tools/ldq-remote/frontend/icon.png" ]]; then
  cp -f "${REPO_ROOT}/tools/ldq-remote/frontend/icon.png" "${STAGE_DIR}/icon.png"
fi

if [[ -f "${REPO_ROOT}/docs/logo.svg" ]]; then
  cp -f "${REPO_ROOT}/docs/logo.svg" "${STAGE_DIR}/ldq-remote.svg"
fi

for icon_name in ldq-remote-viewer.png ldq-term-viewer.png; do
  if [[ -f "${REPO_ROOT}/tools/ldq-remote-linux/assets/${icon_name}" ]]; then
    cp -f "${REPO_ROOT}/tools/ldq-remote-linux/assets/${icon_name}" "${STAGE_DIR}/${icon_name}"
  fi
done

if [[ -d "${REPO_ROOT}/tools/ldq-remote-linux/gnome-extension/ldq-privacy-overlay@ldq.li" ]]; then
  mkdir -p "${STAGE_DIR}/deploy/gnome-extension"
  cp -a "${REPO_ROOT}/tools/ldq-remote-linux/gnome-extension/ldq-privacy-overlay@ldq.li" \
    "${STAGE_DIR}/deploy/gnome-extension/"
fi

if [[ -d "${REPO_ROOT}/tools/ldq-term-viewer/fonts" ]]; then
  mkdir -p "${STAGE_DIR}/fonts"
  cp -f "${REPO_ROOT}/tools/ldq-term-viewer/fonts/"* "${STAGE_DIR}/fonts/"
fi

cat > "${STAGE_DIR}/ldq-remote.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程
Comment=LDQ Remote Desktop Console
Exec=ldq-remote
Icon=ldq-remote
Terminal=false
Type=Application
Categories=Network;RemoteAccess;
StartupWMClass=ldq-remote
DESKTOP

cat > "${STAGE_DIR}/ldq-remote-viewer.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程串流
Comment=LDQ Remote Stream Viewer
Exec=ldq-remote-viewer
Icon=ldq-remote-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-remote-viewer
DESKTOP

cat > "${STAGE_DIR}/ldq-term-viewer.desktop" <<'DESKTOP'
[Desktop Entry]
Name=LDQ远程终端
Comment=LDQ Remote Terminal
Exec=ldq-term-viewer --local
Icon=ldq-term-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-term-viewer
DESKTOP

if [[ -d "${REPO_ROOT}/tools/ldq-remote-linux/deploy" ]]; then
  cp -f "${REPO_ROOT}/tools/ldq-remote-linux/deploy/"* "${STAGE_DIR}/deploy/"
  chmod 0755 "${STAGE_DIR}/deploy/"*.sh 2>/dev/null || true
fi

if [[ "$BUNDLE_LIBS" == "true" ]]; then
  FFMPEG_BINS=()
  for bin in ldq-remote-streamer ldq-remote-viewer; do
    if [[ -f "${STAGE_DIR}/${bin}" ]]; then
      FFMPEG_BINS+=("${STAGE_DIR}/${bin}")
    fi
  done

  if [[ ${#FFMPEG_BINS[@]} -gt 0 ]]; then
    if ! command -v patchelf >/dev/null 2>&1; then
      echo "[linux-pkg] Missing required tool: patchelf (install it or pass --no-bundle-libs)" >&2
      exit 1
    fi
    if ! command -v readelf >/dev/null 2>&1; then
      echo "[linux-pkg] Missing required tool: readelf (binutils)" >&2
      exit 1
    fi

    LIB_DIR="${STAGE_DIR}/lib"
    rm -rf "$LIB_DIR"
    mkdir -p "$LIB_DIR"

    echo "[linux-pkg] Bundling FFmpeg & codec shared libraries into lib/ with DT_RPATH=\$ORIGIN/lib..."
    python3 - "$LIB_DIR" "${FFMPEG_BINS[@]}" <<'PY'
import os
import re
import shutil
import subprocess
import sys

lib_dir = sys.argv[1]
bins = sys.argv[2:]

ROOT_PREFIXES = (
    "libavcodec.so.",
    "libavutil.so.",
    "libswscale.so.",
    "libswresample.so.",
)

# Keep core OS/libc/C++/GPU/display/GTK/WebKit/GLib/audio-bus/TLS libraries from the host distro.
EXCLUDE_PREFIXES = (
    "libc.so.", "libm.so.", "libpthread.so.", "libdl.so.", "librt.so.",
    "libresolv.so.", "libanl.so.", "libutil.so.", "libcrypt.so.",
    "libnss_", "libnsl.so.", "libgcc_s.so.", "libstdc++.so.", "ld-linux",
    "libGL", "libEGL", "libdrm", "libva", "libvdpau", "libvulkan", "libOpenCL", "libgbm",
    "libwayland", "libX", "libxcb", "libxkb",
    "libgtk", "libgdk", "libatk", "libpango", "libcairo", "librsvg",
    "libharfbuzz", "libfontconfig", "libfreetype", "libpixman", "libfribidi",
    "libgraphite", "libthai", "libdatrie", "libpng", "libjpeg",
    "libwebkit2gtk", "libjavascriptcoregtk", "libsoup",
    "libglib", "libgobject", "libgio", "libgmodule", "libpcre", "libffi",
    "libmount", "libblkid", "libselinux", "libz.so.", "liblzma", "libbz2",
    "libzstd", "liblz4", "libexpat", "libxml2", "libuuid",
    "libdbus", "libsystemd", "libudev", "libcap",
    "libpipewire", "libspa", "libpulse",
    "libssl", "libcrypto", "libgnutls", "libgcrypt", "libgpg-error",
    "libtasn1", "libp11-kit", "libnettle", "libhogweed",
)

def is_excluded(soname: str) -> bool:
    return any(soname.startswith(prefix) for prefix in EXCLUDE_PREFIXES)

def map_ldd(path: str) -> dict:
    out = subprocess.check_output(["ldd", path], text=True)
    mapping = {}
    for line in out.splitlines():
        if "=> not found" in line:
            raise RuntimeError(f"Unresolved dependency while scanning {path}: {line.strip()}")
        m = re.match(r"^\s*(\S+)\s+=>\s+(\S+)\s+\(", line)
        if m:
            mapping[m.group(1)] = m.group(2)
    return mapping

def read_needed(path: str) -> list:
    out = subprocess.check_output(["readelf", "-d", path], text=True, stderr=subprocess.DEVNULL)
    return re.findall(r"Shared library: \[([^\]]+)\]", out)

ldd_map = {}
queue = []
for bin_path in bins:
    m = map_ldd(bin_path)
    ldd_map.update(m)
    for soname in m:
        if any(soname.startswith(p) for p in ROOT_PREFIXES):
            queue.append(soname)

if not queue:
    raise RuntimeError(f"No FFmpeg shared libraries detected in {bins}")

seen = set()
copied = []
while queue:
    soname = queue.pop(0)
    if soname in seen or is_excluded(soname):
        continue
    seen.add(soname)
    src = ldd_map.get(soname)
    if not src:
        raise RuntimeError(f"Could not resolve path for {soname}")
    real_src = os.path.realpath(src)
    dst = os.path.join(lib_dir, soname)
    shutil.copy2(real_src, dst)
    os.chmod(dst, 0o755)
    copied.append(dst)
    for dep in read_needed(real_src):
        if not is_excluded(dep) and dep not in seen:
            queue.append(dep)

total_bytes = sum(os.path.getsize(p) for p in copied)
print(f"[linux-pkg] Bundled {len(copied)} libraries ({total_bytes / 1024 / 1024:.2f} MiB uncompressed):")
for p in sorted(copied):
    print(f"  - {os.path.basename(p)} ({os.path.getsize(p) / 1024 / 1024:.2f} MiB)")
PY

    for bin in "${FFMPEG_BINS[@]}"; do
      patchelf --force-rpath --set-rpath '$ORIGIN/lib' "$bin"
      rpath="$(readelf -d "$bin" | awk -F'[][]' '/\(RPATH\)/ {print $2}')"
      if [[ "$rpath" != '$ORIGIN/lib' ]]; then
        echo "[linux-pkg] Unexpected RPATH on ${bin}: ${rpath}" >&2
        exit 1
      fi
    done

    for so in "${LIB_DIR}"/*.so*; do
      [[ -f "$so" ]] || continue
      patchelf --force-rpath --set-rpath '$ORIGIN' "$so"
      rpath="$(readelf -d "$so" | awk -F'[][]' '/\(RPATH\)/ {print $2}')"
      if [[ "$rpath" != '$ORIGIN' ]]; then
        echo "[linux-pkg] Unexpected RPATH on ${so}: ${rpath}" >&2
        exit 1
      fi
    done
  fi
fi

if [[ -n "$MAX_GLIBC" && "$MAX_GLIBC" != "none" ]]; then
  echo "[linux-pkg] Verifying max GLIBC symbol version <= ${MAX_GLIBC}..."
  CHECK_FILES=()
  for bin in ldq-remote ldq-remote-service ldq-term-host ldq-remote-streamer ldq-remote-viewer ldq-term-viewer ldq-privacy-curtain ldq-vdd-keeper; do
    if [[ -f "${STAGE_DIR}/${bin}" ]]; then
      CHECK_FILES+=("${STAGE_DIR}/${bin}")
    fi
  done
  if [[ -d "${STAGE_DIR}/lib" ]]; then
    for so in "${STAGE_DIR}/lib"/*.so*; do
      [[ -f "$so" ]] && CHECK_FILES+=("$so")
    done
  fi

  python3 - "$MAX_GLIBC" "${CHECK_FILES[@]}" <<'PY'
import os
import re
import subprocess
import sys

def parse_ver(v: str):
    return tuple(int(p) for p in v.split("."))

max_allowed = sys.argv[1]
max_allowed_t = parse_ver(max_allowed)
failures = []

for path in sys.argv[2:]:
    res = subprocess.run(
        ["objdump", "-T", path],
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    )
    vers = re.findall(r"GLIBC_([0-9]+(?:\.[0-9]+)*)", res.stdout)
    if not vers:
        print(f"  - {os.path.basename(path)}: static/no GLIBC symvers")
        continue
    highest = max(set(vers), key=parse_ver)
    print(f"  - {os.path.basename(path)}: GLIBC_{highest}")
    if parse_ver(highest) > max_allowed_t:
        failures.append((path, highest))

if failures:
    print(f"[linux-pkg] ERROR: binaries/libs exceed max GLIBC {max_allowed}:", file=sys.stderr)
    for path, highest in failures:
        print(f"  {path}: GLIBC_{highest}", file=sys.stderr)
    sys.exit(1)
PY
fi

has_format() {
  local want="$1"
  local ifs_save="$IFS"
  IFS=','
  for item in $FORMATS; do
    item="$(echo "$item" | tr -d '[:space:]')"
    if [[ "$item" == "$want" ]]; then
      IFS="$ifs_save"
      return 0
    fi
  done
  IFS="$ifs_save"
  return 1
}

write_pkg_desktop_and_icons() {
  local pkg_root="$1"
  local prefix_rel="${INSTALL_PREFIX#/}"
  local dst_app="${pkg_root}/${prefix_rel}"

  mkdir -p "${pkg_root}/usr/bin"
  ln -sfn "ldq-remote-service" "${dst_app}/ldq"
  ln -sfn "${INSTALL_PREFIX}/ldq-remote-service" "${pkg_root}/usr/bin/ldq"

  mkdir -p "${pkg_root}/usr/share/applications"
  mkdir -p "${pkg_root}/usr/share/icons/hicolor/scalable/apps"
  mkdir -p "${pkg_root}/usr/share/icons/hicolor/512x512/apps"
  mkdir -p "${pkg_root}/usr/share/icons/hicolor/256x256/apps"
  mkdir -p "${pkg_root}/usr/share/icons/hicolor/64x64/apps"

  if [[ -f "${dst_app}/ldq-remote.svg" ]]; then
    install -m 0644 "${dst_app}/ldq-remote.svg" "${pkg_root}/usr/share/icons/hicolor/scalable/apps/ldq-remote.svg"
  fi
  if [[ -f "${dst_app}/icon.png" ]]; then
    install -m 0644 "${dst_app}/icon.png" "${pkg_root}/usr/share/icons/hicolor/64x64/apps/ldq-remote.png"
  fi
  if [[ -f "${dst_app}/ldq-remote-viewer.png" ]]; then
    install -m 0644 "${dst_app}/ldq-remote-viewer.png" "${pkg_root}/usr/share/icons/hicolor/512x512/apps/ldq-remote-viewer.png"
  fi
  if [[ -f "${dst_app}/ldq-term-viewer.png" ]]; then
    install -m 0644 "${dst_app}/ldq-term-viewer.png" "${pkg_root}/usr/share/icons/hicolor/256x256/apps/ldq-term-viewer.png"
  fi

  cat > "${pkg_root}/usr/share/applications/ldq-remote.desktop" <<DESKTOP
[Desktop Entry]
Name=LDQ远程
Comment=LDQ Remote Desktop Console
Exec=env WEBKIT_DISABLE_DMABUF_RENDERER=1 ${INSTALL_PREFIX}/ldq-remote
Icon=ldq-remote
Terminal=false
Type=Application
Categories=Network;RemoteAccess;
StartupWMClass=ldq-remote
DESKTOP
  cat > "${pkg_root}/usr/share/applications/ldq-remote-viewer.desktop" <<DESKTOP
[Desktop Entry]
Name=LDQ远程串流
Comment=LDQ Remote Stream Viewer
Exec=${INSTALL_PREFIX}/ldq-remote-viewer
Icon=ldq-remote-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-remote-viewer
DESKTOP
  cat > "${pkg_root}/usr/share/applications/ldq-term-viewer.desktop" <<DESKTOP
[Desktop Entry]
Name=LDQ远程终端
Comment=LDQ Remote Terminal
Exec=${INSTALL_PREFIX}/ldq-term-viewer --local
Icon=ldq-term-viewer
Terminal=false
Type=Application
NoDisplay=true
StartupWMClass=ldq-term-viewer
DESKTOP
  chmod 0644 "${pkg_root}/usr/share/applications/"*.desktop

  mkdir -p "${pkg_root}/usr/share/polkit-1/actions"
  cat > "${pkg_root}/usr/share/polkit-1/actions/com.ldq.remote.policy" <<POLKIT
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE policyconfig PUBLIC
 "-//freedesktop//DTD PolicyKit Policy Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/PolicyKit/1/policyconfig.dtd">
<policyconfig>
  <vendor>LDQ Remote</vendor>
  <vendor_url>https://github.com/LDQONJ/ldq-remote</vendor_url>
  <icon_name>ldq-remote</icon_name>
  <action id="com.ldq.remote.manage-service">
    <description>Manage LDQ Remote system background service</description>
    <description xml:lang="zh_CN">管理 LDQ 远程系统级后台服务</description>
    <message>Authentication is required to configure the LDQ Remote system service (enables pre-login and lock-screen remote access).</message>
    <message xml:lang="zh_CN">LDQ 远程需要管理员权限以配置系统级后台服务（支持开机未登录与锁屏界面远控）。</message>
    <defaults>
      <allow_any>auth_admin</allow_any>
      <allow_inactive>auth_admin</allow_inactive>
      <allow_active>auth_admin_keep</allow_active>
    </defaults>
    <annotate key="org.freedesktop.policykit.exec.path">${INSTALL_PREFIX}/ldq-remote-service</annotate>
    <annotate key="org.freedesktop.policykit.exec.allow_gui">false</annotate>
  </action>
</policyconfig>
POLKIT
  chmod 0644 "${pkg_root}/usr/share/polkit-1/actions/com.ldq.remote.policy"
}

emit_pkg_cutover_script() {
  cat <<'CUTOVER'
#!/bin/bash
set -u

INSTALL_DIR="__INSTALL_PREFIX__"

read_proc_env() {
  local pid="$1"
  local key="$2"
  tr '\0' '\n' <"/proc/$pid/environ" 2>/dev/null | awk -F= -v k="$key" '$1==k {sub(/^[^=]*=/,""); print; exit}' || true
}

read_proc_state_dir() {
  local pid="$1"
  local home="$2"
  local xdg="$3"
  local val=""
  val="$(tr '\0' '\n' <"/proc/$pid/cmdline" 2>/dev/null | awk '
    $0 ~ /^-+state-dir=/ {sub(/^-+state-dir=/,""); print; exit}
    prev==1 {print; exit}
    $0 ~ /^-+state-dir$/ {prev=1}
  ' || true)"
  if [ -n "$val" ]; then
    printf '%s\n' "$val"
    return 0
  fi
  if [ -n "$xdg" ]; then
    printf '%s/ldq-remote\n' "$xdg"
  elif [ -n "$home" ]; then
    printf '%s/.config/ldq-remote\n' "$home"
  fi
}

read_proc_unit() {
  local pid="$1"
  awk -F/ '/ldq-remote(-gui)?\.service$/ {print $NF; exit}' "/proc/$pid/cgroup" 2>/dev/null || true
}

run_as_user_env() {
  local target_uid="$1"
  local target_user="$2"
  shift 2
  if [ "$(id -u)" -eq "$target_uid" ]; then
    env "$@"
  elif command -v runuser >/dev/null 2>&1; then
    runuser -u "$target_user" -- env "$@"
  elif command -v su >/dev/null 2>&1; then
    local cmd=""
    local a
    for a in "$@"; do
      cmd="$cmd '$(printf "%s" "$a" | sed "s/'/'\\\\''/g")'"
    done
    su -s /bin/sh "$target_user" -c "env $cmd"
  else
    env "$@"
  fi
}

refresh_desktop_caches() {
  gtk-update-icon-cache -f -t /usr/share/icons/hicolor >/dev/null 2>&1 || true
  update-desktop-database /usr/share/applications >/dev/null 2>&1 || true
}

ensure_system_state_dirs() {
  local admin_grp=""
  local g
  for g in sudo wheel admin; do
    if getent group "$g" >/dev/null 2>&1; then
      admin_grp="$g"
      break
    fi
  done
  mkdir -p /var/lib/ldq-remote /var/log/ldq-remote >/dev/null 2>&1 || true
  if [ -n "$admin_grp" ]; then
    chown "root:${admin_grp}" /var/lib/ldq-remote /var/log/ldq-remote >/dev/null 2>&1 || true
  fi
  chmod 0751 /var/lib/ldq-remote >/dev/null 2>&1 || true
  chmod 0750 /var/log/ldq-remote >/dev/null 2>&1 || true
}

do_post_install_cutover() {
  refresh_desktop_caches
  ensure_system_state_dirs

  SVC_PIDS=()
  SVC_UIDS=()
  SVC_USERS=()
  SVC_HOMES=()
  SVC_XDGS=()
  SVC_RUNTIMES=()
  SVC_DBUS=()
  SVC_STATES=()
  SVC_UNITS=()
  SVC_CMDLINES=()

  GUI_PIDS=()
  GUI_UIDS=()
  GUI_USERS=()
  GUI_HOMES=()
  GUI_RUNTIMES=()
  GUI_DBUS=()
  GUI_UNITS=()
  GUI_MINIMIZED=()
  GUI_ENV_DISPLAY=()
  GUI_ENV_WAYLAND=()
  GUI_ENV_DESKTOP=()
  GUI_ENV_SESSION=()
  GUI_ENV_PULSE=()
  GUI_ENV_GDK=()
  GUI_ENV_SW=()
  GUI_ENV_WK=()
  GUI_ENV_XMOD=()
  GUI_ENV_QTIM=()

  for exe_link in /proc/[0-9]*/exe; do
    pid="${exe_link#/proc/}"
    pid="${pid%/exe}"
    exe="$(readlink "$exe_link" 2>/dev/null || true)"
    exe="${exe% (deleted)}"
    case "$exe" in
      "$INSTALL_DIR/ldq-remote-service")
        p_uid="$(stat -c '%u' "/proc/$pid" 2>/dev/null || echo "")"
        [ -z "$p_uid" ] && continue
        p_user="$(id -un "$p_uid" 2>/dev/null || echo "")"
        p_home="$(read_proc_env "$pid" HOME)"
        [ -z "$p_home" ] && p_home="$(getent passwd "$p_uid" | cut -d: -f6)"
        p_xdg="$(read_proc_env "$pid" XDG_CONFIG_HOME)"
        p_rt="$(read_proc_env "$pid" XDG_RUNTIME_DIR)"
        [ -z "$p_rt" ] && [ "$p_uid" -gt 0 ] && p_rt="/run/user/$p_uid"
        p_bus="$(read_proc_env "$pid" DBUS_SESSION_BUS_ADDRESS)"
        [ -z "$p_bus" ] && [ -n "$p_rt" ] && [ -S "$p_rt/bus" ] && p_bus="unix:path=$p_rt/bus"
        p_state="$(read_proc_state_dir "$pid" "$p_home" "$p_xdg")"
        p_unit="$(read_proc_unit "$pid")"
        p_cmd="$(tr '\0' '\n' <"/proc/$pid/cmdline" 2>/dev/null | sed 's/\x27/\x27\\\x27\x27/g' | awk '{printf "\x27%s\x27 ", $0}' || true)"
        SVC_PIDS+=("$pid")
        SVC_UIDS+=("$p_uid")
        SVC_USERS+=("$p_user")
        SVC_HOMES+=("$p_home")
        SVC_XDGS+=("$p_xdg")
        SVC_RUNTIMES+=("$p_rt")
        SVC_DBUS+=("$p_bus")
        SVC_STATES+=("$p_state")
        SVC_UNITS+=("$p_unit")
        SVC_CMDLINES+=("$p_cmd")
        ;;
      "$INSTALL_DIR/ldq-remote")
        p_uid="$(stat -c '%u' "/proc/$pid" 2>/dev/null || echo "")"
        [ -z "$p_uid" ] && continue
        p_user="$(id -un "$p_uid" 2>/dev/null || echo "")"
        p_home="$(read_proc_env "$pid" HOME)"
        [ -z "$p_home" ] && p_home="$(getent passwd "$p_uid" | cut -d: -f6)"
        p_rt="$(read_proc_env "$pid" XDG_RUNTIME_DIR)"
        [ -z "$p_rt" ] && [ "$p_uid" -gt 0 ] && p_rt="/run/user/$p_uid"
        p_bus="$(read_proc_env "$pid" DBUS_SESSION_BUS_ADDRESS)"
        [ -z "$p_bus" ] && [ -n "$p_rt" ] && [ -S "$p_rt/bus" ] && p_bus="unix:path=$p_rt/bus"
        p_unit="$(read_proc_unit "$pid")"
        p_min="0"
        if [ "${LDQ_UPDATE_GUI_PID:-}" = "$pid" ] && [ "${LDQ_UPDATE_WAS_MINIMIZED:-0}" = "1" ]; then
          p_min="1"
        elif tr '\0' '\n' <"/proc/$pid/cmdline" 2>/dev/null | grep -qxE -- '-+minimized'; then
          p_min="1"
        fi
        GUI_PIDS+=("$pid")
        GUI_UIDS+=("$p_uid")
        GUI_USERS+=("$p_user")
        GUI_HOMES+=("$p_home")
        GUI_RUNTIMES+=("$p_rt")
        GUI_DBUS+=("$p_bus")
        GUI_UNITS+=("$p_unit")
        GUI_MINIMIZED+=("$p_min")
        GUI_ENV_DISPLAY+=("$(read_proc_env "$pid" DISPLAY)")
        GUI_ENV_WAYLAND+=("$(read_proc_env "$pid" WAYLAND_DISPLAY)")
        GUI_ENV_DESKTOP+=("$(read_proc_env "$pid" XDG_CURRENT_DESKTOP)")
        GUI_ENV_SESSION+=("$(read_proc_env "$pid" XDG_SESSION_TYPE)")
        GUI_ENV_PULSE+=("$(read_proc_env "$pid" PULSE_SERVER)")
        GUI_ENV_GDK+=("$(read_proc_env "$pid" GDK_BACKEND)")
        GUI_ENV_SW+=("$(read_proc_env "$pid" LIBGL_ALWAYS_SOFTWARE)")
        GUI_ENV_WK+=("$(read_proc_env "$pid" WEBKIT_DISABLE_DMABUF_RENDERER)")
        GUI_ENV_XMOD+=("$(read_proc_env "$pid" XMODIFIERS)")
        GUI_ENV_QTIM+=("$(read_proc_env "$pid" QT_IM_MODULE)")
        ;;
    esac
  done

  # Best-effort enable GNOME Shell compositor privacy overlay extension for active desktop user(s).
  if [ -d "/usr/share/gnome-shell/extensions/ldq-privacy-overlay@ldq.li" ] && command -v gnome-extensions >/dev/null 2>&1; then
    for i in "${!SVC_PIDS[@]}"; do
      s_uid="${SVC_UIDS[$i]}"
      s_user="${SVC_USERS[$i]}"
      s_rt="${SVC_RUNTIMES[$i]}"
      s_bus="${SVC_DBUS[$i]}"
      if [ -n "$s_uid" ] && [ "$s_uid" -gt 0 ] && [ -n "$s_bus" ]; then
        run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" \
          gnome-extensions enable ldq-privacy-overlay@ldq.li </dev/null >/dev/null 2>&1 || true
      fi
    done
  fi

  # Inspect running ldq-vdd-keeper processes:
  # - Keep compatible active keepers (active=1, ver=1) alive with HOLD 20s so physical screens
  #   never flash desktop during live upgrades (and they auto-exit on release when exe is deleted).
  # - Automatically shut down idle (active=0), incompatible (ver!=1), or unresponsive keepers so
  #   users never have to run --shutdown manually.
  KEPT_KEEPER_PIDS=()
  STOP_KEEPER_PIDS=()
  for exe_link in /proc/[0-9]*/exe; do
    pid="${exe_link#/proc/}"
    pid="${pid%/exe}"
    exe="$(readlink "$exe_link" 2>/dev/null || true)"
    exe="${exe% (deleted)}"
    [ "$exe" = "$INSTALL_DIR/ldq-vdd-keeper" ] || continue
    k_uid="$(stat -c '%u' "/proc/$pid" 2>/dev/null || echo "")"
    k_user="$(id -un "$k_uid" 2>/dev/null || echo "")"
    k_rt="$(read_proc_env "$pid" XDG_RUNTIME_DIR)"
    [ -z "$k_rt" ] && [ -n "$k_uid" ] && [ "$k_uid" -gt 0 ] && k_rt="/run/user/$k_uid"
    k_status=""
    if [ -x "$INSTALL_DIR/ldq-vdd-keeper" ] && [ -n "$k_uid" ]; then
      k_status="$(run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$INSTALL_DIR/ldq-vdd-keeper" --status </dev/null 2>/dev/null || true)"
    fi
    if echo "$k_status" | grep -q "ver=1" && echo "$k_status" | grep -q "active=1"; then
      KEPT_KEEPER_PIDS+=("$pid")
      run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$INSTALL_DIR/ldq-vdd-keeper" --hold-ms 20000 </dev/null >/dev/null 2>&1 || true
    else
      if [ -x "$INSTALL_DIR/ldq-vdd-keeper" ] && [ -n "$k_uid" ]; then
        run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$INSTALL_DIR/ldq-vdd-keeper" --shutdown </dev/null >/dev/null 2>&1 || true
      fi
      STOP_KEEPER_PIDS+=("$pid")
    fi
  done

  # Notify active remote clients cleanly before restarting (cutover only starts after unpack finishes!).
  if [ -x "$INSTALL_DIR/ldq-remote-service" ]; then
    for i in "${!SVC_PIDS[@]}"; do
      s_uid="${SVC_UIDS[$i]}"
      s_user="${SVC_USERS[$i]}"
      s_home="${SVC_HOMES[$i]}"
      s_xdg="${SVC_XDGS[$i]}"
      s_rt="${SVC_RUNTIMES[$i]}"
      s_state="${SVC_STATES[$i]}"
      n_env=("HOME=$s_home")
      [ -n "$s_xdg" ] && n_env+=("XDG_CONFIG_HOME=$s_xdg")
      [ -n "$s_rt" ] && n_env+=("XDG_RUNTIME_DIR=$s_rt")
      if [ -n "$s_state" ]; then
        run_as_user_env "$s_uid" "$s_user" "${n_env[@]}" "$INSTALL_DIR/ldq-remote-service" service notify-updating -state-dir="$s_state" </dev/null >/dev/null 2>&1 || true
      else
        run_as_user_env "$s_uid" "$s_user" "${n_env[@]}" "$INSTALL_DIR/ldq-remote-service" service notify-updating </dev/null >/dev/null 2>&1 || true
      fi
    done
    [ "${#SVC_PIDS[@]}" -gt 0 ] && sleep 0.25
  fi

  # Keep ldq-term-host and kept active ldq-vdd-keeper (plus its child ldq-privacy-curtain) alive
  # so terminal sessions, Meta-0, and privacy curtains survive upgrade with zero desktop flash!
  STREAMER_PIDS=("${STOP_KEEPER_PIDS[@]}")
  for exe_link in /proc/[0-9]*/exe; do
    pid="${exe_link#/proc/}"
    pid="${pid%/exe}"
    exe="$(readlink "$exe_link" 2>/dev/null || true)"
    exe="${exe% (deleted)}"
    if [ "$exe" = "$INSTALL_DIR/ldq-remote-streamer" ]; then
      STREAMER_PIDS+=("$pid")
    elif [ "$exe" = "$INSTALL_DIR/ldq-privacy-curtain" ]; then
      ppid="$(awk '/^PPid:/ {print $2}' "/proc/$pid/status" 2>/dev/null || true)"
      keep_curtain=0
      for kpid in "${KEPT_KEEPER_PIDS[@]}"; do
        [ -n "$ppid" ] && [ "$ppid" = "$kpid" ] && keep_curtain=1 && break
      done
      if [ "$keep_curtain" = "0" ]; then
        STREAMER_PIDS+=("$pid")
      fi
    fi
  done
  for pid in "${STREAMER_PIDS[@]}"; do
    kill -TERM "$pid" >/dev/null 2>&1 || true
  done
  for _ in $(seq 1 12); do
    alive=0
    for pid in "${STREAMER_PIDS[@]}"; do
      kill -0 "$pid" 2>/dev/null && alive=1
    done
    [ "$alive" = "0" ] && break
    sleep 0.1
  done
  for pid in "${STREAMER_PIDS[@]}"; do
    kill -KILL "$pid" >/dev/null 2>&1 || true
  done

  # Restart ldq-remote-service immediately for fast stream recovery.
  for i in "${!SVC_PIDS[@]}"; do
    s_pid="${SVC_PIDS[$i]}"
    s_uid="${SVC_UIDS[$i]}"
    s_user="${SVC_USERS[$i]}"
    s_home="${SVC_HOMES[$i]}"
    s_xdg="${SVC_XDGS[$i]}"
    s_rt="${SVC_RUNTIMES[$i]}"
    s_bus="${SVC_DBUS[$i]}"
    s_unit="${SVC_UNITS[$i]}"
    if [ -n "$s_unit" ] && command -v systemctl >/dev/null 2>&1; then
      if [ "$s_uid" -eq 0 ]; then
        systemctl daemon-reload >/dev/null 2>&1 || true
        timeout 8 systemctl restart "$s_unit" </dev/null >/dev/null 2>&1 || true
      else
        run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" systemctl --user daemon-reload >/dev/null 2>&1 || true
        run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" timeout 8 systemctl --user restart "$s_unit" </dev/null >/dev/null 2>&1 || true
      fi
      # Briefly wait for the restarted service's status socket before relaunching GUI
      # so the console does not flash into "兼容模式" during live upgrades.
      s_state="${SVC_STATES[$i]}"
      s_sock=""
      if [ "$s_uid" -eq 0 ]; then
        s_sock="/run/ldq-remote/status.sock"
      elif [ -n "$s_state" ]; then
        s_sock="$s_state/run/status.sock"
      fi
      if [ -n "$s_sock" ]; then
        for _ in $(seq 1 30); do
          if [ "$s_uid" -eq 0 ]; then
            new_pid="$(systemctl show -p MainPID --value "$s_unit" 2>/dev/null || echo "")"
          else
            new_pid="$(run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" systemctl --user show -p MainPID --value "$s_unit" 2>/dev/null || echo "")"
          fi
          if [ -n "$new_pid" ] && [ "$new_pid" != "0" ] && [ "$new_pid" != "$s_pid" ] && [ -S "$s_sock" ]; then
            break
          fi
          sleep 0.1
        done
      fi
    else
      kill -TERM "$s_pid" >/dev/null 2>&1 || true
      for _ in $(seq 1 15); do
        kill -0 "$s_pid" 2>/dev/null || break
        sleep 0.1
      done
      kill -KILL "$s_pid" >/dev/null 2>&1 || true
      r_env=("HOME=$s_home")
      [ -n "$s_xdg" ] && r_env+=("XDG_CONFIG_HOME=$s_xdg")
      [ -n "$s_rt" ] && r_env+=("XDG_RUNTIME_DIR=$s_rt")
      [ -n "$s_bus" ] && r_env+=("DBUS_SESSION_BUS_ADDRESS=$s_bus")
      orig_cmd="${SVC_CMDLINES[$i]}"
      if [ -n "$orig_cmd" ]; then
        if [ "$(id -u)" -eq "$s_uid" ]; then
          eval "setsid -f env $(printf '%q ' "${r_env[@]}") $orig_cmd </dev/null >/dev/null 2>&1" || true
        elif command -v runuser >/dev/null 2>&1; then
          runuser -u "$s_user" -- sh -c "setsid -f env $(printf '%q ' "${r_env[@]}") $orig_cmd </dev/null >/dev/null 2>&1" || true
        fi
      fi
    fi
  done

  # Restart/relaunch GUI detached so package managers (Discover/GNOME Software/dpkg/rpm) never hang.
  for i in "${!GUI_PIDS[@]}"; do
    g_pid="${GUI_PIDS[$i]}"
    g_uid="${GUI_UIDS[$i]}"
    g_user="${GUI_USERS[$i]}"
    g_home="${GUI_HOMES[$i]}"
    g_rt="${GUI_RUNTIMES[$i]}"
    g_bus="${GUI_DBUS[$i]}"
    g_unit="${GUI_UNITS[$i]}"
    g_min="${GUI_MINIMIZED[$i]}"
    if [ -n "$g_unit" ] && command -v systemctl >/dev/null 2>&1; then
      if [ "$g_uid" -eq 0 ]; then
        timeout 8 systemctl restart "$g_unit" </dev/null >/dev/null 2>&1 || true
      else
        run_as_user_env "$g_uid" "$g_user" "XDG_RUNTIME_DIR=$g_rt" "DBUS_SESSION_BUS_ADDRESS=$g_bus" timeout 8 systemctl --user restart "$g_unit" </dev/null >/dev/null 2>&1 || true
      fi
    else
      kill -TERM "$g_pid" >/dev/null 2>&1 || true
      for _ in $(seq 1 15); do
        kill -0 "$g_pid" 2>/dev/null || break
        sleep 0.1
      done
      kill -KILL "$g_pid" >/dev/null 2>&1 || true
      g_env=("HOME=$g_home" "PATH=/usr/local/bin:/usr/bin:/bin")
      [ -n "$g_rt" ] && g_env+=("XDG_RUNTIME_DIR=$g_rt")
      [ -n "$g_bus" ] && g_env+=("DBUS_SESSION_BUS_ADDRESS=$g_bus")
      [ -n "${GUI_ENV_DISPLAY[$i]}" ] && g_env+=("DISPLAY=${GUI_ENV_DISPLAY[$i]}")
      [ -n "${GUI_ENV_WAYLAND[$i]}" ] && g_env+=("WAYLAND_DISPLAY=${GUI_ENV_WAYLAND[$i]}")
      [ -n "${GUI_ENV_DESKTOP[$i]}" ] && g_env+=("XDG_CURRENT_DESKTOP=${GUI_ENV_DESKTOP[$i]}")
      [ -n "${GUI_ENV_SESSION[$i]}" ] && g_env+=("XDG_SESSION_TYPE=${GUI_ENV_SESSION[$i]}")
      [ -n "${GUI_ENV_PULSE[$i]}" ] && g_env+=("PULSE_SERVER=${GUI_ENV_PULSE[$i]}")
      [ -n "${GUI_ENV_GDK[$i]}" ] && g_env+=("GDK_BACKEND=${GUI_ENV_GDK[$i]}")
      [ -n "${GUI_ENV_SW[$i]}" ] && g_env+=("LIBGL_ALWAYS_SOFTWARE=${GUI_ENV_SW[$i]}")
      [ -n "${GUI_ENV_WK[$i]}" ] && g_env+=("WEBKIT_DISABLE_DMABUF_RENDERER=${GUI_ENV_WK[$i]}")
      [ -n "${GUI_ENV_XMOD[$i]}" ] && g_env+=("XMODIFIERS=${GUI_ENV_XMOD[$i]}")
      [ -n "${GUI_ENV_QTIM[$i]}" ] && g_env+=("QT_IM_MODULE=${GUI_ENV_QTIM[$i]}")
      args=("$INSTALL_DIR/ldq-remote")
      [ "$g_min" = "1" ] && args+=("-minimized")
      if [ "$(id -u)" -eq "$g_uid" ]; then
        setsid -f env "${g_env[@]}" "${args[@]}" </dev/null >/dev/null 2>&1 || true
      elif command -v runuser >/dev/null 2>&1; then
        runuser -u "$g_user" -- setsid -f env "${g_env[@]}" "${args[@]}" </dev/null >/dev/null 2>&1 || true
      fi
    fi
  done
}

do_pre_remove_stop() {
  for exe_link in /proc/[0-9]*/exe; do
    pid="${exe_link#/proc/}"
    pid="${pid%/exe}"
    exe="$(readlink "$exe_link" 2>/dev/null || true)"
    exe="${exe% (deleted)}"
    case "$exe" in
      "$INSTALL_DIR/ldq-remote"|"$INSTALL_DIR/ldq-remote-service"|"$INSTALL_DIR/ldq-remote-streamer"|"$INSTALL_DIR/ldq-vdd-keeper"|"$INSTALL_DIR/ldq-privacy-curtain")
        p_uid="$(stat -c '%u' "/proc/$pid" 2>/dev/null || echo "")"
        p_user="$(id -un "$p_uid" 2>/dev/null || echo "")"
        p_rt="$(read_proc_env "$pid" XDG_RUNTIME_DIR)"
        [ -z "$p_rt" ] && [ -n "$p_uid" ] && [ "$p_uid" -gt 0 ] && p_rt="/run/user/$p_uid"
        p_bus="$(read_proc_env "$pid" DBUS_SESSION_BUS_ADDRESS)"
        [ -z "$p_bus" ] && [ -n "$p_rt" ] && [ -S "$p_rt/bus" ] && p_bus="unix:path=$p_rt/bus"
        p_unit="$(read_proc_unit "$pid")"
        if [ -n "$p_unit" ] && command -v systemctl >/dev/null 2>&1; then
          if [ "${p_uid:-1}" -eq 0 ]; then
            systemctl stop "$p_unit" >/dev/null 2>&1 || true
          else
            run_as_user_env "$p_uid" "$p_user" "XDG_RUNTIME_DIR=$p_rt" "DBUS_SESSION_BUS_ADDRESS=$p_bus" systemctl --user stop "$p_unit" >/dev/null 2>&1 || true
          fi
        fi
        if [ "$exe" = "$INSTALL_DIR/ldq-remote-service" ] && [ "${p_uid:-0}" -gt 0 ] && [ -n "$p_bus" ] && command -v gnome-extensions >/dev/null 2>&1; then
          run_as_user_env "$p_uid" "$p_user" "XDG_RUNTIME_DIR=$p_rt" "DBUS_SESSION_BUS_ADDRESS=$p_bus" \
            gnome-extensions disable ldq-privacy-overlay@ldq.li </dev/null >/dev/null 2>&1 || true
        fi
        kill -TERM "$pid" >/dev/null 2>&1 || true
        ;;
    esac
  done
}
CUTOVER
}

if has_format "tar.gz"; then
  TAR_OUT="${ABS_OUT_DIR}/${BUNDLE_NAME}-portable.tar.gz"
  rm -f "$TAR_OUT"
  tar -C "$(dirname "$STAGE_DIR")" -czf "$TAR_OUT" "$BUNDLE_NAME"
  echo "[linux-pkg] Created ${TAR_OUT}"
  ls -lh "$TAR_OUT"
fi

if has_format "deb"; then
  if ! command -v dpkg-deb >/dev/null 2>&1; then
    echo "[linux-pkg] Missing required tool for .deb: dpkg-deb" >&2
    exit 1
  fi
  DEB_ROOT="${REPO_ROOT}/build/deb-${GO_ARCH}/${BUNDLE_NAME}"
  DEB_OUT="${ABS_OUT_DIR}/${BUNDLE_NAME}.deb"
  rm -rf "$DEB_ROOT" "$DEB_OUT"
  prefix_rel="${INSTALL_PREFIX#/}"
  mkdir -p "${DEB_ROOT}/DEBIAN" "${DEB_ROOT}/${prefix_rel}"
  cp -a "${STAGE_DIR}/." "${DEB_ROOT}/${prefix_rel}/"
  printf 'deb\n' > "${DEB_ROOT}/${prefix_rel}/.ldq-pkg-manager"
  chmod 0644 "${DEB_ROOT}/${prefix_rel}/.ldq-pkg-manager"
  write_pkg_desktop_and_icons "$DEB_ROOT"
  if [[ -d "${STAGE_DIR}/deploy/gnome-extension/ldq-privacy-overlay@ldq.li" ]]; then
    mkdir -p "${DEB_ROOT}/usr/share/gnome-shell/extensions"
    cp -a "${STAGE_DIR}/deploy/gnome-extension/ldq-privacy-overlay@ldq.li" \
      "${DEB_ROOT}/usr/share/gnome-shell/extensions/"
    chmod 0755 "${DEB_ROOT}/usr/share/gnome-shell/extensions/ldq-privacy-overlay@ldq.li"
    chmod 0644 "${DEB_ROOT}/usr/share/gnome-shell/extensions/ldq-privacy-overlay@ldq.li/"*
  fi

  INSTALLED_KB="$(du -sk "${DEB_ROOT}/${prefix_rel}" | awk '{print $1}')"
  cat > "${DEB_ROOT}/DEBIAN/control" <<CONTROL
Package: ldq-remote
Version: ${VERSION}
Section: net
Priority: optional
Architecture: ${DEB_ARCH}
Installed-Size: ${INSTALLED_KB}
Maintainer: LDQ Remote <noreply@ldqio.com>
Depends: libc6 (>= 2.35), libgtk-3-0, libwebkit2gtk-4.1-0, libpulse0, libpipewire-0.3-0, libx11-6, libxext6, libxtst6, libxdamage1, libxfixes3, libxrandr2, libwayland-client0, libglib2.0-0, libva2, libvdpau1, libdrm2, librsvg2-2, ocl-icd-libopencl1 | libopencl1, libbz2-1.0, liblzma5, zlib1g, libstdc++6
Recommends: pkexec | policykit-1
Description: LDQ Remote Desktop Console, Service and Streamer
 Low-latency remote desktop console, background service, streamer,
 viewer and persistent remote terminal for Linux.
CONTROL

  {
    emit_pkg_cutover_script | sed "s|__INSTALL_PREFIX__|${INSTALL_PREFIX}|g"
    cat <<'POSTINST'

if [ "${1:-}" = "configure" ]; then
  do_post_install_cutover
fi
exit 0
POSTINST
  } > "${DEB_ROOT}/DEBIAN/postinst"
  chmod 0755 "${DEB_ROOT}/DEBIAN/postinst"

  {
    emit_pkg_cutover_script | sed "s|__INSTALL_PREFIX__|${INSTALL_PREFIX}|g"
    cat <<'PRERM'

# Never stop live services on upgrade; dpkg unpacks atomically and postinst performs graceful cutover.
if [ "${1:-}" = "remove" ]; then
  do_pre_remove_stop
fi
exit 0
PRERM
  } > "${DEB_ROOT}/DEBIAN/prerm"
  chmod 0755 "${DEB_ROOT}/DEBIAN/prerm"

  cat > "${DEB_ROOT}/DEBIAN/postrm" <<'POSTRM'
#!/bin/bash
set -u
if [ "${1:-}" = "remove" ] || [ "${1:-}" = "purge" ]; then
  gtk-update-icon-cache -f -t /usr/share/icons/hicolor >/dev/null 2>&1 || true
  update-desktop-database /usr/share/applications >/dev/null 2>&1 || true
fi
exit 0
POSTRM
  chmod 0755 "${DEB_ROOT}/DEBIAN/postrm"

  dpkg-deb --build --root-owner-group "$DEB_ROOT" "$DEB_OUT"
  echo "[linux-pkg] Created ${DEB_OUT}"
  ls -lh "$DEB_OUT"
fi

if has_format "rpm"; then
  if ! command -v rpmbuild >/dev/null 2>&1; then
    echo "[linux-pkg] Missing required tool for .rpm: rpmbuild" >&2
    exit 1
  fi
  RPM_TOP="${REPO_ROOT}/build/rpm-${GO_ARCH}"
  RPM_OUT="${ABS_OUT_DIR}/${BUNDLE_NAME}.rpm"
  RPM_VER="${VERSION//-/.}"
  rm -rf "$RPM_TOP" "$RPM_OUT"
  mkdir -p "${RPM_TOP}"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS}

  RPM_PAYLOAD="${RPM_TOP}/payload"
  prefix_rel="${INSTALL_PREFIX#/}"
  mkdir -p "${RPM_PAYLOAD}/${prefix_rel}"
  cp -a "${STAGE_DIR}/." "${RPM_PAYLOAD}/${prefix_rel}/"
  printf 'rpm\n' > "${RPM_PAYLOAD}/${prefix_rel}/.ldq-pkg-manager"
  chmod 0644 "${RPM_PAYLOAD}/${prefix_rel}/.ldq-pkg-manager"
  write_pkg_desktop_and_icons "$RPM_PAYLOAD"

  RPM_CUTOVER_FILE="${RPM_TOP}/SOURCES/cutover.sh"
  emit_pkg_cutover_script | sed "s|__INSTALL_PREFIX__|${INSTALL_PREFIX}|g" > "$RPM_CUTOVER_FILE"
  chmod 0755 "$RPM_CUTOVER_FILE"

  RPM_SPEC="${RPM_TOP}/SPECS/ldq-remote.spec"
  cat > "$RPM_SPEC" <<SPEC
%global _build_id_links none
%global __brp_strip %{nil}
%global __brp_strip_comment_note %{nil}
%global __brp_strip_static_archive %{nil}
%global __brp_check_rpaths %{nil}
%global __os_install_post %{nil}

Name:           ldq-remote
Version:        ${RPM_VER}
Release:        ${PKG_RELEASE}
Summary:        LDQ Remote Desktop Console, Service and Streamer
License:        GPL-3.0-only
BuildArch:      ${RPM_ARCH}
AutoReqProv:    no
Requires:       libgtk-3.so.0()(64bit)
Requires:       libwebkit2gtk-4.1.so.0()(64bit)
Requires:       libpulse-simple.so.0()(64bit)
Requires:       libpipewire-0.3.so.0()(64bit)
Requires:       libX11.so.6()(64bit)
Requires:       libXext.so.6()(64bit)
Requires:       libXtst.so.6()(64bit)
Requires:       libXdamage.so.1()(64bit)
Requires:       libXfixes.so.3()(64bit)
Requires:       libXrandr.so.2()(64bit)
Requires:       libwayland-client.so.0()(64bit)
Requires:       libglib-2.0.so.0()(64bit)
Requires:       libva.so.2()(64bit)
Requires:       libvdpau.so.1()(64bit)
Requires:       libdrm.so.2()(64bit)
Requires:       librsvg-2.so.2()(64bit)
Requires:       libstdc++.so.6()(64bit)

%description
Low-latency remote desktop console, background service, streamer,
viewer and persistent remote terminal for Linux.

%install
mkdir -p %{buildroot}
cp -a "${RPM_PAYLOAD}/." %{buildroot}/

%files
${INSTALL_PREFIX}
/usr/bin/ldq
/usr/share/applications/ldq-remote.desktop
/usr/share/applications/ldq-remote-viewer.desktop
/usr/share/applications/ldq-term-viewer.desktop
/usr/share/icons/hicolor/scalable/apps/ldq-remote.svg
/usr/share/icons/hicolor/64x64/apps/ldq-remote.png
/usr/share/icons/hicolor/512x512/apps/ldq-remote-viewer.png
/usr/share/icons/hicolor/256x256/apps/ldq-term-viewer.png
/usr/share/polkit-1/actions/com.ldq.remote.policy

%preun -p /bin/bash
# Never stop live services on upgrade (\$1 >= 1); posttrans handles graceful cutover.
if [ "\$1" -eq 0 ]; then
$(tail -n +2 "$RPM_CUTOVER_FILE")
  do_pre_remove_stop
fi
exit 0

%posttrans -p /bin/bash
$(tail -n +2 "$RPM_CUTOVER_FILE")
do_post_install_cutover
exit 0

%postun -p /bin/bash
if [ "\$1" -eq 0 ]; then
  gtk-update-icon-cache -f -t /usr/share/icons/hicolor >/dev/null 2>&1 || true
  update-desktop-database /usr/share/applications >/dev/null 2>&1 || true
fi
exit 0
SPEC

  rpmbuild --define "_topdir ${RPM_TOP}" -bb "$RPM_SPEC"
  BUILT_RPM="$(find "${RPM_TOP}/RPMS" -name '*.rpm' -type f | head -n 1)"
  if [[ -z "$BUILT_RPM" || ! -f "$BUILT_RPM" ]]; then
    echo "[linux-pkg] Failed to locate built RPM under ${RPM_TOP}/RPMS" >&2
    exit 1
  fi
  cp -f "$BUILT_RPM" "$RPM_OUT"
  echo "[linux-pkg] Created ${RPM_OUT}"
  ls -lh "$RPM_OUT"
fi
