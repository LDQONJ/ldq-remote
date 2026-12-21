package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

const maxP2PPolicySyncPayloadBytes = 512

// P2PPolicySyncPayload carries the peer-synced punch capability with an LWW millisecond timestamp.
type P2PPolicySyncPayload struct {
	PunchStrength string `json:"ps,omitempty"`
	UpdatedAtMs   int64  `json:"updatedAtMs,omitempty"`
}

func normalizeSyncablePunchStrength(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PunchStrengthAuto:
		return PunchStrengthAuto
	case PunchStrengthGentle, "standard":
		return PunchStrengthGentle
	case PunchStrengthAggressive:
		return PunchStrengthAggressive
	default:
		return ""
	}
}

func writeP2PPolicyFrame(w io.Writer, firstByte byte, payload P2PPolicySyncPayload) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > maxP2PPolicySyncPayloadBytes {
		return fmt.Errorf("p2p policy payload out of bounds: %d", len(data))
	}
	pkt := make([]byte, 3+len(data))
	pkt[0] = firstByte
	binary.BigEndian.PutUint16(pkt[1:3], uint16(len(data)))
	copy(pkt[3:], data)
	_, err = w.Write(pkt)
	return err
}

func readP2PPolicyPayload(r io.Reader) (P2PPolicySyncPayload, error) {
	var lenBuf [2]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return P2PPolicySyncPayload{}, err
	}
	n := int(binary.BigEndian.Uint16(lenBuf[:]))
	if n <= 0 || n > maxP2PPolicySyncPayloadBytes {
		return P2PPolicySyncPayload{}, fmt.Errorf("invalid p2p policy payload len: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return P2PPolicySyncPayload{}, err
	}
	var out P2PPolicySyncPayload
	if err := json.Unmarshal(buf, &out); err != nil {
		return P2PPolicySyncPayload{}, err
	}
	out.PunchStrength = normalizeSyncablePunchStrength(out.PunchStrength)
	return out, nil
}

func (h *HostService) handleP2PPolicySyncStream(_ *quic.Conn, stream *quic.Stream, clientFP string) {
	defer closeQUICStreamBothHalves(stream)
	_ = stream.SetDeadline(time.Now().Add(900 * time.Millisecond))

	if h == nil || h.trusted == nil || !h.trusted.IsControlAllowed(clientFP) {
		log.Printf("[policy-sync] 拒绝未授权控制端同步打洞能力: fp=%s", ShortFingerprint(clientFP))
		_, _ = stream.Write([]byte{0})
		return
	}
	req, err := readP2PPolicyPayload(stream)
	if err != nil {
		log.Printf("[policy-sync] 读取对端打洞能力同步包失败: fp=%s err=%v", ShortFingerprint(clientFP), err)
		_, _ = stream.Write([]byte{0})
		return
	}
	adopted, winStr, winTs := h.trusted.UpdatePeerPunchStrength(clientFP, req.PunchStrength, req.UpdatedAtMs)
	if adopted {
		log.Printf("[policy-sync] 已接收并保存对端打洞能力: fp=%s strength=%s ts=%d", ShortFingerprint(clientFP), winStr, winTs)
		if h.cfg.OnPeerPunchStrengthSync != nil {
			cb := h.cfg.OnPeerPunchStrengthSync
			go cb(NormalizeFingerprint(clientFP), winStr, winTs)
		}
	}
	_ = writeP2PPolicyFrame(stream, 1, P2PPolicySyncPayload{
		PunchStrength: winStr,
		UpdatedAtMs:   winTs,
	})
}

// PunchStrengthState returns the session's current punch capability and LWW update timestamp.
func (s *ClientSession) PunchStrengthState() (string, int64) {
	if s == nil {
		return "", 0
	}
	raw, _ := s.punchStrength.Load().(string)
	return raw, s.punchStrengthUpdatedAtMs.Load()
}

// SetPunchStrengthWithTimestamp updates the session's punch capability and records its LWW timestamp.
func (s *ClientSession) SetPunchStrengthWithTimestamp(strength string, updatedAtMs int64) {
	if s == nil {
		return
	}
	norm := NormalizePunchStrength(strength, true)
	s.punchStrength.Store(norm)
	if updatedAtMs > 0 {
		for {
			cur := s.punchStrengthUpdatedAtMs.Load()
			if updatedAtMs <= cur || s.punchStrengthUpdatedAtMs.CompareAndSwap(cur, updatedAtMs) {
				break
			}
		}
	}
	s.SetAggressivePunch(norm != PunchStrengthNone && norm != PunchStrengthGentle)
}

