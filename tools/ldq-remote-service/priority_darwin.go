//go:build darwin

package tunnel

import (
	"log"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	// <sys/resource.h> PRIO_DARWIN_PROCESS (clears PRIO_DARWIN_BG when value is 0).
	darwinPrioDarwinProcess = 4
)

// ConfigureDarwinRealtimeScheduling clears any Darwin background QoS flag on the current process
// and elevates process nice priority so CPU-heavy desktop workloads do not starve UDP/QUIC loops.
func ConfigureDarwinRealtimeScheduling(targetNice int) (prevNice, appliedNice int, bgCleared bool) {
	if cur, err := unix.Getpriority(unix.PRIO_PROCESS, 0); err == nil {
		prevNice = cur
		appliedNice = cur
	}

	if err := unix.Setpriority(darwinPrioDarwinProcess, 0, 0); err == nil {
		bgCleared = true
	}

	for _, candidate := range []int{targetNice, -5} {
		if candidate >= appliedNice {
			continue
		}
		if err := unix.Setpriority(unix.PRIO_PROCESS, 0, candidate); err == nil {
			appliedNice = candidate
			break
		}
	}
	if curAfter, err := unix.Getpriority(unix.PRIO_PROCESS, 0); err == nil {
		appliedNice = curAfter
	}
	return prevNice, appliedNice, bgCleared
}

// EnableHostRealtimeScheduling elevates the macOS service/host process scheduling priority
// and returns a cleanup callback restoring the previous nice priority.
func EnableHostRealtimeScheduling() func() {
	prevNice, appliedNice, bgCleared := ConfigureDarwinRealtimeScheduling(-10)
	log.Printf("[host] ⚡ 已启用 macOS 低延迟调度保护: nice=%d->%d darwinBGCleared=%v",
		prevNice, appliedNice, bgCleared)
	var once sync.Once
	return func() {
		once.Do(func() {
			if appliedNice < prevNice {
				_ = unix.Setpriority(unix.PRIO_PROCESS, 0, prevNice)
			}
		})
	}
}

func acquireHighResTimer() func() {
	return func() {}
}
