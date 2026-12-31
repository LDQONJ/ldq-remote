//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <UserNotifications/UserNotifications.h>
#import <objc/runtime.h>
#include <math.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

#import "tray_bridge_darwin.h"

extern void ldqTrayDispatchAction(int actionCode, int arg);
extern void ldqTrayDispatchOpenFiles(const char *joinedPaths);

typedef struct {
    BOOL online;
    BOOL serviceInstalled;
    BOOL serviceRunning;
    BOOL hostRunning;
    BOOL remoteControlled;
    BOOL activeViewer;
    BOOL windowVisible;
    BOOL desktopAutostart;
    BOOL serviceAutostart;
    NSString *statusLabel;
    NSString *tooltip;
} LdqCachedTrayState;

@interface LdqMacTrayTarget : NSObject <NSMenuDelegate, UNUserNotificationCenterDelegate>
@end

static NSStatusItem *gStatusItem = nil;
static NSMenu *gStatusMenu = nil;
static NSImage *gTemplateIcon = nil;
static LdqMacTrayTarget *gMenuTarget = nil;
static LdqCachedTrayState gCachedState;
static BOOL gBridgeActive = NO;
static BOOL gDesiredHidden = NO;
static BOOL gWindowCloseHooked = NO;
static BOOL gAppReopenHooked = NO;
static BOOL gAppOpenFilesHooked = NO;
static BOOL gAppleEventReopenHooked = NO;
static id gLaunchObserver = nil;
static IMP gOrigWindowShouldClose = NULL;
static IMP gOrigAppShouldHandleReopen = NULL;
static NSInteger gTrayDragToken = 0;
static pthread_mutex_t gGeomMu = PTHREAD_MUTEX_INITIALIZER;
static LdqDarwinWindowGeom gCachedWindowGeom;
static LdqDarwinWindowGeom gPendingRestoreGeom;
static BOOL gHasPendingRestore = NO;
static BOOL gPendingRestoreHasSaved = NO;
static BOOL gPendingRestoreApplyMax = NO;
static BOOL gWindowGeomRestored = NO;
static BOOL gWindowGeomObserved = NO;
static NSRect gLastNormalFrame = {{0, 0}, {0, 0}};
static NSWindow *gObservedWindow = nil;
static id gGeomMoveObserver = nil;
static id gGeomResizeObserver = nil;
static id gGeomWillCloseObserver = nil;

static void ldqCaptureWindowGeomOnMain(NSWindow *win) {
    if (!win) {
        return;
    }
    BOOL isFS = ([win styleMask] & NSWindowStyleMaskFullScreen) != 0;
    BOOL isZoomed = !isFS && [win isZoomed];
    BOOL isMini = [win isMiniaturized];
    if (!isFS && !isZoomed && !isMini) {
        NSRect f = [win frame];
        if (f.size.width >= 200.0 && f.size.height >= 200.0) {
            gLastNormalFrame = f;
        }
    }
    NSRect ref = gLastNormalFrame;
    if (ref.size.width < 200.0 || ref.size.height < 200.0) {
        return;
    }
    pthread_mutex_lock(&gGeomMu);
    gCachedWindowGeom.valid = true;
    gCachedWindowGeom.width = (int)llround(ref.size.width);
    gCachedWindowGeom.height = (int)llround(ref.size.height);
    gCachedWindowGeom.maximized = isZoomed ? true : false;
    gCachedWindowGeom.hasPos = (isfinite(ref.origin.x) && isfinite(NSMaxY(ref))) ? true : false;
    gCachedWindowGeom.x = (int)llround(ref.origin.x);
    gCachedWindowGeom.y = (int)llround(NSMaxY(ref));
    pthread_mutex_unlock(&gGeomMu);
}

