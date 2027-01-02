//go:build windows || darwin || linux

package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/cvt"
	"com.ldq/ldq-tunnel/termhostproto"
	"github.com/charmbracelet/x/ansi"
)

const (
	vtSnapshotChunkBytes = 32 * 1024
	maxSubPendingBytes   = 4 * 1024 * 1024
	maxSubSnapshotBytes  = 16 * 1024 * 1024
)

type daemonPTYMeta struct {
	ShellID        string
	ShellLabel     string
	Elevated       bool
	Username       string
	HomeDir        string
	UID            int
	GID            int
	SuggestEnabled bool
	SuggestStandby bool
	PID            uint32
}

type daemonPTYProc interface {
	Read(buf []byte) (int, error)
	Write(buf []byte) (int, error)
	Resize(cols, rows uint16) error
	Kill()
	Wait() int
	Close()
	Meta() daemonPTYMeta
}

type daemonSub struct {
	id               uint64
	closed           atomic.Bool
	onDetach         atomic.Pointer[func()]
	vtMode           bool
	viewCols         uint16
	viewRows         uint16
	isFramed         bool
	framedPrev       *framedScreenState
	framedDirty      bool
	needsPrimarySync bool

	qMu          sync.Mutex
	wakeCh       chan struct{}
	pendingData  []byte
	pendingSeq   uint64
	needsResync  bool
	hasTitle     bool
	pendingTitle string
	hasExit      bool
	exitCode     int
}

func newDaemonSub(id uint64, vtMode bool) *daemonSub {
	return &daemonSub{
		id:     id,
		vtMode: vtMode,
		wakeCh: make(chan struct{}, 1),
	}
}

func (s *daemonSub) signalWake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *daemonSub) setOnDetach(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.onDetach.Store(&fn)
	if s.closed.Load() {
		if p := s.onDetach.Swap(nil); p != nil {
			(*p)()
		}
	}
}

func (s *daemonSub) enqueueData(seqEnd uint64, data []byte) bool {
	if s == nil || len(data) == 0 {
		return true
	}
	s.qMu.Lock()
	if s.closed.Load() {
		s.qMu.Unlock()
		return false
	}
	if s.needsResync {
		s.pendingSeq = seqEnd
		s.qMu.Unlock()
		s.signalWake()
		return true
	}
	if len(s.pendingData)+len(data) > maxSubPendingBytes {
		if s.vtMode {
			// Instead of kicking a live vtMode subscriber off with EOF during bursty output,
			// coalesce by dropping stale bytes and scheduling a clean full VT resync.
			s.pendingData = s.pendingData[:0]
			s.pendingSeq = seqEnd
			s.needsResync = true
			s.qMu.Unlock()
			s.signalWake()
			return true
		}
		s.qMu.Unlock()
		return false
	}
	s.pendingData = append(s.pendingData, data...)
	s.pendingSeq = seqEnd
	s.qMu.Unlock()
	s.signalWake()
	return true
}

func (s *daemonSub) enqueueSnapshot(seqEnd uint64, data []byte) bool {
	if s == nil || len(data) == 0 {
		return true
	}
	if len(data) > maxSubSnapshotBytes {
		return false
	}
	s.qMu.Lock()
	if s.closed.Load() {
		s.qMu.Unlock()
		return false
	}
	// A full VT snapshot supersedes any queued incremental output.
	if cap(s.pendingData) >= len(data) {
		s.pendingData = s.pendingData[:len(data)]
		copy(s.pendingData, data)
	} else {
		s.pendingData = make([]byte, len(data))
		copy(s.pendingData, data)
	}
	s.pendingSeq = seqEnd
	s.needsResync = false
	s.qMu.Unlock()
	s.signalWake()
	return true
}

func (s *daemonSub) enqueueTitle(title string) {
	if s == nil || s.closed.Load() {
		return
	}
	s.qMu.Lock()
	if !s.closed.Load() {
		s.hasTitle = true
		s.pendingTitle = title
	}
	s.qMu.Unlock()
	s.signalWake()
}

func (s *daemonSub) enqueueExit(code int) {
	if s == nil {
		return
	}
	s.qMu.Lock()
	if !s.closed.Load() {
		s.hasExit = true
		s.exitCode = code
	}
	s.qMu.Unlock()
	s.signalWake()
}

