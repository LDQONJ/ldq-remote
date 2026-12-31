#pragma once

#include "hud_format.hpp"
#include "stream_protocol.hpp"
#include "svg_icons_cairo.hpp"
#include "viewer_protocol.hpp"

#include <gtk/gtk.h>

#include <functional>
#include <string>
#include <unordered_map>
#include <vector>

namespace ldq_viewer {

enum class HudPage {
  Home = 0,
  Display = 1,
  Security = 2,
  Network = 3,
  More = 4,
  Input = 5,
  P2P = 6,
  Audio = 7,
};

enum class WaitModalMode {
  Hidden = 0,
  Connecting,
  AwaitingConsent,
  HostUpdating,
  Reconnecting,
  SessionEnded,
};

struct HudSnapshot {
  ViewerConfig cfg;
  ViewerTelemetry telemetry;
  stream::HostDisplayList displays;
  stream::HostEncoderList encoders;
  bool connected = false;
  bool hasVideoInfo = false;
  bool fullscreen = false;
  bool viewOnly = false;
  bool microphoneEnabled = false;
  bool microphoneStreaming = false;
  std::string microphoneHint;
  bool isFloating = false;
  bool showStatsHud = true;
  bool interceptPaused = false;
  bool isAdaptingResolution = false;
  int actualW = 0;
  int actualH = 0;
  int64_t elapsedSeconds = 0;
  double streamFpsNow = 0.0;
  double streamRxMbps = 0.0;
  std::string streamCodecTag;
  std::string networkLabel;
  int64_t streamRetransTotal = -1;
  std::string statusNotice;
  bool isLightTheme = false;
  std::string uiFont;
};

struct HudCallbacks {
  std::function<void()> onClosePanel;
  std::function<void()> onDisconnect;
  std::function<void()> onToggleFullscreen;
  std::function<void(bool)> onToggleAudio;
  std::function<void(int, bool)> onSetAudioVolume;
  std::function<void(bool)> onToggleMicrophone;
  std::function<void(const std::string&)> onSetMicrophoneCodec;
  std::function<void(bool)> onSetShowMicFloating;
  std::function<void(bool)> onToggleViewOnly;
  std::function<void()> onToggleFloating;
  std::function<void()> onRotateScreen;
  std::function<void(uint8_t)> onSendSpecialAction;
  std::function<void(const std::string&)> onSendMacShortcut;
  std::function<void()> onSyncClipboardNow;
  std::function<void(bool)> onToggleAndroidKeepUnlocked;
  std::function<void(bool)> onToggleAndroidDimScreen;
  std::function<void(bool)> onToggleAndroidBottomNav;
  std::function<void()> onOpenFileTransfer;
  std::function<void(bool)> onSetVirtualDisplay;
  std::function<void(const std::string&)> onSelectDisplay;
  std::function<void(int, int)> onSetResolution;
  std::function<void(const std::string&)> onSetAndroidResolutionMode;
  std::function<void(const std::string&)> onSetLinuxScaleMode;
  std::function<void(int)> onSetScalePercent;
  std::function<void(int)> onSetStreamFps;
  std::function<void(int)> onSetTargetBitrateMbps;
  std::function<void(bool)> onSetPreferHevc;
  std::function<void(const std::string&)> onSetVideoEncoder;
  std::function<void(bool)> onSetRequireAuth;
  std::function<void(bool)> onSetPrivacyScreen;
  std::function<void(bool)> onSetLockOnDisconnect;
  std::function<void(const std::string&, const std::string&, bool)> onQuickSwitchTransport;
  std::function<void()> onReconnectSession;
  std::function<void(const std::string&, const std::string&)> onSwitchRoute;
  std::function<void(const DesktopControlClient::NetworkConfigUpdate&)> onApplyNetworkConfig;
  std::function<void(const std::vector<PortForwardRule>&)> onSetPortForwards;
  std::function<void(bool)> onSetInterceptSystemKeys;
  std::function<void()> onResumeIntercept;
  std::function<void(bool)> onSetShowStatsHud;
  std::function<void(bool)> onSetMuteWhenUnfocused;
  std::function<void(bool)> onSetRedirectClipboard;
  std::function<void(bool)> onSetBlockHostInput;
  std::function<void()> onWaitModalCancel;
  std::function<void()> onWaitModalRetry;
};

class HudPanel {
 public:
  HudPanel() = default;
  ~HudPanel();

  void attachToOverlay(GtkOverlay* overlay, GtkWindow* parentWin, GtkWidget* anchorWidget, HudCallbacks cb);
  void applyTheme(bool isLight, const std::string& uiFont);

  void open(HudPage page, const HudSnapshot& snap, int winW, int winH, double anchorFraction = 0.5);
  void close();
  bool isOpen() const { return open_; }
  bool isDockedOutside() const { return dockedOutside_; }
  HudPage currentPage() const { return page_; }

