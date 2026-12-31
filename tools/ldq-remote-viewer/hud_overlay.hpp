#pragma once

#include <windows.h>

#include <cstdint>
#include <functional>
#include <string>
#include <vector>

#include "hud_format.hpp"
#include "stream_protocol.hpp"
#include "viewer_protocol.hpp"

namespace ldq_viewer {

struct HudCallbacks {
  std::function<void()> onToggleFullscreen;
  std::function<void()> onToggleViewOnly;
  std::function<void(bool enabled)> onToggleMicrophone;
  std::function<void(int percent, bool persist)> onSetAudioVolume;
  std::function<void(const std::string& codec)> onSetMicrophoneCodec;
  std::function<void(bool enabled)> onToggleShowMicFloating;
  std::function<float()> onQueryMicLevel;
  std::function<void()> onToggleFloating;
  std::function<void()> onToggleFloatingSize;
  std::function<void()> onToggleOrientation;
  std::function<void()> onSendCtrlAltDel;
  std::function<void()> onSendWinKey;
  std::function<void()> onSendMacCmdTab;
  std::function<void()> onSendMacSpotlight;
  std::function<void(uint8_t)> onSendSpecialAction;
  std::function<void(bool enabled)> onToggleAndroidBottomNav;
  std::function<stream::AspectFitRect()> onGetVideoFitRect;
  std::function<void(const uint8_t* bgra, int w, int h, bool repaint)> onUpdateBottomNavSurface;
  std::function<void(int phase, int downXPx, int downYPx, int curXPx, int curYPx)> onBottomNavSwipeEvent;
  std::function<void()> onSyncClipboard;
  std::function<void()> onReconnectSession;
  std::function<void(int width, int height, int scalePercent)> onApplyDisplay;
  std::function<void(const std::string& mode)> onApplyAndroidResolution;
  std::function<void(const std::string& mode)> onApplyLinuxScaleMode;
  std::function<void(const std::string& displayId)> onSelectDisplay;
  std::function<void(const std::string& displayId, int width, int height, int scalePercent)> onApplyPhysicalDisplay;
  std::function<void(int fps, int bitrateMbps, bool preferHevc, bool useVdd, bool privacyScreen, bool redirectAudio, bool lockOnDisconnect, bool blockHostInput)> onApplyStreamSettings;
  std::function<void(const std::string& videoEncoder)> onApplyVideoEncoder;
  std::function<void(const std::string& kind, const std::string& addr)> onSwitchRoute;
  std::function<void(const DesktopControlClient::NetworkConfigUpdate&)> onApplyNetworkConfig;
  std::function<void(const std::vector<PortForwardRule>& rules)> onApplyPortForwards;
  std::function<void(bool enabled)> onToggleIntercept;
  std::function<void(bool enabled)> onToggleMuteWhenUnfocused;
  std::function<void(bool enabled)> onToggleRedirectClipboard;
  std::function<void(bool enabled)> onToggleRequireAuth;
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
      const std::string& sessionEndedReason = "",
      bool isFloating = false,
      bool isViewOnly = false);
  void updateStreamStats(double fps, double rxMbps, const std::string& codecTag, int64_t retransTotal = -1);
  void updateMicrophone(stream::MicState state);
  void showToast(const std::string& utf8Msg, hud_fmt::HudNoticeTone tone, UINT durationMs = 2600);
  void showToast(const std::string& utf8Msg, UINT durationMs = 2600);
  void clearToast();
  bool isToastVisibleForTest() const { return toastActive_ && !toastText_.empty(); }
  std::wstring toastTextForTest() const { return toastText_; }
  HWND toastWindow() const { return toastHwnd_; }
  void updateDisplayList(const stream::HostDisplayList& list);
  const stream::HostDisplayList& currentDisplayList() const { return displayList_; }
  void updateEncoderList(const stream::HostEncoderList& list);
  void tickElapsed();
  void reposition();
  void syncVisibility();
  void syncZOrder(bool force = false);
  void setOwnerVisible(bool visible);
  void setLightTheme(bool light);
  bool isLightThemeForTest() const { return lightTheme_; }
  void setUiFont(const std::string& family);
  const std::string& uiFontForTest() const { return uiFont_; }
  void openControlPanel();
  void closePanel();
  void closePanelAnimated();
  bool isPanelAnimatingForTest() const { return panelAnimActive_; }
  int panelAnimPadPxForTest() const { return panelAnimPadPx_; }
  int heroScrollXForTest() const { return heroScrollX_; }
  int heroMaxScrollXForTest() const { return heroMaxScrollX_; }
  static constexpr int kMaxHudTab = 7;
  void setActiveTab(int tab) {
    activeTab_ = (tab >= 0 && tab <= kMaxHudTab) ? tab : 0;
    panelScrollY_ = 0;
    heroScrollX_ = 0;
    hoverPanelIdx_ = -1;
    draggingSlider_ = false;
    dragSliderIdx_ = -1;
    draggingHeroRow_ = false;
    heroDragged_ = false;
    expandResPicker_ = false;
    expandScalePicker_ = false;
    expandLinuxScaleModePicker_ = false;
    expandProtocolConfig_ = false;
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
  bool isProtocolConfigExpandedForTest() const { return expandProtocolConfig_; }
  bool isViewOnlyForTest() const { return isViewOnly_; }
  bool isPanelItemEnabledForTest(const std::wstring& exactLabel) const {
    for (const auto& item : panelHits_) {
      if (item.label == exactLabel) return item.enabled;
    }
    return false;
  }
  bool isPanelItemSelectedForTest(const std::wstring& exactLabel) const {
    for (const auto& item : panelHits_) {
      if (item.label == exactLabel) return item.selected;
    }
    return false;
  }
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
  int panelHitWidthForTest(const std::wstring& exactLabel) const {
    for (const auto& item : panelHits_) {
      if (item.label == exactLabel) return item.rc.right - item.rc.left;
    }
    return 0;
  }
  bool clickPanelItemForTest(const std::wstring& exactLabel);
  bool clickPanelItemAtFractionForTest(const std::wstring& exactLabel, float frac);
  const std::vector<HudLine>& netHudLines() const { return netHudLines_; }
  static std::wstring sessionEndedCapsuleText(const std::string& reason) {
    if (reason == "taken_over") return L"连接已被接管";
    if (reason == "consent_rejected") return L"未获共享授权";
    if (reason == "consent_timeout") return L"等待确认超时";
    if (reason == "host_locked") return L"被控端已锁屏";
    if (reason == "control_denied") return L"对方未允许控制";
    if (reason == "peer_unpaired") return L"对方已解除配对";
    return L"连接已被断开";
  }
  bool isMicFloatingSupersededOnCapsule() const {
    return cfg_.sessionProtocol == "DIRECT_STREAM" &&
           cfg_.supportsStreamMicrophone() &&
           cfg_.showMicFloatingButton && !isViewOnly_ && !isFloating_;
  }
  std::wstring capsuleDisplayText() const {
    if (isSessionEnded_) {
      return sessionEndedCapsuleText(sessionEndedReason_);
    }
    if (isHostUpdating_) return L"被控端更新中...";
    if (isReconnecting_) return L"正在自动重连...";
    if (!isConnected_ && isConnecting_) return L"正在连接...";
    if (isAdaptingResolution_) return L"正在适配分辨率...";
    if (micState_ == stream::MicState::Streaming && !isMicFloatingSupersededOnCapsule()) {
      return L"控制 · 麦克风开启";
    }
    return isTempSuspended_ ? L"控制 · 已暂停" : L"控制";
  }
  bool isCompactControlIconMode() const {
    return true;
  }
  bool isControlOrbAlertState() const {
    return isSessionEnded_;
  }
  bool isControlOrbWarningState() const {
    return !isSessionEnded_ &&
           (isHostUpdating_ || isReconnecting_ || !isConnected_ || isAdaptingResolution_ || isTempSuspended_);
  }
  bool isPanelOpen() const { return panelOpen_; }
  bool isFloatingMode() const { return isFloating_; }
  bool isPortraitMode() const {
    if (actualW_ > 0 && actualH_ > 0) return actualH_ > actualW_;
    return cfg_.width > 0 && cfg_.height > cfg_.width;
  }
  bool isSessionEndedVisible() const { return isSessionEnded_; }
  bool isHostUpdatingVisible() const { return !isSessionEnded_ && isHostUpdating_; }
  bool isReconnectingVisible() const { return !isSessionEnded_ && !isHostUpdating_ && isReconnecting_; }
  bool isConnectingVisible() const { return !isSessionEnded_ && !isHostUpdating_ && !isReconnecting_ && !isConnected_ && isConnecting_; }
  bool isWaitModalVisible() const { return isSessionEnded_ || isHostUpdating_ || isReconnecting_ || (!isConnected_ && isConnecting_); }
  bool isWaitPrimaryButtonVisible() const {
    if (!isSessionEnded_) return true;
    return sessionEndedReason_ != "control_denied" && sessionEndedReason_ != "peer_unpaired";
  }
  bool clickWaitRetryForTest() {
    if (!isWaitPrimaryButtonVisible() || !callbacks_.onRetryReconnect) return false;
    callbacks_.onRetryReconnect();
    return true;
  }
  bool clickWaitExitForTest() {
    if (!callbacks_.onDisconnect) return false;
    callbacks_.onDisconnect();
    return true;
  }
  void setImeComposition(const std::wstring& text, int cursorPos, int anchorClientX, int anchorClientY);
  void setRemoteImeShown(bool shown);
  bool isImeSwitchButtonVisible() const { return shouldShowImeSwitchButton(); }
  bool clickImeSwitchForTest() {
    if (!shouldShowImeSwitchButton() || !callbacks_.onSendSpecialAction) return false;
    callbacks_.onSendSpecialAction(stream::SPECIAL_ANDROID_SWITCH_IME);
    return true;
  }
  bool isMicFloatingButtonVisible() const { return shouldShowMicFloatingButton(); }
  bool clickMicFloatingForTest() {
    if (!shouldShowMicFloatingButton() || !callbacks_.onToggleMicrophone) return false;
    callbacks_.onToggleMicrophone(!stream::micEnabled(micState_));
    return true;
  }
  float micSmoothedLevelForTest() const { return micSmoothedLevel_; }
  void tickMicLevelAnimationForTest() { tickMicLevelAnimation(); }
  bool isBottomNavVisible() const { return shouldShowBottomNavBar(); }
  bool clickBottomNavForTest(int tabIndex) {
    if (!shouldShowBottomNavBar() || isViewOnly_ || !callbacks_.onSendSpecialAction) return false;
    callbacks_.onSendSpecialAction(hud_fmt::androidBottomNavActionForTab(tabIndex));
    return true;
  }
  void prepareBottomNavForSize(int width, int height, bool repaint = false);
  void clearBottomNavSurface(bool repaint = false);
  bool handleBottomNavMouseMessage(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp, LRESULT& outLres);
  HWND netHudWindow() const { return netHudHwnd_; }
  HWND imePillWindow() const { return imePillHwnd_; }
  HWND capsuleWindow() const { return capsuleHwnd_; }
  HWND imeSwitchWindow() const { return imeSwitchHwnd_; }
  HWND micFloatingWindow() const { return micFloatingHwnd_; }
  HWND panelWindow() const { return panelHwnd_; }
  HWND waitWindow() const { return waitHwnd_; }
  HWND floatingOverlayWindow() const { return floatingOverlayHwnd_; }
  float capsuleFraction() const { return capsuleFraction_; }
  void setCapsuleFractionForTest(float fraction) {
    capsuleFraction_ = std::clamp(fraction, 0.0f, 1.0f);
    repositionCapsule();
    if (panelOpen_) repositionPanel();
  }
  stream::FloatingDockEdge floatingDockEdge() const { return floatingDockEdge_; }
  void resetFloatingDockState();
  void popOutFloatingFromDock();
  void setFloatingControlsVisibleForTest(bool visible) {
    floatingControlsVisible_ = visible;
    repositionFloatingOverlay();
  }
  void setFloatingDockEdgeForTest(stream::FloatingDockEdge edge) {
    floatingDockEdge_ = edge;
    floatingDragDockHint_ = edge;
    floatingEdgeHandleAlpha_ = (edge == stream::FloatingDockEdge::NONE) ? 0.0f : 1.0f;
    if (edge != stream::FloatingDockEdge::NONE) {
      floatingControlsVisible_ = false;
      floatingHoverBtn_ = -1;
    }
    repositionFloatingOverlay();
  }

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
      TOGGLE_LINUX_SCALE_MODE_PICKER,
      TOGGLE_FULLSCREEN,
      TOGGLE_VIEW_ONLY,
      TOGGLE_FLOATING,
      TOGGLE_ORIENTATION,
      SEND_CAD,
      SEND_WIN,
      SEND_MAC_CMD_TAB,
      SEND_MAC_SPOTLIGHT,
      SEND_SPECIAL_ACTION,
      TOGGLE_ANDROID_KEEP_UNLOCKED,
      TOGGLE_ANDROID_DIM_SCREEN,
      TOGGLE_ANDROID_BOTTOM_NAV,
      SYNC_CLIPBOARD,
      TOGGLE_REDIRECT_CLIPBOARD,
      RECONNECT_SESSION,
      DISCONNECT,
      SET_RES,
      SET_ANDROID_RES,
      SET_SCALE,
      SET_LINUX_SCALE_MODE,
      SELECT_DISPLAY,
      SET_PHYS_RES,
      SET_PHYS_SCALE,
      SET_STREAM_FPS,
      SET_STREAM_BITRATE,
      SET_STREAM_BITRATE_SLIDER,
      SET_STREAM_CODEC,
      SET_VIDEO_ENCODER,
      TOGGLE_STREAM_VDD,
      TOGGLE_STREAM_PRIVACY,
      TOGGLE_STREAM_AUDIO,
      SET_AUDIO_VOLUME_SLIDER,
      TOGGLE_MICROPHONE,
      SET_MICROPHONE_CODEC,
      TOGGLE_SHOW_MIC_FLOATING,
      TOGGLE_MUTE_WHEN_UNFOCUSED,
      TOGGLE_STREAM_LOCK,
      TOGGLE_REQUIRE_AUTH,
      TOGGLE_STREAM_BLOCK_INPUT,
      SWITCH_ROUTE,
      TOGGLE_PROTOCOL_CONFIG_SECTION,
      SET_DRAFT_PROTOCOL,
      SET_DRAFT_TRANSPORT,
      TOGGLE_AUTO_SWITCH_RELAY,
      SET_IDLE_PREWARM_MODE,
      SET_PUNCH_STRENGTH,
      TOGGLE_RELAY_POOL_NODE,
      EDIT_NETWORK_TEXT_PARAMS,
      RESET_NETWORK_DRAFT,
      APPLY_NETWORK_DRAFT,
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
      RELAY_POOL_CHIP,
      PRIMARY_BTN,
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
    bool wrapSubLabel = false;
    bool horizontalScroll = false;
    std::string tileKey;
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
  static LRESULT CALLBACK imePillWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK capsuleWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK imeSwitchWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK micFloatingWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK panelWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK waitWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK toastWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK floatingWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);

