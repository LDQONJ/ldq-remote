#pragma once

#include "color_schemes.hpp"

#ifdef small
#pragma push_macro("small")
#undef small
#define LDQ_RESTORE_WIN_SMALL_MACRO 1
#endif
extern "C" {
#include "vterm.h"
}
#ifdef LDQ_RESTORE_WIN_SMALL_MACRO
#pragma pop_macro("small")
#undef LDQ_RESTORE_WIN_SMALL_MACRO
#endif

#include <cstdint>
#include <deque>
#include <functional>
#include <list>
#include <string>
#include <unordered_map>
#include <vector>

namespace ldq::termui {

enum class TermNotificationKind : uint8_t {
  Bell = 0,
  Osc9 = 1,
  Osc99 = 2,
  Osc777 = 3,
};

struct TermNotification {
  TermNotificationKind kind = TermNotificationKind::Bell;
  std::string title;
  std::string body;
};

struct TermGhostSuggestion {
  bool active = false;
  int row = 0;       // 0-based viewport row where ghost suffix begins
  int col = 0;       // 0-based viewport col where ghost suffix begins
  bool cursorAtEnd = false;
  std::string suffix; // UTF-8 single-line suffix (no CR/LF)
};

struct RenderCell {
  uint32_t chars[VTERM_MAX_CHARS_PER_CELL] = {};
  uint8_t charCount = 0;
  uint8_t width = 1;
  uint32_t fg = 0xE4E4E7;
  uint32_t bg = 0x0C0C0C;
  bool bold = false;
  bool faint = false;
  bool italic = false;
  bool strike = false;
  uint8_t underline = 0;
  bool reverse = false;
  bool conceal = false;
  bool selected = false;
};

struct TermPos {
  // Absolute line index: [0 .. scrollbackSize-1] are scrollback rows,
  // [scrollbackSize .. scrollbackSize+rows-1] are live screen rows.
  int line = 0;
  int col = 0;
  bool operator==(const TermPos& o) const { return line == o.line && col == o.col; }
  bool operator!=(const TermPos& o) const { return !(*this == o); }
  bool operator<(const TermPos& o) const { return line != o.line ? line < o.line : col < o.col; }
};

class TerminalBuffer {
public:
  static constexpr uint32_t kWideTailSentinel = 0xFFFFFFFFu;
  static constexpr size_t kMaxScrollback = 10000;

  using OutputFn = std::function<void(const char*, size_t)>;
  using TitleFn = std::function<void(const std::string&)>;
  using ClipboardFn = std::function<void(int selectionMask, const std::string& utf8)>;
  using NotificationFn = std::function<void(const TermNotification&)>;

  TerminalBuffer(int cols, int rows, const ColorScheme& scheme);
  ~TerminalBuffer();

  TerminalBuffer(const TerminalBuffer&) = delete;
  TerminalBuffer& operator=(const TerminalBuffer&) = delete;

  void setOutputCallback(OutputFn fn) { onOutput_ = std::move(fn); }
  void setTitleCallback(TitleFn fn) { onTitle_ = std::move(fn); }
  void setClipboardCallback(ClipboardFn fn) { onClipboard_ = std::move(fn); }
  void setNotificationCallback(NotificationFn fn) { onNotification_ = std::move(fn); }
  void setNotificationsSuppressed(bool suppressed) { notificationsSuppressed_ = suppressed; }
  bool notificationsSuppressed() const { return notificationsSuppressed_; }
  void setSuppressQueryReplies(bool suppress) { suppressQueryReplies_ = suppress; }
  bool suppressQueryReplies() const { return suppressQueryReplies_; }

  // Inline ghost command suggestion (populated via private OSC 7771 from ldq-term-host)
  const TermGhostSuggestion& ghostSuggestion() const { return ghost_; }
  void clearGhostSuggestion();
  bool canRenderGhost() const;
  bool canAcceptGhostAtCursor() const;
  std::string consumeGhostAll();
  std::string consumeGhostNextWord();
  void onLocalTypedChar(uint32_t cp);
  static int codepointDisplayWidth(uint32_t cp);

  void applyColorScheme(const ColorScheme& scheme);
  void writeBytes(const void* data, size_t len);
  void resize(int cols, int rows);

