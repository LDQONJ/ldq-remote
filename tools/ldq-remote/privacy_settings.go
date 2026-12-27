package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	stdruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	PrivacySettingsVersion = 1
	PrivacyModeOff         = "off"
	PrivacyModeScreensaver = "screensaver"

	PrivacyFitContain = "contain"
	PrivacyFitCover   = "cover"
	PrivacyFitCenter  = "center"
	PrivacyFitStretch = "stretch"

	PrivacyBuiltinLogoID = "builtin-logo"

	privacySettingsFileName = "privacy_settings.json"
	privacyActiveConfName   = "privacy_active.conf"
	privacyImagesDirName    = "privacy_images"
	maxPrivacyImageBytes    = 20 * 1024 * 1024 // 20 MiB
	maxCustomPrivacyImages  = 32
	maxPrivacyDisplayCfgs   = 64
	privacyImageURLPrefix   = "/privacy-image/"
)

var (
	privacySettingsMu  sync.Mutex
	privacyBaseDirHook func() string // unit tests override
)

// PrivacyCustomImage describes one user-imported screensaver image persisted locally on the host.
type PrivacyCustomImage struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	FileName  string `json:"fileName"`
	MimeType  string `json:"mimeType,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	AddedAt   int64  `json:"addedAt"`
}

// PrivacyDisplayOverride stores per-physical-display image selection, fit mode, and normalized cover crop position (0..1, default 0.5).
type PrivacyDisplayOverride struct {
	SelectedID   string   `json:"selectedId,omitempty"`
	FitMode      string   `json:"fitMode"`
	CoverOffsetX *float64 `json:"coverOffsetX,omitempty"`
	CoverOffsetY *float64 `json:"coverOffsetY,omitempty"`
}

// PrivacyDisplayOverrideView is the normalized per-display config returned to the frontend.
type PrivacyDisplayOverrideView struct {
	SelectedID   string  `json:"selectedId"`
	FitMode      string  `json:"fitMode"`
	CoverOffsetX float64 `json:"coverOffsetX"`
	CoverOffsetY float64 `json:"coverOffsetY"`
}

// PrivacySettingsFile is the canonical JSON document shared between the desktop UI and macOS streamer.
type PrivacySettingsFile struct {
	Version        int                               `json:"version"`
	Mode           string                            `json:"mode"`
	FitMode        string                            `json:"fitMode"`
	SelectedID     string                            `json:"selectedId"`
	CustomImages   []PrivacyCustomImage              `json:"customImages"`
	DisplayConfigs map[string]PrivacyDisplayOverride `json:"displayConfigs,omitempty"`
}

// PrivacyPhysicalDisplay describes one active physical monitor (virtual displays excluded).
type PrivacyPhysicalDisplay struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	PosX         int    `json:"posX"`
	PosY         int    `json:"posY"`
	ScalePercent int    `json:"scalePercent"`
	IsPrimary    bool   `json:"isPrimary"`
	IsBuiltin    bool   `json:"isBuiltin"`
}

// PrivacyCustomImageView enriches a persisted image record with its local AssetServer preview URL.
type PrivacyCustomImageView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	MimeType   string `json:"mimeType"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	SizeBytes  int64  `json:"sizeBytes"`
	AddedAt    int64  `json:"addedAt"`
	PreviewURL string `json:"previewUrl"`
}

// PrivacySettingsUpdate is accepted from the frontend when changing mode, fit, cover crop, or selected item.
type PrivacySettingsUpdate struct {
	Mode         string   `json:"mode"`
	FitMode      string   `json:"fitMode"`
	SelectedID   string   `json:"selectedId"`
	DisplayID    string   `json:"displayId,omitempty"`
	CoverOffsetX *float64 `json:"coverOffsetX,omitempty"`
	CoverOffsetY *float64 `json:"coverOffsetY,omitempty"`
}

// PrivacySettingsView is returned to the desktop frontend for both the Settings row and modal.
type PrivacySettingsView struct {
	Platform           string                                `json:"platform"`
	SupportsDisplayOff bool                                  `json:"supportsDisplayOff"`
	Mode               string                                `json:"mode"`
	FitMode            string                                `json:"fitMode"`
	SelectedID         string                                `json:"selectedId"`
	DisplayConfigs     map[string]PrivacyDisplayOverrideView `json:"displayConfigs"`
	CustomImages       []PrivacyCustomImageView              `json:"customImages"`
	Displays           []PrivacyPhysicalDisplay              `json:"displays"`
}

