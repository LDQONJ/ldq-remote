package tunnel

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseNetemSpec(t *testing.T) {
	off, err := ParseNetemSpec("off")
	if err != nil || off.IsEnabled() || off.Preset != "off" {
		t.Fatalf("expected off disabled, got %+v err=%v", off, err)
	}
	offEmpty, err := ParseNetemSpec("")
	if err != nil || offEmpty.IsEnabled() {
		t.Fatalf("expected empty off, got %+v err=%v", offEmpty, err)
	}

	p5g, err := ParseNetemSpec("lossy_5g")
	if err != nil || !p5g.IsEnabled() || p5g.LossPct != 10 || p5g.BurstLen != 4 || p5g.BwKbps != 8000 {
		t.Fatalf("unexpected lossy_5g preset: %+v err=%v", p5g, err)
	}

	custom, err := ParseNetemSpec(`{"delayMs":40,"lossPct":12.5,"burstLen":3,"bwKbps":3500}`)
	if err != nil || !custom.IsEnabled() || custom.Preset != "custom" || custom.QueueMs != 200 || custom.LossPct != 12.5 {
		t.Fatalf("unexpected custom profile: %+v err=%v", custom, err)
	}

	override, err := ParseNetemSpec(`{"preset":"mild_wifi","lossPct":7.5}`)
	if err != nil || override.Preset != "mild_wifi" || override.LossPct != 7.5 || override.DelayMs != 25 {
		t.Fatalf("unexpected preset override: %+v err=%v", override, err)
	}

	if _, err := ParseNetemSpec("does_not_exist"); err == nil {
		t.Fatalf("expected error on unknown preset")
	}
}

func TestNetemGilbertElliottBurstLossStats(t *testing.T) {
	pipe := newNetemPipe(netemDirParams{
		lossPct:  18.0,
		burstLen: 6.0,
	}, time.Now(), 12345)
	defer pipe.Close()

	const total = 20000
	droppedSeq := make([]bool, total)
	for i := 0; i < total; i++ {
		if pipe.ShouldDropSynchronously(time.Now()) {
			droppedSeq[i] = true
		}
	}
	st := pipe.Stats()
	lossRate := float64(st.DroppedLoss) / float64(total)
	if lossRate < 0.14 || lossRate > 0.22 {
		t.Fatalf("expected ~18%% loss rate, got %.2f%% (%d/%d)", lossRate*100, st.DroppedLoss, total)
	}

	runs := 0
	inRun := false
	for _, d := range droppedSeq {
		if d && !inRun {
			runs++
			inRun = true
		} else if !d {
			inRun = false
		}
	}
	meanBurst := float64(st.DroppedLoss) / float64(runs)
	if meanBurst < 4.5 || meanBurst > 7.5 {
		t.Fatalf("expected mean burst length ~6.0, got %.2f (runs=%d drops=%d)", meanBurst, runs, st.DroppedLoss)
	}
}

