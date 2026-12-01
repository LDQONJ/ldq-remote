//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modAdvapi32     = windows.NewLazySystemDLL("advapi32.dll")
	procCredWriteW  = modAdvapi32.NewProc("CredWriteW")
	procCredDeleteW = modAdvapi32.NewProc("CredDeleteW")
	procCredReadW   = modAdvapi32.NewProc("CredReadW")
	procCredFree    = modAdvapi32.NewProc("CredFree")
)

const (
	winCredTypeGeneric    uint32 = 1
	winCredPersistSession uint32 = 1
	winErrNotFound               = windows.Errno(1168)
)

type winCredentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	_                  uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

func encodeUTF16LENoBOMNoNul(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, len(u16)*2)
	for i, v := range u16 {
		out[i*2] = byte(v)
		out[i*2+1] = byte(v >> 8)
	}
	return out
}

func writeTemporaryRdpCredential(target, username, password string) error {
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	userPtr, err := windows.UTF16PtrFromString(username)
	if err != nil {
		return err
	}
	blob := encodeUTF16LENoBOMNoNul(password)
	defer clear(blob)

	cred := winCredentialW{
		Type:       winCredTypeGeneric,
		TargetName: targetPtr,
		Persist:    winCredPersistSession,
		UserName:   userPtr,
	}
	if len(blob) > 0 {
		cred.CredentialBlobSize = uint32(len(blob))
		cred.CredentialBlob = &blob[0]
	}
	r1, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(targetPtr)
	runtime.KeepAlive(userPtr)
	runtime.KeepAlive(blob)
	runtime.KeepAlive(&cred)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func readTemporaryRdpCredentialForTest(target string) (username, password string, persist uint32, err error) {
	targetPtr, pErr := windows.UTF16PtrFromString(target)
	if pErr != nil {
		return "", "", 0, pErr
	}
	var pCred *winCredentialW
	r1, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(winCredTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&pCred)),
	)
	runtime.KeepAlive(targetPtr)
	if r1 == 0 {
		return "", "", 0, callErr
	}
	defer func() {
		_, _, _ = procCredFree.Call(uintptr(unsafe.Pointer(pCred)))
	}()

	if pCred.UserName != nil {
		username = windows.UTF16PtrToString(pCred.UserName)
	}
	persist = pCred.Persist
	if pCred.CredentialBlob != nil && pCred.CredentialBlobSize > 0 {
		raw := unsafe.Slice(pCred.CredentialBlob, pCred.CredentialBlobSize)
		u16 := make([]uint16, len(raw)/2)
		for i := range u16 {
			u16[i] = uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
		}
		password = string(utf16.Decode(u16))
	}
	return username, password, persist, nil
}

type rdpLaunchResult struct {
	Cmd          *exec.Cmd
	RdpFilePath  string
	CredTarget   string
	ViewerBridge *viewerSessionBridge
	UsingBuiltIn bool
}

// LaunchPreferredRemoteViewer launches the integrated native viewer when available,
// falling back to system mstsc.exe in RDP mode if ldq-remote-viewer.exe cannot be found.
func LaunchPreferredRemoteViewer(app *App, profile RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
	if viewerExe := FindViewerBinaryPath(); viewerExe != "" {
		return launchBuiltInViewerProcess(app, viewerExe, profile, targetHost, targetPort)
	}
	if profile.SessionProtocol == SessionProtocolDirectStream {
		return rdpLaunchResult{}, errors.New("未找到内置远控查看器 ldq-remote-viewer.exe，无法启动串流会话")
	}
	return LaunchWindowsRDP(profile, targetHost, targetPort)
}