static void ldqApplyPendingRestoreOnMain(NSWindow *win) {
    if (!win) {
        return;
    }
    BOOL shouldApply = NO;
    BOOL hasSaved = NO;
    BOOL applyMax = NO;
    LdqDarwinWindowGeom geom;
    memset(&geom, 0, sizeof(geom));

    pthread_mutex_lock(&gGeomMu);
    if (gHasPendingRestore && !gWindowGeomRestored) {
        shouldApply = YES;
        hasSaved = gPendingRestoreHasSaved;
        applyMax = gPendingRestoreApplyMax;
        geom = gPendingRestoreGeom;
        gWindowGeomRestored = YES;
        gHasPendingRestore = NO;
    }
    pthread_mutex_unlock(&gGeomMu);

    if (!shouldApply) {
        return;
    }
    if (hasSaved) {
        NSRect curFrame = [win frame];
        double desiredW = geom.width >= 840 ? (double)geom.width : (double)curFrame.size.width;
        double desiredH = geom.height >= 560 ? (double)geom.height : (double)curFrame.size.height;
        if (geom.hasPos && [[NSScreen screens] count] > 0) {
            double proposedY = (double)geom.y - desiredH;
            double cx = (double)geom.x + desiredW * 0.5;
            double cy = proposedY + desiredH * 0.5;
            NSRect bestVF = [[[NSScreen screens] objectAtIndex:0] visibleFrame];
            double bestArea = -1.0;
            double bestDistSq = HUGE_VAL;
            for (NSScreen *scr in [NSScreen screens]) {
                NSRect vf = [scr visibleFrame];
                double ix0 = fmax((double)geom.x, (double)NSMinX(vf));
                double iy0 = fmax(proposedY, (double)NSMinY(vf));
                double ix1 = fmin((double)geom.x + desiredW, (double)NSMaxX(vf));
                double iy1 = fmin(proposedY + desiredH, (double)NSMaxY(vf));
                double area = fmax(0.0, ix1 - ix0) * fmax(0.0, iy1 - iy0);
                double clx = fmin(fmax(cx, (double)NSMinX(vf)), (double)NSMaxX(vf));
                double cly = fmin(fmax(cy, (double)NSMinY(vf)), (double)NSMaxY(vf));
                double dx = cx - clx;
                double dy = cy - cly;
                double distSq = dx * dx + dy * dy;
                if (area > bestArea + 0.5 || (fabs(area - bestArea) <= 0.5 && distSq < bestDistSq)) {
                    bestArea = area;
                    bestDistSq = distSq;
                    bestVF = vf;
                }
            }
            double safeW = fmin(fmax(840.0, desiredW), fmax(840.0, (double)bestVF.size.width));
            double safeH = fmin(fmax(560.0, desiredH), fmax(560.0, (double)bestVF.size.height));
            double maxX = fmax((double)NSMinX(bestVF), (double)NSMaxX(bestVF) - safeW);
            double maxY = fmax((double)NSMinY(bestVF), (double)NSMaxY(bestVF) - safeH);
            double clampedX = round(fmin(fmax((double)geom.x, (double)NSMinX(bestVF)), maxX));
            double clampedY = round(fmin(fmax(proposedY, (double)NSMinY(bestVF)), maxY));
            [win setFrame:NSMakeRect(clampedX, clampedY, round(safeW), round(safeH)) display:NO];
        }
        gLastNormalFrame = [win frame];
        ldqCaptureWindowGeomOnMain(win);
        if (applyMax && geom.maximized && ![win isZoomed]) {
            [win zoom:nil];
            ldqCaptureWindowGeomOnMain(win);
        }
    } else {
        gLastNormalFrame = [win frame];
        ldqCaptureWindowGeomOnMain(win);
    }
}

static void ldqEnsureWindowGeomObserversOnMain(NSWindow *win) {
    if (!win) {
        return;
    }
    if (gWindowGeomObserved && gObservedWindow == win) {
        return;
    }
    NSNotificationCenter *nc = [NSNotificationCenter defaultCenter];
    if (gGeomMoveObserver) { [nc removeObserver:gGeomMoveObserver]; [gGeomMoveObserver release]; gGeomMoveObserver = nil; }
    if (gGeomResizeObserver) { [nc removeObserver:gGeomResizeObserver]; [gGeomResizeObserver release]; gGeomResizeObserver = nil; }
    if (gGeomWillCloseObserver) { [nc removeObserver:gGeomWillCloseObserver]; [gGeomWillCloseObserver release]; gGeomWillCloseObserver = nil; }
    gObservedWindow = win;
    gWindowGeomObserved = YES;
    gGeomMoveObserver = [[nc addObserverForName:NSWindowDidMoveNotification
                                         object:win
                                          queue:[NSOperationQueue mainQueue]
                                     usingBlock:^(NSNotification *note) {
        NSWindow *w = (NSWindow *)[note object];
        ldqCaptureWindowGeomOnMain(w);
    }] retain];
    gGeomResizeObserver = [[nc addObserverForName:NSWindowDidResizeNotification
                                           object:win
                                            queue:[NSOperationQueue mainQueue]
                                       usingBlock:^(NSNotification *note) {
        NSWindow *w = (NSWindow *)[note object];
        ldqCaptureWindowGeomOnMain(w);
    }] retain];
    gGeomWillCloseObserver = [[nc addObserverForName:NSWindowWillCloseNotification
                                              object:win
                                               queue:[NSOperationQueue mainQueue]
                                          usingBlock:^(NSNotification *note) {
        NSWindow *w = (NSWindow *)[note object];
        ldqCaptureWindowGeomOnMain(w);
    }] retain];
}

static NSWindow *ldqFindWailsMainWindow(void) {
    if (!NSApp) {
        return nil;
    }
    Class wailsCls = NSClassFromString(@"WailsWindow");
    NSWindow *mw = [NSApp mainWindow];
    if (mw && (!wailsCls || [mw isKindOfClass:wailsCls])) {
        return mw;
    }
    for (NSWindow *w in [NSApp windows]) {
        if (wailsCls && [w isKindOfClass:wailsCls]) {
            return w;
        }
    }
    return nil;
}

static void ldqApplyHiddenAccessoryOnMain(void) {
    NSWindow *win = ldqFindWailsMainWindow();
    if (win) {
        ldqCaptureWindowGeomOnMain(win);
        [win orderOut:nil];
    }
    if (NSApp && [NSApp activationPolicy] != NSApplicationActivationPolicyAccessory) {
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
    }
}

static void ldqApplyShownRegularOnMain(void) {
    if (!NSApp) {
        return;
    }
    if ([NSApp activationPolicy] != NSApplicationActivationPolicyRegular) {
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
    }
    NSWindow *win = ldqFindWailsMainWindow();
    if (win) {
        if ([win isMiniaturized]) {
            [win deminiaturize:nil];
        }
        [win makeKeyAndOrderFront:nil];
        [win orderFrontRegardless];
    }
    [NSApp unhide:nil];
    if (@available(macOS 14.0, *)) {
        [NSApp activate];
    } else {
        [NSApp activateIgnoringOtherApps:YES];
    }
}

