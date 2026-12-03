#pragma once

#include <windows.h>

#include <cstdint>
#include <functional>
#include <string>
#include <vector>

#include "hud_format.hpp"
#include "viewer_protocol.hpp"

namespace ldq_viewer {

struct HudCallbacks {
  std::function<void()> onToggleFullscreen;
  std::function<void()> onSendCtrlAltDel;
  std::function<void()> onSendWinKey;
  std::function<void()> onRequestIdr;
  std::function<void()> onSyncClipboard;
  std::function<void()> onReconnectSession;
  std::function<void(int width, int height, int scalePercent)> onApplyDisplay;
  std::function<void(int fps, int bitrateMbps, bool preferHevc, bool useVdd, bool privacyScreen, bool redirectAudio, bool lockOnDisconnect, bool blockHostInput)> onApplyStreamSettings;
  std::function<void(const std::string& kind, const std::string& addr)> onSwitchRoute;
  std::function<void(const std::vector<PortForwardRule>& rules)> onApplyPortForwards;
  std::function<void(bool enabled)> onToggleIntercept;
  std::function<void()> onResumeTempIntercept;
  std::function<void()> onRetryReconnect;
  std::function<void()> onDisconnect;
  std::function<void()> onOpenFileTransfer;
  std::function<void()> onPanelOpened;
  std::function<void()> onPanelClosed;
};

class HudOverlay {
 public:
  HudOverlay() = default;
  ~HudOverlay();

  HudOverlay(const HudOverlay&) = delete;
  HudOverlay& operator=(const HudOverlay&) = delete;

  bool create(HWND ownerHwnd, HINSTANCE hInst, HudCallbacks callbacks);
  void destroy();

  void updateState(
      const ViewerConfig& cfg,
      const ViewerTelemetry& telemetry,
      int actualW,
      int actualH,
      bool isConnected,
      bool isConnecting,
      bool isFullscreen,
      bool isInterceptActive,
      const std::string& statusNotice,
      bool isInterceptTempSuspended = false,
      bool isAdaptingResolution = false,
      bool isHostUpdating = false,
      int hostUpdatingWaitSec = 0,
      bool isReconnecting = false,
      bool isSessionEnded = false,
      const std::string& sessionEndedReason = "");
  void updateStreamStats(double fps, double rxMbps, const std::string& codecTag, int64_t retransTotal = -1);
  void tickElapsed();
  void reposition();
  void syncVisibility();
  void syncZOrder(bool force = false);
  void setOwnerVisible(bool visible);
  void openControlPanel();
  void closePanel();
  void setActiveTab(int tab) {
    activeTab_ = (tab >= 0 && tab <= 4) ? tab : 0;
    panelScrollY_ = 0;
    hoverPanelIdx_ = -1;
    draggingSlider_ = false;
    dragSliderIdx_ = -1;
    expandResPicker_ = false;
    expandScalePicker_ = false;
    if (panelHwnd_) {
      rebuildLayouts(currentDpi());
      reposition();
    }
  }
  int activePage() const { return activeTab_; }
  bool hasPanelText(const std::wstring& exactText) const {
    for (const auto& pt : panelTexts_) {
      if (pt.text == exactText) return true;
    }
    return false;
  }
  bool hasVisibleSubpageNoticeForTest(const std::wstring& exactText) const {
    if (activeTab_ == 0) return false;
    for (const auto& pt : panelTexts_) {
      if (!pt.scrollable && pt.text == exactText &&
          pt.rc.top >= panelTitleDividerY_ && pt.rc.bottom <= panelHeaderBottom_ &&
          pt.rc.bottom <= panelFooterTop_ && pt.rc.bottom > pt.rc.top) {
        return true;
      }
    }
    return false;
  }
  int panelHeaderBottomForTest() const { return panelHeaderBottom_; }
  int panelTitleDividerYForTest() const { return panelTitleDividerY_; }
  bool isPortForwardExpandedForTest() const { return expandPortForward_; }
  bool hasPanelHitLabel(const std::wstring& exactLabel) const {
    for (const auto& item : panelHits_) {
      if (item.label == exactLabel) return true;
    }
    return false;
  }
  int panelHitIndexForTest(const std::wstring& exactLabel) const {
    for (size_t i = 0; i < panelHits_.size(); ++i) {
      if (panelHits_[i].label == exactLabel) return static_cast<int>(i);
    }
    return -1;
  }
  std::wstring panelHitSubLabelForTest(const std::wstring& exactLabel) const {
    for (const auto& item : panelHits_) {
      if (item.label == exactLabel) return item.subLabel;
    }
    return {};
  }
  bool clickPanelItemForTest(const std::wstring& exactLabel);
  bool clickPanelItemAtFractionForTest(const std::wstring& exactLabel, float frac);
  const std::vector<HudLine>& netHudLines() const { return netHudLines_; }
  std::wstring capsuleDisplayText() const {
    if (isSessionEnded_) {
      return (sessionEndedReason_ == "taken_over") ? L"连接已被接管" : L"连接已被断开";
    }
    if (isHostUpdating_) return L"被控端更新中...";
    if (isReconnecting_) return L"正在自动重连...";
    if (!isConnected_ && isConnecting_) return L"正在连接...";
    if (isAdaptingResolution_) return L"正在适配分辨率...";
    return isTempSuspended_ ? L"控制 · 已暂停" : L"控制";
  }
  bool isCompactControlIconMode() const {
    return !isSessionEnded_ && !isHostUpdating_ && !isReconnecting_ && isConnected_ && !isAdaptingResolution_ && !isTempSuspended_;
  }
  bool isPanelOpen() const { return panelOpen_; }
  bool isSessionEndedVisible() const { return isSessionEnded_; }
  bool isHostUpdatingVisible() const { return !isSessionEnded_ && isHostUpdating_; }
  bool isReconnectingVisible() const { return !isSessionEnded_ && !isHostUpdating_ && isReconnecting_; }
  bool isConnectingVisible() const { return !isSessionEnded_ && !isHostUpdating_ && !isReconnecting_ && !isConnected_ && isConnecting_; }
  bool isWaitModalVisible() const { return isSessionEnded_ || isHostUpdating_ || isReconnecting_ || (!isConnected_ && isConnecting_); }
  bool clickWaitRetryForTest() {
    if (!callbacks_.onRetryReconnect) return false;
    callbacks_.onRetryReconnect();
    return true;
  }
  bool clickWaitExitForTest() {
    if (!callbacks_.onDisconnect) return false;
    callbacks_.onDisconnect();
    return true;
  }
  HWND netHudWindow() const { return netHudHwnd_; }
  HWND capsuleWindow() const { return capsuleHwnd_; }
  HWND panelWindow() const { return panelHwnd_; }
  HWND waitWindow() const { return waitHwnd_; }