// BuildRDPFileContent generates standard Microsoft RDP (.rdp) settings matching the profile.
func BuildRDPFileContent(profile RemoteHostProfile, targetHost string, targetPort int) string {
	host := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(targetHost, "["), "]"))
	if targetPort <= 0 || targetPort > 65535 {
		targetPort = 3389
	}

	addrSpec := host
	if strings.Contains(host, ":") {
		addrSpec = fmt.Sprintf("[%s]:%d", host, targetPort)
	} else {
		addrSpec = fmt.Sprintf("%s:%d", host, targetPort)
	}

	screenMode := 1
	if profile.Fullscreen {
		screenMode = 2
	}
	audioMode := 2
	if profile.RedirectAudio {
		audioMode = 0
	}
	clipMode := 0
	if profile.RedirectClipboard {
		clipMode = 1
	}
	dynRes := 0
	if profile.DynamicResolution {
		dynRes = 1
	}
	smartSizing := 0
	if (profile.Width > 0 && profile.Height > 0) || !profile.DynamicResolution {
		smartSizing = 1
	}
	keyboardHook := 0
	if profile.InterceptSystemKeys {
		keyboardHook = 1
	}
	promptCreds := 1
	if strings.TrimSpace(profile.Username) != "" && profile.Password != "" {
		promptCreds = 0
	}

	lines := []string{
		fmt.Sprintf("full address:s:%s", addrSpec),
		fmt.Sprintf("server port:i:%d", targetPort),
		fmt.Sprintf("screen mode id:i:%d", screenMode),
		"use multimon:i:0",
		"authentication level:i:2",
		"negotiate security layer:i:1",
		fmt.Sprintf("prompt for credentials:i:%d", promptCreds),
		fmt.Sprintf("audiomode:i:%d", audioMode),
		fmt.Sprintf("redirectclipboard:i:%d", clipMode),
		fmt.Sprintf("dynamic resolution:i:%d", dynRes),
		fmt.Sprintf("keyboardhook:i:%d", keyboardHook),
		fmt.Sprintf("smart sizing:i:%d", smartSizing),
		"autoreconnection enabled:i:1",
		"networkautodetect:i:1",
		"bandwidthautodetect:i:1",
		"compression:i:1",
		"session bpp:i:32",
	}

	if profile.Width > 0 && profile.Height > 0 {
		lines = append(lines,
			fmt.Sprintf("desktopwidth:i:%d", profile.Width),
			fmt.Sprintf("desktopheight:i:%d", profile.Height),
		)
	}
	if profile.ScalePercent >= 100 {
		lines = append(lines, fmt.Sprintf("desktopscalefactor:i:%d", profile.ScalePercent))
	}
	if u := strings.TrimSpace(profile.Username); u != "" {
		lines = append(lines, fmt.Sprintf("username:s:%s", u))
	}
	if d := strings.TrimSpace(profile.Domain); d != "" {
		lines = append(lines, fmt.Sprintf("domain:s:%s", d))
	}

	return strings.Join(lines, "\r\n") + "\r\n"
}

func encodeUTF16LEWithBOM(s string) []byte {
	runes := []rune(s)
	u16 := utf16.Encode(runes)
	out := make([]byte, 2+len(u16)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for i, v := range u16 {
		out[2+i*2] = byte(v)
		out[2+i*2+1] = byte(v >> 8)
	}
	return out
}

func formatCmdkeyUsername(username, domain string) string {
	u := strings.TrimSpace(username)
	d := strings.TrimSpace(domain)
	if d == "" || strings.Contains(u, `\`) || strings.Contains(u, "@") {
		return u
	}
	return d + `\` + u
}

// LaunchWindowsRDP writes optional temporary cmdkey credentials, creates a temporary UTF-16LE .rdp file,
// and launches mstsc.exe directly against it.
func LaunchWindowsRDP(profile RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
	host := strings.TrimSpace(targetHost)
	if host == "" {
		return rdpLaunchResult{}, errors.New("目标地址不能为空")
	}
	mstscPath, err := exec.LookPath("mstsc.exe")
	if err != nil {
		mstscPath = filepath.Join(os.Getenv("SystemRoot"), "System32", "mstsc.exe")
		if _, statErr := os.Stat(mstscPath); statErr != nil {
			return rdpLaunchResult{}, fmt.Errorf("未找到 Windows 远程桌面组件 mstsc.exe: %w", err)
		}
	}

	credTarget := ""
	cleanHost := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if u := strings.TrimSpace(profile.Username); u != "" && profile.Password != "" {
		credTarget = "TERMSRV/" + cleanHost
		cmdUser := formatCmdkeyUsername(u, profile.Domain)
		if cErr := writeTemporaryRdpCredential(credTarget, cmdUser, profile.Password); cErr != nil {
			return rdpLaunchResult{}, fmt.Errorf("写入 Windows RDP 凭据失败: %w", cErr)
		}
	}

	rdpBody := BuildRDPFileContent(profile, cleanHost, targetPort)
	rdpPath := filepath.Join(os.TempDir(), fmt.Sprintf("ldq-rdp-%s-%d.rdp", profile.ID, time.Now().UnixNano()))
	if err := os.WriteFile(rdpPath, encodeUTF16LEWithBOM(rdpBody), 0o600); err != nil {
		if credTarget != "" && strings.EqualFold(credTarget, "TERMSRV/127.0.0.1") {
			DeleteTemporaryRdpCredential(credTarget)
		}
		return rdpLaunchResult{}, fmt.Errorf("生成临时 RDP 配置文件失败: %w", err)
	}

	cmd := exec.Command(mstscPath, rdpPath)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(rdpPath)
		if credTarget != "" && strings.EqualFold(credTarget, "TERMSRV/127.0.0.1") {
			DeleteTemporaryRdpCredential(credTarget)
		}
		return rdpLaunchResult{}, fmt.Errorf("启动 mstsc.exe 失败: %w", err)
	}

	return rdpLaunchResult{
		Cmd:         cmd,
		RdpFilePath: rdpPath,
		CredTarget:  credTarget,
	}, nil
}

func DeleteTemporaryRdpCredential(credTarget string) {
	trimmed := strings.TrimSpace(credTarget)
	if trimmed == "" {
		return
	}
	targetPtr, err := windows.UTF16PtrFromString(trimmed)
	if err != nil {
		return
	}
	_, _, _ = procCredDeleteW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(winCredTypeGeneric),
		0,
	)
	runtime.KeepAlive(targetPtr)
}