type sessionDaemon struct {
	id            string
	goos          string
	proc          daemonPTYProc
	ring          *termhostproto.RingBuffer
	emu           *cvt.Emulator
	wraps         *softWrapTracker
	modes         trackedDECModes
	suggest       *inlineSuggestEngine
	queryStripper vtQueryStripper

	mu                sync.Mutex
	title             string
	autoTitle         string
	customTitle       bool
	pendingTitle      string
	pendingCursorHeal bool
	cols         uint16
	rows         uint16
	ptyResizeMu  sync.Mutex
	lastPTYCols  uint16
	lastPTYRows  uint16
	activeSubID  uint64
	createdAtMs  int64
	lastActiveMs int64
	sortOrder    int64
	ownerFP      string
	ownerName    string
	state        string // "running" | "exited"
	running      atomic.Bool
	exitCode     int
	subs         map[uint64]*daemonSub
	subSeq       uint64
	dirtyCh      chan struct{}
	stopOnce     sync.Once
	stopCh       chan struct{}
}

func newSessionDaemon(id, goos string, proc daemonPTYProc, titleFlag, ownerFP, ownerName string, cols, rows uint16) *sessionDaemon {
	meta := proc.Meta()
	defaultTitle := termhostproto.FormatDefaultTitleForOS(meta.ShellLabel, meta.Elevated, goos)
	customTitle := termhostproto.SanitizeTitle(titleFlag)
	title := defaultTitle
	isCustom := false
	if customTitle != "" {
		title = customTitle
		isCustom = true
	}
	emu := cvt.NewEmulator(int(cols), int(rows))
	emu.SetScrollbackSize(cvt.DefaultScrollbackSize)
	nowMs := time.Now().UnixMilli()
	d := &sessionDaemon{
		id:           id,
		goos:         goos,
		proc:         proc,
		ring:         termhostproto.NewRingBuffer(termhostproto.RingBufferBytes),
		emu:          emu,
		wraps:        newSoftWrapTracker(int(cols), int(rows), cvt.DefaultScrollbackSize),
		modes:        newTrackedDECModes(),
		suggest:      newInlineSuggestEngine(meta),
		title:        title,
		autoTitle:    defaultTitle,
		customTitle:  isCustom,
		cols:         cols,
		rows:         rows,
		lastPTYCols:  cols,
		lastPTYRows:  rows,
		createdAtMs:  nowMs,
		lastActiveMs: nowMs,
		ownerFP:      strings.TrimSpace(ownerFP),
		ownerName:    strings.TrimSpace(ownerName),
		state:        "running",
		subs:         make(map[uint64]*daemonSub),
		dirtyCh:      make(chan struct{}, 1),
		stopCh:       make(chan struct{}),
	}
	d.running.Store(true)
	// Callbacks run synchronously inside d.emu.Write while d.mu is already held.
	emu.SetCallbacks(cvt.Callbacks{
		Title: func(raw string) {
			clean := termhostproto.NormalizeAutoTitle(termhostproto.SanitizeTitle(raw))
			if clean == "" {
				return
			}
			d.autoTitle = clean
			if !d.customTitle && clean != d.title {
				d.title = clean
				d.pendingTitle = clean
			}
		},
		EnableMode: func(mode ansi.Mode) {
			d.modes.set(mode, true)
		},
		DisableMode: func(mode ansi.Mode) {
			d.modes.set(mode, false)
		},
		CursorStyle: func(_ cvt.CursorStyle, _ bool) {
			d.modes.cursorStyleExplicit = true
		},
	})
	emu.RegisterOscHandler(133, func(data []byte) bool {
		payload := data
		if bytes.HasPrefix(payload, []byte("133;")) {
			payload = payload[4:]
		}
		if len(payload) > 0 && (payload[0] == 'A' || payload[0] == 'B') && (len(payload) == 1 || payload[1] == ';') {
			// Shell is displaying an interactive prompt on the primary screen; if a prior TUI
			// crashed or exited without emitting DECTCEM ?25h, heal cursor visibility automatically.
			if !d.emu.IsAltScreen() && !d.modes.cursorVisible {
				d.pendingCursorHeal = true
			}
		}
		d.suggest.HandleOSC133(d.emu, d.proc, data)
		return true
	})
	return d
}

func (d *sessionDaemon) metaLocked() termhostproto.SessionMeta {
	pm := d.proc.Meta()
	return termhostproto.SessionMeta{
		SessionID:     d.id,
		Title:         d.title,
		CustomTitle:   d.customTitle,
		Shell:         pm.ShellID,
		ShellLabel:    pm.ShellLabel,
		Elevated:      pm.Elevated,
		Username:      pm.Username,
		PID:           pm.PID,
		Cols:          d.cols,
		Rows:          d.rows,
		State:         d.state,
		ExitCode:      d.exitCode,
		CreatedAtMs:   d.createdAtMs,
		LastActiveMs:  d.lastActiveMs,
		AttachedCount: len(d.subs),
		OwnerFP:       d.ownerFP,
		OwnerName:     d.ownerName,
		Seq:           d.ring.EndSeq(),
		SortOrder:     d.sortOrder,
	}
}