  void renderNetHud(int winX, int winY);
  void renderImePill(int winX, int winY);
  void renderRightOrbButton(
      HWND targetHwnd,
      int winX,
      int winY,
      int visualSz,
      int shadowPad,
      int iconId,
      bool hovered,
      int stateTone = 0);
  void renderCapsule(int winX, int winY);
  void renderImeSwitchButton(int winX, int winY);
  void renderMicFloatingButton(int winX, int winY);
  void renderToast(int winX, int winY);
  void repositionToast();
  void tickToastAnimation();
  void syncWaitSpinnerTimer();
  void tickWaitSpinner();
  void syncMicLevelTimer();
  void tickMicLevelAnimation();
  void syncBottomNavSurface(bool repaint = true);
  bool queryBottomNavClientRect(RECT& outRc) const;
  void renderPanel(int winX, int winY, int anchorLocalX, int anchorLocalY);
  void renderWaitModal(int winX, int winY);
  void renderFloatingOverlay(int winX, int winY);
  bool shouldShowImeSwitchButton() const {
    return cfg_.isAndroidHost() && remoteImeShown_ && isConnected_ &&
           !isViewOnly_ && !panelOpen_ && !isFloating_ && !isWaitModalVisible();
  }
  bool shouldShowMicFloatingButton() const {
    return cfg_.sessionProtocol == "DIRECT_STREAM" &&
           cfg_.supportsStreamMicrophone() &&
           cfg_.showMicFloatingButton && isConnected_ &&
           !isViewOnly_ && !panelOpen_ && !isFloating_ && !isWaitModalVisible();
  }
  bool shouldShowBottomNavBar() const {
    return cfg_.isAndroidHost() && androidBottomNav_ && !isFloating_ && !isWaitModalVisible();
  }
  void updateRightRailDragDeltaY(int dy);
  bool ensureD2DResources();
  bool queryOwnerClientScreenRect(int& x, int& y, int& w, int& h) const;
  bool queryOwnerMonitorWorkRect(int& x, int& y, int& w, int& h) const;
  bool queryOwnerVisibleFrameRect(int& left, int& top, int& right, int& bottom) const;
  bool isPanelDockedOutsideRight(int clientW, int dpi) const;
  void repositionNetHud();
  void repositionImePill();
  void repositionCapsule();
  void repositionImeSwitchButton();
  void repositionMicFloatingButton();
  void repositionBottomNavBar();
  void repositionPanel();
  void repositionWaitModal();
  void repositionFloatingOverlay();
  void updateFloatingOverlayHitRects(int w, int h, int dpi);
  int hitTestFloatingButton(POINT pt) const;
  LRESULT hitTestFloatingBorder(POINT pt, int w, int h, int dpi) const;
  void scheduleFloatingControlsAutoHide();
  void hideFloatingControlsNow();
  void pushFloatingVelSample(int screenX, ULONGLONG nowTick);
  float computeFloatingVelocityX(int curScreenX, ULONGLONG nowTick) const;
  void updateFloatingDragEdgeHint(
      int curX, int winW, int workX, int workW, const RECT& monRc,
      int curScreenX, int totalDx, int dpi, bool allowLeftDock, bool allowRightDock);
  void settleFloatingAfterDrag(float velocityX, POINT curScreen, int totalDx);
  void startFloatingDockAnimation(int targetX, int targetY, int targetW, int targetH, bool poppingOut);
  void stopFloatingDockAnimation();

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
  void stopPanelDockAnimation();
  void applyStreamSettingsRefresh();
  bool isSliderItem(int idx) const;
  int evaluateSliderValueAt(int idx, int localX) const;
  void startSliderDrag(int idx, POINT pt);
  void updateSliderDrag(POINT pt, bool finish);
  void handlePanelClick(POINT pt);
  int hitTestPanel(POINT pt) const;
  bool isPointInHeroRow(POINT pt) const;
  bool isPointInHeroArea(POINT pt) const;
  std::string hitTestHeroTileKey(POINT pt) const;
  void updateHeroTileReorder(int clientX);
  void finishHeroTileReorder();
  void cancelHeroTileReorder(bool restoreOrder);
  void scrollHeroRowBy(int deltaX);
  void syncNetworkDraftFromConfig(bool force);
  bool hasPendingNetworkChanges() const;
  std::wstring currentNetworkBlockerMessage() const;
  bool openPortForwardRuleDialog(const PortForwardRule* existing);
  bool openNetworkParamsEditDialog(int kind);