func (s *ClientSession) applySyncedPunchStrength(strength string, updatedAtMs int64) bool {
	if s == nil {
		return false
	}
	norm := normalizeSyncablePunchStrength(strength)
	if norm == "" || updatedAtMs <= 0 {
		return false
	}
	adopted := false
	for {
		cur := s.punchStrengthUpdatedAtMs.Load()
		if updatedAtMs <= cur {
			return false
		}
		if s.punchStrengthUpdatedAtMs.CompareAndSwap(cur, updatedAtMs) {
			adopted = true
			break
		}
	}
	if !adopted {
		return false
	}
	s.punchStrength.Store(norm)
	s.SetAggressivePunch(norm != PunchStrengthGentle)
	if cb := s.cfg.OnPunchStrengthSynced; cb != nil {
		go cb(norm, updatedAtMs)
	}
	return true
}

// SyncPunchStrengthToPeer exchanges punch capability settings over the mTLS QUIC tunnel using LWW timestamps.
func (s *ClientSession) SyncPunchStrengthToPeer() {
	if s == nil || s.qConn == nil || s.qConn.Context().Err() != nil {
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(450 * time.Millisecond)
			select {
			case <-s.qConn.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		curStr, curTs := s.PunchStrengthState()
		syncStr := normalizeSyncablePunchStrength(curStr)
		syncCtx, cancel := context.WithTimeout(s.qConn.Context(), 2000*time.Millisecond)
		st, err := s.qConn.OpenStreamSync(syncCtx)
		cancel()
		if err != nil {
			if attempt == 1 {
				log.Printf("[policy-sync] 打开打洞能力同步流失败: err=%v", err)
			}
			continue
		}
		_ = st.SetDeadline(time.Now().Add(1800 * time.Millisecond))

		if err := writeP2PPolicyFrame(st, streamTypeP2PPolicySync, P2PPolicySyncPayload{
			PunchStrength: syncStr,
			UpdatedAtMs:   curTs,
		}); err != nil {
			closeQUICStreamBothHalves(st)
			if attempt == 1 {
				log.Printf("[policy-sync] 发送打洞能力同步包失败: err=%v", err)
			}
			continue
		}
		var status [1]byte
		if _, err := io.ReadFull(st, status[:]); err != nil {
			closeQUICStreamBothHalves(st)
			if attempt == 1 {
				log.Printf("[policy-sync] 读取打洞能力同步响应失败: err=%v", err)
			}
			continue
		}
		if status[0] != 1 {
			closeQUICStreamBothHalves(st)
			log.Printf("[policy-sync] 对端拒绝打洞能力同步 (status=%d)", status[0])
			return
		}
		resp, err := readP2PPolicyPayload(st)
		closeQUICStreamBothHalves(st)
		if err != nil {
			if attempt == 1 {
				log.Printf("[policy-sync] 解析打洞能力同步响应失败: err=%v", err)
			}
			continue
		}
		if resp.UpdatedAtMs > curTs {
			if s.applySyncedPunchStrength(resp.PunchStrength, resp.UpdatedAtMs) {
				log.Printf("[policy-sync] 已采用对端更新的打洞能力: strength=%s ts=%d", resp.PunchStrength, resp.UpdatedAtMs)
			}
		} else if syncStr != "" && curTs > 0 {
			log.Printf("[policy-sync] 已向对端同步打洞能力: strength=%s ts=%d (peerTs=%d)", syncStr, curTs, resp.UpdatedAtMs)
		}
		return
	}
}

func (s *ClientSession) handleIncomingP2PPolicySync(st *quic.Stream) {
	if s == nil || st == nil {
		return
	}
	_ = st.SetDeadline(time.Now().Add(700 * time.Millisecond))
	req, err := readP2PPolicyPayload(st)
	if err != nil {
		_, _ = st.Write([]byte{0})
		return
	}
	s.applySyncedPunchStrength(req.PunchStrength, req.UpdatedAtMs)
	curStr, curTs := s.PunchStrengthState()
	_ = writeP2PPolicyFrame(st, 1, P2PPolicySyncPayload{
		PunchStrength: normalizeSyncablePunchStrength(curStr),
		UpdatedAtMs:   curTs,
	})
}
