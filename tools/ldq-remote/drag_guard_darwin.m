//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#include <stdbool.h>

#import "drag_guard_darwin.h"

static IMP gOrigWailsPerformDragOp = NULL;

static BOOL ldqPasteboardHasNonFileURL(NSPasteboard *pboard) {
    if (!pboard) {
        return NO;
    }
    NSArray<NSURL *> *urls = [pboard readObjectsForClasses:@[[NSURL class]] options:@{}];
    for (NSURL *url in urls) {
        if (![url isKindOfClass:[NSURL class]] || ![url isFileURL]) {
            return YES;
        }
    }
    return NO;
}

static BOOL ldqSafePerformDragOperation(id self, SEL _cmd, id<NSDraggingInfo> sender) {
    @autoreleasepool {
        NSPasteboard *pboard = sender ? [sender draggingPasteboard] : nil;
        if (ldqPasteboardHasNonFileURL(pboard)) {
            return NO;
        }
        if (gOrigWailsPerformDragOp) {
            typedef BOOL (*OrigFn)(id, SEL, id<NSDraggingInfo>);
            return ((OrigFn)gOrigWailsPerformDragOp)(self, _cmd, sender);
        }
        return NO;
    }
}

void ldqDarwinInstallWebViewDragGuard(void) {
    @autoreleasepool {
        static dispatch_once_t onceToken;
        dispatch_once(&onceToken, ^{
            Class cls = objc_getClass("WailsWebView");
            if (!cls) {
                return;
            }
            SEL sel = @selector(performDragOperation:);
            Method m = class_getInstanceMethod(cls, sel);
            if (!m) {
                return;
            }
            gOrigWailsPerformDragOp = method_setImplementation(m, (IMP)ldqSafePerformDragOperation);
        });
    }
}

bool ldqDarwinPasteboardHasNonFileURLForTest(const char *urlString) {
    @autoreleasepool {
        NSPasteboard *pboard = [NSPasteboard pasteboardWithUniqueName];
        @try {
            if (urlString && urlString[0]) {
                NSString *raw = [NSString stringWithUTF8String:urlString];
                NSURL *url = raw ? [NSURL URLWithString:raw] : nil;
                if (url) {
                    [pboard writeObjects:@[url]];
                }
            }
            return ldqPasteboardHasNonFileURL(pboard) ? true : false;
        } @finally {
            [pboard releaseGlobally];
        }
    }
}
