//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#include <stdlib.h>
#include <string.h>

#import "file_icons_darwin.h"

int ldqExtractMacFileIconPNG(
    const char *path,
    const char *ext,
    int isDir,
    int isDrive,
    int isLocal,
    int sizePx,
    uint8_t **outBuf,
    int *outLen
) {
    if (!outBuf || !outLen || sizePx <= 0 || sizePx > 256) {
        return 0;
    }
    *outBuf = NULL;
    *outLen = 0;

    @autoreleasepool {
        NSWorkspace *ws = [NSWorkspace sharedWorkspace];
        NSFileManager *fm = [NSFileManager defaultManager];

        NSString *nsPath = (path && path[0] != '\0') ? [NSString stringWithUTF8String:path] : @"";
        NSString *nsExt = (ext && ext[0] != '\0') ? [NSString stringWithUTF8String:ext] : @"";
        if ([nsExt hasPrefix:@"."]) {
            nsExt = [nsExt substringFromIndex:1];
        }

        NSImage *icon = nil;
        if (isDrive) {
            if (isLocal && nsPath.length > 0 && [fm fileExistsAtPath:nsPath]) {
                icon = [ws iconForFile:nsPath];
            }
            if (!icon) {
                if (@available(macOS 11.0, *)) {
                    icon = [ws iconForContentType:UTTypeVolume];
                }
            }
            if (!icon) {
                icon = [ws iconForFile:@"/"];
            }
        } else if (isDir) {
            if (isLocal && nsPath.length > 0 && [fm fileExistsAtPath:nsPath]) {
                icon = [ws iconForFile:nsPath];
            }
            if (!icon) {
                if (@available(macOS 11.0, *)) {
                    icon = [ws iconForContentType:UTTypeFolder];
                }
            }
            if (!icon) {
                icon = [ws iconForFile:@"/System"];
            }
        } else {
            if (isLocal && nsPath.length > 0 && [fm fileExistsAtPath:nsPath]) {
                icon = [ws iconForFile:nsPath];
            }
            if (!icon && nsExt.length > 0) {
                if (@available(macOS 11.0, *)) {
                    UTType *ut = [UTType typeWithFilenameExtension:nsExt];
                    if (ut) {
                        icon = [ws iconForContentType:ut];
                    }
                }
                if (!icon) {
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                    icon = [ws iconForFileType:nsExt];
#pragma clang diagnostic pop
                }
            }
            if (!icon) {
                if (@available(macOS 11.0, *)) {
                    icon = [ws iconForContentType:UTTypeData];
                }
            }
        }

        if (!icon) {
            return 0;
        }

        NSBitmapImageRep *rep = [[NSBitmapImageRep alloc]
            initWithBitmapDataPlanes:NULL
                          pixelsWide:sizePx
                          pixelsHigh:sizePx
                       bitsPerSample:8
                     samplesPerPixel:4
                            hasAlpha:YES
                            isPlanar:NO
                      colorSpaceName:NSCalibratedRGBColorSpace
                         bytesPerRow:0
                        bitsPerPixel:0];
        if (!rep) {
            return 0;
        }
        [rep setSize:NSMakeSize((CGFloat)sizePx, (CGFloat)sizePx)];

        NSGraphicsContext *ctx = [NSGraphicsContext graphicsContextWithBitmapImageRep:rep];
        if (!ctx) {
#if !__has_feature(objc_arc)
            [rep release];
#endif
            return 0;
        }

        [NSGraphicsContext saveGraphicsState];
        [NSGraphicsContext setCurrentContext:ctx];
        [ctx setImageInterpolation:NSImageInterpolationHigh];
        [[NSColor clearColor] set];
        NSRectFill(NSMakeRect(0, 0, (CGFloat)sizePx, (CGFloat)sizePx));
        [icon drawInRect:NSMakeRect(0, 0, (CGFloat)sizePx, (CGFloat)sizePx)
                fromRect:NSZeroRect
               operation:NSCompositingOperationSourceOver
                fraction:1.0];
        [NSGraphicsContext restoreGraphicsState];

        NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
#if !__has_feature(objc_arc)
        [rep release];
#endif
        if (!png || png.length == 0 || png.length > (2 * 1024 * 1024)) {
            return 0;
        }

        uint8_t *copy = (uint8_t *)malloc((size_t)png.length);
        if (!copy) {
            return 0;
        }
        memcpy(copy, png.bytes, (size_t)png.length);
        *outBuf = copy;
        *outLen = (int)png.length;
        return 1;
    }
}
