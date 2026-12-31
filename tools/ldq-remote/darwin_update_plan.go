package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	darwinUpdaterLaunchdLabel   = "com.ldq.remote.updater"
	darwinUpdaterPlistPath      = "/Library/LaunchDaemons/" + darwinUpdaterLaunchdLabel + ".plist"
	darwinUpdaterStageDir       = "/Library/Caches/" + darwinUpdaterLaunchdLabel
	darwinUpdaterScriptPath     = darwinUpdaterStageDir + "/run-update.sh"
	darwinSelfUpdaterActiveFlag = "/var/run/ldq-remote-self-updater.active"
)

var updateRelaunchMinimized atomic.Bool

func buildDarwinAdminBootstrapScript(scriptPath, logPath string) string {
	cleanLog := strings.TrimSpace(logPath)
	if cleanLog == "" {
		cleanLog = "/Library/Logs/ldq-remote/update.log"
	}
	escapedLog := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	).Replace(cleanLog)

	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	b.WriteString("set -e\n")
	b.WriteString("SRC_SCRIPT=" + shellSingleQuote(scriptPath) + "\n")
	b.WriteString("UPD_ROOT=" + shellSingleQuote(darwinUpdaterStageDir) + "\n")
	b.WriteString("DST_SCRIPT=" + shellSingleQuote(darwinUpdaterScriptPath) + "\n")
	b.WriteString("PLIST_PATH=" + shellSingleQuote(darwinUpdaterPlistPath) + "\n")
	b.WriteString("LOG_FILE=" + shellSingleQuote(cleanLog) + "\n")
	b.WriteString(`/bin/mkdir -p "$UPD_ROOT" "$(/usr/bin/dirname "$LOG_FILE")"
/bin/chmod 755 "$UPD_ROOT"
/bin/cp -f "$SRC_SCRIPT" "$DST_SCRIPT"
/bin/chmod 755 "$DST_SCRIPT"
/usr/sbin/chown root:wheel "$DST_SCRIPT"
/bin/cat > "$PLIST_PATH" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + darwinUpdaterLaunchdLabel + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/bash</string>
    <string>` + darwinUpdaterScriptPath + `</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <false/>
  <key>StandardOutPath</key>
  <string>` + escapedLog + `</string>
  <key>StandardErrorPath</key>
  <string>` + escapedLog + `</string>
</dict>
</plist>
EOF
/bin/chmod 644 "$PLIST_PATH"
/usr/sbin/chown root:wheel "$PLIST_PATH"
/bin/launchctl bootout system/` + darwinUpdaterLaunchdLabel + ` >/dev/null 2>&1 || true
/bin/launchctl bootstrap system "$PLIST_PATH"
`)
	return b.String()
}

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

STAGE_WORK="$WORK_DIR"
if [ "$(/usr/bin/id -u)" -eq 0 ]; then
  STAGE_WORK="/private/tmp/ldq-remote-upd-run.$$"
  /bin/rm -rf "$STAGE_WORK"
  /bin/mkdir -p "$STAGE_WORK"
  /bin/chmod 755 "$STAGE_WORK"
fi
MNT_DIR="$STAGE_WORK/mnt"
EXTRACT_DIR="$STAGE_WORK/extract"
STAGE_APP="$STAGE_WORK/staged.app"
MOUNTED=0

