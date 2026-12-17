//go:build darwin

#ifndef LDQ_DRAG_GUARD_DARWIN_H
#define LDQ_DRAG_GUARD_DARWIN_H

#include <stdbool.h>

void ldqDarwinInstallWebViewDragGuard(void);
bool ldqDarwinPasteboardHasNonFileURLForTest(const char *urlString);

#endif
