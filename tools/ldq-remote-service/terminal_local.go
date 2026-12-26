package tunnel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

// LocalTerminalClient streams directly to a local ldq-term-host daemon over Unix socket /
// named pipe without going through the QUIC network tunnel, while remaining fully shared
// and synced with remote desktop/mobile controllers via HostService.
type LocalTerminalClient struct {
	backend terminalProcessBackend
	writeMu sync.Mutex
	events  chan RemoteTerminalEvent
	closed  atomic.Bool
	closeCh chan struct{}
	Info    TerminalSessionInfo
	Shells  []TerminalShellOption
}

func (c *LocalTerminalClient) SessionInfo() TerminalSessionInfo {
	if c == nil {
		return TerminalSessionInfo{}
	}
	return c.Info
}

func (c *LocalTerminalClient) Events() <-chan RemoteTerminalEvent {
	return c.events
}

func (c *LocalTerminalClient) WriteInput(data []byte) error {
	if c == nil || len(data) == 0 || c.closed.Load() {
		return nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return os.ErrClosed
	}
	_, err := c.backend.Write(data)
	return err
}

func (c *LocalTerminalClient) Resize(cols, rows uint16) error {
	if c == nil || c.closed.Load() {
		return nil
	}
	cols, rows = clampTerminalSize(cols, rows)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return os.ErrClosed
	}
	return c.backend.Resize(cols, rows)
}

func (c *LocalTerminalClient) Kill() error {
	if c == nil {
		return nil
	}
	var err error
	if c.closed.CompareAndSwap(false, true) {
		close(c.closeCh)
		err = c.backend.Kill()
	}
	return err
}

func (c *LocalTerminalClient) Detach() error {
	if c == nil {
		return nil
	}
	if c.closed.CompareAndSwap(false, true) {
		close(c.closeCh)
		if db, ok := c.backend.(detachableTerminalBackend); ok {
			return db.Detach()
		}
		return c.backend.Close()
	}
	return nil
}

func (c *LocalTerminalClient) readLoop() {
	defer func() {
		c.closed.Store(true)
		close(c.events)
	}()
	buf := make([]byte, 16*1024)
	for {
		n, err := c.backend.Read(buf)
		if n > 0 {
			cp := make([]byte, n)
			copy(cp, buf[:n])
			c.pushEvent(RemoteTerminalEvent{Kind: "data", Data: cp})
		}
		if err != nil {
			if eb, ok := c.backend.(exitReportedTerminalBackend); ok && eb.SawExit() {
				c.pushEvent(RemoteTerminalEvent{Kind: "exit", ExitCode: c.backend.Wait()})
				return
			}
			if !c.closed.Load() {
				c.pushEvent(RemoteTerminalEvent{Kind: "closed", Err: err})
			}
			return
		}
	}
}

func (c *LocalTerminalClient) pushEvent(ev RemoteTerminalEvent) {
	select {
	case c.events <- ev:
	case <-c.closeCh:
	}
}

func sortTerminalSessionInfos(sessions []TerminalSessionInfo) {
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].SortOrder != sessions[j].SortOrder {
			if sessions[i].SortOrder == 0 {
				return false
			}
			if sessions[j].SortOrder == 0 {
				return true
			}
			return sessions[i].SortOrder < sessions[j].SortOrder
		}
		if sessions[i].CreatedAtMs != sessions[j].CreatedAtMs {
			return sessions[i].CreatedAtMs < sessions[j].CreatedAtMs
		}
		return sessions[i].SessionID < sessions[j].SessionID
	})
}

// ListLocalTerminals enumerates all running local ldq-term-host persistent terminal daemons
// accessible to the current user, along with locally installed shells.
func ListLocalTerminals(_ context.Context) (TerminalOpenResponse, error) {
	shells := discoverPlatformShells()
	ids := discoverExternalTermHostIDs()
	sessions := make([]TerminalSessionInfo, 0, len(ids))
	for _, id := range ids {
		resp, err := callTermHostRPC(id, termhostproto.HelloRequest{Action: "info"}, 2*time.Second)
		if err != nil || !resp.OK || resp.Info == nil {
			continue
		}
		info := sessionMetaToInfo(*resp.Info)
		if !strings.EqualFold(info.State, "running") {
			continue
		}
		sessions = append(sessions, info)
	}
	sortTerminalSessionInfos(sessions)
	return TerminalOpenResponse{
		OK:              true,
		HostOS:          runtime.GOOS,
		Sessions:        sessions,
		AvailableShells: shells,
	}, nil
}