  HWND ownerHwnd_ = nullptr;
  HWND netHudHwnd_ = nullptr;
  HWND imePillHwnd_ = nullptr;
  HWND capsuleHwnd_ = nullptr;
  HWND imeSwitchHwnd_ = nullptr;
  HWND micFloatingHwnd_ = nullptr;
  HWND panelHwnd_ = nullptr;
  HWND waitHwnd_ = nullptr;
  HWND toastHwnd_ = nullptr;
  HWND floatingOverlayHwnd_ = nullptr;
  HINSTANCE hInst_ = nullptr;
  HudCallbacks callbacks_{};

  ViewerConfig cfg_{};
  ViewerTelemetry telemetry_{};
  stream::HostDisplayList displayList_{};
  stream::HostEncoderList encoderList_{};
  bool hasEncoderList_ = false;
  int actualW_ = 1920;
  int actualH_ = 1080;
  bool isConnected_ = false;
  bool isConnecting_ = true;
  bool isFullscreen_ = false;
  bool isFloating_ = false;
  bool isViewOnly_ = false;
  stream::MicState micState_ = stream::MicState::Off;
  bool androidKeepUnlocked_ = false;
  bool androidDimScreen_ = false;
  bool androidBottomNav_ = false;
  bool isInterceptActive_ = false;
  bool isTempSuspended_ = false;
  bool isAdaptingResolution_ = false;
  bool isHostUpdating_ = false;
  bool isReconnecting_ = false;
  bool isSessionEnded_ = false;
  std::string sessionEndedReason_;
  int hostUpdatingWaitSec_ = 0;
  bool ownerVisible_ = true;
  bool lightTheme_ = false;
  std::string uiFont_;
  bool showStatsHud_ = true;
  bool panelOpen_ = false;
  bool topmostApplied_ = false;
  bool d2dRetained_ = false;
  int activeTab_ = 0;  // 0 = HOME, 1 = DISPLAY, 2 = SECURITY, 3 = NETWORK, 4 = MORE, 5 = INPUT
  bool expandResPicker_ = false;
  bool expandScalePicker_ = false;
  bool expandLinuxScaleModePicker_ = false;
  bool expandProtocolConfig_ = false;
  bool expandPortForward_ = false;
  bool networkDraftDirty_ = false;
  std::string draftProtocol_ = "DIRECT_STREAM";
  std::string draftTransportMode_ = "P2P_FIRST";
  std::vector<std::string> draftRelayPoolIds_;
  std::string draftHost_;
  int draftPort_ = 3389;
  std::string draftUsername_;
  std::string draftDomain_;
  std::string draftPassword_;
  bool draftHasPassword_ = false;
  bool modalDialogOpen_ = false;
  bool draggingSlider_ = false;
  int dragSliderIdx_ = -1;