static BOOL ldqHookedWindowShouldClose(id self, SEL _cmd, id sender) {
    if (gBridgeActive) {
        gDesiredHidden = YES;
        gCachedState.windowVisible = NO;
        ldqApplyHiddenAccessoryOnMain();
        ldqTrayDispatchAction(LDQ_TRAY_ACT_CLOSE_TO_TRAY, 0);
        return NO;
    }
    if (gOrigWindowShouldClose) {
        typedef BOOL (*CloseIMP)(id, SEL, id);
        return ((CloseIMP)gOrigWindowShouldClose)(self, _cmd, sender);
    }
    return YES;
}

static BOOL ldqHookedAppShouldHandleReopen(id self, SEL _cmd, NSApplication *sender, BOOL flag) {
    if (gBridgeActive) {
        gDesiredHidden = NO;
        gCachedState.windowVisible = YES;
        ldqApplyShownRegularOnMain();
        ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
        return YES;
    }
    if (gOrigAppShouldHandleReopen) {
        typedef BOOL (*ReopenIMP)(id, SEL, id, BOOL);
        return ((ReopenIMP)gOrigAppShouldHandleReopen)(self, _cmd, sender, flag);
    }
    return YES;
}

static void ldqDispatchOpenFileArray(NSArray<NSString *> *paths) {
    if (!gBridgeActive) {
        return;
    }
    NSMutableArray<NSString *> *valid = [NSMutableArray arrayWithCapacity:[paths count]];
    for (id item in paths) {
        if ([item isKindOfClass:[NSString class]]) {
            NSString *p = (NSString *)item;
            if ([p length] > 0) {
                [valid addObject:p];
            }
        }
    }
    if ([valid count] > 0) {
        NSString *joined = [valid componentsJoinedByString:@"\n"];
        const char *utf8 = [joined UTF8String];
        if (utf8 && utf8[0] != '\0') {
            ldqTrayDispatchOpenFiles(utf8);
            return;
        }
    }
    ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
}

static void ldqHookedAppOpenFiles(id self, SEL _cmd, NSApplication *sender, NSArray<NSString *> *filenames) {
    (void)self;
    (void)_cmd;
    if (gBridgeActive) {
        gDesiredHidden = NO;
        gCachedState.windowVisible = YES;
        ldqApplyShownRegularOnMain();
        ldqDispatchOpenFileArray(filenames);
    }
    if (sender) {
        [sender replyToOpenOrPrint:NSApplicationDelegateReplySuccess];
    }
}

static BOOL ldqHookedAppOpenFile(id self, SEL _cmd, NSApplication *sender, NSString *filename) {
    (void)self;
    (void)_cmd;
    (void)sender;
    if (gBridgeActive) {
        gDesiredHidden = NO;
        gCachedState.windowVisible = YES;
        ldqApplyShownRegularOnMain();
        ldqDispatchOpenFileArray(filename ? @[ filename ] : nil);
        return YES;
    }
    return NO;
}

static void ldqEnsureCocoaLifecycleHooks(void) {
    if (!NSApp) {
        return;
    }
    NSWindow *hookWin = ldqFindWailsMainWindow();
    if (hookWin) {
        ldqApplyPendingRestoreOnMain(hookWin);
        ldqEnsureWindowGeomObserversOnMain(hookWin);
    }
    if (!gWindowCloseHooked) {
        NSWindow *win = ldqFindWailsMainWindow();
        id winDelegate = win ? [win delegate] : nil;
        if (winDelegate) {
            Class cls = [winDelegate class];
            SEL sel = @selector(windowShouldClose:);
            Method m = class_getInstanceMethod(cls, sel);
            if (m) {
                gOrigWindowShouldClose = method_setImplementation(m, (IMP)ldqHookedWindowShouldClose);
            } else {
                class_addMethod(cls, sel, (IMP)ldqHookedWindowShouldClose, "B@:@");
            }
            gWindowCloseHooked = YES;
        }
    }
    if (!gAppReopenHooked) {
        id appDelegate = [NSApp delegate];
        if (appDelegate) {
            Class cls = [appDelegate class];
            SEL sel = @selector(applicationShouldHandleReopen:hasVisibleWindows:);
            Method m = class_getInstanceMethod(cls, sel);
            if (m) {
                gOrigAppShouldHandleReopen = method_setImplementation(m, (IMP)ldqHookedAppShouldHandleReopen);
            } else {
                class_addMethod(cls, sel, (IMP)ldqHookedAppShouldHandleReopen, "B@:@B");
                // Invalidate NSApplication's cached delegate selector flags so reopen calls take effect.
                [appDelegate retain];
                [NSApp setDelegate:nil];
                [NSApp setDelegate:appDelegate];
                [appDelegate release];
            }
            gAppReopenHooked = YES;
        }
    }
    if (!gAppOpenFilesHooked) {
        id appDelegate = [NSApp delegate];
        if (appDelegate) {
            Class cls = [appDelegate class];
            SEL openFilesSel = @selector(application:openFiles:);
            if (!class_getInstanceMethod(cls, openFilesSel)) {
                class_addMethod(cls, openFilesSel, (IMP)ldqHookedAppOpenFiles, "v@:@@");
            } else {
                method_setImplementation(class_getInstanceMethod(cls, openFilesSel), (IMP)ldqHookedAppOpenFiles);
            }
            SEL openFileSel = @selector(application:openFile:);
            if (!class_getInstanceMethod(cls, openFileSel)) {
                class_addMethod(cls, openFileSel, (IMP)ldqHookedAppOpenFile, "B@:@@");
            } else {
                method_setImplementation(class_getInstanceMethod(cls, openFileSel), (IMP)ldqHookedAppOpenFile);
            }
            [appDelegate retain];
            [NSApp setDelegate:nil];
            [NSApp setDelegate:appDelegate];
            [appDelegate release];
            gAppOpenFilesHooked = YES;
        }
    }
    if (!gAppleEventReopenHooked && gMenuTarget) {
        [[NSAppleEventManager sharedAppleEventManager]
            setEventHandler:gMenuTarget
                andSelector:@selector(handleReopenAppleEvent:withReplyEvent:)
              forEventClass:kCoreEventClass
                 andEventID:kAEReopenApplication];
        gAppleEventReopenHooked = YES;
    }
}

