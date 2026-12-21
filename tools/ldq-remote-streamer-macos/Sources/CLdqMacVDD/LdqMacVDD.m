#import "LdqMacVDD.h"

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <math.h>
#import <objc/runtime.h>

@protocol LdqCGVirtualDisplayDescProto <NSObject>
- (void)setVendorID:(uint32_t)v;
- (void)setProductID:(uint32_t)v;
- (void)setSerialNum:(uint32_t)v;
- (void)setName:(NSString *)name;
- (void)setMaxPixelsWide:(uint32_t)v;
- (void)setMaxPixelsHigh:(uint32_t)v;
- (void)setSizeInMillimeters:(CGSize)size;
- (void)setRedPrimary:(CGPoint)pt;
- (void)setGreenPrimary:(CGPoint)pt;
- (void)setBluePrimary:(CGPoint)pt;
- (void)setWhitePoint:(CGPoint)pt;
- (void)setQueue:(dispatch_queue_t)queue;
- (void)setTerminationHandler:(void (^)(id, id))handler;
@end

@protocol LdqCGVirtualDisplayModeProto <NSObject>
- (instancetype)initWithWidth:(uint32_t)width height:(uint32_t)height refreshRate:(double)refreshRate;
@end

@protocol LdqCGVirtualDisplaySettingsProto <NSObject>
- (void)setHiDPI:(uint32_t)hiDPI;
- (void)setModes:(NSArray *)modes;
@end

@protocol LdqCGVirtualDisplayProto <NSObject>
@property (readonly, nonatomic) CGDirectDisplayID displayID;
- (instancetype)initWithDescriptor:(id)descriptor;
- (BOOL)applySettings:(id)settings;
@end

@implementation LdqMacVDDModeSnapshot
- (instancetype)initWithDisplayID:(CGDirectDisplayID)displayID
                        boundsPts:(CGRect)boundsPts
                     logicalWidth:(NSUInteger)logicalWidth
                    logicalHeight:(NSUInteger)logicalHeight
                       pixelWidth:(NSUInteger)pixelWidth
                      pixelHeight:(NSUInteger)pixelHeight
                      refreshRate:(double)refreshRate {
    self = [super init];
    if (self) {
        _displayID = displayID;
        _boundsPts = boundsPts;
        _logicalWidth = logicalWidth;
        _logicalHeight = logicalHeight;
        _pixelWidth = pixelWidth;
        _pixelHeight = pixelHeight;
        _refreshRate = refreshRate;
    }
    return self;
}
@end

@implementation LdqMacDisplayOriginEntry
- (instancetype)initWithDisplayID:(CGDirectDisplayID)displayID x:(int32_t)x y:(int32_t)y {
    self = [super init];
    if (self) {
        _displayID = displayID;
        _x = x;
        _y = y;
    }
    return self;
}
@end

@interface LdqMacDisplayModeEntry ()
- (instancetype)initWithLogicalWidth:(NSUInteger)logicalWidth
                       logicalHeight:(NSUInteger)logicalHeight
                          pixelWidth:(NSUInteger)pixelWidth
                         pixelHeight:(NSUInteger)pixelHeight
                         refreshRate:(double)refreshRate;
@end

@implementation LdqMacDisplayModeEntry
- (instancetype)initWithLogicalWidth:(NSUInteger)logicalWidth
                       logicalHeight:(NSUInteger)logicalHeight
                          pixelWidth:(NSUInteger)pixelWidth
                         pixelHeight:(NSUInteger)pixelHeight
                         refreshRate:(double)refreshRate {
    self = [super init];
    if (self) {
        _logicalWidth = logicalWidth;
        _logicalHeight = logicalHeight;
        _pixelWidth = pixelWidth;
        _pixelHeight = pixelHeight;
        _refreshRate = refreshRate;
        _isHiDPI = (pixelWidth > logicalWidth && pixelHeight > logicalHeight);
    }
    return self;
}
@end

@interface LdqMacVirtualDisplayBridge ()
@property (nonatomic, strong, nullable) id<LdqCGVirtualDisplayProto> virtualDisplay;
@property (nonatomic, strong) dispatch_queue_t queue;
@property (nonatomic, copy, nullable) void (^terminationHandler)(void);
@property (nonatomic, assign) CGDirectDisplayID cachedDisplayID;
@end

@implementation LdqMacVirtualDisplayBridge

+ (BOOL)isRuntimeAvailable {
    return NSClassFromString(@"CGVirtualDisplay") != Nil
        && NSClassFromString(@"CGVirtualDisplayDescriptor") != Nil
        && NSClassFromString(@"CGVirtualDisplayMode") != Nil
        && NSClassFromString(@"CGVirtualDisplaySettings") != Nil;
}

