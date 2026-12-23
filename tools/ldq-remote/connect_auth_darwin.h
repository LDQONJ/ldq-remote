#ifndef LDQ_CONNECT_AUTH_DARWIN_H
#define LDQ_CONNECT_AUTH_DARWIN_H

#ifdef __cplusplus
extern "C" {
#endif

// Return codes:
// 0 = verified
// 1 = canceled
// 2 = unavailable (no passcode/biometry configured)
// 3 = failed / error (message written to errBuf)
int ldq_darwin_authenticate_owner(const char* reason, char* errBuf, int errBufLen);

#ifdef __cplusplus
}
#endif

#endif
