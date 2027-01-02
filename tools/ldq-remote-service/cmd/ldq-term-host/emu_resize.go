//go:build windows || darwin || linux

package main

import (
	"fmt"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

func rowPopcountCells(row []uv.Cell) int {
	end := 0
	for x := 0; x < len(row); {
		c := row[x]
		if c.Width == 0 {
			x++
			continue
		}
		step := c.Width
		if step < 1 {
			step = 1
		}
		if !isCellPlainBlank(c) {
			end = x + step
		}
		x += step
	}
	if end > len(row) {
		end = len(row)
	}
	return end
}

func makeBlankRow(w int) []uv.Cell {
	row := make([]uv.Cell, w)
	for i := range row {
		row[i] = uv.EmptyCell
	}
	return row
}

// reflowLogicalCells rewraps a single logical line (1+ source rows connected by soft-wrap)
// from width oldW to newW without splitting double-width glyphs, preserving explicit trailing
// spaces on wrapped rows while dropping the 1-col phantom gap before a wrapped wide char.
func reflowLogicalCells(
	rows [][]uv.Cell,
	oldW, newW int,
	trailingWraps bool,
	nextAfterGroupStartsWide bool,
	trackCur bool,
	curLocalRow, curOldX int,
) (outRows [][]uv.Cell, outWraps []bool, newCurRow, newCurCol int, curPlaced bool) {
	if newW < 1 {
		newW = 1
	}
	curRow := makeBlankRow(newW)
	dstCol := 0

	flushRow := func(wrapped bool) {
		outRows = append(outRows, curRow)
		outWraps = append(outWraps, wrapped)
		curRow = makeBlankRow(newW)
		dstCol = 0
	}

	for r := 0; r < len(rows); r++ {
		src := rows[r]
		isLast := (r == len(rows)-1) && !trailingWraps
		nextStartsWide := false
		if r+1 < len(rows) {
			nextStartsWide = len(rows[r+1]) > 0 && rows[r+1][0].Width > 1
		} else if trailingWraps {
			nextStartsWide = nextAfterGroupStartsWide
		}

		var rEnd int
		if isLast {
			rEnd = rowPopcountCells(src)
		} else {
			if len(src) >= oldW {
				rEnd = oldW
				if nextStartsWide && oldW >= 2 && isCellPlainBlank(src[oldW-1]) {
					rEnd = oldW - 1
				}
			} else {
				// Scrollback rows have trailing plain spaces trimmed by cvt.Scrollback.Push;
				// reconstruct them back to oldW (or oldW-1 before a wrapped wide char).
				rEnd = oldW
				if nextStartsWide && oldW >= 2 && len(src) <= oldW-1 {
					rEnd = oldW - 1
				}
			}
		}

		for c := 0; c < rEnd; {
			var cell uv.Cell
			if c < len(src) {
				cell = src[c]
			} else {
				cell = uv.EmptyCell
			}
			if cell.Width == 0 {
				c++
				continue
			}
			cw := cell.Width
			if cw < 1 {
				cw = 1
			}
			if cw > newW {
				cw = 1
				cell.Width = 1
			}
			if dstCol > 0 && dstCol+cw > newW {
				flushRow(true)
			}
			curRow[dstCol] = cell
			if cw == 2 && dstCol+1 < newW {
				curRow[dstCol+1] = uv.Cell{}
			}
			if trackCur && curLocalRow == r && curOldX >= c && curOldX < c+cw {
				newCurRow = len(outRows)
				newCurCol = dstCol
				curPlaced = true
			}
			dstCol += cw
			c += cw
		}

		if trackCur && curLocalRow == r && !curPlaced && curOldX >= rEnd {
			targetRow := len(outRows)
			targetCol := dstCol + (curOldX - rEnd)
			if targetCol >= newW {
				targetCol = newW - 1
			}
			newCurRow = targetRow
			newCurCol = targetCol
			curPlaced = true
		}
	}

	flushRow(trailingWraps)
	return outRows, outWraps, newCurRow, newCurCol, curPlaced
}

// resizeEmulatorWithReflow resizes charm.land/cvt and softWrapTracker together.
// On alt-screen (btop/nano/vim/agy), it resizes without reflowing.
// On primary screen, it performs wide-char-aware reflow and pushes overflow top rows
// into scrollback (matching Windows ConPTY OpenConsole.exe and client libvterm) so
// reconnect/takeover/alt-exit snapshots never overwrite history with a drifted cursor.
func resizeEmulatorWithReflow(emu *cvt.Emulator, wraps *softWrapTracker, newW, newH int) {
	if emu == nil || newW < 1 || newH < 1 {
		return
	}
	oldW, oldH := emu.Width(), emu.Height()
	if oldW == newW && oldH == newH {
		return
	}
	if emu.IsAltScreen() {
		emu.Resize(newW, newH)
		if wraps != nil {
			wraps.Resize(newW, newH)
		}
		return
	}

	oldCur := emu.CursorPosition()
	if oldCur.X < 0 {
		oldCur.X = 0
	} else if oldCur.X >= oldW {
		oldCur.X = oldW - 1
	}
	if oldCur.Y < 0 {
		oldCur.Y = 0
	} else if oldCur.Y >= oldH {
		oldCur.Y = oldH - 1
	}

	oldScreen := make([][]uv.Cell, oldH)
	oldScreenWrap := make([]bool, oldH)
	for y := 0; y < oldH; y++ {
		oldScreen[y] = snapshotEmulatorRow(emu, y, oldW)
		if wraps != nil && y < len(wraps.screenWrap) {
			oldScreenWrap[y] = wraps.screenWrap[y]
		}
	}

	sb := emu.Scrollback()
	var oldSbLines []uv.Line
	var oldSbWraps []bool
	if sb != nil {
		oldSbLines = sb.Lines()
		oldSbWraps = make([]bool, len(oldSbLines))
		if wraps != nil {
			for i := range oldSbLines {
				oldSbWraps[i] = wraps.RowWraps(i, len(oldSbLines))
			}
		}
	}

	// Keep active rows through max(cursor row, last visible row); discard trailing blank
	// rows at the bottom before pushing top rows into scrollback (matching ConPTY & libvterm).
	lastUsedRow := oldCur.Y
	for y := oldH - 1; y > lastUsedRow; y-- {
		if rowHasVisibleCell(oldScreen[y]) {
			lastUsedRow = y
			break
		}
	}

	// Reflow primary screen logical lines [0..lastUsedRow] to newW.
	var screenRows [][]uv.Cell
	var screenWraps []bool
	newCurRow := 0
	newCurCol := 0
	curPlaced := false

	for i := 0; i <= lastUsedRow; {
		j := i
		for j < lastUsedRow && oldScreenWrap[j] {
			j++
		}
		track := oldCur.Y >= i && oldCur.Y <= j
		if newW == oldW {
			base := len(screenRows)
			for r := i; r <= j; r++ {
				screenRows = append(screenRows, oldScreen[r])
				screenWraps = append(screenWraps, r < j)
			}
			if track {
				newCurRow = base + (oldCur.Y - i)
				newCurCol = oldCur.X
				if newCurCol >= newW {
					newCurCol = newW - 1
				}
				curPlaced = true
			}
		} else {
			grpRows, grpWraps, cRow, cCol, placed := reflowLogicalCells(
				oldScreen[i:j+1],
				oldW, newW,
				false, false,
				track, oldCur.Y-i, oldCur.X,
			)
			if placed {
				newCurRow = len(screenRows) + cRow
				newCurCol = cCol
				curPlaced = true
			}
			screenRows = append(screenRows, grpRows...)
			screenWraps = append(screenWraps, grpWraps...)
		}
		i = j + 1
	}

	if !curPlaced {
		if len(screenRows) > 0 {
			newCurRow = len(screenRows) - 1
		}
		newCurCol = min(oldCur.X, newW-1)
	}

	overflow := 0
	if len(screenRows) > newH {
		overflow = len(screenRows) - newH
	}
	overflowRows := screenRows[:overflow]
	overflowWraps := screenWraps[:overflow]
	liveRows := screenRows[overflow:]
	liveWraps := screenWraps[overflow:]

	newCurY := newCurRow - overflow
	if newCurY < 0 {
		newCurY = 0
	} else if newCurY >= newH {
		newCurY = newH - 1
	}
	newCurX := newCurCol
	if newCurX < 0 {
		newCurX = 0
	} else if newCurX >= newW {
		newCurX = newW - 1
	}

	// Reflow scrollback when width changed, and append any screen overflow rows.
	maxSb := cvt.DefaultScrollbackSize
	if wraps != nil && wraps.maxScrollback > 0 {
		maxSb = wraps.maxScrollback
	}
	var newSbRows [][]uv.Cell
	var newSbWraps []bool
	if newW != oldW && len(oldSbLines) > 0 {
		screenRow0StartsWide := len(screenRows) > 0 && len(screenRows[0]) > 0 && screenRows[0][0].Width > 1
		for i := 0; i < len(oldSbLines); {
			j := i
			for j+1 < len(oldSbLines) && oldSbWraps[j] {
				j++
			}
			continuesToScreen := (j+1 == len(oldSbLines)) && oldSbWraps[j]
			if i == j && !continuesToScreen && rowPopcountCells(oldSbLines[i]) <= newW {
				// Fast path: single non-wrapped scrollback line already fits in newW.
				newSbRows = append(newSbRows, oldSbLines[i])
				newSbWraps = append(newSbWraps, false)
				i = j + 1
				continue
			}
			grp := make([][]uv.Cell, j-i+1)
			for k := i; k <= j; k++ {
				grp[k-i] = oldSbLines[k]
			}
			grpRows, grpWraps, _, _, _ := reflowLogicalCells(
				grp,
				oldW, newW,
				continuesToScreen, screenRow0StartsWide,
				false, 0, 0,
			)
			newSbRows = append(newSbRows, grpRows...)
			newSbWraps = append(newSbWraps, grpWraps...)
			i = j + 1
		}
		newSbRows = append(newSbRows, overflowRows...)
		newSbWraps = append(newSbWraps, overflowWraps...)
	} else {
		newSbWraps = append(newSbWraps, oldSbWraps...)
		newSbWraps = append(newSbWraps, overflowWraps...)
	}

	if len(newSbWraps) > maxSb {
		drop := len(newSbWraps) - maxSb
		newSbWraps = newSbWraps[drop:]
		if len(newSbRows) > maxSb {
			newSbRows = newSbRows[len(newSbRows)-maxSb:]
		}
	}

	// Apply resized geometry and repopulate screen + scrollback + cursor in cvt.
	emu.Resize(newW, newH)
	if sb != nil {
		if newW != oldW {
			sb.Clear()
			for _, r := range newSbRows {
				sb.Push(uv.Line(r))
			}
		} else if overflow > 0 {
			for _, r := range overflowRows {
				sb.Push(uv.Line(r))
			}
		}
	}

	finalScreenWraps := make([]bool, newH)
	finalNonEmpty := make([]bool, newH)
	empty := uv.EmptyCell
	for y := 0; y < newH; y++ {
		if y < len(liveRows) {
			row := liveRows[y]
			if y < len(liveWraps) {
				finalScreenWraps[y] = liveWraps[y]
			}
			for x := 0; x < newW; {
				if x >= len(row) {
					emu.SetCell(x, y, &empty)
					x++
					continue
				}
				c := row[x]
				if c.Width == 0 {
					x++
					continue
				}
				if !isCellPlainBlank(c) {
					finalNonEmpty[y] = true
				}
				emu.SetCell(x, y, &c)
				if c.Width > 1 {
					x += c.Width
				} else {
					x++
				}
			}
		} else {
			for x := 0; x < newW; x++ {
				emu.SetCell(x, y, &empty)
			}
		}
	}
	_, _ = emu.WriteString(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurX+1))

	if wraps != nil {
		wraps.ResetFromReflow(newW, newH, newCurX, newCurY, finalScreenWraps, finalNonEmpty, newSbWraps)
		wraps.syncScrollbackLen(emu.ScrollbackLen())
	}
}