 private:
  struct HitItem {
    RECT rc{};
    enum class Action {
      NONE,
      CLOSE_PANEL,
      SELECT_TAB,
      NAV_PAGE,
      TOGGLE_RES_PICKER,
      TOGGLE_SCALE_PICKER,
      TOGGLE_FULLSCREEN,
      SEND_CAD,
      SEND_WIN,
      REQUEST_IDR,
      SYNC_CLIPBOARD,
      RECONNECT_SESSION,
      DISCONNECT,
      SET_RES,
      SET_SCALE,
      SET_STREAM_FPS,
      SET_STREAM_BITRATE,
      SET_STREAM_BITRATE_SLIDER,
      SET_STREAM_CODEC,
      TOGGLE_STREAM_VDD,
      TOGGLE_STREAM_PRIVACY,
      TOGGLE_STREAM_AUDIO,
      TOGGLE_STREAM_LOCK,
      TOGGLE_STREAM_BLOCK_INPUT,
      SWITCH_ROUTE,
      TOGGLE_PORT_FORWARD_SECTION,
      ADD_PORT_FORWARD_RULE,
      TOGGLE_PORT_FORWARD_RULE,
      EDIT_PORT_FORWARD_RULE,
      DELETE_PORT_FORWARD_RULE,
      TOGGLE_INTERCEPT,
      RESUME_TEMP_INTERCEPT,
      TOGGLE_STATS_HUD,
      OPEN_FILE_TRANSFER,
    } action = Action::NONE;
    enum class Style {
      CHIP,
      ACTION_CHIP,
      TEXT_BTN,
      TAB,
      SWITCH_ROW,
      ROUTE_CHIP,
      DANGER_BTN,
      HERO_TILE,
      NAV_ROW,
      SEG_ITEM,
      SLIDER,
      BACK_BTN,
    } style = Style::CHIP;
    int arg1 = 0;
    int arg2 = 0;
    int iconId = 0;
    std::string str1;
    std::string str2;
    std::wstring label;
    std::wstring subLabel;
    bool selected = false;
    bool enabled = true;
    bool danger = false;
    bool scrollable = true;
  };

  struct PanelCard {
    enum class Tone {
      DEFAULT = 0,
      INFO = 1,
      WARNING = 2,
      DANGER = 3,
    };
    RECT rc{};
    int radius = 12;
    bool elevated = false;
    Tone tone = Tone::DEFAULT;
    bool scrollable = true;
    bool accentDot = false;
  };

  struct PanelDivider {
    int x1 = 0;
    int x2 = 0;
    int y = 0;
  };

  struct PanelText {
    RECT rc{};
    std::wstring text;
    int fontRole = 0;  // 0=sec, 1=body, 2=sub, 3=metricLabel, 4=metricValueMono, 5=metricDetail, 6=tag
    int colorRole = 0; // 0=primary, 1=secondary, 2=muted, 3=success, 4=warning, 5=danger
    bool alignRight = false;
    bool alignCenter = false;
    bool scrollable = true;
    bool wrapText = false;
  };