func privacySupportsDisplayOffForOS(goos string) bool {
	return goos == "windows" || goos == "linux"
}

func defaultPrivacyModeForOS(goos string) string {
	return PrivacyModeOff
}

func normalizePrivacyModeForOS(goos, mode string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == PrivacyModeScreensaver {
		return PrivacyModeScreensaver
	}
	return PrivacyModeOff
}

func normalizePrivacyFitMode(fit string) string {
	switch strings.ToLower(strings.TrimSpace(fit)) {
	case PrivacyFitCover:
		return PrivacyFitCover
	case PrivacyFitCenter:
		return PrivacyFitCenter
	case PrivacyFitStretch:
		return PrivacyFitStretch
	default:
		return PrivacyFitContain
	}
}

func privacyFloatPtr(v float64) *float64 {
	x := v
	return &x
}

func clampPrivacyOffset(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0.5
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func normalizePrivacyOffsetPtr(p *float64) *float64 {
	if p == nil {
		return privacyFloatPtr(0.5)
	}
	return privacyFloatPtr(clampPrivacyOffset(*p))
}

func normalizeDisplayKey(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func sanitizeDisplayConfigs(fallbackFit, fallbackSelected string, validIDs map[string]bool, raw map[string]PrivacyDisplayOverride) map[string]PrivacyDisplayOverride {
	if len(raw) == 0 {
		return map[string]PrivacyDisplayOverride{}
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]PrivacyDisplayOverride, len(raw))
	seenLower := make(map[string]string, len(raw))
	for _, k := range keys {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, exists := seenLower[lower]; exists {
			continue
		}
		if len(out) >= maxPrivacyDisplayCfgs {
			break
		}
		ov := raw[k]
		fit := ov.FitMode
		if strings.TrimSpace(fit) == "" {
			fit = fallbackFit
		}
		sel := strings.TrimSpace(ov.SelectedID)
		if sel == "" {
			sel = fallbackSelected
		} else if !validIDs[sel] {
			sel = PrivacyBuiltinLogoID
		}
		seenLower[lower] = trimmed
		out[trimmed] = PrivacyDisplayOverride{
			SelectedID:   sel,
			FitMode:      normalizePrivacyFitMode(fit),
			CoverOffsetX: normalizePrivacyOffsetPtr(ov.CoverOffsetX),
			CoverOffsetY: normalizePrivacyOffsetPtr(ov.CoverOffsetY),
		}
	}
	return out
}

func findDisplayConfigKey(cfgs map[string]PrivacyDisplayOverride, displayID string) string {
	target := normalizeDisplayKey(displayID)
	if target == "" {
		return ""
	}
	for k := range cfgs {
		if normalizeDisplayKey(k) == target {
			return k
		}
	}
	return strings.TrimSpace(displayID)
}

func isSafePrivacyFileName(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" || n == "." || n == ".." {
		return false
	}
	if strings.ContainsAny(n, `/\:*?"<>|`) {
		return false
	}
	return filepath.Base(n) == n
}

func privacyBaseDir() string {
	if privacyBaseDirHook != nil {
		return privacyBaseDirHook()
	}
	if stdruntime.GOOS == "windows" {
		if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
			return filepath.Join(pd, "ldq-remote")
		}
		if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
			return filepath.Join(cfgDir, "ldq-remote")
		}
		return filepath.Join(os.TempDir(), "ldq-remote")
	}
	if stdruntime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" && home != "/var/root" {
			return filepath.Join(home, "Library", "Application Support", "ldq-remote")
		}
		if u, err := user.Current(); err == nil && strings.TrimSpace(u.HomeDir) != "" {
			return filepath.Join(u.HomeDir, "Library", "Application Support", "ldq-remote")
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, "ldq-remote")
	}
	return filepath.Join(os.TempDir(), "ldq-remote")
}

