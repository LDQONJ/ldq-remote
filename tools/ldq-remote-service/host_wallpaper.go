package tunnel

import (
	"encoding/binary"
	"io"
	"log"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	wallpaperCacheTTL = 25 * time.Second

	wallpaperStatusUnavailable byte = 0
	wallpaperStatusUpdated     byte = 1
	wallpaperStatusUnchanged   byte = 2
)

func (h *HostService) currentWallpaperSnapshot() WallpaperSnapshot {
	if h == nil {
		return WallpaperSnapshot{}
	}
	now := time.Now()
	h.wallpaperMu.Lock()
	if !h.wallpaperCheckedAt.IsZero() && now.Sub(h.wallpaperCheckedAt) < wallpaperCacheTTL {
		snap := h.wallpaperSnap
		h.wallpaperMu.Unlock()
		return snap
	}
	h.wallpaperMu.Unlock()

	h.wallpaperFetchMu.Lock()
	defer h.wallpaperFetchMu.Unlock()

	now = time.Now()
	h.wallpaperMu.Lock()
	if !h.wallpaperCheckedAt.IsZero() && now.Sub(h.wallpaperCheckedAt) < wallpaperCacheTTL {
		snap := h.wallpaperSnap
		h.wallpaperMu.Unlock()
		return snap
	}
	prevSrc := h.wallpaperSrc
	prevSnap := h.wallpaperSnap
	provider := h.cfg.WallpaperProvider
	h.wallpaperMu.Unlock()

	if provider != nil {
		raw, hashHint, err := provider()
		if err == nil && len(raw) > 0 {
			var nextSnap WallpaperSnapshot
			if len(raw) > maxWallpaperFrameBytes {
				if encoded, encHash, encErr := EncodeWallpaperThumbnailJPEG(raw); encErr == nil {
					nextSnap = WallpaperSnapshot{JPEG: encoded, Hash: encHash}
				}
			} else {
				hHex := strings.TrimSpace(hashHint)
				if hHex == "" {
					hHex = ComputeWallpaperHash(raw)
				}
				nextSnap = WallpaperSnapshot{JPEG: append([]byte(nil), raw...), Hash: hHex}
			}
			if len(nextSnap.JPEG) > 0 {
				h.wallpaperMu.Lock()
				h.wallpaperSnap = nextSnap
				h.wallpaperCheckedAt = time.Now()
				h.wallpaperMu.Unlock()
				return nextSnap
			}
		}
		h.wallpaperMu.Lock()
		h.wallpaperCheckedAt = time.Now()
		h.wallpaperMu.Unlock()
		return prevSnap
	}

	snap, nextSrc, err := readActiveWallpaperSnapshot(prevSrc, prevSnap)
	if err == nil && len(snap.JPEG) > 0 {
		h.wallpaperMu.Lock()
		changed := snap.Hash != h.wallpaperSnap.Hash || nextSrc.path != h.wallpaperSrc.path
		h.wallpaperSrc = nextSrc
		h.wallpaperSnap = snap
		h.wallpaperCheckedAt = time.Now()
		h.wallpaperMu.Unlock()
		if changed {
			log.Printf("[host] 🖼️ 桌面壁纸缩略图已更新: source=%s hash=%s (%dB)", nextSrc.path, snap.Hash, len(snap.JPEG))
		}
		return snap
	}
	h.wallpaperMu.Lock()
	h.wallpaperCheckedAt = time.Now()
	h.wallpaperMu.Unlock()
	return prevSnap
}

func (h *HostService) cachedWallpaperSnapshotNonBlocking() WallpaperSnapshot {
	if h == nil {
		return WallpaperSnapshot{}
	}
	if h.cfg.WallpaperProvider != nil {
		return h.currentWallpaperSnapshot()
	}
	now := time.Now()
	h.wallpaperMu.Lock()
	snap := h.wallpaperSnap
	needRefresh := (h.wallpaperCheckedAt.IsZero() || now.Sub(h.wallpaperCheckedAt) >= wallpaperCacheTTL) &&
		h.wallpaperRefreshing.CompareAndSwap(false, true)
	h.wallpaperMu.Unlock()
	if needRefresh {
		go func() {
			defer h.wallpaperRefreshing.Store(false)
			_ = h.currentWallpaperSnapshot()
		}()
	}
	return snap
}

func (h *HostService) invalidateWallpaperCache() {
	if h == nil {
		return
	}
	h.wallpaperMu.Lock()
	h.wallpaperCheckedAt = time.Time{}
	h.wallpaperMu.Unlock()
}

func (h *HostService) handleWallpaperStream(stream *quic.Stream) {
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(4 * time.Second))

	var hdr [1]byte
	if _, err := io.ReadFull(stream, hdr[:]); err != nil {
		return
	}
	knownHashLen := int(hdr[0])
	if knownHashLen > 64 {
		return
	}
	knownHash := ""
	if knownHashLen > 0 {
		buf := make([]byte, knownHashLen)
		if _, err := io.ReadFull(stream, buf); err != nil {
			return
		}
		knownHash = strings.TrimSpace(string(buf))
	}

	wp := h.currentWallpaperSnapshot()
	if len(wp.JPEG) == 0 || wp.Hash == "" {
		_, _ = stream.Write([]byte{wallpaperStatusUnavailable})
		return
	}

	hashBytes := []byte(wp.Hash)
	if len(hashBytes) > 64 {
		hashBytes = hashBytes[:64]
	}

	if knownHash != "" && knownHash == wp.Hash {
		resp := make([]byte, 2+len(hashBytes))
		resp[0] = wallpaperStatusUnchanged
		resp[1] = byte(len(hashBytes))
		copy(resp[2:], hashBytes)
		_, _ = stream.Write(resp)
		return
	}

	if len(wp.JPEG) > maxWallpaperFrameBytes {
		_, _ = stream.Write([]byte{wallpaperStatusUnavailable})
		return
	}

	resp := make([]byte, 2+len(hashBytes)+4+len(wp.JPEG))
	resp[0] = wallpaperStatusUpdated
	resp[1] = byte(len(hashBytes))
	copy(resp[2:2+len(hashBytes)], hashBytes)
	binary.BigEndian.PutUint32(resp[2+len(hashBytes):2+len(hashBytes)+4], uint32(len(wp.JPEG)))
	copy(resp[2+len(hashBytes)+4:], wp.JPEG)
	_, _ = stream.Write(resp)
}
