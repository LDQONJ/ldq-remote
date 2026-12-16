//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include <string.h>

#import "ui_font_darwin.h"

static char *ldqDupUTF8(NSString *s) {
    if (!s) {
        s = @"";
    }
    const char *utf8 = [s UTF8String];
    if (!utf8) {
        utf8 = "";
    }
    size_t len = strlen(utf8);
    char *copy = (char *)malloc(len + 1);
    if (!copy) {
        return NULL;
    }
    memcpy(copy, utf8, len + 1);
    return copy;
}

int ldqListMacSystemFonts(LdqDarwinFontItem **outItems, int *outCount) {
    if (!outItems || !outCount) {
        return 0;
    }
    *outItems = NULL;
    *outCount = 0;

    @autoreleasepool {
        NSFontManager *fm = [NSFontManager sharedFontManager];
        NSArray<NSString *> *families = [fm availableFontFamilies];
        if (!families || families.count == 0) {
            return 1;
        }
        LdqDarwinFontItem *items = (LdqDarwinFontItem *)calloc(families.count, sizeof(LdqDarwinFontItem));
        if (!items) {
            return 0;
        }
        int written = 0;
        for (NSString *family in families) {
            if (!family || family.length == 0) {
                continue;
            }
            if ([family hasPrefix:@"."]) {
                continue;
            }
            NSString *localized = [fm localizedNameForFamily:family face:nil];
            if (!localized || localized.length == 0) {
                localized = family;
            }
            char *cf = ldqDupUTF8(family);
            char *cd = ldqDupUTF8(localized);
            if (!cf || !cd) {
                free(cf);
                free(cd);
                continue;
            }
            items[written].family = cf;
            items[written].displayName = cd;
            written++;
        }
        *outItems = items;
        *outCount = written;
        return 1;
    }
}

void ldqFreeMacSystemFonts(LdqDarwinFontItem *items, int count) {
    if (!items) {
        return;
    }
    for (int i = 0; i < count; i++) {
        free((void *)items[i].family);
        free((void *)items[i].displayName);
    }
    free(items);
}
