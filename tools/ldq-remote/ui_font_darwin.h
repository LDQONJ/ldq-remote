#ifndef LDQ_UI_FONT_DARWIN_H
#define LDQ_UI_FONT_DARWIN_H

#include <stdint.h>

typedef struct {
    const char *family;
    const char *displayName;
} LdqDarwinFontItem;

int ldqListMacSystemFonts(LdqDarwinFontItem **outItems, int *outCount);
void ldqFreeMacSystemFonts(LdqDarwinFontItem *items, int count);

#endif