static NSMenuItem *ldqMakeItem(NSString *title, SEL action, NSInteger tag, int arg, BOOL enabled, BOOL checked) {
    NSMenuItem *item = [[[NSMenuItem alloc] initWithTitle:(title ?: @"") action:(enabled ? action : nil) keyEquivalent:@""] autorelease];
    [item setTarget:(enabled ? gMenuTarget : nil)];
    [item setTag:tag];
    [item setRepresentedObject:@(arg)];
    [item setEnabled:enabled];
    if (checked) {
        [item setState:NSControlStateValueOn];
    }
    return item;
}

static void ldqRebuildTrayMenuLockedOnMain(void) {
    if (!gStatusMenu || !gMenuTarget) {
        return;
    }
    [gStatusMenu removeAllItems];

    if (gCachedState.activeViewer) {
        [gStatusMenu addItem:ldqMakeItem(@"置前当前远控窗口", @selector(onMenuItemClick:), LDQ_TRAY_ACT_FOCUS_VIEWER, 0, YES, NO)];
    }
    if (gCachedState.windowVisible) {
        [gStatusMenu addItem:ldqMakeItem(@"置前 LDQ远程控制台", @selector(onMenuItemClick:), LDQ_TRAY_ACT_OPEN, 0, YES, NO)];
        [gStatusMenu addItem:ldqMakeItem(@"隐藏窗口到菜单栏", @selector(onMenuItemClick:), LDQ_TRAY_ACT_HIDE, 0, YES, NO)];
    } else {
        [gStatusMenu addItem:ldqMakeItem(@"打开 LDQ远程控制台", @selector(onMenuItemClick:), LDQ_TRAY_ACT_OPEN, 0, YES, NO)];
    }

    NSString *statusLine = (gCachedState.statusLabel && [gCachedState.statusLabel length] > 0)
        ? gCachedState.statusLabel
        : @"状态：检测中...";
    NSString *prefix = gCachedState.online ? @"● " : @"○ ";
    [gStatusMenu addItem:ldqMakeItem([prefix stringByAppendingString:statusLine], nil, 0, 0, NO, NO)];
    if (gCachedState.remoteControlled) {
        [gStatusMenu addItem:ldqMakeItem(@"● 正在被远程控制", nil, 0, 0, NO, NO)];
    }

    [gStatusMenu addItem:[NSMenuItem separatorItem]];

    if (gCachedState.serviceInstalled) {
        if (gCachedState.serviceRunning) {
            [gStatusMenu addItem:ldqMakeItem(@"停止后台被控服务", @selector(onMenuItemClick:), LDQ_TRAY_ACT_STOP_SERVICE, 0, YES, NO)];
            [gStatusMenu addItem:ldqMakeItem(@"重启后台被控服务", @selector(onMenuItemClick:), LDQ_TRAY_ACT_RESTART_HOST, 0, YES, NO)];
        } else {
            [gStatusMenu addItem:ldqMakeItem(@"启动后台被控服务", @selector(onMenuItemClick:), LDQ_TRAY_ACT_START_SERVICE, 0, YES, NO)];
        }
    } else {
        [gStatusMenu addItem:ldqMakeItem(@"配置并启用本机被控服务...", @selector(onMenuItemClick:), LDQ_TRAY_ACT_CONFIG_SERVICE, 0, YES, NO)];
    }

    [gStatusMenu addItem:[NSMenuItem separatorItem]];

    [gStatusMenu addItem:ldqMakeItem(
        @"控制台开机自启（后台托盘）",
        @selector(onMenuItemClick:),
        LDQ_TRAY_ACT_TOGGLE_DESKTOP_AUTOSTART,
        gCachedState.desktopAutostart ? 0 : 1,
        YES,
        gCachedState.desktopAutostart
    )];

    if (gCachedState.serviceInstalled) {
        [gStatusMenu addItem:ldqMakeItem(
            @"后台服务开机自启",
            @selector(onMenuItemClick:),
            LDQ_TRAY_ACT_TOGGLE_SERVICE_AUTOSTART,
            gCachedState.serviceAutostart ? 0 : 1,
            YES,
            gCachedState.serviceAutostart
        )];
    }

    [gStatusMenu addItem:[NSMenuItem separatorItem]];
    [gStatusMenu addItem:ldqMakeItem(@"打开服务日志目录", @selector(onMenuItemClick:), LDQ_TRAY_ACT_OPEN_LOGS, 0, YES, NO)];
    [gStatusMenu addItem:[NSMenuItem separatorItem]];
    [gStatusMenu addItem:ldqMakeItem(@"退出控制台（保留后台服务）", @selector(onMenuItemClick:), LDQ_TRAY_ACT_QUIT, 0, YES, NO)];
    if (gCachedState.serviceInstalled && gCachedState.serviceRunning) {
        [gStatusMenu addItem:ldqMakeItem(@"彻底退出（停止后台服务）", @selector(onMenuItemClick:), LDQ_TRAY_ACT_QUIT_ALL, 0, YES, NO)];
    }
}

