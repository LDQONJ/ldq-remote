package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	DesktopCLIMaxFramePayload = 16 * 1024 * 1024

	// Shared CLI bridge binary stream frame types (used after an OK term_open or forward_run handshake).
	DesktopCLIFrameData          byte = 0x05
	DesktopCLIFrameTitle         byte = 0x06
	DesktopCLIFrameExit          byte = 0x07 // 4-byte little-endian int32 exit code
	DesktopCLIFrameClosed        byte = 0x08 // optional UTF-8 error text
	DesktopCLIFrameForwardStatus byte = 0x09 // JSON DesktopCLIForwardRunEvent

	DesktopCLIFrameInput  byte = 0x12
	DesktopCLIFrameResize byte = 0x13 // 2-byte LE cols + 2-byte LE rows
	DesktopCLIFrameKill   byte = 0x14
	DesktopCLIFrameDetach byte = 0x15
)

type DesktopCLITunnelSummary struct {
	Connected   bool    `json:"connected"`
	ModeLabel   string  `json:"modeLabel,omitempty"`
	ActiveRoute string  `json:"activeRoute,omitempty"`
	ActiveAddr  string  `json:"activeAddr,omitempty"`
	RttMs       float64 `json:"rttMs,omitempty"`
}

type DesktopCLIForwardSummary struct {
	ProfileID   string                  `json:"profileId"`
	Enabled     bool                    `json:"enabled"`
	Connecting  bool                    `json:"connecting"`
	Connected   bool                    `json:"connected"`
	ModeLabel   string                  `json:"modeLabel,omitempty"`
	ActiveRoute string                  `json:"activeRoute,omitempty"`
	Error       string                  `json:"error,omitempty"`
	Rules       []PortForwardRule       `json:"rules,omitempty"`
	Statuses    []PortForwardRuleStatus `json:"statuses,omitempty"`
}

type DesktopCLIForwardRunEvent struct {
	Connected                 bool                    `json:"connected"`
	Error                     string                  `json:"error,omitempty"`
	ReverseForwardUnsupported bool                    `json:"reverseForwardUnsupported,omitempty"`
	Statuses                  []PortForwardRuleStatus `json:"statuses,omitempty"`
}

type DesktopCLIBridgeRequest struct {
	Action    string                    `json:"action"` // "ping" | "term_list" | "term_open" | "term_kill" | "term_rename" | "forward_run" | "forward_status" | "forward_op" | "mount_status" | "mount_op"
	ProfileID string                    `json:"profileId,omitempty"`
	SessionID string                    `json:"sessionId,omitempty"`
	Title     string                    `json:"title,omitempty"`
	TermReq   *TerminalOpenRequest      `json:"termReq,omitempty"`
	Rules     []PortForwardRule         `json:"rules,omitempty"`
	ForwardOp *HeadlessForwardOpRequest `json:"forwardOp,omitempty"`
	MountOp   *HeadlessMountOpRequest   `json:"mountOp,omitempty"`
}

type DesktopCLIBridgeResponse struct {
	OK                        bool                                `json:"ok"`
	Error                     string                              `json:"error,omitempty"`
	StateDir                  string                              `json:"stateDir,omitempty"`
	Tunnels                   map[string]DesktopCLITunnelSummary  `json:"tunnels,omitempty"`
	Forwards                  map[string]DesktopCLIForwardSummary `json:"forwards,omitempty"`
	ForwardStatuses           []HeadlessForwardPeerStatus         `json:"forwardStatuses,omitempty"`
	MountStatuses             []HeadlessMountStatus               `json:"mountStatuses,omitempty"`
	Tunnel                    *DesktopCLITunnelSummary            `json:"tunnel,omitempty"`
	TermResp                  *TerminalOpenResponse               `json:"termResp,omitempty"`
	Statuses                  []PortForwardRuleStatus             `json:"statuses,omitempty"`
	ReverseForwardUnsupported bool                                `json:"reverseForwardUnsupported,omitempty"`
}

func WriteDesktopCLIFrame(w io.Writer, msgType byte, payload []byte) error {
	if uint64(len(payload)) > DesktopCLIMaxFramePayload {
		return fmt.Errorf("cli bridge frame too large: %d", len(payload))
	}
	var hdr [5]byte
	hdr[0] = msgType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if err := writeAllDesktopCLIBytes(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return writeAllDesktopCLIBytes(w, payload)
	}
	return nil
}

func ReadDesktopCLIFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	n := binary.LittleEndian.Uint32(hdr[1:5])
	if n > DesktopCLIMaxFramePayload {
		return 0, nil, fmt.Errorf("invalid cli bridge frame length: %d", n)
	}
	if n == 0 {
		return msgType, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return msgType, buf, nil
}

func writeAllDesktopCLIBytes(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

func WriteDesktopCLIJSON(w io.Writer, msgType byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteDesktopCLIFrame(w, msgType, data)
}

func ReadDesktopCLIJSON(r io.Reader, dst any) error {
	_, data, err := ReadDesktopCLIFrame(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func CallDesktopCLIBridge(ctx context.Context, req DesktopCLIBridgeRequest) (DesktopCLIBridgeResponse, error) {
	return CallDesktopCLIBridgeAt(ctx, DesktopCLIBridgeAddr(), req)
}

func CallDesktopCLIBridgeAt(ctx context.Context, addr string, req DesktopCLIBridgeRequest) (DesktopCLIBridgeResponse, error) {
	conn, err := DialDesktopCLIBridgeAt(ctx, addr)
	if err != nil {
		return DesktopCLIBridgeResponse{}, err
	}
	defer conn.Close()

	if err := WriteDesktopCLIJSON(conn, 0x01, req); err != nil {
		return DesktopCLIBridgeResponse{}, err
	}
	var resp DesktopCLIBridgeResponse
	if err := ReadDesktopCLIJSON(conn, &resp); err != nil {
		return DesktopCLIBridgeResponse{}, err
	}
	if !resp.OK {
		msg := resp.Error
		if msg == "" {
			msg = "共享连接通道返回错误"
		}
		return resp, errors.New(msg)
	}
	return resp, nil
}

func PingDesktopCLIBridge(ctx context.Context) (DesktopCLIBridgeResponse, bool) {
	return PingDesktopCLIBridgeAt(ctx, DesktopCLIBridgeAddr())
}

func PingDesktopCLIBridgeAt(ctx context.Context, addr string) (DesktopCLIBridgeResponse, bool) {
	if addr == "" {
		return DesktopCLIBridgeResponse{}, false
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
	}
	resp, err := CallDesktopCLIBridgeAt(ctx, addr, DesktopCLIBridgeRequest{Action: "ping"})
	if err != nil || !resp.OK {
		return DesktopCLIBridgeResponse{}, false
	}
	return resp, true
}
