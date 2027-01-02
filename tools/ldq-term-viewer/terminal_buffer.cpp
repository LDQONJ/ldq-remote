#include "terminal_buffer.hpp"
#include "mini_json.hpp"

#include <algorithm>
#include <cmath>
#include <cstring>

namespace ldq::termui {

static inline VTermColor rgbToVterm(uint32_t rgb) {
  VTermColor c{};
  vterm_color_rgb(&c,
                  static_cast<uint8_t>((rgb >> 16) & 0xFFu),
                  static_cast<uint8_t>((rgb >> 8) & 0xFFu),
                  static_cast<uint8_t>(rgb & 0xFFu));
  return c;
}

TerminalBuffer::TerminalBuffer(int cols, int rows, const ColorScheme& scheme)
    : cols_(std::max(2, cols)), rows_(std::max(1, rows)), scheme_(scheme) {
  vt_ = vterm_new(rows_, cols_);
  vterm_set_utf8(vt_, 1);
  vterm_output_set_callback(vt_, &TerminalBuffer::cbOutput, this);

  state_ = vterm_obtain_state(vt_);
  screen_ = vterm_obtain_screen(vt_);

  cbs_.damage = &TerminalBuffer::cbDamage;
  cbs_.moverect = &TerminalBuffer::cbMoveRect;
  cbs_.movecursor = &TerminalBuffer::cbMoveCursor;
  cbs_.settermprop = &TerminalBuffer::cbSetTermProp;
  cbs_.bell = &TerminalBuffer::cbBell;
  cbs_.resize = &TerminalBuffer::cbResize;
  cbs_.sb_pushline = &TerminalBuffer::cbSbPushLine;
  cbs_.sb_pushline4 = &TerminalBuffer::cbSbPushLine4;
  // Windows ConPTY anchors viewport repaints at row 1 (CSI H) on grow rather than popping scrollback.
  // Leaving sb_popline unset keeps scrollback history intact and prevents duplicate/flashing lines.
  cbs_.sb_popline = nullptr;
  cbs_.sb_popline4 = nullptr;
  cbs_.sb_clear = &TerminalBuffer::cbSbClear;

  vterm_screen_set_callbacks(screen_, &cbs_, this);
  fbCbs_.osc = &TerminalBuffer::cbOscFallback;
  vterm_state_set_unrecognised_fallbacks(state_, &fbCbs_, this);
  selCbs_.set = &TerminalBuffer::cbSelectionSet;
  selCbs_.query = nullptr; // Write-only OSC 52 so remote programs cannot silently read host clipboard.
  vterm_state_set_selection_callbacks(state_, &selCbs_, this, selDecodeBuf_, sizeof(selDecodeBuf_));
  vterm_screen_enable_altscreen(screen_, 1);
  // Reflow primary screen on resize (matching Windows Terminal, OpenConsole ConPTY
  // passthrough, and Android Termux) so wrapped lines neither lose characters nor lose
  // their soft-wrap continuation flags; alt-screen reflow stays disabled in libvterm
  // and exiting alt-screen triggers needsPrimarySync from ldq-term-host.
  vterm_screen_enable_reflow(screen_, true);
  vterm_screen_set_damage_merge(screen_, VTERM_DAMAGE_SCROLL);
  vterm_screen_reset(screen_, 1);
  applyColorScheme(scheme);
}

TerminalBuffer::~TerminalBuffer() {
  if (vt_) {
    vterm_free(vt_);
    vt_ = nullptr;
  }
}

void TerminalBuffer::applyColorScheme(const ColorScheme& scheme) {
  scheme_ = scheme;
  if (!state_ || !screen_) return;
  for (int i = 0; i < 16; ++i) {
    VTermColor pc = rgbToVterm(scheme.ansi[static_cast<size_t>(i)]);
    vterm_state_set_palette_color(state_, i, &pc);
  }
  VTermColor fg = rgbToVterm(scheme.fg);
  VTermColor bg = rgbToVterm(scheme.bg);
  vterm_screen_set_default_colors(screen_, &fg, &bg);
  dirty_ = true;
}

void TerminalBuffer::writeBytes(const void* data, size_t len) {
  if (!vt_ || !data || len == 0) return;
  struct WriteGuard {
    bool& flag;
    bool prev;
    explicit WriteGuard(bool& f) : flag(f), prev(f) { flag = true; }
    ~WriteGuard() { flag = prev; }
  } guard(inWriteBytes_);
  vterm_input_write(vt_, static_cast<const char*>(data), len);
  scanWin32InputMode(static_cast<const uint8_t*>(data), len);
  if (healCursorAfterWrite_) {
    healCursorAfterWrite_ = false;
    if (!altScreen_ && !cursorVisible_) {
      static constexpr char kShowCursor[] = "\x1b[?25h";
      vterm_input_write(vt_, kShowCursor, sizeof(kShowCursor) - 1);
    }
  }
  vterm_screen_flush_damage(screen_);
  dirty_ = true;
}

void TerminalBuffer::appendLocalText(const char* utf8) {
  if (!utf8 || !*utf8) return;
  bool prevSuppressed = notificationsSuppressed_;
  notificationsSuppressed_ = true;
  writeBytes(utf8, std::strlen(utf8));
  notificationsSuppressed_ = prevSuppressed;
}

void TerminalBuffer::resize(int cols, int rows) {
  int nc = std::clamp(cols, 2, 500);
  int nr = std::clamp(rows, 1, 200);
  if (nc == cols_ && nr == rows_) return;
  int oldCols = cols_;
  cols_ = nc;
  rows_ = nr;
  // Clear stale selection coordinates on grid resize so highlights never detach from reflowed text.
  hasSelection_ = false;
  ghost_ = {};
  ghostOptimisticCols_ = 0;
  vterm_set_size(vt_, rows_, cols_);
  if (nc != oldCols && !scrollback_.empty()) {
    reflowScrollback(nc);
  }
  vterm_screen_flush_damage(screen_);
  vterm_state_get_cursorpos(state_, &cursorPos_);
  scrollOffset_ = std::clamp(scrollOffset_, 0, scrollbackSize());
  dirty_ = true;
}

void TerminalBuffer::reflowScrollback(int newCols) {
  if (newCols < 2 || scrollback_.empty()) return;

  auto isCellBlank = [](const VTermScreenCell& c) -> bool {
    if (c.chars[0] == 0) return true;
    if (c.chars[0] == ' ' && c.chars[1] == 0 &&
        VTERM_COLOR_IS_DEFAULT_BG(&c.bg) && !c.attrs.reverse) {
      return true;
    }
    return false;
  };
  auto isWideHeadAt = [](const std::vector<VTermScreenCell>& cells, size_t idx, size_t end) -> bool {
    if (idx + 1 >= end) return false;
    return cells[idx + 1].chars[0] == kWideTailSentinel;
  };
  auto rowPopcount = [&](const std::vector<VTermScreenCell>& cells) -> size_t {
    size_t n = cells.size();
    while (n > 0) {
      if (cells[n - 1].chars[0] == kWideTailSentinel) {
        if (n >= 2 && isCellBlank(cells[n - 2])) {
          n -= 2;
          continue;
        }
        break;
      }
      if (isCellBlank(cells[n - 1])) {
        --n;
        continue;
      }
      break;
    }
    return n;
  };
  auto rowWrittenEnd = [](const std::vector<VTermScreenCell>& cells) -> size_t {
    size_t n = cells.size();
    while (n > 0 && cells[n - 1].chars[0] == 0) {
      --n;
    }
    return n;
  };
  auto makeBlankCell = []() -> VTermScreenCell {
    VTermScreenCell c{};
    c.width = 1;
    c.fg.type = VTERM_COLOR_DEFAULT_FG;
    c.bg.type = VTERM_COLOR_DEFAULT_BG;
    return c;
  };

  bool continuesIntoScreen = false;
  if (!altScreen_ && rows_ > 0 && state_) {
    const VTermLineInfo* li = vterm_state_get_lineinfo(state_, 0);
    continuesIntoScreen = (li && li->continuation != 0);
  }

  std::deque<SbRow> out;
  const size_t total = scrollback_.size();
  size_t i = 0;
  while (i < total) {
    size_t j = i;
    while (j + 1 < total && scrollback_[j + 1].continuation) {
      ++j;
    }
    const bool groupContinuesToScreen = (j + 1 == total) && continuesIntoScreen;

    // Fast path: single non-wrapped row that already fits within newCols (zero copy / zero alloc).
    if (i == j && !groupContinuesToScreen) {
      size_t used = rowPopcount(scrollback_[i].cells);
      if (used <= static_cast<size_t>(newCols)) {
        out.push_back(std::move(scrollback_[i]));
        i = j + 1;
        continue;
      }
    }

    bool firstRowCont = scrollback_[i].continuation;
    SbRow cur;
    cur.continuation = firstRowCont;
    cur.cells.reserve(static_cast<size_t>(newCols));

    auto flushRow = [&]() {
      if (static_cast<int>(cur.cells.size()) < newCols) {
        cur.cells.resize(static_cast<size_t>(newCols), makeBlankCell());
      }
      out.push_back(std::move(cur));
      cur = SbRow{};
      cur.continuation = true;
      cur.cells.reserve(static_cast<size_t>(newCols));
    };

    for (size_t r = i; r <= j; ++r) {
      const auto& cells = scrollback_[r].cells;
      const bool isLastRowOfLogical = (r == j) && !groupContinuesToScreen;
      size_t rEnd = isLastRowOfLogical ? rowPopcount(cells) : rowWrittenEnd(cells);
      for (size_t c = 0; c < rEnd; ) {
        int cw = isWideHeadAt(cells, c, rEnd) ? 2 : 1;
        if (cw > newCols) cw = 1;
        if (!cur.cells.empty() && static_cast<int>(cur.cells.size()) + cw > newCols) {
          flushRow();
        }
        VTermScreenCell head = cells[c];
        head.width = static_cast<char>(cw);
        cur.cells.push_back(head);
        if (cw == 2) {
          VTermScreenCell tail = cells[c + 1];
          tail.chars[0] = kWideTailSentinel;
          tail.width = 1;
          cur.cells.push_back(tail);
        }
        c += static_cast<size_t>(cw);
      }
    }
    if (static_cast<int>(cur.cells.size()) < newCols) {
      cur.cells.resize(static_cast<size_t>(newCols), makeBlankCell());
    }
    out.push_back(std::move(cur));

    i = j + 1;
  }

  bool trimmed = false;
  while (out.size() > kMaxScrollback) {
    out.pop_front();
    trimmed = true;
  }
  if (trimmed && !out.empty()) {
    out.front().continuation = false;
  }
  scrollback_ = std::move(out);
}

void TerminalBuffer::sendUnichar(uint32_t cp, int vtermMod) {
  if (!vt_) return;
  if (win32InputMode_) {
    int cs = 0;
    if (vtermMod & VTERM_MOD_ALT) cs |= 0x0002;
    if (vtermMod & VTERM_MOD_CTRL) cs |= 0x0008;
    if (vtermMod & VTERM_MOD_SHIFT) cs |= 0x0010;
    if (cp == ' ' && (vtermMod & VTERM_MOD_SHIFT)) {
      // ConPTY drops CSI u Shift+Space / Ctrl+Shift+Space; encode via win32-input-mode.
      int uc = (vtermMod & VTERM_MOD_CTRL) ? 0 : 32;
      char seq[64];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[32;57;%d;1;%d;1_\x1b[32;57;%d;0;%d;1_", uc, cs, uc, cs);
      if (n > 0 && onOutput_) onOutput_(seq, static_cast<size_t>(n));
      return;
    }
    if ((vtermMod & VTERM_MOD_CTRL) && (vtermMod & VTERM_MOD_SHIFT) &&
        ((cp >= 'a' && cp <= 'z') || (cp >= 'A' && cp <= 'Z'))) {
      int vk = (cp >= 'a' && cp <= 'z') ? static_cast<int>(cp - 'a' + 'A') : static_cast<int>(cp);
      int uc = vk - 'A' + 1;
      char seq[64];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[%d;0;%d;1;%d;1_\x1b[%d;0;%d;0;%d;1_", vk, uc, cs, vk, uc, cs);
      if (n > 0 && onOutput_) onOutput_(seq, static_cast<size_t>(n));
      return;
    }
    if ((vtermMod & VTERM_MOD_ALT) && !(vtermMod & VTERM_MOD_CTRL)) {
      // Once ConPTY has seen any win32-input-mode sequence, its InputStateMachineEngine
      // disables the 2-byte ESC+<char> flush heuristic. Raw ESC followed by a VT sequence
      // introducer (CSI '[', OSC ']', SS3 'O', DCS 'P', SOS 'X', PM '^', APC '_') would
      // leave ConPTY's parser stuck outside Ground, stalling or swallowing subsequent keys.
      int vk = 0;
      int sc = 0;
      switch (cp) {
        case '[': vk = 0xDB; sc = 26; break; // VK_OEM_4
        case ']': vk = 0xDD; sc = 27; break; // VK_OEM_6
        case 'O': vk = 'O';  sc = 24; break;
        case 'P': vk = 'P';  sc = 25; break;
        case 'X': vk = 'X';  sc = 45; break;
        case '^': vk = '6';  sc = 7;  break;
        case '_': vk = 0xBD; sc = 12; break; // VK_OEM_MINUS
        default: break;
      }
      if (vk != 0) {
        char seq[64];
        int n = std::snprintf(seq, sizeof(seq), "\x1b[%d;%d;%u;1;%d;1_\x1b[%d;%d;%u;0;%d;1_",
                              vk, sc, static_cast<unsigned>(cp), cs,
                              vk, sc, static_cast<unsigned>(cp), cs);
        if (n > 0 && onOutput_) onOutput_(seq, static_cast<size_t>(n));
        return;
      }
    }
  }
  vterm_keyboard_unichar(vt_, cp, static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::sendKey(int vtermKey, int vtermMod) {
  if (!vt_) return;
  if (win32InputMode_) {
    int cs = 0;
    if (vtermMod & VTERM_MOD_ALT) cs |= 0x0002;   // LEFT_ALT_PRESSED
    if (vtermMod & VTERM_MOD_CTRL) cs |= 0x0008;  // LEFT_CTRL_PRESSED
    if (vtermMod & VTERM_MOD_SHIFT) cs |= 0x0010; // SHIFT_PRESSED
    if (vtermKey == VTERM_KEY_ENTER && cs != 0) {
      // Match Windows Terminal win32-input-mode (DECSET ?9001) for modified Enter so Windows ConPTY
      // preserves Shift+Enter (uc=13, cs=16) and Ctrl+Enter (uc=10, cs=8) instead of dropping CSI u.
      int uc = (vtermMod & VTERM_MOD_CTRL) ? 10 : 13;
      char seq[48];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[13;28;%d;1;%d;1_", uc, cs);
      if (n > 0 && onOutput_) {
        onOutput_(seq, static_cast<size_t>(n));
      }
      return;
    }
    if (vtermKey == VTERM_KEY_ESCAPE) {
      // Emit self-contained keydown+keyup win32-input-mode records for Escape so ConPTY delivers
      // VK_ESCAPE immediately (1-2ms) without ambiguity: bare 0x1B waits ~20ms and merges rapid
      // double-Esc or following bytes into Alt+<key> chords.
      char seq[64];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[27;1;27;1;%d;1_\x1b[27;1;27;0;%d;1_", cs, cs);
      if (n > 0 && onOutput_) {
        onOutput_(seq, static_cast<size_t>(n));
      }
      return;
    }
    if (vtermKey == VTERM_KEY_BACKSPACE && (vtermMod & (VTERM_MOD_SHIFT | VTERM_MOD_ALT))) {
      // Once ConPTY has seen any win32-input-mode sequence, raw ESC+DEL (\x1b\x7f) for
      // Alt+Backspace hits StateMachine::_EventEscape(DEL)->_ActionIgnore() without returning
      // to Ground and stays cached until the next keystroke. Encode via win32-input-mode.
      int uc = (vtermMod & VTERM_MOD_CTRL) ? 127 : 8;
      char seq[64];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[8;14;%d;1;%d;1_\x1b[8;14;%d;0;%d;1_", uc, cs, uc, cs);
      if (n > 0 && onOutput_) {
        onOutput_(seq, static_cast<size_t>(n));
      }
      return;
    }
    if (vtermKey == VTERM_KEY_TAB && (vtermMod & VTERM_MOD_CTRL)) {
      char seq[64];
      int n = std::snprintf(seq, sizeof(seq), "\x1b[9;15;9;1;%d;1_\x1b[9;15;9;0;%d;1_", cs, cs);
      if (n > 0 && onOutput_) {
        onOutput_(seq, static_cast<size_t>(n));
      }
      return;
    }
  }
  vterm_keyboard_key(vt_, static_cast<VTermKey>(vtermKey), static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::sendPaste(const std::string& utf8) {
  if (!vt_ || utf8.empty()) return;
  // Sanitize pasted text (matching Android TerminalEmulator.paste & Windows Terminal):
  // strip ESC (0x1B) and UTF-8 C1 controls (U+0080..U+009F) to prevent bracketed-paste
  // escape injection (\x1b[201~), and normalize CRLF / LF to CR.
  std::string clean;
  clean.reserve(utf8.size());
  for (size_t i = 0; i < utf8.size(); ++i) {
    unsigned char b = static_cast<unsigned char>(utf8[i]);
    if (b == 0x1Bu) continue;
    if (b == 0xC2u && i + 1 < utf8.size()) {
      unsigned char b2 = static_cast<unsigned char>(utf8[i + 1]);
      if (b2 >= 0x80u && b2 <= 0x9Fu) {
        ++i;
        continue;
      }
    }
    if (b == '\r') {
      clean.push_back('\r');
      if (i + 1 < utf8.size() && utf8[i + 1] == '\n') ++i;
      continue;
    }
    if (b == '\n') {
      clean.push_back('\r');
      continue;
    }
    clean.push_back(static_cast<char>(b));
  }
  if (clean.empty()) return;
  // Emit bracketed-paste framing and body as ONE atomic buffer (matching Windows Terminal)
  // so remote TUIs over high-RTT links receive \x1b[200~<text>\x1b[201~ in a single PTY read.
  std::string packet;
  packet.reserve(clean.size() + 16);
  pasteCapture_ = &packet;
  vterm_keyboard_start_paste(vt_);
  packet.append(clean);
  vterm_keyboard_end_paste(vt_);
  pasteCapture_ = nullptr;
  if (onOutput_ && !packet.empty()) {
    onOutput_(packet.data(), packet.size());
  }
}

void TerminalBuffer::sendMouseMove(int row, int col, int vtermMod) {
  if (!vt_) return;
  vterm_mouse_move(vt_, row, col, static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::sendMouseButton(int button, bool pressed, int vtermMod) {
  if (!vt_) return;
  vterm_mouse_button(vt_, button, pressed, static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::setFocus(bool focused) {
  if (!state_) return;
  if (focused) vterm_state_focus_in(state_);
  else vterm_state_focus_out(state_);
}

void TerminalBuffer::scrollBy(int deltaLines) {
  if (altScreen_) {
    scrollOffset_ = 0;
    return;
  }
  scrollToOffset(scrollOffset_ + deltaLines);
}

void TerminalBuffer::scrollToOffset(int offset) {
  if (altScreen_) {
    scrollOffset_ = 0;
    return;
  }
  int next = std::clamp(offset, 0, scrollbackSize());
  if (next != scrollOffset_) {
    scrollOffset_ = next;
    dirty_ = true;
  }
}

int TerminalBuffer::viewportRowToAbsLine(int viewRow) const {
  if (altScreen_) return viewRow;
  int sb = scrollbackSize();
  return std::clamp(sb - scrollOffset_ + viewRow, 0, sb + rows_ - 1);
}

TermPos TerminalBuffer::viewportToAbs(int viewRow, int col) const {
  int r = std::clamp(viewRow, 0, rows_ - 1);
  int c = std::clamp(col, 0, cols_ - 1);
  return {viewportRowToAbsLine(r), c};
}

int TerminalBuffer::snapSelectionBoundary(int absLine, float fracCol) const {
  if (fracCol <= 0.0f) return 0;
  if (fracCol >= static_cast<float>(cols_)) return cols_;
  int cellCol = std::clamp(static_cast<int>(std::floor(fracCol)), 0, cols_ - 1);
  VTermScreenCell c{};
  getRawCell(absLine, cellCol, c);
  // Wide glyphs occupy [leadCol, leadCol + 2): snap left half -> leadCol, right half -> leadCol + 2.
  if (isWideTail(c) && cellCol > 0) {
    return std::min(cols_, cellCol + 1);
  }
  if (c.width == 2 && cellCol + 1 < cols_) {
    return cellCol;
  }
  return std::clamp(static_cast<int>(std::lround(fracCol)), 0, cols_);
}

void TerminalBuffer::startSelection(TermPos anchor) {
  anchor.col = std::clamp(anchor.col, 0, cols_);
  if (anchor.col > 0 && anchor.col < cols_) {
    VTermScreenCell c{};
    getRawCell(anchor.line, anchor.col, c);
    if (isWideTail(c)) anchor.col--;
  }
  selAnchor_ = anchor;
  selActive_ = anchor;
  hasSelection_ = false;
  dirty_ = true;
}

void TerminalBuffer::updateSelection(TermPos active) {
  active.col = std::clamp(active.col, 0, cols_);
  selActive_ = active;
  hasSelection_ = (selAnchor_ != selActive_);
  dirty_ = true;
}

void TerminalBuffer::setSelectionRange(TermPos anchor, TermPos active) {
  anchor.col = std::clamp(anchor.col, 0, cols_);
  active.col = std::clamp(active.col, 0, cols_);
  selAnchor_ = anchor;
  selActive_ = active;
  hasSelection_ = (selAnchor_ != selActive_);
  dirty_ = true;
}

bool TerminalBuffer::isLineContinuation(int absLine) const {
  if (!state_ || absLine <= 0) return false;
  int sb = altScreen_ ? 0 : scrollbackSize();
  if (!altScreen_ && absLine < sb) {
    return scrollback_[static_cast<size_t>(absLine)].continuation;
  }
  int screenRow = altScreen_ ? absLine : (absLine - sb);
  // Note: when primary scrollback is non-empty, screenRow == 0 can be the soft-wrapped
  // continuation of scrollback_.back(); libvterm keeps that bit on state->lineinfo[0].
  if ((!altScreen_ ? screenRow >= 0 : screenRow > 0) && screenRow < rows_) {
    const VTermLineInfo* info = vterm_state_get_lineinfo(state_, screenRow);
    return info && info->continuation != 0;
  }
  return false;
}

// Mirrors Android TextSelectionCursorController (Windows Terminal 3-class delimiter model):
// 0 = whitespace/control, 1 = delimiter/box-drawing/CJK punctuation, 2 = regular word character.
int TerminalBuffer::classifyCodePoint(uint32_t cp) {
  if (cp <= 0x20u || cp == 0x00A0u || cp == 0x3000u || cp == 0x1680u ||
      (cp >= 0x2000u && cp <= 0x200Au) || cp == 0x2028u || cp == 0x2029u || cp == 0x205Fu) {
    return 0;
  }
  if (cp >= 0x2500u && cp <= 0x259Fu) {
    return 1;
  }
  switch (cp) {
    // ASCII Windows Terminal delimiters: " /\()\"'-.,:;<>~!@#$%^&*|+=[]{}?"
    case ' ': case '/': case '\\': case '(': case ')': case '"': case '\'':
    case '-': case '.': case ',': case ':': case ';': case '<': case '>':
    case '~': case '!': case '@': case '#': case '$': case '%': case '^':
    case '&': case '*': case '|': case '+': case '=': case '[': case ']':
    case '{': case '}': case '?':
    // CJK punctuation separators matching Android TextSelectionCursorController
    case 0xFF0Cu: // ，
    case 0x3002u: // 。
    case 0x3001u: // 、
    case 0xFF1Bu: // ；
    case 0xFF1Au: // ：
    case 0x201Cu: // “
    case 0x201Du: // ”
    case 0x2018u: // ‘
    case 0x2019u: // ’
    case 0xFF08u: // （
    case 0xFF09u: // ）
    case 0x3010u: // 【
    case 0x3011u: // 】
    case 0x300Au: // 《
    case 0x300Bu: // 》
    case 0xFF01u: // ！
    case 0xFF1Fu: // ？
    case 0x2014u: // —
    case 0x2026u: // …
      return 1;
    default:
      return 2;
  }
}

bool TerminalBuffer::getWordRangeAt(TermPos pos, TermPos& outStart, TermPos& outEnd) const {
  int maxLines = altScreen_ ? rows_ : totalLines();
  if (pos.line < 0 || pos.line >= maxLines) return false;
  pos.col = std::clamp(pos.col, 0, cols_ - 1);
  VTermScreenCell c{};
  getRawCell(pos.line, pos.col, c);
  if (isWideTail(c) && pos.col > 0) {
    pos.col--;
    getRawCell(pos.line, pos.col, c);
  }
  uint32_t cp = (c.chars[0] == kWideTailSentinel) ? 0 : c.chars[0];
  int targetClass = classifyCodePoint(cp);
  int initSpan = (c.width == 2 && pos.col + 1 < cols_) ? 2 : 1;

  TermPos start{pos.line, pos.col};
  TermPos end{pos.line, std::min(cols_, pos.col + initSpan)};

  // Scan backward across cells and soft wraps
  while (true) {
    int prevLine = start.line;
    int prevCol = start.col - 1;
    if (prevCol < 0) {
      if (start.line > 0 && isLineContinuation(start.line)) {
        prevLine = start.line - 1;
        prevCol = cols_ - 1;
      } else {
        break;
      }
    }
    VTermScreenCell prev{};
    getRawCell(prevLine, prevCol, prev);
    if (isWideTail(prev) && prevCol > 0) {
      prevCol--;
      getRawCell(prevLine, prevCol, prev);
    }
    uint32_t pcp = (prev.chars[0] == kWideTailSentinel) ? 0 : prev.chars[0];
    if (classifyCodePoint(pcp) != targetClass) break;
    start = {prevLine, prevCol};
  }

  // Scan forward across cells and soft wraps (half-open end)
  while (true) {
    int nextLine = end.line;
    int nextCol = end.col;
    if (nextCol >= cols_) {
      if (end.line + 1 < maxLines && isLineContinuation(end.line + 1)) {
        nextLine = end.line + 1;
        nextCol = 0;
      } else {
        break;
      }
    }
    VTermScreenCell next{};
    getRawCell(nextLine, nextCol, next);
    if (isWideTail(next)) {
      if (nextCol + 1 < cols_) {
        nextCol++;
        getRawCell(nextLine, nextCol, next);
      } else {
        break;
      }
    }
    uint32_t ncp = (next.chars[0] == kWideTailSentinel) ? 0 : next.chars[0];
    if (classifyCodePoint(ncp) != targetClass) break;
    int step = (next.width == 2 && nextCol + 1 < cols_) ? 2 : 1;
    end = {nextLine, std::min(cols_, nextCol + step)};
  }

  outStart = start;
  outEnd = end;
  return start < end;
}

bool TerminalBuffer::getLogicalLineRangeAt(int absLine, TermPos& outStart, TermPos& outEnd) const {
  int maxLines = altScreen_ ? rows_ : totalLines();
  if (absLine < 0 || absLine >= maxLines) return false;
  int sLine = absLine;
  int eLine = absLine;
  while (sLine > 0 && isLineContinuation(sLine)) sLine--;
  while (eLine + 1 < maxLines && isLineContinuation(eLine + 1)) eLine++;
  outStart = {sLine, 0};
  outEnd = {eLine, cols_};
  return true;
}

void TerminalBuffer::selectWordAt(TermPos pos) {
  TermPos s{}, e{};
  if (!getWordRangeAt(pos, s, e)) return;
  setSelectionRange(s, e);
}

void TerminalBuffer::selectLineAt(int absLine) {
  TermPos s{}, e{};
  if (!getLogicalLineRangeAt(absLine, s, e)) return;
  setSelectionRange(s, e);
}

void TerminalBuffer::selectAll() {
  int maxLines = altScreen_ ? rows_ : totalLines();
  if (maxLines <= 0) return;
  selAnchor_ = {0, 0};
  selActive_ = {maxLines - 1, cols_};
  hasSelection_ = true;
  dirty_ = true;
}

bool TerminalBuffer::getSelectedRangeOnLine(int absLine, int& outStart, int& outEnd) const {
  if (!hasSelection_) return false;
  TermPos a = selAnchor_;
  TermPos b = selActive_;
  if (b < a) std::swap(a, b);
  if (absLine < a.line || absLine > b.line) return false;
  int s = (absLine == a.line) ? std::clamp(a.col, 0, cols_) : 0;
  int e = (absLine == b.line) ? std::clamp(b.col, 0, cols_) : cols_;
  if (s >= e) return false;
  if (s > 0 && s < cols_) {
    VTermScreenCell cs{};
    getRawCell(absLine, s, cs);
    if (isWideTail(cs)) s--;
  }
  if (e > 0 && e < cols_) {
    VTermScreenCell ce{};
    getRawCell(absLine, e, ce);
    if (isWideTail(ce)) e++;
  }
  if (s >= e) return false;
  outStart = s;
  outEnd = e;
  return true;
}

bool TerminalBuffer::isCellSelected(int absLine, int col) const {
  int s = 0, e = 0;
  return getSelectedRangeOnLine(absLine, s, e) && col >= s && col < e;
}

bool TerminalBuffer::isAllowedUrlScheme(const std::string& url) {
  auto startsCI = [&](const char* prefix) {
    size_t plen = std::strlen(prefix);
    if (url.size() < plen) return false;
    for (size_t i = 0; i < plen; ++i) {
      unsigned char a = static_cast<unsigned char>(url[i]);
      unsigned char b = static_cast<unsigned char>(prefix[i]);
      if (a >= 'A' && a <= 'Z') a = static_cast<unsigned char>(a - 'A' + 'a');
      if (b >= 'A' && b <= 'Z') b = static_cast<unsigned char>(b - 'A' + 'a');
      if (a != b) return false;
    }
    return true;
  };
  return startsCI("https://") || startsCI("http://") || startsCI("file://");
}

void TerminalBuffer::scanWin32InputMode(const uint8_t* data, size_t len) {
  if (!data || len == 0) return;
  for (size_t i = 0; i < len; ++i) {
    uint8_t b = data[i];
    switch (win32ModeScanState_) {
      case 0: // ground
        if (b == 0x1Bu) win32ModeScanState_ = 1;
        break;
      case 1: // ESC
        if (b == '[') {
          win32ModeScanState_ = 2;
          win32ModeScanBuf_.clear();
        } else if (b == 'c') {
          win32InputMode_ = false;
          bracketedPaste_ = false;
          if (screen_) vterm_screen_set_active_link(screen_, 0);
          win32ModeScanState_ = 0;
        } else if (b == 0x1Bu) {
          win32ModeScanState_ = 1;
        } else {
          win32ModeScanState_ = 0;
        }
        break;
      case 2: // CSI
        if (b == '?') {
          win32ModeScanState_ = 3;
          win32ModeScanBuf_.clear();
        } else if (b == 0x1Bu) {
          win32ModeScanState_ = 1;
        } else if (b >= 0x40u && b <= 0x7Eu) {
          win32ModeScanState_ = 0;
        } else if (b < 0x20u || b > 0x3Fu) {
          win32ModeScanState_ = 0;
        }
        break;
      case 3: // CSI ?
        if ((b >= '0' && b <= '9') || b == ';') {
          if (win32ModeScanBuf_.size() < 64) {
            win32ModeScanBuf_.push_back(static_cast<char>(b));
          } else {
            win32ModeScanBuf_.clear();
            win32ModeScanState_ = 0;
          }
        } else if (b == 'h' || b == 'l') {
          bool enable = (b == 'h');
          int val = 0;
          bool hasDigit = false;
          auto flush = [&]() {
            if (hasDigit && val == 9001) {
              win32InputMode_ = enable;
            } else if (hasDigit && val == 2004) {
              bracketedPaste_ = enable;
            }
            val = 0;
            hasDigit = false;
          };
          for (char ch : win32ModeScanBuf_) {
            if (ch == ';') {
              flush();
            } else if (ch >= '0' && ch <= '9') {
              val = val * 10 + (ch - '0');
              hasDigit = true;
            }
          }
          flush();
          win32ModeScanBuf_.clear();
          win32ModeScanState_ = 0;
        } else if (b == 0x1Bu) {
          win32ModeScanBuf_.clear();
          win32ModeScanState_ = 1;
        } else {
          win32ModeScanBuf_.clear();
          win32ModeScanState_ = 0;
        }
        break;
    }
  }
}

void TerminalBuffer::handleOsc8Hyperlink(const std::string& payload) {
  if (!screen_) return;
  size_t semi = payload.find(';');
  if (semi == std::string::npos) {
    vterm_screen_set_active_link(screen_, 0);
    return;
  }
  std::string uri = payload.substr(semi + 1);
  // Trim leading/trailing ASCII whitespace and reject control characters.
  while (!uri.empty() && static_cast<unsigned char>(uri.front()) <= 0x20u) uri.erase(uri.begin());
  while (!uri.empty() && static_cast<unsigned char>(uri.back()) <= 0x20u) uri.pop_back();
  if (uri.empty() || !isAllowedUrlScheme(uri)) {
    vterm_screen_set_active_link(screen_, 0);
    return;
  }
  for (unsigned char ch : uri) {
    if (ch < 0x20u || ch == 0x7Fu) {
      vterm_screen_set_active_link(screen_, 0);
      return;
    }
  }
  auto it = oscLinkIds_.find(uri);
  if (it != oscLinkIds_.end()) {
    uint32_t existingId = it->second;
    auto posIt = oscLinkLruPos_.find(existingId);
    if (posIt != oscLinkLruPos_.end()) {
      oscLinkLru_.splice(oscLinkLru_.end(), oscLinkLru_, posIt->second);
    }
    vterm_screen_set_active_link(screen_, existingId);
    return;
  }
  while (oscLinks_.size() >= kMaxOscLinks && !oscLinkLru_.empty()) {
    uint32_t evictId = oscLinkLru_.front();
    oscLinkLru_.pop_front();
    oscLinkLruPos_.erase(evictId);
    auto linkIt = oscLinks_.find(evictId);
    if (linkIt != oscLinks_.end()) {
      oscLinkIds_.erase(linkIt->second);
      oscLinks_.erase(linkIt);
    }
  }
  uint32_t id = nextOscLinkId_++;
  if (id == 0) id = nextOscLinkId_++;
  while (oscLinks_.find(id) != oscLinks_.end()) {
    id = nextOscLinkId_++;
    if (id == 0) id = nextOscLinkId_++;
  }
  oscLinkLru_.push_back(id);
  oscLinkLruPos_[id] = std::prev(oscLinkLru_.end());
  oscLinkIds_.emplace(uri, id);
  oscLinks_.emplace(id, std::move(uri));
  vterm_screen_set_active_link(screen_, id);
}

std::string TerminalBuffer::urlAtViewportCell(int viewRow, int col) const {
  std::string url;
  int sc = 0, ec = 0;
  if (urlSpanAtViewportCell(viewRow, col, url, sc, ec)) {
    return url;
  }
  return {};
}

bool TerminalBuffer::urlSpanAtViewportCell(int viewRow, int col, std::string& outUrl, int& outStartCol, int& outEndCol) const {
  outUrl.clear();
  outStartCol = 0;
  outEndCol = 0;
  if (viewRow < 0 || viewRow >= rows_ || col < 0 || col >= cols_) return false;
  int absLine = viewportRowToAbsLine(viewRow);

  // 1. Prefer authoritative OSC 8 hyperlink attached to the hovered cell.
  VTermScreenCell target{};
  getRawCell(absLine, col, target);
  if (target.link_id != 0) {
    auto it = oscLinks_.find(target.link_id);
    if (it != oscLinks_.end()) {
      int startCol = col;
      while (startCol > 0) {
        VTermScreenCell prev{};
        getRawCell(absLine, startCol - 1, prev);
        if (prev.link_id != target.link_id) break;
        startCol--;
      }
      int endCol = col + 1;
      while (endCol < cols_) {
        VTermScreenCell next{};
        getRawCell(absLine, endCol, next);
        if (next.link_id != target.link_id) break;
        endCol++;
      }
      outUrl = it->second;
      outStartCol = startCol;
      outEndCol = endCol;
      return true;
    }
  }

  // 2. Fallback: scan plaintext line for http://, https://, and file:// URLs.
  std::string line;
  std::vector<int> colToByte;
  colToByte.reserve(static_cast<size_t>(cols_) + 1);
  for (int c = 0; c < cols_; ++c) {
    colToByte.push_back(static_cast<int>(line.size()));
    VTermScreenCell cell{};
    getRawCell(absLine, c, cell);
    if (isWideTail(cell)) continue;
    if (cell.chars[0] == 0) {
      line.push_back(' ');
    } else {
      for (int i = 0; i < VTERM_MAX_CHARS_PER_CELL && cell.chars[i] != 0; ++i) {
        ldq::json::appendUtf8(line, cell.chars[i]);
      }
    }
  }
  colToByte.push_back(static_cast<int>(line.size()));
  int bytePos = colToByte[static_cast<size_t>(std::clamp(col, 0, cols_ - 1))];
  auto isUrlChar = [](unsigned char ch) {
    if (ch >= 0x80u) return true; // allow UTF-8 characters in file:// and IRI paths
    return ch > 0x20u && ch < 0x7Fu && ch != '"' && ch != '\'' && ch != '<' && ch != '>' &&
           ch != '`' && ch != '(' && ch != ')' && ch != '[' && ch != ']' && ch != '{' && ch != '}';
  };
  for (const char* scheme : {"https://", "http://", "file://"}) {
    size_t slen = std::strlen(scheme);
    size_t search = 0;
    while ((search = line.find(scheme, search)) != std::string::npos) {
      size_t end = search + slen;
      while (end < line.size() && isUrlChar(static_cast<unsigned char>(line[end]))) end++;
      while (end > search + slen && (line[end - 1] == '.' || line[end - 1] == ',' || line[end - 1] == ';' || line[end - 1] == ':')) {
        end--;
      }
      if (static_cast<size_t>(bytePos) >= search && static_cast<size_t>(bytePos) < end && end > search + slen + 2) {
        int sc = 0;
        while (sc < cols_ && colToByte[static_cast<size_t>(sc + 1)] <= static_cast<int>(search)) sc++;
        int ec = sc + 1;
        while (ec < cols_ && colToByte[static_cast<size_t>(ec)] < static_cast<int>(end)) ec++;
        outUrl = line.substr(search, end - search);
        outStartCol = sc;
        outEndCol = ec;
        return true;
      }
      search = end;
    }
  }
  return false;
}

void TerminalBuffer::getRawCell(int absLine, int col, VTermScreenCell& out) const {
  std::memset(&out, 0, sizeof(out));
  out.width = 1;
  out.fg = rgbToVterm(scheme_.fg);
  out.bg = rgbToVterm(scheme_.bg);
  out.fg.type = VTERM_COLOR_DEFAULT_FG;
  out.bg.type = VTERM_COLOR_DEFAULT_BG;

  if (col < 0 || col >= cols_) return;
  int sb = scrollbackSize();
  if (!altScreen_ && absLine >= 0 && absLine < sb) {
    const auto& row = scrollback_[static_cast<size_t>(absLine)];
    if (col < static_cast<int>(row.cells.size())) {
      out = row.cells[static_cast<size_t>(col)];
    }
    return;
  }
  int screenRow = altScreen_ ? absLine : (absLine - sb);
  if (screenRow >= 0 && screenRow < rows_ && screen_) {
    VTermPos p{screenRow, col};
    vterm_screen_get_cell(screen_, p, &out);
  }
}

uint32_t TerminalBuffer::resolveColor(const VTermColor& c, bool isFg) const {
  if (VTERM_COLOR_IS_DEFAULT_FG(&c)) return scheme_.fg;
  if (VTERM_COLOR_IS_DEFAULT_BG(&c)) return scheme_.bg;
  if (VTERM_COLOR_IS_RGB(&c)) {
    return (static_cast<uint32_t>(c.rgb.red) << 16) |
           (static_cast<uint32_t>(c.rgb.green) << 8) |
           static_cast<uint32_t>(c.rgb.blue);
  }
  if (VTERM_COLOR_IS_INDEXED(&c)) {
    if (c.indexed.idx < 16) {
      return scheme_.ansi[c.indexed.idx];
    }
    VTermColor copy = c;
    vterm_screen_convert_color_to_rgb(screen_, &copy);
    return (static_cast<uint32_t>(copy.rgb.red) << 16) |
           (static_cast<uint32_t>(copy.rgb.green) << 8) |
           static_cast<uint32_t>(copy.rgb.blue);
  }
  return isFg ? scheme_.fg : scheme_.bg;
}

namespace {

inline uint32_t clampByteU32(int v) {
  return static_cast<uint32_t>(std::clamp(v, 0, 255));
}

inline double linearizeChannel(uint32_t c) {
  double s = static_cast<double>(c) / 255.0;
  return s <= 0.04045 ? s / 12.92 : std::pow((s + 0.055) / 1.055, 2.4);
}

inline double relativeLuminance(uint32_t rgb) {
  uint32_t r = (rgb >> 16) & 0xFFu;
  uint32_t g = (rgb >> 8) & 0xFFu;
  uint32_t b = rgb & 0xFFu;
  return 0.2126 * linearizeChannel(r) + 0.7152 * linearizeChannel(g) + 0.0722 * linearizeChannel(b);
}

inline double contrastRatio(double lum1, double lum2) {
  double hi = std::max(lum1, lum2);
  double lo = std::min(lum1, lum2);
  return (hi + 0.05) / (lo + 0.05);
}

inline uint32_t hslToRgb(double h, double s, double l) {
  double c = (1.0 - std::fabs(2.0 * l - 1.0)) * s;
  double x = c * (1.0 - std::fabs(std::fmod(h, 2.0) - 1.0));
  double m = l - c * 0.5;
  double r1 = 0.0, g1 = 0.0, b1 = 0.0;
  if (h < 1.0) {
    r1 = c; g1 = x;
  } else if (h < 2.0) {
    r1 = x; g1 = c;
  } else if (h < 3.0) {
    g1 = c; b1 = x;
  } else if (h < 4.0) {
    g1 = x; b1 = c;
  } else if (h < 5.0) {
    r1 = x; b1 = c;
  } else {
    r1 = c; b1 = x;
  }
  uint32_t r = clampByteU32(static_cast<int>(std::lround((r1 + m) * 255.0)));
  uint32_t g = clampByteU32(static_cast<int>(std::lround((g1 + m) * 255.0)));
  uint32_t b = clampByteU32(static_cast<int>(std::lround((b1 + m) * 255.0)));
  return (r << 16) | (g << 8) | b;
}

} // namespace

void TerminalBuffer::setContrastBoostMode(int mode) {
  int clamped = (mode == 0 || mode == 2) ? mode : 1;
  if (contrastBoostMode_ == clamped) return;
  contrastBoostMode_ = clamped;
  for (auto& entry : contrastCache_) {
    entry.valid = false;
  }
  dirty_ = true;
}

uint32_t TerminalBuffer::adaptBackgroundForTheme(uint32_t bg, uint32_t termBg) const {
  if (contrastBoostMode_ == 0) return bg & 0x00FFFFFFu;
  uint32_t bgRgb = bg & 0x00FFFFFFu;
  uint32_t termRgb = termBg & 0x00FFFFFFu;
  if (bgRgb == termRgb) return bgRgb;
  double bgLum = relativeLuminance(bgRgb);
  double termLum = relativeLuminance(termRgb);
  bool lightTerm = termLum > 0.35;
  if (lightTerm) {
    if (bgLum < 0.004 || bgLum > 0.16) return bgRgb;
  } else {
    if (bgLum < 0.45 || bgLum > 0.98) return bgRgb;
  }

  double r = static_cast<double>((bgRgb >> 16) & 0xFFu) / 255.0;
  double g = static_cast<double>((bgRgb >> 8) & 0xFFu) / 255.0;
  double b = static_cast<double>(bgRgb & 0xFFu) / 255.0;
  double mx = std::max({r, g, b});
  double mn = std::min({r, g, b});
  double delta = mx - mn;
  double l = (mx + mn) * 0.5;
  double s = delta == 0.0 ? 0.0 : delta / (1.0 - std::fabs(2.0 * l - 1.0));
  double h = 0.0;
  if (delta != 0.0) {
    if (mx == r) {
      h = std::fmod((g - b) / delta, 6.0);
      if (h < 0.0) h += 6.0;
    } else if (mx == g) {
      h = ((b - r) / delta) + 2.0;
    } else {
      h = ((r - g) / delta) + 4.0;
    }
  }

  int tr = static_cast<int>((termRgb >> 16) & 0xFFu);
  int tg = static_cast<int>((termRgb >> 8) & 0xFFu);
  int tb = static_cast<int>(termRgb & 0xFFu);
  if (lightTerm) {
    if (s <= 0.22) {
      double shade = std::clamp((bgLum - 0.004) / 0.156, 0.0, 1.0);
      double f = 0.92 - 0.06 * shade;
      return (clampByteU32(static_cast<int>(std::lround(tr * f))) << 16) |
             (clampByteU32(static_cast<int>(std::lround(tg * f))) << 8) |
             clampByteU32(static_cast<int>(std::lround(tb * f)));
    }
    double targetL = 0.92 - 0.06 * std::clamp((l - 0.08) / 0.32, 0.0, 1.0);
    double targetS = std::min(s, 0.55);
    return hslToRgb(h, targetS, targetL);
  }
  if (s <= 0.22) {
    double shade = std::clamp((bgLum - 0.45) / 0.53, 0.0, 1.0);
    double mix = 0.10 + 0.06 * (1.0 - shade);
    return (clampByteU32(static_cast<int>(std::lround(tr + (255 - tr) * mix))) << 16) |
           (clampByteU32(static_cast<int>(std::lround(tg + (255 - tg) * mix))) << 8) |
           clampByteU32(static_cast<int>(std::lround(tb + (255 - tb) * mix)));
  }
  double targetL = 0.15 + 0.08 * std::clamp((0.95 - l) / 0.25, 0.0, 1.0);
  double targetS = std::min(s, 0.50);
  return hslToRgb(h, targetS, targetL);
}

uint32_t TerminalBuffer::ensureMinContrast(uint32_t fg, uint32_t bg, bool faint) const {
  if (contrastBoostMode_ == 0) return fg & 0x00FFFFFFu;
  const double minRatio = faint
      ? ((contrastBoostMode_ == 2) ? 3.2 : 2.4)
      : ((contrastBoostMode_ == 2) ? 4.5 : 3.0);
  uint32_t fgRgb = fg & 0x00FFFFFFu;
  uint32_t bgRgb = bg & 0x00FFFFFFu;
  size_t slot = static_cast<size_t>((((fgRgb * 31u) ^ (bgRgb * 17u)) ^ (faint ? 0x5Au : 0u)) & (kContrastCacheSize - 1));
  auto& entry = contrastCache_[slot];
  if (entry.valid && entry.fg == fgRgb && entry.bg == bgRgb && entry.faint == faint) {
    return entry.out;
  }

  double bgLum = relativeLuminance(bgRgb);
  double fgLum = relativeLuminance(fgRgb);
  uint32_t result = fgRgb;
  if (contrastRatio(fgLum, bgLum) < minRatio) {
    double r = static_cast<double>((fgRgb >> 16) & 0xFFu) / 255.0;
    double g = static_cast<double>((fgRgb >> 8) & 0xFFu) / 255.0;
    double b = static_cast<double>(fgRgb & 0xFFu) / 255.0;
    double mx = std::max({r, g, b});
    double mn = std::min({r, g, b});
    double delta = mx - mn;
    double l = (mx + mn) * 0.5;
    double s = delta == 0.0 ? 0.0 : delta / (1.0 - std::fabs(2.0 * l - 1.0));
    double h = 0.0;
    if (delta != 0.0) {
      if (mx == r) {
        h = std::fmod((g - b) / delta, 6.0);
        if (h < 0.0) h += 6.0;
      } else if (mx == g) {
        h = ((b - r) / delta) + 2.0;
      } else {
        h = ((r - g) / delta) + 4.0;
      }
    }

    bool lightBg = bgLum > 0.35;
    if (s < 0.18) {
      double reflected = 1.0 - l;
      if ((lightBg && reflected < l) || (!lightBg && reflected > l)) {
        l = reflected;
      }
    }

    uint32_t candidate = hslToRgb(h, s, l);
    if (contrastRatio(relativeLuminance(candidate), bgLum) < minRatio) {
      uint32_t extremeRgb = lightBg ? 0x000000u : 0xFFFFFFu;
      if (contrastRatio(relativeLuminance(extremeRgb), bgLum) < minRatio) {
        double blackCr = contrastRatio(0.0, bgLum);
        double whiteCr = contrastRatio(1.0, bgLum);
        candidate = (whiteCr > blackCr) ? 0xFFFFFFu : 0x000000u;
      } else {
        double lo = lightBg ? 0.0 : l;
        double hi = lightBg ? l : 1.0;
        uint32_t best = extremeRgb;
        for (int i = 0; i < 10; ++i) {
          double mid = (lo + hi) * 0.5;
          uint32_t rgb = hslToRgb(h, s, mid);
          if (contrastRatio(relativeLuminance(rgb), bgLum) >= minRatio) {
            best = rgb;
            if (lightBg) lo = mid;
            else hi = mid;
          } else {
            if (lightBg) hi = mid;
            else lo = mid;
          }
        }
        candidate = best;
      }
    }
    result = candidate;
  }

  entry.fg = fgRgb;
  entry.bg = bgRgb;
  entry.out = result;
  entry.faint = faint;
  entry.valid = true;
  return result;
}

bool TerminalBuffer::getViewportCell(int viewRow, int col, RenderCell& out) const {
  if (viewRow < 0 || viewRow >= rows_ || col < 0 || col >= cols_) return false;
  int absLine = viewportRowToAbsLine(viewRow);
  VTermScreenCell raw{};
  getRawCell(absLine, col, raw);
  out = RenderCell{};
  VTermScreenCell colorSrc = raw;
  if (isWideTail(raw)) {
    out.width = 0;
    if (col > 0) {
      getRawCell(absLine, col - 1, colorSrc);
    }
  } else {
    out.width = static_cast<uint8_t>(std::clamp(static_cast<int>(raw.width), 1, 2));
    if (out.width == 2 && col + 1 >= cols_) out.width = 1;
    for (int i = 0; i < VTERM_MAX_CHARS_PER_CELL; ++i) {
      if (raw.chars[i] == 0) break;
      out.chars[i] = raw.chars[i];
      out.charCount++;
    }
  }
  uint32_t fg = resolveColor(colorSrc.fg, true);
  uint32_t bg = resolveColor(colorSrc.bg, false);
  bool rev = colorSrc.attrs.reverse != 0;
  bool faint = colorSrc.attrs.faint != 0;
  bool conceal = raw.attrs.conceal != 0;
  if (rev) std::swap(fg, bg);
  out.selected = isCellSelected(absLine, col);
  if (out.selected) {
    // Windows Terminal monochrome high-contrast selection (ignore original text colors)
    bg = scheme_.isLight ? 0x000000u : 0xFFFFFFu;
    fg = scheme_.isLight ? 0xFFFFFFu : 0x000000u;
  } else {
    // Soften neutral cross-polarity background pills (e.g. dark inline code on a light theme),
    // then adapt foreground contrast against the effective cell background.
    if (!rev) {
      bg = adaptBackgroundForTheme(bg, scheme_.bg);
    }
    const bool hasVisibleGlyph = out.width > 0 && !conceal && out.charCount > 0 && out.chars[0] != 0 && out.chars[0] != ' ';
    if (hasVisibleGlyph) {
      fg = ensureMinContrast(fg, bg, false);
    }
    if (faint) {
      // Blend 50% toward the effective cell background so SGR 2 (faint/dim) renders as
      // half-intensity gray on dark themes (matching Windows Terminal for pwsh inline
      // predictions) and softens toward light backgrounds without darkening light themes.
      const uint32_t fgR = (fg >> 16) & 0xFFu;
      const uint32_t fgG = (fg >> 8) & 0xFFu;
      const uint32_t fgB = fg & 0xFFu;
      const uint32_t bgR = (bg >> 16) & 0xFFu;
      const uint32_t bgG = (bg >> 8) & 0xFFu;
      const uint32_t bgB = bg & 0xFFu;
      fg = (((fgR + bgR) >> 1) << 16) | (((fgG + bgG) >> 1) << 8) | ((fgB + bgB) >> 1);
      if (hasVisibleGlyph) {
        fg = ensureMinContrast(fg, bg, true);
      }
    }
  }
  out.fg = fg;
  out.bg = bg;
  out.bold = raw.attrs.bold != 0;
  out.faint = faint;
  out.italic = raw.attrs.italic != 0;
  out.strike = raw.attrs.strike != 0;
  out.underline = static_cast<uint8_t>(raw.attrs.underline);
  out.reverse = rev;
  out.conceal = conceal;
  return true;
}

std::string TerminalBuffer::getSelectedTextUtf8(bool singleLine) const {
  if (!hasSelection_) return {};
  TermPos a = selAnchor_;
  TermPos b = selActive_;
  if (b < a) std::swap(a, b);
  std::string out;
  bool prevWrapped = false;
  bool prevHitEdge = false;
  for (int line = a.line; line <= b.line; ++line) {
    int cStart = 0, cEnd = 0;
    if (!getSelectedRangeOnLine(line, cStart, cEnd)) {
      if (line < b.line && !singleLine) out += "\r\n";
      prevWrapped = false;
      prevHitEdge = false;
      continue;
    }
    const bool wrappedToNext = (line < b.line) && (cEnd == cols_) && isLineContinuation(line + 1);
    int lastWrittenCol = cStart - 1;
    int lastNonSpaceCol = cStart - 1;
    for (int col = cStart; col < cEnd; ++col) {
      VTermScreenCell c{};
      getRawCell(line, col, c);
      if (isWideTail(c)) continue;
      if (c.chars[0] != 0) {
        lastWrittenCol = col;
        if (c.chars[0] != ' ') lastNonSpaceCol = col;
      }
    }
    const bool hitEdge = (cEnd == cols_) && (lastWrittenCol >= cols_ - 2) && (lastNonSpaceCol >= cols_ - 2);
    int effectiveEnd = cEnd;
    if (wrappedToNext || (singleLine && hitEdge)) {
      // Preserve explicit trailing spaces (chars[0] == ' ') on soft-wrapped lines while skipping
      // unwritten trailing cells (chars[0] == 0, e.g. the 1-col phantom gap left when a 2-col
      // CJK glyph wraps at col == cols_-1).
      effectiveEnd = std::max(cStart, lastWrittenCol + 1);
      if (effectiveEnd < cEnd && lastWrittenCol >= cStart) {
        VTermScreenCell lc{};
        getRawCell(line, lastWrittenCol, lc);
        if (lc.width > 1) effectiveEnd = std::min(cEnd, lastWrittenCol + lc.width);
      }
    }
    std::string lineStr;
    for (int col = cStart; col < effectiveEnd; ++col) {
      VTermScreenCell c{};
      getRawCell(line, col, c);
      if (isWideTail(c)) continue;
      if (c.chars[0] == 0) {
        lineStr.push_back(' ');
      } else {
        for (int i = 0; i < VTERM_MAX_CHARS_PER_CELL && c.chars[i] != 0; ++i) {
          ldq::json::appendUtf8(lineStr, c.chars[i]);
        }
      }
    }
    if (!wrappedToNext && !(singleLine && hitEdge)) {
      while (!lineStr.empty() && lineStr.back() == ' ') lineStr.pop_back();
    }

    if (singleLine && !out.empty() && !prevWrapped) {
      const bool nextStartsWithSpace = !lineStr.empty() && (lineStr[0] == ' ' || lineStr[0] == '\t');
      if (!prevHitEdge || nextStartsWithSpace) {
        size_t lead = 0;
        while (lead < lineStr.size() && (lineStr[lead] == ' ' || lineStr[lead] == '\t')) ++lead;
        if (lead > 0) lineStr.erase(0, lead);
        if (!lineStr.empty() && out.back() != ' ' && out.back() != '\t') {
          out.push_back(' ');
        }
      }
    }

    out += lineStr;
    if (line < b.line && !wrappedToNext && !singleLine) {
      out += "\r\n";
    }
    prevWrapped = wrappedToNext;
    prevHitEdge = hitEdge;
  }
  return out;
}

void TerminalBuffer::syncTitleFromBuffer(const char* data, size_t len, bool initial, bool finalFrag) {
  if (initial) titleAccum_.clear();
  if (data && len > 0) titleAccum_.append(data, len);
  if (finalFrag) {
    lastTitle_ = titleAccum_;
    if (onTitle_ && !lastTitle_.empty()) onTitle_(lastTitle_);
  }
}

void TerminalBuffer::cbOutput(const char* s, size_t len, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || !s || len == 0) return;
  if (self->pasteCapture_) {
    self->pasteCapture_->append(s, len);
    return;
  }
  if (!self->onOutput_) return;
  // Suppress libvterm's automatic terminal query replies (CPR/DA/DECRQM/XTVERSION/etc.)
  // while feeding PTY output: ldq-term-host's server emulator already answers queries
  // authoritatively, so client replies arrive late and inject stray chars into the shell.
  if (self->inWriteBytes_ && self->suppressQueryReplies_) return;
  self->onOutput_(s, len);
}

int TerminalBuffer::cbDamage(VTermRect, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (self) self->dirty_ = true;
  return 0;
}

int TerminalBuffer::cbMoveRect(VTermRect, VTermRect, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (self) self->dirty_ = true;
  return 0;
}

int TerminalBuffer::cbMoveCursor(VTermPos pos, VTermPos, int visible, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (self) {
    self->cursorPos_ = pos;
    self->cursorVisible_ = (visible != 0);
    self->dirty_ = true;
  }
  return 0;
}

int TerminalBuffer::cbSetTermProp(VTermProp prop, VTermValue* val, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || !val) return 0;
  switch (prop) {
    case VTERM_PROP_CURSORVISIBLE:
      self->cursorVisible_ = val->boolean != 0;
      self->dirty_ = true;
      break;
    case VTERM_PROP_ALTSCREEN:
      self->altScreen_ = val->boolean != 0;
      if (self->altScreen_) {
        self->scrollOffset_ = 0;
        self->hasSelection_ = false;
        self->ghost_ = {};
        self->ghostOptimisticCols_ = 0;
      }
      self->dirty_ = true;
      break;
    case VTERM_PROP_TITLE:
      self->syncTitleFromBuffer(val->string.str, val->string.len, val->string.initial, val->string.final);
      break;
    case VTERM_PROP_MOUSE:
      self->mouseMode_ = val->number;
      if (self->mouseMode_ != 0 && self->ghost_.active) {
        self->ghost_ = {};
        self->ghostOptimisticCols_ = 0;
        self->dirty_ = true;
      }
      break;
    case VTERM_PROP_CURSORSHAPE:
    case VTERM_PROP_CURSORBLINK:
      // Intentionally ignored: user preference pins cursor style & blink.
      break;
    default:
      break;
  }
  return 1;
}

int TerminalBuffer::cbBell(void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (self) {
    self->emitNotification(TermNotificationKind::Bell, {}, {});
  }
  return 1;
}

int TerminalBuffer::cbResize(int rows, int cols, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (self) {
    self->rows_ = rows;
    self->cols_ = cols;
    self->dirty_ = true;
  }
  return 0;
}

int TerminalBuffer::cbSbPushLine(int cols, const VTermScreenCell* cells, void* user) {
  return cbSbPushLine4(cols, cells, false, user);
}

int TerminalBuffer::cbSbPushLine4(int cols, const VTermScreenCell* cells, bool continuation, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || !cells || cols <= 0) return 0;
  SbRow row;
  row.cells.assign(cells, cells + cols);
  row.continuation = continuation;
  self->scrollback_.push_back(std::move(row));
  if (self->scrollback_.size() > kMaxScrollback) {
    self->scrollback_.pop_front();
    if (self->hasSelection_) {
      self->selAnchor_.line = std::max(0, self->selAnchor_.line - 1);
      self->selActive_.line = std::max(0, self->selActive_.line - 1);
    }
  } else if (self->scrollOffset_ > 0) {
    self->scrollOffset_ = std::min(self->scrollOffset_ + 1, static_cast<int>(self->scrollback_.size()));
  }
  return 1;
}

int TerminalBuffer::cbSbPopLine(int cols, VTermScreenCell* cells, void* user) {
  bool cont = false;
  return cbSbPopLine4(cols, cells, &cont, user);
}

int TerminalBuffer::cbSbPopLine4(int cols, VTermScreenCell* cells, bool* continuation, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || self->scrollback_.empty() || !cells || cols <= 0) return 0;
  const SbRow& row = self->scrollback_.back();
  if (continuation) *continuation = row.continuation;
  int copyN = std::min(cols, static_cast<int>(row.cells.size()));
  for (int i = 0; i < copyN; ++i) cells[i] = row.cells[static_cast<size_t>(i)];
  for (int i = copyN; i < cols; ++i) {
    std::memset(&cells[i], 0, sizeof(VTermScreenCell));
    cells[i].width = 1;
    cells[i].fg.type = VTERM_COLOR_DEFAULT_FG;
    cells[i].bg.type = VTERM_COLOR_DEFAULT_BG;
  }
  self->scrollback_.pop_back();
  if (self->scrollOffset_ > static_cast<int>(self->scrollback_.size())) {
    self->scrollOffset_ = static_cast<int>(self->scrollback_.size());
  }
  return 1;
}

int TerminalBuffer::cbSbClear(void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self) return 0;
  self->scrollback_.clear();
  self->scrollOffset_ = 0;
  self->hasSelection_ = false;
  self->dirty_ = true;
  return 1;
}

int TerminalBuffer::cbSelectionSet(VTermSelectionMask mask, VTermStringFragment frag, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self) return 0;
  if (frag.initial) {
    self->selAccum_.clear();
    self->selOverflow_ = false;
  }
  if (!frag.str || frag.len == 0) {
    if (frag.initial && frag.final) {
      self->selAccum_.clear();
      self->selOverflow_ = false;
      return 1;
    }
  } else if (!self->selOverflow_) {
    if (self->selAccum_.size() + frag.len > kMaxOsc52Bytes) {
      self->selAccum_.clear();
      self->selOverflow_ = true;
    } else {
      self->selAccum_.append(frag.str, frag.len);
    }
  }
  if (frag.final) {
    if (!self->selOverflow_ && !self->selAccum_.empty() && self->onClipboard_) {
      self->onClipboard_(static_cast<int>(mask), self->selAccum_);
    }
    self->selAccum_.clear();
    self->selOverflow_ = false;
  }
  return 1;
}

namespace {

std::string sanitizeNotifyText(const std::string& raw, size_t maxBytes) {
  std::string out;
  out.reserve(std::min(raw.size(), maxBytes));
  bool prevSpace = true;
  for (size_t i = 0; i < raw.size() && out.size() < maxBytes; ++i) {
    unsigned char ch = static_cast<unsigned char>(raw[i]);
    if (ch == '\r' || ch == '\n' || ch == '\t') {
      if (!prevSpace && out.size() < maxBytes) {
        out.push_back(' ');
        prevSpace = true;
      }
      continue;
    }
    if (ch < 0x20u || ch == 0x7Fu) {
      continue;
    }
    if (ch == ' ') {
      if (!prevSpace && out.size() < maxBytes) {
        out.push_back(' ');
        prevSpace = true;
      }
      continue;
    }
    out.push_back(static_cast<char>(ch));
    prevSpace = false;
  }
  while (!out.empty() && out.back() == ' ') out.pop_back();
  // Trim any truncated trailing multi-byte UTF-8 continuation sequence cleanly.
  if (out.size() == maxBytes && !out.empty()) {
    size_t back = out.size();
    while (back > 0 && (static_cast<unsigned char>(out[back - 1]) & 0xC0u) == 0x80u) {
      --back;
    }
    if (back > 0) {
      unsigned char lead = static_cast<unsigned char>(out[back - 1]);
      size_t need = 1;
      if ((lead & 0xE0u) == 0xC0u) need = 2;
      else if ((lead & 0xF0u) == 0xE0u) need = 3;
      else if ((lead & 0xF8u) == 0xF0u) need = 4;
      if (out.size() - (back - 1) < need) {
        out.resize(back - 1);
      }
    }
  }
  return out;
}

std::string decodeNotifyBase64(const std::string& in) {
  static constexpr int8_t kDec[128] = {
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,62,-1,62,-1,63,
      52,53,54,55,56,57,58,59,60,61,-1,-1,-1,-1,-1,-1,
      -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9,10,11,12,13,14,
      15,16,17,18,19,20,21,22,23,24,25,-1,-1,-1,-1,63,
      -1,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,
      41,42,43,44,45,46,47,48,49,50,51,-1,-1,-1,-1,-1,
  };
  std::string out;
  out.reserve((in.size() * 3) / 4);
  uint32_t acc = 0;
  int bits = 0;
  for (unsigned char c : in) {
    if (c == '=' || c == '\r' || c == '\n' || c == ' ' || c == '\t') continue;
    if (c >= 128) continue;
    int8_t v = kDec[c];
    if (v < 0) continue;
    acc = (acc << 6) | static_cast<uint32_t>(v);
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out.push_back(static_cast<char>((acc >> bits) & 0xFFu));
    }
  }
  return out;
}

bool asciiStartsWithIgnoreCase(const std::string& s, const char* prefix) {
  size_t n = std::strlen(prefix);
  if (s.size() < n) return false;
  for (size_t i = 0; i < n; ++i) {
    unsigned char a = static_cast<unsigned char>(s[i]);
    unsigned char b = static_cast<unsigned char>(prefix[i]);
    if (a >= 'A' && a <= 'Z') a = static_cast<unsigned char>(a - 'A' + 'a');
    if (b >= 'A' && b <= 'Z') b = static_cast<unsigned char>(b - 'A' + 'a');
    if (a != b) return false;
  }
  return true;
}

bool decodeNextUtf8(const std::string& s, size_t pos, uint32_t& outCp, size_t& outLen) {
  if (pos >= s.size()) return false;
  unsigned char b0 = static_cast<unsigned char>(s[pos]);
  if (b0 < 0x80u) {
    outCp = b0;
    outLen = 1;
    return true;
  }
  if ((b0 & 0xE0u) == 0xC0u && pos + 1 < s.size()) {
    unsigned char b1 = static_cast<unsigned char>(s[pos + 1]);
    if ((b1 & 0xC0u) == 0x80u) {
      outCp = ((b0 & 0x1Fu) << 6) | (b1 & 0x3Fu);
      outLen = 2;
      return true;
    }
  } else if ((b0 & 0xF0u) == 0xE0u && pos + 2 < s.size()) {
    unsigned char b1 = static_cast<unsigned char>(s[pos + 1]);
    unsigned char b2 = static_cast<unsigned char>(s[pos + 2]);
    if ((b1 & 0xC0u) == 0x80u && (b2 & 0xC0u) == 0x80u) {
      outCp = ((b0 & 0x0Fu) << 12) | ((b1 & 0x3Fu) << 6) | (b2 & 0x3Fu);
      outLen = 3;
      return true;
    }
  } else if ((b0 & 0xF8u) == 0xF0u && pos + 3 < s.size()) {
    unsigned char b1 = static_cast<unsigned char>(s[pos + 1]);
    unsigned char b2 = static_cast<unsigned char>(s[pos + 2]);
    unsigned char b3 = static_cast<unsigned char>(s[pos + 3]);
    if ((b1 & 0xC0u) == 0x80u && (b2 & 0xC0u) == 0x80u && (b3 & 0xC0u) == 0x80u) {
      outCp = ((b0 & 0x07u) << 18) | ((b1 & 0x3Fu) << 12) | ((b2 & 0x3Fu) << 6) | (b3 & 0x3Fu);
      outLen = 4;
      return true;
    }
  }
  outCp = b0;
  outLen = 1;
  return true;
}

bool isSuggestionWordChar(uint32_t cp) {
  if (cp <= 0x20u || cp == 0x7Fu) return false;
  if (cp < 0x80u) {
    static constexpr const char* kDelims = ";:,.[]{}()/\\|!?^&*-=+'\"";
    return std::strchr(kDelims, static_cast<int>(cp)) == nullptr;
  }
  if (cp == 0x2013u || cp == 0x2014u || cp == 0x2015u) return false;
  return true;
}

std::string stripControlAndNewlines(const std::string& raw) {
  std::string out;
  out.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (ch == '\r' || ch == '\n' || ch < 0x20u || ch == 0x7Fu) continue;
    out.push_back(static_cast<char>(ch));
  }
  return out;
}

bool parseNonNegInt(const std::string& s, int& out) {
  if (s.empty() || s.size() > 6) return false;
  int v = 0;
  for (unsigned char ch : s) {
    if (ch < '0' || ch > '9') return false;
    v = v * 10 + (ch - '0');
  }
  out = v;
  return true;
}

} // namespace

int TerminalBuffer::codepointDisplayWidth(uint32_t cp) {
  if (cp == 0 || cp < 0x20u || (cp >= 0x7Fu && cp < 0xA0u)) return 0;
  // Common East Asian Wide / Fullwidth & emoji ranges matching wcwidth / PSReadLine.
  bool wide =
      (cp >= 0x1100u && cp <= 0x115Fu) ||
      cp == 0x2329u || cp == 0x232Au ||
      (cp >= 0x2E80u && cp <= 0xA4CFu && cp != 0x303Fu) ||
      (cp >= 0xAC00u && cp <= 0xD7A3u) ||
      (cp >= 0xF900u && cp <= 0xFAFFu) ||
      (cp >= 0xFE10u && cp <= 0xFE19u) ||
      (cp >= 0xFE30u && cp <= 0xFE6Fu) ||
      (cp >= 0xFF00u && cp <= 0xFF60u) ||
      (cp >= 0xFFE0u && cp <= 0xFFE6u) ||
      (cp >= 0x1F300u && cp <= 0x1FAFFu) ||
      (cp >= 0x20000u && cp <= 0x3FFFDu);
  return wide ? 2 : 1;
}

void TerminalBuffer::clearGhostSuggestion() {
  if (ghost_.active || !ghost_.suffix.empty() || ghostOptimisticCols_ != 0) {
    ghost_ = {};
    ghostOptimisticCols_ = 0;
    dirty_ = true;
  }
}

bool TerminalBuffer::canRenderGhost() const {
  if (!ghost_.active || ghost_.suffix.empty()) return false;
  if (altScreen_ || !cursorVisible_ || mouseMode_ != 0 || scrollOffset_ != 0) return false;
  if (ghostOptimisticCols_ > 0) return true;
  if (ghost_.cursorAtEnd) {
    return cursorPos_.row == ghost_.row && cursorPos_.col == ghost_.col;
  }
  return cursorPos_.row >= 0 && cursorPos_.row <= ghost_.row && (ghost_.row - cursorPos_.row) <= 3;
}

bool TerminalBuffer::canAcceptGhostAtCursor() const {
  if (!ghost_.active || !ghost_.cursorAtEnd || ghost_.suffix.empty()) return false;
  if (altScreen_ || !cursorVisible_ || mouseMode_ != 0 || scrollOffset_ != 0) return false;
  if (ghostOptimisticCols_ > 0) return true;
  return cursorPos_.row == ghost_.row && cursorPos_.col == ghost_.col;
}

std::string TerminalBuffer::consumeGhostAll() {
  if (!canAcceptGhostAtCursor()) return {};
  std::string out = stripControlAndNewlines(ghost_.suffix);
  ghost_ = {};
  ghostOptimisticCols_ = 0;
  dirty_ = true;
  return out;
}

std::string TerminalBuffer::consumeGhostNextWord() {
  if (!canAcceptGhostAtCursor()) return {};
  const std::string& s = ghost_.suffix;
  size_t pos = 0;
  uint32_t cp = 0;
  size_t len = 0;

  // Match PSReadLine FindForwardSuggestionWordPoint:
  // 1) Advance over leading delimiters/spaces, 2) Advance through the word, 3) Include one trailing space if present.
  if (decodeNextUtf8(s, pos, cp, len) && !isSuggestionWordChar(cp)) {
    pos += len;
    while (decodeNextUtf8(s, pos, cp, len) && !isSuggestionWordChar(cp)) {
      pos += len;
    }
  }
  while (decodeNextUtf8(s, pos, cp, len) && isSuggestionWordChar(cp)) {
    pos += len;
  }
  if (pos < s.size() && s[pos] == ' ') {
    pos += 1;
  }
  if (pos == 0) {
    if (decodeNextUtf8(s, 0, cp, len)) pos = len;
  }
  if (pos == 0) return {};

  std::string word = stripControlAndNewlines(s.substr(0, pos));
  int advanceCols = 0;
  for (size_t i = 0; i < pos; ) {
    uint32_t wcp = 0;
    size_t wlen = 0;
    if (!decodeNextUtf8(s, i, wcp, wlen)) break;
    advanceCols += std::max(1, codepointDisplayWidth(wcp));
    i += wlen;
  }

  ghost_.suffix.erase(0, pos);
  if (ghost_.suffix.empty()) {
    ghost_ = {};
    ghostOptimisticCols_ = 0;
  } else if (cols_ > 0) {
    int totalCol = ghost_.col + advanceCols;
    ghost_.row += totalCol / cols_;
    ghost_.col = totalCol % cols_;
    ghostOptimisticCols_ += advanceCols;
    if (ghost_.row >= rows_) {
      ghost_ = {};
      ghostOptimisticCols_ = 0;
    }
  }
  dirty_ = true;
  return word;
}

void TerminalBuffer::onLocalTypedChar(uint32_t cp) {
  if (!ghost_.active || !ghost_.cursorAtEnd || ghost_.suffix.empty()) return;
  if (cp < 0x20u || cp == 0x7Fu) return;
  uint32_t firstCp = 0;
  size_t firstLen = 0;
  if (!decodeNextUtf8(ghost_.suffix, 0, firstCp, firstLen)) {
    clearGhostSuggestion();
    return;
  }
  auto foldAscii = [](uint32_t c) -> uint32_t {
    return (c >= 'A' && c <= 'Z') ? (c - 'A' + 'a') : c;
  };
  if (foldAscii(firstCp) == foldAscii(cp)) {
    int adv = std::max(1, codepointDisplayWidth(firstCp));
    ghost_.suffix.erase(0, firstLen);
    if (ghost_.suffix.empty()) {
      ghost_ = {};
      ghostOptimisticCols_ = 0;
    } else if (cols_ > 0) {
      int nextCol = ghost_.col + adv;
      if (nextCol >= cols_) {
        ghost_.row += nextCol / cols_;
        ghost_.col = nextCol % cols_;
      } else {
        ghost_.col = nextCol;
      }
      ghostOptimisticCols_ += adv;
      if (ghost_.row >= rows_) {
        ghost_ = {};
        ghostOptimisticCols_ = 0;
      }
    }
    dirty_ = true;
  } else {
    clearGhostSuggestion();
  }
}

void TerminalBuffer::handleOsc7771Suggestion(const std::string& payload) {
  if (payload.empty() || payload == "c" || payload[0] == 'c') {
    clearGhostSuggestion();
    return;
  }
  if (payload.size() < 4 || payload[0] != 's' || payload[1] != ';') {
    return;
  }
  size_t p1 = payload.find(';', 2);
  if (p1 == std::string::npos) return;
  size_t p2 = payload.find(';', p1 + 1);
  if (p2 == std::string::npos) return;
  size_t p3 = payload.find(';', p2 + 1);
  if (p3 == std::string::npos) return;

  int r = 0, c = 0, atEnd = 0;
  if (!parseNonNegInt(payload.substr(2, p1 - 2), r) ||
      !parseNonNegInt(payload.substr(p1 + 1, p2 - p1 - 1), c) ||
      !parseNonNegInt(payload.substr(p2 + 1, p3 - p2 - 1), atEnd)) {
    clearGhostSuggestion();
    return;
  }
  std::string decoded = stripControlAndNewlines(decodeNotifyBase64(payload.substr(p3 + 1)));
  if (decoded.empty() || r < 0 || r >= rows_ || c < 0 || c >= cols_ || altScreen_ || mouseMode_ != 0) {
    clearGhostSuggestion();
    return;
  }
  ghost_.active = true;
  ghost_.row = r;
  ghost_.col = c;
  ghost_.cursorAtEnd = (atEnd != 0);
  ghost_.suffix = std::move(decoded);
  ghostOptimisticCols_ = 0;
  dirty_ = true;
}

void TerminalBuffer::emitNotification(TermNotificationKind kind, const std::string& title, const std::string& body) {
  if (notificationsSuppressed_ || !onNotification_) return;
  TermNotification n;
  n.kind = kind;
  n.title = sanitizeNotifyText(title, 120);
  n.body = sanitizeNotifyText(body, 320);
  if (kind != TermNotificationKind::Bell && n.title.empty() && n.body.empty()) {
    return;
  }
  onNotification_(n);
}

void TerminalBuffer::handleOsc99Notification(const std::string& payload) {
  size_t semi = payload.find(';');
  if (semi == std::string::npos) return;
  std::string meta = payload.substr(0, semi);
  std::string data = payload.substr(semi + 1);

  std::string id;
  std::string part = "title";
  bool done = true;
  bool base64 = false;

  size_t pos = 0;
  while (pos < meta.size()) {
    size_t next = meta.find(':', pos);
    std::string kv = (next == std::string::npos) ? meta.substr(pos) : meta.substr(pos, next - pos);
    pos = (next == std::string::npos) ? meta.size() : next + 1;
    size_t eq = kv.find('=');
    if (eq == std::string::npos || eq == 0) continue;
    std::string k = kv.substr(0, eq);
    std::string v = kv.substr(eq + 1);
    if (k == "i") id = v;
    else if (k == "p") part = v;
    else if (k == "d") done = (v != "0");
    else if (k == "e") base64 = (v == "1");
  }

  // Ignore non-text Kitty OSC 99 sub-parts (e.g. capability query p=?, close, alive, icon).
  if (part != "title" && part != "body") {
    return;
  }
  if (base64) {
    data = decodeNotifyBase64(data);
  }

  if (done && id.empty()) {
    if (part == "title") {
      emitNotification(TermNotificationKind::Osc99, {}, data);
    } else {
      emitNotification(TermNotificationKind::Osc99, {}, data);
    }
    return;
  }

  auto it = std::find_if(osc99Pending_.begin(), osc99Pending_.end(),
                         [&](const PendingOsc99& p) { return p.id == id; });
  if (it == osc99Pending_.end()) {
    if (osc99Pending_.size() >= 16) {
      osc99Pending_.erase(osc99Pending_.begin());
    }
    osc99Pending_.push_back(PendingOsc99{id, {}, {}});
    it = osc99Pending_.end() - 1;
  }
  if (part == "title") {
    if (it->title.size() + data.size() <= 512) it->title += data;
  } else if (part == "body") {
    if (it->body.size() + data.size() <= 2048) it->body += data;
  }

  if (done) {
    std::string finalTitle = it->title;
    std::string finalBody = it->body;
    osc99Pending_.erase(it);
    // Single-chunk OSC 99 with only title (no body part) treats title as the notification text.
    if (finalBody.empty() && !finalTitle.empty()) {
      emitNotification(TermNotificationKind::Osc99, {}, finalTitle);
    } else {
      emitNotification(TermNotificationKind::Osc99, finalTitle, finalBody);
    }
  }
}

void TerminalBuffer::handleOscNotification(int command, const std::string& payload) {
  if (payload.empty()) return;
  if (command == 9) {
    // Exclude ConEmu / Windows Terminal non-notification subcommands:
    //   OSC 9;4;<state>[;<progress>] (taskbar progress indicator)
    //   OSC 9;9;<cwd>                (current working directory report)
    if (payload == "4" || payload.rfind("4;", 0) == 0 || payload.rfind("9;", 0) == 0) {
      return;
    }
    emitNotification(TermNotificationKind::Osc9, {}, payload);
    return;
  }
  if (command == 777) {
    // VTE / rxvt-unicode: OSC 777;notify;<title>;<body>
    if (!asciiStartsWithIgnoreCase(payload, "notify;")) return;
    std::string rest = payload.substr(7);
    size_t semi = rest.find(';');
    if (semi == std::string::npos) {
      emitNotification(TermNotificationKind::Osc777, {}, rest);
    } else {
      emitNotification(TermNotificationKind::Osc777, rest.substr(0, semi), rest.substr(semi + 1));
    }
    return;
  }
  if (command == 99) {
    handleOsc99Notification(payload);
  }
}

int TerminalBuffer::cbOscFallback(int command, VTermStringFragment frag, void* user) {
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self) return 0;
  if (command != 8 && command != 9 && command != 99 && command != 133 && command != 777 && command != 7771 && command != 7773) {
    return 0;
  }
  if (frag.initial) {
    self->oscNotifyCmd_ = command;
    self->oscNotifyAccum_.clear();
    self->oscNotifyOverflow_ = false;
  }
  if (self->oscNotifyCmd_ != command) {
    return 1;
  }
  const size_t limit = (command == 8) ? kMaxOscLinkBytes : kMaxOscNotifyBytes;
  if (frag.str && frag.len > 0 && !self->oscNotifyOverflow_) {
    if (self->oscNotifyAccum_.size() + frag.len > limit) {
      self->oscNotifyAccum_.clear();
      self->oscNotifyOverflow_ = true;
    } else {
      self->oscNotifyAccum_.append(frag.str, frag.len);
    }
  }
  if (frag.final) {
    if (command == 8) {
      if (self->oscNotifyOverflow_) {
        if (self->screen_) vterm_screen_set_active_link(self->screen_, 0);
      } else {
        self->handleOsc8Hyperlink(self->oscNotifyAccum_);
      }
    } else if (!self->oscNotifyOverflow_ && !self->oscNotifyAccum_.empty()) {
      if (command == 133) {
        // FinalTerm/VSCode shell prompt marker: self-heal cursor visibility if an interrupted
        // TUI exited on the primary screen without emitting DECTCEM show (?25h).
        const std::string& p = self->oscNotifyAccum_;
        if (!self->altScreen_ && !self->cursorVisible_ &&
            (p == "A" || p == "B" || p.rfind("A;", 0) == 0 || p.rfind("B;", 0) == 0)) {
          self->healCursorAfterWrite_ = true;
        }
      } else if (command == 7771) {
        self->handleOsc7771Suggestion(self->oscNotifyAccum_);
      } else if (command == 7773) {
        // Private passive-framed indicator from ldq-term-host (1 = framed wrapper, 0 = matched).
        if (self->oscNotifyAccum_ == "1") self->framedMode_ = true;
        else if (self->oscNotifyAccum_ == "0") self->framedMode_ = false;
      } else {
        self->handleOscNotification(command, self->oscNotifyAccum_);
      }
    }
    self->oscNotifyCmd_ = -1;
    self->oscNotifyAccum_.clear();
    self->oscNotifyOverflow_ = false;
  }
  return 1;
}

} // namespace ldq::termui