static BOOL ldqPasteboardHasFileURLs(id<NSDraggingInfo> sender) {
    if (!sender) {
        return NO;
    }
    NSPasteboard *pb = [sender draggingPasteboard];
    if (!pb) {
        return NO;
    }
    return [pb canReadObjectForClasses:@[[NSURL class]]
                               options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
}

@interface LdqDragMethodDonor : NSStatusBarButton <NSDraggingDestination>
@end

@implementation LdqDragMethodDonor

- (NSDragOperation)draggingEntered:(id<NSDraggingInfo>)sender {
    if (!gBridgeActive || !ldqPasteboardHasFileURLs(sender)) {
        return NSDragOperationNone;
    }
    NSInteger token = ++gTrayDragToken;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(150 * NSEC_PER_MSEC)), dispatch_get_main_queue(), ^{
        @autoreleasepool {
            if (!gBridgeActive || gTrayDragToken != token) {
                return;
            }
            gDesiredHidden = NO;
            gCachedState.windowVisible = YES;
            ldqApplyShownRegularOnMain();
            ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
        }
    });
    return NSDragOperationCopy;
}

- (NSDragOperation)draggingUpdated:(id<NSDraggingInfo>)sender {
    if (!gBridgeActive || !ldqPasteboardHasFileURLs(sender)) {
        return NSDragOperationNone;
    }
    return NSDragOperationCopy;
}

- (void)draggingExited:(id<NSDraggingInfo>)sender {
    (void)sender;
    gTrayDragToken++;
}

- (BOOL)performDragOperation:(id<NSDraggingInfo>)sender {
    (void)sender;
    gTrayDragToken++;
    if (gBridgeActive) {
        gDesiredHidden = NO;
        gCachedState.windowVisible = YES;
        ldqApplyShownRegularOnMain();
        ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
    }
    return NO;
}

@end

static void ldqCopyDonorMethod(Class dstCls, Class donorCls, SEL sel) {
    Method m = class_getInstanceMethod(donorCls, sel);
    if (!m) {
        return;
    }
    class_addMethod(dstCls, sel, method_getImplementation(m), method_getTypeEncoding(m));
}

static void ldqEnsureStatusButtonDragTarget(NSStatusBarButton *btn) {
    if (!btn) {
        return;
    }
    static Class dragBtnCls = Nil;
    if (!dragBtnCls) {
        Class baseCls = [btn class];
        dragBtnCls = objc_lookUpClass("LdqDragStatusBarButton");
        if (!dragBtnCls) {
            dragBtnCls = objc_allocateClassPair(baseCls, "LdqDragStatusBarButton", 0);
            if (dragBtnCls) {
                Class donorCls = [LdqDragMethodDonor class];
                ldqCopyDonorMethod(dragBtnCls, donorCls, @selector(draggingEntered:));
                ldqCopyDonorMethod(dragBtnCls, donorCls, @selector(draggingUpdated:));
                ldqCopyDonorMethod(dragBtnCls, donorCls, @selector(draggingExited:));
                ldqCopyDonorMethod(dragBtnCls, donorCls, @selector(performDragOperation:));
                objc_registerClassPair(dragBtnCls);
            }
        }
    }
    if (dragBtnCls && ![btn isKindOfClass:dragBtnCls]) {
        object_setClass(btn, dragBtnCls);
    }
    [btn registerForDraggedTypes:@[NSPasteboardTypeFileURL]];
}

static void ldqSyncStatusItemAppearanceOnMain(void) {
    if (!gStatusItem) {
        return;
    }
    NSStatusBarButton *btn = [gStatusItem button];
    if (btn) {
        ldqEnsureStatusButtonDragTarget(btn);
        if (gTemplateIcon) {
            [btn setImage:gTemplateIcon];
            [btn setTitle:@""];
        } else {
            [btn setTitle:@"LDQ"];
        }
        [btn setAppearsDisabled:!gCachedState.online];
        NSString *tip = (gCachedState.tooltip && [gCachedState.tooltip length] > 0)
            ? gCachedState.tooltip
            : @"LDQ远程";
        [btn setToolTip:tip];
    }
    ldqRebuildTrayMenuLockedOnMain();
}

@implementation LdqMacTrayTarget

