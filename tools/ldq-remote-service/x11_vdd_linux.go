//go:build linux && !android

package tunnel

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	linuxX11VDDKindVKMS     = "vkms"
	linuxX11VDDKindDRMForce = "drm_force"
)

type drmConnectorInfo struct {
	CardName         string // e.g. "card0"
	CardNum          string // e.g. "0"
	ConnName         string // e.g. "Virtual-1", "HDMI-A-1"
	DriverName       string // e.g. "vkms", "i915", "amdgpu", "nvidia"
	Status           string // "connected" | "disconnected" | "unknown"
	StatusPath       string
	EDIDOverridePath string
}

var (
	linuxX11SysDRMRoot      = "/sys/class/drm"
	linuxX11DebugDRIRoot    = "/sys/kernel/debug/dri"
	linuxX11ProbeModinfoFn  = defaultProbeVKMSModinfo
	linuxX11LoadVKMSFn      = defaultLoadVKMSModule
	linuxX11HasRootOrSysFn  = func() bool { return os.Geteuid() == 0 || IsLinuxSystemServiceInstalled() }
)

func defaultProbeVKMSModinfo() bool {
	if _, err := os.Stat("/sys/module/vkms"); err == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "modinfo", "-n", "vkms")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

func defaultLoadVKMSModule() error {
	if _, err := os.Stat("/sys/module/vkms"); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "modprobe", "vkms")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("modprobe vkms failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readDRMCardDriverName(drmRoot, cardName string) string {
	// /sys/class/drm/cardN/device/driver -> .../drivers/i915 (or .../drivers/vkms via faux/platform)
	drvLink := filepath.Join(drmRoot, cardName, "device", "driver")
	if target, err := os.Readlink(drvLink); err == nil {
		base := strings.ToLower(filepath.Base(target))
		if base != "" {
			return base
		}
	}
	// Fallback: check symlink of /sys/class/drm/cardN (e.g., ../../devices/faux/vkms/drm/card0 or platform/vkms)
	if target, err := os.Readlink(filepath.Join(drmRoot, cardName)); err == nil {
		low := strings.ToLower(target)
		if strings.Contains(low, "/vkms/") || strings.Contains(low, "vkms") {
			return "vkms"
		}
	}
	return ""
}

func scanDRMConnectors(drmRoot, debugDRIRoot string) []drmConnectorInfo {
	entries, err := os.ReadDir(drmRoot)
	if err != nil {
		return nil
	}
	var out []drmConnectorInfo
	for _, de := range entries {
		name := de.Name()
		if !strings.HasPrefix(name, "card") {
			continue
		}
		dash := strings.IndexByte(name, '-')
		if dash <= 4 || dash+1 >= len(name) {
			continue
		}
		cardName := name[:dash]
		cardNum := cardName[4:]
		if _, err := strconv.Atoi(cardNum); err != nil {
			continue
		}
		connName := name[dash+1:]
		statusPath := filepath.Join(drmRoot, name, "status")
		rawSt, err := os.ReadFile(statusPath)
		if err != nil {
			continue
		}
		info := drmConnectorInfo{
			CardName:         cardName,
			CardNum:          cardNum,
			ConnName:         connName,
			DriverName:       readDRMCardDriverName(drmRoot, cardName),
			Status:           strings.ToLower(strings.TrimSpace(string(rawSt))),
			StatusPath:       statusPath,
			EDIDOverridePath: filepath.Join(debugDRIRoot, cardNum, connName, "edid_override"),
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CardName != out[j].CardName {
			return out[i].CardName < out[j].CardName
		}
		return out[i].ConnName < out[j].ConnName
	})
	return out
}

func findVKMSConnector(conns []drmConnectorInfo) (drmConnectorInfo, bool) {
	for _, c := range conns {
		lowConn := strings.ToLower(c.ConnName)
		if strings.HasPrefix(lowConn, "writeback") {
			continue
		}
		if c.DriverName == "vkms" || strings.HasPrefix(lowConn, "virtual") {
			return c, true
		}
	}
	return drmConnectorInfo{}, false
}

func drmForceConnectorPriority(connName string) int {
	low := strings.ToLower(connName)
	switch {
	case strings.HasPrefix(low, "hdmi"):
		return 100
	case strings.HasPrefix(low, "dvi"):
		return 80
	case strings.HasPrefix(low, "dp-"):
		return 60
	case strings.HasPrefix(low, "vga"):
		return 40
	default:
		return 0
	}
}

