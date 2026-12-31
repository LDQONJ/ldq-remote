package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"math/bits"
	"net/url"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"time"
)

const (
	clipboardMaxImageBytes = 128 * 1024 * 1024
	clipboardMaxImageDim   = 16384
	clipboardMaxPixels     = 64 * 1000 * 1000
	clipboardTempSubdir    = "ldq-remote-paste"
	clipboardTempMaxAge    = 24 * time.Hour
)

var pngMagicBytes = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// ClipboardPasteResult describes files or an image read from the system clipboard
// for entering console quick-send mode.
type ClipboardPasteResult struct {
	Kind  string   `json:"kind"` // "", "files", or "image"
	Paths []string `json:"paths,omitempty"`
}

var clipboardReadFilesOrImage = platformReadClipboardFilesOrImage

// ReadClipboardFilesOrImage inspects the native system clipboard for copied files
// (preferred) or an image, saving any clipboard image to a temporary PNG file and
// buffering the resulting paths in pendingDockOpenFiles for quick-send mode.
func (a *App) ReadClipboardFilesOrImage() (ClipboardPasteResult, error) {
	res, err := clipboardReadFilesOrImage()
	if err != nil {
		return ClipboardPasteResult{}, err
	}
	cleaned := normalizeExistingClipboardPaths(res.Paths)
	if len(cleaned) == 0 {
		return ClipboardPasteResult{}, nil
	}
	kind := res.Kind
	if kind != "image" && kind != "files" {
		kind = "files"
	}
	a.dockOpenMu.Lock()
	a.pendingDockOpenFiles = append([]string(nil), cleaned...)
	a.dockOpenMu.Unlock()
	return ClipboardPasteResult{
		Kind:  kind,
		Paths: cleaned,
	}, nil
}