- (void)onMenuItemClick:(id)sender {
    if (![sender isKindOfClass:[NSMenuItem class]]) {
        return;
    }
    NSMenuItem *item = (NSMenuItem *)sender;
    NSInteger act = [item tag];
    int arg = 0;
    if ([[item representedObject] respondsToSelector:@selector(intValue)]) {
        arg = [[item representedObject] intValue];
    }
    if (act == LDQ_TRAY_ACT_OPEN || act == LDQ_TRAY_ACT_CONFIG_SERVICE) {
        gDesiredHidden = NO;
        gCachedState.windowVisible = YES;
        ldqApplyShownRegularOnMain();
    } else if (act == LDQ_TRAY_ACT_HIDE) {
        gDesiredHidden = YES;
        gCachedState.windowVisible = NO;
        ldqApplyHiddenAccessoryOnMain();
    }
    ldqTrayDispatchAction((int)act, arg);
}

- (void)menuWillOpen:(NSMenu *)menu {
    (void)menu;
    ldqEnsureCocoaLifecycleHooks();
    NSWindow *win = ldqFindWailsMainWindow();
    if (win) {
        gCachedState.windowVisible = [win isVisible] && !gDesiredHidden;
    }
    ldqRebuildTrayMenuLockedOnMain();
}

- (void)handleReopenAppleEvent:(NSAppleEventDescriptor *)event withReplyEvent:(NSAppleEventDescriptor *)reply {
    (void)event;
    (void)reply;
    if (!gBridgeActive) {
        return;
    }
    gDesiredHidden = NO;
    gCachedState.windowVisible = YES;
    ldqApplyShownRegularOnMain();
    ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
       willPresentNotification:(UNNotification *)notification
         withCompletionHandler:(void (^)(UNNotificationPresentationOptions options))completionHandler {
    (void)center;
    (void)notification;
    if (completionHandler) {
        if (@available(macOS 11.0, *)) {
            completionHandler(UNNotificationPresentationOptionBanner | UNNotificationPresentationOptionSound | UNNotificationPresentationOptionList);
        } else {
            completionHandler(UNNotificationPresentationOptionSound);
        }
    }
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)center
didReceiveNotificationResponse:(UNNotificationResponse *)response
         withCompletionHandler:(void (^)(void))completionHandler {
    (void)center;
    (void)response;
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            if (gBridgeActive) {
                gDesiredHidden = NO;
                gCachedState.windowVisible = YES;
                ldqApplyShownRegularOnMain();
                ldqTrayDispatchAction(LDQ_TRAY_ACT_OPEN, 0);
            }
        }
    });
    if (completionHandler) {
        completionHandler();
    }
}

@end

static BOOL ldqCanUseUserNotificationCenter(void) {
    NSBundle *bundle = [NSBundle mainBundle];
    if (!bundle) {
        return NO;
    }
    NSString *bundleID = [bundle bundleIdentifier];
    if (!bundleID || [bundleID length] == 0) {
        return NO;
    }
    NSString *ext = [[[bundle bundleURL] pathExtension] lowercaseString];
    return [ext isEqualToString:@"app"];
}

static void ldqPostUNNotificationNow(UNUserNotificationCenter *center, NSString *title, NSString *body) {
    UNMutableNotificationContent *content = [[UNMutableNotificationContent alloc] init];
    [content setTitle:(title && [title length] > 0) ? title : @"LDQ远程"];
    if (body && [body length] > 0) {
        [content setBody:body];
    }
    [content setSound:[UNNotificationSound defaultSound]];
    NSString *reqID = @"ldq-remote-controlled";
    UNNotificationRequest *req = [UNNotificationRequest requestWithIdentifier:reqID
                                                                      content:content
                                                                      trigger:nil];
    [center addNotificationRequest:req withCompletionHandler:^(NSError * _Nullable error) {
        if (error) {
            fprintf(stderr, "[notify] macOS post notification failed: %s\n",
                [[error localizedDescription] UTF8String]);
        }
    }];
    [content release];
}

static NSString *ldqCopyNSStringFromUTF8(const char *s) {
    if (!s || !s[0]) {
        return @"";
    }
    NSString *ns = [NSString stringWithUTF8String:s];
    return ns ? [ns copy] : @"";
}

