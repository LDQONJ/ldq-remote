#ifndef LDQ_CLIPBOARD_FILES_DARWIN_H
#define LDQ_CLIPBOARD_FILES_DARWIN_H

#include <stddef.h>
#include <stdint.h>

typedef struct {
    int kind; /* 0 = empty, 1 = files, 2 = image */
    char **paths;
    int path_count;
    uint8_t *png_data;
    size_t png_len;
} LdqDarwinClipboardResult;

LdqDarwinClipboardResult ldqDarwinReadClipboardFilesOrImage(void);
void ldqDarwinFreeClipboardResult(LdqDarwinClipboardResult *res);

#endif
