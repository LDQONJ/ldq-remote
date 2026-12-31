//go:build darwin

package main

/*
#cgo LDFLAGS: -framework CoreAudio -framework CoreFoundation
#include <CoreAudio/CoreAudio.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>

static int ldq_ca_channel_count(AudioDeviceID dev, AudioObjectPropertyScope scope) {
    AudioObjectPropertyAddress a = {
        kAudioDevicePropertyStreamConfiguration,
        scope,
        kAudioObjectPropertyElementMain
    };
    UInt32 sz = 0;
    if (AudioObjectGetPropertyDataSize(dev, &a, 0, NULL, &sz) != noErr || sz == 0) {
        return 0;
    }
    AudioBufferList* abl = (AudioBufferList*)malloc(sz);
    if (!abl) return 0;
    int total = 0;
    if (AudioObjectGetPropertyData(dev, &a, 0, NULL, &sz, abl) == noErr) {
        for (UInt32 i = 0; i < abl->mNumberBuffers; ++i) {
            total += (int)abl->mBuffers[i].mNumberChannels;
        }
    }
    free(abl);
    return total;
}

static AudioDeviceID ldq_ca_find_uid(const char* uidUtf8) {
    if (!uidUtf8) return kAudioObjectUnknown;
    CFStringRef cf = CFStringCreateWithCString(NULL, uidUtf8, kCFStringEncodingUTF8);
    if (!cf) return kAudioObjectUnknown;
    AudioDeviceID dev = kAudioObjectUnknown;
    UInt32 sz = sizeof(dev);
    AudioObjectPropertyAddress a = {
        kAudioHardwarePropertyTranslateUIDToDevice,
        kAudioObjectPropertyScopeGlobal,
        kAudioObjectPropertyElementMain
    };
    OSStatus st = AudioObjectGetPropertyData(kAudioObjectSystemObject, &a, sizeof(cf), &cf, &sz, &dev);
    CFRelease(cf);
    if (st != noErr) return kAudioObjectUnknown;
    return dev;
}

static int ldq_ca_probe_mac_virtual_mic(int* outLdqActive, int* outBlackHoleAvail) {
    if (outLdqActive) *outLdqActive = 0;
    if (outBlackHoleAvail) *outBlackHoleAvail = 0;

    AudioDeviceID mic = ldq_ca_find_uid("com.ldq.remote.audio.mic");
    AudioDeviceID feed = ldq_ca_find_uid("com.ldq.remote.audio.feed");
    if (mic != kAudioObjectUnknown && feed != kAudioObjectUnknown) {
        if (ldq_ca_channel_count(mic, kAudioObjectPropertyScopeInput) > 0 &&
            ldq_ca_channel_count(feed, kAudioObjectPropertyScopeOutput) > 0) {
            if (outLdqActive) *outLdqActive = 1;
        }
    }

    AudioDeviceID bh = ldq_ca_find_uid("BlackHole2ch_UID");
    if (bh != kAudioObjectUnknown &&
        ldq_ca_channel_count(bh, kAudioObjectPropertyScopeInput) > 0 &&
        ldq_ca_channel_count(bh, kAudioObjectPropertyScopeOutput) > 0) {
        if (outBlackHoleAvail) *outBlackHoleAvail = 1;
    }
    return 0;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	macAudioDriverBundleName   = "LDQRemoteAudio.driver"
	macAudioDriverHALInstall   = "/Library/Audio/Plug-Ins/HAL/LDQRemoteAudio.driver"
	macAudioDriverBinaryRel    = "Contents/MacOS/LDQRemoteAudio"
)

func sha256FileHex(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func resolveBundledMacAudioDriverPath() string {
	cands := make([]string, 0, 4)
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
			exe = resolved
		}
		// LDQ远程.app/Contents/MacOS/ldq-remote -> LDQ远程.app/Contents/Resources/LDQRemoteAudio.driver
		contentsDir := filepath.Dir(filepath.Dir(exe))
		cands = append(cands, filepath.Join(contentsDir, "Resources", macAudioDriverBundleName))
		cands = append(cands, filepath.Join(filepath.Dir(exe), macAudioDriverBundleName))
	}
	cands = append(cands, filepath.Join("/Applications/LDQ远程.app/Contents/Resources", macAudioDriverBundleName))
	for _, c := range cands {
		if st, err := os.Stat(filepath.Join(c, macAudioDriverBinaryRel)); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func probeMacAudioDriverStatus() MacAudioDriverStatus {
	installedBin := filepath.Join(macAudioDriverHALInstall, macAudioDriverBinaryRel)
	installedSHA := sha256FileHex(installedBin)
	installed := installedSHA != ""

	bundledPath := resolveBundledMacAudioDriverPath()
	bundledSHA := ""
	if bundledPath != "" {
		bundledSHA = sha256FileHex(filepath.Join(bundledPath, macAudioDriverBinaryRel))
	}
	bundledAvail := bundledSHA != ""
	updateAvail := installed && bundledAvail && installedSHA != bundledSHA

	var ldqActive C.int
	var bhAvail C.int
	C.ldq_ca_probe_mac_virtual_mic(&ldqActive, &bhAvail)

	return classifyMacAudioDriverStatus(macAudioDriverProbe{
		Installed:          installed,
		Active:             ldqActive != 0,
		BundledAvailable:   bundledAvail,
		UpdateAvailable:    updateAvail,
		BlackHoleAvailable: bhAvail != 0,
	})
}

func shellSingleQuoteDarwin(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func runPrivilegedDarwinShell(script string) error {
	if os.Geteuid() == 0 {
		out, err := exec.Command("/bin/bash", "-c", script).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("%s", msg)
			}
			return err
		}
		return nil
	}
	escaped := strings.ReplaceAll(script, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	osa := fmt.Sprintf(`do shell script "%s" with administrator privileges`, escaped)
	out, err := exec.Command("/usr/bin/osascript", "-e", osa).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "-128") || strings.Contains(strings.ToLower(msg), "user canceled") {
			return errors.New("已取消管理员授权")
		}
		if msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

// GetMacAudioDriverStatus checks whether LDQRemoteAudio.driver is installed and loaded by coreaudiod.
func (a *App) GetMacAudioDriverStatus() MacAudioDriverStatus {
	return probeMacAudioDriverStatus()
}

// InstallMacAudioDriver installs or updates LDQRemoteAudio.driver into /Library/Audio/Plug-Ins/HAL/
// and reloads coreaudiod so it takes effect immediately without rebooting.
func (a *App) InstallMacAudioDriver() (MacAudioDriverActionResult, error) {
	src := resolveBundledMacAudioDriverPath()
	if src == "" {
		// If already installed on disk but not loaded by coreaudiod, offer a reload.
		if _, err := os.Stat(filepath.Join(macAudioDriverHALInstall, macAudioDriverBinaryRel)); err == nil {
			script := fmt.Sprintf(
				"/usr/sbin/chown -R root:wheel %s && /usr/bin/xattr -cr %s && /usr/bin/killall -9 coreaudiod",
				shellSingleQuoteDarwin(macAudioDriverHALInstall),
				shellSingleQuoteDarwin(macAudioDriverHALInstall),
			)
			if err := runPrivilegedDarwinShell(script); err != nil {
				return MacAudioDriverActionResult{}, err
			}
			st := waitMacAudioDriverState(true, 3*time.Second)
			return MacAudioDriverActionResult{
				Message: "已重新加载虚拟麦克风驱动",
				Status:  st,
			}, nil
		}
		return MacAudioDriverActionResult{}, errors.New("未在应用包内找到 LDQRemoteAudio.driver，请通过正式 .pkg 安装包重新安装 LDQ远程")
	}

	script := fmt.Sprintf(
		"/bin/mkdir -p /Library/Audio/Plug-Ins/HAL && /bin/rm -rf %s && /usr/bin/ditto %s %s && /usr/sbin/chown -R root:wheel %s && /usr/bin/xattr -cr %s && /usr/bin/killall -9 coreaudiod",
		shellSingleQuoteDarwin(macAudioDriverHALInstall),
		shellSingleQuoteDarwin(src),
		shellSingleQuoteDarwin(macAudioDriverHALInstall),
		shellSingleQuoteDarwin(macAudioDriverHALInstall),
		shellSingleQuoteDarwin(macAudioDriverHALInstall),
	)
	if err := runPrivilegedDarwinShell(script); err != nil {
		return MacAudioDriverActionResult{}, err
	}

	st := waitMacAudioDriverState(true, 3*time.Second)
	msg := "虚拟麦克风驱动已安装并生效"
	if !st.Active {
		msg = "驱动已安装，若仍未显示请稍候几秒点击“重新检测”"
	}
	return MacAudioDriverActionResult{
		Message: msg,
		Status:  st,
	}, nil
}

// UninstallMacAudioDriver removes LDQRemoteAudio.driver from /Library/Audio/Plug-Ins/HAL/ and reloads coreaudiod.
func (a *App) UninstallMacAudioDriver() (MacAudioDriverActionResult, error) {
	if _, err := os.Stat(macAudioDriverHALInstall); os.IsNotExist(err) {
		st := probeMacAudioDriverStatus()
		return MacAudioDriverActionResult{
			Message: "虚拟麦克风驱动尚未安装",
			Status:  st,
		}, nil
	}
	script := fmt.Sprintf(
		"/bin/rm -rf %s && /usr/bin/killall -9 coreaudiod",
		shellSingleQuoteDarwin(macAudioDriverHALInstall),
	)
	if err := runPrivilegedDarwinShell(script); err != nil {
		return MacAudioDriverActionResult{}, err
	}
	st := waitMacAudioDriverState(false, 3*time.Second)
	return MacAudioDriverActionResult{
		Message: "已卸载虚拟麦克风驱动",
		Status:  st,
	}, nil
}

func waitMacAudioDriverState(expectActive bool, timeout time.Duration) MacAudioDriverStatus {
	deadline := time.Now().Add(timeout)
	var st MacAudioDriverStatus
	for {
		time.Sleep(350 * time.Millisecond)
		st = probeMacAudioDriverStatus()
		if st.Active == expectActive || time.Now().After(deadline) {
			return st
		}
	}
}