func TestNetemPipeBandwidthQueueAndLatencySpike(t *testing.T) {
	// 1. Bandwidth limit & finite queue tail drop (2000 kbps = 250 B/ms, queueMs=60ms -> ~15KB max queued).
	bwPipe := newNetemPipe(netemDirParams{
		bwKbps:  2000,
		queueMs: 60,
	}, time.Now(), 77)
	defer bwPipe.Close()

	var delivered atomic.Int32
	payload := make([]byte, 1200)
	for i := 0; i < 60; i++ {
		bwPipe.Submit(payload, nil, func([]byte, *net.UDPAddr) {
			delivered.Add(1)
		})
	}
	time.Sleep(180 * time.Millisecond)
	bwStats := bwPipe.Stats()
	if bwStats.DroppedQueue == 0 {
		t.Fatalf("expected finite queue tail drops under 60x1200B burst at 2000kbps, got %+v", bwStats)
	}
	if delivered.Load() <= 0 || delivered.Load() >= 60 {
		t.Fatalf("expected bounded delivery count, got %d (stats=%+v)", delivered.Load(), bwStats)
	}

	// 2. Periodic latency spike window verification.
	epoch := time.Now().Add(-2500 * time.Millisecond) // mid-cycle of every=6000 dur=1500 is [2250, 3750)
	spikePipe := newNetemPipe(netemDirParams{
		delayMs:         20,
		spikeMs:         180,
		spikeEveryMs:    6000,
		spikeDurationMs: 1500,
	}, epoch, 88)
	defer spikePipe.Close()

	doneCh := make(chan time.Duration, 1)
	sentAt := time.Now()
	spikePipe.Submit([]byte{1, 2, 3}, nil, func([]byte, *net.UDPAddr) {
		doneCh <- time.Since(sentAt)
	})
	select {
	case lat := <-doneCh:
		if lat < 170*time.Millisecond {
			t.Fatalf("expected spiked delivery >= 170ms, got %v", lat)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for spiked packet")
	}
}

func TestMediaMuxNetemPassThroughControlAndDropMedia(t *testing.T) {
	uA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen uA: %v", err)
	}
	defer uA.Close()
	uB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen uB: %v", err)
	}
	defer uB.Close()

	muxA := newMediaMuxPacketConn(uA)
	defer muxA.Close()
	muxB := newMediaMuxPacketConn(uB)
	defer muxB.Close()
	muxA.EnableControlChannel()

	// Pump ReadFrom on muxA so media/control dispatch runs continuously.
	stopRead := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var buf [4096]byte
		for {
			select {
			case <-stopRead:
				return
			default:
			}
			_ = muxA.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			_, _, _ = muxA.ReadFrom(buf[:])
		}
	}()
	defer func() {
		close(stopRead)
		_ = muxA.SetReadDeadline(time.Now())
		wg.Wait()
	}()

	const sessID = uint64(0xCAFEBABE12345678)
	rxMedia := muxA.Register(sessID)
	defer muxA.Unregister(sessID)

	// Enable 100% loss on muxA <-> uB.
	muxA.SetNetem(NetemProfile{Preset: "custom", LossPct: 100, DelayMs: 5}, uB.LocalAddr().(*net.UDPAddr))

	// Construct fake media packet destined to muxA.
	mediaPkt := make([]byte, mediaHeaderBytes+12)
	copy(mediaPkt[0:4], mediaMagic[:])
	for i := 0; i < 8; i++ {
		mediaPkt[4+i] = byte(sessID >> ((7 - i) * 8))
	}
	for i := 0; i < 5; i++ {
		_, _ = uB.WriteToUDP(mediaPkt, uA.LocalAddr().(*net.UDPAddr))
	}

	// Send control packet through muxA -> uB via WriteTo AND uB -> muxA: must bypass netem!
	ctrlRaw, _ := encodeControlPacket(ControlPacket{Type: MsgPunchPing, Seq: 42})
	if _, err := muxA.WriteTo(ctrlRaw, uB.LocalAddr()); err != nil {
		t.Fatalf("muxA WriteTo control: %v", err)
	}
	_ = uB.SetReadDeadline(time.Now().Add(1 * time.Second))
	var rbuf [2048]byte
	if n, _, err := uB.ReadFromUDP(rbuf[:]); err != nil || !isControlPacket(rbuf[:n]) {
		t.Fatalf("expected outbound control packet to bypass 100%% netem loss, err=%v", err)
	}
	if _, err := uB.WriteToUDP(ctrlRaw, uA.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("uB WriteToUDP control: %v", err)
	}
	select {
	case cp := <-muxA.CtrlChan():
		pkt, err := decodeControlPacket(cp.data)
		if err != nil || pkt.Seq != 42 {
			t.Fatalf("unexpected control pkt: %+v err=%v", pkt, err)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("expected inbound control packet to bypass 100%% netem loss")
	}

	// Verify media packets were all dropped under 100% loss.
	select {
	case <-rxMedia:
		t.Fatalf("expected media packets dropped while LossPct=100")
	case <-time.After(120 * time.Millisecond):
	}

	// Disable netem and verify media flow resumes immediately.
	muxA.SetNetem(NetemProfile{Preset: "off"}, nil)
	_, _ = uB.WriteToUDP(mediaPkt, uA.LocalAddr().(*net.UDPAddr))
	select {
	case <-rxMedia:
	case <-time.After(1 * time.Second):
		t.Fatalf("expected media packet delivered after netem off")
	}
}