func selectFreeKMSConnector(conns []drmConnectorInfo) (drmConnectorInfo, bool) {
	bestIdx := -1
	bestPrio := 0
	for i, c := range conns {
		if c.Status != "disconnected" {
			continue
		}
		lowDrv := strings.ToLower(c.DriverName)
		if strings.Contains(lowDrv, "nvidia") || lowDrv == "vkms" {
			// NVIDIA X11 DDX ignores DRM sysfs force; VKMS is handled by Tier 1.
			continue
		}
		lowConn := strings.ToLower(c.ConnName)
		if strings.HasPrefix(lowConn, "writeback") || strings.HasPrefix(lowConn, "edp") || strings.HasPrefix(lowConn, "lvds") || strings.HasPrefix(lowConn, "dsi") {
			continue
		}
		prio := drmForceConnectorPriority(c.ConnName)
		if prio > bestPrio {
			bestPrio = prio
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return drmConnectorInfo{}, false
	}
	return conns[bestIdx], true
}

// probeLinuxX11VirtualDisplaySupport reports whether X11 dynamic virtual displays can be provided.
// Returns (ready, kindOrReason).
func probeLinuxX11VirtualDisplaySupport() (bool, string) {
	if !linuxX11HasRootOrSysFn() {
		return false, "当前 X11 会话需要系统级后台服务权限以启用虚拟屏"
	}
	conns := scanDRMConnectors(linuxX11SysDRMRoot, linuxX11DebugDRIRoot)
	if _, ok := findVKMSConnector(conns); ok || linuxX11ProbeModinfoFn() {
		return true, linuxX11VDDKindVKMS
	}
	if _, ok := selectFreeKMSConnector(conns); ok {
		return true, linuxX11VDDKindDRMForce
	}
	return false, "当前内核未提供 vkms 模块且无可用空闲 KMS 显示接口"
}

// buildVirtualEDID creates a valid 256-byte EDID 1.4 + CTA-861 (HDMI 2.0 600MHz) descriptor
// advertising "LDQ Virtual" with the requested resolution as preferred timing.
func buildVirtualEDID(width, height, fps int) []byte {
	if width < 640 || width > 4095 {
		width = 1920
	}
	if height < 480 || height > 4095 {
		height = 1080
	}
	width &^= 1
	height &^= 1
	if fps < 30 || fps > 120 {
		fps = 60
	}

	makeDTD := func(w, h, hz int) []byte {
		const (
			hBlank   = 160
			hSyncOff = 48
			hSyncW   = 32
			vFront   = 3
			vSyncW   = 6
		)
		hPeriodEst := (1000000.0/float64(hz) - 460.0) / float64(h)
		if hPeriodEst < 1.0 {
			hPeriodEst = 1.0
		}
		vbi := int(math.Floor(460.0/hPeriodEst)) + 1
		if vbi < vFront+vSyncW+6 {
			vbi = vFront + vSyncW + 6
		}
		hTot := w + hBlank
		vTot := h + vbi
		pclk10k := int(math.Round(float64(hTot) * float64(vTot) * float64(hz) / 10000.0))
		if pclk10k < 1 {
			pclk10k = 14850
		}
		if pclk10k > 65535 {
			pclk10k = 65535
		}
		b := make([]byte, 18)
		binary.LittleEndian.PutUint16(b[0:2], uint16(pclk10k))
		b[2] = byte(w & 0xFF)
		b[3] = byte(hBlank & 0xFF)
		b[4] = byte(((w>>8)&0x0F)<<4 | ((hBlank >> 8) & 0x0F))
		b[5] = byte(h & 0xFF)
		b[6] = byte(vbi & 0xFF)
		b[7] = byte(((h>>8)&0x0F)<<4 | ((vbi >> 8) & 0x0F))
		b[8] = byte(hSyncOff & 0xFF)
		b[9] = byte(hSyncW & 0xFF)
		b[10] = byte(((vFront & 0x0F) << 4) | (vSyncW & 0x0F))
		b[11] = byte((((hSyncOff >> 8) & 3) << 6) | (((hSyncW >> 8) & 3) << 4) | (((vFront >> 4) & 3) << 2) | ((vSyncW >> 4) & 3))
		hmm := int(math.Round(float64(w) * 25.4 / 96.0))
		vmm := int(math.Round(float64(h) * 25.4 / 96.0))
		if hmm > 4095 {
			hmm = 4095
		}
		if vmm > 4095 {
			vmm = 4095
		}
		b[12] = byte(hmm & 0xFF)
		b[13] = byte(vmm & 0xFF)
		b[14] = byte(((hmm>>8)&0x0F)<<4 | ((vmm >> 8) & 0x0F))
		b[17] = 0x1A // digital separate sync, +H -V
		return b
	}

	checksum := func(blk []byte) byte {
		var sum byte
		for i := 0; i < 127; i++ {
			sum += blk[i]
		}
		return byte(0 - sum)
	}

	base := make([]byte, 128)
	copy(base[0:8], []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00})
	// Manufacturer ID "LDQ": L=12, D=4, Q=17
	binary.BigEndian.PutUint16(base[8:10], uint16((12<<10)|(4<<5)|17))
	binary.LittleEndian.PutUint16(base[10:12], 0x0001)
	binary.LittleEndian.PutUint32(base[12:16], 0x20260001)
	base[16] = 1
	base[17] = 36 // 2026
	base[18] = 1  // EDID 1.4
	base[19] = 4
	base[20] = 0xA5 // digital, 8-bit
	base[21] = byte(math.Min(255, math.Max(10, math.Round(float64(width)*2.54/96.0))))
	base[22] = byte(math.Min(255, math.Max(10, math.Round(float64(height)*2.54/96.0))))
	base[23] = 120 // gamma 2.2
	base[24] = 0x06
	copy(base[25:35], []byte{0xEE, 0x91, 0xA3, 0x54, 0x4C, 0x99, 0x26, 0x0F, 0x50, 0x54})
	copy(base[35:38], []byte{0x21, 0x08, 0x00})
	for i := 38; i < 54; i += 2 {
		base[i] = 0x01
		base[i+1] = 0x01
	}
	copy(base[54:72], makeDTD(width, height, 60))
	copy(base[72:90], makeDTD(1920, 1080, 60))
	// Monitor Range Limits: 24-240Hz V, 15-255kHz H, 600MHz max pixel clock
	copy(base[90:108], []byte{0, 0, 0, 0xFD, 0, 24, 240, 15, 255, 60, 0, 0x0A, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20})
	// Monitor Name: "LDQ Virtual"
	copy(base[108:126], append([]byte{0, 0, 0, 0xFC, 0}, []byte("LDQ Virtual\n ")...))
	base[126] = 1
	base[127] = checksum(base)

	ext := make([]byte, 128)
	ext[0] = 0x02 // CTA-861
	ext[1] = 0x03 // rev 3
	// HDMI 1.4 VSDB (300MHz) + HDMI 2.0 HF-VSDB (600MHz)
	vsdb14 := []byte{0x67, 0x03, 0x0C, 0x00, 0x10, 0x00, 0x00, 0x3C}
	vsdb20 := []byte{0x67, 0xD8, 0x5D, 0xC4, 0x01, 0x78, 0x80, 0x00}
	dtdOff := 4 + len(vsdb14) + len(vsdb20)
	ext[2] = byte(dtdOff)
	ext[3] = 0x02
	copy(ext[4:], vsdb14)
	copy(ext[4+len(vsdb14):], vsdb20)
	copy(ext[dtdOff:dtdOff+18], makeDTD(2560, 1600, 60))
	copy(ext[dtdOff+18:dtdOff+36], makeDTD(2560, 1440, 60))
	ext[127] = checksum(ext)

	return append(base, ext...)
}

