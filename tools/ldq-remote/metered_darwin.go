//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Network -framework Foundation
#include "metered_bridge_darwin.h"
*/
import "C"

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const darwinDHCPVendorCacheTTL = 10 * time.Second

var (
	darwinVendorCacheMu     sync.Mutex
	darwinVendorCacheAt     time.Time
	darwinVendorCacheResult bool
)

// detectSystemMeteredNetwork detects macOS cellular / Personal Hotspot / Low Data Mode via
// Network.framework (nw_path_is_expensive / nw_path_is_constrained) and additionally checks
// DHCP option 43 (ANDROID_METERED) on the default route interface to catch Android Wi-Fi hotspots.
func detectSystemMeteredNetwork() bool {
	if bool(C.ldqDarwinIsNetworkPathMetered()) {
		return true
	}
	return detectDarwinDHCPAndroidMeteredCached()
}

func detectDarwinDHCPAndroidMeteredCached() bool {
	now := time.Now()
	darwinVendorCacheMu.Lock()
	if !darwinVendorCacheAt.IsZero() && now.Sub(darwinVendorCacheAt) < darwinDHCPVendorCacheTTL {
		val := darwinVendorCacheResult
		darwinVendorCacheMu.Unlock()
		return val
	}
	darwinVendorCacheMu.Unlock()

	metered := probeDarwinDHCPAndroidMetered()

	darwinVendorCacheMu.Lock()
	darwinVendorCacheAt = now
	darwinVendorCacheResult = metered
	darwinVendorCacheMu.Unlock()
	return metered
}

func probeDarwinDHCPAndroidMetered() bool {
	routeCtx, routeCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	routeOut, err := exec.CommandContext(routeCtx, "route", "-n", "get", "default").Output()
	routeCancel()
	if err != nil {
		return false
	}
	iface := parseDarwinDefaultRouteInterface(string(routeOut))
	if iface == "" {
		return false
	}
	optCtx, optCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	optOut, err := exec.CommandContext(optCtx, "ipconfig", "getoption", iface, "vendor_specific").Output()
	optCancel()
	if err != nil {
		return false
	}
	return isDarwinDHCPVendorSpecificMetered(string(optOut))
}