func privacySettingsPath(baseDir string) string {
	return filepath.Join(baseDir, privacySettingsFileName)
}

func privacyActiveConfPath(baseDir string) string {
	return filepath.Join(baseDir, privacyActiveConfName)
}

func privacyImagesDir(baseDir string) string {
	return filepath.Join(baseDir, privacyImagesDirName)
}

func sanitizePrivacySettingsForOS(goos, baseDir string, raw PrivacySettingsFile) PrivacySettingsFile {
	baseFit := normalizePrivacyFitMode(raw.FitMode)
	out := PrivacySettingsFile{
		Version:      PrivacySettingsVersion,
		Mode:         normalizePrivacyModeForOS(goos, raw.Mode),
		FitMode:      baseFit,
		SelectedID:   strings.TrimSpace(raw.SelectedID),
		CustomImages: make([]PrivacyCustomImage, 0, len(raw.CustomImages)),
	}
	seen := make(map[string]struct{}, len(raw.CustomImages))
	validIDs := map[string]bool{PrivacyBuiltinLogoID: true}
	imgDir := privacyImagesDir(baseDir)

	for _, img := range raw.CustomImages {
		id := strings.TrimSpace(img.ID)
		if id == "" || id == PrivacyBuiltinLogoID || !isSafePrivacyFileName(img.FileName) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		fullPath := filepath.Join(imgDir, img.FileName)
		st, err := os.Stat(fullPath)
		if err != nil || st.IsDir() || st.Size() <= 0 {
			continue
		}
		seen[id] = struct{}{}
		img.ID = id
		img.Name = strings.TrimSpace(img.Name)
		if img.Name == "" {
			img.Name = img.FileName
		}
		img.SizeBytes = st.Size()
		if img.MimeType == "" {
			img.MimeType = privacyMimeForExt(filepath.Ext(img.FileName))
		}
		out.CustomImages = append(out.CustomImages, img)
		validIDs[id] = true
	}

	if out.SelectedID == "" || !validIDs[out.SelectedID] {
		out.SelectedID = PrivacyBuiltinLogoID
	}
	out.DisplayConfigs = sanitizeDisplayConfigs(baseFit, out.SelectedID, validIDs, raw.DisplayConfigs)
	return out
}

func loadPrivacySettingsLocked(goos, baseDir string) PrivacySettingsFile {
	def := PrivacySettingsFile{
		Version:        PrivacySettingsVersion,
		Mode:           defaultPrivacyModeForOS(goos),
		FitMode:        PrivacyFitContain,
		SelectedID:     PrivacyBuiltinLogoID,
		CustomImages:   []PrivacyCustomImage{},
		DisplayConfigs: map[string]PrivacyDisplayOverride{},
	}
	data, err := os.ReadFile(privacySettingsPath(baseDir))
	if err != nil {
		return def
	}
	var parsed PrivacySettingsFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return def
	}
	return sanitizePrivacySettingsForOS(goos, baseDir, parsed)
}

func resolvePrivacyImagePath(baseDir string, s PrivacySettingsFile, selectedID string) (resolvedID, imagePath string) {
	sel := strings.TrimSpace(selectedID)
	if sel != "" && sel != PrivacyBuiltinLogoID {
		for _, img := range s.CustomImages {
			if img.ID == sel && isSafePrivacyFileName(img.FileName) {
				candidate := filepath.Join(privacyImagesDir(baseDir), img.FileName)
				if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
					// Strip CR/LF from path defensively so line-based C++ parsing can never be injected.
					clean := strings.NewReplacer("\r", "", "\n", "").Replace(candidate)
					return sel, clean
				}
				break
			}
		}
	}
	return PrivacyBuiltinLogoID, ""
}

