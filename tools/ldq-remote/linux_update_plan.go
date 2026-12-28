package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	linuxPkgMarkerFileName = ".ldq-pkg-manager"
)

func classifyLinuxUpdatePackage(path string) string {
	lower := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.HasSuffix(lower, ".deb"):
		return "deb"
	case strings.HasSuffix(lower, ".rpm"):
		return "rpm"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return "tar.gz"
	default:
		return ""
	}
}

func detectLinuxPackageFormat(exePath string) string {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "portable"
	}
	dir := filepath.Dir(trimmed)
	raw, err := os.ReadFile(filepath.Join(dir, linuxPkgMarkerFileName))
	if err != nil {
		return "portable"
	}
	switch strings.ToLower(strings.TrimSpace(string(raw))) {
	case "deb":
		return "deb"
	case "rpm":
		return "rpm"
	default:
		return "portable"
	}
}

type linuxUpdatePlan struct {
	PkgKind      string // "tar.gz" | "deb" | "rpm"
	PkgPath      string
	CleanupDir   string
	TargetDir    string // directory containing ldq-remote (e.g. /opt/ldq-remote or /opt/ldq-remote-test)
	AppPID       int
	ConsoleUID   int
	ConsoleUser  string
	ConsoleHome  string
	WasMinimized bool
	NeedsAdmin   bool
	LogPath      string
}

func shouldRequireAdminForLinuxUpdate(
	pkgKind string,
	currentEUID int,
	hasSystemUnit bool,
	targetDirWritable bool,
) bool {
	if currentEUID == 0 {
		return false
	}
	if pkgKind == "deb" || pkgKind == "rpm" || hasSystemUnit {
		return true
	}
	return !targetDirWritable
}

func buildLinuxAdminBootstrapScript(scriptPath, logPath string) string {
	cleanLog := strings.TrimSpace(logPath)
	if cleanLog == "" {
		cleanLog = "/var/log/ldq-remote-update.log"
	}
	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	b.WriteString("set -euo pipefail\n")
	b.WriteString("SRC_SCRIPT=" + shellSingleQuote(scriptPath) + "\n")
	b.WriteString("LOG_FILE=" + shellSingleQuote(cleanLog) + "\n")
	b.WriteString(`UPD_ROOT="/var/tmp/ldq-remote-upd-$$"
DST_SCRIPT="$UPD_ROOT/run-update.sh"
mkdir -p "$UPD_ROOT" "$(dirname "$LOG_FILE")"
chmod 700 "$UPD_ROOT"
cp -f "$SRC_SCRIPT" "$DST_SCRIPT"
chmod 755 "$DST_SCRIPT"
# Detach from pkexec/GUI process tree so terminating the live GUI never aborts cutover.
if [ -d /run/systemd/system ] && command -v systemd-run >/dev/null 2>&1; then
  UNIT_NAME="ldq-remote-self-update-$$"
  if systemd-run --unit="$UNIT_NAME" --collect --quiet /bin/bash "$DST_SCRIPT" >>"$LOG_FILE" 2>&1; then
    exit 0
  fi
fi
setsid -f /bin/bash "$DST_SCRIPT" </dev/null >>"$LOG_FILE" 2>&1 || /bin/bash "$DST_SCRIPT" </dev/null >>"$LOG_FILE" 2>&1 &
exit 0
`)
	return b.String()
}