type linuxX11VDDController struct {
	mu               sync.Mutex
	acquired         bool
	kind             string
	cardName         string
	drmConn          string
	statusPath       string
	edidOverridePath string
	usedEDIDOverride bool
	drmRoot          string
	debugDRIRoot     string
}

func newLinuxX11VDDController() *linuxX11VDDController {
	return &linuxX11VDDController{
		drmRoot:      linuxX11SysDRMRoot,
		debugDRIRoot: linuxX11DebugDRIRoot,
	}
}

func (c *linuxX11VDDController) Acquire(reqW, reqH, reqFPS int) (kind, cardName, drmConn string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.acquired && c.statusPath != "" {
		// Refresh EDID override on drm_force if dimensions changed; VKMS uses XRandR modes directly.
		if c.kind == linuxX11VDDKindDRMForce && c.edidOverridePath != "" && reqW > 0 && reqH > 0 {
			edid := buildVirtualEDID(reqW, reqH, reqFPS)
			if wErr := os.WriteFile(c.edidOverridePath, edid, 0o644); wErr == nil {
				c.usedEDIDOverride = true
			}
		}
		_ = os.WriteFile(c.statusPath, []byte("on\n"), 0o644)
		return c.kind, c.cardName, c.drmConn, nil
	}

	// Tier 1: VKMS (upstream kernel virtual KMS — zero physical port dependency, no TMDS clock ceiling).
	conns := scanDRMConnectors(c.drmRoot, c.debugDRIRoot)
	vkmsConn, hasVKMS := findVKMSConnector(conns)
	if !hasVKMS && linuxX11ProbeModinfoFn() {
		if lErr := linuxX11LoadVKMSFn(); lErr != nil {
			log.Printf("[x11-vdd] modprobe vkms failed (will try KMS fallback): %v", lErr)
		} else {
			deadline := time.Now().Add(2500 * time.Millisecond)
			for time.Now().Before(deadline) {
				conns = scanDRMConnectors(c.drmRoot, c.debugDRIRoot)
				vkmsConn, hasVKMS = findVKMSConnector(conns)
				if hasVKMS {
					break
				}
				time.Sleep(80 * time.Millisecond)
			}
		}
	}
	if hasVKMS {
		if wErr := os.WriteFile(vkmsConn.StatusPath, []byte("on\n"), 0o644); wErr != nil {
			log.Printf("[x11-vdd] write status=on failed on %s: %v", vkmsConn.StatusPath, wErr)
		} else {
			c.acquired = true
			c.kind = linuxX11VDDKindVKMS
			c.cardName = vkmsConn.CardName
			c.drmConn = vkmsConn.ConnName
			c.statusPath = vkmsConn.StatusPath
			c.edidOverridePath = ""
			c.usedEDIDOverride = false
			log.Printf("[x11-vdd] acquired virtual display via VKMS (%s-%s)", c.cardName, c.drmConn)
			return c.kind, c.cardName, c.drmConn, nil
		}
	}

	// Tier 2: Free non-NVIDIA KMS DRM connector (HDMI-A preferred over DP).
	if freeConn, ok := selectFreeKMSConnector(conns); ok {
		usedEDID := false
		if freeConn.EDIDOverridePath != "" {
			if _, stErr := os.Stat(freeConn.EDIDOverridePath); stErr == nil {
				edid := buildVirtualEDID(reqW, reqH, reqFPS)
				if wErr := os.WriteFile(freeConn.EDIDOverridePath, edid, 0o644); wErr == nil {
					usedEDID = true
				}
			}
		}
		if wErr := os.WriteFile(freeConn.StatusPath, []byte("on\n"), 0o644); wErr != nil {
			if usedEDID {
				_ = os.WriteFile(freeConn.EDIDOverridePath, []byte("reset\n"), 0o644)
			}
			return "", "", "", fmt.Errorf("write status=on failed on %s: %w", freeConn.StatusPath, wErr)
		}
		c.acquired = true
		c.kind = linuxX11VDDKindDRMForce
		c.cardName = freeConn.CardName
		c.drmConn = freeConn.ConnName
		c.statusPath = freeConn.StatusPath
		c.edidOverridePath = freeConn.EDIDOverridePath
		c.usedEDIDOverride = usedEDID
		log.Printf("[x11-vdd] acquired virtual display via DRM connector force (%s-%s drv=%s edid=%v)",
			c.cardName, c.drmConn, freeConn.DriverName, usedEDID)
		return c.kind, c.cardName, c.drmConn, nil
	}

	return "", "", "", errors.New("no vkms or free KMS connector available")
}