func formatPrivacyActiveConf(baseDir string, s PrivacySettingsFile) string {
	selected, imagePath := resolvePrivacyImagePath(baseDir, s, s.SelectedID)
	var b strings.Builder
	b.WriteString("version=1\n")
	b.WriteString("mode=")
	b.WriteString(s.Mode)
	b.WriteByte('\n')
	b.WriteString("fit=")
	b.WriteString(s.FitMode)
	b.WriteByte('\n')
	b.WriteString("selected=")
	b.WriteString(selected)
	b.WriteByte('\n')
	b.WriteString("image_path=")
	b.WriteString(imagePath)
	b.WriteByte('\n')
	if len(s.DisplayConfigs) > 0 {
		keys := make([]string, 0, len(s.DisplayConfigs))
		for k := range s.DisplayConfigs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		keyRepl := strings.NewReplacer("\r", "", "\n", "", "=", "")
		idRepl := strings.NewReplacer("\r", "", "\n", "", ",", "")
		for _, k := range keys {
			safeKey := keyRepl.Replace(strings.TrimSpace(k))
			if safeKey == "" {
				continue
			}
			ov := s.DisplayConfigs[k]
			ox := clampPrivacyOffset(0.5)
			oy := clampPrivacyOffset(0.5)
			if ov.CoverOffsetX != nil {
				ox = clampPrivacyOffset(*ov.CoverOffsetX)
			}
			if ov.CoverOffsetY != nil {
				oy = clampPrivacyOffset(*ov.CoverOffsetY)
			}
			dispSelRaw := ov.SelectedID
			if strings.TrimSpace(dispSelRaw) == "" {
				dispSelRaw = s.SelectedID
			}
			dispSel, dispImgPath := resolvePrivacyImagePath(baseDir, s, dispSelRaw)
			b.WriteString("display.")
			b.WriteString(safeKey)
			b.WriteByte('=')
			b.WriteString(normalizePrivacyFitMode(ov.FitMode))
			b.WriteByte(',')
			b.WriteString(strconv.FormatFloat(ox, 'f', 4, 64))
			b.WriteByte(',')
			b.WriteString(strconv.FormatFloat(oy, 'f', 4, 64))
			b.WriteByte(',')
			b.WriteString(idRepl.Replace(dispSel))
			b.WriteByte('\n')
			if dispImgPath != "" {
				b.WriteString("display_img.")
				b.WriteString(safeKey)
				b.WriteByte('=')
				b.WriteString(dispImgPath)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func writeFileAtomicBestEffort(targetPath string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ldq-priv-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		// Non-fatal on Windows NTFS.
		if stdruntime.GOOS != "windows" {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err == nil {
		cleanupTmp = false
		return nil
	}
	// Fallback overwrite if rename hit cross-owner ACL edge case on Windows ProgramData.
	if err := os.WriteFile(targetPath, content, perm); err != nil {
		return err
	}
	return nil
}

func savePrivacySettingsLocked(goos, baseDir string, raw PrivacySettingsFile) (PrivacySettingsFile, error) {
	norm := sanitizePrivacySettingsForOS(goos, baseDir, raw)
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return norm, err
	}
	payload, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return norm, err
	}
	payload = append(payload, '\n')
	if err := writeFileAtomicBestEffort(privacySettingsPath(baseDir), payload, 0o644); err != nil {
		return norm, err
	}
	if goos == "windows" || goos == "linux" {
		conf := []byte(formatPrivacyActiveConf(baseDir, norm))
		if err := writeFileAtomicBestEffort(privacyActiveConfPath(baseDir), conf, 0o644); err != nil {
			return norm, err
		}
	}
	return norm, nil
}

func privacyMimeForExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".bmp":
		return "image/bmp"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	default:
		return "application/octet-stream"
	}
}

func allowedPrivacyExt(ext string, goos string) (normExt, mime string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return ".png", "image/png", true
	case ".jpg", ".jpeg":
		return ".jpg", "image/jpeg", true
	case ".bmp":
		return ".bmp", "image/bmp", true
	case ".webp":
		return ".webp", "image/webp", true
	case ".heic":
		if goos == "darwin" {
			return ".heic", "image/heic", true
		}
		return "", "", false
	case ".heif":
		if goos == "darwin" {
			return ".heif", "image/heif", true
		}
		return "", "", false
	default:
		return "", "", false
	}
}

