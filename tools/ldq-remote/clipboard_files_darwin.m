//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include <string.h>

#import "clipboard_files_darwin.h"

static uint8_t *ldqCopyNSData(NSData *data, size_t *outLen) {
    if (!data || data.length == 0 || data.length > (128 * 1024 * 1024)) {
        return NULL;
    }
    uint8_t *buf = (uint8_t *)malloc(data.length);
    if (!buf) {
        return NULL;
    }
    memcpy(buf, data.bytes, data.length);
    *outLen = data.length;
    return buf;
}

LdqDarwinClipboardResult ldqDarwinReadClipboardFilesOrImage(void) {
    LdqDarwinClipboardResult res;
    memset(&res, 0, sizeof(res));

    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) {
            return res;
        }

        // Priority 1: Finder / file URLs copied onto the pasteboard.
        NSArray<NSURL *> *urls = [pb readObjectsForClasses:@[[NSURL class]]
                                                   options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
        if (urls && urls.count > 0) {
            NSMutableArray<NSString *> *paths = [NSMutableArray arrayWithCapacity:urls.count];
            for (NSURL *url in urls) {
                if ([url isKindOfClass:[NSURL class]] && [url isFileURL] && url.path.length > 0) {
                    [paths addObject:url.path];
                }
            }
            if (paths.count > 0) {
                char **cPaths = (char **)calloc(paths.count, sizeof(char *));
                if (cPaths) {
                    int n = 0;
                    for (NSString *p in paths) {
                        const char *utf8 = [p UTF8String];
                        if (utf8 && utf8[0] != '\0') {
                            cPaths[n++] = strdup(utf8);
                        }
                    }
                    if (n > 0) {
                        res.kind = 1;
                        res.paths = cPaths;
                        res.path_count = n;
                        return res;
                    }
                    free(cPaths);
                }
            }
        }

        // Priority 2: Direct PNG bytes (preserves alpha without re-encoding).
        NSData *pngData = [pb dataForType:NSPasteboardTypePNG];
        if (pngData && pngData.length > 0) {
            size_t len = 0;
            uint8_t *buf = ldqCopyNSData(pngData, &len);
            if (buf) {
                res.kind = 2;
                res.png_data = buf;
                res.png_len = len;
                return res;
            }
        }

        // Priority 3: TIFF or NSImage fallback (screenshots, Preview, Safari copy image).
        NSData *tiffData = [pb dataForType:NSPasteboardTypeTIFF];
        if (!tiffData || tiffData.length == 0) {
            if ([NSImage canInitWithPasteboard:pb]) {
                NSImage *img = [[[NSImage alloc] initWithPasteboard:pb] autorelease];
                if (img) {
                    tiffData = [img TIFFRepresentation];
                }
            }
        }
        if (tiffData && tiffData.length > 0) {
            NSBitmapImageRep *rep = [NSBitmapImageRep imageRepWithData:tiffData];
            if (rep) {
                NSData *encoded = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                if (encoded && encoded.length > 0) {
                    size_t len = 0;
                    uint8_t *buf = ldqCopyNSData(encoded, &len);
                    if (buf) {
                        res.kind = 2;
                        res.png_data = buf;
                        res.png_len = len;
                        return res;
                    }
                }
            }
        }
    }

    return res;
}

void ldqDarwinFreeClipboardResult(LdqDarwinClipboardResult *res) {
    if (!res) return;
    if (res->paths) {
        for (int i = 0; i < res->path_count; i++) {
            free(res->paths[i]);
        }
        free(res->paths);
        res->paths = NULL;
        res->path_count = 0;
    }
    if (res->png_data) {
        free(res->png_data);
        res->png_data = NULL;
        res->png_len = 0;
    }
    res->kind = 0;
}
