//go:build windows || darwin || linux

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

const (
	uiMaxFramePayload = 16 * 1024 * 1024

	uiMsgInit        byte = 0x01
	uiMsgRouteStatus byte = 0x02
	uiMsgSessions    byte = 0x03
	uiMsgTabOpened   byte = 0x04
	uiMsgTabData     byte = 0x05
	uiMsgTabTitle    byte = 0x06
	uiMsgTabExit     byte = 0x07
	uiMsgTabClosed   byte = 0x08
	uiMsgTabError    byte = 0x09
	uiMsgFocus       byte = 0x0A
	uiMsgClose            byte = 0x0B
	uiMsgCredsResult      byte = 0x0C
	uiMsgStagePasteResult byte = 0x0E

	uiMsgOpenTab      byte = 0x11
	uiMsgTabInput     byte = 0x12
	uiMsgTabResize    byte = 0x13
	uiMsgTabKill      byte = 0x14
	uiMsgTabDetach    byte = 0x15
	uiMsgTabRename    byte = 0x16
	uiMsgSyncSessions byte = 0x17
	uiMsgSaveCreds    byte = 0x18
	uiMsgTabReorder   byte = 0x19
	uiMsgStagePaste   byte = 0x1D
)

type uiShellOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path,omitempty"`
}

type uiBridgeOpts struct {
	theme          string
	focusSessionID string
}

type uiFrameConn struct {
	rw  io.ReadWriteCloser
	wMu sync.Mutex
}

func (c *uiFrameConn) readFrame() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(c.rw, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.LittleEndian.Uint32(hdr[1:5])
	if n > uiMaxFramePayload {
		return 0, nil, fmt.Errorf("invalid frame length: %d", n)
	}
	if n == 0 {
		return msgType, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.rw, buf); err != nil {
		return 0, nil, err
	}
	return msgType, buf, nil
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func (c *uiFrameConn) writeFrame(msgType byte, payload []byte) error {
	if uint64(len(payload)) > uiMaxFramePayload {
		return fmt.Errorf("frame too large: %d", len(payload))
	}
	c.wMu.Lock()
	defer c.wMu.Unlock()
	var hdr [5]byte
	hdr[0] = msgType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := writeAll(c.rw, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return writeAll(c.rw, payload)
	}
	return nil
}

func (c *uiFrameConn) writeJSON(msgType byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(msgType, raw)
}

func (c *uiFrameConn) Close() error {
	return c.rw.Close()
}

type localTermTab struct {
	sessionID string
	conn      io.ReadWriteCloser
	wMu       sync.Mutex
	closed    bool
}

func (t *localTermTab) writeHostFrame(msgType byte, payload []byte) error {
	t.wMu.Lock()
	defer t.wMu.Unlock()
	if t.closed || t.conn == nil {
		return io.ErrClosedPipe
	}
	return termhostproto.WriteFrame(t.conn, msgType, payload)
}

func (t *localTermTab) close() {
	t.wMu.Lock()
	if t.closed {
		t.wMu.Unlock()
		return
	}
	t.closed = true
	conn := t.conn
	t.conn = nil
	t.wMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

type localUIBridge struct {
	hostOS string
	mu     sync.Mutex
	tabs   map[uint32]*localTermTab
	tabGen map[uint32]uint64
	closed bool
	killWG sync.WaitGroup
}

func newLocalUIBridge(hostOS string) *localUIBridge {
	return &localUIBridge{
		hostOS: hostOS,
		tabs:   make(map[uint32]*localTermTab),
		tabGen: make(map[uint32]uint64),
	}
}

func (b *localUIBridge) beginTabOpen(localID uint32) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	gen := b.tabGen[localID] + 1
	b.tabGen[localID] = gen
	return gen
}

func (b *localUIBridge) isCurrentTabGen(localID uint32, gen uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && b.tabGen[localID] == gen
}

func (b *localUIBridge) attachTab(localID uint32, gen uint64, tab *localTermTab) bool {
	b.mu.Lock()
	if b.closed || b.tabGen[localID] != gen {
		b.mu.Unlock()
		tab.close()
		return false
	}
	prev := b.tabs[localID]
	b.tabs[localID] = tab
	b.mu.Unlock()
	if prev != nil && prev != tab {
		go prev.close()
	}
	return true
}

func (b *localUIBridge) getTab(localID uint32) *localTermTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tabs[localID]
}