func (c *linuxX11VDDController) Release() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.acquired {
		return nil
	}
	kind := c.kind
	card := c.cardName
	conn := c.drmConn
	statusPath := c.statusPath
	edidPath := c.edidOverridePath
	usedEDID := c.usedEDIDOverride

	c.acquired = false
	c.kind = ""
	c.cardName = ""
	c.drmConn = ""
	c.statusPath = ""
	c.edidOverridePath = ""
	c.usedEDIDOverride = false

	var firstErr error
	if statusPath != "" {
		targetStatus := "off\n"
		if kind == linuxX11VDDKindDRMForce {
			targetStatus = "detect\n"
		}
		if wErr := os.WriteFile(statusPath, []byte(targetStatus), 0o644); wErr != nil {
			firstErr = wErr
		}
	}
	if usedEDID && edidPath != "" {
		_ = os.WriteFile(edidPath, []byte("reset\n"), 0o644)
	}
	log.Printf("[x11-vdd] released virtual display (kind=%s %s-%s err=%v)", kind, card, conn, firstErr)
	return firstErr
}

func (c *linuxX11VDDController) IsAcquired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acquired
}

// ServeSocketPair services ACQUIRE/RELEASE/PING requests from an unprivileged ldq-remote-streamer
// over a dedicated Unix socketpair and guarantees automatic Release() if the child exits or crashes.
func (c *linuxX11VDDController) ServeSocketPair(parentFile *os.File) {
	if parentFile == nil {
		return
	}
	defer func() {
		_ = parentFile.Close()
		if c.IsAcquired() {
			log.Printf("[x11-vdd] streamer vdd control socket closed while virtual display active; auto-releasing")
			_ = c.Release()
		}
	}()

	sc := bufio.NewScanner(parentFile)
	sc.Buffer(make([]byte, 1024), 4096)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		cmd := strings.ToUpper(fields[0])
		switch cmd {
		case "PING":
			_, _ = parentFile.WriteString("OK\n")
		case "ACQUIRE":
			w, h, fps := 1920, 1080, 60
			if len(fields) >= 3 {
				if v, err := strconv.Atoi(fields[1]); err == nil && v > 0 {
					w = v
				}
				if v, err := strconv.Atoi(fields[2]); err == nil && v > 0 {
					h = v
				}
			}
			if len(fields) >= 4 {
				if v, err := strconv.Atoi(fields[3]); err == nil && v > 0 {
					fps = v
				}
			}
			kind, card, drmConn, err := c.Acquire(w, h, fps)
			if err != nil {
				_, _ = fmt.Fprintf(parentFile, "ERR reason=%s\n", strings.ReplaceAll(err.Error(), "\n", " "))
			} else {
				_, _ = fmt.Fprintf(parentFile, "OK kind=%s card=%s drm_conn=%s\n", kind, card, drmConn)
			}
		case "RELEASE":
			if err := c.Release(); err != nil {
				_, _ = fmt.Fprintf(parentFile, "ERR reason=%s\n", strings.ReplaceAll(err.Error(), "\n", " "))
			} else {
				_, _ = parentFile.WriteString("OK\n")
			}
		default:
			_, _ = parentFile.WriteString("ERR reason=unknown_command\n")
		}
	}
}

