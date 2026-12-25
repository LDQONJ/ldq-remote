package main

import (
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestRemoteControlNotifyTrackerTransitions(t *testing.T) {
	cur := time.Date(2026, 12, 25, 13, 30, 0, 0, time.UTC)
	tracker := remoteControlNotifyTracker{
		nowFn:          func() time.Time { return cur },
		reconnectGrace: 60 * time.Second,
	}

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

	// Ongoing session should not re-notify.
	cur = cur.Add(5 * time.Second)
	if _, _, ok := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1}); ok {
		t.Fatal("expected no duplicate notification for ongoing session")
	}

	// Same controller switching route / reconnecting with a new SessionID within grace window should be deduplicated.
	c1Reconnected := tunnel.RemoteControllerInfo{
		SessionID:  "s-1-reconnected",
		ClientFP:   "fp-1",
		DeviceName: "HUAWEI S25 Ultra",
		Protocol:   "stream",
	}
	cur = cur.Add(3 * time.Second)
	if _, _, ok := tracker.evaluate(false, nil); ok {
		t.Fatal("expected no notification when momentarily disconnected")
	}
	cur = cur.Add(4 * time.Second)
	if _, _, ok := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1Reconnected}); ok {
		t.Fatal("expected no duplicate notification for same controller reconnecting during network jitter")
	}

	// Same controller with overlapping new SessionID while still connected should also be deduplicated.
	c1RouteSwitch := tunnel.RemoteControllerInfo{
		SessionID:  "s-1-relay",
		ClientFP:   "fp-1",
		DeviceName: "HUAWEI S25 Ultra",
		Protocol:   "stream",
	}
	cur = cur.Add(2 * time.Second)
	if _, _, ok := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1Reconnected, c1RouteSwitch}); ok {
		t.Fatal("expected no duplicate notification when same controller opens a new session id")
	}

	// A distinct second controller should notify immediately.
	c2 := tunnel.RemoteControllerInfo{
		SessionID:  "s-2",
		ClientFP:   "fp-2",
		DeviceName: "MacBook Pro",
		Protocol:   "stream",
	}
	cur = cur.Add(2 * time.Second)
	title2, body2, ok2 := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1Reconnected, c2})
	if !ok2 {
		t.Fatal("expected notification when a new controller joins")
	}
	if title2 != "本机被控中" || body2 != "MacBook Pro 正在查看本机屏幕" {
		t.Fatalf("unexpected second controller text: title=%q body=%q", title2, body2)
	}

	// Returning to idle briefly should not re-trigger fallback notification.
	cur = cur.Add(2 * time.Second)
	if _, _, ok := tracker.evaluate(false, nil); ok {
		t.Fatal("expected no notification when returning to idle")
	}
	cur = cur.Add(5 * time.Second)
	if _, _, ok := tracker.evaluate(true, nil); ok {
		t.Fatal("expected fallback notification to be suppressed right after recent controller")
	}

	// After staying disconnected beyond the grace window, reconnecting should notify again.
	cur = cur.Add(65 * time.Second)
	if _, _, ok := tracker.evaluate(false, nil); ok {
		t.Fatal("expected no notification while staying idle")
	}
	title3, body3, ok3 := tracker.evaluate(true, nil)
	if !ok3 {
		t.Fatal("expected notification again after disconnect beyond grace window")
	}
	if title3 != "本机被控中" || body3 != "有远程控制端正在查看本机屏幕" {
		t.Fatalf("unexpected fallback notification text: title=%q body=%q", title3, body3)
	}

	// After grace window expires again, the original controller reconnecting should notify cleanly.
	cur = cur.Add(65 * time.Second)
	_, _, _ = tracker.evaluate(false, nil)
	title4, body4, ok4 := tracker.evaluate(true, []tunnel.RemoteControllerInfo{c1})
	if !ok4 || title4 != "本机被控中" || body4 != "HUAWEI S25 Ultra 正在查看本机屏幕" {
		t.Fatalf("expected notification after long disconnect, got ok=%v title=%q body=%q", ok4, title4, body4)
	}
}