func (b *localUIBridge) removeTab(localID uint32, expected *localTermTab) *localTermTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := b.tabs[localID]
	if expected != nil && cur != expected {
		return nil
	}
	delete(b.tabs, localID)
	return cur
}

func (b *localUIBridge) closeAllTabs() {
	b.mu.Lock()
	b.closed = true
	tabs := make([]*localTermTab, 0, len(b.tabs))
	for _, t := range b.tabs {
		tabs = append(tabs, t)
	}
	b.tabs = make(map[uint32]*localTermTab)
	b.mu.Unlock()
	for _, t := range tabs {
		t.close()
	}
}

func sortSessionMetas(out []termhostproto.SessionMeta) {
	sort.Slice(out, func(i, j int) bool {
		oi, oj := out[i].SortOrder, out[j].SortOrder
		if oi > 0 && oj > 0 && oi != oj {
			return oi < oj
		}
		if oi > 0 && oj <= 0 {
			return true
		}
		if oi <= 0 && oj > 0 {
			return false
		}
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].SessionID < out[j].SessionID
	})
}

func queryLocalSessionsSorted() []termhostproto.SessionMeta {
	raw := listLocalDaemonSessions()
	out := make([]termhostproto.SessionMeta, 0, len(raw))
	for _, m := range raw {
		if m.State == "running" {
			out = append(out, m)
		}
	}
	sortSessionMetas(out)
	return out
}

func sendLocalSessionRequest(sessionID string, req termhostproto.HelloRequest, timeout time.Duration) (termhostproto.HelloResponse, error) {
	conn, err := dialLocalSession(sessionID, timeout)
	if err != nil {
		return termhostproto.HelloResponse{}, err
	}
	defer conn.Close()
	if dc, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		dl := timeout
		if dl <= 0 {
			dl = 2 * time.Second
		}
		_ = dc.SetDeadline(time.Now().Add(dl))
	}
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, req); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
		return termhostproto.HelloResponse{}, err
	}
	if !resp.OK {
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, errors.New("会话操作失败")
	}
	return resp, nil
}