func (d *sessionDaemon) info() termhostproto.SessionMeta {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.metaLocked()
}

func (d *sessionDaemon) setCustomTitle(raw string) termhostproto.SessionMeta {
	clean := termhostproto.SanitizeTitle(raw)
	pm := d.proc.Meta()
	d.mu.Lock()
	var nextTitle string
	var changed bool
	if clean == "" {
		restored := d.autoTitle
		if restored == "" {
			restored = termhostproto.FormatDefaultTitleForOS(pm.ShellLabel, pm.Elevated, d.goos)
		}
		changed = d.customTitle || d.title != restored
		d.customTitle = false
		d.title = restored
		nextTitle = restored
	} else {
		changed = !d.customTitle || d.title != clean
		d.title = clean
		d.customTitle = true
		nextTitle = clean
	}
	d.lastActiveMs = time.Now().UnixMilli()
	meta := d.metaLocked()
	var subs []*daemonSub
	if changed {
		subs = make([]*daemonSub, 0, len(d.subs))
		for _, sub := range d.subs {
			subs = append(subs, sub)
		}
	}
	d.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueTitle(nextTitle)
	}
	return meta
}

func (d *sessionDaemon) enqueueBytesLocked(sub *daemonSub, data []byte, baseSeq uint64) bool {
	if len(data) == 0 {
		return true
	}
	return sub.enqueueSnapshot(baseSeq, data)
}

func (d *sessionDaemon) notifyDirty() {
	select {
	case d.dirtyCh <- struct{}{}:
	default:
	}
}

// syncPTYSize serializes kernel PTY TIOCSWINSZ updates against concurrent attach/resize/detach
// goroutines so out-of-order calls can never leave the PTY stuck at a stale width behind d.emu.
// Returns true when an actual PTY resize ioctl was issued.
func (d *sessionDaemon) syncPTYSize() bool {
	d.ptyResizeMu.Lock()
	defer d.ptyResizeMu.Unlock()

	d.mu.Lock()
	if d.state != "running" || d.proc == nil {
		d.mu.Unlock()
		return false
	}
	targetCols, targetRows := d.cols, d.rows
	d.mu.Unlock()

	if targetCols == 0 || targetRows == 0 {
		return false
	}
	if targetCols == d.lastPTYCols && targetRows == d.lastPTYRows {
		return false
	}
	if err := d.proc.Resize(targetCols, targetRows); err == nil {
		d.lastPTYCols = targetCols
		d.lastPTYRows = targetRows
		return true
	}
	return false
}

// activateSubLocked switches active PTY ownership to sub, resizes d.emu when dimensions
// differ, and queues clean matched snapshots or framed renders for vtMode subs.
// When preserveSelfIfMatched is true and sub was already the active matched client,
// sub is NOT overwritten with a synthetic snapshot so its local terminal resizes natively.
// Caller must hold d.mu and must call d.proc.Resize(resizeW, resizeH) after unlocking if needResize.
func (d *sessionDaemon) activateSubLocked(sub *daemonSub, skipSelfSend, preserveSelfIfMatched bool) (needResize bool, resizeW, resizeH uint16, dropped []*daemonSub) {
	if sub == nil || !sub.vtMode || sub.viewCols == 0 || sub.viewRows == 0 {
		return false, 0, 0, nil
	}
	wasAlreadyMatchedActive := d.activeSubID == sub.id && !sub.isFramed
	c, r := termhostproto.ClampSize(sub.viewCols, sub.viewRows)
	sub.viewCols = c
	sub.viewRows = r
	d.activeSubID = sub.id
	d.lastActiveMs = time.Now().UnixMilli()

	prevW, prevH := d.emu.Width(), d.emu.Height()
	dimChanged := prevW != int(c) || prevH != int(r)
	if dimChanged {
		d.cols = c
		d.rows = r
		resizeEmulatorWithReflow(d.emu, d.wraps, int(c), int(r))
		needResize = true
		resizeW = c
		resizeH = r
	}

	seqNow := d.ring.EndSeq()
	inAlt := d.emu.IsAltScreen()
	var matchedSnap []byte
	for _, other := range d.subs {
		if !other.vtMode {
			continue
		}
		wantFramed := int(other.viewCols) != int(c) || int(other.viewRows) != int(r)
		if preserveSelfIfMatched && wasAlreadyMatchedActive && other.id == sub.id && !wantFramed {
			if dimChanged {
				// cvt does not reflow or push scrollback on Resize(), whereas libvterm/Termux do;
				// queue a primary resync so exiting alt-screen (btop/nano/vim/agy) immediately
				// re-aligns screen content and cursor row without flickering mid-drag.
				other.needsPrimarySync = true
			}
			continue
		}
		shouldRefresh := dimChanged || (other.id == sub.id && other.isFramed) || other.isFramed != wantFramed
		if !shouldRefresh {
			continue
		}
		other.isFramed = wantFramed
		other.framedDirty = false
		if skipSelfSend && other.id == sub.id {
			other.framedPrev = nil
			continue
		}
		if !wantFramed {
			other.framedPrev = nil
			other.needsPrimarySync = inAlt
			if matchedSnap == nil {
				matchedSnap = renderMatchedSnapshotWithWraps(d.emu, d.modes, d.wraps)
				if osc := d.suggest.CurrentOSCBytes(); len(osc) > 0 {
					matchedSnap = append(matchedSnap, osc...)
				}
			}
			if !d.enqueueBytesLocked(other, matchedSnap, seqNow) {
				dropped = append(dropped, other)
			}
		} else {
			other.framedPrev = nil
			frame, next := renderFramedFrame(d.emu, int(other.viewCols), int(other.viewRows), nil, d.modes)
			other.framedPrev = next
			if len(frame) > 0 {
				frame = append(frame, "\x1b]7771;c\x1b\\"...)
			}
			if len(frame) > 0 && !d.enqueueBytesLocked(other, frame, seqNow) {
				dropped = append(dropped, other)
			}
		}
	}
	return needResize, resizeW, resizeH, dropped
}

