package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	macAudioDriverBinaryRel         = "Contents/MacOS/LDQRemoteAudio"
	macAudioDriverInfoPlistRel      = "Contents/Info.plist"
	macAudioDriverContentSHAInfoKey = "LDQDriverContentSHA256"
	// Restart AirPlayXPCHelper before coreaudiod so macOS 26.x does not keep
	// accumulating duplicate remote-driver interruption handlers across reloads.
	macCoreAudioReloadCmd = "(/usr/bin/killall -9 AirPlayXPCHelper >/dev/null 2>&1 || true) && /usr/bin/killall -9 coreaudiod"
)

// MacAudioDriverStatus reports local macOS virtual microphone driver readiness.
type MacAudioDriverStatus struct {
	State              string `json:"state"`
	Installed          bool   `json:"installed"`
	Active             bool   `json:"active"`
	BundledAvailable   bool   `json:"bundledAvailable"`
	UpdateAvailable    bool   `json:"updateAvailable"`
	BlackHoleAvailable bool   `json:"blackHoleAvailable"`
	Detail             string `json:"detail"`
}

// MacAudioDriverActionResult reports the outcome of installing or uninstalling LDQRemoteAudio.driver.
type MacAudioDriverActionResult struct {
	Message string               `json:"message"`
	Status  MacAudioDriverStatus `json:"status"`
}

type macAudioDriverProbe struct {
	Installed          bool
	Active             bool
	BundledAvailable   bool
	UpdateAvailable    bool
	BlackHoleAvailable bool
}

func classifyMacAudioDriverStatus(p macAudioDriverProbe) MacAudioDriverStatus {
	st := MacAudioDriverStatus{
		Installed:          p.Installed,
		Active:             p.Active,
		BundledAvailable:   p.BundledAvailable,
		UpdateAvailable:    p.UpdateAvailable,
		BlackHoleAvailable: p.BlackHoleAvailable,
	}
	switch {
	case p.Installed && p.Active && p.UpdateAvailable:
		st.State = "update_available"
		st.Detail = "LDQ Remote Microphone 已就绪，检测到随应用附带的新版驱动可一键更新"
	case p.Installed && p.Active:
		st.State = "ready"
		st.Detail = "已就绪（远端会议或录音软件请选择 LDQ Remote Microphone）"
	case p.Installed && !p.Active:
		st.State = "not_loaded"
		st.Detail = "已检测到驱动文件，但系统音频服务尚未加载，请点击“重新加载驱动”刷新 CoreAudio"
	case p.BlackHoleAvailable:
		st.State = "blackhole_fallback"
		st.Detail = "未安装内置驱动，当前可兼容使用 BlackHole 2ch；建议一键安装内置驱动以获得独立纯麦克风体验"
	default:
		st.State = "not_installed"
		if p.BundledAvailable {
			st.Detail = "未安装虚拟麦克风驱动（点击一键安装即可生效）"
		} else {
			st.Detail = "未安装虚拟麦克风驱动（请通过正式 .pkg 安装包安装或重新安装 LDQ远程.app）"
		}
	}
	return st
}

func sha256FileHex(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func parsePlistTopLevelString(data []byte, targetKey string) string {
	if len(data) == 0 || targetKey == "" {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dictDepth := 0
	expectValue := false
	for {
		tok, err := dec.Token()
		if err != nil {
			if err != io.EOF {
				return ""
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				dictDepth++
				if dictDepth > 1 {
					expectValue = false
				}
			case "key":
				if dictDepth == 1 {
					var key string
					if err := dec.DecodeElement(&key, &t); err != nil {
						return ""
					}
					expectValue = (key == targetKey)
				}
			case "string":
				if dictDepth == 1 && expectValue {
					var val string
					if err := dec.DecodeElement(&val, &t); err != nil {
						return ""
					}
					return strings.TrimSpace(val)
				}
			default:
				if dictDepth == 1 && expectValue {
					expectValue = false
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dict" && dictDepth > 0 {
				dictDepth--
				if dictDepth == 0 {
					return ""
				}
			}
		}
	}
	return ""
}

// readMacAudioDriverFingerprint returns a stable identity string for a driver bundle.
// It prefers LDQDriverContentSHA256 from Contents/Info.plist (ignoring app version and
// code-signature timestamps) and falls back to the raw binary SHA-256 for older bundles.
func readMacAudioDriverFingerprint(bundleDir string) string {
	if strings.TrimSpace(bundleDir) == "" {
		return ""
	}
	binPath := filepath.Join(bundleDir, macAudioDriverBinaryRel)
	if st, err := os.Stat(binPath); err != nil || st.IsDir() {
		return ""
	}
	if plistBytes, err := os.ReadFile(filepath.Join(bundleDir, macAudioDriverInfoPlistRel)); err == nil {
		if contentSHA := parsePlistTopLevelString(plistBytes, macAudioDriverContentSHAInfoKey); contentSHA != "" {
			return "content:" + contentSHA
		}
	}
	if binSHA := sha256FileHex(binPath); binSHA != "" {
		return "bin:" + binSHA
	}
	return ""
}
