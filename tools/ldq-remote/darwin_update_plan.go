package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

var updateRelaunchMinimized atomic.Bool

func classifyDarwinUpdatePackage(path string) string {
	lower := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return "zip"
	case strings.HasSuffix(lower, ".dmg"):
		return "dmg"
	case strings.HasSuffix(lower, ".pkg"):
		return "pkg"
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return "tar.gz"
	default:
		return ""
	}
}

// resolveDarwinEnclosingAppBundle walks up from an executable or Contents/MacOS directory
// to return the enclosing "*.app" bundle path, or empty string if none exists.
func resolveDarwinEnclosingAppBundle(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return ""
	}
	cur := clean
	for i := 0; i < 6; i++ {
		if strings.HasSuffix(strings.ToLower(filepath.Base(cur)), ".app") {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "" {
			break
		}
		cur = parent
	}
	return ""
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type darwinUpdatePlan struct {
	PkgKind       string // "zip_staged" | "dmg" | "tar_gz" | "pkg"
	PkgPath       string // staged extracted dir (zip_staged) or installer/archive file path
	CleanupDir    string // temp download root removed after completion
	TargetAppPath string // e.g. /Applications/LDQ远程.app or ~/Desktop/LDQ远程.app
	AppPID        int
	ConsoleUID    int
	ConsoleUser   string
	ConsoleHome   string
	WasMinimized  bool
	NeedsAdmin    bool
	LogPath       string
}

func shouldRequireAdminForDarwinUpdate(
	pkgKind string,
	currentEUID int,
	hasSystemDaemon bool,
	hasUserServicePlist bool,
	targetAppWritable bool,
) bool {
	if currentEUID == 0 {
		return false
	}
	if pkgKind == "pkg" || hasSystemDaemon || hasUserServicePlist {
		return true
	}
	return !targetAppWritable
}

func buildDarwinSelfUpdateScript(plan darwinUpdatePlan, workDir string) string {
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
	b.WriteString("TARGET_APP=" + shellSingleQuote(plan.TargetAppPath) + "\n")
	b.WriteString("APP_PID=" + strconv.Itoa(plan.AppPID) + "\n")
	b.WriteString("CONSOLE_UID=" + shellSingleQuote(uidStr) + "\n")
	b.WriteString("CONSOLE_USER=" + shellSingleQuote(plan.ConsoleUser) + "\n")
	b.WriteString("CONSOLE_HOME=" + shellSingleQuote(plan.ConsoleHome) + "\n")
	b.WriteString("WAS_MINIMIZED=" + shellSingleQuote(minimizedFlag) + "\n")
	b.WriteString("LOG_FILE=" + shellSingleQuote(logPath) + "\n\n")

	b.WriteString(`/bin/mkdir -p "$(/usr/bin/dirname "$LOG_FILE")" 2>/dev/null || true
exec >>"$LOG_FILE" 2>&1
echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') ldq-remote macOS self-update start kind=$PKG_KIND target=$TARGET_APP ==="

MNT_DIR="$WORK_DIR/mnt"
EXTRACT_DIR="$WORK_DIR/extract"
STAGE_APP="$WORK_DIR/staged.app"
MOUNTED=0

cleanup() {
  if [ "$MOUNTED" = "1" ]; then
    /usr/bin/hdiutil detach "$MNT_DIR" -force >/dev/null 2>&1 || true
  fi
  [ -n "$WORK_DIR" ] && /bin/rm -rf "$WORK_DIR" >/dev/null 2>&1 || true
  if [ -n "$CLEANUP_DIR" ] && [ "$CLEANUP_DIR" != "/" ]; then
    /bin/rm -rf "$CLEANUP_DIR" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

find_app_bundle() {
  local base="$1"
  if [ -d "$base/LDQ远程.app" ]; then
    printf '%s\n' "$base/LDQ远程.app"
    return 0
  fi
  local found
  found="$(/usr/bin/find "$base" -maxdepth 2 -type d -name '*.app' 2>/dev/null | /usr/bin/head -n 1 || true)"
  if [ -n "$found" ]; then
    printf '%s\n' "$found"
    return 0
  fi
  return 1
}

SYS_DAEMON_PLIST="/Library/LaunchDaemons/com.ldq.remote.service.plist"
SYS_SVC_BIN="/Library/Application Support/ldq-remote/bin/ldq-remote-service"
USER_SVC_PLIST=""
if [ -n "$CONSOLE_HOME" ]; then
  USER_SVC_PLIST="$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.service.plist"
fi

OLD_SVC_BIN=""
if [ -x "$SYS_SVC_BIN" ]; then
  OLD_SVC_BIN="$SYS_SVC_BIN"
elif [ -n "$TARGET_APP" ] && [ -x "$TARGET_APP/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="$TARGET_APP/Contents/MacOS/ldq-remote-service"
fi

WAS_INSTALLED=0
if [ -f "$SYS_DAEMON_PLIST" ] || { [ -n "$USER_SVC_PLIST" ] && [ -f "$USER_SVC_PLIST" ]; }; then
  WAS_INSTALLED=1
fi

WAS_RUNNING=0
if [ -n "$CONSOLE_UID" ] && /bin/launchctl print "gui/$CONSOLE_UID/com.ldq.remote.service" 2>/dev/null | /usr/bin/grep -q "state = running"; then
  WAS_RUNNING=1
fi
if /bin/launchctl print "system/com.ldq.remote.service" 2>/dev/null | /usr/bin/grep -q "state = running"; then
  WAS_RUNNING=1
fi
if /usr/bin/pgrep -x "ldq-remote-service" >/dev/null 2>&1; then
  WAS_RUNNING=1
fi

# 1) Stage / verify payload BEFORE stopping live services or touching existing .app.
FOUND_APP=""
FOUND_PKG=""
case "$PKG_KIND" in
  zip_staged)
    FOUND_APP="$(find_app_bundle "$PKG_PATH" || true)"
    ;;
  dmg)
    /bin/mkdir -p "$MNT_DIR"
    if ! /usr/bin/hdiutil attach "$PKG_PATH" -nobrowse -readonly -mountpoint "$MNT_DIR" >/dev/null; then
      echo "ERROR: failed to mount dmg $PKG_PATH"
      exit 1
    fi
    MOUNTED=1
    FOUND_APP="$(find_app_bundle "$MNT_DIR" || true)"
    if [ -z "$FOUND_APP" ]; then
      FOUND_PKG="$(/usr/bin/find "$MNT_DIR" -maxdepth 1 -type f -name '*.pkg' 2>/dev/null | /usr/bin/head -n 1 || true)"
    fi
    ;;
  tar_gz)
    /bin/mkdir -p "$EXTRACT_DIR"
    if ! /usr/bin/tar -xzf "$PKG_PATH" -C "$EXTRACT_DIR"; then
      echo "ERROR: failed to extract tar.gz $PKG_PATH"
      exit 1
    fi
    FOUND_APP="$(find_app_bundle "$EXTRACT_DIR" || true)"
    ;;
  pkg)
    FOUND_PKG="$PKG_PATH"
    ;;
  *)
    echo "ERROR: unsupported macOS package kind $PKG_KIND"
    exit 1
    ;;
esac

if [ -n "$FOUND_APP" ]; then
  /bin/rm -rf "$STAGE_APP"
  if ! /usr/bin/ditto "$FOUND_APP" "$STAGE_APP"; then
    echo "ERROR: ditto staging failed from $FOUND_APP"
    exit 1
  fi
  /usr/bin/xattr -dr com.apple.quarantine "$STAGE_APP" >/dev/null 2>&1 || true
  /bin/chmod +x "$STAGE_APP/Contents/MacOS/"* >/dev/null 2>&1 || true
  if [ -d "$STAGE_APP/Contents/Helpers" ]; then
    /bin/chmod +x "$STAGE_APP/Contents/Helpers/"* >/dev/null 2>&1 || true
  fi
  if ! /usr/bin/codesign --verify --deep --strict "$STAGE_APP" >/dev/null 2>&1; then
    [ -f "$STAGE_APP/Contents/MacOS/ldq-remote-service" ] && /usr/bin/codesign --force --sign - -i com.ldq.remote.service "$STAGE_APP/Contents/MacOS/ldq-remote-service" >/dev/null 2>&1 || true
    for helper_name_id in "ldq-remote-streamer:com.ldq.remote.streamer" "ldq-remote-viewer:com.ldq.remote.viewer"; do
      h_name="${helper_name_id%%:*}"
      h_id="${helper_name_id##*:}"
      for h_dir in "$STAGE_APP/Contents/Helpers" "$STAGE_APP/Contents/MacOS"; do
        if [ -f "$h_dir/$h_name" ]; then
          /usr/bin/codesign --force --sign - -i "$h_id" "$h_dir/$h_name" >/dev/null 2>&1 || true
        fi
      done
    done
    /usr/bin/codesign --force --sign - "$STAGE_APP" >/dev/null 2>&1 || true
  fi
elif [ -z "$FOUND_PKG" ] || [ ! -f "$FOUND_PKG" ]; then
  echo "ERROR: no .app bundle or .pkg found inside update package"
  exit 1
fi

# 2) Notify active remote clients cleanly before stopping the host daemon.
if [ "$WAS_RUNNING" = "1" ] && [ -n "$OLD_SVC_BIN" ]; then
  "$OLD_SVC_BIN" service notify-updating >/dev/null 2>&1 || true
  /bin/sleep 0.35
fi

# 3) Wait for the exiting GUI app process.
if [ "$APP_PID" -gt 1 ] 2>/dev/null; then
  i=0
  while /bin/kill -0 "$APP_PID" 2>/dev/null && [ $i -lt 50 ]; do
    /bin/sleep 0.1
    i=$((i + 1))
  done
  if /bin/kill -0 "$APP_PID" 2>/dev/null; then
    /bin/kill -TERM "$APP_PID" 2>/dev/null || true
    /bin/sleep 0.4
  fi
fi

# 4) Unload launchd jobs cleanly so running binaries & audio/display guards unwind.
if [ -n "$CONSOLE_UID" ]; then
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.service" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.desktop" >/dev/null 2>&1 || true
fi
if [ "$(/usr/bin/id -u)" -eq 0 ]; then
  /bin/launchctl bootout "loginwindow/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "system/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "system/com.ldq.remote.service" >/dev/null 2>&1 || true
fi

for wait_idx in $(/usr/bin/seq 1 30); do
  if ! /usr/bin/pgrep -x "ldq-remote-service" >/dev/null 2>&1 && ! /usr/bin/pgrep -x "ldq-remote-streamer" >/dev/null 2>&1; then
    break
  fi
  /bin/sleep 0.1
done
if /usr/bin/pgrep -x "ldq-remote-viewer" >/dev/null 2>&1; then
  /usr/bin/pkill -TERM -x "ldq-remote-viewer" >/dev/null 2>&1 || true
  /bin/sleep 0.4
  /usr/bin/pkill -KILL -x "ldq-remote-viewer" >/dev/null 2>&1 || true
fi
if /usr/bin/pgrep -x "ldq-remote-streamer" >/dev/null 2>&1; then
  /usr/bin/pkill -TERM -x "ldq-remote-streamer" >/dev/null 2>&1 || true
  /bin/sleep 0.4
  /usr/bin/pkill -KILL -x "ldq-remote-streamer" >/dev/null 2>&1 || true
fi
if /usr/bin/pgrep -x "ldq-remote-service" >/dev/null 2>&1; then
  /usr/bin/pkill -TERM -x "ldq-remote-service" >/dev/null 2>&1 || true
  /bin/sleep 0.4
  /usr/bin/pkill -KILL -x "ldq-remote-service" >/dev/null 2>&1 || true
fi

# Safety recovery of any backed-up host mute / display state in console user context.
RESTORE_STREAMER=""
if [ -x "$STAGE_APP/Contents/Helpers/ldq-remote-streamer" ]; then
  RESTORE_STREAMER="$STAGE_APP/Contents/Helpers/ldq-remote-streamer"
elif [ -x "$STAGE_APP/Contents/MacOS/ldq-remote-streamer" ]; then
  RESTORE_STREAMER="$STAGE_APP/Contents/MacOS/ldq-remote-streamer"
elif [ -x "/Library/Application Support/ldq-remote/bin/ldq-remote-streamer" ]; then
  RESTORE_STREAMER="/Library/Application Support/ldq-remote/bin/ldq-remote-streamer"
fi
if [ -n "$RESTORE_STREAMER" ]; then
  if [ "$(/usr/bin/id -u)" -eq 0 ] && [ -n "$CONSOLE_UID" ]; then
    /bin/launchctl asuser "$CONSOLE_UID" "$RESTORE_STREAMER" --restore-audio --restore-displays >/dev/null 2>&1 || true
  else
    "$RESTORE_STREAMER" --restore-audio --restore-displays >/dev/null 2>&1 || true
  fi
fi

# 5) Install .app atomically (with backup rollback) or execute .pkg installer.
FINAL_APP="$TARGET_APP"
if [ -n "$FOUND_PKG" ] && [ -f "$FOUND_PKG" ]; then
  if ! LDQ_PKG_FROM_SELF_UPDATER=1 /usr/sbin/installer -pkg "$FOUND_PKG" -target /; then
    echo "ERROR: pkg installer failed for $FOUND_PKG"
    exit 1
  fi
  if [ ! -d "$FINAL_APP" ] && [ -d "/Applications/LDQ远程.app" ]; then
    FINAL_APP="/Applications/LDQ远程.app"
  fi
else
  if [ -z "$TARGET_APP" ]; then
    TARGET_APP="/Applications/LDQ远程.app"
    FINAL_APP="$TARGET_APP"
  fi
  PARENT_DIR="$(/usr/bin/dirname "$TARGET_APP")"
  /bin/mkdir -p "$PARENT_DIR"
  OLD_OWNER=""
  if [ -e "$TARGET_APP" ]; then
    OLD_OWNER="$(/usr/bin/stat -f '%u:%g' "$TARGET_APP" 2>/dev/null || echo "")"
  fi
  NEW_IN_PLACE="${TARGET_APP}.updating.$$"
  BACKUP_APP="${TARGET_APP}.bak.$$"
  /bin/rm -rf "$NEW_IN_PLACE" "$BACKUP_APP"
  if ! /usr/bin/ditto "$STAGE_APP" "$NEW_IN_PLACE"; then
    echo "ERROR: failed copying new bundle into $NEW_IN_PLACE"
    /bin/rm -rf "$NEW_IN_PLACE"
    exit 1
  fi
  if [ -e "$TARGET_APP" ]; then
    if ! /bin/mv "$TARGET_APP" "$BACKUP_APP"; then
      echo "ERROR: failed moving old bundle to backup $BACKUP_APP"
      /bin/rm -rf "$NEW_IN_PLACE"
      exit 1
    fi
  fi
  if ! /bin/mv "$NEW_IN_PLACE" "$TARGET_APP"; then
    echo "ERROR: atomic swap failed; restoring backup $BACKUP_APP"
    [ -e "$BACKUP_APP" ] && /bin/mv "$BACKUP_APP" "$TARGET_APP" >/dev/null 2>&1 || true
    /bin/rm -rf "$NEW_IN_PLACE"
    exit 1
  fi
  if [ "$(/usr/bin/id -u)" -eq 0 ] && [ -n "$OLD_OWNER" ]; then
    /usr/sbin/chown -R "$OLD_OWNER" "$TARGET_APP" >/dev/null 2>&1 || true
  fi
  /bin/rm -rf "$BACKUP_APP" >/dev/null 2>&1 || true
  FINAL_APP="$TARGET_APP"
fi

if [ -d "$FINAL_APP" ]; then
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$FINAL_APP" >/dev/null 2>&1 || true
fi

# 6) Restore service binaries, plists, LaunchDaemon/Aqua agent, and restart for seamless reconnect.
NEW_SVC_BIN="$FINAL_APP/Contents/MacOS/ldq-remote-service"
if [ "$WAS_INSTALLED" = "1" ] && [ -x "$NEW_SVC_BIN" ]; then
  START_FLAG="false"
  [ "$WAS_RUNNING" = "1" ] && START_FLAG="true"
  if ! "$NEW_SVC_BIN" service sync-installed -notify-updating=false -start="$START_FLAG"; then
    echo "WARN: service sync-installed returned non-zero"
  fi
fi

# 7) Relaunch desktop GUI in console user's Aqua session matching pre-update tray/window state.
if [ -d "$FINAL_APP" ]; then
  /bin/sleep 0.25
  OPEN_ARGS=("-n" "$FINAL_APP")
  if [ "$WAS_MINIMIZED" = "1" ]; then
    OPEN_ARGS=("${OPEN_ARGS[@]}" "--args" "-minimized")
  fi
  if [ "$(/usr/bin/id -u)" -eq 0 ] && [ -n "$CONSOLE_UID" ]; then
    /bin/launchctl asuser "$CONSOLE_UID" /usr/bin/env -u TMPDIR /usr/bin/open "${OPEN_ARGS[@]}" >/dev/null 2>&1 || true
  else
    /usr/bin/env -u TMPDIR /usr/bin/open "${OPEN_ARGS[@]}" >/dev/null 2>&1 || true
  fi
fi

echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') ldq-remote macOS self-update completed ==="
`)
	return b.String()
}

type darwinStartupSyncInput struct {
	ServiceInstalled     bool
	ServiceRunning       bool
	ServerAddr           string
	DisableBootAutostart bool
	SavedAppExeDir       string
	SavedAppDirValid     bool
	BundleServiceExe     string
	InstalledServiceExe  string
	BundleVersion        string
	InstalledVersion     string
	BundleSvcModTimeUnix int64
	InstSvcModTimeUnix   int64
	BundleSvcSHA256      string
	InstSvcSHA256        string
	BundleStrModTimeUnix int64
	InstStrModTimeUnix   int64
	BundleStrSHA256      string
	InstStrSHA256        string
}

func evaluateDarwinStartupServiceSync(in darwinStartupSyncInput) (shouldSync bool, startNow bool, reason string) {
	if !in.ServiceInstalled || strings.TrimSpace(in.BundleServiceExe) == "" {
		return false, false, ""
	}
	startNow = in.ServiceRunning || (!in.DisableBootAutostart && strings.TrimSpace(in.ServerAddr) != "")

	cleanBundleVer := strings.TrimSpace(in.BundleVersion)
	cleanInstVer := strings.TrimSpace(in.InstalledVersion)
	if cleanBundleVer != "" && cleanInstVer != "" {
		cmp := CompareSemver(cleanBundleVer, cleanInstVer)
		if cmp > 0 {
			return true, startNow, fmt.Sprintf("version_upgrade(%s>%s)", cleanBundleVer, cleanInstVer)
		}
		if cmp < 0 {
			return false, false, "bundle_older"
		}
	}

	if in.BundleSvcSHA256 != "" && in.InstSvcSHA256 == "" {
		return true, startNow, "service_binary_missing"
	}
	if in.BundleStrSHA256 != "" && in.InstStrSHA256 == "" {
		return true, startNow, "streamer_binary_missing"
	}
	if in.BundleSvcSHA256 != "" && in.InstSvcSHA256 != "" &&
		in.BundleSvcSHA256 != in.InstSvcSHA256 &&
		in.BundleSvcModTimeUnix > in.InstSvcModTimeUnix {
		return true, startNow, "service_binary_newer"
	}
	if in.BundleStrSHA256 != "" && in.InstStrSHA256 != "" &&
		in.BundleStrSHA256 != in.InstStrSHA256 &&
		in.BundleStrModTimeUnix > in.InstStrModTimeUnix {
		return true, startNow, "streamer_binary_newer"
	}

	bundleDir := filepath.Clean(filepath.Dir(strings.TrimSpace(in.BundleServiceExe)))
	savedDir := filepath.Clean(strings.TrimSpace(in.SavedAppExeDir))
	if resolveDarwinEnclosingAppBundle(in.BundleServiceExe) != "" &&
		!in.SavedAppDirValid &&
		savedDir != "" &&
		savedDir != "." &&
		savedDir != bundleDir {
		return true, startNow, "bundle_relocated"
	}

	return false, false, ""
}