func (d *sessionDaemon) detachSub(sub *daemonSub) {
	if sub == nil {
		return
	}
	d.mu.Lock()
	delete(d.subs, sub.id)
	exited := d.state != "running"
	remaining := len(d.subs)
	wasActive := d.activeSubID == sub.id
	var nextActive *daemonSub
	if wasActive && !exited {
		for _, cand := range d.subs {
			if cand.vtMode && cand.viewCols > 0 && cand.viewRows > 0 {
				if nextActive == nil || cand.id > nextActive.id {
					nextActive = cand
				}
			}
		}
	}
	var (
		needResize bool
		dropped    []*daemonSub
	)
	if nextActive != nil {
		needResize, _, _, dropped = d.activateSubLocked(nextActive, false, false)
	} else if wasActive {
		d.activeSubID = 0
	}
	d.mu.Unlock()

	if sub.closed.CompareAndSwap(false, true) {
		sub.signalWake()
		if p := sub.onDetach.Swap(nil); p != nil {
			(*p)()
		}
	}
	for _, ds := range dropped {
		d.detachSub(ds)
	}
	if needResize {
		d.syncPTYSize()
	}
	if exited && remaining == 0 {
		d.requestStop()
	}
}

func (d *sessionDaemon) requestStop() {
	d.stopOnce.Do(func() {
		close(d.stopCh)
	})
}

func (d *sessionDaemon) framedFlushLoop() {
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-d.stopCh:
			return
		case <-d.dirtyCh:
			if timer == nil {
				timer = time.NewTimer(16 * time.Millisecond)
				timerC = timer.C
			}
		case <-timerC:
			timer = nil
			timerC = nil
			d.flushFramedSubs()
		}
	}
}

func (d *sessionDaemon) flushFramedSubs() {
	d.mu.Lock()
	if d.state != "running" {
		d.mu.Unlock()
		return
	}
	seqNow := d.ring.EndSeq()
	var dropped []*daemonSub
	for _, sub := range d.subs {
		if !sub.vtMode || !sub.isFramed || !sub.framedDirty {
			continue
		}
		sub.framedDirty = false
		frame, next := renderFramedFrame(d.emu, int(sub.viewCols), int(sub.viewRows), sub.framedPrev, d.modes)
		sub.framedPrev = next
		if len(frame) > 0 && !sub.enqueueData(seqNow, frame) {
			dropped = append(dropped, sub)
		}
	}
	d.mu.Unlock()
	for _, ds := range dropped {
		d.detachSub(ds)
	}
}

