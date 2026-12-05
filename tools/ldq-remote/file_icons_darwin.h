#ifndef LDQ_FILE_ICONS_DARWIN_H
#define LDQ_FILE_ICONS_DARWIN_H

#include <stdint.h>

int ldqExtractMacFileIconPNG(
    const char *path,
    const char *ext,
    int isDir,
    int isDrive,
    int isLocal,
    int sizePx,
    uint8_t **outBuf,
    int *outLen
);

#endif
