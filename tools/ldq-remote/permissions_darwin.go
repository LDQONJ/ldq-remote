//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>
#include <ApplicationServices/ApplicationServices.h>
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>

static bool ldqHasMacAccessibility(void) {
	return AXIsProcessTrusted();
}

static bool ldqHasMacScreenRecording(void) {
	return CGPreflightScreenCaptureAccess();
}

static bool ldqShowMacFilePermissionAlert(
	const char *title,
	const char *message,
	const char *defaultBtn,
	const char *altBtn,
	const char *iconPath
) {
	CFMutableDictionaryRef dict = CFDictionaryCreateMutable(
		kCFAllocatorDefault,
		0,
		&kCFTypeDictionaryKeyCallBacks,
		&kCFTypeDictionaryValueCallBacks
	);
	if (!dict) {
		return false;
	}

	CFStringRef cfTitle = CFStringCreateWithCString(kCFAllocatorDefault, title ? title : "", kCFStringEncodingUTF8);
	CFStringRef cfMsg = CFStringCreateWithCString(kCFAllocatorDefault, message ? message : "", kCFStringEncodingUTF8);
	CFStringRef cfDef = CFStringCreateWithCString(kCFAllocatorDefault, defaultBtn ? defaultBtn : "OK", kCFStringEncodingUTF8);
	CFStringRef cfAlt = CFStringCreateWithCString(kCFAllocatorDefault, altBtn ? altBtn : "Cancel", kCFStringEncodingUTF8);
	CFURLRef cfIcon = NULL;

	if (cfTitle) {
		CFDictionarySetValue(dict, kCFUserNotificationAlertHeaderKey, cfTitle);
	}
	if (cfMsg) {
		CFDictionarySetValue(dict, kCFUserNotificationAlertMessageKey, cfMsg);
	}
	if (cfDef) {
		CFDictionarySetValue(dict, kCFUserNotificationDefaultButtonTitleKey, cfDef);
	}
	if (cfAlt) {
		CFDictionarySetValue(dict, kCFUserNotificationAlternateButtonTitleKey, cfAlt);
	}
	if (iconPath && iconPath[0] != '\0') {
		cfIcon = CFURLCreateFromFileSystemRepresentation(
			kCFAllocatorDefault,
			(const UInt8 *)iconPath,
			(CFIndex)strlen(iconPath),
			false
		);
		if (cfIcon) {
			CFDictionarySetValue(dict, kCFUserNotificationIconURLKey, cfIcon);
		}
	}

	SInt32 err = 0;
	CFUserNotificationRef notif = CFUserNotificationCreate(
		kCFAllocatorDefault,
		60.0,
		kCFUserNotificationNoteAlertLevel,
		&err,
		dict
	);

	bool openSettings = false;
	if (notif && err == 0) {
		CFOptionFlags flags = 0;
		SInt32 rc = CFUserNotificationReceiveResponse(notif, 60.0, &flags);
		if (rc == 0 && (flags & 0x3) == kCFUserNotificationDefaultResponse) {
			openSettings = true;
		}
	}

	if (notif) CFRelease(notif);
	if (cfIcon) CFRelease(cfIcon);
	if (cfAlt) CFRelease(cfAlt);
	if (cfDef) CFRelease(cfDef);
	if (cfMsg) CFRelease(cfMsg);
	if (cfTitle) CFRelease(cfTitle);
	CFRelease(dict);
	return openSettings;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	tunnel "com.ldq/ldq-tunnel"
)

// MacPermissionsStatus describes macOS TCC grants and system daemon capabilities.
type MacPermissionsStatus struct {
	ScreenRecordingGranted  bool `json:"screenRecordingGranted"`
	AccessibilityGranted    bool `json:"accessibilityGranted"`
	FullDiskAccessGranted   bool `json:"fullDiskAccessGranted"`
	SystemDaemonInstalled   bool `json:"systemDaemonInstalled"`
	SystemDaemonNeedsRepair bool `json:"systemDaemonNeedsRepair"`
	FileVaultEnabled        bool `json:"fileVaultEnabled"`
}

type cachedFileSHA struct {
	size      int64
	modTimeNs int64
	sum       string
}

var (
	fileSHACacheMu sync.Mutex
	fileSHACache   = make(map[string]cachedFileSHA)
)