func (d *sessionDaemon) drainEmuResponses() {
	// charm.land/cvt uses an unbuffered io.Pipe for query responses (DA1/DA2/DSR/CPR/DECRQM/OSC/InBandResize).
	// NEVER acquire d.mu here (readLoop/activateSubLocked hold d.mu across emu.Write/emu.Resize —
	// acquiring d.mu here causes an immediate AB-BA deadlock on TUIs like agy!).
	// Decouple emu.Read from proc.Write via a bounded 64 KiB queue so PTY backpressure cannot
	// block emu.Write either.
	const maxQueuedBytes = 64 * 1024
	var (
		qMu     sync.Mutex
		qCond   = sync.NewCond(&qMu)
		qBuf    []byte
		qClosed bool
	)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			qMu.Lock()
			for len(qBuf) == 0 && !qClosed {
				qCond.Wait()
			}
			if len(qBuf) == 0 && qClosed {
				qMu.Unlock()
				return
			}
			batch := append([]byte(nil), qBuf...)
			qBuf = qBuf[:0]
			qMu.Unlock()

			if d.running.Load() {
				_, _ = d.proc.Write(batch)
			}
		}
	}()
	defer func() {
		qMu.Lock()
		qClosed = true
		qCond.Broadcast()
		qMu.Unlock()
		<-writerDone
	}()

	buf := make([]byte, 1024)
	for {
		n, err := d.emu.Read(buf)
		if n > 0 && d.running.Load() {
			qMu.Lock()
			if len(qBuf)+n <= maxQueuedBytes {
				qBuf = append(qBuf, buf[:n]...)
				qCond.Signal()
			}
			qMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (d *sessionDaemon) readLoop() {
	go d.drainEmuResponses()
	go d.framedFlushLoop()

	buf := make([]byte, 16*1024)
	for {
		n, err := d.proc.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			nowMs := time.Now().UnixMilli()

			d.mu.Lock()
			chunk = d.suggest.FilterInternalOSCs(chunk)
			if len(chunk) == 0 {
				d.lastActiveMs = nowMs
				d.mu.Unlock()
				continue
			}
			wasAlt := d.emu.IsAltScreen()
			d.lastActiveMs = nowMs
			d.pendingTitle = ""
			d.pendingCursorHeal = false
			_, _ = d.emu.Write(chunk)
			d.wraps.Feed(chunk, d.emu.ScrollbackLen())
			nowAlt := d.emu.IsAltScreen()
			healCursor := d.pendingCursorHeal && !nowAlt && !d.modes.cursorVisible
			d.pendingCursorHeal = false
			if healCursor {
				d.modes.cursorVisible = true
				_, _ = d.emu.Write([]byte("\x1b[?25h"))
			}
			newTitle := d.pendingTitle
			d.pendingTitle = ""

			fwdChunk := d.queryStripper.Filter(chunk)
			if healCursor {
				fwdChunk = append(fwdChunk, "\x1b[?25h"...)
			}
			seqEnd := d.ring.EndSeq()
			if len(fwdChunk) > 0 {
				seqEnd = d.ring.Write(fwdChunk)
			}

			outChunk := fwdChunk
			if oscSuggest, changed := d.suggest.Evaluate(d.emu, d.modes, d.proc); changed && len(oscSuggest) > 0 {
				outChunk = make([]byte, len(fwdChunk)+len(oscSuggest))
				copy(outChunk, fwdChunk)
				copy(outChunk[len(fwdChunk):], oscSuggest)
			}

			exitedAlt := wasAlt && !nowAlt
			var primarySyncSnap []byte
			needFramedFlush := false
			var dropped []*daemonSub
			var titleSubs []*daemonSub
			for _, sub := range d.subs {
				if sub.vtMode && sub.isFramed {
					sub.framedDirty = true
					needFramedFlush = true
				} else if exitedAlt && sub.vtMode && sub.needsPrimarySync {
					sub.needsPrimarySync = false
					if primarySyncSnap == nil {
						primarySyncSnap = renderMatchedSnapshotWithWraps(d.emu, d.modes, d.wraps)
						if osc := d.suggest.CurrentOSCBytes(); len(osc) > 0 {
							primarySyncSnap = append(primarySyncSnap, osc...)
						} else {
							primarySyncSnap = append(primarySyncSnap, "\x1b]7771;c\x1b\\"...)
						}
					}
					if !d.enqueueBytesLocked(sub, primarySyncSnap, seqEnd) {
						dropped = append(dropped, sub)
						continue
					}
				} else if len(outChunk) > 0 {
					if !sub.enqueueData(seqEnd, outChunk) {
						dropped = append(dropped, sub)
						continue
					}
				}
				if newTitle != "" {
					titleSubs = append(titleSubs, sub)
				}
			}
			d.mu.Unlock()

			for _, ds := range dropped {
				d.detachSub(ds)
			}
			for _, sub := range titleSubs {
				sub.enqueueTitle(newTitle)
			}
			if needFramedFlush {
				d.notifyDirty()
			}
		}
		if err != nil {
			break
		}
	}

	d.running.Store(false)
	_ = d.emu.Close()
	code := d.proc.Wait()
	d.proc.Close()

	d.mu.Lock()
	d.state = "exited"
	d.exitCode = code
	d.lastActiveMs = time.Now().UnixMilli()
	subs := make([]*daemonSub, 0, len(d.subs))
	for _, sub := range d.subs {
		subs = append(subs, sub)
	}
	d.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueExit(code)
	}
	if len(subs) == 0 {
		d.requestStop()
		return
	}
	// Grace window so connected clients receive the exit code before shutting down.
	delay := 15 * time.Second
	if code != 0 {
		delay = 90 * time.Second
	}
	time.AfterFunc(delay, func() {
		d.requestStop()
	})
}

