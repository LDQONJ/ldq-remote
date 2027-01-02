package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"github.com/quic-go/quic-go"
)

const (
	termRPCTimeout        = 15 * time.Second
	termOpenTimeout       = 20 * time.Second
	termStagePasteTimeout = 60 * time.Second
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

func FormatStagedPathsForShell(paths []string, hostOS string) string {
	return termhostproto.FormatStagedPathsForShell(paths, hostOS)
}

// StageRemoteTerminalPaste streams a local image/file over an independent QUIC terminal stream
// to the remote host's per-user paste temp directory and returns the remote path.
// If the remote host already holds an identical (size, sha256) file, upload is skipped.
func StageRemoteTerminalPaste(ctx context.Context, conn *quic.Conn, sessionID, localPath, kind string) (TerminalOpenResponse, error) {
	size, shaHex, err := termhostproto.ComputeFileSHA256AndSize(localPath)
	if err != nil {
		return TerminalOpenResponse{}, err
	}
	if size <= 0 {
		return TerminalOpenResponse{}, errors.New("粘贴文件为空")
	}
	if size > termhostproto.StagePasteMaxBytes {
		return TerminalOpenResponse{}, fmt.Errorf("粘贴文件超过大小上限（最大 %d MB）", termhostproto.StagePasteMaxBytes/(1024*1024))
	}
	ext := termhostproto.SanitizePasteExt(filepath.Ext(localPath), kind)

	stageCtx, cancel := context.WithTimeout(ctx, termStagePasteTimeout)
	defer cancel()
	st, err := openRawTerminalStream(stageCtx, conn)
	if err != nil {
		return TerminalOpenResponse{}, err
	}
	defer closeQUICStreamBothHalves(st)
	if dl, ok := stageCtx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	return stagePasteOverReadWriter(st, sessionID, localPath, ext, kind, shaHex, size)
}

func stagePasteOverReadWriter(rw io.ReadWriter, sessionID, localPath, ext, kind, shaHex string, size int64) (TerminalOpenResponse, error) {
	if err := writeTermJSONFrame(rw, termMsgHello, TerminalOpenRequest{
		Action:      "stage_paste",
		SessionID:   sessionID,
		PasteExt:    ext,
		PasteKind:   kind,
		PasteSize:   size,
		PasteSHA256: shaHex,
	}); err != nil {
		return TerminalOpenResponse{}, fmt.Errorf("发送粘贴文件请求失败: %w", err)
	}
	var resp TerminalOpenResponse
	if err := readTermJSONFrame(rw, termMsgHelloResp, &resp); err != nil {
		return TerminalOpenResponse{}, fmt.Errorf("读取粘贴响应失败: %w", err)
	}
	if !resp.OK {
		msg := resp.Error
		if resp.ErrorCode == "invalid_action" {
			msg = "被控端版本过旧，暂不支持远程终端粘贴图片/文件"
		} else if msg == "" {
			msg = "远程终端粘贴文件失败"
		}
		return resp, errors.New(msg)
	}
	if !resp.PasteNeedData && resp.StagedPath != "" {
		return resp, nil
	}

	f, err := os.Open(localPath)
	if err != nil {
		return TerminalOpenResponse{}, err
	}
	defer f.Close()

	buf := make([]byte, termhostproto.StagePasteChunkBytes)
	var remaining int64 = size
	for remaining > 0 {
		chunkMax := len(buf)
		if int64(chunkMax) > remaining {
			chunkMax = int(remaining)
		}
		n, rErr := f.Read(buf[:chunkMax])
		if n > 0 {
			if err := writeTermFrame(rw, termMsgData, buf[:n]); err != nil {
				return TerminalOpenResponse{}, fmt.Errorf("上传粘贴数据失败: %w", err)
			}
			remaining -= int64(n)
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) && remaining == 0 {
				break
			}
			return TerminalOpenResponse{}, fmt.Errorf("读取本地粘贴文件失败: %w", rErr)
		}
	}

	var finalResp TerminalOpenResponse
	if err := readTermJSONFrame(rw, termMsgHelloResp, &finalResp); err != nil {
		return TerminalOpenResponse{}, fmt.Errorf("读取粘贴完成响应失败: %w", err)
	}
	if !finalResp.OK {
		msg := finalResp.Error
		if msg == "" {
			msg = "远程终端保存粘贴文件失败"
		}
		return finalResp, errors.New(msg)
	}
	return finalResp, nil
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