// inspectPrivacyImage validates basic magic bytes and extracts width/height without extra dependencies.
func inspectPrivacyImage(data []byte, ext string) (w, h int, ok bool) {
	if len(data) < 12 {
		return 0, 0, false
	}
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif":
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return 0, 0, false
		}
		return cfg.Width, cfg.Height, true
	case ".bmp":
		if data[0] != 'B' || data[1] != 'M' || len(data) < 26 {
			return 0, 0, false
		}
		bw := int32(binary.LittleEndian.Uint32(data[18:22]))
		bh := int32(binary.LittleEndian.Uint32(data[22:26]))
		if bh < 0 {
			bh = -bh
		}
		if bw <= 0 || bh <= 0 {
			return 0, 0, false
		}
		return int(bw), int(bh), true
	case ".webp":
		if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" || len(data) < 30 {
			return 0, 0, false
		}
		chunk := string(data[12:16])
		switch chunk {
		case "VP8X":
			if len(data) < 30 {
				return 0, 0, false
			}
			ww := int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
			wh := int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
			return ww, wh, ww > 0 && wh > 0
		case "VP8 ":
			if len(data) >= 30 && data[23] == 0x9d && data[24] == 0x01 && data[25] == 0x2a {
				ww := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3FFF)
				wh := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3FFF)
				return ww, wh, ww > 0 && wh > 0
			}
			return 0, 0, true
		case "VP8L":
			if len(data) >= 25 && data[20] == 0x2f {
				bits := binary.LittleEndian.Uint32(data[21:25])
				ww := int(bits&0x3FFF) + 1
				wh := int((bits>>14)&0x3FFF) + 1
				return ww, wh, ww > 0 && wh > 0
			}
			return 0, 0, true
		default:
			return 0, 0, true
		}
	case ".heic", ".heif":
		if len(data) >= 12 && string(data[4:8]) == "ftyp" {
			brand := strings.ToLower(string(data[8:12]))
			if strings.HasPrefix(brand, "hei") || strings.HasPrefix(brand, "mif") || strings.HasPrefix(brand, "msf") || strings.HasPrefix(brand, "hevc") {
				return 0, 0, true
			}
		}
		return 0, 0, false
	default:
		return 0, 0, false
	}
}

func newPrivacyImageID() string {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	return "img-" + strconv.FormatInt(time.Now().Unix(), 36) + "-" + hex.EncodeToString(rnd[:])
}

func buildPrivacySettingsView(goos string, s PrivacySettingsFile, displays []PrivacyPhysicalDisplay) PrivacySettingsView {
	if displays == nil {
		displays = []PrivacyPhysicalDisplay{}
	}
	imgs := make([]PrivacyCustomImageView, 0, len(s.CustomImages))
	for _, img := range s.CustomImages {
		mime := img.MimeType
		if mime == "" {
			mime = privacyMimeForExt(filepath.Ext(img.FileName))
		}
		imgs = append(imgs, PrivacyCustomImageView{
			ID:         img.ID,
			Name:       img.Name,
			MimeType:   mime,
			Width:      img.Width,
			Height:     img.Height,
			SizeBytes:  img.SizeBytes,
			AddedAt:    img.AddedAt,
			PreviewURL: fmt.Sprintf("%s%s?v=%d", privacyImageURLPrefix, img.ID, img.AddedAt),
		})
	}
	dispViews := make(map[string]PrivacyDisplayOverrideView, len(s.DisplayConfigs))
	for k, ov := range s.DisplayConfigs {
		ox := 0.5
		oy := 0.5
		if ov.CoverOffsetX != nil {
			ox = clampPrivacyOffset(*ov.CoverOffsetX)
		}
		if ov.CoverOffsetY != nil {
			oy = clampPrivacyOffset(*ov.CoverOffsetY)
		}
		dispSel := strings.TrimSpace(ov.SelectedID)
		if dispSel == "" {
			dispSel = s.SelectedID
		}
		dispViews[k] = PrivacyDisplayOverrideView{
			SelectedID:   dispSel,
			FitMode:      normalizePrivacyFitMode(ov.FitMode),
			CoverOffsetX: ox,
			CoverOffsetY: oy,
		}
	}
	return PrivacySettingsView{
		Platform:           goos,
		SupportsDisplayOff: privacySupportsDisplayOffForOS(goos),
		Mode:               s.Mode,
		FitMode:            s.FitMode,
		SelectedID:         s.SelectedID,
		DisplayConfigs:     dispViews,
		CustomImages:       imgs,
		Displays:           displays,
	}
}

