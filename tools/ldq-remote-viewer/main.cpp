#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <imm.h>
#include <msctf.h>
#include <mmdeviceapi.h>
#include <audiopolicy.h>
#include <shellapi.h>

#include <algorithm>
#include <cmath>
#include <cstring>
#include <iostream>
#include <memory>
#include <mutex>
#include <string>

#include "direct_stream_host.hpp"
#include "hud_overlay.hpp"
#include "rdp_ax_host.hpp"
#include "shortcut_interceptor.hpp"
#include "viewer_log.hpp"
#include "viewer_protocol.hpp"
#include "window_prefs.hpp"

using namespace ldq_viewer;

namespace {

constexpr UINT kMsgCtrlUpdate = WM_APP + 10;
constexpr UINT kMsgHookScanCode = WM_APP + 11;
constexpr UINT kMsgToggleFullscreen = WM_APP + 12;
constexpr UINT kMsgOpenHudPanel = WM_APP + 13;
constexpr UINT kMsgResyncIntercept = WM_APP + 14;
constexpr UINT kMsgStreamEvent = WM_APP + 15;
constexpr UINT kMsgToggleTempIntercept = WM_APP + 16;
constexpr UINT_PTR kTimerResizeDebounce = 1;
constexpr UINT_PTR kTimerPostLoginSync = 2;
constexpr UINT_PTR kTimerFocusGuard = 3;
constexpr UINT_PTR kTimerRdpAutoRecover = 4;
constexpr UINT_PTR kTimerResizeNoticeClear = 5;
constexpr UINT_PTR kTimerStreamAutoRecover = 6;

struct StreamUiEvent {
  enum class Kind { CONNECTED, RESIZING, HOST_UPDATING, AWAITING_CONSENT, SESSION_ENDED, DISCONNECTED, FATAL_ERROR, STATS, DISPLAY_LIST, ENCODER_LIST } kind = Kind::STATS;
  int width = 0;
  int height = 0;
  int captureW = 0;
  int captureH = 0;
  bool discreteResolution = false;
  double fps = 0.0;
  double rxMbps = 0.0;
  int64_t retransTotal = -1;
  std::string codecTag;
  std::string message;
  std::string reason;
  std::string by;
  stream::HostDisplayList displayList;
  stream::HostEncoderList encoderList;
};

using SetDpiAwarenessCtxFn = BOOL(WINAPI*)(HANDLE);
using DwmSetWindowAttrFn = HRESULT(WINAPI*)(HWND, DWORD, LPCVOID, DWORD);
using ChangeWindowMsgFilterExFn = BOOL(WINAPI*)(HWND, UINT, DWORD, void*);

void enableWindowFileDrop(HWND hwnd) {
  if (!hwnd) return;
  DragAcceptFiles(hwnd, TRUE);
  HMODULE u32 = GetModuleHandleW(L"user32.dll");
  if (!u32) return;
  auto fn = reinterpret_cast<ChangeWindowMsgFilterExFn>(GetProcAddress(u32, "ChangeWindowMessageFilterEx"));
  if (fn) {
    constexpr DWORD kMsgFltAllow = 1;
    constexpr UINT kWmCopyGlobalData = 0x0049;
    fn(hwnd, WM_DROPFILES, kMsgFltAllow, nullptr);
    fn(hwnd, WM_COPYDATA, kMsgFltAllow, nullptr);
    fn(hwnd, kWmCopyGlobalData, kMsgFltAllow, nullptr);
  }
}

void enablePerMonitorDpiAwareness() {
  HMODULE u32 = GetModuleHandleW(L"user32.dll");
  if (!u32) return;
  auto fn = reinterpret_cast<SetDpiAwarenessCtxFn>(GetProcAddress(u32, "SetProcessDpiAwarenessContext"));
  if (fn) {
    // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
    fn(reinterpret_cast<HANDLE>(static_cast<intptr_t>(-4)));
  }
}

void applyViewerWindowTheme(HWND hwnd, bool lightTheme) {
  if (!hwnd) return;
  HMODULE dwm = LoadLibraryW(L"dwmapi.dll");
  if (!dwm) return;
  auto fn = reinterpret_cast<DwmSetWindowAttrFn>(GetProcAddress(dwm, "DwmSetWindowAttribute"));
  if (fn) {
    BOOL dark = lightTheme ? FALSE : TRUE;
    // DWMWA_USE_IMMERSIVE_DARK_MODE = 20 (Win11 / Win10 20H1+)
    fn(hwnd, 20, &dark, sizeof(dark));
    fn(hwnd, 19, &dark, sizeof(dark));
    // DWMWA_BORDER_COLOR = 34, DWMWA_CAPTION_COLOR = 35, DWMWA_TEXT_COLOR = 36 (Win11+)
    COLORREF captionCol = lightTheme ? RGB(244, 245, 247) : RGB(10, 10, 12);
    COLORREF textCol = lightTheme ? RGB(17, 24, 39) : RGB(250, 250, 250);
    COLORREF borderCol = lightTheme ? RGB(226, 228, 234) : RGB(39, 39, 46);
    fn(hwnd, 35, &captionCol, sizeof(captionCol));
    fn(hwnd, 36, &textCol, sizeof(textCol));
    fn(hwnd, 34, &borderCol, sizeof(borderCol));
  }
  FreeLibrary(dwm);
}

void setWindowCornerPreference(HWND hwnd, bool rounded) {
  if (!hwnd) return;
  HMODULE dwm = LoadLibraryW(L"dwmapi.dll");
  if (!dwm) return;
  auto fn = reinterpret_cast<DwmSetWindowAttrFn>(GetProcAddress(dwm, "DwmSetWindowAttribute"));
  if (fn) {
    // DWMWA_WINDOW_CORNER_PREFERENCE = 33; DWMWCP_ROUND = 2, DWMWCP_DEFAULT = 0.
    DWORD pref = rounded ? 2u : 0u;
    fn(hwnd, 33, &pref, sizeof(pref));
  }
  FreeLibrary(dwm);
}

int queryDpiForWindow(HWND hwnd) {
  if (hwnd) {
    HMODULE user32 = GetModuleHandleW(L"user32.dll");
    if (user32) {
      using GetDpiForWindowFn = UINT(WINAPI*)(HWND);
      auto fn = reinterpret_cast<GetDpiForWindowFn>(GetProcAddress(user32, "GetDpiForWindow"));
      if (fn) {
        UINT dpi = fn(hwnd);
        if (dpi > 0) return static_cast<int>(dpi);
      }
    }
  }
  HDC hdc = GetDC(hwnd);
  int dpi = hdc ? GetDeviceCaps(hdc, LOGPIXELSX) : 96;
  if (hdc) ReleaseDC(hwnd, hdc);
  return (dpi > 0) ? dpi : 96;
}

int querySystemDpi() {
  HMODULE user32 = GetModuleHandleW(L"user32.dll");
  if (user32) {
    using GetDpiForSystemFn = UINT(WINAPI*)();
    auto fn = reinterpret_cast<GetDpiForSystemFn>(GetProcAddress(user32, "GetDpiForSystem"));
    if (fn) {
      UINT dpi = fn();
      if (dpi > 0) return static_cast<int>(dpi);
    }
  }
  return queryDpiForWindow(nullptr);
}

struct ViewerApp {
  HWND mainHwnd = nullptr;
  HINSTANCE hInst = nullptr;
  ViewerConfig cfg{};
  ViewerTelemetry telemetry{};
  DesktopControlClient ctrl;
  RdpAxHost rdp;
  DirectStreamHost directStream;
  HudOverlay hud;
  ShortcutInterceptor interceptor;

  bool isDirectStream = false;
  bool isConnected = false;
  bool isConnecting = true;
  bool isFullscreen = false;
  bool isFloating = false;
  bool viewOnly = false;
  bool isFloatingLarge = false;
  bool preFloatingFullscreen = false;
  WINDOWPLACEMENT preFloatingPlacement{sizeof(WINDOWPLACEMENT)};
  bool tempInterceptSuspended = false;
  bool suspendedLostFocus = false;
  bool isAdaptingResolution = false;
  bool hostDiscreteResolution = false;
  bool isHostUpdating = false;
  bool isReconnecting = false;
  bool isSessionEnded = false;
  std::string sessionEndedReason;
  std::string sessionEndedBy;
  bool userClosed = false;
  bool startMaximized = false;
  bool windowShown = false;
  bool windowGeometrySaved = false;
  int hostUpdatingWaitSec = 0;
  ULONGLONG hostUpdatingStartedTick = 0;
  int rdpRecoverAttempts = 0;
  ITfThreadMgr* tfThreadMgr = nullptr;
  int sizingStartCW = 0;
  int sizingStartCH = 0;
  int sizingCornerWidthDrives = -1;
  WINDOWPLACEMENT savedPlacement{sizeof(WINDOWPLACEMENT)};
  std::string statusNotice;
  std::string lastTelemetryNotice;
  bool transientNoticeActive = false;
  bool wasapiProcessMuted = false;
  int wasapiProcessVolume = -1;

  std::mutex msgMu;
  std::vector<ControlMessage> pendingMsgs;
  std::mutex streamEvMu;
  std::vector<StreamUiEvent> pendingStreamEvs;
};

ViewerApp* g_app = nullptr;

std::string readStdinFirstLine() {
  HANDLE hIn = GetStdHandle(STD_INPUT_HANDLE);
  if (hIn == INVALID_HANDLE_VALUE || hIn == nullptr) return {};
  std::string line;
  char buf[4096];
  DWORD nRead = 0;
  while (ReadFile(hIn, buf, sizeof(buf), &nRead, nullptr) && nRead > 0) {
    for (DWORD i = 0; i < nRead; ++i) {
      if (buf[i] == '\n') {
        if (!line.empty() && line.back() == '\r') line.pop_back();
        return line;
      }
      line.push_back(buf[i]);
    }
  }
  if (!line.empty() && line.back() == '\r') line.pop_back();
  return line;
}

bool parseCommandLineArgs(int argc, wchar_t** argv, ViewerConfig& cfg, bool& stdinInit) {
  stdinInit = false;
  for (int i = 1; i < argc; ++i) {
    std::wstring a = argv[i];
    auto nextVal = [&](std::string& dst) {
      if (i + 1 < argc) dst = wideToUtf8(argv[++i]);
    };
    if (a == L"--stdin-init") {
      stdinInit = true;
    } else if (a == L"--host") {
      nextVal(cfg.host);
    } else if (a == L"--port" && i + 1 < argc) {
      cfg.port = std::atoi(wideToUtf8(argv[++i]).c_str());
    } else if (a == L"--user") {
      nextVal(cfg.username);
    } else if (a == L"--domain") {
      nextVal(cfg.domain);
    } else if (a == L"--password") {
      nextVal(cfg.password);
    } else if (a == L"--unlock-password") {
      nextVal(cfg.unlockPassword);
    } else if (a == L"--name") {
      nextVal(cfg.profileName);
    } else if (a == L"--width" && i + 1 < argc) {
      cfg.width = std::atoi(wideToUtf8(argv[++i]).c_str());
    } else if (a == L"--height" && i + 1 < argc) {
      cfg.height = std::atoi(wideToUtf8(argv[++i]).c_str());
    } else if (a == L"--scale" && i + 1 < argc) {
      cfg.scalePercent = std::atoi(wideToUtf8(argv[++i]).c_str());
    } else if (a == L"--windowed") {
      cfg.fullscreen = false;
    } else if (a == L"--fullscreen") {
      cfg.fullscreen = true;
    } else if (a == L"--no-intercept") {
      cfg.interceptSystemKeys = false;
    } else if (a == L"--intercept") {
      cfg.interceptSystemKeys = true;
    }
  }
  return stdinInit || !cfg.host.empty();
}

void persistViewerConfigToDesktop(ViewerApp* app) {
  if (!app) return;
  if (app->isDirectStream) {
    app->ctrl.sendSaveStreamDisplay(app->cfg, app->isFullscreen);
  } else {
    app->ctrl.sendSaveDisplay(
        app->cfg.width,
        app->cfg.height,
        app->cfg.scalePercent,
        app->isFullscreen,
        app->cfg.interceptSystemKeys,
        app->cfg.muteWhenUnfocused,
        app->cfg.audioVolume,
        app->cfg.microphoneCodec,
        app->cfg.showMicFloatingButton);
  }
}

void resolvePlacementNormalScreenOrigin(const WINDOWPLACEMENT& wp, int& outX, int& outY) {
  HMONITOR mon = MonitorFromRect(&wp.rcNormalPosition, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{};
  mi.cbSize = sizeof(mi);
  int offX = 0;
  int offY = 0;
  if (mon && GetMonitorInfoW(mon, &mi)) {
    offX = static_cast<int>(mi.rcWork.left - mi.rcMonitor.left);
    offY = static_cast<int>(mi.rcWork.top - mi.rcMonitor.top);
  }
  outX = static_cast<int>(wp.rcNormalPosition.left) + offX;
  outY = static_cast<int>(wp.rcNormalPosition.top) + offY;
}

void saveLastWindowGeometry(ViewerApp* app) {
  if (!app || !app->mainHwnd || !app->windowShown || app->windowGeometrySaved) return;
  app->windowGeometrySaved = true;
  WINDOWPLACEMENT wp{sizeof(wp)};
  bool maximized = false;
  int pxW = 0;
  int pxH = 0;
  SavedWindowPos pos{};
  if (app->isFullscreen) {
    wp = app->savedPlacement;
    maximized = (wp.showCmd == SW_SHOWMAXIMIZED);
    pxW = wp.rcNormalPosition.right - wp.rcNormalPosition.left;
    pxH = wp.rcNormalPosition.bottom - wp.rcNormalPosition.top;
    if (pxW > 0 && pxH > 0) {
      resolvePlacementNormalScreenOrigin(wp, pos.x, pos.y);
      pos.valid = true;
    }
  } else if (app->isFloating) {
    wp = app->preFloatingFullscreen ? app->savedPlacement : app->preFloatingPlacement;
    maximized = (wp.showCmd == SW_SHOWMAXIMIZED);
    pxW = wp.rcNormalPosition.right - wp.rcNormalPosition.left;
    pxH = wp.rcNormalPosition.bottom - wp.rcNormalPosition.top;
    if (pxW > 0 && pxH > 0) {
      resolvePlacementNormalScreenOrigin(wp, pos.x, pos.y);
      pos.valid = true;
    }
  } else if (GetWindowPlacement(app->mainHwnd, &wp)) {
    maximized = (IsZoomed(app->mainHwnd) != FALSE) || (wp.showCmd == SW_SHOWMAXIMIZED);
    if (!maximized && !IsIconic(app->mainHwnd)) {
      RECT wr{};
      if (GetWindowRect(app->mainHwnd, &wr)) {
        pxW = wr.right - wr.left;
        pxH = wr.bottom - wr.top;
        if (pxW > 0 && pxH > 0) {
          pos.x = static_cast<int>(wr.left);
          pos.y = static_cast<int>(wr.top);
          pos.valid = true;
        }
      }
    }
    if (pxW <= 0 || pxH <= 0) {
      pxW = wp.rcNormalPosition.right - wp.rcNormalPosition.left;
      pxH = wp.rcNormalPosition.bottom - wp.rcNormalPosition.top;
      if (pxW > 0 && pxH > 0) {
        resolvePlacementNormalScreenOrigin(wp, pos.x, pos.y);
        pos.valid = true;
      }
    }
  }
  if (pxW <= 0 || pxH <= 0) return;
  const int dpi = queryDpiForWindow(app->mainHwnd);
  SavedWindowGeom geom{};
  geom.widthDip = MulDiv(pxW, 96, dpi);
  geom.heightDip = MulDiv(pxH, 96, dpi);
  geom.maximized = maximized;
  if (geom.widthDip < 200 || geom.heightDip < 200) return;
  saveViewerWindowGeomAndPos(makeWindowPrefsKey(app->cfg.profileId, app->cfg.isAndroidHost()), geom, pos);
}

void refreshHudState(ViewerApp* app) {
  if (!app) return;
  const int curW = app->isDirectStream ? app->directStream.currentWidth() : app->rdp.currentWidth();
  const int curH = app->isDirectStream ? app->directStream.currentHeight() : app->rdp.currentHeight();
  ViewerConfig hudCfg = app->cfg;
  if (app->isDirectStream && hudCfg.isAndroidHost() && app->directStream.hasVideoInfo()) {
    const int capW = app->directStream.currentCaptureWidth();
    const int capH = app->directStream.currentCaptureHeight();
    if (capW > 0 && capH > 0) {
      hudCfg.hostScreenWidth = capW;
      hudCfg.hostScreenHeight = capH;
    }
  }
  app->hud.updateState(
      hudCfg,
      app->telemetry,
      curW,
      curH,
      app->isConnected,
      app->isConnecting,
      app->isFullscreen,
      app->interceptor.isActive(),
      app->statusNotice,
      app->tempInterceptSuspended,
      app->isAdaptingResolution,
      app->isHostUpdating,
      app->hostUpdatingWaitSec,
      app->isReconnecting,
      app->isSessionEnded,
      app->sessionEndedReason,
      app->isFloating,
      app->viewOnly);
}

void setTransientStatusNotice(ViewerApp* app, std::string msg, UINT durationMs = 5000) {
  if (!app) return;
  const std::string toastMsg = msg;
  app->statusNotice = std::move(msg);
  app->transientNoticeActive = true;
  if (app->mainHwnd) {
    SetTimer(app->mainHwnd, kTimerResizeNoticeClear, durationMs, nullptr);
  }
  refreshHudState(app);
  if (!toastMsg.empty() && !app->hud.isWaitModalVisible() && !app->isFloating) {
    const UINT toastMs = std::clamp(durationMs, static_cast<UINT>(2200), static_cast<UINT>(4200));
    app->hud.showToast(toastMsg, toastMs);
  }
}

void syncRdpViewport(ViewerApp* app) {
  if (!app || app->isDirectStream || !app->mainHwnd) return;
  app->rdp.syncViewportToParent();
}

bool isDynamicViewportSyncEnabled(const ViewerApp* app) {
  if (!app) return false;
  if (app->isDirectStream && app->cfg.isAndroidHost()) {
    return stream::normalizeAndroidResolutionMode(app->cfg.androidResolutionMode) == "auto";
  }
  if (app->isDirectStream && app->directStream.isActivePhysicalDisplayFollowWindow()) {
    return true;
  }
  return app->cfg.width == 0 && app->cfg.height == 0 && app->cfg.dynamicResolution;
}

bool resolveLockedWindowAspect(const ViewerApp* app, int& outAspectW, int& outAspectH) {
  if (!app) return false;
  const bool androidStreamLock =
      app->isDirectStream && app->cfg.isAndroidHost() && app->directStream.isVideoReady();
  const bool physicalDisplayLock =
      app->isDirectStream && !app->cfg.isAndroidHost() && app->directStream.isVideoReady() &&
      app->directStream.isActiveDisplayPhysical() &&
      !app->directStream.isActivePhysicalDisplayFollowWindow();
  if (!app->isFloating && !androidStreamLock && !physicalDisplayLock &&
      (app->cfg.width <= 0 || app->cfg.height <= 0 ||
       (app->isDirectStream && app->directStream.isActivePhysicalDisplayFollowWindow()))) {
    return false;
  }
  if (app->isDirectStream && app->directStream.isVideoReady()) {
    if (!app->isAdaptingResolution) {
      const int sw = app->directStream.currentWidth();
      const int sh = app->directStream.currentHeight();
      if (sw > 0 && sh > 0) {
        outAspectW = sw;
        outAspectH = sh;
        return true;
      }
    } else if (androidStreamLock && app->directStream.hasVideoInfo()) {
      const int cw = app->directStream.currentCaptureWidth();
      const int ch = app->directStream.currentCaptureHeight();
      if (cw > 0 && ch > 0) {
        outAspectW = cw;
        outAspectH = ch;
        return true;
      }
    }
  } else if (!app->isDirectStream && app->isConnected && !app->isConnecting) {
    const int rw = app->rdp.currentWidth();
    const int rh = app->rdp.currentHeight();
    if (rw > 0 && rh > 0) {
      outAspectW = rw;
      outAspectH = rh;
      return true;
    }
  }
  if (app->cfg.width > 0 && app->cfg.height > 0) {
    outAspectW = app->cfg.width;
    outAspectH = app->cfg.height;
    return true;
  }
  outAspectW = 16;
  outAspectH = 9;
  return app->isFloating;
}

int currentAndroidBottomNavReservePx(const ViewerApp* app) {
  if (!app || !app->isDirectStream || !app->cfg.isAndroidHost() ||
      !app->cfg.androidBottomNav || app->isFloating) {
    return 0;
  }
  return hud_fmt::computeAndroidBottomNavBarHeightPx(queryDpiForWindow(app->mainHwnd));
}

void snapWindowToFixedAspect(ViewerApp* app, int aspectW, int aspectH) {
  if (!app || !app->mainHwnd || aspectW <= 0 || aspectH <= 0 ||
      app->isFullscreen || app->isFloating || IsZoomed(app->mainHwnd) || IsIconic(app->mainHwnd)) {
    return;
  }
  RECT wr{}, cr{};
  if (!GetWindowRect(app->mainHwnd, &wr) || !GetClientRect(app->mainHwnd, &cr)) {
    return;
  }
  const int navH = currentAndroidBottomNavReservePx(app);
  const int frameW = std::max<int>(0, (wr.right - wr.left) - (cr.right - cr.left));
  const int frameH = std::max<int>(0, (wr.bottom - wr.top) - (cr.bottom - cr.top)) + navH;
  const int curCW = std::max<int>(1, cr.right - cr.left);
  const int curCH = std::max<int>(1, (cr.bottom - cr.top) - navH);

  HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  int maxClientW = curCW;
  int maxClientH = curCH;
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (GetMonitorInfoW(hMon, &mi)) {
    workRc = mi.rcWork;
  }
  maxClientW = std::max<int>(320, (workRc.right - workRc.left) - frameW);
  maxClientH = std::max<int>(240, (workRc.bottom - workRc.top) - frameH);

  const double ratio = static_cast<double>(aspectW) / static_cast<double>(aspectH);
  const int desiredCW = static_cast<int>(std::lround(std::sqrt(static_cast<double>(curCW) * curCH * ratio)));
  int nextCW = curCW;
  int nextCH = curCH;
  stream::fitClientSizeToAspectInBounds(desiredCW, 0, aspectW, aspectH, maxClientW, maxClientH, nextCW, nextCH);
  if (nextCW == curCW && nextCH == curCH) {
    return;
  }

  const int nextWinW = nextCW + frameW;
  const int nextWinH = nextCH + frameH;
  const int cx = (wr.left + wr.right) / 2;
  const int cy = (wr.top + wr.bottom) / 2;
  const int minX = static_cast<int>(workRc.left);
  const int minY = static_cast<int>(workRc.top);
  const int maxX = std::max<int>(minX, static_cast<int>(workRc.right) - nextWinW);
  const int maxY = std::max<int>(minY, static_cast<int>(workRc.bottom) - nextWinH);
  const int nextX = std::clamp(cx - nextWinW / 2, minX, maxX);
  const int nextY = std::clamp(cy - nextWinH / 2, minY, maxY);
  SetWindowPos(app->mainHwnd, nullptr, nextX, nextY, nextWinW, nextWinH, SWP_NOZORDER | SWP_NOACTIVATE);
}

void syncAndroidBottomNavLayout(ViewerApp* app, bool resizeWindowDelta, int prevReservePx) {
  if (!app || !app->mainHwnd) return;
  const int nextReservePx = currentAndroidBottomNavReservePx(app);
  if (nextReservePx == 0) {
    app->hud.clearBottomNavSurface(false);
  }
  if (app->isDirectStream) {
    // Update reserve without repainting at the stale window size; WM_SIZE or fallback onPaint redraws once.
    app->directStream.setBottomReservePx(static_cast<uint32_t>(std::max(0, nextReservePx)), false);
  }
  bool resized = false;
  if (resizeWindowDelta && nextReservePx != prevReservePx &&
      !app->isFullscreen && !app->isFloating &&
      !IsZoomed(app->mainHwnd) && !IsIconic(app->mainHwnd)) {
    RECT wr{}, cr{};
    if (GetWindowRect(app->mainHwnd, &wr) && GetClientRect(app->mainHwnd, &cr)) {
      const int curWinW = std::max<int>(1, wr.right - wr.left);
      const int curWinH = std::max<int>(1, wr.bottom - wr.top);
      const int frameW = std::max<int>(0, curWinW - (cr.right - cr.left));
      const int frameH = std::max<int>(0, curWinH - (cr.bottom - cr.top));
      const int curVideoW = std::max<int>(1, cr.right - cr.left);
      const int curVideoH = std::max<int>(1, (cr.bottom - cr.top) - prevReservePx);
      int aw = curVideoW;
      int ah = curVideoH;
      resolveLockedWindowAspect(app, aw, ah);
      HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
      MONITORINFO mi{sizeof(mi)};
      RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
      if (GetMonitorInfoW(hMon, &mi)) {
        workRc = mi.rcWork;
      }
      const int extraChromeH = frameH + nextReservePx;
      const int maxClientW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left) - frameW);
      const int maxClientH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top) - extraChromeH);
      int nextVideoW = curVideoW;
      int nextVideoH = curVideoH;
      if (curVideoW > maxClientW || curVideoH > maxClientH) {
        stream::fitClientSizeToAspectInBounds(
            curVideoW, curVideoH, aw, ah, maxClientW, maxClientH, nextVideoW, nextVideoH);
      }
      const int nextWinW = nextVideoW + frameW;
      const int nextWinH = nextVideoH + extraChromeH;
      // Anchor top-left so the remote video stays visually stationary when toggling the bottom bar.
      const int minX = static_cast<int>(workRc.left);
      const int minY = static_cast<int>(workRc.top);
      const int maxX = std::max<int>(minX, static_cast<int>(workRc.right) - nextWinW);
      const int maxY = std::max<int>(minY, static_cast<int>(workRc.bottom) - nextWinH);
      const int nextX = std::clamp(static_cast<int>(wr.left), minX, maxX);
      const int nextY = std::clamp(static_cast<int>(wr.top), minY, maxY);
      if (nextReservePx > prevReservePx && app->isDirectStream) {
        const int sw = std::max(1, app->directStream.currentWidth());
        const int sh = std::max(1, app->directStream.currentHeight());
        const auto targetFit = stream::computeAspectFitRect(nextVideoW, nextVideoH, sw, sh);
        app->hud.prepareBottomNavForSize(targetFit.w, nextReservePx, false);
      }
      if (nextWinW != curWinW || nextWinH != curWinH || nextX != wr.left || nextY != wr.top) {
        SetWindowPos(app->mainHwnd, nullptr, nextX, nextY, nextWinW, nextWinH, SWP_NOZORDER | SWP_NOACTIVATE);
        resized = (nextWinW != curWinW || nextWinH != curWinH);
      }
    }
  }
  app->hud.reposition();
  app->hud.syncVisibility();
  app->hud.syncZOrder(true);
  if (!resized && app->isDirectStream) {
    app->directStream.onPaint();
  }
}

