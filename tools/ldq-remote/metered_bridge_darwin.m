//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Network/Network.h>
#import <dispatch/dispatch.h>
#include <stdatomic.h>
#include "metered_bridge_darwin.h"

static dispatch_once_t gMeteredOnce;
static nw_path_monitor_t gPathMonitor = nil;
static dispatch_queue_t gPathQueue = nil;
static dispatch_semaphore_t gPathInitSem = nil;
static atomic_int gPathMetered = 0;
static atomic_int gPathReady = 0;

static void ldqEnsurePathMonitorStarted(void) {
    dispatch_once(&gMeteredOnce, ^{
        gPathQueue = dispatch_queue_create("com.ldq.remote.netpath", DISPATCH_QUEUE_SERIAL);
        gPathInitSem = dispatch_semaphore_create(0);
        gPathMonitor = nw_path_monitor_create();
        if (gPathMonitor == nil || gPathQueue == nil) {
            return;
        }
        nw_path_monitor_set_update_handler(gPathMonitor, ^(nw_path_t path) {
            bool metered = false;
            if (path != nil) {
                metered = nw_path_is_expensive(path);
                if (@available(macOS 10.15, *)) {
                    if (nw_path_is_constrained(path)) {
                        metered = true;
                    }
                }
            }
            atomic_store(&gPathMetered, metered ? 1 : 0);
            if (atomic_exchange(&gPathReady, 1) == 0 && gPathInitSem != nil) {
                dispatch_semaphore_signal(gPathInitSem);
            }
        });
        nw_path_monitor_set_queue(gPathMonitor, gPathQueue);
        nw_path_monitor_start(gPathMonitor);
        if (gPathInitSem != nil) {
            dispatch_semaphore_wait(gPathInitSem, dispatch_time(DISPATCH_TIME_NOW, 250 * NSEC_PER_MSEC));
        }
    });
}

bool ldqDarwinIsNetworkPathMetered(void) {
    ldqEnsurePathMonitorStarted();
    return atomic_load(&gPathMetered) != 0;
}