func importPrivacyImageFile(goos, baseDir, srcPath string) (PrivacySettingsFile, error) {
	return importPrivacyImageFileForDisplay(goos, baseDir, srcPath, "")
}

func importPrivacyImageFileForDisplay(goos, baseDir, srcPath, displayID string) (PrivacySettingsFile, error) {
	cleanPath := strings.TrimSpace(srcPath)
	if cleanPath == "" {
		return PrivacySettingsFile{}, errors.New("未选择图片文件")
	}
	ext, mime, ok := allowedPrivacyExt(filepath.Ext(cleanPath), goos)
	if !ok {
		if goos == "darwin" {
			return PrivacySettingsFile{}, errors.New("仅支持 PNG / JPG / BMP / WebP / HEIC 图片")
		}
		return PrivacySettingsFile{}, errors.New("仅支持 PNG / JPG / BMP / WebP 图片")
	}
	st, err := os.Stat(cleanPath)
	if err != nil {
		return PrivacySettingsFile{}, fmt.Errorf("无法读取图片文件: %w", err)
	}
	if st.IsDir() {
		return PrivacySettingsFile{}, errors.New("请选择有效的图片文件")
	}
	if st.Size() <= 0 {
		return PrivacySettingsFile{}, errors.New("图片文件为空")
	}
	if st.Size() > maxPrivacyImageBytes {
		return PrivacySettingsFile{}, errors.New("图片文件过大（上限 20 MB）")
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return PrivacySettingsFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPrivacyImageBytes+1))
	if err != nil {
		return PrivacySettingsFile{}, err
	}
	if len(data) > maxPrivacyImageBytes {
		return PrivacySettingsFile{}, errors.New("图片文件过大（上限 20 MB）")
	}
	w, h, valid := inspectPrivacyImage(data, ext)
	if !valid {
		return PrivacySettingsFile{}, errors.New("图片格式无效或文件已损坏")
	}

	cur := loadPrivacySettingsLocked(goos, baseDir)
	if len(cur.CustomImages) >= maxCustomPrivacyImages {
		return PrivacySettingsFile{}, fmt.Errorf("最多可添加 %d 张自定义图片，请先删除部分图片", maxCustomPrivacyImages)
	}
	imgDir := privacyImagesDir(baseDir)
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		return PrivacySettingsFile{}, fmt.Errorf("创建图片目录失败: %w", err)
	}
	id := newPrivacyImageID()
	fileName := id + ext
	dstPath := filepath.Join(imgDir, fileName)
	if err := writeFileAtomicBestEffort(dstPath, data, 0o644); err != nil {
		return PrivacySettingsFile{}, fmt.Errorf("保存图片失败: %w", err)
	}
	displayName := strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath))
	if strings.TrimSpace(displayName) == "" {
		displayName = filepath.Base(cleanPath)
	}
	cur.CustomImages = append(cur.CustomImages, PrivacyCustomImage{
		ID:        id,
		Name:      displayName,
		FileName:  fileName,
		MimeType:  mime,
		Width:     w,
		Height:    h,
		SizeBytes: int64(len(data)),
		AddedAt:   time.Now().Unix(),
	})
	if dispID := strings.TrimSpace(displayID); dispID != "" {
		if cur.DisplayConfigs == nil {
			cur.DisplayConfigs = map[string]PrivacyDisplayOverride{}
		}
		key := findDisplayConfigKey(cur.DisplayConfigs, dispID)
		ov, exists := cur.DisplayConfigs[key]
		if !exists {
			ov = PrivacyDisplayOverride{
				SelectedID:   cur.SelectedID,
				FitMode:      normalizePrivacyFitMode(cur.FitMode),
				CoverOffsetX: privacyFloatPtr(0.5),
				CoverOffsetY: privacyFloatPtr(0.5),
			}
		}
		ov.SelectedID = id
		cur.DisplayConfigs[key] = ov
	} else {
		cur.SelectedID = id
	}
	saved, err := savePrivacySettingsLocked(goos, baseDir, cur)
	if err != nil {
		_ = os.Remove(dstPath)
		return PrivacySettingsFile{}, err
	}
	return saved, nil
}