void snapWindowToHostStreamAspect(ViewerApp* app, int streamW, int streamH, int capW, int capH) {
  if (!app || !app->mainHwnd || app->isFullscreen || app->isFloating ||
      IsZoomed(app->mainHwnd) || IsIconic(app->mainHwnd)) {
    return;
  }
  const int aw = (capW > 0 && capH > 0) ? capW : streamW;
  const int ah = (capW > 0 && capH > 0) ? capH : streamH;
  if (aw <= 0 || ah <= 0) return;

  RECT wr{}, cr{};
  if (!GetWindowRect(app->mainHwnd, &wr) || !GetClientRect(app->mainHwnd, &cr)) {
    return;
  }
  const int navH = currentAndroidBottomNavReservePx(app);
  const int frameW = std::max<int>(0, (wr.right - wr.left) - (cr.right - cr.left));
  const int frameH = std::max<int>(0, (wr.bottom - wr.top) - (cr.bottom - cr.top)) + navH;
  const int curCW = std::max<int>(1, cr.right - cr.left);
  const int curCH = std::max<int>(1, (cr.bottom - cr.top) - navH);
  if (!stream::shouldSnapWindowToHostAspect(curCW, curCH, aw, ah)) {
    return;
  }

  HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (GetMonitorInfoW(hMon, &mi)) {
    workRc = mi.rcWork;
  }
  const int maxClientW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left) - frameW);
  const int maxClientH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top) - frameH);

  int nextCW = curCW;
  int nextCH = curCH;
  stream::computeSnapClientSizeForHostStream(
      curCW, curCH, streamW, streamH, capW, capH, maxClientW, maxClientH, nextCW, nextCH);
  if (nextCW == curCW && nextCH == curCH) {
    return;
  }

  const int nextWinW = nextCW + frameW;
  const int nextWinH = nextCH + frameH;
  const int cx = (wr.left + wr.right) / 2;
  const int cy = (wr.top + wr.bottom) / 2;
  const int minX = static_cast<int>(workRc.left);
  const int minY = static_cast<int>(workRc.top);
  const int maxX = std::max<int>(minX, static_cast<int>(workRc.right) - nextWinW);
  const int maxY = std::max<int>(minY, static_cast<int>(workRc.bottom) - nextWinH);
  const int nextX = std::clamp(cx - nextWinW / 2, minX, maxX);
  const int nextY = std::clamp(cy - nextWinH / 2, minY, maxY);
  SetWindowPos(app->mainHwnd, nullptr, nextX, nextY, nextWinW, nextWinH, SWP_NOZORDER | SWP_NOACTIVATE);
  KillTimer(app->mainHwnd, kTimerResizeDebounce);
  if (app->isDirectStream) {
    app->directStream.noteAspectSnappedClientSize(nextCW, nextCH);
  }
}

bool isInternalHudWindow(const ViewerApp* app, HWND target) {
  if (!app || !target) return false;
  return target == app->mainHwnd ||
         target == app->hud.panelWindow() ||
         target == app->hud.capsuleWindow() ||
         target == app->hud.imeSwitchWindow() ||
         target == app->hud.micFloatingWindow() ||
         target == app->hud.netHudWindow() ||
         target == app->hud.imePillWindow() ||
         target == app->hud.waitWindow() ||
         target == app->hud.floatingOverlayWindow();
}

bool setCurrentProcessWasapiMuted(bool muted) {
  IMMDeviceEnumerator* enumerator = nullptr;
  HRESULT hr = CoCreateInstance(
      __uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
      __uuidof(IMMDeviceEnumerator), reinterpret_cast<void**>(&enumerator));
  if (FAILED(hr) || !enumerator) {
    return false;
  }
  IMMDevice* device = nullptr;
  hr = enumerator->GetDefaultAudioEndpoint(eRender, eMultimedia, &device);
  enumerator->Release();
  if (FAILED(hr) || !device) {
    return false;
  }
  IAudioSessionManager2* mgr = nullptr;
  hr = device->Activate(__uuidof(IAudioSessionManager2), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(&mgr));
  device->Release();
  if (FAILED(hr) || !mgr) {
    return false;
  }
  IAudioSessionEnumerator* sessEnum = nullptr;
  hr = mgr->GetSessionEnumerator(&sessEnum);
  mgr->Release();
  if (FAILED(hr) || !sessEnum) {
    return false;
  }
  int count = 0;
  bool applied = false;
  const DWORD selfPid = GetCurrentProcessId();
  if (SUCCEEDED(sessEnum->GetCount(&count))) {
    for (int i = 0; i < count; ++i) {
      IAudioSessionControl* ctrl = nullptr;
      if (FAILED(sessEnum->GetSession(i, &ctrl)) || !ctrl) continue;
      IAudioSessionControl2* ctrl2 = nullptr;
      if (SUCCEEDED(ctrl->QueryInterface(__uuidof(IAudioSessionControl2), reinterpret_cast<void**>(&ctrl2))) && ctrl2) {
        DWORD pid = 0;
        if (SUCCEEDED(ctrl2->GetProcessId(&pid)) && pid == selfPid) {
          ISimpleAudioVolume* vol = nullptr;
          if (SUCCEEDED(ctrl->QueryInterface(__uuidof(ISimpleAudioVolume), reinterpret_cast<void**>(&vol))) && vol) {
            if (SUCCEEDED(vol->SetMute(muted ? TRUE : FALSE, nullptr))) {
              applied = true;
            }
            vol->Release();
          }
        }
        ctrl2->Release();
      }
      ctrl->Release();
    }
  }
  sessEnum->Release();
  return applied;
}

bool setCurrentProcessWasapiVolume(float gain) {
  IMMDeviceEnumerator* enumerator = nullptr;
  HRESULT hr = CoCreateInstance(
      __uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
      __uuidof(IMMDeviceEnumerator), reinterpret_cast<void**>(&enumerator));
  if (FAILED(hr) || !enumerator) return false;
  IMMDevice* device = nullptr;
  hr = enumerator->GetDefaultAudioEndpoint(eRender, eMultimedia, &device);
  enumerator->Release();
  if (FAILED(hr) || !device) return false;
  IAudioSessionManager2* mgr = nullptr;
  hr = device->Activate(__uuidof(IAudioSessionManager2), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(&mgr));
  device->Release();
  if (FAILED(hr) || !mgr) return false;
  IAudioSessionEnumerator* sessEnum = nullptr;
  hr = mgr->GetSessionEnumerator(&sessEnum);
  mgr->Release();
  if (FAILED(hr) || !sessEnum) return false;
  int count = 0;
  bool applied = false;
  const DWORD selfPid = GetCurrentProcessId();
  const float clampedGain = std::clamp(gain, 0.0f, 1.0f);
  if (SUCCEEDED(sessEnum->GetCount(&count))) {
    for (int i = 0; i < count; ++i) {
      IAudioSessionControl* ctrl = nullptr;
      if (FAILED(sessEnum->GetSession(i, &ctrl)) || !ctrl) continue;
      IAudioSessionControl2* ctrl2 = nullptr;
      if (SUCCEEDED(ctrl->QueryInterface(__uuidof(IAudioSessionControl2), reinterpret_cast<void**>(&ctrl2))) && ctrl2) {
        DWORD pid = 0;
        if (SUCCEEDED(ctrl2->GetProcessId(&pid)) && pid == selfPid) {
          ISimpleAudioVolume* vol = nullptr;
          if (SUCCEEDED(ctrl->QueryInterface(__uuidof(ISimpleAudioVolume), reinterpret_cast<void**>(&vol))) && vol) {
            if (SUCCEEDED(vol->SetMasterVolume(clampedGain, nullptr))) {
              applied = true;
            }
            vol->Release();
          }
        }
        ctrl2->Release();
      }
      ctrl->Release();
    }
  }
  sessEnum->Release();
  return applied;
}

bool computeViewerWindowFocused(const ViewerApp* app) {
  if (!app || !app->mainHwnd || !IsWindow(app->mainHwnd)) return false;
  if (IsIconic(app->mainHwnd) || !IsWindowVisible(app->mainHwnd)) return false;
  HWND fg = GetForegroundWindow();
  if (!fg) return false;
  if (isInternalHudWindow(app, fg)) return true;
  return IsChild(app->mainHwnd, fg) != FALSE;
}

void syncViewerAudioMuteState(ViewerApp* app) {
  if (!app) return;
  const bool shouldFocusMute = app->cfg.muteWhenUnfocused && !computeViewerWindowFocused(app);
  const int volPct = clampViewerAudioVolume(app->cfg.audioVolume);
  if (app->isDirectStream) {
    app->directStream.setLocalAudioMuted(shouldFocusMute);
    app->directStream.setAudioVolume(volPct);
  } else {
    if (app->wasapiProcessMuted != shouldFocusMute) {
      if (setCurrentProcessWasapiMuted(shouldFocusMute) || !shouldFocusMute) {
        app->wasapiProcessMuted = shouldFocusMute;
      }
    }
    if (app->wasapiProcessVolume != volPct) {
      if (setCurrentProcessWasapiVolume(stream::audioVolumePercentToGain(volPct))) {
        app->wasapiProcessVolume = volPct;
      }
    }
  }
}

void releaseRemoteModifiersOnTempSuspend(ViewerApp* app) {
  if (!app) return;
  if (app->isDirectStream) {
    app->interceptor.advanceReleaseGeneration();
    app->directStream.releaseAllHeldKeys();
    return;
  }
  struct ModKey {
    UINT vk;
    LONG scan;
  };
  static constexpr ModKey kMods[] = {
      {VK_LSHIFT, 0x2A},
      {VK_RSHIFT, 0x36},
      {VK_LCONTROL, 0x1D},
      {VK_RCONTROL, 0x11D},
      {VK_LMENU, 0x38},
      {VK_RMENU, 0x138},
      {VK_LWIN, 0x15B},
      {VK_RWIN, 0x15C},
  };
  for (const auto& m : kMods) {
    if ((GetAsyncKeyState(static_cast<int>(m.vk)) & 0x8000) != 0) {
      app->rdp.sendHookKey(m.vk, m.scan, true, false);
    }
  }
}

