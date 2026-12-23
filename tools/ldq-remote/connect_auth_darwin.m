#import "connect_auth_darwin.h"

#import <Foundation/Foundation.h>
#import <LocalAuthentication/LocalAuthentication.h>
#import <string.h>

static void ldq_copy_err(char* buf, int bufLen, NSString* msg) {
    if (!buf || bufLen <= 0) return;
    if (!msg || [msg length] == 0) {
        buf[0] = '\0';
        return;
    }
    const char* utf8 = [msg UTF8String];
    if (!utf8) {
        buf[0] = '\0';
        return;
    }
    strncpy(buf, utf8, (size_t)(bufLen - 1));
    buf[bufLen - 1] = '\0';
}

int ldq_darwin_authenticate_owner(const char* reason, char* errBuf, int errBufLen) {
    @autoreleasepool {
        LAContext* context = [[LAContext alloc] init];
        NSError* evalErr = nil;
        LAPolicy policy = LAPolicyDeviceOwnerAuthentication;
        if (![context canEvaluatePolicy:policy error:&evalErr]) {
            ldq_copy_err(errBuf, errBufLen, evalErr.localizedDescription);
            return 2;
        }

        NSString* localizedReason = reason && reason[0] != '\0'
            ? [NSString stringWithUTF8String:reason]
            : @"验证身份以继续操作";

        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        __block int status = 3;
        __block NSString* outErrMsg = nil;

        [context evaluatePolicy:policy
                localizedReason:localizedReason
                          reply:^(BOOL success, NSError* error) {
            if (success) {
                status = 0;
            } else if (error != nil &&
                       (error.code == LAErrorUserCancel ||
                        error.code == LAErrorSystemCancel ||
                        error.code == LAErrorAppCancel)) {
                status = 1;
            } else if (error != nil &&
                       (error.code == LAErrorPasscodeNotSet ||
                        error.code == LAErrorBiometryNotAvailable)) {
                status = 2;
                outErrMsg = error.localizedDescription;
            } else {
                status = 3;
                outErrMsg = error.localizedDescription;
            }
            dispatch_semaphore_signal(sem);
        }];

        dispatch_semaphore_wait(sem, DISPATCH_TIME_FOREVER);
        if (outErrMsg != nil) {
            ldq_copy_err(errBuf, errBufLen, outErrMsg);
        }
        return status;
    }
}
