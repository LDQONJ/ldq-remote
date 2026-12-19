package main

import "testing"

func TestSVGIconsRasterizeCleanly(t *testing.T) {
	icons := []struct {
		name string
		icon svgIcon
	}{
		{"logo", iconLdqLogo},
		{"folder", iconFolder},
		{"check", iconCheck},
		{"checkCircle", iconCheckCircle},
		{"alertCircle", iconAlertCircle},
		{"trash", iconTrash},
		{"fileText", iconFileText},
	}

	for _, tc := range icons {
		c := bgraCanvas{
			pix: make([]byte, 48*48*4),
			w:   48,
			h:   48,
		}
		c.clear(0x000C0A0A)
		c.drawSVG(tc.icon, 4, 4, 40, 40, 0x00FAFAFA, 1.0)
		changed := 0
		for i := 0; i+3 < len(c.pix); i += 4 {
			if c.pix[i] != 0x0C || c.pix[i+1] != 0x0A || c.pix[i+2] != 0x0A {
				changed++
			}
		}
		if changed == 0 {
			t.Fatalf("icon %s produced no visible pixels", tc.name)
		}
	}
}