func (d *sessionDaemon) handleClient(pipe io.ReadWriteCloser) {
	defer pipe.Close()

	var req termhostproto.HelloRequest
	if err := termhostproto.ReadJSONFrame(pipe, termhostproto.MsgHello, &req); err != nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "info"
	}

	switch action {
	case "info":
		meta := d.info()
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			Info:          &meta,
			CurrentSeq:    meta.Seq,
		})
		return

	case "rename":
		meta := d.setCustomTitle(req.Title)
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			Info:          &meta,
			CurrentSeq:    meta.Seq,
		})
		return

	case "set_order":
		d.mu.Lock()
		if req.SortOrder >= 0 {
			d.sortOrder = req.SortOrder
		}
		meta := d.metaLocked()
		d.mu.Unlock()
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			Info:          &meta,
			CurrentSeq:    meta.Seq,
		})
		return

	case "kill":
		d.proc.Kill()
		meta := d.info()
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			Info:          &meta,
		})
		return

	case "stage_paste":
		meta := d.proc.Meta()
		ext := termhostproto.SanitizePasteExt(req.PasteExt, req.PasteKind)
		shaHex := termhostproto.NormalizePasteSHA256(req.PasteSHA256)
		if req.PasteSize <= 0 || req.PasteSize > termhostproto.StagePasteMaxBytes {
			_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
				OK:    false,
				Error: "粘贴文件大小超出限制（最大 20 MB）",
			})
			return
		}
		dir := termhostproto.ResolvePasteDir(d.goos, meta.UID)
		if err := termhostproto.EnsurePasteDir(dir, meta.UID, meta.GID); err != nil {
			_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
				OK:    false,
				Error: "创建临时目录失败: " + err.Error(),
			})
			return
		}
		if existing := termhostproto.FindExistingStagedPaste(dir, ext, shaHex, req.PasteSize); existing != "" {
			_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
				OK:            true,
				ProtoVersion:  termhostproto.ProtoVersion,
				DaemonVersion: daemonVersion,
				StagedPath:    existing,
				AlreadyExists: true,
			})
			return
		}
		if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			PasteNeedData: true,
		}); err != nil {
			return
		}
		frameReader := termhostproto.NewDataFrameReader(pipe, termhostproto.MsgData, req.PasteSize)
		stagedPath, _, err := termhostproto.StagePasteFromReader(dir, ext, req.PasteKind, shaHex, req.PasteSize, meta.UID, meta.GID, frameReader)
		if err != nil {
			_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
				OK:    false,
				Error: err.Error(),
			})
			return
		}
		_ = termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			DaemonVersion: daemonVersion,
			StagedPath:    stagedPath,
		})
		return

	case "snapshot":
		d.mu.Lock()
		snap := renderMatchedSnapshotWithWraps(d.emu, d.modes, d.wraps)
		endSeq := d.ring.EndSeq()
		meta := d.metaLocked()
		d.mu.Unlock()

		if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			RenderMode:    "vt",
			DaemonVersion: daemonVersion,
			Info:          &meta,
			ReplayBaseSeq: endSeq,
			CurrentSeq:    endSeq,
		}); err != nil {
			return
		}
		for off := 0; off < len(snap); off += vtSnapshotChunkBytes {
			end := off + vtSnapshotChunkBytes
			if end > len(snap) {
				end = len(snap)
			}
			chunk := snap[off:end]
			frame := make([]byte, 8+len(chunk))
			binary.BigEndian.PutUint64(frame[:8], endSeq)
			copy(frame[8:], chunk)
			if err := termhostproto.WriteFrame(pipe, termhostproto.MsgData, frame); err != nil {
				return
			}
		}
		return

	case "attach":
		vtMode := strings.EqualFold(strings.TrimSpace(req.RenderMode), "vt")

		d.mu.Lock()
		exited := d.state != "running"
		exitCode := d.exitCode
		var (
			sub        *daemonSub
			replay     []byte
			replayBase uint64
			endSeq     uint64
			needResize bool
			dropped    []*daemonSub
		)
		if vtMode {
			endSeq = d.ring.EndSeq()
			replayBase = endSeq
			if !exited {
				d.subSeq++
				sub = newDaemonSub(d.subSeq, true)
				d.subs[sub.id] = sub
				if req.Cols > 0 && req.Rows > 0 {
					sub.viewCols, sub.viewRows = termhostproto.ClampSize(req.Cols, req.Rows)
					needResize, _, _, dropped = d.activateSubLocked(sub, true, false)
				} else {
					sub.viewCols = uint16(d.emu.Width())
					sub.viewRows = uint16(d.emu.Height())
					if d.activeSubID == 0 {
						d.activeSubID = sub.id
					}
				}
			}
			replay = renderMatchedSnapshotWithWraps(d.emu, d.modes, d.wraps)
			if sub != nil && d.emu.IsAltScreen() {
				sub.needsPrimarySync = true
			}
			if osc := d.suggest.CurrentOSCBytes(); len(osc) > 0 {
				replay = append(replay, osc...)
			}
		} else {
			replay, replayBase, endSeq = d.ring.SnapshotFrom(req.LastSeq)
			if !exited {
				d.subSeq++
				sub = newDaemonSub(d.subSeq, false)
				d.subs[sub.id] = sub
			}
		}
		meta := d.metaLocked()
		d.mu.Unlock()

		for _, ds := range dropped {
			d.detachSub(ds)
		}
		if sub != nil {
			sub.setOnDetach(func() {
				_ = pipe.Close()
			})
		}

		respMode := ""
		if vtMode {
			respMode = "vt"
		}
		if err := termhostproto.WriteJSONFrame(pipe, termhostproto.MsgHelloResp, termhostproto.HelloResponse{
			OK:            true,
			ProtoVersion:  termhostproto.ProtoVersion,
			RenderMode:    respMode,
			DaemonVersion: daemonVersion,
			Info:          &meta,
			ReplayBaseSeq: replayBase,
			CurrentSeq:    endSeq,
		}); err != nil {
			d.detachSub(sub)
			return
		}

		var wMu sync.Mutex
		writeOut := func(msgType byte, payload []byte) error {
			wMu.Lock()
			defer wMu.Unlock()
			return termhostproto.WriteFrame(pipe, msgType, payload)
		}

		const replayChunk = 32 * 1024
		seqCursor := replayBase
		for off := 0; off < len(replay); off += replayChunk {
			end := off + replayChunk
			if end > len(replay) {
				end = len(replay)
			}
			chunk := replay[off:end]
			if !vtMode {
				seqCursor += uint64(len(chunk))
			}
			frame := make([]byte, 8+len(chunk))
			binary.BigEndian.PutUint64(frame[:8], seqCursor)
			copy(frame[8:], chunk)
			if err := writeOut(termhostproto.MsgData, frame); err != nil {
				d.detachSub(sub)
				return
			}
		}

		if exited {
			var codeBuf [4]byte
			binary.BigEndian.PutUint32(codeBuf[:], uint32(int32(exitCode)))
			_ = writeOut(termhostproto.MsgExit, codeBuf[:])
			return
		}

		if vtMode {
			if needResize {
				d.syncPTYSize()
			}
		} else if req.Cols > 0 && req.Rows > 0 {
			// Legacy raw attach: apply requested size only after the snapshot replay has been flushed.
			c, r := termhostproto.ClampSize(req.Cols, req.Rows)
			d.mu.Lock()
			changed := d.state == "running" && (d.cols != c || d.rows != r)
			if changed {
				d.cols = c
				d.rows = r
				resizeEmulatorWithReflow(d.emu, d.wraps, int(c), int(r))
				d.lastActiveMs = time.Now().UnixMilli()
			}
			d.mu.Unlock()
			if changed {
				d.syncPTYSize()
			}
		}

		defer d.detachSub(sub)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				_ = pipe.Close()
			}()
			writeDataChunks := func(seqEnd uint64, data []byte) error {
				for off := 0; off < len(data); off += vtSnapshotChunkBytes {
					end := off + vtSnapshotChunkBytes
					if end > len(data) {
						end = len(data)
					}
					chunk := data[off:end]
					frame := make([]byte, 8+len(chunk))
					binary.BigEndian.PutUint64(frame[:8], seqEnd)
					copy(frame[8:], chunk)
					if err := writeOut(termhostproto.MsgData, frame); err != nil {
						return err
					}
				}
				return nil
			}
			for {
				sub.qMu.Lock()
				resync := sub.needsResync
				if resync {
					sub.needsResync = false
					sub.pendingData = sub.pendingData[:0]
				}
				var data []byte
				var dataSeq uint64
				if !resync && len(sub.pendingData) > 0 {
					data = sub.pendingData
					dataSeq = sub.pendingSeq
					sub.pendingData = nil
				}
				hasTitle := sub.hasTitle
				title := sub.pendingTitle
				sub.hasTitle = false
				hasExit := sub.hasExit
				exitCode := sub.exitCode
				closed := sub.closed.Load()
				sub.qMu.Unlock()

				if resync {
					d.mu.Lock()
					var snap []byte
					snapSeq := d.ring.EndSeq()
					if d.state == "running" && !sub.closed.Load() {
						if sub.isFramed {
							sub.framedPrev = nil
							frame, next := renderFramedFrame(d.emu, int(sub.viewCols), int(sub.viewRows), nil, d.modes)
							sub.framedPrev = next
							snap = frame
						} else {
							snap = renderMatchedSnapshotWithWraps(d.emu, d.modes, d.wraps)
							if osc := d.suggest.CurrentOSCBytes(); len(osc) > 0 {
								snap = append(snap, osc...)
							}
						}
					}
					d.mu.Unlock()
					if len(snap) > 0 {
						if err := writeDataChunks(snapSeq, snap); err != nil {
							return
						}
					}
				} else if len(data) > 0 {
					if err := writeDataChunks(dataSeq, data); err != nil {
						return
					}
				}
				if hasTitle {
					if err := writeOut(termhostproto.MsgTitle, []byte(title)); err != nil {
						return
					}
				}
				if hasExit {
					var codeBuf [4]byte
					binary.BigEndian.PutUint32(codeBuf[:], uint32(int32(exitCode)))
					_ = writeOut(termhostproto.MsgExit, codeBuf[:])
					return
				}
				if closed {
					return
				}
				if resync || len(data) > 0 || hasTitle {
					continue
				}
				<-sub.wakeCh
			}
		}()

		for {
			mt, payload, err := termhostproto.ReadFrame(pipe)
			if err != nil {
				break
			}
			switch mt {
			case termhostproto.MsgData:
				if len(payload) > 0 {
					var (
						claimResize bool
						claimDrop   []*daemonSub
						clearOSC    []byte
						clearSubs   []*daemonSub
						clearSeq    uint64
					)
					d.mu.Lock()
					d.lastActiveMs = time.Now().UnixMilli()
					if sub.vtMode && sub.viewCols > 0 && sub.viewRows > 0 && !isFocusReportOnly(payload) {
						if d.activeSubID != sub.id || sub.isFramed || int(sub.viewCols) != d.emu.Width() || int(sub.viewRows) != d.emu.Height() {
							claimResize, _, _, claimDrop = d.activateSubLocked(sub, false, false)
						}
					}
					if osc := d.suggest.OnUserInput(d.emu, d.proc, payload); len(osc) > 0 {
						clearOSC = osc
						clearSeq = d.ring.EndSeq()
						clearSubs = make([]*daemonSub, 0, len(d.subs))
						for _, s := range d.subs {
							if !(s.vtMode && s.isFramed) {
								clearSubs = append(clearSubs, s)
							}
						}
					}
					d.mu.Unlock()
					for _, ds := range claimDrop {
						d.detachSub(ds)
					}
					for _, cs := range clearSubs {
						cs.enqueueData(clearSeq, clearOSC)
					}
					if claimResize {
						if d.syncPTYSize() {
							// Give nested PTYs (sudo -i, ssh, tmux) a brief window to propagate
							// SIGWINCH before writing pasted/typed command bytes so CLI tools
							// like gcloud read the updated TIOCGWINSZ width instead of the stale one.
							time.Sleep(15 * time.Millisecond)
						}
					}
					_, _ = d.proc.Write(payload)
				}
			case termhostproto.MsgResize:
				if len(payload) >= 4 {
					c := binary.BigEndian.Uint16(payload[0:2])
					r := binary.BigEndian.Uint16(payload[2:4])
					c, r = termhostproto.ClampSize(c, r)
					if sub.vtMode {
						d.mu.Lock()
						sub.viewCols = c
						sub.viewRows = r
						var (
							doResize bool
							drop2    []*daemonSub
						)
						if d.state == "running" {
							doResize, _, _, drop2 = d.activateSubLocked(sub, false, true)
						}
						d.mu.Unlock()
						for _, ds := range drop2 {
							d.detachSub(ds)
						}
						if doResize {
							d.syncPTYSize()
						}
					} else {
						d.mu.Lock()
						changed := d.state == "running" && (d.cols != c || d.rows != r)
						if changed {
							d.cols = c
							d.rows = r
							resizeEmulatorWithReflow(d.emu, d.wraps, int(c), int(r))
							d.lastActiveMs = time.Now().UnixMilli()
						}
						d.mu.Unlock()
						if changed {
							d.syncPTYSize()
						}
					}
				}
			case termhostproto.MsgKill:
				d.proc.Kill()
				return
			}
		}
		d.detachSub(sub)
		<-done
	}
}
