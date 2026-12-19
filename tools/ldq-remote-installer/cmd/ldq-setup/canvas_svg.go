package main

import (
	"math"
	"strconv"
	"strings"
	"unicode"
)

type svgLayer struct {
	d           string
	fill        bool
	fillEvenOdd bool
	stroke      bool
	strokeWidth float64
}

type svgIcon struct {
	vbW    float64
	vbH    float64
	layers []svgLayer
}

// Official LDQ logo vector paths (from app/src/main/res/drawable/ic_launcher_foreground.xml)
// plus clean 24x24 Lucide-style stroke icons matching the desktop console.
var (
	iconLdqLogo = svgIcon{
		vbW: 58,
		vbH: 58,
		layers: []svgLayer{
			{
				d:           "M10.57,6.56H47.43A5.85,5.85 0,0 1,53.28 12.41V38.25A5.85,5.85 0,0 1,47.43 44.10H10.57A5.85,5.85 0,0 1,4.72 38.25V12.41A5.85,5.85 0,0 1,10.57 6.56ZM10.84,10.78A1.90,1.90 0,0 0,8.94 12.68V37.98A1.90,1.90 0,0 0,10.84 39.88H47.16A1.90,1.90 0,0 0,49.06 37.98V12.68A1.90,1.90 0,0 0,47.16 10.78Z",
				fill:        true,
				fillEvenOdd: true,
			},
			{
				d:    "M23.56,43.96V44.84C23.56,46.88 21.86,47.90 19.82,47.90H18.87A1.77,1.77 0,0 0,18.87 51.44H39.13A1.77,1.77 0,0 0,39.13 47.90H38.18C36.14,47.90 34.44,46.88 34.44,44.84V43.96Z",
				fill: true,
			},
			{
				d:    "M23.36,18.32A2.11,2.11 0,0 1,27.58 18.32V29.82A0.40,0.40 0,0 0,27.98 30.22H32.54A2.11,2.11 0,0 1,32.54 34.44H24.58A1.22,1.22 0,0 1,23.36 33.22Z",
				fill: true,
			},
		},
	}

	iconFolder = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{
				d:           "M20 20A2 2 0 0 1 18 22H6A2 2 0 0 1 4 20V6A2 2 0 0 1 6 4H9L11 7H18A2 2 0 0 1 20 9Z",
				stroke:      true,
				strokeWidth: 1.9,
			},
		},
	}

	iconCheck = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{
				d:           "M20 6L9 17L4 12",
				stroke:      true,
				strokeWidth: 2.8,
			},
		},
	}

	iconCheckCircle = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{
				d:           "M22 12A10 10 0 1 1 2 12A10 10 0 1 1 22 12Z",
				stroke:      true,
				strokeWidth: 2.0,
			},
			{
				d:           "M9 12L11 14L15 10",
				stroke:      true,
				strokeWidth: 2.0,
			},
		},
	}

	iconAlertCircle = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{
				d:           "M22 12A10 10 0 1 1 2 12A10 10 0 1 1 22 12Z",
				stroke:      true,
				strokeWidth: 2.0,
			},
			{
				d:           "M12 7.5V12.5",
				stroke:      true,
				strokeWidth: 2.0,
			},
			{
				d:           "M12 16.2H12.01",
				stroke:      true,
				strokeWidth: 2.4,
			},
		},
	}

	iconTrash = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{d: "M3 6H21", stroke: true, strokeWidth: 1.9},
			{d: "M19 6V20A2 2 0 0 1 17 22H7A2 2 0 0 1 5 20V6", stroke: true, strokeWidth: 1.9},
			{d: "M8 6V4A2 2 0 0 1 10 2H14A2 2 0 0 1 16 4V6", stroke: true, strokeWidth: 1.9},
			{d: "M10 11V17M14 11V17", stroke: true, strokeWidth: 1.9},
		},
	}

	iconFileText = svgIcon{
		vbW: 24,
		vbH: 24,
		layers: []svgLayer{
			{d: "M14 2H6A2 2 0 0 0 4 4V20A2 2 0 0 0 6 22H18A2 2 0 0 0 20 20V8Z", stroke: true, strokeWidth: 1.8},
			{d: "M14 2V8H20M16 13H8M16 17H8", stroke: true, strokeWidth: 1.8},
		},
	}
)

// bgraCanvas wraps a top-down 32-bit BGRA pixel slice (Win32 DIB compatible) with
// analytical SDF rounded rectangles and anti-aliased pure-Go SVG vector rendering.
// This avoids float-register ABI hazards on both windows/amd64 and windows/arm64.
type bgraCanvas struct {
	pix []byte
	w   int
	h   int
}