- (CGDirectDisplayID)displayID {
    if (self.virtualDisplay) {
        return [self.virtualDisplay displayID];
    }
    return 0;
}

- (BOOL)isActive {
    CGDirectDisplayID did = [self displayID];
    return did != 0 && CGDisplayIsActive(did);
}

- (nullable instancetype)initWithName:(NSString *)name
                            vendorID:(uint32_t)vendorID
                           productID:(uint32_t)productID
                           serialNum:(uint32_t)serialNum
                       maxPixelWidth:(uint32_t)maxPixelWidth
                      maxPixelHeight:(uint32_t)maxPixelHeight
                  terminationHandler:(nullable void (^)(void))terminationHandler {
    if (![LdqMacVirtualDisplayBridge isRuntimeAvailable]) {
        return nil;
    }
    self = [super init];
    if (!self) {
        return nil;
    }

    _queue = dispatch_queue_create("com.ldq.mac.virtualdisplay", DISPATCH_QUEUE_SERIAL);
    _terminationHandler = [terminationHandler copy];

    Class descCls = NSClassFromString(@"CGVirtualDisplayDescriptor");
    Class dispCls = NSClassFromString(@"CGVirtualDisplay");
    id<LdqCGVirtualDisplayDescProto> desc = [[descCls alloc] init];
    if (!desc) {
        return nil;
    }

    [desc setVendorID:vendorID];
    [desc setProductID:productID];
    [desc setSerialNum:serialNum];
    [desc setName:name];
    [desc setMaxPixelsWide:maxPixelWidth];
    [desc setMaxPixelsHigh:maxPixelHeight];
    // Give realistic 24-inch millimeter dimensions so macOS font smoothing & CursorTracker behave naturally.
    [desc setSizeInMillimeters:CGSizeMake(530.0, 330.0)];
    [desc setRedPrimary:CGPointMake(0.64, 0.33)];
    [desc setGreenPrimary:CGPointMake(0.30, 0.60)];
    [desc setBluePrimary:CGPointMake(0.15, 0.06)];
    [desc setWhitePoint:CGPointMake(0.3127, 0.3290)];
    [desc setQueue:_queue];

    __weak __typeof__(self) weakSelf = self;
    [desc setTerminationHandler:^(id _disp, id _err) {
        void (^cb)(void) = weakSelf.terminationHandler;
        if (cb) {
            cb();
        }
    }];

    id<LdqCGVirtualDisplayProto> vd = [[dispCls alloc] initWithDescriptor:desc];
    if (!vd || [vd displayID] == 0) {
        return nil;
    }
    _virtualDisplay = vd;
    _cachedDisplayID = [vd displayID];
    return self;
}

- (void)dealloc {
    [self invalidate];
}