  // Encoding helpers forwarding through libvterm's output callback
  void sendUnichar(uint32_t cp, int vtermMod);
  void sendKey(int vtermKey, int vtermMod);
  void sendPaste(const std::string& utf8);
  void sendMouseMove(int row, int col, int vtermMod);
  void sendMouseButton(int button, bool pressed, int vtermMod);
  void setFocus(bool focused);

  int cols() const { return cols_; }
  int rows() const { return rows_; }
  int scrollbackSize() const { return static_cast<int>(scrollback_.size()); }
  int scrollOffset() const { return scrollOffset_; } // 0 = bottom (live screen)
  int totalLines() const { return scrollbackSize() + rows_; }
  bool altScreen() const { return altScreen_; }
  bool framedMode() const { return framedMode_; }
  bool win32InputMode() const { return win32InputMode_; }
  bool bracketedPaste() const { return bracketedPaste_; }
  bool cursorVisible() const { return cursorVisible_; }
  int mouseMode() const { return mouseMode_; } // VTERM_PROP_MOUSE_*
  VTermPos cursorPos() const { return cursorPos_; }
  std::string lastTitle() const { return lastTitle_; }

  void scrollBy(int deltaLines); // positive = scroll up into history
  void scrollToOffset(int offset);
  void scrollToBottom() { scrollOffset_ = 0; }

  // Selection (half-open [start, end) boundary coordinates across scrollback + screen)
  bool hasSelection() const { return hasSelection_; }
  void clearSelection() { hasSelection_ = false; }
  void startSelection(TermPos anchor);
  void updateSelection(TermPos active);
  void setSelectionRange(TermPos anchor, TermPos active);
  int snapSelectionBoundary(int absLine, float fracCol) const;
  bool getWordRangeAt(TermPos pos, TermPos& outStart, TermPos& outEnd) const;
  bool getLogicalLineRangeAt(int absLine, TermPos& outStart, TermPos& outEnd) const;
  void selectWordAt(TermPos pos);
  void selectLineAt(int absLine);
  void selectAll();
  bool getSelectedRangeOnLine(int absLine, int& outStart, int& outEnd) const;
  bool isCellSelected(int absLine, int col) const;
  std::string getSelectedTextUtf8(bool singleLine = false) const;
  std::string urlAtViewportCell(int viewRow, int col) const;
  bool urlSpanAtViewportCell(int viewRow, int col, std::string& outUrl, int& outStartCol, int& outEndCol) const;

  // Map a viewport row (0..rows-1) to absolute line index
  int viewportRowToAbsLine(int viewRow) const;
  bool getViewportCell(int viewRow, int col, RenderCell& out) const;

  // Helper: convert client row/col to absolute TermPos
  TermPos viewportToAbs(int viewRow, int col) const;

  // Append local diagnostic message (e.g. "[进程已退出]") directly into VT stream
  void appendLocalText(const char* utf8);

  bool consumeDirty() {
    bool d = dirty_;
    dirty_ = false;
    return d;
  }
  void markDirty() { dirty_ = true; }

private:
  struct SbRow {
    std::vector<VTermScreenCell> cells;
    bool continuation = false;
  };

  void getRawCell(int absLine, int col, VTermScreenCell& out) const;
  static bool isWideTail(const VTermScreenCell& c) { return c.width == 0 || c.chars[0] == kWideTailSentinel; }
  uint32_t resolveColor(const VTermColor& c, bool isFg) const;

public:
  void setContrastBoostMode(int mode); // 0=off, 1=balanced (3.0), 2=high (4.5)
  int contrastBoostMode() const { return contrastBoostMode_; }

private:
  uint32_t adaptBackgroundForTheme(uint32_t bg, uint32_t termBg) const;
  uint32_t ensureMinContrast(uint32_t fg, uint32_t bg, bool faint = false) const;
  void syncTitleFromBuffer(const char* data, size_t len, bool initial, bool finalFrag);
  void reflowScrollback(int newCols);
  bool isLineContinuation(int absLine) const;
  static int classifyCodePoint(uint32_t cp);