void syncInterceptAndHud(ViewerApp* app) {
  if (!app) return;
  if (!app->isDirectStream && !app->isConnected && app->rdp.isConnected()) {
    logViewer("[state] rdp.isConnected() promoted app->isConnected=true");
    app->isConnected = true;
    app->isConnecting = false;
    if (!app->transientNoticeActive &&
        ldq_viewer::hud_fmt::classifyStatusNoticeTone(
            app->statusNotice, app->isAdaptingResolution, app->tempInterceptSuspended) ==
            ldq_viewer::hud_fmt::HudNoticeTone::Info) {
      app->statusNotice.clear();
    }
    refreshHudState(app);
  }
  const bool isAndroidDirectStream = app->isDirectStream && app->cfg.isAndroidHost();
  const bool mstscHookBypass = !app->isDirectStream && (app->rdp.appliedKeyboardHookMode() == 1);
  const bool effectiveIntercept =
      app->cfg.interceptSystemKeys && !app->tempInterceptSuspended && !app->isFloating && !app->viewOnly;
  bool changed = app->interceptor.syncState(
      effectiveIntercept,
      app->isConnected,
      app->hud.isPanelOpen(),
      mstscHookBypass,
      app->cfg.interceptSystemKeys,
      app->tempInterceptSuspended,
      app->isDirectStream && !app->cfg.isAndroidHost(),
      !isAndroidDirectStream);
  if (changed) {
    refreshHudState(app);
  }
  syncViewerAudioMuteState(app);
}

void clearHostUpdatingState(ViewerApp* app) {
  if (!app) return;
  app->isHostUpdating = false;
  app->isReconnecting = false;
  app->hostUpdatingWaitSec = 0;
  app->hostUpdatingStartedTick = 0;
  if (app->mainHwnd) {
    KillTimer(app->mainHwnd, kTimerStreamAutoRecover);
  }
}

void clearSessionEndedState(ViewerApp* app) {
  if (!app) return;
  app->isSessionEnded = false;
  app->sessionEndedReason.clear();
  app->sessionEndedBy.clear();
}

void enterSessionEndedState(
    ViewerApp* app,
    const std::string& reason,
    const std::string& by,
    const std::string& msg) {
  if (!app || app->userClosed) return;
  const bool newlyEntered = !app->isSessionEnded;
  app->isSessionEnded = true;
  app->sessionEndedReason = stream::normalizeSessionEndedReason(reason);
  app->sessionEndedBy = by;
  app->isHostUpdating = false;
  app->isReconnecting = false;
  app->isConnected = false;
  app->isConnecting = false;
  app->isAdaptingResolution = false;
  app->transientNoticeActive = false;
  app->hostUpdatingWaitSec = 0;
  app->hostUpdatingStartedTick = 0;
  if (app->mainHwnd) {
    KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
    KillTimer(app->mainHwnd, kTimerResizeNoticeClear);
    KillTimer(app->mainHwnd, kTimerStreamAutoRecover);
    KillTimer(app->mainHwnd, kTimerPostLoginSync);
  }
  app->statusNotice = !msg.empty() ? msg : stream::formatSessionEndedMessage(app->sessionEndedReason, app->sessionEndedBy);
  if (newlyEntered && app->isDirectStream) {
    app->interceptor.advanceReleaseGeneration();
    app->directStream.releaseAllHeldKeys();
  }
  syncInterceptAndHud(app);
  refreshHudState(app);
}

void enterHostUpdatingState(ViewerApp* app, int waitSec, const std::string& msg) {
  if (!app || app->userClosed || app->isSessionEnded) return;
  const bool newlyEntered = !app->isHostUpdating;
  app->isHostUpdating = true;
  app->isReconnecting = false;
  app->isConnected = false;
  app->isConnecting = false;
  app->isAdaptingResolution = false;
  app->transientNoticeActive = false;
  if (app->mainHwnd) {
    KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
    KillTimer(app->mainHwnd, kTimerResizeNoticeClear);
    KillTimer(app->mainHwnd, kTimerStreamAutoRecover);
  }
  if (app->hostUpdatingStartedTick == 0) {
    app->hostUpdatingStartedTick = GetTickCount64();
  }
  const int localElapsed = static_cast<int>((GetTickCount64() - app->hostUpdatingStartedTick) / 1000ULL);
  app->hostUpdatingWaitSec = (std::max)(waitSec, localElapsed);
  app->statusNotice = !msg.empty() ? msg : "更新完成后将自动重连";
  if (newlyEntered && app->isDirectStream) {
    app->interceptor.advanceReleaseGeneration();
    app->directStream.releaseAllHeldKeys();
  }
  syncInterceptAndHud(app);
  refreshHudState(app);
}

void enterReconnectingState(ViewerApp* app, const std::string& msg) {
  if (!app || app->userClosed || app->isHostUpdating || app->isSessionEnded) return;
  const bool newlyEntered = !app->isReconnecting;
  app->isReconnecting = true;
  app->isConnected = false;
  app->isConnecting = true;
  app->isAdaptingResolution = false;
  app->transientNoticeActive = false;
  if (app->mainHwnd) {
    KillTimer(app->mainHwnd, kTimerResizeNoticeClear);
  }
  if (app->hostUpdatingStartedTick == 0) {
    app->hostUpdatingStartedTick = GetTickCount64();
  }
  app->hostUpdatingWaitSec = static_cast<int>((GetTickCount64() - app->hostUpdatingStartedTick) / 1000ULL);
  app->statusNotice = !msg.empty() ? msg : "网络波动，正在尝试恢复";
  if (newlyEntered && app->isDirectStream) {
    app->interceptor.advanceReleaseGeneration();
    app->directStream.releaseAllHeldKeys();
  }
  syncInterceptAndHud(app);
  refreshHudState(app);
  if (app->mainHwnd) {
    SetTimer(app->mainHwnd, kTimerStreamAutoRecover, 1800, nullptr);
  }
}

void setTempInterceptSuspended(ViewerApp* app, bool suspend, const char* reason) {
  if (!app) return;
  if (suspend) {
    if (!app->cfg.interceptSystemKeys || !app->isConnected || app->hud.isPanelOpen()) return;
    if (app->tempInterceptSuspended) return;
    app->tempInterceptSuspended = true;
    app->suspendedLostFocus = false;
    releaseRemoteModifiersOnTempSuspend(app);
    if (app->mainHwnd) {
      KillTimer(app->mainHwnd, kTimerResizeNoticeClear);
    }
    app->transientNoticeActive = false;
    app->statusNotice = "已按 Ctrl+Alt 临时暂停快捷键拦截（点击画面、切回获焦或再按 Ctrl+Alt 恢复）";
    logViewer("[hook] temporary intercept suspended reason=%s", reason ? reason : "unknown");
    syncInterceptAndHud(app);
    app->interceptor.promoteHookToFront();
    refreshHudState(app);
    if (!app->isFloating) {
      app->hud.showToast("热键拦截已暂停 · 点击画面 / 再聚焦 / Ctrl+Alt 恢复",
                         ldq_viewer::hud_fmt::HudNoticeTone::Warning, 3800);
    }
    return;
  }
  if (!app->tempInterceptSuspended) return;
  app->tempInterceptSuspended = false;
  app->suspendedLostFocus = false;
  logViewer("[hook] temporary intercept resumed reason=%s", reason ? reason : "unknown");
  syncInterceptAndHud(app);
  app->interceptor.promoteHookToFront();
  if (app->cfg.interceptSystemKeys) {
    setTransientStatusNotice(app, "已恢复前台焦点快捷键拦截", 4000);
  } else {
    refreshHudState(app);
  }
}

void applyInterceptToggle(ViewerApp* app, bool enabled, bool persistToDesktop) {
  if (!app) return;
  app->cfg.interceptSystemKeys = enabled;
  app->tempInterceptSuspended = false;
  app->suspendedLostFocus = false;
  std::string notice;
  if (!app->isDirectStream) {
    app->rdp.updateKeyboardHookMode(enabled);
  }
  if (!app->isDirectStream && enabled && app->isConnected && app->rdp.appliedKeyboardHookMode() == 0) {
    notice = "已开启快捷键拦截（当前会话启动时未启用系统钩子，重连后 Win/Alt+Tab 生效）";
  } else {
    notice = enabled
        ? "已开启前台焦点快捷键拦截"
        : "已关闭快捷键拦截（系统快捷键仅在本机生效）";
  }
  if (persistToDesktop) {
    persistViewerConfigToDesktop(app);
  }
  syncInterceptAndHud(app);
  setTransientStatusNotice(app, std::move(notice), 4000);
}

void applyFullscreenMode(ViewerApp* app, bool wantFullscreen) {
  if (!app || !app->mainHwnd || app->isFullscreen == wantFullscreen) return;
  if (wantFullscreen && app->isFloating) {
    app->hud.resetFloatingDockState();
    WINDOWPLACEMENT restorePl = app->preFloatingFullscreen ? app->savedPlacement : app->preFloatingPlacement;
    app->isFloating = false;
    setWindowCornerPreference(app->mainHwnd, false);
    const DWORD clipFlagRestore = (!app->isDirectStream) ? WS_CLIPCHILDREN : 0;
    LONG styleRestore = GetWindowLongW(app->mainHwnd, GWL_STYLE);
    SetWindowLongW(app->mainHwnd, GWL_STYLE, (styleRestore & ~WS_POPUP) | WS_OVERLAPPEDWINDOW | clipFlagRestore);
    SetWindowPos(app->mainHwnd, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_FRAMECHANGED);
    SetWindowPlacement(app->mainHwnd, &restorePl);
    if (!app->isDirectStream) {
      app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
    }
  }
  app->isFullscreen = wantFullscreen;
  app->cfg.fullscreen = wantFullscreen;

  const DWORD clipFlag = (!app->isDirectStream) ? WS_CLIPCHILDREN : 0;
  if (wantFullscreen) {
    GetWindowPlacement(app->mainHwnd, &app->savedPlacement);
    HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
    MONITORINFO mi{sizeof(mi)};
    GetMonitorInfoW(hMon, &mi);
    LONG style = GetWindowLongW(app->mainHwnd, GWL_STYLE);
    SetWindowLongW(app->mainHwnd, GWL_STYLE, (style & ~WS_OVERLAPPEDWINDOW) | WS_POPUP | clipFlag);
    SetWindowPos(
        app->mainHwnd,
        HWND_TOP,
        mi.rcMonitor.left,
        mi.rcMonitor.top,
        mi.rcMonitor.right - mi.rcMonitor.left,
        mi.rcMonitor.bottom - mi.rcMonitor.top,
        SWP_FRAMECHANGED);
  } else {
    LONG style = GetWindowLongW(app->mainHwnd, GWL_STYLE);
    SetWindowLongW(app->mainHwnd, GWL_STYLE, (style & ~WS_POPUP) | WS_OVERLAPPEDWINDOW | clipFlag);
    SetWindowPlacement(app->mainHwnd, &app->savedPlacement);
    SetWindowPos(app->mainHwnd, nullptr, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED);
    int aw = 0, ah = 0;
    if (resolveLockedWindowAspect(app, aw, ah)) {
      snapWindowToFixedAspect(app, aw, ah);
    }
  }

  RECT rc{};
  GetClientRect(app->mainHwnd, &rc);
  int cw = rc.right - rc.left;
  int ch = rc.bottom - rc.top;
  if (app->isDirectStream) {
    KillTimer(app->mainHwnd, kTimerResizeDebounce);
    app->directStream.setFullscreen(wantFullscreen);
    app->directStream.onWindowResized(cw, ch, true);
    if (app->cfg.isAndroidHost() && app->isConnected && isDynamicViewportSyncEnabled(app)) {
      app->directStream.syncWindowResolutionIfDynamic();
    }
  } else {
    syncRdpViewport(app);
    if (app->cfg.width == 0 && app->cfg.height == 0 && app->cfg.dynamicResolution && app->isConnected) {
      SetTimer(app->mainHwnd, kTimerResizeDebounce, 250, nullptr);
    }
  }
  persistViewerConfigToDesktop(app);
  syncInterceptAndHud(app);
  refreshHudState(app);
  if (app->isDirectStream) {
    ::SetFocus(app->mainHwnd);
  } else {
    app->rdp.focusControl();
  }
  syncInterceptAndHud(app);
  app->hud.syncZOrder(true);
}

void fitAndMoveFloatingWindow(ViewerApp* app, int aspectW, int aspectH, bool keepCenter) {
  if (!app || !app->mainHwnd || !app->isFloating) return;
  if (aspectW <= 0 || aspectH <= 0) {
    aspectW = 16;
    aspectH = 9;
  }
  HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (GetMonitorInfoW(hMon, &mi)) {
    workRc = mi.rcWork;
  }
  const int workX = static_cast<int>(workRc.left);
  const int workY = static_cast<int>(workRc.top);
  const int workW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left));
  const int workH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top));
  const int dpi = queryDpiForWindow(app->mainHwnd);

  int targetW = 320;
  int targetH = 180;
  stream::computeFloatingWindowSize(workW, workH, dpi, aspectW, aspectH, app->isFloatingLarge, targetW, targetH);

  const int marginPx = MulDiv(12, dpi, 96);
  const int snapPx = keepCenter ? MulDiv(18, dpi, 96) : 0;
  int desiredX = workX + workW - targetW - marginPx;
  int desiredY = workY + workH - targetH - marginPx;
  RECT wr{};
  if (keepCenter && GetWindowRect(app->mainHwnd, &wr)) {
    const int cx = (wr.left + wr.right) / 2;
    const int cy = (wr.top + wr.bottom) / 2;
    desiredX = cx - targetW / 2;
    desiredY = cy - targetH / 2;
  }

  int nextX = desiredX;
  int nextY = desiredY;
  const stream::FloatingDockEdge dockEdge = app->hud.floatingDockEdge();
  if (dockEdge != stream::FloatingDockEdge::NONE) {
    app->hud.popOutFloatingFromDock();
  }
  stream::clampFloatingPosition(desiredX, desiredY, targetW, targetH, workX, workY, workW, workH, marginPx, snapPx, nextX, nextY);

  SetWindowPos(app->mainHwnd, HWND_TOPMOST, nextX, nextY, targetW, targetH, SWP_NOACTIVATE | SWP_FRAMECHANGED);
  if (app->isDirectStream) {
    KillTimer(app->mainHwnd, kTimerResizeDebounce);
    app->directStream.setFullscreen(false);
    app->directStream.onWindowResized(targetW, targetH, false);
  } else {
    syncRdpViewport(app);
  }
  app->hud.reposition();
}

