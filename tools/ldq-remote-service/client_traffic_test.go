package tunnel

import (
	"sync"
	"testing"
)

func TestClientSessionStatusIncludesMediaTraffic(t *testing.T) {
	sess := &ClientSession{}
	initial := sess.Status()
	if initial.BytesSent != 0 || initial.BytesReceived != 0 {
		t.Fatalf("expected zero initial traffic, got sent=%d recv=%d", initial.BytesSent, initial.BytesReceived)
	}

	mc1 := &p2pMediaClient{}
	mc1.bytesSent.Add(256_000)
	mc1.bytesRecv.Add(1_048_576)
	sess.setMediaClient(mc1)

	st := sess.Status()
	if st.BytesSent != 256_000 || st.BytesReceived != 1_048_576 {
		t.Fatalf("expected live media bytes in Status(), got sent=%d recv=%d", st.BytesSent, st.BytesReceived)
	}

	// Simulate additional media traffic followed by defer onMediaSession(nil).
	mc1.bytesRecv.Add(500_000)
	sess.setMediaClient(nil)

	afterClear := sess.Status()
	if afterClear.BytesSent != 256_000 || afterClear.BytesReceived != 1_548_576 {
		t.Fatalf("expected cleared media session bytes to remain banked, got sent=%d recv=%d", afterClear.BytesSent, afterClear.BytesReceived)
	}

	// Subsequent media channel must add onto banked cumulative totals.
	mc2 := &p2pMediaClient{}
	mc2.bytesSent.Add(12_000)
	mc2.bytesRecv.Add(2_000_000)
	sess.setMediaClient(mc2)

	combined := sess.Status()
	if combined.BytesSent != 268_000 || combined.BytesReceived != 3_548_576 {
		t.Fatalf("expected cumulative sent=268000 recv=3548576, got sent=%d recv=%d", combined.BytesSent, combined.BytesReceived)
	}
}

func TestClientSessionStatusAndSetMediaClientConcurrent(t *testing.T) {
	sess := &ClientSession{}
	mc := &p2pMediaClient{}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			mc.bytesSent.Add(100)
			mc.bytesRecv.Add(1000)
			sess.setMediaClient(mc)
			if i%5 == 0 {
				sess.setMediaClient(nil)
			}
		}
	}()
	go func() {
		defer wg.Done()
		var prevRecv uint64
		for i := 0; i < 400; i++ {
			st := sess.Status()
			if st.BytesReceived < prevRecv {
				t.Errorf("cumulative recv jumped backward: prev=%d now=%d", prevRecv, st.BytesReceived)
				return
			}
			prevRecv = st.BytesReceived
		}
	}()
	wg.Wait()
}
