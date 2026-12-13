package main

import (
	"fmt"
	"strings"
	"sync"

	tunnel "com.ldq/ldq-tunnel"
)

type remoteControlNotifyTracker struct {
	mu            sync.Mutex
	wasControlled bool
	seenSessions  map[string]struct{}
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

	if !remoteControlled {
		tr.wasControlled = false
		tr.seenSessions = nil
		return "", "", false
	}

	if tr.seenSessions == nil {
		tr.seenSessions = make(map[string]struct{}, len(controllers))
	}

	var newlyJoined []tunnel.RemoteControllerInfo
	for _, ctrl := range controllers {
		key := strings.TrimSpace(ctrl.SessionID)
		if key == "" {
			key = "anon:" + strings.TrimSpace(ctrl.ClientFP) + ":" + strings.TrimSpace(ctrl.DeviceName)
		}
		if _, seen := tr.seenSessions[key]; !seen {
			tr.seenSessions[key] = struct{}{}
			newlyJoined = append(newlyJoined, ctrl)
		}
	}

	if !tr.wasControlled {
		tr.wasControlled = true
		title, body = formatRemoteControlledNotification(controllers)
		return title, body, true
	}

	if len(newlyJoined) > 0 {
		title, body = formatRemoteControlledNotification(newlyJoined)
		return title, body, true
	}

	return "", "", false
}
