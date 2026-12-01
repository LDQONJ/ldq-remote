//go:build windows

package tunnel

import (
	"log"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winProcessPowerThrottling              = 4
	winPowerThrottlingCurrentVersion       = 1
	winPowerThrottlingExecutionSpeed       = 0x1
	winPowerThrottlingIgnoreTimerResolution = 0x4
)

type winProcessPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

var (
	kernel32Mod               = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessInformation = kernel32Mod.NewProc("SetProcessInformation")
	winmmMod                  = windows.NewLazySystemDLL("winmm.dll")
	procTimeBeginPeriod       = winmmMod.NewProc("timeBeginPeriod")
	procTimeEndPeriod         = winmmMod.NewProc("timeEndPeriod")
)

func disableProcessPowerThrottling(proc windows.Handle) (execDisabled, timerHonorEnabled bool) {
	if proc == 0 || procSetProcessInformation.Find() != nil {
		return false, false
	}
	execState := winProcessPowerThrottlingState{
		Version:     winPowerThrottlingCurrentVersion,
		ControlMask: winPowerThrottlingExecutionSpeed,
		StateMask:   0,
	}
	if r1, _, _ := procSetProcessInformation.Call(
		uintptr(proc),
		winProcessPowerThrottling,
		uintptr(unsafe.Pointer(&execState)),
		unsafe.Sizeof(execState),
	); r1 != 0 {
		execDisabled = true
	}

	// Set in a separate call because Windows 10 returns ERROR_INVALID_PARAMETER for flag 0x4.
	timerState := winProcessPowerThrottlingState{
		Version:     winPowerThrottlingCurrentVersion,
		ControlMask: winPowerThrottlingIgnoreTimerResolution,
		StateMask:   0,
	}
	if r1, _, _ := procSetProcessInformation.Call(
		uintptr(proc),
		winProcessPowerThrottling,
		uintptr(unsafe.Pointer(&timerState)),
		unsafe.Sizeof(timerState),
	); r1 != 0 {
		timerHonorEnabled = true
	}
	return execDisabled, timerHonorEnabled
}

// ConfigureProcessRealtimeScheduling raises process priority class and opts out of Windows
// EcoQoS and timer-resolution throttling so a 100%-CPU workload cannot starve P2P/media loops.
func ConfigureProcessRealtimeScheduling(proc windows.Handle, targetPriorityClass uint32) (appliedClass uint32, execDisabled bool, timerHonorEnabled bool) {
	if proc == 0 {
		return 0, false, false
	}
	if err := windows.SetPriorityClass(proc, targetPriorityClass); err == nil {
		appliedClass = targetPriorityClass
	} else if targetPriorityClass != windows.ABOVE_NORMAL_PRIORITY_CLASS {
		if err2 := windows.SetPriorityClass(proc, windows.ABOVE_NORMAL_PRIORITY_CLASS); err2 == nil {
			appliedClass = windows.ABOVE_NORMAL_PRIORITY_CLASS
		}
	}
	if appliedClass == 0 {
		if cur, err := windows.GetPriorityClass(proc); err == nil {
			appliedClass = cur
		}
	}
	execDisabled, timerHonorEnabled = disableProcessPowerThrottling(proc)
	return appliedClass, execDisabled, timerHonorEnabled
}

func priorityClassLabel(cls uint32) string {
	switch cls {
	case windows.REALTIME_PRIORITY_CLASS:
		return "REALTIME"
	case windows.HIGH_PRIORITY_CLASS:
		return "HIGH"
	case windows.ABOVE_NORMAL_PRIORITY_CLASS:
		return "ABOVE_NORMAL"
	case windows.NORMAL_PRIORITY_CLASS:
		return "NORMAL"
	case windows.BELOW_NORMAL_PRIORITY_CLASS:
		return "BELOW_NORMAL"
	case windows.IDLE_PRIORITY_CLASS:
		return "IDLE"
	default:
		return "UNKNOWN"
	}
}

// EnableHostRealtimeScheduling elevates the current host/service process for low-latency UDP
// forwarding and pacing even under 100% host CPU saturation, returning a cleanup function.
func EnableHostRealtimeScheduling() func() {
	applied, execOff, timerHonor := ConfigureProcessRealtimeScheduling(windows.CurrentProcess(), windows.HIGH_PRIORITY_CLASS)
	timer1ms := false
	if procTimeBeginPeriod.Find() == nil {
		if r1, _, _ := procTimeBeginPeriod.Call(1); r1 == 0 {
			timer1ms = true
		}
	}
	log.Printf("[host] ⚡ 已启用低延迟调度保护: priority=%s ecoQoSOff=%v win11TimerHonor=%v timer1ms=%v",
		priorityClassLabel(applied), execOff, timerHonor, timer1ms)
	var once sync.Once
	return func() {
		once.Do(func() {
			if timer1ms && procTimeEndPeriod.Find() == nil {
				_, _, _ = procTimeEndPeriod.Call(1)
			}
		})
	}
}