func (c *bgraCanvas) clear(colRGB uint32) {
	r := byte(colRGB & 0xFF)
	g := byte((colRGB >> 8) & 0xFF)
	b := byte((colRGB >> 16) & 0xFF)
	for i := 0; i+3 < len(c.pix); i += 4 {
		c.pix[i] = b
		c.pix[i+1] = g
		c.pix[i+2] = r
		c.pix[i+3] = 255
	}
}

func (c *bgraCanvas) blendPixel(x, y int, r, g, b byte, alpha float64) {
	if x < 0 || y < 0 || x >= c.w || y >= c.h || alpha <= 0 {
		return
	}
	if alpha >= 1 {
		i := (y*c.w + x) * 4
		c.pix[i] = b
		c.pix[i+1] = g
		c.pix[i+2] = r
		c.pix[i+3] = 255
		return
	}
	i := (y*c.w + x) * 4
	inv := 1.0 - alpha
	c.pix[i] = byte(float64(c.pix[i])*inv + float64(b)*alpha + 0.5)
	c.pix[i+1] = byte(float64(c.pix[i+1])*inv + float64(g)*alpha + 0.5)
	c.pix[i+2] = byte(float64(c.pix[i+2])*inv + float64(r)*alpha + 0.5)
	c.pix[i+3] = 255
}

func unpackRGB(colRGB uint32) (r, g, b byte) {
	return byte(colRGB & 0xFF), byte((colRGB >> 8) & 0xFF), byte((colRGB >> 16) & 0xFF)
}

func clamp01(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func sdRoundRect(px, py, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(px-cx) - hw + r
	qy := math.Abs(py-cy) - hh + r
	mx := math.Max(qx, 0)
	my := math.Max(qy, 0)
	return math.Hypot(mx, my) + math.Min(math.Max(qx, qy), 0) - r
}

func (c *bgraCanvas) fillRect(x, y, w, h int, colRGB uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	r, g, b := unpackRGB(colRGB)
	x0, y0 := x, y
	x1, y1 := x+w, y+h
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}
	for py := y0; py < y1; py++ {
		row := py * c.w * 4
		for px := x0; px < x1; px++ {
			i := row + px*4
			c.pix[i] = b
			c.pix[i+1] = g
			c.pix[i+2] = r
			c.pix[i+3] = 255
		}
	}
}

func (c *bgraCanvas) fillRoundRect(x, y, w, h, radius float64, fillRGB uint32, fillAlpha float64) {
	c.fillStrokeRoundRect(x, y, w, h, radius, fillRGB, fillAlpha, 0, 0, 0)
}

func (c *bgraCanvas) fillStrokeRoundRect(x, y, w, h, radius float64, fillRGB uint32, fillAlpha float64, borderRGB uint32, borderAlpha, borderW float64) {
	if w <= 0 || h <= 0 {
		return
	}
	maxR := math.Min(w, h) * 0.5
	if radius > maxR {
		radius = maxR
	}
	if radius < 0 {
		radius = 0
	}
	cx := x + w*0.5
	cy := y + h*0.5
	hw := w * 0.5
	hh := h * 0.5

	x0 := int(math.Floor(x - 1))
	y0 := int(math.Floor(y - 1))
	x1 := int(math.Ceil(x + w + 1))
	y1 := int(math.Ceil(y + h + 1))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}

	fr, fg, fb := unpackRGB(fillRGB)
	br, bg, bb := unpackRGB(borderRGB)
	hasBorder := borderW > 0 && borderAlpha > 0

	for py := y0; py < y1; py++ {
		sy := float64(py) + 0.5
		for px := x0; px < x1; px++ {
			sx := float64(px) + 0.5
			d := sdRoundRect(sx, sy, cx, cy, hw, hh, radius)
			outerCov := clamp01(0.5 - d)
			if outerCov <= 0 {
				continue
			}
			if fillAlpha > 0 {
				c.blendPixel(px, py, fr, fg, fb, outerCov*fillAlpha)
			}
			if hasBorder {
				innerCov := clamp01(0.5 - (d + borderW))
				ringCov := outerCov - innerCov
				if ringCov > 0 {
					c.blendPixel(px, py, br, bg, bb, ringCov*borderAlpha)
				}
			}
		}
	}
}

type svgPoint struct {
	x, y float64
}

