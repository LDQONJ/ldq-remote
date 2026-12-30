package main

type uiRect struct {
	X, Y, W, H int32
}

func (r uiRect) right() int32  { return r.X + r.W }
func (r uiRect) bottom() int32 { return r.Y + r.H }

func (r uiRect) intersects(o uiRect) bool {
	return r.X < o.right() && r.right() > o.X && r.Y < o.bottom() && r.bottom() > o.Y
}

type uiLayout struct {
	ClientW int32
	ClientH int32

	Pad     int32
	Tile    uiRect
	HeaderY int32
	HeaderH int32
	Card    uiRect

	LabelDir     uiRect
	InputBox     uiRect
	EditDir      uiRect
	BtnBrowse    uiRect
	ChkDesktop   uiRect
	ChkAutostart uiRect
	ChkAddToPath uiRect
	ChkVBCable   uiRect
	AudioNotice  uiRect

	ChkPurgeData uiRect
	ChkPurgeVDD  uiRect

	DoneIcon   uiRect
	DoneTitle  uiRect
	DoneSub    uiRect
	ChkLaunch  uiRect

	ErrIcon  uiRect
	ErrTitle uiRect
	ErrBody  uiRect

	WorkStage  uiRect
	WorkPct    uiRect
	WorkBar    uiRect
	WorkDetail uiRect

	BtnOpenLog uiRect
	BtnCancel  uiRect
	BtnPrimary uiRect
}

func scalePx(v int32, dpi int32) int32 {
	if dpi <= 0 {
		dpi = 96
	}
	return int32(float64(v)*float64(dpi)/96.0 + 0.5)
}

func defaultClientSize(isUninstall bool) (w, h int32) {
	if isUninstall {
		return 460, 248
	}
	return 460, 354
}

// computeLayout is the single source of truth for both paintMain and Win32 child control
// positioning so painting and hit-testing can never diverge at any DPI scale.
func computeLayout(cw, ch, dpi int32, isUninstall, hasDoneExtra bool, launchCtrlW int32) uiLayout {
	px := func(v int32) int32 { return scalePx(v, dpi) }
	if cw <= 0 || ch <= 0 {
		dw, dh := defaultClientSize(isUninstall)
		cw, ch = px(dw), px(dh)
	}

	pad := px(24)
	headerH := px(68)
	tileSz := px(34)
	cardTop := headerH
	cardBot := ch - px(64)
	card := uiRect{X: pad, Y: cardTop, W: cw - pad*2, H: cardBot - cardTop}
	innerX := card.X + px(18)
	innerW := card.W - px(36)

	btnH := px(32)
	footerY := ch - px(48)
	primW := px(92)
	cancelW := px(72)
	logW := px(70)

	l := uiLayout{
		ClientW:    cw,
		ClientH:    ch,
		Pad:        pad,
		Tile:       uiRect{X: pad, Y: (headerH - tileSz) / 2, W: tileSz, H: tileSz},
		HeaderY:    (headerH - tileSz) / 2,
		HeaderH:    tileSz,
		Card:       card,
		BtnPrimary: uiRect{X: cw - pad - primW, Y: footerY, W: primW, H: btnH},
		BtnCancel:  uiRect{X: cw - pad - primW - px(8) - cancelW, Y: footerY, W: cancelW, H: btnH},
		BtnOpenLog: uiRect{X: pad, Y: footerY, W: logW, H: btnH},
	}

	// Config phase (install / upgrade)
	browseW := px(68)
	gap := px(8)
	inputY := card.Y + px(36)
	l.LabelDir = uiRect{X: innerX, Y: card.Y + px(14), W: innerW, H: px(18)}
	l.InputBox = uiRect{X: innerX, Y: inputY, W: innerW - browseW - gap, H: btnH}
	l.EditDir = uiRect{X: l.InputBox.X + px(10), Y: inputY + px(7), W: l.InputBox.W - px(20), H: px(18)}
	l.BtnBrowse = uiRect{X: innerX + innerW - browseW, Y: inputY, W: browseW, H: btnH}
	l.ChkDesktop = uiRect{X: innerX, Y: card.Y + px(84), W: innerW, H: px(22)}
	l.ChkAutostart = uiRect{X: innerX, Y: card.Y + px(110), W: innerW, H: px(22)}
	l.ChkAddToPath = uiRect{X: innerX, Y: card.Y + px(136), W: innerW, H: px(22)}
	l.ChkVBCable = uiRect{X: innerX, Y: card.Y + px(162), W: innerW, H: px(22)}

	l.AudioNotice = uiRect{X: innerX, Y: card.Y + px(188), W: innerW, H: px(20)}

	// Config phase (uninstall)
	l.ChkPurgeData = uiRect{X: innerX, Y: card.Y + px(50), W: innerW, H: px(22)}
	l.ChkPurgeVDD = uiRect{X: innerX, Y: card.Y + px(78), W: innerW, H: px(22)}

	// Working phase
	midY := card.Y + card.H/2
	wx := card.X + px(22)
	ww := card.W - px(44)
	l.WorkStage = uiRect{X: wx, Y: midY - px(30), W: ww - px(52), H: px(24)}
	l.WorkPct = uiRect{X: wx + ww - px(52), Y: midY - px(30), W: px(52), H: px(24)}
	l.WorkBar = uiRect{X: wx, Y: midY + px(2), W: ww, H: px(6)}
	l.WorkDetail = uiRect{X: wx, Y: midY + px(16), W: ww, H: px(22)}

	// Done phase
	icSz := px(24)
	textX := card.X + px(56)
	textW := card.W - px(78)
	if hasDoneExtra {
		l.DoneIcon = uiRect{X: card.X + px(22), Y: card.Y + px(22), W: icSz, H: icSz}
		l.DoneTitle = uiRect{X: textX, Y: card.Y + px(20), W: textW, H: px(28)}
		l.DoneSub = uiRect{X: textX, Y: card.Y + px(50), W: textW, H: px(42)}
		if launchCtrlW <= 0 || launchCtrlW > textW {
			launchCtrlW = textW
		}
		l.ChkLaunch = uiRect{X: textX, Y: card.Y + px(98), W: launchCtrlW, H: px(24)}
	} else {
		iconY := card.Y + (card.H-px(62))/2
		if isUninstall {
			iconY = card.Y + (card.H-px(54))/2
		}
		l.DoneIcon = uiRect{X: card.X + px(24), Y: iconY, W: icSz, H: icSz}
		l.DoneTitle = uiRect{X: textX + px(2), Y: iconY - px(2), W: textW, H: px(28)}
		l.DoneSub = uiRect{X: textX + px(2), Y: iconY + px(30), W: textW, H: px(22)}
		if launchCtrlW <= 0 || launchCtrlW > textW {
			launchCtrlW = textW
		}
		l.ChkLaunch = uiRect{X: textX + px(2), Y: iconY + px(36), W: launchCtrlW, H: px(24)}
	}

	// Error phase
	l.ErrIcon = uiRect{X: card.X + px(22), Y: card.Y + px(24), W: icSz, H: icSz}
	l.ErrTitle = uiRect{X: textX, Y: card.Y + px(22), W: textW, H: px(28)}
	l.ErrBody = uiRect{X: textX, Y: card.Y + px(54), W: textW, H: card.H - px(70)}

	return l
}