func deletePrivacyImageByID(goos, baseDir, id string) (PrivacySettingsFile, error) {
	targetID := strings.TrimSpace(id)
	if targetID == "" || targetID == PrivacyBuiltinLogoID {
		return PrivacySettingsFile{}, errors.New("内置默认屏保不可删除")
	}
	cur := loadPrivacySettingsLocked(goos, baseDir)
	next := make([]PrivacyCustomImage, 0, len(cur.CustomImages))
	var removed *PrivacyCustomImage
	for i := range cur.CustomImages {
		img := cur.CustomImages[i]
		if img.ID == targetID {
			cp := img
			removed = &cp
			continue
		}
		next = append(next, img)
	}
	if removed == nil {
		return cur, nil
	}
	cur.CustomImages = next
	if cur.SelectedID == targetID {
		cur.SelectedID = PrivacyBuiltinLogoID
	}
	for k, ov := range cur.DisplayConfigs {
		if strings.TrimSpace(ov.SelectedID) == targetID {
			ov.SelectedID = PrivacyBuiltinLogoID
			cur.DisplayConfigs[k] = ov
		}
	}
	saved, err := savePrivacySettingsLocked(goos, baseDir, cur)
	if err != nil {
		return cur, err
	}
	if isSafePrivacyFileName(removed.FileName) {
		_ = os.Remove(filepath.Join(privacyImagesDir(baseDir), removed.FileName))
	}
	return saved, nil
}

// GetPrivacySettings returns persisted privacy settings plus live physical monitors.
func (a *App) GetPrivacySettings() (PrivacySettingsView, error) {
	privacySettingsMu.Lock()
	baseDir := privacyBaseDir()
	s := loadPrivacySettingsLocked(stdruntime.GOOS, baseDir)
	privacySettingsMu.Unlock()
	return buildPrivacySettingsView(stdruntime.GOOS, s, platformListPhysicalDisplays()), nil
}

// SavePrivacySettings updates privacy mode, per-display fit mode/cover crop, and selected screensaver.
func (a *App) SavePrivacySettings(req PrivacySettingsUpdate) (PrivacySettingsView, error) {
	privacySettingsMu.Lock()
	baseDir := privacyBaseDir()
	cur := loadPrivacySettingsLocked(stdruntime.GOOS, baseDir)
	applyPrivacySettingsUpdate(&cur, req)
	saved, err := savePrivacySettingsLocked(stdruntime.GOOS, baseDir, cur)
	privacySettingsMu.Unlock()
	if err != nil {
		return PrivacySettingsView{}, err
	}
	platformNotifyPrivacySettingsChanged()
	return buildPrivacySettingsView(stdruntime.GOOS, saved, platformListPhysicalDisplays()), nil
}

func applyPrivacySettingsUpdate(cur *PrivacySettingsFile, req PrivacySettingsUpdate) {
	if strings.TrimSpace(req.Mode) != "" {
		cur.Mode = req.Mode
	}
	if dispID := strings.TrimSpace(req.DisplayID); dispID != "" {
		if cur.DisplayConfigs == nil {
			cur.DisplayConfigs = map[string]PrivacyDisplayOverride{}
		}
		key := findDisplayConfigKey(cur.DisplayConfigs, dispID)
		ov, exists := cur.DisplayConfigs[key]
		if !exists {
			ov = PrivacyDisplayOverride{
				SelectedID:   cur.SelectedID,
				FitMode:      normalizePrivacyFitMode(cur.FitMode),
				CoverOffsetX: privacyFloatPtr(0.5),
				CoverOffsetY: privacyFloatPtr(0.5),
			}
		}
		if strings.TrimSpace(req.SelectedID) != "" {
			ov.SelectedID = req.SelectedID
		}
		if strings.TrimSpace(req.FitMode) != "" {
			ov.FitMode = normalizePrivacyFitMode(req.FitMode)
		}
		if req.CoverOffsetX != nil {
			ov.CoverOffsetX = privacyFloatPtr(clampPrivacyOffset(*req.CoverOffsetX))
		}
		if req.CoverOffsetY != nil {
			ov.CoverOffsetY = privacyFloatPtr(clampPrivacyOffset(*req.CoverOffsetY))
		}
		cur.DisplayConfigs[key] = ov
	} else {
		if strings.TrimSpace(req.SelectedID) != "" {
			cur.SelectedID = req.SelectedID
		}
		if strings.TrimSpace(req.FitMode) != "" {
			cur.FitMode = req.FitMode
		}
	}
}

