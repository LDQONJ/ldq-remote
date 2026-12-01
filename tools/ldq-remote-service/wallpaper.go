package tunnel

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"strings"
	"unicode/utf16"
)

const (
	wallpaperThumbWidth  = 320
	wallpaperThumbHeight = 180
	wallpaperMaxSrcBytes = 32 * 1024 * 1024
)

// WallpaperSnapshot carries a compressed 16:9 desktop wallpaper thumbnail and its short digest.
type WallpaperSnapshot struct {
	JPEG []byte
	Hash string
}

// ComputeWallpaperHash returns a 16-character SHA-256 hex digest for thumbnail bytes.
func ComputeWallpaperHash(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// EncodeWallpaperThumbnailJPEG decodes an image stream (JPEG/PNG/GIF/BMP), center-crops it to 16:9,
// scales smoothly to 320x180, and returns JPEG bytes along with its short hash.
func EncodeWallpaperThumbnailJPEG(raw []byte) ([]byte, string, error) {
	if len(raw) == 0 {
		return nil, "", errors.New("empty wallpaper data")
	}
	if len(raw) > wallpaperMaxSrcBytes {
		return nil, "", errors.New("wallpaper image exceeds maximum supported size")
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		// Fall back to lightweight 24/32-bit uncompressed BMP decoding for legacy Windows wallpapers.
		if bmpImg, bmpErr := decodeSimpleBMP(raw); bmpErr == nil {
			img = bmpImg
		} else {
			return nil, "", err
		}
	}

	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, "", errors.New("invalid wallpaper dimensions")
	}

	// Center-crop source rectangle to match 16:9 (cover mode).
	cropX := bounds.Min.X
	cropY := bounds.Min.Y
	cropW := srcW
	cropH := srcH
	targetRatio := float64(wallpaperThumbWidth) / float64(wallpaperThumbHeight)
	srcRatio := float64(srcW) / float64(srcH)
	if srcRatio > targetRatio {
		cropW = int(math.Round(float64(srcH) * targetRatio))
		if cropW < 1 {
			cropW = 1
		}
		cropX += (srcW - cropW) / 2
	} else if srcRatio < targetRatio {
		cropH = int(math.Round(float64(srcW) / targetRatio))
		if cropH < 1 {
			cropH = 1
		}
		cropY += (srcH - cropH) / 2
	}

	// Pre-convert crop region into RGBA for fast bilinear sampling.
	srcRGBA := image.NewRGBA(image.Rect(0, 0, cropW, cropH))
	for y := 0; y < cropH; y++ {
		for x := 0; x < cropW; x++ {
			srcRGBA.Set(x, y, img.At(cropX+x, cropY+y))
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, wallpaperThumbWidth, wallpaperThumbHeight))
	for dy := 0; dy < wallpaperThumbHeight; dy++ {
		sy := (float64(dy)+0.5)*float64(cropH)/float64(wallpaperThumbHeight) - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= cropH {
			y1 = cropH - 1
		}
		wy := sy - float64(y0)
		wy0 := 1.0 - wy

		for dx := 0; dx < wallpaperThumbWidth; dx++ {
			sx := (float64(dx)+0.5)*float64(cropW)/float64(wallpaperThumbWidth) - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= cropW {
				x1 = cropW - 1
			}
			wx := sx - float64(x0)
			wx0 := 1.0 - wx

			o00 := srcRGBA.PixOffset(x0, y0)
			o10 := srcRGBA.PixOffset(x1, y0)
			o01 := srcRGBA.PixOffset(x0, y1)
			o11 := srcRGBA.PixOffset(x1, y1)

			p := srcRGBA.Pix
			r := (float64(p[o00])*wx0+float64(p[o10])*wx)*wy0 + (float64(p[o01])*wx0+float64(p[o11])*wx)*wy
			g := (float64(p[o00+1])*wx0+float64(p[o10+1])*wx)*wy0 + (float64(p[o01+1])*wx0+float64(p[o11+1])*wx)*wy
			b := (float64(p[o00+2])*wx0+float64(p[o10+2])*wx)*wy0 + (float64(p[o01+2])*wx0+float64(p[o11+2])*wx)*wy

			do := dst.PixOffset(dx, dy)
			dst.Pix[do] = clampUint8(r)
			dst.Pix[do+1] = clampUint8(g)
			dst.Pix[do+2] = clampUint8(b)
			dst.Pix[do+3] = 255
		}
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 78}); err != nil {
		return nil, "", err
	}
	jpegBytes := out.Bytes()
	return jpegBytes, ComputeWallpaperHash(jpegBytes), nil
}