func buildLinuxSelfUpdateScript(plan linuxUpdatePlan, workDir string) string {
	minimizedFlag := "0"
	if plan.WasMinimized {
		minimizedFlag = "1"
	}
	uidStr := ""
	if plan.ConsoleUID > 0 {
		uidStr = strconv.Itoa(plan.ConsoleUID)
	}
	logPath := strings.TrimSpace(plan.LogPath)
	if logPath == "" {
		logPath = filepath.Join(workDir, "update.log")
	}

	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	b.WriteString("set -u\n\n")
	b.WriteString("PKG_KIND=" + shellSingleQuote(plan.PkgKind) + "\n")
	b.WriteString("PKG_PATH=" + shellSingleQuote(plan.PkgPath) + "\n")
	b.WriteString("CLEANUP_DIR=" + shellSingleQuote(plan.CleanupDir) + "\n")
	b.WriteString("WORK_DIR=" + shellSingleQuote(workDir) + "\n")
	b.WriteString("TARGET_DIR=" + shellSingleQuote(filepath.Clean(plan.TargetDir)) + "\n")
	b.WriteString("APP_PID=" + strconv.Itoa(plan.AppPID) + "\n")
	b.WriteString("CONSOLE_UID=" + shellSingleQuote(uidStr) + "\n")
	b.WriteString("CONSOLE_USER=" + shellSingleQuote(plan.ConsoleUser) + "\n")
	b.WriteString("CONSOLE_HOME=" + shellSingleQuote(plan.ConsoleHome) + "\n")
	b.WriteString("WAS_MINIMIZED=" + shellSingleQuote(minimizedFlag) + "\n")
	b.WriteString("LOG_FILE=" + shellSingleQuote(logPath) + "\n\n")

	b.WriteString(`mkdir -p "$(dirname "$LOG_FILE")" 2>/dev/null || true
exec >>"$LOG_FILE" 2>&1
echo "=== $(date '+%Y-%m-%d %H:%M:%S') ldq-remote Linux self-update start kind=$PKG_KIND target=$TARGET_DIR ==="

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
STAGE_WORK="$WORK_DIR"
if [ "$(id -u)" -eq 0 ]; then
  STAGE_WORK="/var/tmp/ldq-remote-upd-run.$$"
  rm -rf "$STAGE_WORK"
  mkdir -p "$STAGE_WORK"
  chmod 700 "$STAGE_WORK"
fi
EXTRACT_DIR="$STAGE_WORK/extract"
SELF_UPD_DIR="$SCRIPT_DIR"

cleanup() {
  if [ -n "${STAGE_WORK:-}" ] && [ "$STAGE_WORK" != "/" ] && [ "$STAGE_WORK" != "$WORK_DIR" ]; then
    rm -rf "$STAGE_WORK" >/dev/null 2>&1 || true
  fi
  if [ -n "${WORK_DIR:-}" ] && [ "$WORK_DIR" != "/" ]; then
    rm -rf "$WORK_DIR" >/dev/null 2>&1 || true
  fi
  if [ -n "${CLEANUP_DIR:-}" ] && [ "$CLEANUP_DIR" != "/" ]; then
    rm -rf "$CLEANUP_DIR" >/dev/null 2>&1 || true
  fi
  case "$SELF_UPD_DIR" in
    /var/tmp/ldq-remote-upd-*)
      rm -rf "$SELF_UPD_DIR" >/dev/null 2>&1 || true
      ;;
  esac
}
trap cleanup EXIT

find_payload_dir() {
  local base="$1"
  if [ -f "$base/ldq-remote" ] && [ -f "$base/ldq-remote-service" ]; then
    printf '%s\n' "$base"
    return 0
  fi
  local found
  found="$(find "$base" -maxdepth 3 -type f -name 'ldq-remote-service' 2>/dev/null | head -n 1 || true)"
  if [ -n "$found" ]; then
    local d
    d="$(dirname "$found")"
    if [ -f "$d/ldq-remote" ]; then
      printf '%s\n' "$d"
      return 0
    fi
  fi
  return 1
}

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
  awk -F/ '
    /ldq-remote(-gui)?\.service$/ {print $NF; exit}
  ' "/proc/$pid/cgroup" 2>/dev/null || true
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

# 1) Stage and verify payload BEFORE sending notify-updating or stopping any live service.
EFFECTIVE_PKG="$PKG_PATH"
if [ "$STAGE_WORK" != "$WORK_DIR" ] && [ -f "$PKG_PATH" ]; then
  EFFECTIVE_PKG="$STAGE_WORK/$(basename "$PKG_PATH")"
  if ! cp -f "$PKG_PATH" "$EFFECTIVE_PKG"; then
    echo "ERROR: failed copying update payload from $PKG_PATH to $EFFECTIVE_PKG"
    exit 1
  fi
fi

case "$PKG_KIND" in
  deb)
    if ! dpkg-deb -I "$EFFECTIVE_PKG" >/dev/null 2>&1; then
      echo "ERROR: invalid deb package: $EFFECTIVE_PKG"
      exit 1
    fi
    echo "=== $(date '+%Y-%m-%d %H:%M:%S') deb verified, installing (cutover deferred to postinst) ==="
    export DEBIAN_FRONTEND=noninteractive
    export LDQ_UPDATE_WAS_MINIMIZED="$WAS_MINIMIZED"
    export LDQ_UPDATE_GUI_PID="$APP_PID"
    if ! dpkg -i "$EFFECTIVE_PKG"; then
      if command -v apt-get >/dev/null 2>&1; then
        echo "WARN: dpkg -i returned non-zero, attempting apt-get install -f -y"
        apt-get install -f -y --no-install-recommends || {
          echo "ERROR: deb installation failed"
          exit 1
        }
      else
        echo "ERROR: deb installation failed"
        exit 1
      fi
    fi
    echo "=== $(date '+%Y-%m-%d %H:%M:%S') deb self-update completed ==="
    exit 0
    ;;
  rpm)
    if ! rpm -K --nosignature "$EFFECTIVE_PKG" >/dev/null 2>&1; then
      echo "ERROR: invalid rpm package: $EFFECTIVE_PKG"
      exit 1
    fi
    echo "=== $(date '+%Y-%m-%d %H:%M:%S') rpm verified, installing (cutover deferred to posttrans) ==="
    export LDQ_UPDATE_WAS_MINIMIZED="$WAS_MINIMIZED"
    export LDQ_UPDATE_GUI_PID="$APP_PID"
    if ! rpm -Uvh --replacepkgs "$EFFECTIVE_PKG"; then
      if command -v dnf >/dev/null 2>&1; then
        echo "WARN: rpm -Uvh returned non-zero, attempting dnf install -y"
        dnf install -y --setopt=install_weak_deps=False "$EFFECTIVE_PKG" || {
          echo "ERROR: rpm installation failed"
          exit 1
        }
      else
        echo "ERROR: rpm installation failed"
        exit 1
      fi
    fi
    echo "=== $(date '+%Y-%m-%d %H:%M:%S') rpm self-update completed ==="
    exit 0
    ;;
  tar.gz)
    mkdir -p "$EXTRACT_DIR"
    if ! tar -xzf "$EFFECTIVE_PKG" -C "$EXTRACT_DIR"; then
      echo "ERROR: failed extracting tar.gz $EFFECTIVE_PKG"
      exit 1
    fi
    PAYLOAD_DIR="$(find_payload_dir "$EXTRACT_DIR" || true)"
    if [ -z "$PAYLOAD_DIR" ]; then
      echo "ERROR: tar.gz payload missing ldq-remote or ldq-remote-service"
      exit 1
    fi
    chmod 0755 "$PAYLOAD_DIR/ldq-remote" "$PAYLOAD_DIR/ldq-remote-service" "$PAYLOAD_DIR/ldq-term-host" \
      "$PAYLOAD_DIR/ldq-remote-streamer" "$PAYLOAD_DIR/ldq-remote-viewer" "$PAYLOAD_DIR/ldq-term-viewer" \
      "$PAYLOAD_DIR/ldq-privacy-curtain" "$PAYLOAD_DIR/ldq-vdd-keeper" 2>/dev/null || true
    if [ -d "$PAYLOAD_DIR/lib" ]; then
      chmod 0755 "$PAYLOAD_DIR/lib/"*.so* 2>/dev/null || true
    fi
    ;;
  *)
    echo "ERROR: unsupported Linux package kind: $PKG_KIND"
    exit 1
    ;;
esac

# 2) Snapshot running service & GUI instances inside TARGET_DIR while still online.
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

for exe_link in /proc/[0-9]*/exe; do
  pid="${exe_link#/proc/}"
  pid="${pid%/exe}"
  exe="$(readlink -f "$exe_link" 2>/dev/null || true)"
  exe="${exe% (deleted)}"
  if [ "$exe" = "$TARGET_DIR/ldq-remote-service" ]; then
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
  fi
done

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
  exe="$(readlink -f "$exe_link" 2>/dev/null || true)"
  exe="${exe% (deleted)}"
  if [ "$exe" = "$TARGET_DIR/ldq-remote" ] || [ "$pid" = "$APP_PID" ]; then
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
    p_min="$WAS_MINIMIZED"
    if [ "$pid" != "$APP_PID" ]; then
      if tr '\0' '\n' <"/proc/$pid/cmdline" 2>/dev/null | grep -qxE -- '-+minimized'; then
        p_min="1"
      else
        p_min="0"
      fi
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
  fi
done

# 3) Notify active controllers cleanly BEFORE stopping services (stage is ready!).
echo "=== $(date '+%Y-%m-%d %H:%M:%S') stage ready, notifying active controllers ==="
NOTIFY_BIN="$PAYLOAD_DIR/ldq-remote-service"
KEPT_KEEPER_PIDS=()
STOP_KEEPER_PIDS=()
for exe_link in /proc/[0-9]*/exe; do
  pid="${exe_link#/proc/}"
  pid="${pid%/exe}"
  exe="$(readlink -f "$exe_link" 2>/dev/null || true)"
  exe="${exe% (deleted)}"
  if [ "$exe" = "$TARGET_DIR/ldq-vdd-keeper" ]; then
    k_uid="$(stat -c '%u' "/proc/$pid" 2>/dev/null || echo "")"
    k_user="$(id -un "$k_uid" 2>/dev/null || echo "")"
    k_rt="$(read_proc_env "$pid" XDG_RUNTIME_DIR)"
    [ -z "$k_rt" ] && [ -n "$k_uid" ] && [ "$k_uid" -gt 0 ] && k_rt="/run/user/$k_uid"
    k_status=""
    if [ -x "$PAYLOAD_DIR/ldq-vdd-keeper" ] && [ -n "$k_uid" ]; then
      k_status="$(run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$PAYLOAD_DIR/ldq-vdd-keeper" --status </dev/null 2>/dev/null || true)"
    fi
    if echo "$k_status" | grep -q "ver=1" && echo "$k_status" | grep -q "active=1"; then
      KEPT_KEEPER_PIDS+=("$pid")
      run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$PAYLOAD_DIR/ldq-vdd-keeper" --hold-ms 20000 </dev/null >/dev/null 2>&1 || true
    else
      if [ -x "$PAYLOAD_DIR/ldq-vdd-keeper" ] && [ -n "$k_uid" ]; then
        run_as_user_env "$k_uid" "$k_user" "XDG_RUNTIME_DIR=$k_rt" "$PAYLOAD_DIR/ldq-vdd-keeper" --shutdown </dev/null >/dev/null 2>&1 || true
      fi
      STOP_KEEPER_PIDS+=("$pid")
    fi
  fi
done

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
    run_as_user_env "$s_uid" "$s_user" "${n_env[@]}" "$NOTIFY_BIN" service notify-updating -state-dir="$s_state" >/dev/null 2>&1 || true
  else
    run_as_user_env "$s_uid" "$s_user" "${n_env[@]}" "$NOTIFY_BIN" service notify-updating >/dev/null 2>&1 || true
  fi
done
if [ "${#SVC_PIDS[@]}" -gt 0 ]; then
  sleep 0.25
fi

# 4) Stop GUI and service units/processes; KEEP ldq-term-host and ldq-vdd-keeper alive so
# terminal sessions, Meta-0, and privacy curtains survive upgrade!
for i in "${!GUI_PIDS[@]}"; do
  g_unit="${GUI_UNITS[$i]}"
  g_uid="${GUI_UIDS[$i]}"
  g_user="${GUI_USERS[$i]}"
  g_rt="${GUI_RUNTIMES[$i]}"
  g_bus="${GUI_DBUS[$i]}"
  if [ -n "$g_unit" ] && command -v systemctl >/dev/null 2>&1; then
    if [ "$g_uid" -eq 0 ]; then
      systemctl stop "$g_unit" >/dev/null 2>&1 || true
    else
      run_as_user_env "$g_uid" "$g_user" "XDG_RUNTIME_DIR=$g_rt" "DBUS_SESSION_BUS_ADDRESS=$g_bus" systemctl --user stop "$g_unit" >/dev/null 2>&1 || true
    fi
  fi
done

for pid in "${GUI_PIDS[@]}"; do
  kill -TERM "$pid" >/dev/null 2>&1 || true
done
for _ in $(seq 1 15); do
  alive=0
  for pid in "${GUI_PIDS[@]}"; do
    kill -0 "$pid" 2>/dev/null && alive=1
  done
  [ "$alive" = "0" ] && break
  sleep 0.1
done
for pid in "${GUI_PIDS[@]}"; do
  kill -KILL "$pid" >/dev/null 2>&1 || true
done

for i in "${!SVC_PIDS[@]}"; do
  s_unit="${SVC_UNITS[$i]}"
  s_uid="${SVC_UIDS[$i]}"
  s_user="${SVC_USERS[$i]}"
  s_rt="${SVC_RUNTIMES[$i]}"
  s_bus="${SVC_DBUS[$i]}"
  if [ -n "$s_unit" ] && command -v systemctl >/dev/null 2>&1; then
    if [ "$s_uid" -eq 0 ]; then
      systemctl stop "$s_unit" >/dev/null 2>&1 || true
    else
      run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" systemctl --user stop "$s_unit" >/dev/null 2>&1 || true
    fi
  fi
done

STREAMER_PIDS=("${STOP_KEEPER_PIDS[@]}")
for exe_link in /proc/[0-9]*/exe; do
  pid="${exe_link#/proc/}"
  pid="${pid%/exe}"
  exe="$(readlink -f "$exe_link" 2>/dev/null || true)"
  exe="${exe% (deleted)}"
  if [ "$exe" = "$TARGET_DIR/ldq-remote-streamer" ]; then
    STREAMER_PIDS+=("$pid")
  fi
done

for pid in "${STREAMER_PIDS[@]}" "${SVC_PIDS[@]}"; do
  kill -TERM "$pid" >/dev/null 2>&1 || true
done
for _ in $(seq 1 15); do
  alive=0
  for pid in "${STREAMER_PIDS[@]}" "${SVC_PIDS[@]}"; do
    kill -0 "$pid" 2>/dev/null && alive=1
  done
  [ "$alive" = "0" ] && break
  sleep 0.1
done
for pid in "${STREAMER_PIDS[@]}" "${SVC_PIDS[@]}"; do
  kill -KILL "$pid" >/dev/null 2>&1 || true
done
echo "=== $(date '+%Y-%m-%d %H:%M:%S') live processes stopped ==="

# 5) Atomically swap TARGET_DIR with backup rollback (preserving ownership & mode).
PARENT_DIR="$(dirname "$TARGET_DIR")"
OLD_OWNER="$(stat -c '%u:%g' "$TARGET_DIR" 2>/dev/null || echo "")"
OLD_MODE="$(stat -c '%a' "$TARGET_DIR" 2>/dev/null || echo "755")"
NEW_IN_PLACE="${TARGET_DIR}.updating.$$"
BACKUP_DIR="${TARGET_DIR}.bak.$$"
rm -rf "$NEW_IN_PLACE" "$BACKUP_DIR"

if ! cp -a "$PAYLOAD_DIR" "$NEW_IN_PLACE"; then
  echo "ERROR: failed staging new dir $NEW_IN_PLACE"
  rm -rf "$NEW_IN_PLACE"
  # Restart old services so host stays reachable!
  goto_restart=1
else
  goto_restart=0
  if [ "$(id -u)" -eq 0 ] && [ -n "$OLD_OWNER" ]; then
    chown -R "$OLD_OWNER" "$NEW_IN_PLACE" >/dev/null 2>&1 || true
  fi
  chmod "$OLD_MODE" "$NEW_IN_PLACE" >/dev/null 2>&1 || true

  if [ ! -L "$TARGET_DIR" ] && mv "$TARGET_DIR" "$BACKUP_DIR"; then
    if mv "$NEW_IN_PLACE" "$TARGET_DIR"; then
      rm -rf "$BACKUP_DIR" >/dev/null 2>&1 || true
      echo "=== $(date '+%Y-%m-%d %H:%M:%S') atomic directory swap succeeded ==="
    else
      echo "ERROR: swap failed; rolling back $BACKUP_DIR -> $TARGET_DIR"
      mv "$BACKUP_DIR" "$TARGET_DIR" >/dev/null 2>&1 || true
      rm -rf "$NEW_IN_PLACE" >/dev/null 2>&1 || true
    fi
  else
    # Fallback for symlinks or mountpoints where renaming TARGET_DIR itself is not possible.
    echo "WARN: directory rename unavailable, falling back to in-place atomic file replacement"
    rm -rf "$NEW_IN_PLACE" >/dev/null 2>&1 || true
    for sub in lib fonts deploy; do
      if [ -d "$PAYLOAD_DIR/$sub" ]; then
        rm -rf "$TARGET_DIR/${sub}.new.$$" "$TARGET_DIR/${sub}.old.$$"
        cp -a "$PAYLOAD_DIR/$sub" "$TARGET_DIR/${sub}.new.$$"
        [ "$(id -u)" -eq 0 ] && [ -n "$OLD_OWNER" ] && chown -R "$OLD_OWNER" "$TARGET_DIR/${sub}.new.$$" >/dev/null 2>&1 || true
        [ -d "$TARGET_DIR/$sub" ] && mv "$TARGET_DIR/$sub" "$TARGET_DIR/${sub}.old.$$" >/dev/null 2>&1 || true
        mv "$TARGET_DIR/${sub}.new.$$" "$TARGET_DIR/$sub"
        rm -rf "$TARGET_DIR/${sub}.old.$$" >/dev/null 2>&1 || true
      fi
    done
    # If switching from bundled to unbundled build, drop stale lib/ so RPATH won't pick old FFmpeg.
    if [ ! -d "$PAYLOAD_DIR/lib" ] && [ -d "$TARGET_DIR/lib" ]; then
      rm -rf "$TARGET_DIR/lib"
    fi
    for f in "$PAYLOAD_DIR"/*; do
      [ -f "$f" ] || continue
      bn="$(basename "$f")"
      tmpf="$TARGET_DIR/.${bn}.new.$$"
      cp -a "$f" "$tmpf"
      [ "$(id -u)" -eq 0 ] && [ -n "$OLD_OWNER" ] && chown "$OLD_OWNER" "$tmpf" >/dev/null 2>&1 || true
      mv -f "$tmpf" "$TARGET_DIR/$bn"
    done
  fi
fi

# 6) Restart ldq-remote-service immediately for fast stream recovery.
for i in "${!SVC_PIDS[@]}"; do
  s_unit="${SVC_UNITS[$i]}"
  s_uid="${SVC_UIDS[$i]}"
  s_user="${SVC_USERS[$i]}"
  s_home="${SVC_HOMES[$i]}"
  s_xdg="${SVC_XDGS[$i]}"
  s_rt="${SVC_RUNTIMES[$i]}"
  s_bus="${SVC_DBUS[$i]}"
  if [ -n "$s_unit" ] && command -v systemctl >/dev/null 2>&1; then
    if [ "$s_uid" -eq 0 ]; then
      systemctl daemon-reload >/dev/null 2>&1 || true
      systemctl start "$s_unit" >/dev/null 2>&1 || true
    else
      run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" systemctl --user daemon-reload >/dev/null 2>&1 || true
      run_as_user_env "$s_uid" "$s_user" "XDG_RUNTIME_DIR=$s_rt" "DBUS_SESSION_BUS_ADDRESS=$s_bus" systemctl --user start "$s_unit" >/dev/null 2>&1 || true
    fi
  else
    # Standalone non-systemd invocation: relaunch with original flags.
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

# 7) Relaunch GUI matching pre-update tray/window state.
sleep 0.25
for i in "${!GUI_PIDS[@]}"; do
  g_unit="${GUI_UNITS[$i]}"
  g_uid="${GUI_UIDS[$i]}"
  g_user="${GUI_USERS[$i]}"
  g_home="${GUI_HOMES[$i]}"
  g_rt="${GUI_RUNTIMES[$i]}"
  g_bus="${GUI_DBUS[$i]}"
  g_min="${GUI_MINIMIZED[$i]}"
  if [ -n "$g_unit" ] && command -v systemctl >/dev/null 2>&1; then
    if [ "$g_uid" -eq 0 ]; then
      systemctl start "$g_unit" >/dev/null 2>&1 || true
    else
      run_as_user_env "$g_uid" "$g_user" "XDG_RUNTIME_DIR=$g_rt" "DBUS_SESSION_BUS_ADDRESS=$g_bus" systemctl --user start "$g_unit" >/dev/null 2>&1 || true
    fi
  else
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
    args=("$TARGET_DIR/ldq-remote")
    [ "$g_min" = "1" ] && args+=("-minimized")
    if [ "$(id -u)" -eq "$g_uid" ]; then
      setsid -f env "${g_env[@]}" "${args[@]}" </dev/null >/dev/null 2>&1 || true
    elif command -v runuser >/dev/null 2>&1; then
      runuser -u "$g_user" -- setsid -f env "${g_env[@]}" "${args[@]}" </dev/null >/dev/null 2>&1 || true
    fi
  fi
done

echo "=== $(date '+%Y-%m-%d %H:%M:%S') ldq-remote Linux self-update completed ==="
`)
	return b.String()
}
