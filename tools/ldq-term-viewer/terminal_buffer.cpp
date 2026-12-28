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
  // Windows ConPTY anchors viewport repaints at row 1 (CSI H) on grow rather than popping scrollback.
  // Leaving sb_popline unset keeps scrollback history intact and prevents duplicate/flashing lines.
  cbs_.sb_popline = nullptr;
  cbs_.sb_clear = &TerminalBuffer::cbSbClear;

  vterm_screen_set_callbacks(screen_, &cbs_, this);
  selCbs_.set = &TerminalBuffer::cbSelectionSet;
  selCbs_.query = nullptr; // Write-only OSC 52 so remote programs cannot silently read host clipboard.
  vterm_state_set_selection_callbacks(state_, &selCbs_, this, selDecodeBuf_, sizeof(selDecodeBuf_));
  vterm_screen_enable_altscreen(screen_, 1);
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
  vterm_input_write(vt_, static_cast<const char*>(data), len);
  vterm_screen_flush_damage(screen_);
  dirty_ = true;
}

void TerminalBuffer::appendLocalText(const char* utf8) {
  if (!utf8 || !*utf8) return;
  writeBytes(utf8, std::strlen(utf8));
}

void TerminalBuffer::resize(int cols, int rows) {
  int nc = std::clamp(cols, 2, 500);
  int nr = std::clamp(rows, 1, 200);
  if (nc == cols_ && nr == rows_) return;
  cols_ = nc;
  rows_ = nr;
  // Clear stale selection coordinates on grid resize so highlights never detach from reflowed text.
  hasSelection_ = false;
  vterm_set_size(vt_, rows_, cols_);
  vterm_screen_flush_damage(screen_);
  vterm_state_get_cursorpos(state_, &cursorPos_);
  scrollOffset_ = std::clamp(scrollOffset_, 0, scrollbackSize());
  dirty_ = true;
}

void TerminalBuffer::sendUnichar(uint32_t cp, int vtermMod) {
  if (!vt_) return;
  vterm_keyboard_unichar(vt_, cp, static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::sendKey(int vtermKey, int vtermMod) {
  if (!vt_) return;
  vterm_keyboard_key(vt_, static_cast<VTermKey>(vtermKey), static_cast<VTermModifier>(vtermMod));
}

void TerminalBuffer::sendPaste(const std::string& utf8) {
  if (!vt_ || utf8.empty()) return;
  vterm_keyboard_start_paste(vt_);
  if (onOutput_) onOutput_(utf8.data(), utf8.size());
  vterm_keyboard_end_paste(vt_);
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
  if (screenRow > 0 && screenRow < rows_) {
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

std::string TerminalBuffer::urlAtViewportCell(int viewRow, int col) const {
  if (viewRow < 0 || viewRow >= rows_ || col < 0 || col >= cols_) return {};
  int absLine = viewportRowToAbsLine(viewRow);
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
    return ch > 0x20u && ch < 0x7Fu && ch != '"' && ch != '\'' && ch != '<' && ch != '>' &&
           ch != '`' && ch != '(' && ch != ')' && ch != '[' && ch != ']' && ch != '{' && ch != '}';
  };
  for (const char* scheme : {"https://", "http://"}) {
    size_t slen = std::strlen(scheme);
    size_t search = 0;
    while ((search = line.find(scheme, search)) != std::string::npos) {
      size_t end = search + slen;
      while (end < line.size() && isUrlChar(static_cast<unsigned char>(line[end]))) end++;
      while (end > search + slen && (line[end - 1] == '.' || line[end - 1] == ',' || line[end - 1] == ';' || line[end - 1] == ':')) {
        end--;
      }
      if (static_cast<size_t>(bytePos) >= search && static_cast<size_t>(bytePos) < end && end > search + slen + 2) {
        return line.substr(search, end - search);
      }
      search = end;
    }
  }
  return {};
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

uint32_t TerminalBuffer::ensureMinContrast(uint32_t fg, uint32_t bg) const {
  if (contrastBoostMode_ == 0) return fg & 0x00FFFFFFu;
  const double minRatio = (contrastBoostMode_ == 2) ? 4.5 : 3.0;
  uint32_t fgRgb = fg & 0x00FFFFFFu;
  uint32_t bgRgb = bg & 0x00FFFFFFu;
  size_t slot = static_cast<size_t>(((fgRgb * 31u) ^ (bgRgb * 17u)) & (kContrastCacheSize - 1));
  auto& entry = contrastCache_[slot];
  if (entry.valid && entry.fg == fgRgb && entry.bg == bgRgb) {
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
    if (out.width > 0 && !out.conceal && out.charCount > 0 && out.chars[0] != 0 && out.chars[0] != ' ') {
      fg = ensureMinContrast(fg, bg);
    }
  }
  out.fg = fg;
  out.bg = bg;
  out.bold = raw.attrs.bold != 0;
  out.italic = raw.attrs.italic != 0;
  out.strike = raw.attrs.strike != 0;
  out.underline = static_cast<uint8_t>(raw.attrs.underline);
  out.reverse = rev;
  out.conceal = raw.attrs.conceal != 0;
  return true;
}

std::string TerminalBuffer::getSelectedTextUtf8() const {
  if (!hasSelection_) return {};
  TermPos a = selAnchor_;
  TermPos b = selActive_;
  if (b < a) std::swap(a, b);
  std::string out;
  for (int line = a.line; line <= b.line; ++line) {
    int cStart = 0, cEnd = 0;
    if (!getSelectedRangeOnLine(line, cStart, cEnd)) {
      if (line < b.line) out += "\r\n";
      continue;
    }
    std::string lineStr;
    for (int col = cStart; col < cEnd; ++col) {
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
    while (!lineStr.empty() && lineStr.back() == ' ') lineStr.pop_back();
    out += lineStr;
    if (line < b.line) {
      out += "\r\n";
    }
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
  if (self && self->onOutput_ && s && len > 0) self->onOutput_(s, len);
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
      }
      self->dirty_ = true;
      break;
    case VTERM_PROP_TITLE:
      self->syncTitleFromBuffer(val->string.str, val->string.len, val->string.initial, val->string.final);
      break;
    case VTERM_PROP_MOUSE:
      self->mouseMode_ = val->number;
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

int TerminalBuffer::cbBell(void*) {
  return 0;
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
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || !cells || cols <= 0) return 0;
  SbRow row;
  row.cells.assign(cells, cells + cols);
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
  auto* self = static_cast<TerminalBuffer*>(user);
  if (!self || self->scrollback_.empty() || !cells || cols <= 0) return 0;
  const SbRow& row = self->scrollback_.back();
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

} // namespace ldq::termui