void ldqDarwinTrayInit(const void *icon1xPNG, size_t icon1xLen, const void *icon2xPNG, size_t icon2xLen) {
    NSData *data1x = (icon1xPNG && icon1xLen > 0) ? [[NSData alloc] initWithBytes:icon1xPNG length:icon1xLen] : nil;
    NSData *data2x = (icon2xPNG && icon2xLen > 0) ? [[NSData alloc] initWithBytes:icon2xPNG length:icon2xLen] : nil;
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gBridgeActive = YES;
            if (!gMenuTarget) {
                gMenuTarget = [[LdqMacTrayTarget alloc] init];
            }
            if (ldqCanUseUserNotificationCenter()) {
                @try {
                    UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
                    [center setDelegate:gMenuTarget];
                    [center requestAuthorizationWithOptions:(UNAuthorizationOptionAlert | UNAuthorizationOptionSound)
                                          completionHandler:^(BOOL granted, NSError * _Nullable error) {
                        (void)granted;
                        if (error) {
                            fprintf(stderr, "[notify] macOS notification auth error: %s\n",
                                [[error localizedDescription] UTF8String]);
                        }
                    }];
                } @catch (NSException *ex) {
                    fprintf(stderr, "[notify] macOS notification init skipped: %s\n", [[ex reason] UTF8String]);
                }
            }
            if (!gStatusMenu) {
                gStatusMenu = [[NSMenu alloc] initWithTitle:@"LDQ远程"];
                [gStatusMenu setAutoenablesItems:NO];
                [gStatusMenu setDelegate:gMenuTarget];
            }
            if (data1x || data2x) {
                NSImage *img = [[NSImage alloc] initWithSize:NSMakeSize(18.0, 18.0)];
                if (data1x) {
                    NSBitmapImageRep *rep1x = [NSBitmapImageRep imageRepWithData:data1x];
                    if (rep1x) {
                        [rep1x setSize:NSMakeSize(18.0, 18.0)];
                        [img addRepresentation:rep1x];
                    }
                }
                if (data2x) {
                    NSBitmapImageRep *rep2x = [NSBitmapImageRep imageRepWithData:data2x];
                    if (rep2x) {
                        [rep2x setSize:NSMakeSize(18.0, 18.0)];
                        [img addRepresentation:rep2x];
                    }
                }
                if ([[img representations] count] > 0) {
                    [img setTemplate:YES];
                    [gTemplateIcon release];
                    gTemplateIcon = img;
                } else {
                    [img release];
                }
            }
            if (!gStatusItem) {
                gStatusItem = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength] retain];
                [gStatusItem setAutosaveName:@"LDQRemoteStatusItem"];
                [gStatusItem setMenu:gStatusMenu];
                ldqEnsureStatusButtonDragTarget([gStatusItem button]);
            }
            if (!gLaunchObserver) {
                gLaunchObserver = [[[NSNotificationCenter defaultCenter]
                    addObserverForName:NSApplicationDidFinishLaunchingNotification
                                object:nil
                                 queue:[NSOperationQueue mainQueue]
                            usingBlock:^(NSNotification *note) {
                                (void)note;
                                ldqEnsureCocoaLifecycleHooks();
                                if (gDesiredHidden) {
                                    ldqApplyHiddenAccessoryOnMain();
                                }
                            }] retain];
            }
            gCachedState.windowVisible = !gDesiredHidden;
            ldqEnsureCocoaLifecycleHooks();
            if (gDesiredHidden) {
                ldqApplyHiddenAccessoryOnMain();
            }
            ldqSyncStatusItemAppearanceOnMain();
            fprintf(stderr, "[tray] macOS status item ready: visible=%d desiredHidden=%d closeHooked=%d reopenHooked=%d\n",
                gStatusItem ? (int)[gStatusItem isVisible] : 0,
                gDesiredHidden ? 1 : 0,
                gWindowCloseHooked ? 1 : 0,
                gAppReopenHooked ? 1 : 0);
            fflush(stderr);
            [data1x release];
            [data2x release];
        }
    });
}

void ldqDarwinTrayUpdateState(LdqDarwinTrayState st) {
    NSString *labelCopy = ldqCopyNSStringFromUTF8(st.statusLabel);
    NSString *tipCopy = ldqCopyNSStringFromUTF8(st.tooltip);
    BOOL online = st.online ? YES : NO;
    BOOL svcInst = st.serviceInstalled ? YES : NO;
    BOOL svcRun = st.serviceRunning ? YES : NO;
    BOOL hostRun = st.hostRunning ? YES : NO;
    BOOL remoteCtrl = st.remoteControlled ? YES : NO;
    BOOL activeViewer = st.activeViewer ? YES : NO;
    BOOL winVis = st.windowVisible ? YES : NO;
    BOOL deskAuto = st.desktopAutostart ? YES : NO;
    BOOL svcAuto = st.serviceAutostart ? YES : NO;

    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gCachedState.online = online;
            gCachedState.serviceInstalled = svcInst;
            gCachedState.serviceRunning = svcRun;
            gCachedState.hostRunning = hostRun;
            gCachedState.remoteControlled = remoteCtrl;
            gCachedState.activeViewer = activeViewer;
            gCachedState.windowVisible = winVis;
            gCachedState.desktopAutostart = deskAuto;
            gCachedState.serviceAutostart = svcAuto;
            [gCachedState.statusLabel release];
            gCachedState.statusLabel = labelCopy;
            [gCachedState.tooltip release];
            gCachedState.tooltip = tipCopy;
            ldqEnsureCocoaLifecycleHooks();
            ldqSyncStatusItemAppearanceOnMain();
        }
    });
}

void ldqDarwinShowNotification(const char *title, const char *body) {
    NSString *titleCopy = ldqCopyNSStringFromUTF8(title);
    NSString *bodyCopy = ldqCopyNSStringFromUTF8(body);
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            if (!ldqCanUseUserNotificationCenter()) {
                [titleCopy release];
                [bodyCopy release];
                return;
            }
            @try {
                UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
                if (gMenuTarget) {
                    [center setDelegate:gMenuTarget];
                }
                [center getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings * _Nonnull settings) {
                    UNAuthorizationStatus auth = [settings authorizationStatus];
                    if (auth == UNAuthorizationStatusDenied) {
                        return;
                    }
                    if (auth == UNAuthorizationStatusNotDetermined) {
                        [center requestAuthorizationWithOptions:(UNAuthorizationOptionAlert | UNAuthorizationOptionSound)
                                              completionHandler:^(BOOL granted, NSError * _Nullable error) {
                            (void)error;
                            if (granted) {
                                ldqPostUNNotificationNow(center, titleCopy, bodyCopy);
                            }
                        }];
                        return;
                    }
                    ldqPostUNNotificationNow(center, titleCopy, bodyCopy);
                }];
            } @catch (NSException *ex) {
                fprintf(stderr, "[notify] macOS notification exception: %s\n", [[ex reason] UTF8String]);
            }
            [titleCopy release];
            [bodyCopy release];
        }
    });
}