func cachedFileSHA256(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", os.ErrInvalid
	}
	size := st.Size()
	modNs := st.ModTime().UnixNano()

	fileSHACacheMu.Lock()
	if hit, ok := fileSHACache[path]; ok && hit.size == size && hit.modTimeNs == modNs && hit.sum != "" {
		fileSHACacheMu.Unlock()
		return hit.sum, nil
	}
	fileSHACacheMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	fileSHACacheMu.Lock()
	fileSHACache[path] = cachedFileSHA{size: size, modTimeNs: modNs, sum: sum}
	fileSHACacheMu.Unlock()
	return sum, nil
}

func resolveDarwinDesktopBundleExeIfPresent() string {
	if exe, err := resolveDesktopExecutablePath(); err == nil && strings.TrimSpace(exe) != "" {
		clean := filepath.Clean(exe)
		if filepath.Base(clean) == "ldq-remote" && strings.EqualFold(filepath.Base(filepath.Dir(clean)), "MacOS") {
			if st, stErr := os.Stat(clean); stErr == nil && !st.IsDir() {
				return clean
			}
		}
	}
	if bundleSvc := FindTunnelBinaryPath(); bundleSvc != "" {
		cand := filepath.Join(filepath.Dir(bundleSvc), "ldq-remote")
		if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
			return cand
		}
	}
	const canonicalAppDesktop = "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote"
	if st, err := os.Stat(canonicalAppDesktop); err == nil && !st.IsDir() {
		return canonicalAppDesktop
	}
	return ""
}

func darwinSystemDaemonNeedsRepair() bool {
	// Legacy shared /Library/LaunchAgents/com.ldq.remote.agent.plist must be migrated.
	if _, err := os.Stat(tunnel.DarwinSystemSessionAgentPlistPath); err == nil {
		return true
	}

	lwRaw, err := os.ReadFile(tunnel.DarwinLoginWindowAgentPlistPath)
	if err != nil {
		return true
	}
	lwMeta, pErr := tunnel.ParseLaunchAgentPlistFull(lwRaw)
	if pErr != nil || lwMeta.LogPath != "" || len(lwMeta.ProgramArgs) == 0 {
		return true
	}

	if userPlistPath, uErr := tunnel.DarwinUserSessionAgentPlistPath(); uErr == nil && userPlistPath != "" {
		uRaw, urErr := os.ReadFile(userPlistPath)
		if urErr != nil {
			return true
		}
		uMeta, upErr := tunnel.ParseLaunchAgentPlistFull(uRaw)
		if upErr != nil || uMeta.LogPath != "" || len(uMeta.ProgramArgs) == 0 {
			return true
		}
		if _, stErr := os.Stat(uMeta.ProgramArgs[0]); stErr != nil {
			return true
		}
		if desktopExe := resolveDarwinDesktopBundleExeIfPresent(); desktopExe != "" && filepath.Clean(uMeta.ProgramArgs[0]) != filepath.Clean(desktopExe) {
			return true
		}
	}

	if bundleSvc := FindTunnelBinaryPath(); bundleSvc != "" {
		if resolvedSvc, rErr := filepath.EvalSymlinks(bundleSvc); rErr == nil && strings.TrimSpace(resolvedSvc) != "" {
			bundleSvc = resolvedSvc
		}
		var daemonExe string
		if dRaw, dErr := os.ReadFile(tunnel.DarwinSystemDaemonPlistPath); dErr == nil {
			if dMeta, dpErr := tunnel.ParseLaunchAgentPlistFull(dRaw); dpErr == nil && len(dMeta.ProgramArgs) > 0 {
				daemonExe = strings.TrimSpace(dMeta.ProgramArgs[0])
			}
		}
		if daemonExe == "" {
			return true
		}
		// Migrate legacy bare /Library/Application Support/ldq-remote/bin/ldq-remote-service
		// onto the signed LDQ远程后台服务.app bundle so System Settings shows our icon & Chinese name.
		if strings.Contains(bundleSvc, tunnel.DarwinServiceHelperAppName) && !strings.Contains(daemonExe, tunnel.DarwinServiceHelperAppName) {
			return true
		}
		if bSum, errB := cachedFileSHA256(bundleSvc); errB == nil {
			sSum, errS := cachedFileSHA256(daemonExe)
			if errS != nil || bSum != sSum {
				return true
			}
		}
		mainMacOSDir := resolveDarwinMainBundleMacOSDir(bundleSvc)
		if mainMacOSDir == "" {
			mainMacOSDir = filepath.Dir(bundleSvc)
		}
		bundleStreamer := resolveDarwinBundleHelperPath(mainMacOSDir, "ldq-remote-streamer")
		if bStrSum, errB := cachedFileSHA256(bundleStreamer); errB == nil {
			sysStreamer := filepath.Join(tunnel.DarwinSystemStateDir, "bin", "ldq-remote-streamer")
			sStrSum, errS := cachedFileSHA256(sysStreamer)
			if errS != nil || bStrSum != sStrSum {
				return true
			}
		}
	}

	return false
}