  void updateSnapshot(const HudSnapshot& snap, int winW, int winH, double anchorFraction = 0.5);
  void repositionIfDocked(int winW, int winH, double anchorFraction);
  void updateLiveTelemetryOnly(const HudSnapshot& snap);

  // Wait / Reconnecting / Session Ended centered modal
  void showWaitModal(
      WaitModalMode mode,
      const std::string& badge,
      const std::string& title,
      const std::string& subtitle,
      const std::string& primaryBtnLabel,
      const std::string& elapsedText,
      bool isDanger,
      bool isWarning);
  void updateWaitModalElapsed(const std::string& elapsedText);
  void hideWaitModal();
  bool isWaitModalVisible() const { return waitMode_ != WaitModalMode::Hidden; }

 private:
  enum class ChevronDir { Left, Right, Down };

  struct SegOption {
    std::string label;
    bool selected = false;
    bool enabled = true;
    std::function<void()> onSelect;
  };

  struct ChipItem {
    GtkWidget* widget = nullptr;
    int estWidthPx = 64;
  };

  struct LiveRouteWidgets {
    GtkWidget* metricLbl = nullptr;
    GtkWidget* dotWidget = nullptr;
    bool isActive = false;
  };

  void rebuildHeader();
  void updateLiveHomeHeader();
  void rebuildCurrentPage(bool preserveScroll = true);
  void rebuildHomePage(GtkBox* content);
  void rebuildDisplayPage(GtkBox* content);
  void rebuildSecurityPage(GtkBox* content);
  void rebuildNetworkPage(GtkBox* content);
  void rebuildMorePage(GtkBox* content);
  void rebuildAudioPage(GtkBox* content);
  void rebuildInputPage(GtkBox* content);
  void rebuildP2pPage(GtkBox* content);

  void openPortForwardDialog(const PortForwardRule* editRule, int editIndex);
  bool isActiveDisplayPhysical() const;
  std::string currentEffectiveDisplayId() const;
  int currentPanelInnerWidth(int cardPadX) const;

  GtkWidget* makeSvgIconWidget(const SvgStrokeIconSpec& spec, int sizePx, const std::string& colorHex);
  GtkWidget* makeChevronWidget(ChevronDir dir, int sizePx, const std::string& colorHex);
  GtkWidget* makeDotWidget(int diameterPx, const std::string& colorHex);
  GtkWidget* makeDivider();
  GtkWidget* makeSectionTitle(const std::string& title);
  GtkWidget* makePillSwitch(bool isOn, bool enabled);
  GtkWidget* makeToggleRow(const std::string& title, const std::string& subtitle, bool isOn, bool enabled, std::function<void(bool)> onToggle);
  GtkWidget* makeHeroTile(const std::string& tileKey, const SvgStrokeIconSpec& icon, const std::string& label, int tileW, bool selected, bool danger, std::function<void()> onClick);
  void beginHeroTileReorder();
  void updateHeroTileReorder(double xRoot);
  void finishHeroTileReorder();
  void cancelHeroTileReorder(bool restoreOrder);
  GtkWidget* makeNavRow(const SvgStrokeIconSpec& icon, const std::string& label, std::function<void()> onClick);
  GtkWidget* makeSplitExpandRow(const std::string& title, const std::string& value, bool expanded, std::function<void()> onClick, GtkWidget** outValueLbl = nullptr);
  GtkWidget* makeSegmentedBar(const std::vector<SegOption>& options);
  GtkWidget* makeMonochromeSlider(double frac, std::function<void(double, bool)> onChange, bool enabled = true);
  GtkWidget* makeChip(const std::string& label, bool selected, bool enabled, std::function<void()> onClick);
  GtkWidget* makeRelayChip(const std::string& label, bool selected, std::function<void()> onClick);
  GtkWidget* makeWrapChips(const std::vector<ChipItem>& chips, int maxRowWidthPx, int gapPx = 6);
  GtkWidget* makeActionButton(const std::string& label, const char* cssClass, bool enabled, std::function<void()> onClick);
  GtkWidget* makeCard(const char* styleClass = "ldq-card", int spacing = 0);
  void addDividedRows(GtkBox* container, const std::vector<GtkWidget*>& rows);

  void queryMonitorWorkArea(int& outW, int& outH) const;
  bool shouldDockOutside(int winW) const;
  void ensureExternalPopup();
  void syncDockContainer(bool dockOutside);
  void updatePanelGeometry(int winW, int winH);
  void updateInternalPanelAnchor(int winH);
  void showOrRepositionExternalPopup(bool forceReanchor);

  GtkWindow* parentWin_ = nullptr;
  GtkWidget* anchorWidget_ = nullptr;
  GtkCssProvider* cssProvider_ = nullptr;
  HudCallbacks cb_;