func serveLocalTermUIConn(rw io.ReadWriteCloser, hostOS string, opts uiBridgeOpts) {
	c := &uiFrameConn{rw: rw}
	defer c.Close()

	b := newLocalUIBridge(hostOS)
	defer b.closeAllTabs()
	// Wait for in-flight tab kill RPCs before exiting so closing the last tab still terminates its daemon.
	defer b.killWG.Wait()

	theme := "dark"
	if strings.EqualFold(strings.TrimSpace(opts.theme), "light") {
		theme = "light"
	}
	initPayload := map[string]any{
		"profileId":       "__local__",
		"deviceName":      "本机",
		"hostOs":          hostOS,
		"localMode":       true,
		"theme":           theme,
		"connected":       true,
		"routeLabel":      "本机",
		"rttMs":           0,
		"hasSavedCreds":   false,
		"savedUsername":   "",
		"savedDomain":     "",
		"defaultUsername": "",
	}
	if sid := strings.TrimSpace(opts.focusSessionID); sid != "" {
		initPayload["focusSessionId"] = sid
	}
	_ = c.writeJSON(uiMsgInit, initPayload)

	stopCh := make(chan struct{})
	defer close(stopCh)

	// Keep route status alive for the viewer spinner/health indicator without overriding user theme.
	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if err := c.writeJSON(uiMsgRouteStatus, map[string]any{
					"connected":  true,
					"routeLabel": "本机",
					"rttMs":      0,
				}); err != nil {
					return
				}
			}
		}
	}()

	for {
		msgType, payload, rErr := c.readFrame()
		if rErr != nil {
			return
		}
		switch msgType {
		case uiMsgSyncSessions:
			var req struct {
				Passive bool `json:"passive"`
			}
			_ = json.Unmarshal(payload, &req)
			go b.handleSyncSessions(c, req.Passive)

		case uiMsgOpenTab:
			var req struct {
				LocalID   uint32 `json:"localId"`
				Action    string `json:"action"`
				SessionID string `json:"sessionId"`
				Shell     string `json:"shell"`
				Title     string `json:"title"`
				Cols      uint16 `json:"cols"`
				Rows      uint16 `json:"rows"`
			}
			if json.Unmarshal(payload, &req) == nil && req.LocalID > 0 {
				go b.handleOpenTab(c, req.LocalID, req.Action, req.SessionID, req.Shell, req.Title, req.Cols, req.Rows)
			}

		case uiMsgTabInput:
			if len(payload) > 4 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				if tab := b.getTab(localID); tab != nil {
					_ = tab.writeHostFrame(termhostproto.MsgData, payload[4:])
				}
			}

		case uiMsgTabResize:
			if len(payload) >= 8 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				cols := binary.LittleEndian.Uint16(payload[4:6])
				rows := binary.LittleEndian.Uint16(payload[6:8])
				if cols > 0 && rows > 0 {
					cols, rows = termhostproto.ClampSize(cols, rows)
					if tab := b.getTab(localID); tab != nil {
						var sz [4]byte
						binary.BigEndian.PutUint16(sz[0:2], cols)
						binary.BigEndian.PutUint16(sz[2:4], rows)
						_ = tab.writeHostFrame(termhostproto.MsgResize, sz[:])
					}
				}
			}

		case uiMsgTabDetach:
			if len(payload) >= 4 {
				localID := binary.LittleEndian.Uint32(payload[:4])
				if tab := b.removeTab(localID, nil); tab != nil {
					go tab.close()
				}
			}

		case uiMsgTabKill:
			var req struct {
				LocalID   uint32 `json:"localId"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(payload, &req) == nil {
				tab := b.removeTab(req.LocalID, nil)
				sid := strings.TrimSpace(req.SessionID)
				if tab != nil {
					if sid == "" {
						sid = tab.sessionID
					}
					b.killWG.Add(1)
					go func(t *localTermTab, id string) {
						defer b.killWG.Done()
						err := t.writeHostFrame(termhostproto.MsgKill, nil)
						t.close()
						if err != nil && id != "" {
							_, _ = sendLocalSessionRequest(id, termhostproto.HelloRequest{Action: "kill"}, 2*time.Second)
						}
					}(tab, sid)
				} else if sid != "" {
					b.killWG.Add(1)
					go func(id string) {
						defer b.killWG.Done()
						_, _ = sendLocalSessionRequest(id, termhostproto.HelloRequest{Action: "kill"}, 2*time.Second)
					}(sid)
				}
			}

		case uiMsgTabRename:
			var req struct {
				LocalID   uint32 `json:"localId"`
				SessionID string `json:"sessionId"`
				Title     string `json:"title"`
			}
			if json.Unmarshal(payload, &req) == nil && strings.TrimSpace(req.SessionID) != "" {
				go func(localID uint32, sid, title string) {
					resp, err := sendLocalSessionRequest(sid, termhostproto.HelloRequest{
						Action: "rename",
						Title:  title,
					}, 3*time.Second)
					if err == nil && resp.Info != nil {
						_ = c.writeJSON(uiMsgTabTitle, map[string]any{
							"localId":     localID,
							"sessionId":   sid,
							"title":       resp.Info.Title,
							"customTitle": resp.Info.CustomTitle,
						})
					}
				}(req.LocalID, strings.TrimSpace(req.SessionID), req.Title)
			}

		case uiMsgTabReorder:
			var req struct {
				SessionIDs []string `json:"sessionIds"`
			}
			if json.Unmarshal(payload, &req) == nil && len(req.SessionIDs) > 0 {
				go func(ids []string) {
					for i, rawID := range ids {
						sid := strings.TrimSpace(rawID)
						if sid == "" {
							continue
						}
						_, _ = sendLocalSessionRequest(sid, termhostproto.HelloRequest{
							Action:    "set_order",
							SortOrder: int64(i + 1),
						}, 2*time.Second)
					}
					sessions := queryLocalSessionsSorted()
					_ = c.writeJSON(uiMsgSessions, map[string]any{
						"ok":         true,
						"localMode":  true,
						"hostOs":     b.hostOS,
						"passive":    true,
						"sessions":   sessions,
						"shells":     listLocalShellOptions(),
						"connected":  true,
						"routeLabel": "本机",
						"rttMs":      0,
					})
				}(req.SessionIDs)
			}

		case uiMsgSaveCreds:
			_ = c.writeJSON(uiMsgCredsResult, map[string]any{
				"ok":    false,
				"error": "本机模式无需保存登录凭据",
			})

		case uiMsgStagePaste:
			var req struct {
				ReqID           uint32   `json:"reqId"`
				LocalID         uint32   `json:"localId"`
				Paths           []string `json:"paths"`
				Kind            string   `json:"kind"`
				DeleteAfterSend bool     `json:"deleteAfterSend"`
			}
			if json.Unmarshal(payload, &req) == nil && len(req.Paths) > 0 {
				go b.handleStagePaste(c, req.ReqID, req.LocalID, req.Paths, req.Kind, req.DeleteAfterSend)
			}
		}
	}
}

func (b *localUIBridge) handleStagePaste(c *uiFrameConn, reqID, localID uint32, paths []string, kind string, deleteAfterSend bool) {
	if deleteAfterSend {
		defer func() {
			for _, p := range paths {
				if strings.TrimSpace(p) != "" {
					_ = os.Remove(p)
				}
			}
		}()
	}
	const maxFilesPerDrop = 16
	if len(paths) > maxFilesPerDrop {
		paths = paths[:maxFilesPerDrop]
	}
	pasteDir := termhostproto.ResolvePasteDir(b.hostOS, -1)
	staged := make([]string, 0, len(paths))
	for _, raw := range paths {
		lp := strings.TrimSpace(raw)
		if lp == "" {
			continue
		}
		if deleteAfterSend {
			dst, err := termhostproto.StagePasteFromLocalFile(pasteDir, lp, kind, -1, -1)
			if err != nil {
				_ = c.writeJSON(uiMsgStagePasteResult, map[string]any{
					"reqId":   reqID,
					"localId": localID,
					"ok":      false,
					"error":   err.Error(),
				})
				return
			}
			staged = append(staged, dst)
		} else {
			if _, err := os.Stat(lp); err != nil {
				_ = c.writeJSON(uiMsgStagePasteResult, map[string]any{
					"reqId":   reqID,
					"localId": localID,
					"ok":      false,
					"error":   "文件不存在: " + lp,
				})
				return
			}
			staged = append(staged, lp)
		}
	}
	if len(staged) == 0 {
		_ = c.writeJSON(uiMsgStagePasteResult, map[string]any{
			"reqId":   reqID,
			"localId": localID,
			"ok":      false,
			"error":   "没有可粘贴的有效文件",
		})
		return
	}
	_ = c.writeJSON(uiMsgStagePasteResult, map[string]any{
		"reqId":       reqID,
		"localId":     localID,
		"ok":          true,
		"pasteText":   termhostproto.FormatStagedPathsForShell(staged, b.hostOS),
		"stagedPaths": staged,
		"count":       len(staged),
	})
}

func (b *localUIBridge) handleSyncSessions(c *uiFrameConn, passive bool) {
	sessions := queryLocalSessionsSorted()
	shells := listLocalShellOptions()
	_ = c.writeJSON(uiMsgSessions, map[string]any{
		"ok":         true,
		"localMode":  true,
		"hostOs":     b.hostOS,
		"passive":    passive,
		"sessions":   sessions,
		"shells":     shells,
		"connected":  true,
		"routeLabel": "本机",
		"rttMs":      0,
	})
}

func (b *localUIBridge) handleOpenTab(c *uiFrameConn, localID uint32, action, sessionID, shell, title string, cols, rows uint16) {
	gen := b.beginTabOpen(localID)
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "" {
		act = "create"
	}
	cols, rows = termhostproto.ClampSize(cols, rows)

	sid := strings.TrimSpace(sessionID)
	if act == "create" {
		sid = newSessionID()
		cwd, _ := os.UserHomeDir()
		if err := spawnDetachedDaemonSelf(sid, shell, title, cols, rows, cwd); err != nil {
			if b.isCurrentTabGen(localID, gen) {
				_ = c.writeJSON(uiMsgTabError, map[string]any{
					"localId": localID,
					"action":  act,
					"error":   fmt.Sprintf("启动本机终端会话失败: %v", err),
				})
			}
			return
		}
	} else if sid == "" {
		if b.isCurrentTabGen(localID, gen) {
			_ = c.writeJSON(uiMsgTabError, map[string]any{
				"localId": localID,
				"action":  act,
				"error":   "缺少目标终端会话 ID",
			})
		}
		return
	}

	conn, err := dialLocalSession(sid, 8*time.Second)
	if err != nil {
		if b.isCurrentTabGen(localID, gen) {
			_ = c.writeJSON(uiMsgTabError, map[string]any{
				"localId": localID,
				"action":  act,
				"error":   fmt.Sprintf("连接本机终端会话失败: %v", err),
			})
		}
		return
	}

	if dc, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		_ = dc.SetDeadline(time.Now().Add(2 * time.Second))
	}
	if err := termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{
		Action:     "attach",
		RenderMode: "vt",
		Cols:       cols,
		Rows:       rows,
		LastSeq:    0,
	}); err != nil {
		_ = conn.Close()
		if b.isCurrentTabGen(localID, gen) {
			_ = c.writeJSON(uiMsgTabError, map[string]any{
				"localId": localID,
				"action":  act,
				"error":   err.Error(),
			})
		}
		return
	}

	var resp termhostproto.HelloResponse
	if err := termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp); err != nil {
		_ = conn.Close()
		if b.isCurrentTabGen(localID, gen) {
			_ = c.writeJSON(uiMsgTabError, map[string]any{
				"localId": localID,
				"action":  act,
				"error":   err.Error(),
			})
		}
		return
	}
	if dc, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		_ = dc.SetDeadline(time.Time{})
	}
	if !resp.OK {
		_ = conn.Close()
		msg := resp.Error
		if msg == "" {
			msg = "无法打开本机终端会话"
		}
		if b.isCurrentTabGen(localID, gen) {
			_ = c.writeJSON(uiMsgTabError, map[string]any{
				"localId": localID,
				"action":  act,
				"error":   msg,
			})
		}
		return
	}

	tab := &localTermTab{sessionID: sid, conn: conn}
	if !b.attachTab(localID, gen, tab) {
		return
	}

	if err := c.writeJSON(uiMsgTabOpened, map[string]any{
		"localId":         localID,
		"localMode":       true,
		"hostOs":          b.hostOS,
		"session":         resp.Info,
		"availableShells": listLocalShellOptions(),
		"replayBaseSeq":   resp.ReplayBaseSeq,
		"currentSeq":      resp.CurrentSeq,
		"connected":       true,
		"routeLabel":      "本机",
		"rttMs":           0,
	}); err != nil {
		b.removeTab(localID, tab)
		tab.close()
		return
	}

	defer func() {
		b.removeTab(localID, tab)
		tab.close()
	}()

	for {
		mt, payload, rErr := termhostproto.ReadFrame(conn)
		if rErr != nil {
			if b.getTab(localID) == tab {
				_ = c.writeJSON(uiMsgTabClosed, map[string]any{
					"localId": localID,
					"error":   rErr.Error(),
				})
			}
			return
		}
		if b.getTab(localID) != tab {
			return
		}
		switch mt {
		case termhostproto.MsgData:
			if len(payload) <= 8 {
				continue
			}
			seqEnd := binary.BigEndian.Uint64(payload[:8])
			data := payload[8:]
			pkt := make([]byte, 12+len(data))
			binary.LittleEndian.PutUint32(pkt[0:4], localID)
			binary.LittleEndian.PutUint64(pkt[4:12], seqEnd)
			copy(pkt[12:], data)
			if err := c.writeFrame(uiMsgTabData, pkt); err != nil {
				return
			}
		case termhostproto.MsgTitle:
			if err := c.writeJSON(uiMsgTabTitle, map[string]any{
				"localId": localID,
				"title":   string(payload),
			}); err != nil {
				return
			}
		case termhostproto.MsgExit:
			code := 0
			if len(payload) >= 4 {
				code = int(int32(binary.BigEndian.Uint32(payload[:4])))
			}
			_ = c.writeJSON(uiMsgTabExit, map[string]any{
				"localId":  localID,
				"exitCode": code,
			})
			return
		}
	}
}