void focusViewerWindow(ViewerApp* app) {
  if (!app || !app->mainHwnd || !IsWindow(app->mainHwnd)) return;
  HWND hwnd = app->mainHwnd;
  if (IsIconic(hwnd)) {
    ShowWindow(hwnd, SW_RESTORE);
  } else if (!IsWindowVisible(hwnd)) {
    ShowWindow(hwnd, (app->startMaximized && !app->isFullscreen && !app->isFloating) ? SW_SHOWMAXIMIZED : SW_SHOW);
  }

  if (app->isFloating) {
    SetWindowPos(hwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
  }

  if (GetForegroundWindow() != hwnd) {
    const DWORD curTid = GetCurrentThreadId();
    const HWND fgHwnd = GetForegroundWindow();
    const DWORD fgTid = fgHwnd ? GetWindowThreadProcessId(fgHwnd, nullptr) : 0;
    const bool attached = (fgTid != 0 && fgTid != curTid) && AttachThreadInput(curTid, fgTid, TRUE);
    BringWindowToTop(hwnd);
    SetForegroundWindow(hwnd);
    if (attached) {
      AttachThreadInput(curTid, fgTid, FALSE);
    }
  }

  if (GetForegroundWindow() != hwnd && !app->isFloating) {
    SetWindowPos(hwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
    SetWindowPos(hwnd, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
    BringWindowToTop(hwnd);
    SetForegroundWindow(hwnd);
  }

  if (!app->isFloating && !app->hud.isPanelOpen() && !app->isHostUpdating && !app->isReconnecting) {
    if (app->isDirectStream) ::SetFocus(hwnd);
    else app->rdp.focusControl();
  }
  if (app->isFloating && app->hud.floatingDockEdge() != stream::FloatingDockEdge::NONE) {
    app->hud.popOutFloatingFromDock();
  }
  app->hud.syncZOrder(true);
}

void applyFloatingMode(ViewerApp* app, bool wantFloating) {
  if (!app || !app->mainHwnd || app->isFloating == wantFloating) return;
  if (wantFloating) {
    if (app->isDirectStream) {
      app->directStream.setMicrophoneEnabled(false);
      app->interceptor.advanceReleaseGeneration();
      app->directStream.releaseAllHeldKeys();
    } else {
      releaseRemoteModifiersOnTempSuspend(app);
    }
    KillTimer(app->mainHwnd, kTimerResizeDebounce);

    app->preFloatingFullscreen = app->isFullscreen;
    if (!app->preFloatingFullscreen) {
      app->preFloatingPlacement.length = sizeof(WINDOWPLACEMENT);
      GetWindowPlacement(app->mainHwnd, &app->preFloatingPlacement);
    }
    if (IsZoomed(app->mainHwnd) || IsIconic(app->mainHwnd)) {
      ShowWindow(app->mainHwnd, SW_RESTORE);
    }
    app->isFullscreen = false;
    app->isFloatingLarge = false;
    app->isFloating = true;
    app->hud.closePanel();
    syncAndroidBottomNavLayout(app, false, 0);
    app->hud.resetFloatingDockState();

    if (!app->isDirectStream) {
      app->rdp.setSmartSizing(true);
    }
    const DWORD clipFlag = (!app->isDirectStream) ? WS_CLIPCHILDREN : 0;
    LONG style = GetWindowLongW(app->mainHwnd, GWL_STYLE);
    SetWindowLongW(app->mainHwnd, GWL_STYLE, (style & ~WS_OVERLAPPEDWINDOW) | WS_POPUP | clipFlag);
    setWindowCornerPreference(app->mainHwnd, true);

    int aw = 16;
    int ah = 9;
    resolveLockedWindowAspect(app, aw, ah);
    fitAndMoveFloatingWindow(app, aw, ah, false);

    syncInterceptAndHud(app);
    refreshHudState(app);
    app->hud.syncVisibility();
    app->hud.syncZOrder(true);
    return;
  }

  app->isFloating = false;
  syncAndroidBottomNavLayout(app, false, 0);
  app->hud.resetFloatingDockState();
  setWindowCornerPreference(app->mainHwnd, false);
  if (app->preFloatingFullscreen) {
    WINDOWPLACEMENT origSaved = app->savedPlacement;
    SetWindowPos(app->mainHwnd, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
    if (!app->isDirectStream) {
      app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
    }
    applyFullscreenMode(app, true);
    app->savedPlacement = origSaved;
    app->hud.syncVisibility();
    app->hud.syncZOrder(true);
    return;
  }

  const DWORD clipFlag = (!app->isDirectStream) ? WS_CLIPCHILDREN : 0;
  LONG style = GetWindowLongW(app->mainHwnd, GWL_STYLE);
  SetWindowLongW(app->mainHwnd, GWL_STYLE, (style & ~WS_POPUP) | WS_OVERLAPPEDWINDOW | clipFlag);
  SetWindowPos(app->mainHwnd, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_FRAMECHANGED);
  if (app->preFloatingPlacement.length == sizeof(WINDOWPLACEMENT)) {
    SetWindowPlacement(app->mainHwnd, &app->preFloatingPlacement);
  }
  int aw = 0;
  int ah = 0;
  if (resolveLockedWindowAspect(app, aw, ah)) {
    snapWindowToFixedAspect(app, aw, ah);
  }

  RECT rc{};
  GetClientRect(app->mainHwnd, &rc);
  const int cw = std::max<int>(1, rc.right - rc.left);
  const int ch = std::max<int>(1, rc.bottom - rc.top);
  if (app->isDirectStream) {
    KillTimer(app->mainHwnd, kTimerResizeDebounce);
    app->directStream.onWindowResized(cw, ch, IsZoomed(app->mainHwnd) != FALSE);
    if (isDynamicViewportSyncEnabled(app) && app->isConnected) {
      app->directStream.syncWindowResolutionIfDynamic();
    }
    ::SetFocus(app->mainHwnd);
  } else {
    app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
    syncRdpViewport(app);
    if (app->cfg.width == 0 && app->cfg.height == 0 && app->cfg.dynamicResolution && app->isConnected) {
      SetTimer(app->mainHwnd, kTimerResizeDebounce, 250, nullptr);
    }
    app->rdp.focusControl();
  }
  syncInterceptAndHud(app);
  refreshHudState(app);
  app->hud.syncVisibility();
  app->hud.syncZOrder(true);
}

void toggleFloatingWindowSize(ViewerApp* app) {
  if (!app || !app->mainHwnd || !app->isFloating) return;
  app->hud.resetFloatingDockState();
  app->isFloatingLarge = !app->isFloatingLarge;
  int aw = 16;
  int ah = 9;
  resolveLockedWindowAspect(app, aw, ah);
  fitAndMoveFloatingWindow(app, aw, ah, true);
  refreshHudState(app);
  app->hud.syncZOrder(true);
}

void applyRequestedDisplay(ViewerApp* app, int width, int height, int scalePercent) {
  if (!app) return;
  app->cfg.width = width;
  app->cfg.height = height;
  if (width == 0 && height == 0) {
    app->cfg.dynamicResolution = true;
  }
  app->cfg.scalePercent = scalePercent;

  if (app->isDirectStream) {
    app->directStream.updateDisplaySettings(width, height, scalePercent);
    if (app->isFloating) {
      int aw = width;
      int ah = height;
      if (aw <= 0 || ah <= 0) resolveLockedWindowAspect(app, aw, ah);
      fitAndMoveFloatingWindow(app, aw, ah, true);
    } else if (width > 0 && height > 0) {
      snapWindowToFixedAspect(app, width, height);
    }
    persistViewerConfigToDesktop(app);
    refreshHudState(app);
    return;
  }

  const bool wantSmartSizing =
      app->isFloating || stream::shouldUseRdpSmartSizing(width, height, app->cfg.dynamicResolution);
  app->rdp.setDisplayPreferences(width, height, scalePercent, app->cfg.dynamicResolution);
  app->rdp.setSmartSizing(wantSmartSizing);

  uint32_t targetW = static_cast<uint32_t>(width);
  uint32_t targetH = static_cast<uint32_t>(height);
  if (width <= 0 || height <= 0) {
    if (app->isFloating) {
      targetW = static_cast<uint32_t>(std::max<int>(640, app->rdp.currentWidth()));
      targetH = static_cast<uint32_t>(std::max<int>(480, app->rdp.currentHeight()));
    } else {
      RECT rc{};
      GetClientRect(app->mainHwnd, &rc);
      targetW = static_cast<uint32_t>(std::max<int>(640, rc.right - rc.left));
      targetH = static_cast<uint32_t>(std::max<int>(480, rc.bottom - rc.top));
    }
  }
  uint32_t effScale = (scalePercent >= 100) ? static_cast<uint32_t>(scalePercent) : 100u;

  if (app->isConnected) {
    if (!app->rdp.updateDisplaySettings(targetW, targetH, effScale, 100)) {
      app->rdp.reconnect(targetW, targetH);
    }
  }
  if (app->isFloating) {
    int aw = width;
    int ah = height;
    if (aw <= 0 || ah <= 0) resolveLockedWindowAspect(app, aw, ah);
    fitAndMoveFloatingWindow(app, aw, ah, true);
  } else if (width > 0 && height > 0) {
    snapWindowToFixedAspect(app, width, height);
  }
  syncRdpViewport(app);
  persistViewerConfigToDesktop(app);
  refreshHudState(app);
}

void applyRequestedAndroidResolution(ViewerApp* app, const std::string& modeRaw) {
  if (!app) return;
  const std::string mode = stream::normalizeAndroidResolutionMode(modeRaw);
  app->cfg.androidResolutionMode = mode;
  if (mode == "auto") {
    app->cfg.width = 0;
    app->cfg.height = 0;
    app->cfg.dynamicResolution = true;
  } else {
    const int effSW = (app->isDirectStream && app->directStream.hasVideoInfo())
        ? app->directStream.currentCaptureWidth()
        : app->cfg.hostScreenWidth;
    const int effSH = (app->isDirectStream && app->directStream.hasVideoInfo())
        ? app->directStream.currentCaptureHeight()
        : app->cfg.hostScreenHeight;
    if (effSW > 0 && effSH > 0) {
      app->cfg.hostScreenWidth = effSW;
      app->cfg.hostScreenHeight = effSH;
    }
    auto dims = stream::computeAndroidTierDimensions(effSW, effSH, mode);
    app->cfg.width = dims.first;
    app->cfg.height = dims.second;
  }
  if (app->isDirectStream) {
    app->directStream.updateAndroidResolutionMode(mode);
  }
  if (app->isFloating) {
    int aw = app->cfg.width;
    int ah = app->cfg.height;
    if (aw <= 0 || ah <= 0) resolveLockedWindowAspect(app, aw, ah);
    fitAndMoveFloatingWindow(app, aw, ah, true);
  } else if (!app->isFullscreen) {
    int aw = 0, ah = 0;
    if (resolveLockedWindowAspect(app, aw, ah)) {
      snapWindowToFixedAspect(app, aw, ah);
    }
  }
  persistViewerConfigToDesktop(app);
  refreshHudState(app);
}

void applyRequestedLinuxScaleMode(ViewerApp* app, const std::string& modeRaw) {
  if (!app) return;
  const std::string mode = stream::normalizeLinuxScaleMode(modeRaw);
  app->cfg.linuxScaleMode = mode;
  if (app->isDirectStream) {
    app->directStream.updateLinuxScaleMode(mode);
  }
  persistViewerConfigToDesktop(app);
  refreshHudState(app);
}

void applyToggleOrientation(ViewerApp* app) {
  if (!app || !app->mainHwnd) return;
  if (app->cfg.isAndroidHost()) {
    setTransientStatusNotice(app, "Android 设备请在手机端旋转屏幕方向", 3500);
    return;
  }
  if (app->isDirectStream && app->directStream.isActiveDisplayPhysical()) {
    if (!app->cfg.isLinuxHost()) {
      setTransientStatusNotice(app, "物理显示器模式暂不支持直接旋转屏幕方向", 3500);
      return;
    }
    std::string dispId = app->cfg.selectedDisplayId;
    if (dispId.empty()) {
      const auto dl = app->hud.currentDisplayList();
      if (const auto* act = dl.findActive()) dispId = act->id;
    }
    if (dispId.empty() || dispId == "vdd") {
      setTransientStatusNotice(app, "当前显示器暂不支持旋转方向", 3500);
      return;
    }
    auto ov = app->cfg.overrideForDisplay(dispId);
    const int curW = app->directStream.currentWidth() > 0 ? app->directStream.currentWidth() : (ov.width > 0 ? ov.width : 1920);
    const int curH = app->directStream.currentHeight() > 0 ? app->directStream.currentHeight() : (ov.height > 0 ? ov.height : 1080);
    const bool wantPortrait = !(curH > curW);
    int nextW = curW, nextH = curH;
    stream::computeRotatedStreamDimensions(curW, curH, wantPortrait, nextW, nextH);

    if (ov.followWindow && !app->isFullscreen && !app->isFloating) {
      if (IsZoomed(app->mainHwnd)) {
        ShowWindow(app->mainHwnd, SW_RESTORE);
      }
      RECT wr{}, cr{};
      if (GetWindowRect(app->mainHwnd, &wr) && GetClientRect(app->mainHwnd, &cr)) {
        const int frameW = std::max<int>(0, (wr.right - wr.left) - (cr.right - cr.left));
        const int frameH = std::max<int>(0, (wr.bottom - wr.top) - (cr.bottom - cr.top));
        const int curCW = std::max<int>(1, cr.right - cr.left);
        const int curCH = std::max<int>(1, cr.bottom - cr.top);
        HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
        MONITORINFO mi{sizeof(mi)};
        RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
        if (GetMonitorInfoW(hMon, &mi)) workRc = mi.rcWork;
        const int maxClientW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left) - frameW);
        const int maxClientH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top) - frameH);
        const double ratio = static_cast<double>(nextW) / static_cast<double>(nextH);
        const int desiredCW = static_cast<int>(std::lround(std::sqrt(static_cast<double>(curCW) * curCH * ratio)));
        int nextCW = curCW, nextCH = curCH;
        stream::fitClientSizeToAspectInBounds(desiredCW, 0, nextW, nextH, maxClientW, maxClientH, nextCW, nextCH);
        const int nextWinW = nextCW + frameW;
        const int nextWinH = nextCH + frameH;
        const int cx = (wr.left + wr.right) / 2;
        const int cy = (wr.top + wr.bottom) / 2;
        const int minX = static_cast<int>(workRc.left);
        const int minY = static_cast<int>(workRc.top);
        const int maxX = std::max<int>(minX, static_cast<int>(workRc.right) - nextWinW);
        const int maxY = std::max<int>(minY, static_cast<int>(workRc.bottom) - nextWinH);
        SetWindowPos(app->mainHwnd, nullptr,
                     std::clamp(cx - nextWinW / 2, minX, maxX),
                     std::clamp(cy - nextWinH / 2, minY, maxY),
                     nextWinW, nextWinH, SWP_NOZORDER | SWP_NOACTIVATE);
        KillTimer(app->mainHwnd, kTimerResizeDebounce);
        app->directStream.onWindowResized(nextCW, nextCH, false);
        if (app->isConnected) {
          app->directStream.syncWindowResolutionIfDynamic(true);
        }
        refreshHudState(app);
        return;
      }
    }

    app->cfg.selectedDisplayId = dispId;
    app->cfg.setDisplayOverride(dispId, nextW, nextH, ov.scalePercent, false);
    app->directStream.selectDisplay(dispId, nextW, nextH, ov.scalePercent, false);
    if (app->isFloating) {
      fitAndMoveFloatingWindow(app, nextW, nextH, true);
    } else if (!app->isFullscreen) {
      snapWindowToFixedAspect(app, nextW, nextH);
    }
    persistViewerConfigToDesktop(app);
    refreshHudState(app);
    return;
  }
  const int curStreamW = app->isDirectStream ? app->directStream.currentWidth() : app->rdp.currentWidth();
  const int curStreamH = app->isDirectStream ? app->directStream.currentHeight() : app->rdp.currentHeight();
  int curW = (curStreamW > 0) ? curStreamW : app->cfg.width;
  int curH = (curStreamH > 0) ? curStreamH : app->cfg.height;
  if (curW <= 0 || curH <= 0) {
    RECT cr{};
    if (GetClientRect(app->mainHwnd, &cr)) {
      curW = std::max<int>(640, cr.right - cr.left);
      curH = std::max<int>(480, cr.bottom - cr.top);
    } else {
      curW = 1920;
      curH = 1080;
    }
  }
  const bool wantPortrait = !(curH > curW);
  int nextW = curW;
  int nextH = curH;
  stream::computeRotatedStreamDimensions(curW, curH, wantPortrait, nextW, nextH);

  if ((app->cfg.width > 0 && app->cfg.height > 0) || app->isFullscreen || app->isFloating) {
    applyRequestedDisplay(app, nextW, nextH, app->cfg.scalePercent);
    return;
  }

  if (IsZoomed(app->mainHwnd)) {
    ShowWindow(app->mainHwnd, SW_RESTORE);
  }
  RECT wr{}, cr{};
  if (!GetWindowRect(app->mainHwnd, &wr) || !GetClientRect(app->mainHwnd, &cr)) {
    applyRequestedDisplay(app, nextW, nextH, app->cfg.scalePercent);
    return;
  }
  const int navH = currentAndroidBottomNavReservePx(app);
  const int frameW = std::max<int>(0, (wr.right - wr.left) - (cr.right - cr.left));
  const int frameH = std::max<int>(0, (wr.bottom - wr.top) - (cr.bottom - cr.top)) + navH;
  const int curCW = std::max<int>(1, cr.right - cr.left);
  const int curCH = std::max<int>(1, (cr.bottom - cr.top) - navH);

  HMONITOR hMon = MonitorFromWindow(app->mainHwnd, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (GetMonitorInfoW(hMon, &mi)) {
    workRc = mi.rcWork;
  }
  const int maxClientW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left) - frameW);
  const int maxClientH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top) - frameH);

  int aspectW = nextW;
  int aspectH = nextH;
  if ((curCH > curCW) == wantPortrait && curCW != curCH) {
    aspectW = curCH;
    aspectH = curCW;
  }
  const double ratio = static_cast<double>(aspectW) / static_cast<double>(aspectH);
  const int desiredCW = static_cast<int>(std::lround(std::sqrt(static_cast<double>(curCW) * curCH * ratio)));
  int nextCW = curCW;
  int nextCH = curCH;
  stream::fitClientSizeToAspectInBounds(desiredCW, 0, aspectW, aspectH, maxClientW, maxClientH, nextCW, nextCH);

  const int nextWinW = nextCW + frameW;
  const int nextWinH = nextCH + frameH;
  const int cx = (wr.left + wr.right) / 2;
  const int cy = (wr.top + wr.bottom) / 2;
  const int minX = static_cast<int>(workRc.left);
  const int minY = static_cast<int>(workRc.top);
  const int maxX = std::max<int>(minX, static_cast<int>(workRc.right) - nextWinW);
  const int maxY = std::max<int>(minY, static_cast<int>(workRc.bottom) - nextWinH);
  const int nextX = std::clamp(cx - nextWinW / 2, minX, maxX);
  const int nextY = std::clamp(cy - nextWinH / 2, minY, maxY);
  SetWindowPos(app->mainHwnd, nullptr, nextX, nextY, nextWinW, nextWinH, SWP_NOZORDER | SWP_NOACTIVATE);

  if (app->isDirectStream) {
    KillTimer(app->mainHwnd, kTimerResizeDebounce);
    app->directStream.onWindowResized(nextCW, nextCH, false);
    if (app->isConnected) {
      app->directStream.syncWindowResolutionIfDynamic();
    }
  } else {
    syncRdpViewport(app);
    if (app->isConnected) {
      const uint32_t effScale = (app->cfg.scalePercent >= 100) ? static_cast<uint32_t>(app->cfg.scalePercent) : 100u;
      app->rdp.updateDisplaySettings(
          static_cast<uint32_t>(std::max<int>(640, nextCW)),
          static_cast<uint32_t>(std::max<int>(480, nextCH)),
          effScale,
          100);
    }
  }
  refreshHudState(app);
}