  // Control drawer widgets
  GtkWidget* panelScrim_ = nullptr;
  GtkWidget* alignWrap_ = nullptr;
  GtkWidget* panelPopup_ = nullptr;
  GtkWidget* panelShell_ = nullptr;
  GtkWidget* headerContainer_ = nullptr;
  GtkWidget* headerDivider_ = nullptr;
  GtkWidget* homeDotWidget_ = nullptr;
  GtkWidget* homeTitleLbl_ = nullptr;
  GtkWidget* homeCodecBadgeLbl_ = nullptr;
  GtkWidget* homeMicBadgeLbl_ = nullptr;
  GtkWidget* homeSubtitleLbl_ = nullptr;
  GtkWidget* bannerBox_ = nullptr;
  GtkWidget* bannerDot_ = nullptr;
  GtkWidget* bannerLbl_ = nullptr;
  GtkWidget* scrollWin_ = nullptr;
  GtkWidget* contentBox_ = nullptr;

  // Live telemetry widgets on Network page (avoid full rebuild on 1Hz stats ticks)
  GtkWidget* netRttValLbl_ = nullptr;
  GtkWidget* netRttSubLbl_ = nullptr;
  GtkWidget* netLossValLbl_ = nullptr;
  GtkWidget* netLossSubLbl_ = nullptr;
  GtkWidget* netRxValLbl_ = nullptr;
  GtkWidget* netRxSubLbl_ = nullptr;
  GtkWidget* netTxValLbl_ = nullptr;
  GtkWidget* netTxSubLbl_ = nullptr;
  GtkWidget* netParamValLbl_ = nullptr;
  GtkWidget* netParamSubLbl_ = nullptr;
  GtkWidget* netInfoValLbl_ = nullptr;
  GtkWidget* netInfoSubLbl_ = nullptr;
  GtkWidget* bitrateValLbl_ = nullptr;
  GtkWidget* audioVolValLbl_ = nullptr;
  GtkWidget* netReachCountLbl_ = nullptr;
  std::unordered_map<std::string, LiveRouteWidgets> liveRouteRows_;

  // Wait modal widgets
  GtkWidget* waitScrim_ = nullptr;
  GtkWidget* waitCard_ = nullptr;
  GtkWidget* waitBadgeBox_ = nullptr;
  GtkWidget* waitBadgeDot_ = nullptr;
  GtkWidget* waitBadgeLbl_ = nullptr;
  GtkWidget* waitTitleLbl_ = nullptr;
  GtkWidget* waitSubLbl_ = nullptr;
  GtkWidget* waitStatusPill_ = nullptr;
  GtkWidget* waitSpinner_ = nullptr;
  GtkWidget* waitStatusDot_ = nullptr;
  GtkWidget* waitElapsedLbl_ = nullptr;
  GtkWidget* waitCancelBtn_ = nullptr;
  GtkWidget* waitRetryBtn_ = nullptr;
  WaitModalMode waitMode_ = WaitModalMode::Hidden;

  // Panel interactive state
  bool open_ = false;
  bool dockedOutside_ = false;
  double anchorFraction_ = 0.5;
  int lastAnchorX_ = -1;
  int lastAnchorY_ = -1;
  int lastParentRootX_ = -99999;
  int lastParentRootY_ = -99999;
  int lastPopupH_ = 0;
  HudPage lastPopupPage_ = HudPage::Home;
  HudPage page_ = HudPage::Home;
  HudSnapshot snap_{};
  bool themeApplied_ = false;
  bool lastThemeLight_ = false;
  std::string lastUiFont_;
  int panelWidthPx_ = hud_fmt::kDefaultControlPanelWidthDp;
  double heroScrollX_ = 0.0;
  bool heroTileOrderLoaded_ = false;
  std::vector<std::string> heroTileOrder_;
  std::vector<std::string> heroReorderStartOrder_;
  std::string heroDragKey_;
  GtkWidget* heroRow_ = nullptr;
  GtkWidget* heroScroll_ = nullptr;
  GtkWidget* heroDragBtn_ = nullptr;
  bool heroReordering_ = false;
  bool heroDragMoved_ = false;
  bool heroHasValidScrollLocalX_ = false;
  bool heroSuppressNextClick_ = false;
  guint heroHoldTimerId_ = 0;
  guint heroAutoScrollTimerId_ = 0;
  guint heroSuppressTimerId_ = 0;
  double heroPressStartXRoot_ = 0.0;
  double heroPressStartYRoot_ = 0.0;
  double heroPressScrollLocalX_ = 0.0;
  double heroDragStartXRoot_ = 0.0;
  double heroLastXRoot_ = 0.0;
  double heroLastScrollLocalX_ = 0.0;
  double heroDragAnchorXRoot_ = 0.0;
  int heroTileW_ = 72;
  int heroTileSpacing_ = 6;

  // Accordion & draft states
  bool resSectionOpen_ = false;
  bool scaleSectionOpen_ = false;
  bool linuxScaleModeOpen_ = false;
  bool netChannelOpen_ = false;
  bool portForwardOpen_ = false;

  // Network channel draft (applied on "应用并重连")
  bool hasNetDraft_ = false;
  std::string draftTransportMode_;
  std::vector<std::string> draftRelayPoolIds_;
  std::string netDraftErr_;
};

}  // namespace ldq_viewer
