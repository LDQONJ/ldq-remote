package main

import "testing"

func TestComputeLayoutHasNoOverlapAcrossDPIs(t *testing.T) {
	dpis := []int32{96, 120, 144, 168, 192}
	for _, dpi := range dpis {
		for _, isUninst := range []bool{false, true} {
			dw, dh := defaultClientSize(isUninst)
			cw, ch := scalePx(dw, dpi), scalePx(dh, dpi)
			for _, hasExtra := range []bool{false, true} {
				l := computeLayout(cw, ch, dpi, isUninst, hasExtra, scalePx(120, dpi))
				if l.BtnPrimary.Y < l.Card.bottom() {
					t.Fatalf("dpi=%d uninst=%v extra=%v: BtnPrimary (%+v) intrudes into Card (%+v)", dpi, isUninst, hasExtra, l.BtnPrimary, l.Card)
				}
				if l.BtnCancel.intersects(l.BtnPrimary) || l.BtnOpenLog.intersects(l.BtnCancel) {
					t.Fatalf("dpi=%d uninst=%v: footer buttons overlap", dpi, isUninst)
				}
				if !isUninst {
					if l.ChkLaunch.intersects(l.BtnPrimary) || l.ChkLaunch.bottom() > l.Card.bottom() {
						t.Fatalf("dpi=%d extra=%v: ChkLaunch (%+v) overflows Card (%+v) or overlaps BtnPrimary (%+v)", dpi, hasExtra, l.ChkLaunch, l.Card, l.BtnPrimary)
					}
					if l.ChkVBCable.intersects(l.ChkAddToPath) || l.ChkVBCable.bottom() > l.Card.bottom() {
						t.Fatalf("dpi=%d: ChkVBCable overlaps ChkAddToPath or overflows card", dpi)
					}
					if l.AudioNotice.intersects(l.ChkVBCable) || l.AudioNotice.bottom() > l.Card.bottom() {
						t.Fatalf("dpi=%d: audio notice overlaps controls or overflows card", dpi)
					}
					if l.InputBox.intersects(l.BtnBrowse) {
						t.Fatalf("dpi=%d: InputBox overlaps BtnBrowse", dpi)
					}
					if l.ChkDesktop.bottom() > l.Card.bottom() || l.ChkAutostart.bottom() > l.Card.bottom() || l.ChkAddToPath.bottom() > l.Card.bottom() {
						t.Fatalf("dpi=%d: config checkboxes overflow card (card=%+v addToPath=%+v)", dpi, l.Card, l.ChkAddToPath)
					}
					if l.ChkDesktop.intersects(l.ChkAutostart) || l.ChkAutostart.intersects(l.ChkAddToPath) {
						t.Fatalf("dpi=%d: config checkboxes overlap", dpi)
					}
				} else {
					if l.ChkPurgeData.bottom() > l.Card.bottom() || l.ChkPurgeVDD.bottom() > l.Card.bottom() {
						t.Fatalf("dpi=%d: uninstall checkboxes overflow card", dpi)
					}
				}
			}
		}
	}
}
