//go:build windows

package main

import (
	"runtime"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
)

const (
	nlmConnectionCostFixed    uint32 = 0x2
	nlmConnectionCostVariable uint32 = 0x4
	nlmConnectionCostRoaming  uint32 = 0x40
)

var (
	clsidNetworkListManager = ole.NewGUID("{DCB00C01-570F-4A9B-8D69-199FDBA5723B}")
	iidINetworkCostManager  = ole.NewGUID("{DCB00008-570F-4A9B-8D69-199FDBA5723B}")
)

type iNetworkCostManagerVtbl struct {
	QueryInterface       uintptr
	AddRef               uintptr
	Release              uintptr
	GetCost              uintptr
	GetDataPlanStatus    uintptr
	SetDestinationAddresses uintptr
}

type iNetworkCostManager struct {
	vtbl *iNetworkCostManagerVtbl
}

// detectSystemMeteredNetwork checks Windows INetworkCostManager::GetCost without spawning a subprocess.
func detectSystemMeteredNetwork() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	coInitErr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	needUninit := coInitErr == nil
	if coInitErr != nil {
		// RPC_E_CHANGED_MODE (0x80010106) means COM is already initialized on this thread (STA).
		if oleErr, ok := coInitErr.(*ole.OleError); !ok || oleErr.Code() != 0x80010106 {
			return false
		}
	}
	if needUninit {
		defer ole.CoUninitialize()
	}

	unk, err := ole.CreateInstance(clsidNetworkListManager, ole.IID_IUnknown)
	if err != nil || unk == nil {
		return false
	}
	defer unk.Release()

	disp, err := unk.QueryInterface(iidINetworkCostManager)
	if err != nil || disp == nil {
		return false
	}
	ncm := (*iNetworkCostManager)(unsafe.Pointer(disp))
	defer func() {
		_, _, _ = syscall.SyscallN(ncm.vtbl.Release, uintptr(unsafe.Pointer(ncm)))
	}()

	var cost uint32
	hr, _, _ := syscall.SyscallN(ncm.vtbl.GetCost, uintptr(unsafe.Pointer(ncm)), uintptr(unsafe.Pointer(&cost)), 0)
	if hr != 0 {
		return false
	}
	return (cost & (nlmConnectionCostFixed | nlmConnectionCostVariable | nlmConnectionCostRoaming)) != 0
}
