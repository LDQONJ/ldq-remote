//go:build windows

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	smCxSmIcon = 49
	smCySmIcon = 50
)

var (
	user32IconDLL           = windows.NewLazySystemDLL("user32.dll")
	procCreateIconFromResEx = user32IconDLL.NewProc("CreateIconFromResourceEx")
	procGetSystemMetrics    = user32IconDLL.NewProc("GetSystemMetrics")
	procDestroyIcon         = user32IconDLL.NewProc("DestroyIcon")
)

// createMinimalAppIcon renders a backgroundless, hollow foreground-only tray HICON
// matching the LDQ monitor + "L" silhouette at the current system small-icon DPI metric.
func createMinimalAppIcon(online bool) windows.Handle {
	cx := int(getSmallIconMetric(smCxSmIcon, 32))
	cy := int(getSmallIconMetric(smCySmIcon, 32))
	size := cx
	if cy > size {
		size = cy
	}
	if size < 16 {
		size = 16
	} else if size > 64 {
		size = 64
	}

	raw := renderHollowTrayIconPNG(size, online)
	if len(raw) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(len(raw)),
		1,          // fIcon = TRUE
		0x00030000, // dwVersion
		uintptr(cx),
		uintptr(cy),
		0x00008000,
	)
	return windows.Handle(h)
}

func getSmallIconMetric(metric int, fallback uintptr) uintptr {
	v, _, _ := procGetSystemMetrics.Call(uintptr(metric))
	if v == 0 {
		return fallback
	}
	return v
}

func renderHollowTrayIconPNG(size int, online bool) []byte {
	img := renderHollowTrayIconImage(size, online)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

func renderHollowTrayIconImage(size int, online bool) *image.NRGBA {
	if size < 16 {
		size = 16
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	// Brand azure foreground (#0A84FF) when active, muted cool slate (#94A3B8) when stopped;
	// zero background fill and hollow monitor interior keep dark/light taskbars clean.
	fg := color.NRGBA{R: 148, G: 163, B: 184, A: 255}
	if online {
		fg = color.NRGBA{R: 10, G: 132, B: 255, A: 255}
	}

	const (
		minCoord = 28.0
		span     = 52.0
		subSamples = 4
	)
	scale := span / float64(size)
	aaWidth := math.Max(0.75, scale*0.55)
	bezelStroke := 4.55
	if size <= 24 {
		bezelStroke = 4.95
	}

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			cov := 0.0
			for sy := 0; sy < subSamples; sy++ {
				for sx := 0; sx < subSamples; sx++ {
					vx := minCoord + (float64(px)+(float64(sx)+0.5)/subSamples)*scale
					vy := minCoord + (float64(py)+(float64(sy)+0.5)/subSamples)*scale
					d := sampleForegroundSDF(vx, vy, bezelStroke)
					if d <= -aaWidth {
						cov += 1.0
					} else if d < aaWidth {
						cov += 0.5 - (d / (2.0 * aaWidth))
					}
				}
			}
			cov /= float64(subSamples * subSamples)
			if cov > 0.005 {
				a := uint8(math.Round(math.Min(1.0, cov) * 255.0))
				img.SetNRGBA(px, py, color.NRGBA{R: fg.R, G: fg.G, B: fg.B, A: a})
			}
		}
	}
	return img
}

func sampleForegroundSDF(x, y, bezelStroke float64) float64 {
	// 1. Hollow rounded monitor frame matching ic_launcher_foreground.xml ([29.72..78.28] x [31.56..69.10]).
	dOuter := sdRoundBox(x, y, 54.0, 50.33, 24.28, 18.77, 5.85)
	dInner := sdRoundBox(x, y, 54.0, 50.33, 24.28-bezelStroke, 18.77-bezelStroke, 1.90)
	dFrame := math.Max(dOuter, -dInner)

	// 2. Monitor stand neck + rounded base pill.
	dNeck := sdRoundBox(x, y, 54.0, 71.10, 5.35, 2.80, 0.80)
	dBase := sdRoundBox(x, y, 54.0, 74.67, 11.90, 1.80, 1.80)
	dStand := math.Min(dNeck, dBase)

	// 3. Foreground "L" glyph inside hollow monitor interior.
	const rL = 2.18
	dVert := sdSegmentCapsule(x, y, 50.47, 43.32, 50.47, 57.33, rL)
	dHoriz := sdSegmentCapsule(x, y, 50.47, 57.33, 57.54, 57.33, rL)
	dL := math.Min(dVert, dHoriz)

	return math.Min(dFrame, math.Min(dStand, dL))
}

func sdRoundBox(px, py, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(px-cx) - (hw - r)
	qy := math.Abs(py-cy) - (hh - r)
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func sdSegmentCapsule(px, py, x1, y1, x2, y2, r float64) float64 {
	vx, vy := x2-x1, y2-y1
	wx, wy := px-x1, py-y1
	denom := vx*vx + vy*vy
	t := 0.0
	if denom > 0 {
		t = (wx*vx + wy*vy) / denom
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	return math.Hypot(px-(x1+t*vx), py-(y1+t*vy)) - r
}

func destroyAppIcon(h windows.Handle) {
	if h != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(h))
	}
}