- (BOOL)applyLogicalWidth:(uint32_t)logicalWidth
            logicalHeight:(uint32_t)logicalHeight
              refreshRate:(double)refreshRate
                    hiDPI:(BOOL)hiDPI
             outSnapshot:(LdqMacVDDModeSnapshot *_Nullable *_Nullable)outSnapshot {
    id<LdqCGVirtualDisplayProto> vd = self.virtualDisplay;
    if (!vd) {
        return NO;
    }
    Class modeCls = NSClassFromString(@"CGVirtualDisplayMode");
    Class settingsCls = NSClassFromString(@"CGVirtualDisplaySettings");
    if (!modeCls || !settingsCls) {
        return NO;
    }

    double safeFPS = (refreshRate >= 15.0 && refreshRate <= 120.0) ? refreshRate : 60.0;
    id<LdqCGVirtualDisplayModeProto> primaryMode = [[modeCls alloc] initWithWidth:logicalWidth
                                                                           height:logicalHeight
                                                                      refreshRate:safeFPS];
    if (!primaryMode) {
        return NO;
    }

    id<LdqCGVirtualDisplaySettingsProto> settings = [[settingsCls alloc] init];
    if (!settings) {
        return NO;
    }
    [settings setHiDPI:(hiDPI ? 1U : 0U)];
    [settings setModes:@[ primaryMode ]];

    if (![vd applySettings:settings]) {
        return NO;
    }

    CGDirectDisplayID did = [vd displayID];
    if (did == 0) {
        return NO;
    }

    // Pump runloop briefly until WindowServer exposes the newly configured mode table.
    CFArrayRef modes = NULL;
    NSDictionary *opts = @{ (__bridge NSString *)kCGDisplayShowDuplicateLowResolutionModes: @YES };
    for (int attempt = 0; attempt < 25; attempt++) {
        CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.04, false);
        if (modes) {
            CFRelease(modes);
            modes = NULL;
        }
        modes = CGDisplayCopyAllDisplayModes(did, (__bridge CFDictionaryRef)opts);
        if (modes && CFArrayGetCount(modes) > 0 && CGDisplayIsActive(did)) {
            break;
        }
    }

    if (modes && CFArrayGetCount(modes) > 0) {
        CGDisplayModeRef best = NULL;
        double bestScore = 1e18;
        NSUInteger targetPixW = hiDPI ? (NSUInteger)logicalWidth * 2U : (NSUInteger)logicalWidth;
        NSUInteger targetPixH = hiDPI ? (NSUInteger)logicalHeight * 2U : (NSUInteger)logicalHeight;

        CFIndex count = CFArrayGetCount(modes);
        for (CFIndex idx = 0; idx < count; idx++) {
            CGDisplayModeRef m = (CGDisplayModeRef)CFArrayGetValueAtIndex(modes, idx);
            size_t mw = CGDisplayModeGetWidth(m);
            size_t mh = CGDisplayModeGetHeight(m);
            size_t pw = CGDisplayModeGetPixelWidth(m);
            size_t ph = CGDisplayModeGetPixelHeight(m);
            double mrr = CGDisplayModeGetRefreshRate(m);

            double score = fabs((double)mw - (double)logicalWidth) * 100.0
                         + fabs((double)mh - (double)logicalHeight) * 100.0
                         + fabs((double)pw - (double)targetPixW) * 10.0
                         + fabs((double)ph - (double)targetPixH) * 10.0
                         + fabs(mrr - safeFPS);
            if (mw == logicalWidth && mh == logicalHeight) {
                if (pw == targetPixW && ph == targetPixH) {
                    score -= 1000.0;
                } else if (hiDPI && pw > mw && ph > mh) {
                    score -= 500.0;
                }
            }
            if (score < bestScore) {
                bestScore = score;
                best = m;
            }
        }
        if (best) {
            CGDisplayConfigRef cfg = NULL;
            if (CGBeginDisplayConfiguration(&cfg) == kCGErrorSuccess && cfg) {
                CGConfigureDisplayWithDisplayMode(cfg, did, best, NULL);
                CGCompleteDisplayConfiguration(cfg, kCGConfigureForSession);
            }
            CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.08, false);
        }
    }
    if (modes) {
        CFRelease(modes);
    }

    if (outSnapshot) {
        *outSnapshot = [self currentSnapshot];
    }
    return YES;
}

- (nullable LdqMacVDDModeSnapshot *)currentSnapshot {
    CGDirectDisplayID did = [self displayID];
    if (did == 0 || !CGDisplayIsActive(did)) {
        return nil;
    }
    CGRect bounds = CGDisplayBounds(did);
    CGDisplayModeRef cur = CGDisplayCopyDisplayMode(did);
    NSUInteger lw = cur ? CGDisplayModeGetWidth(cur) : (NSUInteger)llround(bounds.size.width);
    NSUInteger lh = cur ? CGDisplayModeGetHeight(cur) : (NSUInteger)llround(bounds.size.height);
    NSUInteger pw = cur ? CGDisplayModeGetPixelWidth(cur) : lw;
    NSUInteger ph = cur ? CGDisplayModeGetPixelHeight(cur) : lh;
    double rr = cur ? CGDisplayModeGetRefreshRate(cur) : 60.0;
    if (cur) {
        CFRelease(cur);
    }
    return [[LdqMacVDDModeSnapshot alloc] initWithDisplayID:did
                                                  boundsPts:bounds
                                               logicalWidth:lw
                                              logicalHeight:lh
                                                 pixelWidth:pw
                                                pixelHeight:ph
                                                refreshRate:rr];
}

- (void)invalidate {
    CGDirectDisplayID oldID = self.cachedDisplayID;
    self.terminationHandler = nil;
    self.virtualDisplay = nil;
    self.cachedDisplayID = 0;

    if (oldID != 0) {
        for (int attempt = 0; attempt < 20; attempt++) {
            if (!CGDisplayIsActive(oldID) && !CGDisplayIsOnline(oldID)) {
                break;
            }
            CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.05, false);
        }
    }
}

+ (BOOL)isDisplayInMirrorSet:(CGDirectDisplayID)displayID {
    if (displayID == 0) {
        return NO;
    }
    return CGDisplayIsInMirrorSet(displayID) != 0;
}

