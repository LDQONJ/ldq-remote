#ifndef LDQ_MAC_VDD_H
#define LDQ_MAC_VDD_H

#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>

NS_ASSUME_NONNULL_BEGIN

/// Snapshot of the active mode and logical bounds for a macOS CGVirtualDisplay.
@interface LdqMacVDDModeSnapshot : NSObject
@property (nonatomic, readonly) CGDirectDisplayID displayID;
@property (nonatomic, readonly) CGRect boundsPts;
@property (nonatomic, readonly) NSUInteger logicalWidth;
@property (nonatomic, readonly) NSUInteger logicalHeight;
@property (nonatomic, readonly) NSUInteger pixelWidth;
@property (nonatomic, readonly) NSUInteger pixelHeight;
@property (nonatomic, readonly) double refreshRate;
@end

/// Saved origin for restoring physical displays when a virtual display session ends.
@interface LdqMacDisplayOriginEntry : NSObject
@property (nonatomic) CGDirectDisplayID displayID;
@property (nonatomic) int32_t x;
@property (nonatomic) int32_t y;
- (instancetype)initWithDisplayID:(CGDirectDisplayID)displayID x:(int32_t)x y:(int32_t)y;
@end

/// Usable desktop display mode metadata for a macOS physical or virtual display.
@interface LdqMacDisplayModeEntry : NSObject
@property (nonatomic, readonly) NSUInteger logicalWidth;
@property (nonatomic, readonly) NSUInteger logicalHeight;
@property (nonatomic, readonly) NSUInteger pixelWidth;
@property (nonatomic, readonly) NSUInteger pixelHeight;
@property (nonatomic, readonly) double refreshRate;
@property (nonatomic, readonly) BOOL isHiDPI;
@end

/// ARC Objective-C bridge managing CoreGraphics CGVirtualDisplay without header coupling.
@interface LdqMacVirtualDisplayBridge : NSObject

@property (nonatomic, readonly) CGDirectDisplayID displayID;
@property (nonatomic, readonly) BOOL isActive;

+ (BOOL)isRuntimeAvailable;

- (nullable instancetype)initWithName:(NSString *)name
                            vendorID:(uint32_t)vendorID
                           productID:(uint32_t)productID
                           serialNum:(uint32_t)serialNum
                       maxPixelWidth:(uint32_t)maxPixelWidth
                      maxPixelHeight:(uint32_t)maxPixelHeight
                  terminationHandler:(nullable void (^)(void))terminationHandler;

- (BOOL)applyLogicalWidth:(uint32_t)logicalWidth
            logicalHeight:(uint32_t)logicalHeight
              refreshRate:(double)refreshRate
                    hiDPI:(BOOL)hiDPI
             outSnapshot:(LdqMacVDDModeSnapshot *_Nullable *_Nullable)outSnapshot;

- (nullable LdqMacVDDModeSnapshot *)currentSnapshot;

- (void)invalidate;

+ (BOOL)applyDisplayOrigins:(NSArray<LdqMacDisplayOriginEntry *> *)entries;

+ (BOOL)isDisplayInMirrorSet:(CGDirectDisplayID)displayID;

+ (NSArray<LdqMacDisplayModeEntry *> *)usableModesForDisplay:(CGDirectDisplayID)displayID
    NS_SWIFT_NAME(usableModes(for:));

+ (nullable LdqMacDisplayModeEntry *)currentModeForDisplay:(CGDirectDisplayID)displayID
    NS_SWIFT_NAME(currentMode(for:));

+ (nullable NSString *)uuidStringForDisplay:(CGDirectDisplayID)displayID
    NS_SWIFT_NAME(uuidString(for:));

+ (BOOL)applyModeOnDisplay:(CGDirectDisplayID)displayID
              logicalWidth:(NSUInteger)logicalWidth
             logicalHeight:(NSUInteger)logicalHeight
                pixelWidth:(NSUInteger)pixelWidth
               pixelHeight:(NSUInteger)pixelHeight
               preferHiDPI:(BOOL)preferHiDPI
               refreshRate:(double)refreshRate
    NS_SWIFT_NAME(applyMode(onDisplay:logicalWidth:logicalHeight:pixelWidth:pixelHeight:preferHiDPI:refreshRate:));

@end

NS_ASSUME_NONNULL_END

#endif