type svgSubpath struct {
	pts    []svgPoint
	closed bool
}

func (c *bgraCanvas) drawSVG(icon svgIcon, x, y, w, h float64, colRGB uint32, alpha float64) {
	if icon.vbW <= 0 || icon.vbH <= 0 || w <= 0 || h <= 0 || alpha <= 0 {
		return
	}
	scale := math.Min(w/icon.vbW, h/icon.vbH)
	ox := x + (w-icon.vbW*scale)*0.5
	oy := y + (h-icon.vbH*scale)*0.5
	cr, cg, cb := unpackRGB(colRGB)

	for _, layer := range icon.layers {
		subs := parseSVGToSubpaths(layer.d, ox, oy, scale)
		if len(subs) == 0 {
			continue
		}
		if layer.fill {
			c.rasterizeFilledSubpaths(subs, layer.fillEvenOdd, x, y, w, h, cr, cg, cb, alpha)
		}
		if layer.stroke {
			sw := math.Max(1.0, layer.strokeWidth*scale)
			c.rasterizeStrokedSubpaths(subs, sw, x, y, w, h, cr, cg, cb, alpha)
		}
	}
}

func (c *bgraCanvas) rasterizeFilledSubpaths(subs []svgSubpath, evenOdd bool, bx, by, bw, bh float64, r, g, b byte, alpha float64) {
	x0 := int(math.Floor(bx - 1))
	y0 := int(math.Floor(by - 1))
	x1 := int(math.Ceil(bx + bw + 1))
	y1 := int(math.Ceil(by + bh + 1))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}

	type edge struct {
		x1, y1, x2, y2 float64
		minY, maxY     float64
		dir            int
	}
	var edges []edge
	for _, sp := range subs {
		n := len(sp.pts)
		if n < 2 {
			continue
		}
		limit := n
		for i := 0; i < limit; i++ {
			p1 := sp.pts[i]
			p2 := sp.pts[(i+1)%n]
			if i == n-1 && !sp.closed {
				break
			}
			if p1.y == p2.y {
				continue
			}
			dir := 1
			minY, maxY := p1.y, p2.y
			if p1.y > p2.y {
				dir = -1
				minY, maxY = p2.y, p1.y
			}
			edges = append(edges, edge{p1.x, p1.y, p2.x, p2.y, minY, maxY, dir})
		}
	}
	if len(edges) == 0 {
		return
	}

	// 4x4 supersampling inside the icon's small bounding box yields razor-sharp anti-aliasing.
	const ss = 4
	invSS := 1.0 / float64(ss)
	invTotal := 1.0 / float64(ss*ss)

	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			hits := 0
			for sy := 0; sy < ss; sy++ {
				sampleY := float64(py) + (float64(sy)+0.5)*invSS
				for sx := 0; sx < ss; sx++ {
					sampleX := float64(px) + (float64(sx)+0.5)*invSS
					winding := 0
					crossings := 0
					for _, e := range edges {
						if sampleY < e.minY || sampleY >= e.maxY {
							continue
						}
						t := (sampleY - e.y1) / (e.y2 - e.y1)
						ix := e.x1 + t*(e.x2-e.x1)
						if ix > sampleX {
							winding += e.dir
							crossings++
						}
					}
					if evenOdd {
						if crossings&1 == 1 {
							hits++
						}
					} else if winding != 0 {
						hits++
					}
				}
			}
			if hits > 0 {
				c.blendPixel(px, py, r, g, b, float64(hits)*invTotal*alpha)
			}
		}
	}
}

func distPointToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx := bx - ax
	dy := by - ay
	lenSq := dx*dx + dy*dy
	if lenSq <= 1e-12 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func (c *bgraCanvas) rasterizeStrokedSubpaths(subs []svgSubpath, strokeW, bx, by, bw, bh float64, r, g, b byte, alpha float64) {
	halfW := strokeW * 0.5
	pad := halfW + 1.5
	x0 := int(math.Floor(bx - pad))
	y0 := int(math.Floor(by - pad))
	x1 := int(math.Ceil(bx + bw + pad))
	y1 := int(math.Ceil(by + bh + pad))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}

	type seg struct{ ax, ay, bx, by float64 }
	var segs []seg
	for _, sp := range subs {
		n := len(sp.pts)
		if n == 0 {
			continue
		}
		if n == 1 {
			p := sp.pts[0]
			segs = append(segs, seg{p.x, p.y, p.x, p.y})
			continue
		}
		for i := 0; i < n-1; i++ {
			segs = append(segs, seg{sp.pts[i].x, sp.pts[i].y, sp.pts[i+1].x, sp.pts[i+1].y})
		}
		if sp.closed {
			segs = append(segs, seg{sp.pts[n-1].x, sp.pts[n-1].y, sp.pts[0].x, sp.pts[0].y})
		}
	}
	if len(segs) == 0 {
		return
	}

	for py := y0; py < y1; py++ {
		sy := float64(py) + 0.5
		for px := x0; px < x1; px++ {
			sx := float64(px) + 0.5
			minD := 1e9
			for _, s := range segs {
				d := distPointToSegment(sx, sy, s.ax, s.ay, s.bx, s.by)
				if d < minD {
					minD = d
				}
			}
			cov := clamp01(0.5 + halfW - minD)
			if cov > 0 {
				c.blendPixel(px, py, r, g, b, cov*alpha)
			}
		}
	}
}