func normalizeExistingClipboardPaths(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		clean := filepath.Clean(trimmed)
		if _, dup := seen[clean]; dup {
			continue
		}
		if _, err := os.Stat(clean); err != nil {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isValidPNGBytes(data []byte) bool {
	return len(data) > len(pngMagicBytes) && len(data) <= clipboardMaxImageBytes && bytes.HasPrefix(data, pngMagicBytes)
}

func pruneOldClipboardTempFiles(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-clipboardTempMaxAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "clipboard-") || !strings.HasSuffix(name, ".png") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func saveClipboardImagePNG(pngBytes []byte) (string, error) {
	if len(pngBytes) == 0 {
		return "", fmt.Errorf("剪贴板图片为空")
	}
	if len(pngBytes) > clipboardMaxImageBytes {
		return "", fmt.Errorf("剪贴板图片过大（超过 128 MB）")
	}
	if !bytes.HasPrefix(pngBytes, pngMagicBytes) {
		return "", fmt.Errorf("剪贴板图片数据不是有效的 PNG")
	}
	dir := filepath.Join(os.TempDir(), clipboardTempSubdir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	now := time.Now()
	pruneOldClipboardTempFiles(dir, now)

	base := now.Format("clipboard-20060102-150405")
	for i := 0; i < 100; i++ {
		name := base + ".png"
		if i > 0 {
			name = fmt.Sprintf("%s-%d.png", base, i)
		}
		fullPath := filepath.Join(dir, name)
		f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return "", err
		}
		_, werr := f.Write(pngBytes)
		cerr := f.Close()
		if werr != nil {
			_ = os.Remove(fullPath)
			return "", werr
		}
		if cerr != nil {
			_ = os.Remove(fullPath)
			return "", cerr
		}
		return fullPath, nil
	}
	return "", fmt.Errorf("无法创建临时图片文件")
}

// parseURIListClipboardPayload extracts local file paths from text/uri-list or
// x-special/gnome-copied-files clipboard payloads.
func parseURIListClipboardPayload(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	sawHeader := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !sawHeader && (trimmed == "copy" || trimmed == "cut") {
			sawHeader = true
			continue
		}
		sawHeader = true
		u, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(u.Scheme, "file") {
			continue
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			continue
		}
		p, err := url.PathUnescape(u.EscapedPath())
		if err != nil || p == "" {
			continue
		}
		if stdruntime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		out = append(out, filepath.FromSlash(p))
	}
	return out
}

func scaleMaskedChannel(v, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	shift := bits.TrailingZeros32(mask)
	shiftedMask := mask >> shift
	if shiftedMask == 0 {
		return 0
	}
	val := (v & mask) >> shift
	if shiftedMask == 255 {
		return uint8(val)
	}
	return uint8((uint64(val)*255 + uint64(shiftedMask)/2) / uint64(shiftedMask))
}

// decodeDIBToPNG converts Windows CF_DIB / CF_DIBV5 memory payloads (16/24/32bpp
// BI_RGB or BI_BITFIELDS, top-down or bottom-up) into PNG bytes.
func decodeDIBToPNG(dib []byte) ([]byte, error) {
	if len(dib) < 40 {
		return nil, fmt.Errorf("DIB 数据过短")
	}
	headerSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if headerSize < 40 || headerSize > len(dib) {
		return nil, fmt.Errorf("不支持的 DIB 头大小: %d", headerSize)
	}
	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawHeight := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	bitCount := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	clrUsed := int(binary.LittleEndian.Uint32(dib[32:36]))

	topDown := rawHeight < 0
	height := rawHeight
	if topDown {
		height = -height
	}
	if width <= 0 || height <= 0 || width > clipboardMaxImageDim || height > clipboardMaxImageDim {
		return nil, fmt.Errorf("不支持的 DIB 尺寸: %dx%d", width, height)
	}
	if int64(width)*int64(height) > clipboardMaxPixels {
		return nil, fmt.Errorf("DIB 像素数量超限")
	}

	const (
		biRGB       = 0
		biBitfields = 3
	)
	if compression != biRGB && compression != biBitfields {
		return nil, fmt.Errorf("不支持的 DIB 压缩格式: %d", compression)
	}
	if bitCount != 16 && bitCount != 24 && bitCount != 32 {
		return nil, fmt.Errorf("不支持的 DIB 位深: %d", bitCount)
	}

	offset := headerSize
	var rMask, gMask, bMask, aMask uint32
	if compression == biBitfields {
		if headerSize >= 56 {
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			aMask = binary.LittleEndian.Uint32(dib[52:56])
		} else {
			if offset+12 > len(dib) {
				return nil, fmt.Errorf("DIB 掩码数据不完整")
			}
			rMask = binary.LittleEndian.Uint32(dib[offset : offset+4])
			gMask = binary.LittleEndian.Uint32(dib[offset+4 : offset+8])
			bMask = binary.LittleEndian.Uint32(dib[offset+8 : offset+12])
			offset += 12
		}
	} else if bitCount == 16 {
		rMask, gMask, bMask = 0x7C00, 0x03E0, 0x001F
	} else if bitCount == 32 && headerSize >= 56 {
		// BITMAPV4HEADER / BITMAPV5HEADER may carry an explicit alpha mask even under BI_RGB.
		aMask = binary.LittleEndian.Uint32(dib[52:56])
	}

	if clrUsed > 0 {
		paletteBytes := clrUsed * 4
		if paletteBytes < 0 || offset+paletteBytes > len(dib) {
			return nil, fmt.Errorf("DIB 调色板数据不完整")
		}
		offset += paletteBytes
	}

	rowStride := ((width*bitCount + 31) / 32) * 4
	if int64(offset)+int64(rowStride)*int64(height) > int64(len(dib)) {
		return nil, fmt.Errorf("DIB 像素数据不完整")
	}

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	hasNonZeroAlpha := false
	for y := 0; y < height; y++ {
		srcY := y
		if !topDown {
			srcY = height - 1 - y
		}
		srcRow := dib[offset+srcY*rowStride : offset+(srcY+1)*rowStride]
		dstOff := y * img.Stride
		switch bitCount {
		case 24:
			for x := 0; x < width; x++ {
				s := x * 3
				d := dstOff + x*4
				img.Pix[d] = srcRow[s+2]
				img.Pix[d+1] = srcRow[s+1]
				img.Pix[d+2] = srcRow[s]
				img.Pix[d+3] = 255
			}
		case 32:
			if compression == biBitfields && (rMask|gMask|bMask) != 0 {
				for x := 0; x < width; x++ {
					px := binary.LittleEndian.Uint32(srcRow[x*4 : x*4+4])
					d := dstOff + x*4
					img.Pix[d] = scaleMaskedChannel(px, rMask)
					img.Pix[d+1] = scaleMaskedChannel(px, gMask)
					img.Pix[d+2] = scaleMaskedChannel(px, bMask)
					if aMask != 0 {
						a := scaleMaskedChannel(px, aMask)
						if a != 0 {
							hasNonZeroAlpha = true
						}
						img.Pix[d+3] = a
					} else {
						img.Pix[d+3] = 255
						hasNonZeroAlpha = true
					}
				}
			} else {
				for x := 0; x < width; x++ {
					s := x * 4
					d := dstOff + s
					img.Pix[d] = srcRow[s+2]
					img.Pix[d+1] = srcRow[s+1]
					img.Pix[d+2] = srcRow[s]
					a := srcRow[s+3]
					if a != 0 {
						hasNonZeroAlpha = true
					}
					img.Pix[d+3] = a
				}
			}
		case 16:
			for x := 0; x < width; x++ {
				px := uint32(binary.LittleEndian.Uint16(srcRow[x*2 : x*2+2]))
				d := dstOff + x*4
				img.Pix[d] = scaleMaskedChannel(px, rMask)
				img.Pix[d+1] = scaleMaskedChannel(px, gMask)
				img.Pix[d+2] = scaleMaskedChannel(px, bMask)
				img.Pix[d+3] = 255
			}
		}
	}

	// Many Windows apps write BGRX with all-zero alpha bytes into 32-bit DIBs.
	if bitCount == 32 && !hasNonZeroAlpha {
		for y := 0; y < height; y++ {
			dstOff := y * img.Stride
			for x := 0; x < width; x++ {
				img.Pix[dstOff+x*4+3] = 255
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