// QueryMacPermissions reads current Screen Recording, Accessibility, Full Disk Access, Daemon, and FileVault status.
func QueryMacPermissions() MacPermissionsStatus {
	_, err := os.Stat(tunnel.DarwinSystemDaemonPlistPath)
	daemonInstalled := err == nil
	return MacPermissionsStatus{
		ScreenRecordingGranted:  bool(C.ldqHasMacScreenRecording()),
		AccessibilityGranted:    bool(C.ldqHasMacAccessibility()),
		FullDiskAccessGranted:   tunnel.ProbeDarwinFullDiskAccessNonPrompting(),
		SystemDaemonInstalled:   daemonInstalled,
		SystemDaemonNeedsRepair: daemonInstalled && darwinSystemDaemonNeedsRepair(),
		FileVaultEnabled:        tunnel.QueryDarwinFileVaultActive(),
	}
}

// OpenMacPrivacySettingsPane opens System Settings directly on the requested Privacy & Security pane.
func OpenMacPrivacySettingsPane(kind string) error {
	target := "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "screen", "screen_recording", "screenrecording":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	case "full_disk", "fulldisk", "all_files", "allfiles", "files", "disk":
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles"
	}
	return exec.Command("open", target).Start()
}

func resolveDarwinAppIconPath() string {
	if desktopExe := resolveDarwinDesktopBundleExeIfPresent(); desktopExe != "" {
		cand := filepath.Join(filepath.Dir(filepath.Dir(desktopExe)), "Resources", "appicon.icns")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	const canonicalIcon = "/Applications/LDQ远程.app/Contents/Resources/appicon.icns"
	if st, err := os.Stat(canonicalIcon); err == nil && !st.IsDir() {
		return canonicalIcon
	}
	return ""
}

// ShowDarwinFilePermissionAlert presents a native macOS CoreFoundation alert (with app icon)
// guiding the Mac user to grant Full Disk Access to "LDQ远程" when a remote device hits EPERM.
func ShowDarwinFilePermissionAlert(peerName, targetPath string) {
	title := "LDQ远程：远程文件访问需要磁盘权限"
	who := strings.TrimSpace(peerName)
	if who == "" {
		who = "远程设备"
	} else {
		who = fmt.Sprintf("远程设备「%s」", who)
	}
	where := strings.TrimSpace(targetPath)
	if where != "" {
		base := filepath.Base(where)
		if base != "" && base != "." && base != "/" {
			where = base
		}
	}
	var message string
	if where != "" {
		message = fmt.Sprintf("%s正在访问「%s」，但 macOS 尚未授予「LDQ远程」相应访问权限。\n\n请点击「前往系统设置」，在「完全磁盘访问权限」中开启「LDQ远程」（若列表中暂无，可点左下角“+”选择「应用程序/LDQ远程」）。", who, where)
	} else {
		message = fmt.Sprintf("%s正在访问此 Mac 的文件，但 macOS 尚未授予「LDQ远程」完全磁盘访问权限。\n\n请点击「前往系统设置」，在「完全磁盘访问权限」中开启「LDQ远程」（若列表中暂无，可点左下角“+”选择「应用程序/LDQ远程」）。", who)
	}

	cTitle := C.CString(title)
	cMsg := C.CString(message)
	cDef := C.CString("前往系统设置")
	cAlt := C.CString("稍后")
	cIcon := C.CString(resolveDarwinAppIconPath())
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cMsg))
	defer C.free(unsafe.Pointer(cDef))
	defer C.free(unsafe.Pointer(cAlt))
	defer C.free(unsafe.Pointer(cIcon))

	if bool(C.ldqShowMacFilePermissionAlert(cTitle, cMsg, cDef, cAlt, cIcon)) {
		_ = OpenMacPrivacySettingsPane("full_disk")
	}
}