type svgScanner struct {
	s string
	i int
}

func (sc *svgScanner) skipSep() {
	for sc.i < len(sc.s) {
		c := sc.s[sc.i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ',' {
			sc.i++
			continue
		}
		break
	}
}

func (sc *svgScanner) isCmd() bool {
	sc.skipSep()
	return sc.i < len(sc.s) && unicode.IsLetter(rune(sc.s[sc.i]))
}

func (sc *svgScanner) readCmd() byte {
	sc.skipSep()
	c := sc.s[sc.i]
	sc.i++
	return c
}

func (sc *svgScanner) readFloat() (float64, bool) {
	sc.skipSep()
	start := sc.i
	if sc.i < len(sc.s) && (sc.s[sc.i] == '+' || sc.s[sc.i] == '-') {
		sc.i++
	}
	dotSeen := false
	digitSeen := false
	for sc.i < len(sc.s) {
		c := sc.s[sc.i]
		if c >= '0' && c <= '9' {
			digitSeen = true
			sc.i++
		} else if c == '.' && !dotSeen {
			dotSeen = true
			sc.i++
		} else {
			break
		}
	}
	if !digitSeen {
		sc.i = start
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(sc.s[start:sc.i]), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func (sc *svgScanner) readFlag() (bool, bool) {
	sc.skipSep()
	if sc.i >= len(sc.s) {
		return false, false
	}
	c := sc.s[sc.i]
	if c == '0' {
		sc.i++
		return false, true
	}
	if c == '1' {
		sc.i++
		return true, true
	}
	return false, false
}

func parseSVGToSubpaths(d string, ox, oy, scale float64) []svgSubpath {
	sc := svgScanner{s: d}
	var subs []svgSubpath
	var cur *svgSubpath
	var cx, cy, sx, sy float64
	var cmd byte

	emitPt := func(x, y float64) {
		if cur == nil {
			subs = append(subs, svgSubpath{})
			cur = &subs[len(subs)-1]
		}
		cur.pts = append(cur.pts, svgPoint{x: ox + x*scale, y: oy + y*scale})
	}

	for {
		sc.skipSep()
		if sc.i >= len(sc.s) {
			break
		}
		if sc.isCmd() {
			cmd = sc.readCmd()
		} else if cmd == 0 {
			break
		}
		switch cmd {
		case 'M', 'm':
			x, ok1 := sc.readFloat()
			y, ok2 := sc.readFloat()
			if !ok1 || !ok2 {
				return subs
			}
			if cmd == 'm' {
				x += cx
				y += cy
			}
			subs = append(subs, svgSubpath{})
			cur = &subs[len(subs)-1]
			cx, cy, sx, sy = x, y, x, y
			emitPt(cx, cy)
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}
		case 'L', 'l':
			x, ok1 := sc.readFloat()
			y, ok2 := sc.readFloat()
			if !ok1 || !ok2 {
				return subs
			}
			if cmd == 'l' {
				x += cx
				y += cy
			}
			cx, cy = x, y
			emitPt(cx, cy)
		case 'H', 'h':
			x, ok := sc.readFloat()
			if !ok {
				return subs
			}
			if cmd == 'h' {
				x += cx
			}
			cx = x
			emitPt(cx, cy)
		case 'V', 'v':
			y, ok := sc.readFloat()
			if !ok {
				return subs
			}
			if cmd == 'v' {
				y += cy
			}
			cy = y
			emitPt(cx, cy)
		case 'C', 'c':
			x1, ok1 := sc.readFloat()
			y1, ok2 := sc.readFloat()
			x2, ok3 := sc.readFloat()
			y2, ok4 := sc.readFloat()
			x, ok5 := sc.readFloat()
			y, ok6 := sc.readFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
				return subs
			}
			if cmd == 'c' {
				x1 += cx
				y1 += cy
				x2 += cx
				y2 += cy
				x += cx
				y += cy
			}
			const steps = 12
			for i := 1; i <= steps; i++ {
				t := float64(i) / steps
				mt := 1 - t
				px := mt*mt*mt*cx + 3*mt*mt*t*x1 + 3*mt*t*t*x2 + t*t*t*x
				py := mt*mt*mt*cy + 3*mt*mt*t*y1 + 3*mt*t*t*y2 + t*t*t*y
				emitPt(px, py)
			}
			cx, cy = x, y
		case 'A', 'a':
			rx, ok1 := sc.readFloat()
			ry, ok2 := sc.readFloat()
			rot, ok3 := sc.readFloat()
			largeArc, ok4 := sc.readFlag()
			sweep, ok5 := sc.readFlag()
			x, ok6 := sc.readFloat()
			y, ok7 := sc.readFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
				return subs
			}
			if cmd == 'a' {
				x += cx
				y += cy
			}
			appendArcPoints(cx, cy, rx, ry, rot, largeArc, sweep, x, y, emitPt)
			cx, cy = x, y
		case 'Z', 'z':
			if cur != nil {
				cur.closed = true
			}
			cx, cy = sx, sy
			cmd = 0
		default:
			return subs
		}
	}
	return subs
}