  bool draggingCapsule_ = false;
  bool capsuleMoved_ = false;
  POINT capsuleDragStartScreen_{};
  float capsuleFraction_ = 0.5f;  // 0.0 (top) .. 1.0 (bottom), default 50%
  bool hoverCapsule_ = false;
  bool remoteImeShown_ = false;
  bool hoverImeSwitch_ = false;
  bool draggingImeSwitch_ = false;
  bool imeSwitchMoved_ = false;
  POINT imeSwitchDragStartScreen_{};
  bool hoverMicFloating_ = false;
  bool draggingMicFloating_ = false;
  bool micFloatingMoved_ = false;
  POINT micFloatingDragStartScreen_{};
  bool micLevelTimerActive_ = false;
  float micSmoothedLevel_ = 0.0f;
  float micLastDrawnLevel_ = 0.0f;
  std::wstring toastText_;
  hud_fmt::HudNoticeTone toastTone_ = hud_fmt::HudNoticeTone::Info;
  ULONGLONG toastStartTick_ = 0;
  ULONGLONG toastHoldMs_ = 2600;
  float toastAlpha_ = 0.0f;
  bool toastActive_ = false;
  bool toastTimerActive_ = false;
  int toastW_ = 160;
  int toastH_ = 40;
  bool waitSpinnerTimerActive_ = false;
  float waitSpinnerPhase_ = 0.0f;
  int hoverBottomNavIdx_ = -1;
  int pressedBottomNavIdx_ = -1;
  bool bottomNavDragging_ = false;
  bool bottomNavCancelledClick_ = false;
  bool bottomNavHandedOff_ = false;
  POINT bottomNavDownPt_{};
  int lastBottomNavW_ = 0;
  int lastBottomNavH_ = 0;
  bool lastBottomNavLight_ = false;
  bool lastBottomNavViewOnly_ = false;
  int lastBottomNavHover_ = -1;
  int lastBottomNavPress_ = -1;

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

