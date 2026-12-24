#pragma once

#include <windows.h>
#include <objbase.h>
#include <oleidl.h>
#include <olectl.h>

#include <cstdint>
#include <functional>
#include <string>
#include <vector>

#include "viewer_protocol.hpp"

namespace ldq_viewer {

struct RdpHostCallbacks {
  std::function<void()> onConnecting;
  std::function<void()> onConnected;
  std::function<void()> onLoginComplete;
  std::function<void(int reasonCode, const std::string& reasonText)> onDisconnected;
  std::function<void(int errorCode)> onFatalError;
  std::function<void(int width, int height)> onRemoteSizeChanged;
  std::function<void()> onRequestFullscreen;
  std::function<void()> onRequestLeaveFullscreen;
  std::function<void(int attempt, int maxAttempts)> onAutoReconnecting;
  std::function<void()> onAutoReconnected;
};

// Pure Win32 OLE/COM ActiveX container hosting mstscax.dll (MsRdpClient10/9/8/7NotSafeForScripting)
// without ATL dependency, eliminating .rdp unsigned-publisher warnings and the native blue bar.
class RdpAxHost {
 public:
  RdpAxHost() = default;
  ~RdpAxHost();

  RdpAxHost(const RdpAxHost&) = delete;
  RdpAxHost& operator=(const RdpAxHost&) = delete;

  bool createAndConnect(HWND parentHwnd, const ViewerConfig& cfg, RdpHostCallbacks callbacks, std::string& errOut);
  void resizeToRect(int x, int y, int width, int height);
  void syncViewportToParent();
  void syncUpscalePlacement();
  void syncUpscaleVisibility(bool visible);
  bool handleUpscaleWindowMessage(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp, LRESULT& lres, bool panelOpen);
  void notifyUpscaleFocusLost();
  bool setSmartSizing(bool enabled);
  void setViewOnly(bool viewOnly);
  bool isViewOnly() const { return viewOnly_; }
  void setDisplayPreferences(int width, int height, int scalePercent, bool dynamicResolution);
  void focusControl();
  void focusHostWindow();
  void syncThreadModifierKeyState(const char* reason);
  bool updateDisplaySettings(uint32_t desktopW, uint32_t desktopH, uint32_t desktopScaleFactor, uint32_t deviceScaleFactor = 100);
  bool reconnect(uint32_t width, uint32_t height);
  bool reconnectTarget(const std::string& host, int port, uint32_t width, uint32_t height);
  bool sendCtrlAltDel();
  bool sendWinKeyTap();
  bool sendHookKey(UINT vkCode, LONG scanCodeWithExt, bool isKeyUp, bool altDown);
  bool sendScanCode(LONG scanCodeWithExt, bool isKeyUp);
  void releaseScanCodes(const std::vector<LONG>& scanCodes);
  void updateKeyboardHookMode(bool enabled);
  int appliedKeyboardHookMode() const { return appliedHookMode_; }
  void disconnectAndDestroy();

  int currentWidth() const { return desktopWidth_; }
  int currentHeight() const { return desktopHeight_; }
  bool isSmartSizing() const { return smartSizing_; }
  bool isUpscaling() const { return upscaling_; }
  bool isConnected() const;
  bool isAutoReconnecting() const { return autoReconnecting_; }

 private:
  class ContainerSite;
  class EventSink;

  static LRESULT CALLBACK wrapWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);

  bool ensureWrapWindow(int initW, int initH);
  void destroyWrapWindow();
  bool updateUpscaleThumbnail(const RECT& destRc, bool visible);
  void clearUpscaleThumbnail();
  void applyRemoteCursor() const;
  void setActiveXObjectRects(int x, int y, int width, int height);
  IDispatch* queryAdvancedSettings() const;
  bool configureControlBeforeConnect(const ViewerConfig& cfg, std::string& errOut);
  bool sendKeySequence(const VARIANT_BOOL* keyUp, const LONG* scanCodes, LONG count);
  HWND findInputHandlerWindow() const;
  std::string describeDisconnectReason(int reasonCode);

  HWND hostHwnd_ = nullptr;
  HWND wrapHwnd_ = nullptr;
  HANDLE thumb_ = nullptr;
  ContainerSite* site_ = nullptr;
  EventSink* sink_ = nullptr;
  IOleObject* oleObj_ = nullptr;
  IOleInPlaceObject* inPlaceObj_ = nullptr;
  IDispatch* rdpDisp_ = nullptr;
  IConnectionPoint* connPoint_ = nullptr;
  DWORD eventCookie_ = 0;

  ViewerConfig cfg_{};
  RdpHostCallbacks callbacks_{};
  int desktopWidth_ = 1920;
  int desktopHeight_ = 1080;
  int appliedHookMode_ = 0;
  RECT viewportRect_{};
  RECT fitRect_{};
  bool smartSizing_ = false;
  bool upscaling_ = false;
  bool mouseCaptured_ = false;
  bool destroying_ = false;
  bool autoReconnecting_ = false;
  bool pendingConnect_ = false;
  bool viewOnly_ = false;
};

}  // namespace ldq_viewer