func appendArcPoints(x1, y1, rx, ry, xAxisRotDeg float64, largeArc, sweep bool, x2, y2 float64, emit func(float64, float64)) {
	if (x1 == x2 && y1 == y2) || rx == 0 || ry == 0 {
		emit(x2, y2)
		return
	}
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	phi := xAxisRotDeg * math.Pi / 180.0
	cosP, sinP := math.Cos(phi), math.Sin(phi)
	dx2 := (x1 - x2) * 0.5
	dy2 := (y1 - y2) * 0.5
	x1p := cosP*dx2 + sinP*dy2
	y1p := -sinP*dx2 + cosP*dy2

	rx2, ry2 := rx*rx, ry*ry
	x1p2, y1p2 := x1p*x1p, y1p*y1p
	if lambda := x1p2/rx2 + y1p2/ry2; lambda > 1.0 {
		s := math.Sqrt(lambda)
		rx *= s
		ry *= s
		rx2, ry2 = rx*rx, ry*ry
	}
	num := math.Max(0, rx2*ry2-rx2*y1p2-ry2*x1p2)
	den := rx2*y1p2 + ry2*x1p2
	coeff := 0.0
	if den > 0 {
		coeff = math.Sqrt(num / den)
	}
	if largeArc == sweep {
		coeff = -coeff
	}
	cxp := coeff * (rx * y1p / ry)
	cyp := coeff * (-ry * x1p / rx)
	cx := cosP*cxp - sinP*cyp + (x1+x2)*0.5
	cy := sinP*cxp + cosP*cyp + (y1+y2)*0.5

	angle := func(ux, uy, vx, vy float64) float64 {
		dot := ux*vx + uy*vy
		lp := math.Sqrt((ux*ux + uy*uy) * (vx*vx + vy*vy))
		if lp == 0 {
			return 0
		}
		cosA := math.Max(-1, math.Min(1, dot/lp))
		a := math.Acos(cosA)
		if ux*vy-uy*vx < 0 {
			return -a
		}
		return a
	}
	theta1 := angle(1, 0, (x1p-cxp)/rx, (y1p-cyp)/ry)
	dtheta := angle((x1p-cxp)/rx, (y1p-cyp)/ry, (-x1p-cxp)/rx, (-y1p-cyp)/ry)
	if !sweep && dtheta > 0 {
		dtheta -= 2 * math.Pi
	} else if sweep && dtheta < 0 {
		dtheta += 2 * math.Pi
	}

	steps := int(math.Ceil(math.Abs(dtheta) / (math.Pi / 12.0)))
	if steps < 4 {
		steps = 4
	}
	for i := 1; i <= steps; i++ {
		t := theta1 + dtheta*(float64(i)/float64(steps))
		px := cx + rx*cosP*math.Cos(t) - ry*sinP*math.Sin(t)
		py := cy + rx*sinP*math.Cos(t) + ry*cosP*math.Sin(t)
		emit(px, py)
	}
}
