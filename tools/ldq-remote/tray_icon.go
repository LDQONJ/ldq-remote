package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

func renderHollowTrayIconPNG(size int, online bool) []byte {
	return encodeNRGBAPNG(renderHollowTrayIconImage(size, online))
}

func renderHollowTrayIconTemplatePNG(size int) []byte {
	return encodeNRGBAPNG(renderHollowTrayIconColorImage(size, color.NRGBA{R: 0, G: 0, B: 0, A: 255}))
}

func encodeNRGBAPNG(img *image.NRGBA) []byte {
	if img == nil {
		return nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

func renderHollowTrayIconImage(size int, online bool) *image.NRGBA {
	// Brand azure foreground (#0A84FF) when active, muted cool slate (#94A3B8) when stopped;
	// zero background fill and hollow monitor interior keep dark/light taskbars clean.
	fg := color.NRGBA{R: 148, G: 163, B: 184, A: 255}
	if online {
		fg = color.NRGBA{R: 10, G: 132, B: 255, A: 255}
	}
	return renderHollowTrayIconColorImage(size, fg)
}

func renderHollowTrayIconColorImage(size int, fg color.NRGBA) *image.NRGBA {
	if size < 16 {
		size = 16
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	const (
		minCoord   = 28.0
		span       = 52.0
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
				a := uint8(math.Round(math.Min(1.0, cov) * float64(fg.A)))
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
