//go:build android && cgo

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type jniTerminalOpenResult struct {
	Ok         bool                         `json:"ok"`
	Error      string                       `json:"error,omitempty"`
	TermHandle int64                        `json:"termHandle,omitempty"`
	Resp       *tunnel.TerminalOpenResponse `json:"resp,omitempty"`
}

type jniTerminalEventResult struct {
	Ok         bool   `json:"ok"`
	HasEvent   bool   `json:"hasEvent"`
	Kind       string `json:"kind,omitempty"` // "data" | "title" | "exit" | "closed"
	DataBase64 string `json:"dataBase64,omitempty"`
	Seq        uint64 `json:"seq,omitempty"`
	Title      string `json:"title,omitempty"`
	ExitCode   int    `json:"exitCode,omitempty"`
	Error      string `json:"error,omitempty"`
}

type jniTermClientEntry struct {
	cli     *tunnel.RemoteTerminalClient
	pollMu  sync.Mutex
	pending *tunnel.RemoteTerminalEvent
}

var (
	jniTermMu      sync.Mutex
	jniTermSeq     atomic.Int64
	jniTermClients = make(map[int64]*jniTermClientEntry)
)

func storeJNITerminalClient(cli *tunnel.RemoteTerminalClient) int64 {
	id := jniTermSeq.Add(1)
	jniTermMu.Lock()
	jniTermClients[id] = &jniTermClientEntry{cli: cli}
	jniTermMu.Unlock()
	return id
}

func loadJNITerminalEntry(id int64) (*jniTermClientEntry, bool) {
	if id <= 0 {
		return nil, false
	}
	jniTermMu.Lock()
	e, ok := jniTermClients[id]
	jniTermMu.Unlock()
	return e, ok
}

func deleteJNITerminalEntry(id int64) *jniTermClientEntry {
	if id <= 0 {
		return nil
	}
	jniTermMu.Lock()
	e := jniTermClients[id]
	delete(jniTermClients, id)
	jniTermMu.Unlock()
	return e
}

func jniTerminalList(tunnelHandle int64) tunnel.TerminalOpenResponse {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道尚未就绪"}
	}
	resp, err := tunnel.ListRemoteTerminals(context.Background(), conn)
	if err != nil {
		if resp.Error == "" {
			resp.Error = err.Error()
		}
		resp.OK = false
	}
	return resp
}

func jniTerminalKill(tunnelHandle int64, sessionID string) tunnel.TerminalOpenResponse {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道尚未就绪"}
	}
	resp, err := tunnel.KillRemoteTerminal(context.Background(), conn, sessionID)
	if err != nil {
		if resp.Error == "" {
			resp.Error = err.Error()
		}
		resp.OK = false
	}
	return resp
}

func jniTerminalRename(tunnelHandle int64, sessionID, title string) tunnel.TerminalOpenResponse {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道尚未就绪"}
	}
	resp, err := tunnel.RenameRemoteTerminal(context.Background(), conn, sessionID, title)
	if err != nil {
		if resp.Error == "" {
			resp.Error = err.Error()
		}
		resp.OK = false
	}
	return resp
}

func jniTerminalReorder(tunnelHandle int64, sessionIDsJSON string) tunnel.TerminalOpenResponse {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "隧道尚未就绪"}
	}
	var ids []string
	if err := json.Unmarshal([]byte(sessionIDsJSON), &ids); err != nil {
		return tunnel.TerminalOpenResponse{OK: false, Error: "排序参数无效: " + err.Error()}
	}
	resp, err := tunnel.ReorderRemoteTerminals(context.Background(), conn, ids)
	if err != nil {
		if resp.Error == "" {
			resp.Error = err.Error()
		}
		resp.OK = false
	}
	return resp
}

type jniTerminalStagePasteResult struct {
	Ok            bool   `json:"ok"`
	StagedPath    string `json:"stagedPath,omitempty"`
	PasteText     string `json:"pasteText,omitempty"`
	AlreadyExists bool   `json:"alreadyExists,omitempty"`
	Error         string `json:"error,omitempty"`
	ErrorCode     string `json:"errorCode,omitempty"`
}

func jniTerminalStagePaste(tunnelHandle int64, sessionID, localPath, kind string) jniTerminalStagePasteResult {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return jniTerminalStagePasteResult{Ok: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return jniTerminalStagePasteResult{Ok: false, Error: "隧道尚未就绪"}
	}
	resp, err := tunnel.StageRemoteTerminalPaste(context.Background(), conn, sessionID, localPath, kind)
	if err != nil {
		msg := resp.Error
		if msg == "" {
			msg = err.Error()
		}
		return jniTerminalStagePasteResult{
			Ok:        false,
			Error:     msg,
			ErrorCode: resp.ErrorCode,
		}
	}
	return jniTerminalStagePasteResult{
		Ok:            true,
		StagedPath:    resp.StagedPath,
		PasteText:     tunnel.FormatStagedPathsForShell([]string{resp.StagedPath}, resp.HostOS),
		AlreadyExists: resp.AlreadyExists,
	}
}

