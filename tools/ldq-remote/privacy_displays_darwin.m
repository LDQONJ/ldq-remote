//go:build darwin

#import <AppKit/AppKit.h>
#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>
#include <stdlib.h>
#include <string.h>
#include "privacy_displays_darwin.h"

static const uint32_t kLdqVirtualVendorID = 0x4C44;

char *ldqDarwinListPhysicalDisplaysJSON(void) {
    @autoreleasepool {
        uint32_t count = 0;
        if (CGGetActiveDisplayList(0, NULL, &count) != kCGErrorSuccess || count == 0) {
            return strdup("[]");
        }
        CGDirectDisplayID *ids = (CGDirectDisplayID *)calloc(count, sizeof(CGDirectDisplayID));
        if (!ids) {
            return strdup("[]");
        }
        if (CGGetActiveDisplayList(count, ids, &count) != kCGErrorSuccess) {
            free(ids);
            return strdup("[]");
        }
        NSMutableDictionary<NSNumber *, NSScreen *> *screenMap = [NSMutableDictionary dictionary];
        for (NSScreen *screen in [NSScreen screens]) {
            NSNumber *num = screen.deviceDescription[@"NSScreenNumber"];
            if (num) {
                screenMap[num] = screen;
            }
        }
        CGDirectDisplayID mainID = CGMainDisplayID();
        NSMutableArray<NSDictionary *> *items = [NSMutableArray array];
        int physIndex = 0;
        for (uint32_t i = 0; i < count; i++) {
            CGDirectDisplayID did = ids[i];
            if (did == 0 || CGDisplayVendorNumber(did) == kLdqVirtualVendorID) {
                continue;
            }
            physIndex++;
            CGRect bounds = CGDisplayBounds(did);
            BOOL builtin = CGDisplayIsBuiltin(did) != 0;
            NSScreen *scr = screenMap[@(did)];
            NSString *name = nil;
            double scale = 1.0;
            if (scr) {
                scale = scr.backingScaleFactor > 0 ? scr.backingScaleFactor : 1.0;
                if (@available(macOS 10.15, *)) {
                    name = scr.localizedName;
                }
            }
            if (!name || name.length == 0) {
                name = builtin ? @"内置显示器" : [NSString stringWithFormat:@"显示器 %d", physIndex];
            }
            int pixelW = (int)CGDisplayPixelsWide(did);
            int pixelH = (int)CGDisplayPixelsHigh(did);
            if (scr) {
                CGFloat pw = round(scr.frame.size.width * scale);
                CGFloat ph = round(scr.frame.size.height * scale);
                if (pw > 0 && ph > 0) {
                    pixelW = (int)pw;
                    pixelH = (int)ph;
                }
            }
            if (pixelW <= 0 || pixelH <= 0) {
                pixelW = (int)bounds.size.width;
                pixelH = (int)bounds.size.height;
            }
            BOOL isPrimary = (did == mainID);
            [items addObject:@{
                @"id": [NSString stringWithFormat:@"%u", (unsigned)did],
                @"name": name,
                @"width": @(pixelW),
                @"height": @(pixelH),
                @"posX": @((int)round(bounds.origin.x)),
                @"posY": @((int)round(bounds.origin.y)),
                @"scalePercent": @((int)round(scale * 100.0)),
                @"isPrimary": [NSNumber numberWithBool:isPrimary],
                @"isBuiltin": [NSNumber numberWithBool:builtin],
            }];
        }
        free(ids);
        NSError *err = nil;
        NSData *json = [NSJSONSerialization dataWithJSONObject:items options:0 error:&err];
        if (!json || err) {
            return strdup("[]");
        }
        NSString *str = [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding];
        return strdup(str ? str.UTF8String : "[]");
    }
}
