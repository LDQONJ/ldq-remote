package tunnel

import (
	"context"
	"strings"
	"sync"
	"time"
)

type roomInFlightDial struct {
	gen      uint64
	cancel   context.CancelFunc
	done     chan struct{}
	finished bool
}

// RoomDialCoordinator serializes per-room dial / wallpaper probe operations so
// concurrent requests cancel superseded in-flight dials without ever canceling
// an already-established session context.
type RoomDialCoordinator struct {
	mu      sync.Mutex
	genSeq  uint64
	dials   map[string]*roomInFlightDial
	waitCap time.Duration
}

func NewRoomDialCoordinator() *RoomDialCoordinator {
	return &RoomDialCoordinator{
		dials:   make(map[string]*roomInFlightDial),
		waitCap: 450 * time.Millisecond,
	}
}

// Acquire reserves the dial slot for room. If preemptExisting is true, any
// still-dialing slot for the same room is canceled first and awaited briefly.
// Callers must invoke Finish(keepContextAlive) once dial ends: passing true
// detaches the slot without canceling dialCtx so derived session state survives.
func (c *RoomDialCoordinator) Acquire(room string, parent context.Context, preemptExisting bool) (dialCtx context.Context, finish func(keepAlive bool), acquired bool) {
	if parent == nil {
		parent = context.Background()
	}
	roomKey := strings.TrimSpace(room)
	if c == nil || roomKey == "" {
		ctx, cancel := context.WithCancel(parent)
		var once sync.Once
		return ctx, func(keepAlive bool) {
			once.Do(func() {
				if !keepAlive {
					cancel()
				}
			})
		}, true
	}

	c.mu.Lock()
	if c.dials == nil {
		c.dials = make(map[string]*roomInFlightDial)
	}
	prev := c.dials[roomKey]
	if prev != nil {
		if !preemptExisting {
			c.mu.Unlock()
			return nil, nil, false
		}
		if !prev.finished && prev.cancel != nil {
			prev.cancel()
		}
	}
	c.mu.Unlock()

	if prev != nil && prev.done != nil {
		waitDur := c.waitCap
		if waitDur <= 0 {
			waitDur = 450 * time.Millisecond
		}
		waitTimer := time.NewTimer(waitDur)
		select {
		case <-prev.done:
		case <-waitTimer.C:
		case <-parent.Done():
			waitTimer.Stop()
			return nil, nil, false
		}
		waitTimer.Stop()
	}

	c.mu.Lock()
	if cur := c.dials[roomKey]; cur != nil && !cur.finished && cur.cancel != nil {
		cur.cancel()
	}
	c.genSeq++
	myGen := c.genSeq
	dialCtx, dialCancel := context.WithCancel(parent)
	doneCh := make(chan struct{})
	slot := &roomInFlightDial{gen: myGen, cancel: dialCancel, done: doneCh}
	c.dials[roomKey] = slot
	c.mu.Unlock()

	var finishOnce sync.Once
	finish = func(keepAlive bool) {
		finishOnce.Do(func() {
			c.mu.Lock()
			slot.finished = true
			if c.dials[roomKey] == slot {
				delete(c.dials, roomKey)
			}
			c.mu.Unlock()
			if !keepAlive {
				dialCancel()
			}
			close(doneCh)
		})
	}
	return dialCtx, finish, true
}