// AddPrivacyImage opens a native file picker, validates & copies the image locally, and selects it.
// Returns (view, added, err); added=false means the user cancelled the dialog.
type AddPrivacyImageResult struct {
	View  PrivacySettingsView `json:"view"`
	Added bool                `json:"added"`
}

func (a *App) AddPrivacyImage() (AddPrivacyImageResult, error) {
	return a.AddPrivacyImageForDisplay("")
}

// AddPrivacyImageForDisplay imports a custom image and assigns it only to the specified display when non-empty.
func (a *App) AddPrivacyImageForDisplay(displayID string) (AddPrivacyImageResult, error) {
	pattern := "*.png;*.jpg;*.jpeg;*.bmp;*.webp"
	display := "图片文件 (*.png; *.jpg; *.jpeg; *.bmp; *.webp)"
	if stdruntime.GOOS == "darwin" {
		pattern = "*.png;*.jpg;*.jpeg;*.bmp;*.webp;*.heic;*.heif"
		display = "图片文件 (*.png; *.jpg; *.jpeg; *.bmp; *.webp; *.heic)"
	}
	selected, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择隐私屏保图片",
		Filters: []runtime.FileFilter{
			{DisplayName: display, Pattern: pattern},
		},
	})
	if err != nil {
		return AddPrivacyImageResult{}, err
	}
	if strings.TrimSpace(selected) == "" {
		view, gErr := a.GetPrivacySettings()
		return AddPrivacyImageResult{View: view, Added: false}, gErr
	}
	privacySettingsMu.Lock()
	baseDir := privacyBaseDir()
	saved, impErr := importPrivacyImageFileForDisplay(stdruntime.GOOS, baseDir, selected, displayID)
	privacySettingsMu.Unlock()
	if impErr != nil {
		return AddPrivacyImageResult{}, impErr
	}
	platformNotifyPrivacySettingsChanged()
	return AddPrivacyImageResult{
		View:  buildPrivacySettingsView(stdruntime.GOOS, saved, platformListPhysicalDisplays()),
		Added: true,
	}, nil
}

// DeletePrivacyImage removes a user-imported custom image and falls back to the built-in logo if needed.
func (a *App) DeletePrivacyImage(id string) (PrivacySettingsView, error) {
	privacySettingsMu.Lock()
	baseDir := privacyBaseDir()
	saved, err := deletePrivacyImageByID(stdruntime.GOOS, baseDir, id)
	privacySettingsMu.Unlock()
	if err != nil {
		return PrivacySettingsView{}, err
	}
	platformNotifyPrivacySettingsChanged()
	return buildPrivacySettingsView(stdruntime.GOOS, saved, platformListPhysicalDisplays()), nil
}

func (a *App) privacyImageHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !strings.HasPrefix(r.URL.Path, privacyImageURLPrefix) {
			http.NotFound(w, r)
			return
		}
		id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, privacyImageURLPrefix))
		if id == "" || id == PrivacyBuiltinLogoID || strings.ContainsAny(id, `/\`) {
			http.NotFound(w, r)
			return
		}
		privacySettingsMu.Lock()
		baseDir := privacyBaseDir()
		s := loadPrivacySettingsLocked(stdruntime.GOOS, baseDir)
		privacySettingsMu.Unlock()

		var target *PrivacyCustomImage
		for i := range s.CustomImages {
			if s.CustomImages[i].ID == id {
				cp := s.CustomImages[i]
				target = &cp
				break
			}
		}
		if target == nil || !isSafePrivacyFileName(target.FileName) {
			http.NotFound(w, r)
			return
		}
		fullPath := filepath.Join(privacyImagesDir(baseDir), target.FileName)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		mime := target.MimeType
		if mime == "" {
			mime = privacyMimeForExt(filepath.Ext(target.FileName))
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	})
}
