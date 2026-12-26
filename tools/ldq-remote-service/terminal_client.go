package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	termRPCTimeout  = 15 * time.Second
	termOpenTimeout = 20 * time.Second
)

type RemoteTerminalEvent struct {
	Kind     string // "data" | "title" | "exit" | "closed"
	Data     []byte
	Seq      uint64
	Title    string
	ExitCode int
	Err      error
}

type RemoteTerminalClient struct {
	stream   *quic.Stream
	writeMu  sync.Mutex
	events   chan RemoteTerminalEvent
	closed   atomic.Bool
	closeCh  chan struct{}
	lastSeq  atomic.Uint64
	Info     TerminalSessionInfo
	Shells   []TerminalShellOption
	InitResp TerminalOpenResponse
}

func openRawTerminalStream(ctx context.Context, conn *quic.Conn) (*quic.Stream, error) {
	if conn == nil {
		return nil, errors.New("隧道未连接")
	}
	st, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, fmt.Errorf("打开终端流失败: %w", err)
	}
	if err := writeAll(st, []byte{streamTypeTerminal}); err != nil {
		closeQUICStreamBothHalves(st)
		return nil, fmt.Errorf("写入终端流头失败: %w", err)
	}
	return st, nil
}

func doTerminalRPC(ctx context.Context, conn *quic.Conn, req TerminalOpenRequest) (TerminalOpenResponse, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, termRPCTimeout)
	defer cancel()

	st, err := openRawTerminalStream(rpcCtx, conn)
	if err != nil {
		return TerminalOpenResponse{}, err
	}
	defer closeQUICStreamBothHalves(st)

	if dl, ok := rpcCtx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	if err := writeTermJSONFrame(st, termMsgHello, req); err != nil {
		return TerminalOpenResponse{}, fmt.Errorf("发送终端请求失败: %w", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(st, termMsgHelloResp, &resp); err != nil {
		return TerminalOpenResponse{}, fmt.Errorf("读取终端响应失败: %w", err)
	}
	return resp, nil
}

func ListRemoteTerminals(ctx context.Context, conn *quic.Conn) (TerminalOpenResponse, error) {
	return doTerminalRPC(ctx, conn, TerminalOpenRequest{Action: "list"})
}

func KillRemoteTerminal(ctx context.Context, conn *quic.Conn, sessionID string) (TerminalOpenResponse, error) {
	return doTerminalRPC(ctx, conn, TerminalOpenRequest{
		Action:    "kill",
		SessionID: sessionID,
	})
}

func RenameRemoteTerminal(ctx context.Context, conn *quic.Conn, sessionID, title string) (TerminalOpenResponse, error) {
	return doTerminalRPC(ctx, conn, TerminalOpenRequest{
		Action:    "rename",
		SessionID: sessionID,
		Title:     title,
	})
}

func ReorderRemoteTerminals(ctx context.Context, conn *quic.Conn, sessionIDs []string) (TerminalOpenResponse, error) {
	return doTerminalRPC(ctx, conn, TerminalOpenRequest{
		Action:     "reorder",
		SessionIDs: sessionIDs,
	})
}

func OpenRemoteTerminal(ctx context.Context, conn *quic.Conn, req TerminalOpenRequest) (*RemoteTerminalClient, TerminalOpenResponse, error) {
	openCtx, cancel := context.WithTimeout(ctx, termOpenTimeout)
	defer cancel()

	st, err := openRawTerminalStream(openCtx, conn)
	if err != nil {
		return nil, TerminalOpenResponse{}, err
	}
	if dl, ok := openCtx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	if err := writeTermJSONFrame(st, termMsgHello, req); err != nil {
		closeQUICStreamBothHalves(st)
		return nil, TerminalOpenResponse{}, fmt.Errorf("发送终端握手失败: %w", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(st, termMsgHelloResp, &resp); err != nil {
		closeQUICStreamBothHalves(st)
		return nil, TerminalOpenResponse{}, fmt.Errorf("读取终端握手响应失败: %w", err)
	}
	if !resp.OK {
		closeQUICStreamBothHalves(st)
		msg := resp.Error
		if msg == "" {
			msg = "打开终端失败"
		}
		return nil, resp, errors.New(msg)
	}
	// Clear handshake deadline for interactive streaming.
	_ = st.SetDeadline(time.Time{})

	cli := &RemoteTerminalClient{
		stream:   st,
		events:   make(chan RemoteTerminalEvent, 256),
		closeCh:  make(chan struct{}),
		Shells:   resp.AvailableShells,
		InitResp: resp,
	}
	if resp.Session != nil {
		cli.Info = *resp.Session
		cli.lastSeq.Store(resp.ReplayBaseSeq)
	}
	go cli.readLoop()
	return cli, resp, nil
}

func (c *RemoteTerminalClient) SessionInfo() TerminalSessionInfo {
	if c == nil {
		return TerminalSessionInfo{}
	}
	return c.Info
}

func (c *RemoteTerminalClient) Events() <-chan RemoteTerminalEvent {
	return c.events
}

func (c *RemoteTerminalClient) LastSeq() uint64 {
	return c.lastSeq.Load()
}

func (c *RemoteTerminalClient) WriteInput(data []byte) error {
	if c == nil || len(data) == 0 || c.closed.Load() {
		return nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	return writeTermFrame(c.stream, termMsgData, data)
}

func (c *RemoteTerminalClient) Resize(cols, rows uint16) error {
	if c == nil || c.closed.Load() {
		return nil
	}
	cols, rows = clampTerminalSize(cols, rows)
	var payload [4]byte
	binary.BigEndian.PutUint16(payload[0:2], cols)
	binary.BigEndian.PutUint16(payload[2:4], rows)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	return writeTermFrame(c.stream, termMsgResize, payload[:])
}

func (c *RemoteTerminalClient) Kill() error {
	if c == nil {
		return nil
	}
	c.writeMu.Lock()
	if !c.closed.Load() {
		_ = writeTermFrame(c.stream, termMsgKill, nil)
	}
	c.writeMu.Unlock()
	return c.Detach()
}

func (c *RemoteTerminalClient) Detach() error {
	if c == nil {
		return nil
	}
	if c.closed.CompareAndSwap(false, true) {
		close(c.closeCh)
		closeQUICStreamBothHalves(c.stream)
	}
	return nil
}

func (c *RemoteTerminalClient) readLoop() {
	defer func() {
		c.closed.Store(true)
		close(c.events)
	}()
	for {
		msgType, payload, err := readTermFrame(c.stream)
		if err != nil {
			if !c.closed.Load() {
				c.pushEvent(RemoteTerminalEvent{Kind: "closed", Err: err})
			}
			return
		}
		switch msgType {
		case termMsgData:
			if len(payload) < 8 {
				continue
			}
			seq := binary.BigEndian.Uint64(payload[:8])
			data := payload[8:]
			if seq > c.lastSeq.Load() {
				c.lastSeq.Store(seq)
			}
			c.pushEvent(RemoteTerminalEvent{Kind: "data", Data: data, Seq: seq})
		case termMsgTitle:
			c.pushEvent(RemoteTerminalEvent{Kind: "title", Title: string(payload)})
		case termMsgExit:
			code := 0
			if len(payload) >= 4 {
				code = int(int32(binary.BigEndian.Uint32(payload[:4])))
			}
			c.pushEvent(RemoteTerminalEvent{Kind: "exit", ExitCode: code})
			return
		}
	}
}

func (c *RemoteTerminalClient) pushEvent(ev RemoteTerminalEvent) {
	select {
	case c.events <- ev:
	case <-c.closeCh:
	}
}