+ (BOOL)applyDisplayOrigins:(NSArray<LdqMacDisplayOriginEntry *> *)entries {
    if (entries.count == 0) {
        return YES;
    }
    CGDisplayConfigRef cfg = NULL;
    if (CGBeginDisplayConfiguration(&cfg) != kCGErrorSuccess || !cfg) {
        return NO;
    }
    BOOL anyConfigured = NO;
    for (LdqMacDisplayOriginEntry *entry in entries) {
        if (entry.displayID == 0) {
            continue;
        }
        if (!CGDisplayIsOnline(entry.displayID) && !CGDisplayIsActive(entry.displayID)) {
            continue;
        }
        // Always disable implicit/cached display mirroring so virtual and physical displays
        // never show duplicated/scaled desktops that cross-react to pointer events.
        CGConfigureDisplayMirrorOfDisplay(cfg, entry.displayID, kCGNullDirectDisplay);
        CGConfigureDisplayOrigin(cfg, entry.displayID, entry.x, entry.y);
        anyConfigured = YES;
    }
    if (!anyConfigured) {
        CGCancelDisplayConfiguration(cfg);
        return NO;
    }
    CGError err = CGCompleteDisplayConfiguration(cfg, kCGConfigureForSession);
    if (err != kCGErrorSuccess) {
        CGCancelDisplayConfiguration(cfg);
        return NO;
    }
    CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.08, false);
    return YES;
}

+ (NSArray<LdqMacDisplayModeEntry *> *)usableModesForDisplay:(CGDirectDisplayID)displayID {
    if (displayID == 0 || (!CGDisplayIsOnline(displayID) && !CGDisplayIsActive(displayID))) {
        return @[];
    }
    NSDictionary *opts = @{ (__bridge NSString *)kCGDisplayShowDuplicateLowResolutionModes: @YES };
    CFArrayRef modes = CGDisplayCopyAllDisplayModes(displayID, (__bridge CFDictionaryRef)opts);
    if (!modes) {
        return @[];
    }
    NSMutableArray<LdqMacDisplayModeEntry *> *out = [NSMutableArray array];
    CFIndex count = CFArrayGetCount(modes);
    for (CFIndex i = 0; i < count; i++) {
        CGDisplayModeRef m = (CGDisplayModeRef)CFArrayGetValueAtIndex(modes, i);
        if (!m || !CGDisplayModeIsUsableForDesktopGUI(m)) {
            continue;
        }
        size_t lw = CGDisplayModeGetWidth(m);
        size_t lh = CGDisplayModeGetHeight(m);
        size_t pw = CGDisplayModeGetPixelWidth(m);
        size_t ph = CGDisplayModeGetPixelHeight(m);
        double rr = CGDisplayModeGetRefreshRate(m);
        if (lw < 320 || lh < 240 || pw < 320 || ph < 240) {
            continue;
        }
        LdqMacDisplayModeEntry *entry = [[LdqMacDisplayModeEntry alloc] initWithLogicalWidth:lw
                                                                               logicalHeight:lh
                                                                                  pixelWidth:pw
                                                                                 pixelHeight:ph
                                                                                 refreshRate:rr];
        [out addObject:entry];
    }
    CFRelease(modes);
    return out;
}

+ (nullable LdqMacDisplayModeEntry *)currentModeForDisplay:(CGDirectDisplayID)displayID {
    if (displayID == 0 || (!CGDisplayIsOnline(displayID) && !CGDisplayIsActive(displayID))) {
        return nil;
    }
    CGDisplayModeRef cur = CGDisplayCopyDisplayMode(displayID);
    if (!cur) {
        return nil;
    }
    LdqMacDisplayModeEntry *entry = [[LdqMacDisplayModeEntry alloc] initWithLogicalWidth:CGDisplayModeGetWidth(cur)
                                                                           logicalHeight:CGDisplayModeGetHeight(cur)
                                                                              pixelWidth:CGDisplayModeGetPixelWidth(cur)
                                                                             pixelHeight:CGDisplayModeGetPixelHeight(cur)
                                                                             refreshRate:CGDisplayModeGetRefreshRate(cur)];
    CFRelease(cur);
    return entry;
}

+ (nullable NSString *)uuidStringForDisplay:(CGDirectDisplayID)displayID {
    if (displayID == 0) {
        return nil;
    }
    CFUUIDRef uuid = CGDisplayCreateUUIDFromDisplayID(displayID);
    if (!uuid) {
        return nil;
    }
    CFStringRef cfStr = CFUUIDCreateString(kCFAllocatorDefault, uuid);
    CFRelease(uuid);
    if (!cfStr) {
        return nil;
    }
    NSString *result = (__bridge_transfer NSString *)cfStr;
    return result.length > 0 ? result : nil;
}