LRESULT CALLBACK mainWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  ViewerApp* app = g_app;
  if (app && app->isDirectStream) {
    if (!app->hud.isPanelOpen() && !app->isHostUpdating && !app->isFloating) {
      LRESULT navRes = 0;
      if (app->hud.handleBottomNavMouseMessage(hwnd, msg, wp, lp, navRes)) {
        return navRes;
      }
    }
    LRESULT dsRes = 0;
    if (app->directStream.handleWindowMessage(hwnd, msg, wp, lp, dsRes, app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating)) {
      return dsRes;
    }
  } else if (app && app->rdp.isUpscaling()) {
    LRESULT rdpRes = 0;
    if (app->rdp.handleUpscaleWindowMessage(hwnd, msg, wp, lp, rdpRes, app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating)) {
      return rdpRes;
    }
  }
  switch (msg) {
    case WM_ERASEBKGND:
      if (app && app->isDirectStream) {
        return 1;
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_PAINT:
      if (app && app->isDirectStream) {
        ValidateRect(hwnd, nullptr);
        app->directStream.onPaint();
        return 0;
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_SIZE:
      if (app) {
        if (wp == SIZE_MINIMIZED) {
          KillTimer(hwnd, kTimerResizeDebounce);
          if (app->isDirectStream) app->directStream.onFocusChanged(false);
          else app->rdp.syncUpscaleVisibility(false);
          app->hud.closePanel();
          app->hud.syncVisibility();
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
        } else {
          int w = LOWORD(lp);
          int h = HIWORD(lp);
          if (app->isDirectStream) {
            const bool maximizedNow = (wp == SIZE_MAXIMIZED);
            app->directStream.onWindowResized(w, h, maximizedNow);
            if (maximizedNow || app->isFloating) {
              KillTimer(hwnd, kTimerResizeDebounce);
              if (maximizedNow && !app->isFloating && isDynamicViewportSyncEnabled(app) && app->isConnected) {
                app->directStream.syncWindowResolutionIfDynamic();
              }
            } else if (isDynamicViewportSyncEnabled(app) && app->isConnected &&
                       app->sizingStartCW == 0 && app->sizingStartCH == 0) {
              SetTimer(hwnd, kTimerResizeDebounce, 260, nullptr);
            }
          } else {
            syncRdpViewport(app);
            if (!app->isFloating && app->cfg.width == 0 && app->cfg.height == 0 && app->cfg.dynamicResolution && app->isConnected) {
              SetTimer(hwnd, kTimerResizeDebounce, 350, nullptr);
            }
          }
          app->hud.reposition();
          app->hud.syncVisibility();
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
        }
      }
      return 0;

    case WM_MOUSEACTIVATE:
      if (app && !app->isDirectStream) {
        app->rdp.syncThreadModifierKeyState("main_mouseactivate");
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_ACTIVATE:
      if (app) {
        if (!app->isDirectStream) {
          app->rdp.syncThreadModifierKeyState(LOWORD(wp) == WA_INACTIVE ? "wm_activate_inactive" : "wm_activate_active");
        }
        if (LOWORD(wp) == WA_INACTIVE) {
          HWND nextHwnd = reinterpret_cast<HWND>(lp);
          if (app->tempInterceptSuspended && !isInternalHudWindow(app, nextHwnd)) {
            app->suspendedLostFocus = true;
          }
          if (app->isDirectStream) app->directStream.onFocusChanged(false);
          else app->rdp.notifyUpscaleFocusLost();
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
          app->hud.syncZOrder(true);
          if (!isInternalHudWindow(app, nextHwnd)) {
            PostMessageW(hwnd, kMsgResyncIntercept, 0, 0);
          }
        } else {
          if (app->tempInterceptSuspended && app->suspendedLostFocus && !app->hud.isPanelOpen()) {
            setTempInterceptSuspended(app, false, "wm_activate");
          }
          if (!app->isFloating && !app->hud.isPanelOpen() && !app->isHostUpdating && !app->isReconnecting) {
            if (app->isDirectStream) ::SetFocus(hwnd);
            else app->rdp.focusControl();
          }
          app->rdp.syncUpscalePlacement();
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
          app->hud.syncZOrder(true);
          PostMessageW(hwnd, kMsgResyncIntercept, 1, 0);
        }
      }
      return 0;

    case WM_ACTIVATEAPP:
      if (app) {
        if (!app->isDirectStream) {
          app->rdp.syncThreadModifierKeyState(wp == FALSE ? "wm_activateapp_false" : "wm_activateapp_true");
        }
        if (wp == FALSE) {
          if (app->tempInterceptSuspended) {
            app->suspendedLostFocus = true;
          }
          if (app->isDirectStream) {
            app->directStream.onFocusChanged(false);
          } else {
            app->rdp.notifyUpscaleFocusLost();
          }
        } else if (app->tempInterceptSuspended && app->suspendedLostFocus && !app->hud.isPanelOpen()) {
          setTempInterceptSuspended(app, false, "wm_activateapp");
        }
        syncInterceptAndHud(app);
        app->hud.syncZOrder(true);
        if (wp != FALSE) {
          PostMessageW(hwnd, kMsgResyncIntercept, 1, 0);
        } else {
          PostMessageW(hwnd, kMsgResyncIntercept, 0, 0);
        }
      }
      return 0;

    case WM_SETFOCUS:
      if (app) {
        if (!app->isDirectStream) {
          app->rdp.syncThreadModifierKeyState("wm_setfocus");
        }
        if (app->tempInterceptSuspended && app->suspendedLostFocus && !app->hud.isPanelOpen()) {
          setTempInterceptSuspended(app, false, "wm_setfocus");
        }
        if (!app->isFloating && !app->hud.isPanelOpen() && !app->isHostUpdating && !app->isReconnecting) {
          if (app->isDirectStream) app->directStream.onFocusChanged(true);
          else app->rdp.focusControl();
        }
        syncInterceptAndHud(app);
        app->hud.syncZOrder();
      }
      return 0;

    case WM_KILLFOCUS:
      if (app) {
        if (!app->isDirectStream) {
          app->rdp.syncThreadModifierKeyState("wm_killfocus");
        }
        HWND nextFocus = reinterpret_cast<HWND>(wp);
        if (!nextFocus || (nextFocus != hwnd && !IsChild(hwnd, nextFocus))) {
          if (app->tempInterceptSuspended && !isInternalHudWindow(app, nextFocus)) {
            app->suspendedLostFocus = true;
          }
          if (app->isDirectStream) app->directStream.onFocusChanged(false);
          else app->rdp.notifyUpscaleFocusLost();
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
          if (!isInternalHudWindow(app, nextFocus)) {
            app->hud.syncZOrder(true);
          }
        } else if (!app->isDirectStream && nextFocus && IsChild(hwnd, nextFocus)) {
          // Ensure our WH_KEYBOARD_LL stays ahead of MsTscAx after IHWindowClass focus acquisition.
          PostMessageW(hwnd, kMsgResyncIntercept, 1, 0);
        }
      }
      return 0;

    case WM_SIZING:
      if (app && !app->isFullscreen && !IsZoomed(hwnd)) {
        int aspectW = 0, aspectH = 0;
        if (resolveLockedWindowAspect(app, aspectW, aspectH)) {
          RECT* dragRc = reinterpret_cast<RECT*>(lp);
          RECT wr{}, cr{};
          if (dragRc && GetWindowRect(hwnd, &wr) && GetClientRect(hwnd, &cr)) {
            const int navH = currentAndroidBottomNavReservePx(app);
            const int frameW = std::max<int>(0, (wr.right - wr.left) - (cr.right - cr.left));
            const int frameH = std::max<int>(0, (wr.bottom - wr.top) - (cr.bottom - cr.top)) + navH;
            HMONITOR hMon = MonitorFromRect(dragRc, MONITOR_DEFAULTTONEAREST);
            MONITORINFO mi{sizeof(mi)};
            int maxWorkW = 0, maxWorkH = 0;
            if (GetMonitorInfoW(hMon, &mi)) {
              maxWorkW = mi.rcWork.right - mi.rcWork.left;
              maxWorkH = mi.rcWork.bottom - mi.rcWork.top;
            }
            stream::adjustWindowRectForAspectRatio(
                static_cast<int>(wp),
                dragRc->left, dragRc->top, dragRc->right, dragRc->bottom,
                aspectW, aspectH,
                frameW, frameH,
                app->sizingStartCW > 0 ? app->sizingStartCW : (cr.right - cr.left),
                app->sizingStartCH > 0 ? std::max<int>(1, app->sizingStartCH - navH) : std::max<int>(1, (cr.bottom - cr.top) - navH),
                app->sizingCornerWidthDrives,
                maxWorkW, maxWorkH);
            return TRUE;
          }
        }
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_ENABLE:
    case WM_ENTERMENULOOP:
    case WM_EXITMENULOOP:
    case WM_ENTERSIZEMOVE:
    case WM_EXITSIZEMOVE:
      if (msg == WM_ENTERMENULOOP) {
        logViewer("[wnd] WM_ENTERMENULOOP isPopup=%d", static_cast<int>(wp));
      }
      if (msg == WM_ENTERSIZEMOVE && app) {
        RECT cr{};
        if (GetClientRect(hwnd, &cr)) {
          app->sizingStartCW = std::max<int>(1, cr.right - cr.left);
          app->sizingStartCH = std::max<int>(1, cr.bottom - cr.top);
        }
        app->sizingCornerWidthDrives = -1;
      }
      if (msg == WM_EXITSIZEMOVE && app) {
        app->sizingStartCW = 0;
        app->sizingStartCH = 0;
        app->sizingCornerWidthDrives = -1;
        if (!app->isFloating && app->isDirectStream && app->isConnected &&
            isDynamicViewportSyncEnabled(app)) {
          KillTimer(hwnd, kTimerResizeDebounce);
          if (!app->directStream.syncWindowResolutionIfDynamic() &&
              app->hostDiscreteResolution &&
              app->directStream.hasVideoInfo()) {
            snapWindowToHostStreamAspect(
                app,
                app->directStream.currentWidth(),
                app->directStream.currentHeight(),
                app->directStream.currentCaptureWidth(),
                app->directStream.currentCaptureHeight());
          }
        }
      }
      if (app) {
        syncInterceptAndHud(app);
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_SYSCOMMAND:
      if ((wp & 0xFFF0) == SC_KEYMENU && lp == 0 && app &&
          (app->interceptor.isActive() || app->tempInterceptSuspended)) {
        logViewer("[wnd] suppress SC_KEYMENU wp=0x%llX", static_cast<unsigned long long>(wp));
        return 0;
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_MOVE:
      if (app) {
        if (!app->isDirectStream) app->rdp.syncUpscalePlacement();
        app->hud.reposition();
      }
      return 0;

    case WM_WINDOWPOSCHANGED:
      if (app) {
        if (!app->isDirectStream) app->rdp.syncUpscalePlacement();
        app->hud.reposition();
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_SHOWWINDOW:
      if (app) {
        if (!app->isDirectStream) app->rdp.syncUpscaleVisibility(wp != FALSE);
        app->hud.setOwnerVisible(wp != FALSE);
      }
      break;

    case WM_TIMER:
      if (app) {
        if (wp == kTimerResizeDebounce) {
          KillTimer(hwnd, kTimerResizeDebounce);
          if (!app->isFloating && isDynamicViewportSyncEnabled(app) && app->isConnected &&
              app->sizingStartCW == 0 && app->sizingStartCH == 0) {
            if (app->isDirectStream) {
              if (!app->directStream.syncWindowResolutionIfDynamic() &&
                  app->hostDiscreteResolution &&
                  app->directStream.hasVideoInfo()) {
                snapWindowToHostStreamAspect(
                    app,
                    app->directStream.currentWidth(),
                    app->directStream.currentHeight(),
                    app->directStream.currentCaptureWidth(),
                    app->directStream.currentCaptureHeight());
              }
            } else {
              RECT rc{};
              GetClientRect(hwnd, &rc);
              int w = std::max<int>(640, rc.right - rc.left);
              int h = std::max<int>(480, rc.bottom - rc.top);
              uint32_t effScale = (app->cfg.scalePercent >= 100) ? static_cast<uint32_t>(app->cfg.scalePercent) : 100u;
              app->rdp.updateDisplaySettings(static_cast<uint32_t>(w), static_cast<uint32_t>(h), effScale, 100);
              refreshHudState(app);
            }
          }
        } else if (wp == kTimerPostLoginSync) {
          KillTimer(hwnd, kTimerPostLoginSync);
          if (app->isConnected) {
            uint32_t targetW = static_cast<uint32_t>(app->rdp.currentWidth());
            uint32_t targetH = static_cast<uint32_t>(app->rdp.currentHeight());
            if (app->cfg.width > 0 && app->cfg.height > 0) {
              targetW = static_cast<uint32_t>(app->cfg.width);
              targetH = static_cast<uint32_t>(app->cfg.height);
            } else if (!app->isFloating && app->cfg.dynamicResolution) {
              RECT rc{};
              GetClientRect(hwnd, &rc);
              targetW = static_cast<uint32_t>(std::max<int>(640, rc.right - rc.left));
              targetH = static_cast<uint32_t>(std::max<int>(480, rc.bottom - rc.top));
            }
            uint32_t effScale = (app->cfg.scalePercent >= 100) ? static_cast<uint32_t>(app->cfg.scalePercent) : 100u;
            app->rdp.updateDisplaySettings(targetW, targetH, effScale, 100);
            app->rdp.setSmartSizing(app->isFloating || stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
            syncRdpViewport(app);
            syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
            if (!app->isDirectStream) {
              app->interceptor.promoteHookToFront();
            }
            refreshHudState(app);
          }
        } else if (wp == kTimerFocusGuard) {
          if (app->isDirectStream) app->hud.updateMicrophone(app->directStream.microphoneState());
          if (app->tempInterceptSuspended) {
            HWND fg = GetForegroundWindow();
            if (!isInternalHudWindow(app, fg)) {
              app->suspendedLostFocus = true;
            } else if (app->suspendedLostFocus && !app->hud.isPanelOpen() &&
                       ShortcutInterceptor::isWindowFocusEligible(app->mainHwnd, app->isConnected, false, nullptr)) {
              setTempInterceptSuspended(app, false, "focus_guard");
            }
          }
          syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
          if ((app->isHostUpdating || app->isReconnecting || (!app->isConnected && app->isConnecting)) &&
              app->hostUpdatingStartedTick > 0) {
            int nextSec = static_cast<int>((GetTickCount64() - app->hostUpdatingStartedTick) / 1000ULL);
            if (nextSec > app->hostUpdatingWaitSec) {
              app->hostUpdatingWaitSec = nextSec;
              refreshHudState(app);
            }
          }
          app->hud.syncZOrder();
          app->hud.tickElapsed();
        } else if (wp == kTimerStreamAutoRecover) {
          if (app && !app->userClosed && !app->isSessionEnded && app->isReconnecting && !app->isHostUpdating && !app->isConnected) {
            app->ctrl.sendRetryReconnect();
          } else {
            KillTimer(hwnd, kTimerStreamAutoRecover);
          }
        } else if (wp == kTimerRdpAutoRecover) {
          KillTimer(hwnd, kTimerRdpAutoRecover);
          if (app && !app->isDirectStream && !app->userClosed && !app->isSessionEnded && !app->rdp.isConnected()) {
            app->isConnecting = true;
            refreshHudState(app);
            app->rdp.reconnectTarget(
                app->cfg.host,
                app->cfg.port,
                static_cast<uint32_t>(app->rdp.currentWidth()),
                static_cast<uint32_t>(app->rdp.currentHeight()));
          }
        } else if (wp == kTimerResizeNoticeClear) {
          KillTimer(hwnd, kTimerResizeNoticeClear);
          bool cleared = false;
          if (app->isAdaptingResolution) {
            app->isAdaptingResolution = false;
            if (app->statusNotice.rfind("正在适配分辨率", 0) == 0) {
              app->statusNotice.clear();
            }
            cleared = true;
          }
          if (app->transientNoticeActive) {
            app->transientNoticeActive = false;
            if (!app->isHostUpdating && !app->isReconnecting && !app->isSessionEnded && !app->statusNotice.empty()) {
              app->statusNotice.clear();
              cleared = true;
            }
          }
          if (cleared) {
            refreshHudState(app);
          }
        }
      }
      return 0;

    case kMsgHookScanCode:
      if (app && !app->viewOnly) {
        UINT vk = 0;
        LONG sc = 0;
        bool isUp = false;
        bool altDown = false;
        uint32_t pktGen = 0;
        ldq_viewer::ShortcutInterceptor::unpackForwardParams(wp, lp, vk, sc, isUp, altDown, &pktGen);
        const uint32_t curGen = app->interceptor.releaseGeneration();
        if (ldq_viewer::ShortcutInterceptor::shouldDropForwardedKey(
                isUp, app->interceptor.isActive(), pktGen, curGen)) {
          logViewer("[hook] dropped stale forwarded key-down vk=0x%X sc=0x%lX pktGen=%u curGen=%u active=%d",
                    vk, static_cast<unsigned long>(sc), pktGen, curGen, app->interceptor.isActive() ? 1 : 0);
          return 0;
        }
        if (app->isDirectStream) {
          app->directStream.onHookScanCode(
              static_cast<uint16_t>(sc & 0xFF),
              (sc & 0x100) != 0,
              !isUp);
        } else {
          app->rdp.sendHookKey(vk, sc, isUp, altDown);
        }
      }
      return 0;

    case kMsgToggleFullscreen:
      if (app) {
        applyFullscreenMode(app, !app->isFullscreen);
      }
      return 0;

    case kMsgOpenHudPanel:
      if (app) {
        app->hud.openControlPanel();
        if (app->isDirectStream) {
          app->interceptor.advanceReleaseGeneration();
          app->directStream.releaseAllHeldKeys();
        } else {
          app->rdp.focusHostWindow();
        }
        syncInterceptAndHud(app);
        app->hud.syncZOrder();
      }
      return 0;

    case kMsgResyncIntercept:
      if (app) {
        syncInterceptAndHud(app);
        if (wp != 0) {
          app->interceptor.promoteHookToFront();
        }
        app->hud.syncZOrder();
      }
      return 0;

    case kMsgToggleTempIntercept:
      if (app) {
        if (wp == 1) {
          setTempInterceptSuspended(app, false, "canvas_click");
        } else {
          setTempInterceptSuspended(app, !app->tempInterceptSuspended, "ctrl_alt_chord");
        }
      }
      return 0;

    case kMsgStreamEvent:
      if (app) {
        std::vector<StreamUiEvent> evs;
        {
          std::lock_guard<std::mutex> lk(app->streamEvMu);
          evs.swap(app->pendingStreamEvs);
        }
        for (const auto& ev : evs) {
          switch (ev.kind) {
            case StreamUiEvent::Kind::CONNECTED: {
              const bool wasConnected = app->isConnected;
              clearHostUpdatingState(app);
              clearSessionEndedState(app);
              app->isConnecting = false;
              app->isConnected = true;
              app->isAdaptingResolution = false;
              app->hostDiscreteResolution = ev.discreteResolution;
              KillTimer(hwnd, kTimerResizeNoticeClear);
              app->transientNoticeActive = false;
              app->statusNotice.clear();
              if (app->cfg.isAndroidHost() && ev.captureW > 0 && ev.captureH > 0 &&
                  (app->cfg.hostScreenWidth != ev.captureW || app->cfg.hostScreenHeight != ev.captureH)) {
                app->cfg.hostScreenWidth = ev.captureW;
                app->cfg.hostScreenHeight = ev.captureH;
                persistViewerConfigToDesktop(app);
              }
              if (!wasConnected && app->cfg.isAndroidHost() && app->isDirectStream) {
                if (app->cfg.androidKeepUnlocked) {
                  app->directStream.sendSpecialAction(stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON);
                }
                if (app->cfg.androidDimScreen) {
                  app->directStream.sendSpecialAction(stream::SPECIAL_ANDROID_DIM_SCREEN_ON);
                }
              }
              if (!app->isFloating) {
                int aw = 0, ah = 0;
                if (resolveLockedWindowAspect(app, aw, ah)) {
                  snapWindowToFixedAspect(app, aw, ah);
                  KillTimer(hwnd, kTimerResizeDebounce);
                } else if (ev.discreteResolution &&
                           isDynamicViewportSyncEnabled(app) &&
                           !app->isFullscreen &&
                           !IsZoomed(hwnd) &&
                           !IsIconic(hwnd) &&
                           app->sizingStartCW == 0 &&
                           app->sizingStartCH == 0) {
                  snapWindowToHostStreamAspect(app, ev.width, ev.height, ev.captureW, ev.captureH);
                }
                if (!wasConnected) {
                  app->directStream.syncWindowResolutionIfDynamic();
                }
              } else {
                int aw = 16, ah = 9;
                if (resolveLockedWindowAspect(app, aw, ah)) {
                  fitAndMoveFloatingWindow(app, aw, ah, true);
                }
              }
              syncInterceptAndHud(app);
          if (app->isDirectStream && app->cfg.isAndroidHost()) {
            app->directStream.syncLocalImeState(app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating);
          }
              refreshHudState(app);
              app->hud.updateStreamStats(0.0, 0.0, ev.codecTag, 0);
              PostMessageW(hwnd, kMsgResyncIntercept, 0, 0);
              break;
            }
            case StreamUiEvent::Kind::HOST_UPDATING: {
              enterHostUpdatingState(app, 0, ev.message);
              break;
            }
            case StreamUiEvent::Kind::AWAITING_CONSENT: {
              if (!app->isConnected && !app->isSessionEnded && !app->isHostUpdating) {
                app->isConnecting = true;
                app->isReconnecting = false;
                KillTimer(hwnd, kTimerStreamAutoRecover);
                app->statusNotice = !ev.message.empty()
                    ? ("等待 " + ev.message + " 确认屏幕共享…")
                    : "等待对方确认屏幕共享…";
                refreshHudState(app);
              }
              break;
            }
            case StreamUiEvent::Kind::SESSION_ENDED: {
              enterSessionEndedState(app, ev.reason, ev.by, ev.message);
              break;
            }
            case StreamUiEvent::Kind::RESIZING: {
              app->isAdaptingResolution = true;
              app->transientNoticeActive = false;
              char buf[96];
              std::snprintf(buf, sizeof(buf), "正在适配分辨率 %d×%d，画面将短暂刷新...", ev.width, ev.height);
              app->statusNotice = buf;
              SetTimer(hwnd, kTimerResizeNoticeClear, 8000, nullptr);
              if (app->isFloating && ev.width > 0 && ev.height > 0) {
                fitAndMoveFloatingWindow(app, ev.width, ev.height, true);
              }
              refreshHudState(app);
              if (!app->isFloating) {
                app->hud.showToast(app->statusNotice, ldq_viewer::hud_fmt::HudNoticeTone::Warning, 3500);
              }
              break;
            }
            case StreamUiEvent::Kind::STATS:
              app->hud.updateStreamStats(ev.fps, ev.rxMbps, ev.codecTag, ev.retransTotal);
              break;
            case StreamUiEvent::Kind::DISPLAY_LIST:
              app->hud.updateDisplayList(ev.displayList);
              break;
            case StreamUiEvent::Kind::ENCODER_LIST:
              app->hud.updateEncoderList(ev.encoderList);
              if (ev.encoderList.detected && !app->cfg.isAndroidHost() && !app->cfg.isMacHost()) {
                ldq_viewer::HostVideoEncoderCapabilities caps{};
                caps.supported = true;
                caps.detected = true;
                caps.cpuAvailable = ev.encoderList.cpuAvailable;
                for (const auto& hw : ev.encoderList.hardwareEncoders) {
                  ldq_viewer::HostHardwareEncoderItem item{};
                  item.id = ldq_viewer::normalizeViewerVideoEncoder(hw.id);
                  item.vendor = hw.vendor;
                  item.adapterName = hw.adapterName;
                  item.encoderName = hw.encoderName;
                  item.supportsHevc = hw.supportsHevc;
                  item.supportsH264 = hw.supportsH264;
                  if (!item.id.empty()) {
                    caps.hardwareEncoders.push_back(std::move(item));
                  }
                }
                if (!ldq_viewer::videoEncoderCapabilitiesEqual(app->cfg.hostVideoEncoders, caps)) {
                  app->cfg.hostVideoEncoders = std::move(caps);
                  persistViewerConfigToDesktop(app);
                }
              }
              break;
            case StreamUiEvent::Kind::DISCONNECTED:
            case StreamUiEvent::Kind::FATAL_ERROR:
              if (!app->userClosed && !app->isHostUpdating && !app->isSessionEnded) {
                const std::string fallbackMsg = ev.message.empty()
                    ? "网络波动，正在尝试恢复"
                    : ev.message;
                enterReconnectingState(app, fallbackMsg);
              }
              break;
          }
        }
      }
      return 0;

    case kMsgCtrlUpdate:
      if (app) {
        std::vector<ControlMessage> batch;
        {
          std::lock_guard<std::mutex> lk(app->msgMu);
          batch.swap(app->pendingMsgs);
        }
        for (const auto& m : batch) {
          if (m.cmd == "stats") {
            app->telemetry = m.telemetry;
            if (m.telemetry.hasTheme) {
              if (!m.telemetry.themeMode.empty()) {
                app->cfg.themeMode = ldq_viewer::normalizeViewerThemeMode(m.telemetry.themeMode);
              }
              const bool nextLight = m.telemetry.lightTheme;
              if (nextLight != app->cfg.lightTheme) {
                app->cfg.lightTheme = nextLight;
                applyViewerWindowTheme(hwnd, nextLight);
                app->hud.setLightTheme(nextLight);
              }
            }
            if (m.telemetry.hasUiFont && m.telemetry.uiFont != app->cfg.uiFont) {
              app->cfg.uiFont = m.telemetry.uiFont;
              app->hud.setUiFont(app->cfg.uiFont);
            }
            if (m.telemetry.hasNetworkConfig) {
              app->cfg.sessionProtocol = m.telemetry.sessionProtocol;
              app->cfg.transportMode = m.telemetry.transportMode;
            }
            if (m.telemetry.hasAutoSwitchRelay) {
              app->cfg.autoSwitchRelay = m.telemetry.autoSwitchRelay;
            }
            if (m.telemetry.hasAggressivePunch) {
              app->cfg.aggressivePunch = m.telemetry.aggressivePunch;
            }
            if (m.telemetry.hasIdlePrewarmMode) {
              app->cfg.idlePrewarmMode = m.telemetry.idlePrewarmMode;
            }
            if (m.telemetry.hasPunchStrength) {
              app->cfg.punchStrength = m.telemetry.punchStrength;
            }
            if (!m.telemetry.tunnelServer.empty()) {
              app->cfg.tunnelServer = m.telemetry.tunnelServer;
            }
            if (m.telemetry.tunnelPort > 0) {
              app->cfg.tunnelPort = m.telemetry.tunnelPort;
            }
            if (!m.telemetry.tunnelRoom.empty()) {
              app->cfg.tunnelRoom = m.telemetry.tunnelRoom;
            }
            app->cfg.hasTunnelToken = app->cfg.hasTunnelToken || m.telemetry.hasTunnelToken;
            app->cfg.hasPassword = app->cfg.hasPassword || m.telemetry.hasPassword;
            if (!m.telemetry.host.empty() && app->cfg.transportMode == "DIRECT_TCP") {
              app->cfg.host = m.telemetry.host;
            }
            if (m.telemetry.port > 0 && app->cfg.transportMode == "DIRECT_TCP") {
              app->cfg.port = m.telemetry.port;
            }
            if (m.telemetry.hasRelayPoolIds) {
              app->cfg.relayPoolIds = m.telemetry.relayPoolIds;
            }
            if (m.telemetry.hasRelayPool) {
              app->cfg.relayPool = m.telemetry.relayPool;
            }
            if (m.telemetry.hasPortForwards) {
              app->cfg.portForwards = m.telemetry.portForwards;
            }
            if (m.telemetry.notice != app->lastTelemetryNotice) {
              app->lastTelemetryNotice = m.telemetry.notice;
              if (!m.telemetry.notice.empty() && !app->transientNoticeActive) {
                const bool isLaunchNotice =
                    (m.telemetry.notice == "已启动视频串流远控" || m.telemetry.notice == "已启动 RDP 远控");
                const auto tone = ldq_viewer::hud_fmt::classifyStatusNoticeTone(
                    m.telemetry.notice, app->isAdaptingResolution, app->tempInterceptSuspended);
                if (tone != ldq_viewer::hud_fmt::HudNoticeTone::Info || !app->isConnected) {
                  app->statusNotice = m.telemetry.notice;
                } else if (!isLaunchNotice) {
                  setTransientStatusNotice(app, m.telemetry.notice, 3500);
                }
              }
            }
            refreshHudState(app);
          } else if (m.cmd == "route_switch_failed") {
            setTransientStatusNotice(app, m.message.empty() ? "切换线路失败" : m.message, 5000);
          } else if (m.cmd == "port_forwards_failed") {
            setTransientStatusNotice(app, m.message.empty() ? "端口映射设置失败" : m.message, 5000);
          } else if (m.cmd == "file_transfer_notice") {
            if (!m.message.empty()) {
              setTransientStatusNotice(app, m.message, 4500);
            }
          } else if (m.cmd == "host_updating") {
            enterHostUpdatingState(app, m.waitSec, m.message);
          } else if (m.cmd == "session_ended") {
            enterSessionEndedState(app, m.sessionEndedReason, m.sessionEndedBy, m.message);
          } else if (m.cmd == "reconnect" && !m.reconnectHost.empty() && m.reconnectPort > 0) {
            const bool wasDisrupted = !app->isConnected || app->isHostUpdating || app->isReconnecting;
            const uint64_t prevWaitTick = app->hostUpdatingStartedTick;
            const int prevWaitSec = app->hostUpdatingWaitSec;
            clearHostUpdatingState(app);
            clearSessionEndedState(app);
            app->transientNoticeActive = false;
            app->cfg.host = m.reconnectHost;
            app->cfg.port = m.reconnectPort;
            KillTimer(hwnd, kTimerRdpAutoRecover);
            app->rdpRecoverAttempts = 0;
            if (wasDisrupted) {
              app->hostUpdatingStartedTick = (prevWaitTick > 0) ? prevWaitTick : GetTickCount64();
              const int elapsedNow =
                  static_cast<int>((GetTickCount64() - app->hostUpdatingStartedTick) / 1000ULL);
              app->hostUpdatingWaitSec = (std::max)(prevWaitSec, elapsedNow);
            }
            if (app->isDirectStream) {
              if (wasDisrupted) {
                app->isConnecting = true;
                app->isReconnecting = true;
                app->statusNotice = "被控端已重新上线，正在恢复画面...";
                refreshHudState(app);
                SetTimer(hwnd, kTimerStreamAutoRecover, 8000, nullptr);
              } else {
                setTransientStatusNotice(app, "线路已切换，正在恢复画面", 4000);
              }
              app->directStream.reconnect(app->cfg.host, app->cfg.port);
            } else {
              app->statusNotice = wasDisrupted ? "被控端已重新上线，正在恢复连接..." : "线路已切换，正在恢复连接";
              app->isConnecting = true;
              if (wasDisrupted) {
                app->isReconnecting = true;
              }
              refreshHudState(app);
              app->rdp.reconnectTarget(
                  app->cfg.host,
                  app->cfg.port,
                  static_cast<uint32_t>(app->rdp.currentWidth()),
                  static_cast<uint32_t>(app->rdp.currentHeight()));
            }
            refreshHudState(app);
          } else if (m.cmd == "stream_config" && app->isDirectStream) {
            app->cfg.width = m.width;
            app->cfg.height = m.height;
            app->cfg.scalePercent = m.scalePercent;
            if (m.hostScreenWidth > 0 && m.hostScreenHeight > 0) {
              app->cfg.hostScreenWidth = m.hostScreenWidth;
              app->cfg.hostScreenHeight = m.hostScreenHeight;
            }
            if (!m.androidResolutionMode.empty()) {
              app->cfg.androidResolutionMode = stream::normalizeAndroidResolutionMode(m.androidResolutionMode);
            }
            if (!m.linuxScaleMode.empty()) {
              app->cfg.linuxScaleMode = stream::normalizeLinuxScaleMode(m.linuxScaleMode);
            }
            app->cfg.streamFps = m.streamFps;
            app->cfg.targetBitrateMbps = m.targetBitrateMbps;
            app->cfg.preferHevc = m.preferHevc;
            if (m.hasVideoEncoder) {
              app->cfg.videoEncoder = ldq_viewer::normalizeViewerVideoEncoder(m.videoEncoder);
            }
            app->cfg.useVirtualDisplay = m.useVirtualDisplay;
            app->cfg.privacyScreen = m.privacyScreen;
            app->cfg.redirectAudio = m.redirectAudio;
            if (m.hasAudioVolume) {
              app->cfg.audioVolume = clampViewerAudioVolume(m.audioVolume);
            }
            if (m.hasMicrophoneCodec) {
              app->cfg.microphoneCodec = normalizeViewerMicrophoneCodec(m.microphoneCodec);
            }
            if (m.hasShowMicFloatingButton) {
              app->cfg.showMicFloatingButton = m.showMicFloatingButton;
            }
            if (m.hasRedirectClipboard) {
              app->cfg.redirectClipboard = m.redirectClipboard;
            }
            app->cfg.lockOnDisconnect = m.lockOnDisconnect;
            if (m.hasRequireAuthBeforeConnect) {
              app->cfg.requireAuthBeforeConnect = m.requireAuthBeforeConnect;
            }
            app->cfg.blockHostInput = m.blockHostInput;
            if (m.hasMuteWhenUnfocused) {
              app->cfg.muteWhenUnfocused = m.muteWhenUnfocused;
            }
            if (m.hasSelectedDisplayId) {
              app->cfg.selectedDisplayId = m.selectedDisplayId;
            }
            if (m.hasDisplayOverrides) {
              app->cfg.displayOverrides = m.displayOverrides;
            }
            if (app->cfg.isAndroidHost()) {
              if (m.hasAndroidKeepUnlocked) {
                const bool changed = (app->cfg.androidKeepUnlocked != m.androidKeepUnlocked);
                app->cfg.androidKeepUnlocked = m.androidKeepUnlocked;
                if (changed && app->isConnected) {
                  app->directStream.sendSpecialAction(
                      m.androidKeepUnlocked ? stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON
                                            : stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF);
                }
              }
              if (m.hasAndroidDimScreen) {
                const bool changed = (app->cfg.androidDimScreen != m.androidDimScreen);
                app->cfg.androidDimScreen = m.androidDimScreen;
                if (changed && app->isConnected) {
                  app->directStream.sendSpecialAction(
                      m.androidDimScreen ? stream::SPECIAL_ANDROID_DIM_SCREEN_ON
                                         : stream::SPECIAL_ANDROID_DIM_SCREEN_OFF);
                }
              }
              if (m.hasAndroidBottomNav) {
                const int prevNavH = currentAndroidBottomNavReservePx(app);
                const bool changed = (app->cfg.androidBottomNav != m.androidBottomNav);
                app->cfg.androidBottomNav = m.androidBottomNav;
                if (changed) {
                  syncAndroidBottomNavLayout(app, true, prevNavH);
                }
              }
            } else {
              app->cfg.androidKeepUnlocked = false;
              app->cfg.androidDimScreen = false;
              app->cfg.androidBottomNav = false;
            }
            app->directStream.applyControlStreamConfig(m);
            if (!app->isFloating) {
              int aw = 0, ah = 0;
              if (resolveLockedWindowAspect(app, aw, ah)) {
                snapWindowToFixedAspect(app, aw, ah);
              }
            }
            syncViewerAudioMuteState(app);
            refreshHudState(app);
          } else if (m.cmd == "set_intercept" && m.hasInterceptEnabled) {
            applyInterceptToggle(app, m.interceptEnabled, false);
          } else if (m.cmd == "set_theme") {
            if (!m.themeMode.empty()) {
              app->cfg.themeMode = ldq_viewer::normalizeViewerThemeMode(m.themeMode);
            }
            const bool nextLight = m.hasTheme
                ? m.lightTheme
                : ldq_viewer::resolveViewerEffectiveLightTheme(
                      app->cfg.themeMode, app->cfg.lightTheme, ldq_viewer::detectWindowsAppsUseLightTheme());
            if (nextLight != app->cfg.lightTheme) {
              app->cfg.lightTheme = nextLight;
              applyViewerWindowTheme(hwnd, nextLight);
              app->hud.setLightTheme(nextLight);
            }
            if (m.hasUiFont && m.uiFont != app->cfg.uiFont) {
              app->cfg.uiFont = m.uiFont;
              app->hud.setUiFont(app->cfg.uiFont);
            }
          } else if (m.cmd == "set_font") {
            const std::string nextFont = ldq_viewer::normalizeViewerFontFamily(m.uiFont);
            if (nextFont != app->cfg.uiFont) {
              app->cfg.uiFont = nextFont;
              app->hud.setUiFont(app->cfg.uiFont);
            }
          } else if (m.cmd == "focus") {
            focusViewerWindow(app);
          } else if (m.cmd == "close") {
            app->userClosed = true;
            saveLastWindowGeometry(app);
            DestroyWindow(hwnd);
          }
        }
      }
      return 0;

    case WM_DROPFILES:
      if (app && wp) {
        HDROP hDrop = reinterpret_cast<HDROP>(wp);
        UINT count = DragQueryFileW(hDrop, 0xFFFFFFFFu, nullptr, 0);
        std::vector<std::string> paths;
        paths.reserve(count);
        for (UINT i = 0; i < count; ++i) {
          UINT len = DragQueryFileW(hDrop, i, nullptr, 0);
          if (len == 0) continue;
          std::wstring wpath(static_cast<size_t>(len + 1), L'\0');
          if (DragQueryFileW(hDrop, i, &wpath[0], len + 1) > 0) {
            wpath.resize(len);
            std::string u8 = wideToUtf8(wpath);
            if (!u8.empty()) paths.push_back(std::move(u8));
          }
        }
        DragFinish(hDrop);
        if (!paths.empty() && app->cfg.transportMode != "DIRECT_TCP") {
          app->ctrl.sendUploadDroppedFiles(paths);
          char msgBuf[128];
          std::snprintf(msgBuf, sizeof(msgBuf), "已开始上传 %zu 项到被控端桌面", paths.size());
          setTransientStatusNotice(app, msgBuf, 4500);
        }
      }
      return 0;

    case WM_SETTINGCHANGE:
      if (app) {
        if (lp != 0 &&
            lstrcmpiW(reinterpret_cast<LPCWSTR>(lp), L"ImmersiveColorSet") == 0 &&
            ldq_viewer::normalizeViewerThemeMode(app->cfg.themeMode) == "system") {
          const bool nextLight = ldq_viewer::detectWindowsAppsUseLightTheme();
          if (nextLight != app->cfg.lightTheme) {
            app->cfg.lightTheme = nextLight;
            applyViewerWindowTheme(hwnd, nextLight);
            app->hud.setLightTheme(nextLight);
          }
        }
        if (app->isDirectStream &&
            (wp == SPI_SETCURSORS ||
             (lp != 0 &&
              (lstrcmpiW(reinterpret_cast<LPCWSTR>(lp), L"Control Panel\\Cursors") == 0 ||
               lstrcmpiW(reinterpret_cast<LPCWSTR>(lp), L"Cursors") == 0)))) {
          app->directStream.invalidateUiCursorCacheAndNotify();
        }
      }
      return DefWindowProcW(hwnd, msg, wp, lp);

    case WM_CLOSE:
      if (app) {
        app->userClosed = true;
        saveLastWindowGeometry(app);
        app->ctrl.sendDisconnect();
      }
      DestroyWindow(hwnd);
      return 0;

    case WM_DESTROY:
      if (app) {
        saveLastWindowGeometry(app);
        KillTimer(hwnd, kTimerFocusGuard);
        KillTimer(hwnd, kTimerRdpAutoRecover);
        app->interceptor.destroy();
        app->hud.destroy();
        if (app->tfThreadMgr) {
          app->tfThreadMgr->Release();
          app->tfThreadMgr = nullptr;
        }
        if (app->isDirectStream) {
          app->directStream.disconnect(true);
        } else {
          if (app->wasapiProcessMuted) {
            setCurrentProcessWasapiMuted(false);
            app->wasapiProcessMuted = false;
          }
          app->rdp.disconnectAndDestroy();
        }
        app->ctrl.close();
      }
      PostQuitMessage(0);
      return 0;

    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

}  // namespace

int WINAPI wWinMain(HINSTANCE hInst, HINSTANCE, LPWSTR, int) {
  enablePerMonitorDpiAwareness();
  if (FAILED(OleInitialize(nullptr))) {
    MessageBoxW(nullptr, L"OleInitialize 失败，无法加载远程桌面控件", L"LDQ远程桌面", MB_ICONERROR);
    return 1;
  }

  int argc = 0;
  wchar_t** argv = CommandLineToArgvW(GetCommandLineW(), &argc);
  ViewerConfig cfg{};
  bool stdinInit = false;
  if (!argv || !parseCommandLineArgs(argc, argv, cfg, stdinInit)) {
    if (argv) LocalFree(argv);
    OleUninitialize();
    return 2;
  }
  if (argv) LocalFree(argv);

  if (stdinInit) {
    std::string initLine = readStdinFirstLine();
    if (initLine.empty() || !parseViewerConfigJson(initLine, cfg) || cfg.host.empty()) {
      OleUninitialize();
      return 3;
    }
  }
  cfg.themeMode = ldq_viewer::normalizeViewerThemeMode(cfg.themeMode);
  cfg.lightTheme = ldq_viewer::resolveViewerEffectiveLightTheme(
      cfg.themeMode, cfg.lightTheme, ldq_viewer::detectWindowsAppsUseLightTheme());

  auto app = std::make_unique<ViewerApp>();
  app->hInst = hInst;
  app->cfg = cfg;
  app->isDirectStream = (cfg.sessionProtocol == "DIRECT_STREAM");
  g_app = app.get();
  logViewer("[init] proto=%s hostOs=%s host=%s port=%d w=%d h=%d scale=%d fullscreen=%d intercept=%d fps=%d bitrate=%d",
            cfg.sessionProtocol.c_str(), cfg.hostOs.c_str(), cfg.host.c_str(), cfg.port, cfg.width, cfg.height, cfg.scalePercent,
            cfg.fullscreen ? 1 : 0, cfg.interceptSystemKeys ? 1 : 0, cfg.streamFps, cfg.targetBitrateMbps);

  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.style = CS_DBLCLKS;
  wc.lpfnWndProc = mainWndProc;
  wc.hInstance = hInst;
  wc.hIcon = static_cast<HICON>(LoadImageW(
      hInst, MAKEINTRESOURCEW(1), IMAGE_ICON,
      GetSystemMetrics(SM_CXICON), GetSystemMetrics(SM_CYICON), LR_DEFAULTCOLOR));
  wc.hIconSm = static_cast<HICON>(LoadImageW(
      hInst, MAKEINTRESOURCEW(1), IMAGE_ICON,
      GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON), LR_DEFAULTCOLOR));
  wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wc.hbrBackground = CreateSolidBrush(app->cfg.lightTheme ? RGB(244, 245, 247) : RGB(10, 10, 12));
  wc.lpszClassName = L"LDQRemoteViewerWnd";
  RegisterClassExW(&wc);

  std::wstring title = utf8ToWide(
      (cfg.profileName.empty() ? cfg.host : cfg.profileName) +
      (app->isDirectStream ? " · LDQ远程串流" : " · LDQ远程桌面"));

  RECT probeWr{0, 0, 1440, 900};
  AdjustWindowRectEx(&probeWr, WS_OVERLAPPEDWINDOW, FALSE, 0);
  const int frameW = std::max<int>(0, (probeWr.right - probeWr.left) - 1440);
  const int frameH = std::max<int>(0, (probeWr.bottom - probeWr.top) - 900);
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (!SystemParametersInfoW(SPI_GETWORKAREA, 0, &workRc, 0)) {
    workRc = RECT{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  }
  const int workW = std::max<int>(320, static_cast<int>(workRc.right - workRc.left));
  const int workH = std::max<int>(240, static_cast<int>(workRc.bottom - workRc.top));
  const int initNavH = (app->isDirectStream && cfg.isAndroidHost() && cfg.androidBottomNav)
      ? hud_fmt::computeAndroidBottomNavBarHeightPx(96)
      : 0;
  const int maxClientW = std::max<int>(320, std::max<int>(800, workW - 64) - frameW);
  const int maxClientH = std::max<int>(240, std::max<int>(600, workH - 64) - frameH - initNavH);
  int initW = 1440;
  int initH = 900;
  stream::computeInitialViewerClientSize(
      cfg.width,
      cfg.height,
      cfg.hostScreenWidth,
      cfg.hostScreenHeight,
      cfg.isAndroidHost(),
      maxClientW,
      maxClientH,
      workH,
      initW,
      initH);
  int winW = std::min(initW + frameW, std::max(800, workW));
  int winH = std::min(initH + frameH + initNavH, std::max(600, workH));
  const int minWinW = (cfg.isAndroidHost() ? 180 : 320) + frameW;
  const int minWinH = 240 + frameH + initNavH;
  SavedWindowGeom savedGeom{};
  if (loadViewerWindowGeom(makeWindowPrefsKey(cfg.profileId, cfg.isAndroidHost()), savedGeom)) {
    const int sysDpi = querySystemDpi();
    winW = std::clamp(MulDiv(savedGeom.widthDip, sysDpi, 96), minWinW, std::max(minWinW, workW));
    winH = std::clamp(MulDiv(savedGeom.heightDip, sysDpi, 96), minWinH, std::max(minWinH, workH));
    app->startMaximized = savedGeom.maximized;
  }
  int winX = static_cast<int>(workRc.left) + std::max(0, (workW - winW) / 2);
  int winY = static_cast<int>(workRc.top) + std::max(0, (workH - winH) / 2);
  SavedWindowPos savedPos{};
  if (loadViewerLastWindowPos(savedPos) && savedPos.valid) {
    RECT probe{savedPos.x, savedPos.y, savedPos.x + winW, savedPos.y + winH};
    HMONITOR targetMon = MonitorFromRect(&probe, MONITOR_DEFAULTTONEAREST);
    MONITORINFO mi{};
    mi.cbSize = sizeof(mi);
    RECT targetWork = workRc;
    if (targetMon && GetMonitorInfoW(targetMon, &mi)) {
      targetWork = mi.rcWork;
    }
    const int monWorkW = std::max<int>(minWinW, static_cast<int>(targetWork.right - targetWork.left));
    const int monWorkH = std::max<int>(minWinH, static_cast<int>(targetWork.bottom - targetWork.top));
    winW = std::clamp(winW, minWinW, monWorkW);
    winH = std::clamp(winH, minWinH, monWorkH);
    clampWindowPosToWorkArea(
        savedPos.x, savedPos.y, winW, winH,
        static_cast<int>(targetWork.left), static_cast<int>(targetWork.top),
        static_cast<int>(targetWork.right), static_cast<int>(targetWork.bottom),
        winX, winY);
  }

  const DWORD mainExStyle = app->isDirectStream ? WS_EX_NOREDIRECTIONBITMAP : 0;
  const DWORD mainStyle = WS_OVERLAPPEDWINDOW | (!app->isDirectStream ? WS_CLIPCHILDREN : 0);
  const bool disableLocalIme = app->isDirectStream && !app->cfg.isAndroidHost();
  if (disableLocalIme) {
    // Disable local IMM32 before the first HWND on this UI thread processes WM_CREATE.
    ImmDisableIME(GetCurrentThreadId());
  }
  app->mainHwnd = CreateWindowExW(
      mainExStyle,
      L"LDQRemoteViewerWnd",
      title.c_str(),
      mainStyle,
      winX, winY, winW, winH,
      nullptr, nullptr, hInst, nullptr);
  if (!app->mainHwnd) {
    OleUninitialize();
    return 4;
  }

  if (disableLocalIme) {
    // Disassociate both IMM32 and Windows TSF (Microsoft Pinyin, etc.) from the stream canvas
    // so local IME composition windows and Shift-based mode toggles stay exclusively remote.
    ImmAssociateContextEx(app->mainHwnd, nullptr, IACE_IGNORENOCONTEXT);
    ImmAssociateContext(app->mainHwnd, nullptr);
    ITfThreadMgr* tm = nullptr;
    if (SUCCEEDED(CoCreateInstance(CLSID_TF_ThreadMgr, nullptr, CLSCTX_INPROC_SERVER,
                                   IID_ITfThreadMgr, reinterpret_cast<void**>(&tm))) && tm) {
      ITfDocumentMgr* prevDoc = nullptr;
      if (SUCCEEDED(tm->AssociateFocus(app->mainHwnd, nullptr, &prevDoc)) && prevDoc) {
        prevDoc->Release();
      }
      app->tfThreadMgr = tm;
    }
  }

  applyViewerWindowTheme(app->mainHwnd, app->cfg.lightTheme);
  if (cfg.transportMode != "DIRECT_TCP") {
    enableWindowFileDrop(app->mainHwnd);
  }
  if (!app->isDirectStream) {
    ShowWindow(app->mainHwnd, (app->startMaximized && !cfg.fullscreen) ? SW_SHOWMAXIMIZED : SW_SHOW);
    UpdateWindow(app->mainHwnd);
    SetForegroundWindow(app->mainHwnd);
    app->windowShown = true;
  }

  if (!cfg.ctrlAddr.empty()) {
    app->ctrl.start(
        cfg.ctrlAddr,
        cfg.ctrlToken,
        [](const ControlMessage& msg, void* user) {
          auto* self = static_cast<ViewerApp*>(user);
          if (!self || !self->mainHwnd) return;
          {
            std::lock_guard<std::mutex> lk(self->msgMu);
            self->pendingMsgs.push_back(msg);
          }
          PostMessageW(self->mainHwnd, kMsgCtrlUpdate, 0, 0);
        },
        app.get());
  }

  app->interceptor.init(
      app->mainHwnd,
      kMsgHookScanCode,
      kMsgToggleFullscreen,
      kMsgOpenHudPanel,
      kMsgToggleTempIntercept,
      kMsgResyncIntercept,
      [&](const std::vector<ldq_viewer::ShortcutInterceptor::HeldRemoteKey>& toRelease) {
        for (const auto& k : toRelease) {
          if (app->isDirectStream) {
            app->directStream.onHookScanCode(
                static_cast<uint16_t>(k.scanCode & 0xFF),
                (k.scanCode & 0x100) != 0,
                false);
          } else {
            app->rdp.sendHookKey(static_cast<UINT>(k.vkCode), k.scanCode, true, k.altDown);
          }
        }
        if (!app->isDirectStream) {
          app->rdp.syncThreadModifierKeyState("drain_held_keys");
        }
      });

  HudCallbacks hudCb{};
  hudCb.onToggleFullscreen = [&]() { applyFullscreenMode(app.get(), !app->isFullscreen); };
  hudCb.onToggleMicrophone = [&](bool enabled) {
    if (!app->isDirectStream || app->viewOnly || app->isFloating || !app->isConnected) return;
    app->directStream.setMicrophoneEnabled(enabled);
    app->hud.updateMicrophone(app->directStream.microphoneState());
  };
  hudCb.onSetAudioVolume = [&](int percent, bool persist) {
    app->cfg.audioVolume = clampViewerAudioVolume(percent);
    syncViewerAudioMuteState(app.get());
    if (persist) {
      persistViewerConfigToDesktop(app.get());
      refreshHudState(app.get());
    }
  };
  hudCb.onSetMicrophoneCodec = [&](const std::string& codec) {
    app->cfg.microphoneCodec = normalizeViewerMicrophoneCodec(codec);
    if (app->isDirectStream) {
      app->directStream.setMicrophoneCodec(app->cfg.microphoneCodec);
      app->hud.updateMicrophone(app->directStream.microphoneState());
    }
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onToggleShowMicFloating = [&](bool enabled) {
    app->cfg.showMicFloatingButton = enabled;
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onQueryMicLevel = [&]() -> float {
    return app->isDirectStream ? app->directStream.currentMicLevel() : 0.0f;
  };
  hudCb.onToggleViewOnly = [&]() {
    app->viewOnly = !app->viewOnly;
    if (app->isDirectStream) {
      app->directStream.setViewOnly(app->viewOnly);
    } else {
      app->rdp.setViewOnly(app->viewOnly);
    }
    syncInterceptAndHud(app.get());
    if (app->viewOnly) {
      setTransientStatusNotice(app.get(), "已开启仅观看模式（已阻止键鼠输入到被控端）", 3500);
    } else {
      if (app->statusNotice.find("仅观看") != std::string::npos) {
        app->statusNotice.clear();
        app->transientNoticeActive = false;
      }
      refreshHudState(app.get());
    }
  };
  hudCb.onSendCtrlAltDel = [&]() {
    if (app->viewOnly) return;
    if (app->isDirectStream) {
      app->directStream.sendCtrlAltDel();
      ::SetFocus(app->mainHwnd);
    } else {
      app->rdp.sendCtrlAltDel();
      app->rdp.focusControl();
    }
  };
  hudCb.onSendWinKey = [&]() {
    if (app->viewOnly) return;
    if (app->isDirectStream) {
      app->directStream.sendWinKeyTap();
      ::SetFocus(app->mainHwnd);
    } else {
      app->rdp.sendWinKeyTap();
      app->rdp.focusControl();
    }
  };
  hudCb.onSendMacCmdTab = [&]() {
    if (app->viewOnly || !app->isDirectStream) return;
    app->directStream.onHookScanCode(0x5B, true, true);
    app->directStream.onHookScanCode(0x0F, false, true);
    app->directStream.onHookScanCode(0x0F, false, false);
    app->directStream.onHookScanCode(0x5B, true, false);
    ::SetFocus(app->mainHwnd);
  };
  hudCb.onSendMacSpotlight = [&]() {
    if (app->viewOnly || !app->isDirectStream) return;
    app->directStream.onHookScanCode(0x5B, true, true);
    app->directStream.onHookScanCode(0x39, false, true);
    app->directStream.onHookScanCode(0x39, false, false);
    app->directStream.onHookScanCode(0x5B, true, false);
    ::SetFocus(app->mainHwnd);
  };
  hudCb.onSendSpecialAction = [&](uint8_t action) {
    if (app->isDirectStream) {
      app->directStream.sendSpecialAction(action);
      if (action == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON ||
          action == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF) {
        app->cfg.androidKeepUnlocked = (action == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON);
        persistViewerConfigToDesktop(app.get());
        refreshHudState(app.get());
      } else if (action == stream::SPECIAL_ANDROID_DIM_SCREEN_ON ||
                 action == stream::SPECIAL_ANDROID_DIM_SCREEN_OFF) {
        app->cfg.androidDimScreen = (action == stream::SPECIAL_ANDROID_DIM_SCREEN_ON);
        persistViewerConfigToDesktop(app.get());
        refreshHudState(app.get());
      } else {
        ::SetFocus(app->mainHwnd);
      }
    }
  };
  hudCb.onToggleAndroidBottomNav = [&](bool enabled) {
    if (!app->isDirectStream || !app->cfg.isAndroidHost()) return;
    const int prevNavH = currentAndroidBottomNavReservePx(app.get());
    app->cfg.androidBottomNav = enabled;
    syncAndroidBottomNavLayout(app.get(), true, prevNavH);
    persistViewerConfigToDesktop(app.get());
  };
  hudCb.onGetVideoFitRect = [&]() -> stream::AspectFitRect {
    return app->directStream.currentFitRect();
  };
  hudCb.onUpdateBottomNavSurface = [&](const uint8_t* bgra, int w, int h, bool repaint) {
    if (!app->isDirectStream) return;
    app->directStream.setBottomNavBgra(
        bgra,
        static_cast<uint32_t>(std::max(0, w)),
        static_cast<uint32_t>(std::max(0, h)),
        repaint);
  };
  hudCb.onBottomNavSwipeEvent = [&](int phase, int downXPx, int downYPx, int curXPx, int curYPx) {
    if (!app->isDirectStream || app->viewOnly) return;
    app->directStream.sendBottomNavSwipe(phase, downXPx, downYPx, curXPx, curYPx);
  };
  hudCb.onToggleFloating = [&]() {
    applyFloatingMode(app.get(), !app->isFloating);
  };
  hudCb.onToggleFloatingSize = [&]() {
    toggleFloatingWindowSize(app.get());
  };
  hudCb.onToggleOrientation = [&]() {
    applyToggleOrientation(app.get());
  };
  hudCb.onSyncClipboard = [&]() {
    if (app->isDirectStream) {
      if (app->directStream.syncClipboardNow()) {
        setTransientStatusNotice(app.get(), "已同步本地剪贴板到远程主机", 4000);
      }
      ::SetFocus(app->mainHwnd);
    }
  };
  hudCb.onReconnectSession = [&]() {
    if (!app->cfg.ctrlAddr.empty() && app->cfg.transportMode != "DIRECT_TCP") {
      if (app->hostUpdatingStartedTick == 0) {
        app->hostUpdatingStartedTick = GetTickCount64();
        app->hostUpdatingWaitSec = 0;
      }
      setTransientStatusNotice(app.get(), "正在重新连接", 5000);
      app->ctrl.sendReconnectSession();
      refreshHudState(app.get());
      return;
    }
    if (app->isDirectStream) {
      if (!app->cfg.host.empty() && app->cfg.port > 0) {
        if (app->hostUpdatingStartedTick == 0) {
          app->hostUpdatingStartedTick = GetTickCount64();
          app->hostUpdatingWaitSec = 0;
        }
        setTransientStatusNotice(app.get(), "正在重新连接", 5000);
        app->directStream.reconnect(app->cfg.host, app->cfg.port);
        refreshHudState(app.get());
      }
      return;
    }
    KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
    app->rdpRecoverAttempts = 0;
    app->isConnecting = true;
    if (app->hostUpdatingStartedTick == 0) {
      app->hostUpdatingStartedTick = GetTickCount64();
      app->hostUpdatingWaitSec = 0;
    }
    app->statusNotice = "正在重新连接";
    refreshHudState(app.get());
    app->rdp.reconnectTarget(
        app->cfg.host,
        app->cfg.port,
        static_cast<uint32_t>(app->rdp.currentWidth()),
        static_cast<uint32_t>(app->rdp.currentHeight()));
  };
  hudCb.onApplyDisplay = [&](int w, int h, int sc) {
    applyRequestedDisplay(app.get(), w, h, sc);
  };
  hudCb.onApplyAndroidResolution = [&](const std::string& mode) {
    applyRequestedAndroidResolution(app.get(), mode);
  };
  hudCb.onApplyLinuxScaleMode = [&](const std::string& mode) {
    applyRequestedLinuxScaleMode(app.get(), mode);
  };
  hudCb.onSelectDisplay = [&](const std::string& displayId) {
    if (!app->isDirectStream || app->cfg.isAndroidHost()) return;
    app->cfg.selectedDisplayId = displayId;
    int w = 0, h = 0, sc = 0;
    bool follow = false;
    if (displayId == "vdd") {
      w = app->cfg.width;
      h = app->cfg.height;
      sc = app->cfg.scalePercent;
    } else {
      auto ov = app->cfg.overrideForDisplay(displayId);
      w = ov.width;
      h = ov.height;
      sc = ov.scalePercent;
      follow = ov.followWindow;
    }
    app->directStream.selectDisplay(displayId, w, h, sc, follow);
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onApplyPhysicalDisplay = [&](const std::string& displayId, int w, int h, int sc) {
    if (!app->isDirectStream || app->cfg.isAndroidHost()) return;
    const bool follow = (w < 0 || h < 0);
    app->cfg.selectedDisplayId = displayId;
    app->cfg.setDisplayOverride(displayId, follow ? 0 : w, follow ? 0 : h, sc, follow);
    app->directStream.selectDisplay(displayId, follow ? 0 : w, follow ? 0 : h, sc, follow);
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onApplyStreamSettings = [&](int fps, int bitrateMbps, bool preferHevc, bool useVdd, bool privacy, bool audio, bool lockDisc, bool blockHostInput) {
    const bool prevUseVdd = app->cfg.useVirtualDisplay;
    const bool prevPrivacy = app->cfg.privacyScreen;
    app->cfg.streamFps = fps;
    app->cfg.targetBitrateMbps = bitrateMbps;
    app->cfg.preferHevc = preferHevc;
    app->cfg.useVirtualDisplay = useVdd;
    app->cfg.privacyScreen = useVdd && privacy;
    app->cfg.redirectAudio = audio;
    app->cfg.lockOnDisconnect = lockDisc;
    app->cfg.blockHostInput = blockHostInput;
    const bool vddSwitchedOn = !prevUseVdd && app->cfg.useVirtualDisplay;
    const bool vddSwitchedOff = prevUseVdd && !app->cfg.useVirtualDisplay;
    const bool privacySwitchedOn = !prevPrivacy && app->cfg.privacyScreen;
    if (vddSwitchedOn || privacySwitchedOn) {
      app->cfg.selectedDisplayId = "vdd";
    } else if (vddSwitchedOff && app->cfg.selectedDisplayId == "vdd") {
      app->cfg.selectedDisplayId.clear();
    }
    if (app->isDirectStream) {
      app->directStream.updateStreamSettings(fps, bitrateMbps, preferHevc, useVdd, app->cfg.privacyScreen,
                                             audio, app->cfg.redirectClipboard, lockDisc, blockHostInput);
      if (!app->cfg.isAndroidHost() && (vddSwitchedOn || vddSwitchedOff || privacySwitchedOn)) {
        if (app->cfg.selectedDisplayId == "vdd") {
          app->directStream.selectDisplay("vdd", app->cfg.width, app->cfg.height, app->cfg.scalePercent);
        } else {
          auto ov = app->cfg.overrideForDisplay(app->cfg.selectedDisplayId);
          app->directStream.selectDisplay(app->cfg.selectedDisplayId, ov.width, ov.height, ov.scalePercent, ov.followWindow);
        }
      }
    }
    persistViewerConfigToDesktop(app.get());
    syncViewerAudioMuteState(app.get());
    refreshHudState(app.get());
  };
  hudCb.onApplyVideoEncoder = [&](const std::string& videoEncoder) {
    if (!app->isDirectStream || app->cfg.isAndroidHost() || app->cfg.isMacHost()) return;
    app->cfg.videoEncoder = ldq_viewer::normalizeViewerVideoEncoder(videoEncoder);
    app->directStream.setVideoEncoder(app->cfg.videoEncoder);
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onToggleMuteWhenUnfocused = [&](bool enabled) {
    app->cfg.muteWhenUnfocused = enabled;
    persistViewerConfigToDesktop(app.get());
    syncViewerAudioMuteState(app.get());
    refreshHudState(app.get());
  };
  hudCb.onToggleRedirectClipboard = [&](bool enabled) {
    app->cfg.redirectClipboard = enabled;
    if (app->isDirectStream) {
      app->directStream.setRedirectClipboard(enabled);
    }
    persistViewerConfigToDesktop(app.get());
    refreshHudState(app.get());
  };
  hudCb.onToggleRequireAuth = [&](bool enabled) {
    // Hand off foreground permission while the viewer owns focus so CredentialUIBroker can surface.
    ::AllowSetForegroundWindow(ASFW_ANY);
    app->ctrl.sendSetRequireAuth(enabled);
  };
  hudCb.onSwitchRoute = [&](const std::string& kind, const std::string& addr) {
    if (ldq_viewer::hud_fmt::isTargetRouteRelayDisabled(app->telemetry, kind, addr)) {
      setTransientStatusNotice(app.get(), "当前节点仅提供P2P打洞直连远控，暂不提供中继服务", 5000);
      return;
    }
    setTransientStatusNotice(app.get(), "正在切换传输线路", 5000);
    app->ctrl.sendSwitchRoute(kind, addr);
  };
  hudCb.onApplyNetworkConfig = [&](const ldq_viewer::DesktopControlClient::NetworkConfigUpdate& upd) {
    if (upd.hasAutoSwitchRelay) {
      app->cfg.autoSwitchRelay = upd.autoSwitchRelay;
    }
    if (upd.hasAggressivePunch) {
      app->cfg.aggressivePunch = upd.aggressivePunch;
    }
    if (upd.hasIdlePrewarmMode) {
      app->cfg.idlePrewarmMode = upd.idlePrewarmMode;
    }
    if (upd.hasPunchStrength) {
      app->cfg.punchStrength = upd.punchStrength;
    }
    if (!upd.reconnectNow) {
      setTransientStatusNotice(app.get(), "通道参数已保存生效", 3500);
    } else {
      setTransientStatusNotice(app.get(), "正在应用协议与通道参数并重新连接...", 5000);
    }
    app->ctrl.sendApplyNetworkConfig(upd);
    refreshHudState(app.get());
  };
  hudCb.onApplyPortForwards = [&](const std::vector<ldq_viewer::PortForwardRule>& rules) {
    app->cfg.portForwards = ldq_viewer::normalizePortForwardRules(rules);
    app->ctrl.sendSetPortForwards(app->cfg.portForwards);
    refreshHudState(app.get());
  };
  hudCb.onToggleIntercept = [&](bool enabled) {
    applyInterceptToggle(app.get(), enabled, true);
  };
  hudCb.onResumeTempIntercept = [&]() {
    setTempInterceptSuspended(app.get(), false, "panel_resume");
  };
  hudCb.onRetryReconnect = [&]() {
    if (app->isSessionEnded) {
      app->statusNotice = "正在重新接管...";
      app->ctrl.sendRetryReconnect();
      refreshHudState(app.get());
      return;
    }
    if (app->hostUpdatingStartedTick == 0) {
      app->hostUpdatingStartedTick = GetTickCount64();
      app->hostUpdatingWaitSec = 0;
    }
    app->statusNotice = app->isHostUpdating ? "正在检测服务状态" : "正在重新连接";
    app->ctrl.sendRetryReconnect();
    if (!app->isDirectStream && !app->isHostUpdating && !app->isConnected && app->mainHwnd) {
      app->rdpRecoverAttempts = 0;
      SetTimer(app->mainHwnd, kTimerRdpAutoRecover, 250, nullptr);
    }
    refreshHudState(app.get());
  };
  hudCb.onDisconnect = [&]() {
    app->userClosed = true;
    app->interceptor.destroy();
    app->ctrl.sendDisconnect();
    DestroyWindow(app->mainHwnd);
  };
  hudCb.onOpenFileTransfer = [&]() {
    app->ctrl.sendOpenFileTransfer();
  };
  hudCb.onPanelOpened = [&]() {
    if (app->isDirectStream) {
      app->directStream.releaseAllHeldKeys();
    } else {
      app->rdp.focusHostWindow();
    }
    syncInterceptAndHud(app.get());
    refreshHudState(app.get());
  };
  hudCb.onPanelClosed = [&]() {
    if (!app->isFloating) {
      if (app->isDirectStream) {
        ::SetFocus(app->mainHwnd);
      } else {
        app->rdp.focusControl();
      }
    }
    syncInterceptAndHud(app.get());
    PostMessageW(app->mainHwnd, kMsgResyncIntercept, app->isDirectStream ? 0 : 1, 0);
  };
  app->hud.create(app->mainHwnd, hInst, std::move(hudCb));
  app->hud.setLightTheme(app->cfg.lightTheme);
  app->hud.setUiFont(app->cfg.uiFont);
  app->interceptor.setClickResumeExcludeWindows(
      {app->hud.capsuleWindow(), app->hud.imeSwitchWindow(), app->hud.micFloatingWindow(), app->hud.panelWindow(), app->hud.waitWindow()});

  if (!app->isDirectStream && cfg.fullscreen) {
    applyFullscreenMode(app.get(), true);
  }

  std::string errStr;
  if (app->isDirectStream) {
    app->isConnecting = true;
    app->isConnected = false;
    app->hostUpdatingStartedTick = GetTickCount64();
    app->hostUpdatingWaitSec = 0;
    app->statusNotice = "正在加载桌面画面";
    auto pushStreamEv = [&](StreamUiEvent ev) {
      if (!app->mainHwnd) return;
      {
        std::lock_guard<std::mutex> lk(app->streamEvMu);
        app->pendingStreamEvs.push_back(std::move(ev));
      }
      PostMessageW(app->mainHwnd, kMsgStreamEvent, 0, 0);
    };
    DirectStreamCallbacks dsCb{};
    dsCb.onConnected = [pushStreamEv](int w, int h, int capW, int capH, const std::string& codecTag, bool discreteResolution) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::CONNECTED;
      ev.width = w;
      ev.height = h;
      ev.captureW = capW;
      ev.captureH = capH;
      ev.codecTag = codecTag;
      ev.discreteResolution = discreteResolution;
      pushStreamEv(std::move(ev));
    };
    dsCb.onResolutionChanging = [pushStreamEv](int w, int h) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::RESIZING;
      ev.width = w;
      ev.height = h;
      pushStreamEv(std::move(ev));
    };
    dsCb.onHostUpdating = [pushStreamEv]() {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::HOST_UPDATING;
      ev.message = "更新完成后将自动重连";
      pushStreamEv(std::move(ev));
    };
    dsCb.onAwaitingConsent = [pushStreamEv](const std::string& hostName, int) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::AWAITING_CONSENT;
      ev.message = hostName;
      pushStreamEv(std::move(ev));
    };
    dsCb.onSessionEnded = [pushStreamEv](const std::string& reason, const std::string& by) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::SESSION_ENDED;
      ev.reason = reason;
      ev.by = by;
      ev.message = stream::formatSessionEndedMessage(reason, by);
      pushStreamEv(std::move(ev));
    };
    dsCb.onDisconnected = [pushStreamEv]() {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::DISCONNECTED;
      ev.message = "网络波动，正在尝试恢复";
      pushStreamEv(std::move(ev));
    };
    dsCb.onFatalError = [pushStreamEv](const std::string& msg) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::FATAL_ERROR;
      ev.message = msg;
      pushStreamEv(std::move(ev));
    };
    dsCb.onStats = [pushStreamEv](double fps, double rxMbps, const std::string& codecTag, const stream::TunnelMetrics& tm) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::STATS;
      ev.fps = fps;
      ev.rxMbps = rxMbps;
      ev.retransTotal = tm.hostRetransTotal;
      ev.codecTag = codecTag;
      pushStreamEv(std::move(ev));
    };
    dsCb.onDisplayListUpdated = [pushStreamEv](const stream::HostDisplayList& list) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::DISPLAY_LIST;
      ev.displayList = list;
      pushStreamEv(std::move(ev));
    };
    dsCb.onEncoderListUpdated = [pushStreamEv](const stream::HostEncoderList& list) {
      StreamUiEvent ev{};
      ev.kind = StreamUiEvent::Kind::ENCODER_LIST;
      ev.encoderList = list;
      pushStreamEv(std::move(ev));
    };
    dsCb.onImeCompositionChanged = [&app](const std::wstring& compText, int cursorPos, int clientX, int clientY) {
      if (app && app->hud.imePillWindow()) {
        app->hud.setImeComposition(compText, cursorPos, clientX, clientY);
      }
    };
    dsCb.onRemoteImeShownChanged = [&app](bool imeShown) {
      if (app) {
        app->hud.setRemoteImeShown(imeShown);
      }
    };

    if (!app->directStream.createAndConnect(app->mainHwnd, app->cfg, std::move(dsCb), errStr)) {
      ShowWindow(app->mainHwnd, SW_SHOW);
      app->interceptor.destroy();
      MessageBoxW(app->mainHwnd, utf8ToWide(errStr).c_str(), L"LDQ远程串流启动失败", MB_ICONERROR);
      app->ctrl.sendDisconnect();
      DestroyWindow(app->mainHwnd);
      OleUninitialize();
      return 5;
    }
    syncAndroidBottomNavLayout(app.get(), false, 0);
    ShowWindow(app->mainHwnd, (app->startMaximized && !cfg.fullscreen) ? SW_SHOWMAXIMIZED : SW_SHOW);
    UpdateWindow(app->mainHwnd);
    SetForegroundWindow(app->mainHwnd);
    app->windowShown = true;
    if (cfg.fullscreen) {
      applyFullscreenMode(app.get(), true);
    }
  } else {
    RdpHostCallbacks rdpCb{};
    rdpCb.onConnecting = [&]() {
      app->isConnecting = true;
      app->isConnected = false;
      if (app->hostUpdatingStartedTick == 0) {
        app->hostUpdatingStartedTick = GetTickCount64();
        app->hostUpdatingWaitSec = 0;
      }
      app->statusNotice = "正在建立安全连接";
      syncInterceptAndHud(app.get());
      refreshHudState(app.get());
    };
    rdpCb.onConnected = [&]() {
      KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
      app->rdpRecoverAttempts = 0;
      clearHostUpdatingState(app.get());
      clearSessionEndedState(app.get());
      app->isConnecting = false;
      app->isConnected = true;
      app->statusNotice.clear();
      app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
      syncRdpViewport(app.get());
      app->rdp.focusControl();
      syncInterceptAndHud(app.get());
      app->interceptor.promoteHookToFront();
      refreshHudState(app.get());
      app->hud.syncZOrder(true);
      PostMessageW(app->mainHwnd, kMsgResyncIntercept, 1, 0);
    };
    rdpCb.onLoginComplete = [&]() {
      KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
      app->rdpRecoverAttempts = 0;
      clearHostUpdatingState(app.get());
      clearSessionEndedState(app.get());
      app->isConnecting = false;
      app->isConnected = true;
      app->statusNotice.clear();
      // Apply exact initial DPI scaling / resolution over DisplayControl right after login settles.
      SetTimer(app->mainHwnd, kTimerPostLoginSync, 450, nullptr);
      app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
      syncRdpViewport(app.get());
      app->rdp.focusControl();
      syncInterceptAndHud(app.get());
      app->interceptor.promoteHookToFront();
      refreshHudState(app.get());
      app->hud.syncZOrder(true);
      PostMessageW(app->mainHwnd, kMsgResyncIntercept, 1, 0);
    };
    rdpCb.onRemoteSizeChanged = [&](int, int) {
      syncRdpViewport(app.get());
      refreshHudState(app.get());
    };
    rdpCb.onRequestFullscreen = [&]() {
      applyFullscreenMode(app.get(), true);
    };
    rdpCb.onRequestLeaveFullscreen = [&]() {
      applyFullscreenMode(app.get(), false);
    };
    rdpCb.onAutoReconnecting = [&](int, int) {
      KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
      if (app->isSessionEnded) return;
      enterReconnectingState(app.get(), "网络波动，正在尝试恢复");
    };
    rdpCb.onAutoReconnected = [&]() {
      KillTimer(app->mainHwnd, kTimerRdpAutoRecover);
      app->rdpRecoverAttempts = 0;
      clearHostUpdatingState(app.get());
      clearSessionEndedState(app.get());
      app->isConnecting = false;
      app->isConnected = true;
      app->statusNotice.clear();
      app->rdp.setSmartSizing(stream::shouldUseRdpSmartSizing(app->cfg.width, app->cfg.height, app->cfg.dynamicResolution));
      syncRdpViewport(app.get());
      syncInterceptAndHud(app.get());
      refreshHudState(app.get());
    };
    rdpCb.onDisconnected = [&](int reasonCode, const std::string& reasonText) {
      app->isConnected = false;
      syncInterceptAndHud(app.get());
      if (app->isSessionEnded || app->isHostUpdating) {
        app->isConnecting = false;
        refreshHudState(app.get());
        return;
      }
      if (!app->userClosed) {
        if (reasonCode == 1 || reasonCode == 2 || reasonCode == 3) {
          // Normal user-initiated / sign-out / remote-kicked disconnect -> close cleanly
          app->isConnecting = false;
          app->ctrl.sendDisconnect();
          DestroyWindow(app->mainHwnd);
          return;
        }
        const bool isAuthErr = (reasonCode == 2055 || reasonCode == 2056 || reasonCode == 2311);
        if (!isAuthErr && app->cfg.transportMode != "DIRECT_TCP" && app->rdpRecoverAttempts < 8) {
          ++app->rdpRecoverAttempts;
          app->isConnecting = true;
          enterReconnectingState(app.get(), "网络波动，正在尝试恢复");
          SetTimer(app->mainHwnd, kTimerRdpAutoRecover, 1000, nullptr);
          return;
        }
        app->isConnecting = false;
        app->statusNotice = reasonText.empty() ? "网络波动，正在尝试恢复" : reasonText;
        enterReconnectingState(app.get(), app->statusNotice);
      }
    };
    rdpCb.onFatalError = [&](int code) {
      app->isConnected = false;
      app->isConnecting = false;
      syncInterceptAndHud(app.get());
      if (app->isSessionEnded || app->isHostUpdating) {
        refreshHudState(app.get());
        return;
      }
      char b[64];
      std::snprintf(b, sizeof(b), "连接异常 (%d)", code);
      enterReconnectingState(app.get(), b);
    };

    if (!app->rdp.createAndConnect(app->mainHwnd, app->cfg, std::move(rdpCb), errStr)) {
      app->interceptor.destroy();
      MessageBoxW(app->mainHwnd, utf8ToWide(errStr).c_str(), L"LDQ远程桌面启动失败", MB_ICONERROR);
      app->ctrl.sendDisconnect();
      DestroyWindow(app->mainHwnd);
      OleUninitialize();
      return 5;
    }
  }

  syncInterceptAndHud(app.get());
  refreshHudState(app.get());
  SetTimer(app->mainHwnd, kTimerFocusGuard, 350, nullptr);

  MSG msg{};
  while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
    if (msg.message == WM_KEYDOWN && msg.wParam == VK_F11 && !(msg.lParam & (1 << 30)) &&
        !app->interceptor.isActive()) {
      applyFullscreenMode(app.get(), !app->isFullscreen);
      continue;
    }
    if (msg.message == WM_KEYDOWN && (msg.wParam == VK_RETURN || msg.wParam == VK_CANCEL || msg.wParam == VK_PAUSE) &&
        (GetKeyState(VK_CONTROL) & 0x8000) && (GetKeyState(VK_MENU) & 0x8000) &&
        !(msg.lParam & (1 << 30))) {
      applyFullscreenMode(app.get(), !app->isFullscreen);
      continue;
    }
    if (msg.message == WM_KEYDOWN && msg.wParam == VK_HOME &&
        (GetKeyState(VK_CONTROL) & 0x8000) && (GetKeyState(VK_MENU) & 0x8000) &&
        !(msg.lParam & (1 << 30))) {
      if (app->isFloating) {
        applyFloatingMode(app.get(), false);
      }
      app->hud.openControlPanel();
      syncInterceptAndHud(app.get());
      continue;
    }
    if (ldq_viewer::stream::shouldTranslateStreamMessage(
            app->isDirectStream,
            app->hud.isPanelOpen() || app->isHostUpdating || app->isFloating,
            msg.message,
            msg.wParam,
            app->cfg.isAndroidHost())) {
      TranslateMessage(&msg);
    }
    DispatchMessageW(&msg);
  }

  if (app->tfThreadMgr) {
    app->tfThreadMgr->Release();
    app->tfThreadMgr = nullptr;
  }
  g_app = nullptr;
  OleUninitialize();
  return 0;
}