  static void cbOutput(const char* s, size_t len, void* user);
  static int cbDamage(VTermRect rect, void* user);
  static int cbMoveRect(VTermRect dest, VTermRect src, void* user);
  static int cbMoveCursor(VTermPos pos, VTermPos oldpos, int visible, void* user);
  static int cbSetTermProp(VTermProp prop, VTermValue* val, void* user);
  static int cbBell(void* user);
  static int cbResize(int rows, int cols, void* user);
  static int cbSbPushLine(int cols, const VTermScreenCell* cells, void* user);
  static int cbSbPushLine4(int cols, const VTermScreenCell* cells, bool continuation, void* user);
  static int cbSbPopLine(int cols, VTermScreenCell* cells, void* user);
  static int cbSbPopLine4(int cols, VTermScreenCell* cells, bool* continuation, void* user);
  static int cbSbClear(void* user);
  static int cbSelectionSet(VTermSelectionMask mask, VTermStringFragment frag, void* user);
  static int cbOscFallback(int command, VTermStringFragment frag, void* user);

  void emitNotification(TermNotificationKind kind, const std::string& title, const std::string& body);
  void handleOscNotification(int command, const std::string& payload);
  void handleOsc99Notification(const std::string& payload);
  void handleOsc7771Suggestion(const std::string& payload);
  void handleOsc8Hyperlink(const std::string& payload);
  void scanWin32InputMode(const uint8_t* data, size_t len);
  static bool isAllowedUrlScheme(const std::string& url);

  VTerm* vt_ = nullptr;
  VTermState* state_ = nullptr;
  VTermScreen* screen_ = nullptr;
  VTermScreenCallbacks cbs_{};
  VTermStateFallbacks fbCbs_{};
  VTermSelectionCallbacks selCbs_{};
  static constexpr size_t kMaxOsc52Bytes = 1024 * 1024;
  static constexpr size_t kMaxOscNotifyBytes = 8192;
  static constexpr size_t kMaxOscLinks = 4096;
  static constexpr size_t kMaxOscLinkBytes = 2048;
  char selDecodeBuf_[4096]{};
  std::string selAccum_;
  bool selOverflow_ = false;
  int oscNotifyCmd_ = -1;
  std::string oscNotifyAccum_;
  bool oscNotifyOverflow_ = false;
  std::unordered_map<uint32_t, std::string> oscLinks_;
  std::unordered_map<std::string, uint32_t> oscLinkIds_;
  std::list<uint32_t> oscLinkLru_;
  std::unordered_map<uint32_t, std::list<uint32_t>::iterator> oscLinkLruPos_;
  uint32_t nextOscLinkId_ = 1;
  uint8_t win32ModeScanState_ = 0;
  std::string win32ModeScanBuf_;
  bool win32InputMode_ = false;
  bool bracketedPaste_ = false;
  struct PendingOsc99 {
    std::string id;
    std::string title;
    std::string body;
  };
  std::vector<PendingOsc99> osc99Pending_;
  bool notificationsSuppressed_ = false;
  bool suppressQueryReplies_ = true;
  bool inWriteBytes_ = false;
  std::string* pasteCapture_ = nullptr;
  bool healCursorAfterWrite_ = false;
  TermGhostSuggestion ghost_{};
  int ghostOptimisticCols_ = 0;

  int cols_ = 80;
  int rows_ = 24;
  int scrollOffset_ = 0;
  bool altScreen_ = false;
  bool framedMode_ = false;
  bool cursorVisible_ = true;
  int mouseMode_ = VTERM_PROP_MOUSE_NONE;
  VTermPos cursorPos_{0, 0};
  ColorScheme scheme_{};

  std::deque<SbRow> scrollback_;
  std::string titleAccum_;
  std::string lastTitle_;

  bool hasSelection_ = false;
  TermPos selAnchor_{};
  TermPos selActive_{};

  bool dirty_ = true;
  int contrastBoostMode_ = 1; // 0=off, 1=balanced (3.0), 2=high (4.5)
  struct ContrastCacheEntry {
    uint32_t fg = 0;
    uint32_t bg = 0;
    uint32_t out = 0;
    bool faint = false;
    bool valid = false;
  };
  static constexpr size_t kContrastCacheSize = 128;
  mutable ContrastCacheEntry contrastCache_[kContrastCacheSize]{};
  OutputFn onOutput_;
  TitleFn onTitle_;
  ClipboardFn onClipboard_;
  NotificationFn onNotification_;
};

} // namespace ldq::termui
