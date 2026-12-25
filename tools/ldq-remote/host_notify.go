package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

const remoteControlReconnectGrace = 60 * time.Second

type remoteControlNotifyTracker struct {
	mu             sync.Mutex
	wasControlled  bool
	lastSeenAt     map[string]time.Time
	lastFallbackAt time.Time
	nowFn          func() time.Time
	reconnectGrace time.Duration
}

func (tr *remoteControlNotifyTracker) now() time.Time {
	if tr != nil && tr.nowFn != nil {
		return tr.nowFn()
	}
	return time.Now()
}

func (tr *remoteControlNotifyTracker) grace() time.Duration {
	if tr != nil && tr.reconnectGrace > 0 {
		return tr.reconnectGrace
	}
	return remoteControlReconnectGrace
}

func controllerIdentityKey(ctrl tunnel.RemoteControllerInfo) string {
	if fp := strings.TrimSpace(ctrl.ClientFP); fp != "" {
		return "fp:" + strings.ToLower(fp)
	}
	if name := strings.TrimSpace(ctrl.DeviceName); name != "" {
		return "name:" + strings.ToLower(name)
	}
	if sid := strings.TrimSpace(ctrl.SessionID); sid != "" {
		return "sid:" + sid
	}
	return "anon"
}

func formatRemoteControlledNotification(controllers []tunnel.RemoteControllerInfo) (title, body string) {
	title = "本机被控中"
	seenNames := make(map[string]struct{}, len(controllers))
	names := make([]string, 0, len(controllers))
	for _, ctrl := range controllers {
		name := strings.TrimSpace(ctrl.DeviceName)
		if name == "" {
			continue
		}
		if _, exists := seenNames[name]; exists {
			continue
		}
		seenNames[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) > 0 {
		return title, fmt.Sprintf("%s 正在查看本机屏幕", strings.Join(names, "、"))
	}
	return title, "有远程控制端正在查看本机屏幕"
}

func (tr *remoteControlNotifyTracker) evaluate(remoteControlled bool, controllers []tunnel.RemoteControllerInfo) (title, body string, shouldNotify bool) {
	if tr == nil {
		return "", "", false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()

	now := tr.now()
	grace := tr.grace()

	// Prune stale client timestamps outside the reconnect grace window.
	for k, ts := range tr.lastSeenAt {
		if now.Sub(ts) >= grace {
			delete(tr.lastSeenAt, k)
		}
	}

	if !remoteControlled {
		tr.wasControlled = false
		return "", "", false
	}

	if len(controllers) == 0 {
		hadRecentClient := len(tr.lastSeenAt) > 0
		recentFallback := !tr.lastFallbackAt.IsZero() && now.Sub(tr.lastFallbackAt) < grace
		shouldSend := !tr.wasControlled && !hadRecentClient && !recentFallback
		tr.wasControlled = true
		tr.lastFallbackAt = now
		if shouldSend {
			title, body = formatRemoteControlledNotification(nil)
			return title, body, true
		}
		return "", "", false
	}

	if tr.lastSeenAt == nil {
		tr.lastSeenAt = make(map[string]time.Time, len(controllers))
	}

	var newlyJoined []tunnel.RemoteControllerInfo
	seenInBatch := make(map[string]struct{}, len(controllers))
	for _, ctrl := range controllers {
		key := controllerIdentityKey(ctrl)
		if _, dup := seenInBatch[key]; dup {
			continue
		}
		seenInBatch[key] = struct{}{}
		if prev, known := tr.lastSeenAt[key]; !known || now.Sub(prev) >= grace {
			newlyJoined = append(newlyJoined, ctrl)
		}
		tr.lastSeenAt[key] = now
	}
	tr.wasControlled = true

	if len(newlyJoined) > 0 {
		title, body = formatRemoteControlledNotification(newlyJoined)
		return title, body, true
	}

	return "", "", false
}