void ldqDarwinClearNotification(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            if (!ldqCanUseUserNotificationCenter()) {
                return;
            }
            @try {
                UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
                NSArray<NSString *> *ids = @[@"ldq-remote-controlled"];
                [center removeDeliveredNotificationsWithIdentifiers:ids];
                [center removePendingNotificationRequestsWithIdentifiers:ids];
            } @catch (NSException *ex) {
                (void)ex;
            }
        }
    });
}

void ldqDarwinTrayClose(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gBridgeActive = NO;
            gTrayDragToken++;
            if (ldqCanUseUserNotificationCenter()) {
                @try {
                    UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
                    if ([center delegate] == gMenuTarget) {
                        [center setDelegate:nil];
                    }
                } @catch (NSException *ex) {
                    (void)ex;
                }
            }
            if (gLaunchObserver) {
                [[NSNotificationCenter defaultCenter] removeObserver:gLaunchObserver];
                [gLaunchObserver release];
                gLaunchObserver = nil;
            }
            if (gGeomMoveObserver) {
                [[NSNotificationCenter defaultCenter] removeObserver:gGeomMoveObserver];
                [gGeomMoveObserver release];
                gGeomMoveObserver = nil;
            }
            if (gGeomResizeObserver) {
                [[NSNotificationCenter defaultCenter] removeObserver:gGeomResizeObserver];
                [gGeomResizeObserver release];
                gGeomResizeObserver = nil;
            }
            if (gGeomWillCloseObserver) {
                [[NSNotificationCenter defaultCenter] removeObserver:gGeomWillCloseObserver];
                [gGeomWillCloseObserver release];
                gGeomWillCloseObserver = nil;
            }
            gObservedWindow = nil;
            gWindowGeomObserved = NO;
            if (gStatusItem) {
                [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
                [gStatusItem release];
                gStatusItem = nil;
            }
            if (gAppleEventReopenHooked) {
                [[NSAppleEventManager sharedAppleEventManager]
                    removeEventHandlerForEventClass:kCoreEventClass
                                         andEventID:kAEReopenApplication];
                gAppleEventReopenHooked = NO;
            }
            [gStatusMenu setDelegate:nil];
            [gStatusMenu release];
            gStatusMenu = nil;
            [gMenuTarget release];
            gMenuTarget = nil;
            [gTemplateIcon release];
            gTemplateIcon = nil;
            [gCachedState.statusLabel release];
            gCachedState.statusLabel = nil;
            [gCachedState.tooltip release];
            gCachedState.tooltip = nil;
        }
    });
}

void ldqDarwinHideToTray(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gDesiredHidden = YES;
            gCachedState.windowVisible = NO;
            ldqEnsureCocoaLifecycleHooks();
            ldqApplyHiddenAccessoryOnMain();
            ldqRebuildTrayMenuLockedOnMain();
        }
    });
}

void ldqDarwinShowMainWindow(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gDesiredHidden = NO;
            gCachedState.windowVisible = YES;
            ldqEnsureCocoaLifecycleHooks();
            ldqApplyShownRegularOnMain();
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(80 * NSEC_PER_MSEC)), dispatch_get_main_queue(), ^{
                @autoreleasepool {
                    if (!gDesiredHidden) {
                        ldqApplyShownRegularOnMain();
                    }
                }
            });
            ldqRebuildTrayMenuLockedOnMain();
        }
    });
}

void ldqDarwinInitWindowVisibility(bool startMinimized) {
    BOOL hidden = startMinimized ? YES : NO;
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            gDesiredHidden = hidden;
            gCachedState.windowVisible = !hidden;
            ldqEnsureCocoaLifecycleHooks();
            if (hidden) {
                ldqApplyHiddenAccessoryOnMain();
            }
        }
    });
}

void ldqDarwinRestoreWindowGeometry(LdqDarwinWindowGeom geom, bool hasSaved, bool applyMaximize) {
    pthread_mutex_lock(&gGeomMu);
    if (!gWindowGeomRestored) {
        gPendingRestoreGeom = geom;
        gPendingRestoreHasSaved = hasSaved ? YES : NO;
        gPendingRestoreApplyMax = applyMaximize ? YES : NO;
        gHasPendingRestore = YES;
    }
    pthread_mutex_unlock(&gGeomMu);
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            NSWindow *win = ldqFindWailsMainWindow();
            if (win) {
                ldqApplyPendingRestoreOnMain(win);
                ldqEnsureWindowGeomObserversOnMain(win);
            }
        }
    });
}

bool ldqDarwinGetWindowGeometry(LdqDarwinWindowGeom *outGeom) {
    if (!outGeom) {
        return false;
    }
    pthread_mutex_lock(&gGeomMu);
    *outGeom = gCachedWindowGeom;
    bool ok = gCachedWindowGeom.valid;
    pthread_mutex_unlock(&gGeomMu);
    return ok;
}