func jniTerminalOpen(tunnelHandle int64, reqJSON string) jniTerminalOpenResult {
	sess := lookupSessionByHandle(tunnelHandle)
	if sess == nil {
		return jniTerminalOpenResult{Ok: false, Error: "隧道未连接"}
	}
	conn := sess.QUICConn()
	if conn == nil {
		return jniTerminalOpenResult{Ok: false, Error: "隧道尚未就绪"}
	}
	var req tunnel.TerminalOpenRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return jniTerminalOpenResult{Ok: false, Error: "终端请求参数无效: " + err.Error()}
	}
	cli, resp, err := tunnel.OpenRemoteTerminal(context.Background(), conn, req)
	if err != nil {
		msg := resp.Error
		if msg == "" {
			msg = err.Error()
		}
		return jniTerminalOpenResult{Ok: false, Error: msg, Resp: &resp}
	}
	th := storeJNITerminalClient(cli)
	return jniTerminalOpenResult{
		Ok:         true,
		TermHandle: th,
		Resp:       &resp,
	}
}

func jniTerminalWriteBase64(termHandle int64, dataB64 string) bool {
	e, ok := loadJNITerminalEntry(termHandle)
	if !ok || e == nil || e.cli == nil {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil || len(raw) == 0 {
		return err == nil
	}
	return e.cli.WriteInput(raw) == nil
}

func jniTerminalResize(termHandle int64, cols, rows int) bool {
	e, ok := loadJNITerminalEntry(termHandle)
	if !ok || e == nil || e.cli == nil {
		return false
	}
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	return e.cli.Resize(uint16(cols), uint16(rows)) == nil
}

func formatSingleTerminalEvent(ev tunnel.RemoteTerminalEvent) jniTerminalEventResult {
	res := jniTerminalEventResult{
		Ok:       true,
		HasEvent: true,
		Kind:     ev.Kind,
		Seq:      ev.Seq,
		Title:    ev.Title,
		ExitCode: ev.ExitCode,
	}
	if len(ev.Data) > 0 {
		res.DataBase64 = base64.StdEncoding.EncodeToString(ev.Data)
	}
	if ev.Err != nil {
		res.Error = ev.Err.Error()
	}
	return res
}

func jniTerminalPollEvent(termHandle int64, timeoutMs int) jniTerminalEventResult {
	e, ok := loadJNITerminalEntry(termHandle)
	if !ok || e == nil || e.cli == nil {
		return jniTerminalEventResult{Ok: false, HasEvent: true, Kind: "closed", Error: "terminal closed"}
	}
	e.pollMu.Lock()
	defer e.pollMu.Unlock()

	if e.pending != nil {
		ev := *e.pending
		e.pending = nil
		return formatSingleTerminalEvent(ev)
	}

	if timeoutMs <= 0 {
		timeoutMs = 250
	}
	if timeoutMs > 5000 {
		timeoutMs = 5000
	}
	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()

	select {
	case ev, open := <-e.cli.Events():
		if !open {
			return jniTerminalEventResult{Ok: true, HasEvent: true, Kind: "closed"}
		}
		if ev.Kind != "data" {
			return formatSingleTerminalEvent(ev)
		}
		var buf bytes.Buffer
		buf.Write(ev.Data)
		seq := ev.Seq
		for buf.Len() < 48*1024 {
			select {
			case next, ok2 := <-e.cli.Events():
				if !ok2 {
					closedEv := tunnel.RemoteTerminalEvent{Kind: "closed"}
					e.pending = &closedEv
					return jniTerminalEventResult{
						Ok:         true,
						HasEvent:   true,
						Kind:       "data",
						DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
						Seq:        seq,
					}
				}
				if next.Kind == "data" {
					buf.Write(next.Data)
					seq = next.Seq
					continue
				}
				evCopy := next
				e.pending = &evCopy
				return jniTerminalEventResult{
					Ok:         true,
					HasEvent:   true,
					Kind:       "data",
					DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
					Seq:        seq,
				}
			default:
				return jniTerminalEventResult{
					Ok:         true,
					HasEvent:   true,
					Kind:       "data",
					DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
					Seq:        seq,
				}
			}
		}
		return jniTerminalEventResult{
			Ok:         true,
			HasEvent:   true,
			Kind:       "data",
			DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
			Seq:        seq,
		}
	case <-timer.C:
		return jniTerminalEventResult{Ok: true, HasEvent: false}
	}
}

func jniTerminalClose(termHandle int64, kill bool) {
	e := deleteJNITerminalEntry(termHandle)
	if e == nil || e.cli == nil {
		return
	}
	if kill {
		_ = e.cli.Kill()
	} else {
		_ = e.cli.Detach()
	}
}