// OpenLocalTerminal creates or attaches directly to a local ldq-term-host persistent terminal.
func OpenLocalTerminal(_ context.Context, req TerminalOpenRequest) (*LocalTerminalClient, TerminalOpenResponse, error) {
	shells := discoverPlatformShells()
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "create"
	}

	var (
		backend terminalProcessBackend
		meta    termhostproto.SessionMeta
		err     error
	)

	switch action {
	case "attach":
		sid := strings.TrimSpace(req.SessionID)
		if sid == "" {
			return nil, TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: "缺少本机终端会话 ID"}, errors.New("缺少本机终端会话 ID")
		}
		backend, meta, err = attachExternalTermHostSized(sid, req.Cols, req.Rows)
		if err != nil {
			return nil, TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: err.Error()}, err
		}

	case "create":
		cols, rows := clampTerminalSize(req.Cols, req.Rows)
		elevated := runtime.GOOS == "windows" || os.Geteuid() == 0
		if req.Elevated != nil {
			elevated = *req.Elevated
		}
		cwd := ""
		if wd, wdErr := os.Getwd(); wdErr == nil && strings.TrimSpace(wd) != "" {
			if runtime.GOOS == "windows" || elevated == (os.Geteuid() == 0) {
				cwd = wd
			}
		}
		ownerName := strings.TrimSpace(req.ClientName)
		if ownerName == "" {
			ownerName = "本机终端"
		}
		spec := terminalSpawnSpec{
			SessionID: newTerminalSessionID(),
			Title:     strings.TrimSpace(req.Title),
			Shell:     strings.TrimSpace(req.Shell),
			Cwd:       cwd,
			Cols:      cols,
			Rows:      rows,
			Elevated:  elevated,
			Username:  strings.TrimSpace(req.Username),
			Password:  req.Password,
			Domain:    strings.TrimSpace(req.Domain),
		}
		var used bool
		backend, meta, used, err = trySpawnTermHostBackend(spec, "", ownerName)
		if err != nil {
			return nil, TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: err.Error()}, err
		}
		if !used || backend == nil {
			msg := "未找到 ldq-term-host 常驻终端组件，无法启动本机持久化终端"
			return nil, TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: msg}, errors.New(msg)
		}

	default:
		msg := fmt.Sprintf("不支持的本机终端操作: %s", action)
		return nil, TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: msg}, errors.New(msg)
	}

	info := sessionMetaToInfo(meta)
	cli := &LocalTerminalClient{
		backend: backend,
		events:  make(chan RemoteTerminalEvent, 256),
		closeCh: make(chan struct{}),
		Info:    info,
		Shells:  shells,
	}
	if tc, ok := backend.(titleCallbackBackend); ok {
		tc.SetTitleCallback(func(title string) {
			cli.pushEvent(RemoteTerminalEvent{Kind: "title", Title: title})
		})
	}
	go cli.readLoop()

	resp := TerminalOpenResponse{
		OK:              true,
		HostOS:          runtime.GOOS,
		Session:         &info,
		AvailableShells: shells,
	}
	return cli, resp, nil
}

// KillLocalTerminal terminates a local ldq-term-host persistent terminal session.
func KillLocalTerminal(_ context.Context, sessionID string) (TerminalOpenResponse, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: "缺少本机终端会话 ID"}, errors.New("缺少本机终端会话 ID")
	}
	resp, err := callTermHostRPC(sid, termhostproto.HelloRequest{Action: "kill"}, 3*time.Second)
	if err != nil {
		return TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: err.Error()}, err
	}
	return TerminalOpenResponse{
		OK:     resp.OK,
		HostOS: runtime.GOOS,
		Error:  resp.Error,
	}, nil
}

// RenameLocalTerminal updates the custom title of a local ldq-term-host session so all
// local and remote controllers see the new tab title immediately.
func RenameLocalTerminal(_ context.Context, sessionID, title string) (TerminalOpenResponse, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: "缺少本机终端会话 ID"}, errors.New("缺少本机终端会话 ID")
	}
	resp, err := callTermHostRPC(sid, termhostproto.HelloRequest{
		Action: "rename",
		Title:  title,
	}, 3*time.Second)
	if err != nil {
		return TerminalOpenResponse{OK: false, HostOS: runtime.GOOS, Error: err.Error()}, err
	}
	out := TerminalOpenResponse{
		OK:     resp.OK,
		HostOS: runtime.GOOS,
		Error:  resp.Error,
	}
	if resp.Info != nil {
		info := sessionMetaToInfo(*resp.Info)
		out.Session = &info
	}
	return out, nil
}

// DetectCurrentLocalTerminalSessionID reports the local ldq-term-host session ID if the
// current process is already running inside a managed LDQ terminal (preventing nested
// self-attach feedback loops).
func DetectCurrentLocalTerminalSessionID(sessions []TerminalSessionInfo) string {
	if sid := strings.TrimSpace(os.Getenv("LDQ_TERM_SESSION")); sid != "" {
		return sid
	}
	return detectAncestorLocalTermSessionID(sessions)
}
