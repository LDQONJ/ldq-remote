//go:build darwin

#ifndef LDQ_TRAY_BRIDGE_DARWIN_H
#define LDQ_TRAY_BRIDGE_DARWIN_H

#include <stdbool.h>
#include <stddef.h>

enum {
    LDQ_TRAY_ACT_OPEN = 1,
    LDQ_TRAY_ACT_HIDE = 2,
    LDQ_TRAY_ACT_CLOSE_TO_TRAY = 3,
    LDQ_TRAY_ACT_START_SERVICE = 4,
    LDQ_TRAY_ACT_STOP_SERVICE = 5,
    LDQ_TRAY_ACT_RESTART_HOST = 6,
    LDQ_TRAY_ACT_CONFIG_SERVICE = 7,
    LDQ_TRAY_ACT_TOGGLE_DESKTOP_AUTOSTART = 8,
    LDQ_TRAY_ACT_TOGGLE_SERVICE_AUTOSTART = 9,
    LDQ_TRAY_ACT_OPEN_LOGS = 10,
    LDQ_TRAY_ACT_QUIT = 11,
    LDQ_TRAY_ACT_QUIT_ALL = 12,
    LDQ_TRAY_ACT_FOCUS_VIEWER = 13
};

typedef struct {
    bool online;
    bool serviceInstalled;
    bool serviceRunning;
    bool hostRunning;
    bool remoteControlled;
    bool activeViewer;
    bool windowVisible;
    bool desktopAutostart;
    bool serviceAutostart;
    const char *statusLabel;
    const char *tooltip;
} LdqDarwinTrayState;

typedef struct {
    bool valid;
    int width;
    int height;
    bool maximized;
    bool hasPos;
    int x;
    int y;
} LdqDarwinWindowGeom;

void ldqDarwinTrayInit(const void *icon1xPNG, size_t icon1xLen, const void *icon2xPNG, size_t icon2xLen);
void ldqDarwinTrayUpdateState(LdqDarwinTrayState st);
void ldqDarwinShowNotification(const char *title, const char *body);
void ldqDarwinClearNotification(void);
void ldqDarwinTrayClose(void);
void ldqDarwinHideToTray(void);
void ldqDarwinShowMainWindow(void);
void ldqDarwinInitWindowVisibility(bool startMinimized);
void ldqDarwinRestoreWindowGeometry(LdqDarwinWindowGeom geom, bool hasSaved, bool applyMaximize);
bool ldqDarwinGetWindowGeometry(LdqDarwinWindowGeom *outGeom);

#endif