func clampUint8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func decodeSimpleBMP(raw []byte) (image.Image, error) {
	if len(raw) < 54 || raw[0] != 'B' || raw[1] != 'M' {
		return nil, errors.New("not a BMP image")
	}
	pixelOffset := int(binary.LittleEndian.Uint32(raw[10:14]))
	dibSize := int(binary.LittleEndian.Uint32(raw[14:18]))
	if dibSize < 40 || len(raw) < 14+dibSize || pixelOffset >= len(raw) {
		return nil, errors.New("unsupported BMP header")
	}
	width := int(int32(binary.LittleEndian.Uint32(raw[18:22])))
	rawHeight := int(int32(binary.LittleEndian.Uint32(raw[22:26])))
	planes := binary.LittleEndian.Uint16(raw[26:28])
	bpp := int(binary.LittleEndian.Uint16(raw[28:30]))
	compression := binary.LittleEndian.Uint32(raw[30:34])
	if planes != 1 || width <= 0 || rawHeight == 0 || width > 16384 {
		return nil, errors.New("invalid BMP dimensions")
	}
	if (bpp != 24 && bpp != 32) || (compression != 0 && compression != 3) {
		return nil, errors.New("unsupported BMP bit depth or compression")
	}
	topDown := rawHeight < 0
	height := rawHeight
	if height < 0 {
		height = -height
	}
	if height > 16384 {
		return nil, errors.New("BMP height too large")
	}

	bytesPerPixel := bpp / 8
	rowStride := ((width*bpp + 31) / 32) * 4
	if pixelOffset+rowStride*height > len(raw) {
		return nil, io.ErrUnexpectedEOF
	}

	out := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		srcRow := y
		if !topDown {
			srcRow = height - 1 - y
		}
		rowOff := pixelOffset + srcRow*rowStride
		for x := 0; x < width; x++ {
			off := rowOff + x*bytesPerPixel
			b := raw[off]
			g := raw[off+1]
			r := raw[off+2]
			out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return out, nil
}

// EncodeSolidColorThumbnailJPEG encodes a uniform RGB solid-color 16:9 desktop wallpaper thumbnail.
func EncodeSolidColorThumbnailJPEG(r, g, b uint8) ([]byte, string, error) {
	dst := image.NewRGBA(image.Rect(0, 0, wallpaperThumbWidth, wallpaperThumbHeight))
	c := color.RGBA{R: r, G: g, B: b, A: 255}
	for y := 0; y < wallpaperThumbHeight; y++ {
		for x := 0; x < wallpaperThumbWidth; x++ {
			dst.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 78}); err != nil {
		return nil, "", err
	}
	jpegBytes := out.Bytes()
	return jpegBytes, ComputeWallpaperHash(jpegBytes), nil
}

// expandWindowsWallpaperVars expands %VAR% placeholders case-insensitively using user-specific overrides
// before falling back to process environment variables.
func expandWindowsWallpaperVars(raw string, vars map[string]string, fallbackEnv func(string) string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"`)
	if s == "" {
		return ""
	}
	normVars := make(map[string]string, len(vars))
	for k, v := range vars {
		if cleanV := strings.TrimSpace(v); cleanV != "" {
			normVars[strings.ToUpper(strings.TrimSpace(k))] = cleanV
		}
	}

	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' {
			if end := strings.IndexByte(s[i+1:], '%'); end > 0 {
				key := s[i+1 : i+1+end]
				upper := strings.ToUpper(strings.TrimSpace(key))
				if repl, ok := normVars[upper]; ok {
					b.WriteString(repl)
					i += 1 + end + 1
					continue
				}
				if fallbackEnv != nil {
					if envV := strings.TrimSpace(fallbackEnv(key)); envV != "" {
						b.WriteString(envV)
						i += 1 + end + 1
						continue
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return strings.TrimSpace(b.String())
}

// parseTranscodedImageCachePath extracts the UTF-16LE file path encoded at offset 24 inside
// Windows HKCU\Control Panel\Desktop\TranscodedImageCache.
func parseTranscodedImageCachePath(raw []byte) string {
	const headerBytes = 24
	if len(raw) <= headerBytes+1 {
		return ""
	}
	payload := raw[headerBytes:]
	nUnits := len(payload) / 2
	units := make([]uint16, 0, nUnits)
	for i := 0; i < nUnits; i++ {
		u := binary.LittleEndian.Uint16(payload[i*2 : i*2+2])
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	if len(units) == 0 {
		return ""
	}
	return strings.TrimSpace(string(utf16.Decode(units)))
}

// parseThemeWallpaperINI extracts Wallpaper=... from the [Control Panel\Desktop] section of a .theme file.
func parseThemeWallpaperINI(content string, vars map[string]string, fallbackEnv func(string) string) string {
	section := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(line, "\xef\xbb\xbf"))
		if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			continue
		}
		if !strings.EqualFold(section, `Control Panel\Desktop`) {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmed[:eq])
		if !strings.EqualFold(k, "Wallpaper") {
			continue
		}
		return expandWindowsWallpaperVars(trimmed[eq+1:], vars, fallbackEnv)
	}
	return ""
}

func parseRGBColorString(raw string) (uint8, uint8, uint8, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) != 3 {
		return 0, 0, 0, false
	}
	var vals [3]uint8
	for i, f := range fields {
		n := 0
		for _, ch := range f {
			if ch < '0' || ch > '9' {
				return 0, 0, 0, false
			}
			n = n*10 + int(ch-'0')
			if n > 255 {
				return 0, 0, 0, false
			}
		}
		vals[i] = uint8(n)
	}
	return vals[0], vals[1], vals[2], true
}
