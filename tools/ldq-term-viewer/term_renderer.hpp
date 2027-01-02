#pragma once

#include "term_tile_order.hpp"
#include "terminal_buffer.hpp"
#include "themes.hpp"

#include <windows.h>
#include <d2d1.h>
#include <dwrite.h>

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace ldq::termui {

template <typename T>
class ComRef {
public:
  ComRef() = default;
  ~ComRef() { reset(); }
  ComRef(const ComRef&) = delete;
  ComRef& operator=(const ComRef&) = delete;
  ComRef(ComRef&& o) noexcept : ptr_(o.ptr_) { o.ptr_ = nullptr; }
  ComRef& operator=(ComRef&& o) noexcept {
    if (this != &o) { reset(); ptr_ = o.ptr_; o.ptr_ = nullptr; }
    return *this;
  }
  T* get() const { return ptr_; }
  T* operator->() const { return ptr_; }
  explicit operator bool() const { return ptr_ != nullptr; }
  T** put() { reset(); return &ptr_; }
  void reset() {
    if (ptr_) { ptr_->Release(); ptr_ = nullptr; }
  }
private:
  T* ptr_ = nullptr;
};

enum class TabStatus {
  Connecting,
  Connected,
  Reconnecting,
  Detached,
  Exited,
  Error,
};

struct TabViewItem {
  uint32_t localId = 0;
  std::wstring title;
  TabStatus status = TabStatus::Connecting;
  bool active = false;
  bool editing = false;
  bool hasNotification = false;
};

enum class PanelPage { Home, Display, Notify, Network, Session, FontLatin, FontCjk };

struct TermNetRoute {
  std::string kind;
  std::string label;
  std::string nodeName;
  std::string addr;
  bool reachable = false;
  bool relayDisabled = false;
  double rttMs = 0.0;
  double lossPct = 0.0;
  bool current = false;
};

struct TermNetRelayEntry {
  std::string id;
  std::string name;
  std::string addr;
};

struct TermNetState {
  bool connected = false;
  std::string transportMode = "P2P_FIRST";
  bool autoSwitchRelay = true;
  bool hasTunnelToken = false;
  std::string tunnelServer;
  std::vector<std::string> relayPoolIds;
  std::vector<TermNetRelayEntry> relayPool;
  std::string modeLabel = "未连接";
  std::string activeRoute;
  std::string activeAddr;
  double rttMs = -1.0;
  double minRttMs = -1.0;
  double jitterMs = 0.0;
  double lossPct = 0.0;
  uint64_t rxBytesPerSec = 0;
  uint64_t txBytesPerSec = 0;
  uint64_t totalRxBytes = 0;
  uint64_t totalTxBytes = 0;
  int64_t startedAtMs = 0;
  bool relayDisabled = false;
  std::string notice;
  std::string error;
  std::vector<TermNetRoute> routes;
};

struct SystemFontItem {
  std::string family;       // canonical family name ("" = auto)
  std::wstring displayName; // localized display name
  bool isMono = false;
  bool hasCjk = false;
};

enum class HitKind {
  None,
  CaptionMin,
  CaptionMax,
  CaptionClose,
  TabItem,
  TabClose,
  TabScrollLeft,
  TabScrollRight,
  NewTabBtn,
  MenuDropBtn,
  DragTitlebar,
  RetryBtn,
  FloatOrb,
  PanelBackdrop,
  PanelSurface,
  PanelScrollbar,
  PanelCollapse,
  PanelBack,
  TileExit,
  TileNewTab,
  TileSync,
  ChipCtrlC,
  ChipCopy,
  ChipPaste,
  ChipSelectAll,
  NavDisplay,
  NavNotify,
  NavNetwork,
  NavSession,
  NotifyEnabled,
  NotifyAttention,
  NotifyDesktop,
  NotifyTabBadge,
  NotifySound,
  NotifyOnBell,
  NetQuickSwitch,
  NetReconnect,
  NetRouteRow,
  NetToggleProto,
  NetModeP2P,
  NetModeRelay,
  NetToggleAutoSwitch,
  NetRelayChip,
  NetApply,
  NetCancel,
  FontDec,
  FontInc,
  FontSlider,
  LineHeightDec,
  LineHeightInc,
  LineHeightReset,
  CellWidthDec,
  CellWidthInc,
  CellWidthReset,
  NavFontLatin,
  NavFontCjk,
  FontSearchBox,
  FontSearchClear,
  FontItemLatin,
  FontItemCjk,
  CursorBar,
  CursorBlock,
  CursorUnderline,
  AutoCopySwitch,
  InlineSuggestSwitch,
  ThemeFollow,
  ThemeDark,
  ThemeLight,
  ContrastOff,
  ContrastBalanced,
  ContrastHigh,
  SchemeChip,
  CredManage,
  ForceLogon,
  SessionSync,
  ScrollbarTrack,
  PasteModalBackdrop,
  PasteModalSurface,
  PasteModalCancel,
  PasteModalRaw,
  PasteModalSingleLine,
};

struct HitRegion {
  D2D1_RECT_F rect{};
  HitKind kind = HitKind::None;
  uint32_t tabId = 0;
  std::string data;
};

struct RenderFrameState {
  std::vector<TabViewItem> tabs;
  TerminalBuffer* activeBuffer = nullptr;
  std::wstring deviceName;
  std::wstring routeBadge;
  std::wstring activeTabTitle;
  std::wstring credLabel;
  bool isDarwinHost = false;
  bool isLinuxHost = false;
  bool localMode = false;
  bool tunnelConnected = false;
  TermNetState net;
  bool netProtoExpanded = false;
  bool netDraftDirty = false;
  std::string netDraftMode = "P2P_FIRST";
  std::vector<std::string> netDraftPoolIds;
  bool showReconnectBanner = false;
  bool reconnectShowRetry = true;
  std::wstring reconnectText;
  bool showEmptyCard = false;
  std::wstring emptyTitle;
  std::wstring emptyDesc;
  bool emptyShowRetry = false;
  std::wstring toastText;
  std::wstring imeCompStr;
  int imeCursorPos = 0;
  bool cursorBlinkOn = true;
  bool windowFocused = true;
  bool windowMaximized = false;
  int hoveredTabIdx = -1;
  bool hoveredTabClose = false;
  uint32_t dragTabId = 0;
  float dragOffsetX = 0.0f;
  float tabScrollX = 0.0f;
  HitKind hoveredKind = HitKind::None;
  std::string hoveredData;
  bool panelOpen = false;
  PanelPage panelPage = PanelPage::Home;
  float panelScrollY = 0.0f;
  bool panelScrollDragging = false;
  bool pasteModalOpen = false;
  int pasteModalBreaks = 0;
  int pasteModalLineCount = 0;
  int pasteModalCharCount = 0;
  std::vector<std::wstring> pasteModalPreviewLines;
  int pasteModalHiddenLines = 0;
  std::vector<std::string> termTileOrder;
  std::string dragTermTileKey;
  float dragTermTileOffsetX = 0.0f;
  std::wstring fontSearchQuery;
  bool fontSearchFocused = false;
  bool floatDragging = false;
  float floatDragX = -1.0f;
  float floatDragY = -1.0f;
  float scrollbarAlpha = 0.0f;
  float spinnerAngle = 0.0f;
  int hoverUrlRow = -1;
  int hoverUrlStartCol = 0;
  int hoverUrlEndCol = 0;
  TermPrefs prefs{};
  ColorScheme scheme{};
  bool panelIsLight = false;
};

class TermRenderer {
public:
  static constexpr float kTitlebarDip = 32.0f;
  static constexpr float kPadLeftDip = 8.0f;
  static constexpr float kPadTopDip = 8.0f;
  static constexpr float kPadRightDip = 8.0f;
  static constexpr float kPadBottomDip = 8.0f;
  static constexpr float kFloatOrbSizeDip = 40.0f;
  static constexpr float kFloatMarginDip = 10.0f;

  TermRenderer();
  ~TermRenderer();

  bool init(HWND hwnd);
  void updateDpi(UINT dpi);
  void resize(UINT pixelW, UINT pixelH);
  void updateFontSize(float fontSizePt);
  void updateLineHeight(float lineHeight);
  void updateCellWidth(float cellWidth);
  void updateFonts(float fontSizePt, const std::string& latinFamily, const std::string& cjkFamily,
                   float lineHeight = -1.0f, float cellWidth = -1.0f);
  float naturalLineHeightFactor() const { return naturalLineHeightFactor_; }
  float naturalCellWidthFactor() const { return naturalCellWidthFactor_; }
  std::wstring effectiveLatinFontName() const { return resolvedLatinFamily_; }
  float panelMaxScrollY() const { return panelMaxScrollY_; }
  float tabMaxScrollX() const { return tabMaxScrollX_; }
  float tabScrollStepX() const { return std::max(tabWidthDip_, (tabViewRight_ - tabViewLeft_) * 0.6f); }
  bool tabIndexVisibleRange(size_t idx, float& outLeft, float& outRight, float& outViewLeft, float& outViewRight) const {
    if (tabWidthDip_ <= 0.0f || tabViewRight_ <= tabViewLeft_) return false;
    outLeft = tabViewLeft_ + static_cast<float>(idx) * tabWidthDip_;
    outRight = outLeft + tabWidthDip_;
    outViewLeft = 0.0f;
    outViewRight = tabViewRight_ - tabViewLeft_;
    return true;
  }

  float cellWidthDip() const { return cellW_; }
  float cellHeightDip() const { return cellH_; }
  float dpiScale() const { return dpi_ / 96.0f; }
  float viewWidthDip() const { return viewW_; }
  float viewHeightDip() const { return viewH_; }

  void calcGridSize(int& outCols, int& outRows) const;
  bool pointToCell(float dipX, float dipY, int& outRow, int& outCol) const;
  bool pointToFracCell(float dipX, float dipY, int& outRow, float& outFracCol, bool clampY = false) const;
  D2D1_POINT_2F cellToDip(int row, int col) const;
  D2D1_RECT_F tabTitleRect(uint32_t localId) const;
  D2D1_RECT_F floatOrbRect(const TermPrefs& prefs, float overrideX = -1.0f, float overrideY = -1.0f) const;

  void render(const RenderFrameState& st);
  HitRegion hitTest(float dipX, float dipY) const;
  const std::vector<HitRegion>& hitRegions() const { return hits_; }
  const D2D1_RECT_F& fontSliderRect() const { return fontSliderRect_; }
  const D2D1_RECT_F& scrollbarRect() const { return scrollbarRect_; }
  const D2D1_RECT_F& fontSearchRect() const { return fontSearchRect_; }
  const D2D1_RECT_F& panelScrollTrackRect() const { return panelScrollTrackRect_; }
  const D2D1_RECT_F& panelScrollThumbRect() const { return panelScrollThumbRect_; }
  D2D1_RECT_F calcFontSearchRect(const TermPrefs& prefs, float overrideOrbX = -1.0f, float overrideOrbY = -1.0f) const;
  static void getPanelSearchColors(bool isLight, uint32_t& outBg, uint32_t& outFg, uint32_t& outMuted);

private:
  bool ensureTarget();
  void discardTarget();
  void rebuildTextFormats();
  void ensureFontLists();
  void measureCellMetrics();
  D2D1_COLOR_F rgb(uint32_t c, float alpha = 1.0f) const;
  void fillRect(const D2D1_RECT_F& r, uint32_t c, float alpha = 1.0f);
  void drawRect(const D2D1_RECT_F& r, uint32_t c, float stroke = 1.0f, float alpha = 1.0f);
  void fillRoundRect(const D2D1_RECT_F& r, float rad, uint32_t c, float alpha = 1.0f);
  void drawRoundRect(const D2D1_RECT_F& r, float rad, uint32_t c, float stroke = 1.0f, float alpha = 1.0f);
  void drawText(const std::wstring& txt, const D2D1_RECT_F& r, IDWriteTextFormat* fmt, uint32_t c,
                float alpha = 1.0f, DWRITE_TEXT_ALIGNMENT align = DWRITE_TEXT_ALIGNMENT_LEADING,
                DWRITE_PARAGRAPH_ALIGNMENT valign = DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
                bool ellipsis = true);
  float measureTextWidth(const std::wstring& txt, IDWriteTextFormat* fmt) const;
  float measureWrappedTextHeight(const std::wstring& txt, float maxW, IDWriteTextFormat* fmt) const;
  void drawWrappedText(const std::wstring& txt, const D2D1_RECT_F& r, IDWriteTextFormat* fmt, uint32_t c,
                       float alpha = 1.0f);
  bool drawBoxOrBlockGlyph(uint32_t cp, float x, float y, float w, float h, uint32_t fg);
  bool drawBrailleGlyph(uint32_t cp, float x, float y, float w, float h, uint32_t fg);
  void drawSvgIcon(int iconIdx, float cx, float cy, float size, uint32_t color, float alpha = 1.0f);
  void drawChevron(float cx, float cy, float size, bool down, uint32_t color, float alpha = 1.0f);

  void clearGlyphCache();
  void drawTitlebar(const RenderFrameState& st);
  void drawTerminalGrid(const RenderFrameState& st);
  void drawScrollbar(const RenderFrameState& st);
  void drawReconnectBanner(const RenderFrameState& st);
  void drawEmptyCard(const RenderFrameState& st);
  void drawFloatOrb(const RenderFrameState& st);
  void drawControlPanel(const RenderFrameState& st, const D2D1_RECT_F& orbRect);
  void drawPasteConfirmModal(const RenderFrameState& st);
  void drawToast(const RenderFrameState& st);

  HWND hwnd_ = nullptr;
  UINT dpi_ = 96;
  UINT pixelW_ = 980;
  UINT pixelH_ = 620;
  float viewW_ = 980.0f;
  float viewH_ = 620.0f;
  float fontSizePt_ = 10.5f;
  float lineHeight_ = 0.0f; // 0 = auto (font natural advanceHeight)
  float naturalLineHeightFactor_ = 1.32f;
  float cellWidthFactor_ = 0.0f; // 0 = auto
  float naturalCellWidthFactor_ = 0.60f;
  std::string latinFamilyPref_;
  std::string cjkFamilyPref_;
  std::wstring resolvedLatinFamily_ = L"Consolas";
  std::wstring resolvedCjkFamily_;
  float cellW_ = 8.0f;
  float cellH_ = 18.0f;
  float gridOriginX_ = kPadLeftDip;
  float gridOriginY_ = kTitlebarDip + kPadTopDip;
  float latinAscentDip_ = 14.0f;
  float latinDescentDip_ = 4.0f;
  float latinLineGapDip_ = 0.0f;
  float baselineDip_ = 13.0f;
  float panelMaxScrollY_ = 0.0f;
  float tabMaxScrollX_ = 0.0f;
  float tabViewLeft_ = 8.0f;
  float tabViewRight_ = 8.0f;
  float tabWidthDip_ = 112.0f;
  bool fontListsLoaded_ = false;
  std::vector<SystemFontItem> latinFonts_;
  std::vector<SystemFontItem> cjkFonts_;

  ComRef<ID2D1Factory> d2dFactory_;
  ComRef<IDWriteFactory> dwFactory_;
  struct GlyphCache;
  std::unique_ptr<GlyphCache> glyphCache_;
  ComRef<IDWriteTypography> monoTypography_;
  ComRef<IDWriteFontCollection> bundledFontCollection_;
  void* bundledLoaderToken_ = nullptr;
  bool bundledLoadersRegistered_ = false;
  ComRef<ID2D1HwndRenderTarget> rt_;
  ComRef<ID2D1SolidColorBrush> brush_;
  ComRef<ID2D1StrokeStyle> dashedStyle_;
  ComRef<ID2D1StrokeStyle> roundStyle_;
  ComRef<ID2D1PathGeometry> svgStrokeIcons_[7];
  ComRef<ID2D1PathGeometry> svgFillIcons_[7];
  float svgStrokeWidths_[7]{};

  ComRef<IDWriteTextFormat> termFmt_;
  ComRef<IDWriteTextFormat> termBoldFmt_;
  ComRef<IDWriteTextFormat> termCjkFmt_;
  ComRef<IDWriteTextFormat> termCjkBoldFmt_;
  ComRef<IDWriteTextFormat> uiFmt_;
  ComRef<IDWriteTextFormat> uiTabFmt_;
  ComRef<IDWriteTextFormat> uiTabSemiFmt_;
  ComRef<IDWriteTextFormat> uiSmallFmt_;
  ComRef<IDWriteTextFormat> uiTitleFmt_;
  ComRef<IDWriteTextFormat> uiModalTitleFmt_;
  ComRef<IDWriteTextFormat> uiSemiFmt_;
  ComRef<IDWriteTextFormat> uiTinyFmt_;
  ComRef<IDWriteTextFormat> uiMonoFmt_;
  ComRef<IDWriteTextFormat> uiPreviewMonoFmt_;
  ComRef<IDWriteTextFormat> uiCaptionIconFmt_;

  std::vector<HitRegion> hits_;
  std::vector<std::pair<uint32_t, D2D1_RECT_F>> tabTitleRects_;
  D2D1_RECT_F fontSliderRect_{};
  D2D1_RECT_F scrollbarRect_{};
  D2D1_RECT_F fontSearchRect_{};
  D2D1_RECT_F panelScrollTrackRect_{};
  D2D1_RECT_F panelScrollThumbRect_{};
};

} // namespace ldq::termui