+ (BOOL)applyModeOnDisplay:(CGDirectDisplayID)displayID
              logicalWidth:(NSUInteger)logicalWidth
             logicalHeight:(NSUInteger)logicalHeight
                pixelWidth:(NSUInteger)pixelWidth
               pixelHeight:(NSUInteger)pixelHeight
               preferHiDPI:(BOOL)preferHiDPI
               refreshRate:(double)refreshRate {
    if (displayID == 0 || (!CGDisplayIsOnline(displayID) && !CGDisplayIsActive(displayID))) {
        return NO;
    }
    NSDictionary *opts = @{ (__bridge NSString *)kCGDisplayShowDuplicateLowResolutionModes: @YES };
    CFArrayRef modes = CGDisplayCopyAllDisplayModes(displayID, (__bridge CFDictionaryRef)opts);
    if (!modes) {
        return NO;
    }
    CGDisplayModeRef best = NULL;
    double bestScore = 1e18;
    double safeRR = (refreshRate > 1.0) ? refreshRate : 60.0;
    CFIndex count = CFArrayGetCount(modes);
    for (CFIndex i = 0; i < count; i++) {
        CGDisplayModeRef m = (CGDisplayModeRef)CFArrayGetValueAtIndex(modes, i);
        if (!m || !CGDisplayModeIsUsableForDesktopGUI(m)) {
            continue;
        }
        size_t lw = CGDisplayModeGetWidth(m);
        size_t lh = CGDisplayModeGetHeight(m);
        size_t pw = CGDisplayModeGetPixelWidth(m);
        size_t ph = CGDisplayModeGetPixelHeight(m);
        double rr = CGDisplayModeGetRefreshRate(m);
        BOOL isHi = (pw > lw && ph > lh);

        double score = 0.0;
        if (logicalWidth > 0 && logicalHeight > 0) {
            score += fabs((double)lw - (double)logicalWidth) * 100.0
                   + fabs((double)lh - (double)logicalHeight) * 100.0;
        }
        if (pixelWidth > 0 && pixelHeight > 0) {
            score += fabs((double)pw - (double)pixelWidth) * 20.0
                   + fabs((double)ph - (double)pixelHeight) * 20.0;
        }
        if (preferHiDPI != isHi) {
            score += 450.0;
        }
        if (rr > 1.0) {
            score += fabs(rr - safeRR) * 2.0;
        }
        if (logicalWidth > 0 && logicalHeight > 0 && lw == logicalWidth && lh == logicalHeight) {
            if (pixelWidth > 0 && pixelHeight > 0 && pw == pixelWidth && ph == pixelHeight) {
                score -= 2000.0;
            } else if (preferHiDPI == isHi) {
                score -= 1000.0;
            }
        }
        if (score < bestScore) {
            bestScore = score;
            best = m;
        }
    }
    if (!best) {
        CFRelease(modes);
        return NO;
    }

    CGDisplayModeRef cur = CGDisplayCopyDisplayMode(displayID);
    BOOL alreadySame = NO;
    if (cur) {
        alreadySame = (CGDisplayModeGetWidth(cur) == CGDisplayModeGetWidth(best) &&
                       CGDisplayModeGetHeight(cur) == CGDisplayModeGetHeight(best) &&
                       CGDisplayModeGetPixelWidth(cur) == CGDisplayModeGetPixelWidth(best) &&
                       CGDisplayModeGetPixelHeight(cur) == CGDisplayModeGetPixelHeight(best) &&
                       fabs(CGDisplayModeGetRefreshRate(cur) - CGDisplayModeGetRefreshRate(best)) < 1.0);
        CFRelease(cur);
    }
    if (alreadySame) {
        CFRelease(modes);
        return YES;
    }

    CGDisplayConfigRef cfg = NULL;
    if (CGBeginDisplayConfiguration(&cfg) != kCGErrorSuccess || !cfg) {
        CFRelease(modes);
        return NO;
    }
    CGConfigureDisplayWithDisplayMode(cfg, displayID, best, NULL);
    CGError err = CGCompleteDisplayConfiguration(cfg, kCGConfigureForSession);
    CFRelease(modes);
    if (err != kCGErrorSuccess) {
        CGCancelDisplayConfiguration(cfg);
        return NO;
    }
    CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.08, false);
    return YES;
}

@end