  std::wstring imeCompText_;
  int imeCursorPos_ = 0;
  int imePillClientX_ = 0;
  int imePillClientY_ = 0;
  int imePillW_ = 0;
  int imePillH_ = 0;

  int capsuleW_ = 42;
  int capsuleH_ = 42;
  int orbShadowPad_ = 3;
  int imeSwitchSize_ = 42;

  int panelW_ = 380;
  int panelH_ = 520;
  int panelContentH_ = 0;
  int panelTitleDividerY_ = 0;
  int panelHeaderBottom_ = 0;
  int panelFooterTop_ = 0;
  int panelScrollY_ = 0;
  RECT heroViewportRc_{};
  int heroScrollX_ = 0;
  int heroMaxScrollX_ = 0;
  bool draggingHeroRow_ = false;
  bool heroDragged_ = false;
  bool reorderingHeroTile_ = false;
  bool heroTileOrderLoaded_ = false;
  std::vector<std::string> heroTileOrder_;
  std::vector<std::string> heroReorderStartOrder_;
  std::string heroPressedTileKey_;
  int heroDragStartClientX_ = 0;
  int heroDragStartClientY_ = 0;
  int heroLastClientX_ = 0;
  int heroReorderAnchorX_ = 0;
  int heroReorderOffsetX_ = 0;
  int heroDragStartScrollX_ = 0;
  int heroTileWidthPx_ = 72;
  int heroTileGapPx_ = 6;
  int heroTileCount_ = 0;
  int hoverPanelIdx_ = -1;
  bool panelAnimActive_ = false;
  bool panelAnimClosing_ = false;
  ULONGLONG panelAnimStartTick_ = 0;
  int panelAnimDurationMs_ = 235;
  int panelAnimPadPx_ = 0;
  float panelAnimScaleX_ = 1.0f;
  float panelAnimScaleY_ = 1.0f;
  float panelAnimAlpha_ = 1.0f;

