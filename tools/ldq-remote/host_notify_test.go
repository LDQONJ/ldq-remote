package main

import (
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestRemoteControlNotifyTrackerTransitions(t *testing.T) {
	var tracker remoteControlNotifyTracker

	if _, _, ok := tracker.evaluate(false, nil); ok {
		t.Fatal("expected no notification while idle")
	}

	c1 := tunnel.RemoteControllerInfo{
		SessionID:  "s-1",
		ClientFP:   "fp-1",
		DeviceName: "HUAWEI S25 Ultra",
		Protocol:   "stream",
	}
	title, body, ok := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1})
	if !ok {
		t.Fatal("expected notification when entering controlled state")
	}
	if title != "本机被控中" || body != "HUAWEI S25 Ultra 正在查看本机屏幕" {
		t.Fatalf("unexpected notification text: title=%q body=%q", title, body)
	}

	if _, _, ok := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1}); ok {
		t.Fatal("expected no duplicate notification for ongoing session")
	}

	c2 := tunnel.RemoteControllerInfo{
		SessionID:  "s-2",
		ClientFP:   "fp-2",
		DeviceName: "MacBook Pro",
		Protocol:   "stream",
	}
	title2, body2, ok2 := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1, c2})
	if !ok2 {
		t.Fatal("expected notification when a new controller joins")
	}
	if title2 != "本机被控中" || body2 != "MacBook Pro 正在查看本机屏幕" {
		t.Fatalf("unexpected second controller text: title=%q body=%q", title2, body2)
	}

	if _, _, ok := tracker.evaluate(false, nil); ok {
		t.Fatal("expected no notification when returning to idle")
	}

	title3, body3, ok3 := tracker.evaluate(true, nil)
	if !ok3 {
		t.Fatal("expected notification again after disconnect and reconnect")
	}
	if title3 != "本机被控中" || body3 != "有远程控制端正在查看本机屏幕" {
		t.Fatalf("unexpected fallback notification text: title=%q body=%q", title3, body3)
	}
}