  struct PanelRouteBadge {
    RECT rc{};
    std::wstring title;
    std::wstring metrics;
    bool active = false;
    bool reachable = false;
  };

  static LRESULT CALLBACK netHudWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK capsuleWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK panelWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK waitWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);

  void renderNetHud(int winX, int winY);
  void renderCapsule(int winX, int winY);
  void renderPanel(int winX, int winY);
  void renderWaitModal(int winX, int winY);
  bool ensureD2DResources();
  bool queryOwnerClientScreenRect(int& x, int& y, int& w, int& h) const;
  void repositionNetHud();
  void repositionCapsule();
  void repositionPanel();
  void repositionWaitModal();

  void rebuildLayouts(int dpi);
  void rebuildNetHudLayout(int dpi);
  void rebuildCapsuleLayout(int dpi);
  void rebuildPanelLayout(int dpi);
  void rebuildWaitLayout(int dpi);
  int hitTestWaitModal(POINT pt) const;

  int scalePx(int px96, int dpi) const { return MulDiv(px96, dpi, 96); }
  int currentDpi() const;
  int64_t currentElapsedSeconds() const;
  void refreshNetworkLabelIfNeeded();
  void openPanel();
  void applyStreamSettingsRefresh();
  bool isSliderItem(int idx) const;
  int evaluateSliderValueAt(int idx, int localX) const;
  void startSliderDrag(int idx, POINT pt);
  void updateSliderDrag(POINT pt, bool finish);
  void handlePanelClick(POINT pt);
  int hitTestPanel(POINT pt) const;
  bool openPortForwardRuleDialog(const PortForwardRule* existing);

  HWND ownerHwnd_ = nullptr;
  HWND netHudHwnd_ = nullptr;
  HWND capsuleHwnd_ = nullptr;
  HWND panelHwnd_ = nullptr;
  HWND waitHwnd_ = nullptr;
  HINSTANCE hInst_ = nullptr;
  HudCallbacks callbacks_{};

  ViewerConfig cfg_{};
  ViewerTelemetry telemetry_{};
  int actualW_ = 1920;
  int actualH_ = 1080;
  bool isConnected_ = false;
  bool isConnecting_ = true;
  bool isFullscreen_ = false;
  bool isInterceptActive_ = false;
  bool isTempSuspended_ = false;
  bool isAdaptingResolution_ = false;
  bool isHostUpdating_ = false;
  bool isReconnecting_ = false;
  bool isSessionEnded_ = false;
  std::string sessionEndedReason_;
  int hostUpdatingWaitSec_ = 0;
  bool ownerVisible_ = true;
  bool showStatsHud_ = true;
  bool panelOpen_ = false;
  bool topmostApplied_ = false;
  bool d2dRetained_ = false;
  int activeTab_ = 0;  // 0 = HOME, 1 = DISPLAY, 2 = SECURITY, 3 = NETWORK, 4 = MORE
  bool expandResPicker_ = false;
  bool expandScalePicker_ = false;
  bool expandPortForward_ = false;
  bool modalDialogOpen_ = false;
  bool draggingSlider_ = false;
  int dragSliderIdx_ = -1;

  bool draggingCapsule_ = false;
  bool capsuleMoved_ = false;
  POINT capsuleDragStartScreen_{};
  float capsuleFraction_ = 0.5f;  // 0.0 (top) .. 1.0 (bottom), default 50%
  bool hoverCapsule_ = false;

  std::string statusNotice_;
  double streamFpsNow_ = 0.0;
  double streamRxMbps_ = 0.0;
  std::string streamCodecTag_;
  int64_t streamRetransTotal_ = -1;
  std::string networkLabel_ = "Network";
  ULONGLONG lastNetCheckTick_ = 0;
  ULONGLONG fallbackStartTick_ = 0;
  int64_t lastRenderedElapsedSec_ = -1;

  int netHudW_ = 160;
  int netHudH_ = 150;
  std::vector<HudLine> netHudLines_;

  int capsuleW_ = 68;
  int capsuleH_ = 28;

  int panelW_ = 432;
  int panelH_ = 520;
  int panelContentH_ = 0;
  int panelTitleDividerY_ = 0;
  int panelHeaderBottom_ = 0;
  int panelFooterTop_ = 0;
  int panelScrollY_ = 0;
  int hoverPanelIdx_ = -1;

  int waitW_ = 400;
  int waitH_ = 206;
  RECT waitRetryRc_{};
  RECT waitExitRc_{};
  int waitHoverBtn_ = -1;

  std::vector<HitItem> panelHits_;
  std::vector<PanelCard> panelCards_;
  std::vector<PanelDivider> panelDividers_;
  std::vector<RECT> panelSegTracks_;
  std::vector<PanelText> panelTexts_;
  std::vector<PanelRouteBadge> panelStaticRoutes_;
};

}  // namespace ldq_viewer