  int waitW_ = 400;
  int waitH_ = 206;
  RECT waitRetryRc_{};
  RECT waitExitRc_{};
  int waitHoverBtn_ = -1;

  int floatingW_ = 360;
  int floatingH_ = 220;
  bool floatingControlsVisible_ = false;
  int floatingHoverBtn_ = -1;  // 0=close, 1=mute, 2=restore
  bool draggingFloating_ = false;
  bool resizingFloating_ = false;
  LRESULT floatingResizeHit_ = HTCLIENT;
  int floatingResizeCornerDrives_ = -1;
  RECT floatingResizeStartOwnerRc_{};
  bool floatingMoved_ = false;
  POINT floatingDragStartScreen_{};
  int floatingDragStartOwnerX_ = 0;
  int floatingDragStartOwnerY_ = 0;
  RECT floatingCloseRc_{};
  RECT floatingMuteRc_{};
  RECT floatingRestoreRc_{};
  stream::FloatingDockEdge floatingDockEdge_ = stream::FloatingDockEdge::NONE;
  stream::FloatingDockEdge floatingDragDockHint_ = stream::FloatingDockEdge::NONE;
  float floatingEdgeHandleAlpha_ = 0.0f;
  bool floatingDockTabHover_ = false;
  bool floatingOwnerHiddenForDock_ = false;
  int floatingUndockedW_ = 360;
  int floatingUndockedH_ = 220;
  int floatingUndockedCenterY_ = 0;
  bool floatingDockAnimActive_ = false;
  int floatingAnimStartX_ = 0;
  int floatingAnimStartY_ = 0;
  int floatingAnimStartW_ = 0;
  int floatingAnimStartH_ = 0;
  int floatingAnimTargetX_ = 0;
  int floatingAnimTargetY_ = 0;
  int floatingAnimTargetW_ = 0;
  int floatingAnimTargetH_ = 0;
  ULONGLONG floatingAnimStartTick_ = 0;
  int floatingAnimDurationMs_ = 200;
  bool floatingAnimSpringPop_ = false;
  struct FloatingVelSample {
    int x = 0;
    ULONGLONG tick = 0;
  };
  FloatingVelSample floatingVelSamples_[6]{};
  int floatingVelCount_ = 0;

  std::vector<HitItem> panelHits_;
  std::vector<PanelCard> panelCards_;
  std::vector<PanelDivider> panelDividers_;
  std::vector<RECT> panelSegTracks_;
  std::vector<PanelText> panelTexts_;
  std::vector<PanelRouteBadge> panelStaticRoutes_;
};

}  // namespace ldq_viewer