cleanup() {
  if [ "$MOUNTED" = "1" ]; then
    /usr/bin/hdiutil detach "$MNT_DIR" -force >/dev/null 2>&1 || true
  fi
  if [ "$(/usr/bin/id -u)" -eq 0 ]; then
    /bin/rm -f ` + shellSingleQuote(darwinSelfUpdaterActiveFlag) + ` >/dev/null 2>&1 || true
    /bin/rm -f ` + shellSingleQuote(darwinUpdaterPlistPath) + ` >/dev/null 2>&1 || true
    /bin/rm -rf ` + shellSingleQuote(darwinUpdaterStageDir) + ` >/dev/null 2>&1 || true
  fi
  if [ -n "${STAGE_WORK:-}" ] && [ "$STAGE_WORK" != "/" ] && [ "$STAGE_WORK" != "$WORK_DIR" ]; then
    /bin/rm -rf "$STAGE_WORK" >/dev/null 2>&1 || true
  fi
  [ -n "$WORK_DIR" ] && [ "$WORK_DIR" != "/" ] && /bin/rm -rf "$WORK_DIR" >/dev/null 2>&1 || true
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
  found="$(/usr/bin/find "$base" -maxdepth 4 -type d -name '*.app' 2>/dev/null | /usr/bin/head -n 1 || true)"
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
if [ -n "$TARGET_APP" ] && [ -x "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "$SYS_SVC_BIN" ]; then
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
EFFECTIVE_PKG="$PKG_PATH"
if [ "$STAGE_WORK" != "$WORK_DIR" ] && [ -f "$PKG_PATH" ]; then
  EFFECTIVE_PKG="$STAGE_WORK/$(/usr/bin/basename "$PKG_PATH")"
  if ! /bin/cp -f "$PKG_PATH" "$EFFECTIVE_PKG"; then
    echo "ERROR: failed copying update payload from $PKG_PATH to $EFFECTIVE_PKG"
    exit 1
  fi
fi

FOUND_APP=""
FOUND_PKG=""
case "$PKG_KIND" in
  zip_staged)
    FOUND_APP="$(find_app_bundle "$PKG_PATH" || true)"
    ;;
  dmg)
    /bin/mkdir -p "$MNT_DIR"
    if ! /usr/bin/hdiutil attach "$EFFECTIVE_PKG" -nobrowse -readonly -mountpoint "$MNT_DIR" >/dev/null; then
      echo "ERROR: failed to mount dmg $EFFECTIVE_PKG"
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
    if ! /usr/bin/tar -xzf "$EFFECTIVE_PKG" -C "$EXTRACT_DIR"; then
      echo "ERROR: failed to extract tar.gz $EFFECTIVE_PKG"
      exit 1
    fi
    FOUND_APP="$(find_app_bundle "$EXTRACT_DIR" || true)"
    ;;
  pkg)
    /bin/mkdir -p "$EXTRACT_DIR"
    if /usr/sbin/pkgutil --expand-full "$EFFECTIVE_PKG" "$EXTRACT_DIR/expanded" >/dev/null 2>&1; then
      FOUND_APP="$(find_app_bundle "$EXTRACT_DIR/expanded" || true)"
    fi
    if [ -z "$FOUND_APP" ]; then
      echo "WARN: pkgutil --expand-full did not yield .app, falling back to installer -pkg"
      FOUND_PKG="$EFFECTIVE_PKG"
    fi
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
    if [ -d "$STAGE_APP/Contents/Helpers/LDQ远程后台服务.app" ]; then
      [ -f "$STAGE_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ] && /bin/chmod +x "$STAGE_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" >/dev/null 2>&1 || true
      /usr/bin/codesign --force --sign - -i com.ldq.remote.service "$STAGE_APP/Contents/Helpers/LDQ远程后台服务.app" >/dev/null 2>&1 || true
    fi
    [ -f "$STAGE_APP/Contents/MacOS/ldq-remote-service" ] && [ ! -L "$STAGE_APP/Contents/MacOS/ldq-remote-service" ] && /usr/bin/codesign --force --sign - -i com.ldq.remote.service "$STAGE_APP/Contents/MacOS/ldq-remote-service" >/dev/null 2>&1 || true
    for helper_name_id in "ldq-remote-streamer:com.ldq.remote.streamer" "ldq-remote-viewer:com.ldq.remote.viewer" "ldq-term-viewer:com.ldq.remote.termviewer" "ldq-term-host:com.ldq.remote.termhost"; do
      h_name="${helper_name_id%%:*}"
      h_id="${helper_name_id##*:}"
      for h_dir in "$STAGE_APP/Contents/Helpers" "$STAGE_APP/Contents/MacOS"; do
        if [ -f "$h_dir/$h_name" ]; then
          /usr/bin/codesign --force --sign - -i "$h_id" "$h_dir/$h_name" >/dev/null 2>&1 || true
        fi
      done
    done
    if [ -d "$STAGE_APP/Contents/Helpers/LDQ远程终端.app" ]; then
      [ -f "$STAGE_APP/Contents/Helpers/LDQ远程终端.app/Contents/MacOS/ldq-term-viewer" ] && /bin/chmod +x "$STAGE_APP/Contents/Helpers/LDQ远程终端.app/Contents/MacOS/ldq-term-viewer" >/dev/null 2>&1 || true
      /usr/bin/codesign --force --sign - -i com.ldq.remote.termviewer "$STAGE_APP/Contents/Helpers/LDQ远程终端.app" >/dev/null 2>&1 || true
    fi
    /usr/bin/codesign --force --sign - "$STAGE_APP" >/dev/null 2>&1 || true
  fi
elif [ -z "$FOUND_PKG" ] || [ ! -f "$FOUND_PKG" ]; then
  echo "ERROR: no .app bundle or .pkg found inside update package"
  exit 1
fi

# 2) Notify active remote clients cleanly before stopping the host daemon.
echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') stage ready, starting cutover ==="
if [ "$WAS_RUNNING" = "1" ] && [ -n "$OLD_SVC_BIN" ]; then
  "$OLD_SVC_BIN" service notify-updating >/dev/null 2>&1 || true
  /bin/sleep 0.2
fi

# 3) Ask the live GUI app process to terminate promptly (it stayed online during stage #1).
if [ "$APP_PID" -gt 1 ] 2>/dev/null && /bin/kill -0 "$APP_PID" 2>/dev/null; then
  /bin/kill -TERM "$APP_PID" 2>/dev/null || true
  i=0
  while /bin/kill -0 "$APP_PID" 2>/dev/null && [ $i -lt 15 ]; do
    /bin/sleep 0.1
    i=$((i + 1))
  done
  if /bin/kill -0 "$APP_PID" 2>/dev/null; then
    /bin/kill -KILL "$APP_PID" 2>/dev/null || true
  fi
fi

# 4) Unload launchd jobs and stop remaining helper binaries concurrently.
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

for proc_name in "ldq-remote-viewer" "ldq-term-viewer" "ldq-remote-streamer" "ldq-remote-service"; do
  /usr/bin/pkill -TERM -x "$proc_name" >/dev/null 2>&1 || true
done
for wait_idx in $(/usr/bin/seq 1 12); do
  still_alive=0
  for proc_name in "ldq-remote-viewer" "ldq-term-viewer" "ldq-remote-streamer" "ldq-remote-service"; do
    if /usr/bin/pgrep -x "$proc_name" >/dev/null 2>&1; then
      still_alive=1
      break
    fi
  done
  [ "$still_alive" = "0" ] && break
  /bin/sleep 0.05
done
for proc_name in "ldq-remote-viewer" "ldq-term-viewer" "ldq-remote-streamer" "ldq-remote-service"; do
  /usr/bin/pkill -KILL -x "$proc_name" >/dev/null 2>&1 || true
done
echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') processes stopped ==="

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
  /usr/bin/touch ` + shellSingleQuote(darwinSelfUpdaterActiveFlag) + ` >/dev/null 2>&1 || true
  /bin/chmod 644 ` + shellSingleQuote(darwinSelfUpdaterActiveFlag) + ` >/dev/null 2>&1 || true
  if ! LDQ_PKG_FROM_SELF_UPDATER=1 /usr/sbin/installer -pkg "$FOUND_PKG" -target /; then
    /bin/rm -f ` + shellSingleQuote(darwinSelfUpdaterActiveFlag) + ` >/dev/null 2>&1 || true
    echo "ERROR: pkg installer failed for $FOUND_PKG"
    exit 1
  fi
  /bin/rm -f ` + shellSingleQuote(darwinSelfUpdaterActiveFlag) + ` >/dev/null 2>&1 || true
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
  if ! /bin/mv "$STAGE_APP" "$NEW_IN_PLACE" 2>/dev/null; then
    if ! /usr/bin/ditto "$STAGE_APP" "$NEW_IN_PLACE"; then
      echo "ERROR: failed copying new bundle into $NEW_IN_PLACE"
      /bin/rm -rf "$NEW_IN_PLACE"
      exit 1
    fi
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
  if [ -d "$FINAL_APP/Contents/Helpers/LDQ远程后台服务.app" ]; then
    /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$FINAL_APP/Contents/Helpers/LDQ远程后台服务.app" >/dev/null 2>&1 || true
  fi
  if [ -d "$FINAL_APP/Contents/Helpers/LDQ远程终端.app" ]; then
    /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$FINAL_APP/Contents/Helpers/LDQ远程终端.app" >/dev/null 2>&1 || true
  fi
  # Sync bundled CoreAudio HAL virtual microphone driver when running elevated
  # (compares deterministic LDQDriverContentSHA256 to avoid restarting coreaudiod
  # when only app version or code-signature timestamp changed, and restarts
  # AirPlayXPCHelper alongside coreaudiod to avoid macOS 26.x handler duplication).
  if [ "$(/usr/bin/id -u)" -eq 0 ]; then
    AUDIO_DRV_SRC="$FINAL_APP/Contents/Resources/LDQRemoteAudio.driver"
    AUDIO_DRV_DST="/Library/Audio/Plug-Ins/HAL/LDQRemoteAudio.driver"
    if [ -d "$AUDIO_DRV_SRC" ] && [ -f "$AUDIO_DRV_SRC/Contents/MacOS/LDQRemoteAudio" ]; then
      SRC_ID=""
      SRC_CONTENT_SHA="$(/usr/libexec/PlistBuddy -c 'Print :LDQDriverContentSHA256' "$AUDIO_DRV_SRC/Contents/Info.plist" 2>/dev/null | /usr/bin/tr -d '[:space:]' || true)"
      if [ -n "$SRC_CONTENT_SHA" ]; then
        SRC_ID="content:${SRC_CONTENT_SHA}"
      else
        SRC_BIN_SHA="$(/usr/bin/shasum -a 256 "$AUDIO_DRV_SRC/Contents/MacOS/LDQRemoteAudio" 2>/dev/null | /usr/bin/awk '{print $1}' || true)"
        [ -n "$SRC_BIN_SHA" ] && SRC_ID="bin:${SRC_BIN_SHA}"
      fi
      DST_ID=""
      if [ -f "$AUDIO_DRV_DST/Contents/MacOS/LDQRemoteAudio" ]; then
        DST_CONTENT_SHA="$(/usr/libexec/PlistBuddy -c 'Print :LDQDriverContentSHA256' "$AUDIO_DRV_DST/Contents/Info.plist" 2>/dev/null | /usr/bin/tr -d '[:space:]' || true)"
        if [ -n "$DST_CONTENT_SHA" ]; then
          DST_ID="content:${DST_CONTENT_SHA}"
        else
          DST_BIN_SHA="$(/usr/bin/shasum -a 256 "$AUDIO_DRV_DST/Contents/MacOS/LDQRemoteAudio" 2>/dev/null | /usr/bin/awk '{print $1}' || true)"
          [ -n "$DST_BIN_SHA" ] && DST_ID="bin:${DST_BIN_SHA}"
        fi
      fi
      if [ -n "$SRC_ID" ] && [ "$SRC_ID" != "$DST_ID" ]; then
        /bin/mkdir -p "/Library/Audio/Plug-Ins/HAL" >/dev/null 2>&1 || true
        /bin/rm -rf "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
        if /usr/bin/ditto "$AUDIO_DRV_SRC" "$AUDIO_DRV_DST" >/dev/null 2>&1; then
          /usr/sbin/chown -R root:wheel "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
          /usr/bin/xattr -cr "$AUDIO_DRV_DST" >/dev/null 2>&1 || true
          /usr/bin/killall -9 AirPlayXPCHelper >/dev/null 2>&1 || true
          /usr/bin/killall -9 coreaudiod >/dev/null 2>&1 || true
          echo "=== synced LDQRemoteAudio.driver and reloaded AirPlayXPCHelper + coreaudiod ==="
        fi
      fi
    fi
  fi
fi

# 6) Restore service binaries, plists, LaunchDaemon/Aqua agent, and restart for seamless reconnect.
echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') app swapped, syncing service ==="
NEW_SVC_BIN=""
if [ -x "$FINAL_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  NEW_SVC_BIN="$FINAL_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "$FINAL_APP/Contents/MacOS/ldq-remote-service" ]; then
  NEW_SVC_BIN="$FINAL_APP/Contents/MacOS/ldq-remote-service"
fi
if [ "$WAS_INSTALLED" = "1" ] && [ -n "$NEW_SVC_BIN" ]; then
  START_FLAG="false"
  [ "$WAS_RUNNING" = "1" ] && START_FLAG="true"
  if ! "$NEW_SVC_BIN" service sync-installed -notify-updating=false -start="$START_FLAG"; then
    echo "WARN: service sync-installed returned non-zero"
  fi
fi

# 7) Relaunch desktop GUI in console user's Aqua session matching pre-update tray/window state.
if [ -d "$FINAL_APP" ]; then
  if [ -z "$CONSOLE_UID" ]; then
    C_USER="$(/usr/bin/stat -f '%Su' /dev/console 2>/dev/null || echo "")"
    if [ -n "$C_USER" ] && [ "$C_USER" != "root" ] && [ "$C_USER" != "loginwindow" ]; then
      CONSOLE_UID="$(/usr/bin/id -u "$C_USER" 2>/dev/null || echo "")"
    fi
  fi
  /bin/sleep 0.25
  OPEN_ARGS=("-n" "$FINAL_APP")
  if [ "$WAS_MINIMIZED" = "1" ]; then
    OPEN_ARGS=("${OPEN_ARGS[@]}" "--args" "-minimized")
  fi
  if [ "$(/usr/bin/id -u)" -eq 0 ] && [ -n "$CONSOLE_UID" ]; then
    if [ -z "$CONSOLE_USER" ]; then
      CONSOLE_USER="$(/usr/bin/id -un "$CONSOLE_UID" 2>/dev/null || echo "")"
    fi
    if [ -z "$CONSOLE_HOME" ] && [ -n "$CONSOLE_USER" ]; then
      CONSOLE_HOME="$(/usr/bin/dscl . -read "/Users/$CONSOLE_USER" NFSHomeDirectory 2>/dev/null | /usr/bin/awk '{print $2}' || echo "/Users/$CONSOLE_USER")"
    fi
    OPEN_ENV=("/usr/bin/env" "-i" "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
    [ -n "$CONSOLE_HOME" ] && OPEN_ENV+=("HOME=$CONSOLE_HOME")
    [ -n "$CONSOLE_USER" ] && OPEN_ENV+=("USER=$CONSOLE_USER" "LOGNAME=$CONSOLE_USER")
    /bin/launchctl asuser "$CONSOLE_UID" "${OPEN_ENV[@]}" /usr/bin/open "${OPEN_ARGS[@]}" >/dev/null 2>&1 || true
  else
    /usr/bin/env -u TMPDIR /usr/bin/open "${OPEN_ARGS[@]}" >/dev/null 2>&1 || true
  fi
fi

echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') ldq-remote macOS self-update completed ==="
`)
	return b.String()
}

type darwinUninstallPlan struct {
	TargetAppPath string
	AppPID        int
	ConsoleUID    int
	ConsoleUser   string
	ConsoleHome   string
	PurgeData     bool
	NeedsAdmin    bool
	LogPath       string
}

func shouldRequireAdminForDarwinUninstall(
	currentEUID int,
	hasSystemArtifacts bool,
	hasPkgReceipt bool,
	targetAppWritable bool,
) bool {
	if currentEUID == 0 {
		return false
	}
	if hasSystemArtifacts || hasPkgReceipt {
		return true
	}
	return !targetAppWritable
}

func buildDarwinUninstallScript(plan darwinUninstallPlan, workDir string) string {
	purgeFlag := "0"
	if plan.PurgeData {
		purgeFlag = "1"
	}
	uidStr := ""
	if plan.ConsoleUID > 0 {
		uidStr = strconv.Itoa(plan.ConsoleUID)
	}
	logPath := strings.TrimSpace(plan.LogPath)
	if logPath == "" {
		logPath = filepath.Join(workDir, "uninstall.log")
	}

	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	b.WriteString("set -u\n\n")
	b.WriteString("TARGET_APP=" + shellSingleQuote(plan.TargetAppPath) + "\n")
	b.WriteString("WORK_DIR=" + shellSingleQuote(workDir) + "\n")
	b.WriteString("APP_PID=" + strconv.Itoa(plan.AppPID) + "\n")
	b.WriteString("CONSOLE_UID=" + shellSingleQuote(uidStr) + "\n")
	b.WriteString("CONSOLE_USER=" + shellSingleQuote(plan.ConsoleUser) + "\n")
	b.WriteString("CONSOLE_HOME=" + shellSingleQuote(plan.ConsoleHome) + "\n")
	b.WriteString("PURGE_DATA=" + shellSingleQuote(purgeFlag) + "\n")
	b.WriteString("LOG_FILE=" + shellSingleQuote(logPath) + "\n\n")

	b.WriteString(`/bin/mkdir -p "$(/usr/bin/dirname "$LOG_FILE")" 2>/dev/null || true
exec >>"$LOG_FILE" 2>&1
echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') ldq-remote macOS uninstall start target=$TARGET_APP purge=$PURGE_DATA ==="

cleanup() {
  if [ "$(/usr/bin/id -u)" -eq 0 ]; then
    /bin/rm -f ` + shellSingleQuote(darwinUpdaterPlistPath) + ` >/dev/null 2>&1 || true
    /bin/rm -rf ` + shellSingleQuote(darwinUpdaterStageDir) + ` >/dev/null 2>&1 || true
  fi
  [ -n "$WORK_DIR" ] && [ "$WORK_DIR" != "/" ] && /bin/rm -rf "$WORK_DIR" >/dev/null 2>&1 || true
}
trap cleanup EXIT

if [ "$APP_PID" -gt 0 ] 2>/dev/null; then
  i=0
  while [ "$i" -lt 40 ]; do
    if ! /bin/kill -0 "$APP_PID" >/dev/null 2>&1; then
      break
    fi
    /bin/sleep 0.2
    i=$((i + 1))
  done
  if /bin/kill -0 "$APP_PID" >/dev/null 2>&1; then
    /bin/kill -TERM "$APP_PID" >/dev/null 2>&1 || true
    /bin/sleep 0.5
    /bin/kill -KILL "$APP_PID" >/dev/null 2>&1 || true
  fi
fi

OLD_SVC_BIN=""
if [ -n "$TARGET_APP" ] && [ -x "$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="$TARGET_APP/Contents/Helpers/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Library/Application Support/ldq-remote/bin/LDQ远程后台服务.app/Contents/MacOS/ldq-remote-service"
elif [ -x "/Library/Application Support/ldq-remote/bin/ldq-remote-service" ]; then
  OLD_SVC_BIN="/Library/Application Support/ldq-remote/bin/ldq-remote-service"
elif [ -n "$TARGET_APP" ] && [ -x "$TARGET_APP/Contents/MacOS/ldq-remote-service" ]; then
  OLD_SVC_BIN="$TARGET_APP/Contents/MacOS/ldq-remote-service"
fi

if [ -n "$OLD_SVC_BIN" ]; then
  "$OLD_SVC_BIN" service uninstall >/dev/null 2>&1 || true
fi

if [ -z "$CONSOLE_UID" ]; then
  C_USER="$(/usr/bin/stat -f '%Su' /dev/console 2>/dev/null || echo "")"
  if [ -n "$C_USER" ] && [ "$C_USER" != "root" ] && [ "$C_USER" != "loginwindow" ]; then
    CONSOLE_UID="$(/usr/bin/id -u "$C_USER" 2>/dev/null || echo "")"
    CONSOLE_USER="$C_USER"
  fi
fi
if [ -z "$CONSOLE_HOME" ] && [ -n "$CONSOLE_USER" ]; then
  CONSOLE_HOME="$(/usr/bin/dscl . -read "/Users/$CONSOLE_USER" NFSHomeDirectory 2>/dev/null | /usr/bin/awk '{print $2}' || echo "/Users/$CONSOLE_USER")"
fi

if [ -n "$CONSOLE_UID" ]; then
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.desktop" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.service" >/dev/null 2>&1 || true
fi
if [ "$(/usr/bin/id -u)" -eq 0 ]; then
  /bin/launchctl bootout "loginwindow/com.ldq.remote.loginagent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "loginwindow/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "system/com.ldq.remote.agent" >/dev/null 2>&1 || true
  /bin/launchctl bootout "system/com.ldq.remote.service" >/dev/null 2>&1 || true
fi

/usr/bin/pkill -TERM -x "ldq-remote" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-term-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-term-host" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-streamer" >/dev/null 2>&1 || true
/usr/bin/pkill -TERM -x "ldq-remote-service" >/dev/null 2>&1 || true
/bin/sleep 0.4
/usr/bin/pkill -KILL -x "ldq-remote" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-term-viewer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-term-host" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-streamer" >/dev/null 2>&1 || true
/usr/bin/pkill -KILL -x "ldq-remote-service" >/dev/null 2>&1 || true

if [ "$(/usr/bin/id -u)" -eq 0 ]; then
  /bin/rm -f \
    "/Library/LaunchDaemons/com.ldq.remote.service.plist" \
    "/Library/LaunchAgents/com.ldq.remote.loginagent.plist" \
    "/Library/LaunchAgents/com.ldq.remote.agent.plist" >/dev/null 2>&1 || true
fi
if [ -n "$CONSOLE_HOME" ]; then
  /bin/rm -f \
    "$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.desktop.plist" \
    "$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.agent.plist" \
    "$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.service.plist" >/dev/null 2>&1 || true
fi

remove_app_bundle() {
  local app_path="$1"
  if [ -n "$app_path" ] && [ "$app_path" != "/" ] && [ "$app_path" != "/Applications" ]; then
    case "$app_path" in
      *.app)
        /bin/rm -rf "$app_path" >/dev/null 2>&1 || true
        ;;
    esac
  fi
}

remove_app_bundle "$TARGET_APP"
if [ "$TARGET_APP" != "/Applications/LDQ远程.app" ] && [ -e "/Applications/LDQ远程.app" ]; then
  remove_app_bundle "/Applications/LDQ远程.app"
fi

if [ "$(/usr/bin/id -u)" -eq 0 ]; then
  /bin/rm -rf \
    "/Library/Application Support/ldq-remote/bin" \
    "/Library/Logs/ldq-remote" \
    "/var/run/ldq-remote" \
    "/var/run/ldq-remote-self-updater.active" \
    "/var/run/ldq-remote-pkg-state.env" >/dev/null 2>&1 || true
  /usr/sbin/pkgutil --forget com.ldq.remote.desktop.pkg >/dev/null 2>&1 || true
fi

if [ "$PURGE_DATA" = "1" ]; then
  if [ "$(/usr/bin/id -u)" -eq 0 ]; then
    /bin/rm -rf "/Library/Application Support/ldq-remote" >/dev/null 2>&1 || true
  fi
  if [ -n "$CONSOLE_HOME" ]; then
    /bin/rm -rf "$CONSOLE_HOME/Library/Application Support/ldq-remote" >/dev/null 2>&1 || true
  fi
fi

echo "=== $(/bin/date '+%Y-%m-%d %H:%M:%S') ldq-remote macOS uninstall completed ==="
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
	BundleStrModTimeUnix      int64
	InstStrModTimeUnix        int64
	BundleStrSHA256           string
	InstStrSHA256             string
	BundleTermHostModTimeUnix int64
	InstTermHostModTimeUnix   int64
	BundleTermHostSHA256      string
	InstTermHostSHA256        string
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
	if in.BundleTermHostSHA256 != "" && in.InstTermHostSHA256 == "" {
		return true, startNow, "termhost_binary_missing"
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
	if in.BundleTermHostSHA256 != "" && in.InstTermHostSHA256 != "" &&
		in.BundleTermHostSHA256 != in.InstTermHostSHA256 &&
		in.BundleTermHostModTimeUnix > in.InstTermHostModTimeUnix {
		return true, startNow, "termhost_binary_newer"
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