func createLinuxX11VDDSocketPair() (parentFile, childFile *os.File, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	// Go's exec.Cmd.ExtraFiles duplicates childFile onto fd 3+ without CLOEXEC in the child.
	parentFile = os.NewFile(uintptr(fds[0]), "ldq-vdd-ctl-parent")
	childFile = os.NewFile(uintptr(fds[1]), "ldq-vdd-ctl-child")
	return parentFile, childFile, nil
}

// cleanupOrphanedLinuxX11VirtualDisplay turns off any stale VKMS Virtual-* connector left online
// after an abnormal crash/reboot, while never turning off the sole display on a headless VKMS host.
func cleanupOrphanedLinuxX11VirtualDisplay() {
	if os.Geteuid() != 0 {
		return
	}
	conns := scanDRMConnectors(linuxX11SysDRMRoot, linuxX11DebugDRIRoot)
	if len(conns) == 0 {
		return
	}
	hasConnectedPhysical := false
	for _, c := range conns {
		lowConn := strings.ToLower(c.ConnName)
		if c.DriverName == "vkms" || strings.HasPrefix(lowConn, "virtual") || strings.HasPrefix(lowConn, "writeback") {
			continue
		}
		if c.Status == "connected" {
			hasConnectedPhysical = true
			break
		}
	}
	if !hasConnectedPhysical {
		return
	}
	for _, c := range conns {
		lowConn := strings.ToLower(c.ConnName)
		if (c.DriverName == "vkms" || strings.HasPrefix(lowConn, "virtual")) &&
			!strings.HasPrefix(lowConn, "writeback") &&
			c.Status == "connected" {
			if err := os.WriteFile(c.StatusPath, []byte("off\n"), 0o644); err == nil {
				log.Printf("[x11-vdd] cleaned up orphaned VKMS connector %s-%s -> off", c.CardName, c.ConnName)
			}
		}
	}
}
