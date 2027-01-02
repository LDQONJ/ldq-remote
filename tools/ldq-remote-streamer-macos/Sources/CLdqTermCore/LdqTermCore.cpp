#include "LdqTermCore.h"
#include "color_schemes.hpp"
#include "terminal_buffer.hpp"

#include <algorithm>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>

namespace {

using ldq::termui::ColorScheme;
using ldq::termui::RenderCell;
using ldq::termui::TerminalBuffer;
using ldq::termui::TermPos;

void fillCScheme(const ColorScheme& src, LdqTermColorScheme* dst) {
    if (!dst) return;
    dst->id = src.id;
    dst->name = src.name;
    dst->is_light = src.isLight;
    dst->bg = src.bg;
    dst->fg = src.fg;
    dst->cursor = src.cursor;
    dst->cursor_accent = src.cursorAccent;
    dst->strip_bg = src.stripBg;
    dst->tab_hover_bg = src.tabHoverBg;
    dst->text_primary = src.textPrimary;
    dst->text_muted = src.textMuted;
    for (size_t i = 0; i < 16; ++i) {
        dst->ansi[i] = src.ansi[i];
    }
}

ColorScheme fromCScheme(const LdqTermColorScheme& src) {
    ColorScheme dst{};
    dst.id = src.id ? src.id : "campbell";
    dst.name = src.name ? src.name : "Campbell";
    dst.isLight = src.is_light;
    dst.bg = src.bg;
    dst.fg = src.fg;
    dst.cursor = src.cursor;
    dst.cursorAccent = src.cursor_accent;
    dst.stripBg = src.strip_bg;
    dst.tabHoverBg = src.tab_hover_bg;
    dst.textPrimary = src.text_primary;
    dst.textMuted = src.text_muted;
    for (size_t i = 0; i < 16; ++i) {
        dst.ansi[i] = src.ansi[i];
    }
    return dst;
}

char* dupString(const std::string& s) {
    if (s.empty()) return nullptr;
    char* p = static_cast<char*>(std::malloc(s.size() + 1));
    if (!p) return nullptr;
    std::memcpy(p, s.data(), s.size());
    p[s.size()] = '\0';
    return p;
}

} // namespace

struct LdqTermBuffer {
    std::unique_ptr<TerminalBuffer> impl;
    LdqTermOutputCallback onOutput = nullptr;
    LdqTermTitleCallback onTitle = nullptr;
    LdqTermClipboardCallback onClipboard = nullptr;
    LdqTermNotificationCallback onNotification = nullptr;
    void* userData = nullptr;
    void* clipboardUserData = nullptr;
    void* notificationUserData = nullptr;
};

extern "C" {

int32_t ldq_term_scheme_count(void) {
    return static_cast<int32_t>(ldq::termui::allColorSchemes().size());
}

bool ldq_term_scheme_at(int32_t index, LdqTermColorScheme* out_scheme) {
    if (!out_scheme) return false;
    const auto& all = ldq::termui::allColorSchemes();
    if (index < 0 || static_cast<size_t>(index) >= all.size()) return false;
    fillCScheme(all[static_cast<size_t>(index)], out_scheme);
    return true;
}

bool ldq_term_scheme_find(const char* id, LdqTermColorScheme* out_scheme) {
    if (!id || !out_scheme) return false;
    const auto* hit = ldq::termui::findColorScheme(id);
    if (!hit) return false;
    fillCScheme(*hit, out_scheme);
    return true;
}

void ldq_term_scheme_resolve(const char* scheme_id,
                             const char* theme_override,
                             const char* app_theme,
                             LdqTermColorScheme* out_scheme) {
    if (!out_scheme) return;
    const auto& sc = ldq::termui::resolveColorScheme(
        scheme_id ? scheme_id : "auto",
        theme_override ? theme_override : "follow",
        app_theme ? app_theme : "dark"
    );
    fillCScheme(sc, out_scheme);
}

LdqTermBuffer* ldq_term_buffer_create(int32_t cols, int32_t rows, const char* scheme_id, bool fallback_light) {
    const auto& sc = ldq::termui::resolveColorScheme(
        scheme_id ? scheme_id : "auto",
        "follow",
        fallback_light ? "light" : "dark"
    );
    auto* wrap = new LdqTermBuffer();
    wrap->impl = std::make_unique<TerminalBuffer>(cols, rows, sc);
    wrap->impl->setOutputCallback([wrap](const char* data, size_t len) {
        if (wrap->onOutput && data && len > 0) {
            wrap->onOutput(data, len, wrap->userData);
        }
    });
    wrap->impl->setTitleCallback([wrap](const std::string& title) {
        if (wrap->onTitle) {
            wrap->onTitle(title.c_str(), wrap->userData);
        }
    });
    wrap->impl->setClipboardCallback([wrap](int mask, const std::string& utf8) {
        if (wrap->onClipboard && !utf8.empty()) {
            wrap->onClipboard(static_cast<int32_t>(mask), utf8.data(), utf8.size(), wrap->clipboardUserData);
        }
    });
    wrap->impl->setNotificationCallback([wrap](const ldq::termui::TermNotification& n) {
        if (wrap->onNotification) {
            wrap->onNotification(static_cast<int32_t>(n.kind), n.title.c_str(), n.body.c_str(), wrap->notificationUserData);
        }
    });
    return wrap;
}

void ldq_term_buffer_destroy(LdqTermBuffer* buf) {
    delete buf;
}

void ldq_term_buffer_set_callbacks(LdqTermBuffer* buf,
                                   LdqTermOutputCallback on_output,
                                   LdqTermTitleCallback on_title,
                                   void* user_data) {
    if (!buf) return;
    buf->onOutput = on_output;
    buf->onTitle = on_title;
    buf->userData = user_data;
}

void ldq_term_buffer_set_clipboard_callback(LdqTermBuffer* buf,
                                            LdqTermClipboardCallback on_clipboard,
                                            void* user_data) {
    if (!buf) return;
    buf->onClipboard = on_clipboard;
    buf->clipboardUserData = user_data;
}

void ldq_term_buffer_set_notification_callback(LdqTermBuffer* buf,
                                               LdqTermNotificationCallback on_notification,
                                               void* user_data) {
    if (!buf) return;
    buf->onNotification = on_notification;
    buf->notificationUserData = user_data;
}

void ldq_term_buffer_set_notifications_suppressed(LdqTermBuffer* buf, bool suppressed) {
    if (!buf || !buf->impl) return;
    buf->impl->setNotificationsSuppressed(suppressed);
}

void ldq_term_buffer_apply_scheme(LdqTermBuffer* buf, const LdqTermColorScheme* scheme) {
    if (!buf || !buf->impl || !scheme) return;
    buf->impl->applyColorScheme(fromCScheme(*scheme));
}

void ldq_term_buffer_set_contrast_boost(LdqTermBuffer* buf, int32_t mode) {
    if (!buf || !buf->impl) return;
    buf->impl->setContrastBoostMode(static_cast<int>(mode));
}

void ldq_term_buffer_write(LdqTermBuffer* buf, const void* data, size_t len) {
    if (!buf || !buf->impl || !data || len == 0) return;
    buf->impl->writeBytes(data, len);
}

void ldq_term_buffer_append_local_text(LdqTermBuffer* buf, const char* utf8_text) {
    if (!buf || !buf->impl || !utf8_text) return;
    buf->impl->appendLocalText(utf8_text);
}

void ldq_term_buffer_resize(LdqTermBuffer* buf, int32_t cols, int32_t rows) {
    if (!buf || !buf->impl) return;
    buf->impl->resize(cols, rows);
}

void ldq_term_buffer_send_unichar(LdqTermBuffer* buf, uint32_t codepoint, int32_t vterm_mod) {
    if (!buf || !buf->impl) return;
    buf->impl->sendUnichar(codepoint, vterm_mod);
}

void ldq_term_buffer_send_key(LdqTermBuffer* buf, int32_t vterm_key, int32_t vterm_mod) {
    if (!buf || !buf->impl) return;
    buf->impl->sendKey(vterm_key, vterm_mod);
}

void ldq_term_buffer_send_paste(LdqTermBuffer* buf, const char* utf8_text) {
    if (!buf || !buf->impl || !utf8_text) return;
    buf->impl->sendPaste(utf8_text);
}

void ldq_term_buffer_send_mouse_move(LdqTermBuffer* buf, int32_t row, int32_t col, int32_t vterm_mod) {
    if (!buf || !buf->impl) return;
    buf->impl->sendMouseMove(row, col, vterm_mod);
}

void ldq_term_buffer_send_mouse_button(LdqTermBuffer* buf, int32_t button, bool pressed, int32_t vterm_mod) {
    if (!buf || !buf->impl) return;
    buf->impl->sendMouseButton(button, pressed, vterm_mod);
}

void ldq_term_buffer_set_focus(LdqTermBuffer* buf, bool focused) {
    if (!buf || !buf->impl) return;
    buf->impl->setFocus(focused);
}

void ldq_term_buffer_get_state(const LdqTermBuffer* buf, LdqTermState* out_state) {
    if (!out_state) return;
    std::memset(out_state, 0, sizeof(*out_state));
    if (!buf || !buf->impl) return;
    VTermPos cp = buf->impl->cursorPos();
    out_state->cols = buf->impl->cols();
    out_state->rows = buf->impl->rows();
    out_state->scrollback_size = buf->impl->scrollbackSize();
    out_state->scroll_offset = buf->impl->scrollOffset();
    out_state->total_lines = buf->impl->totalLines();
    out_state->cursor_row = cp.row;
    out_state->cursor_col = cp.col;
    out_state->mouse_mode = buf->impl->mouseMode();
    out_state->alt_screen = buf->impl->altScreen();
    out_state->framed_mode = buf->impl->framedMode();
    out_state->win32_input_mode = buf->impl->win32InputMode();
    out_state->bracketed_paste = buf->impl->bracketedPaste();
    out_state->cursor_visible = buf->impl->cursorVisible();
    out_state->has_selection = buf->impl->hasSelection();
}

bool ldq_term_buffer_consume_dirty(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return false;
    return buf->impl->consumeDirty();
}

void ldq_term_buffer_mark_dirty(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return;
    buf->impl->markDirty();
}

void ldq_term_buffer_scroll_by(LdqTermBuffer* buf, int32_t delta_lines) {
    if (!buf || !buf->impl) return;
    buf->impl->scrollBy(delta_lines);
}

void ldq_term_buffer_scroll_to_offset(LdqTermBuffer* buf, int32_t offset) {
    if (!buf || !buf->impl) return;
    buf->impl->scrollToOffset(offset);
}

void ldq_term_buffer_scroll_to_bottom(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return;
    buf->impl->scrollToBottom();
}

void ldq_term_buffer_clear_selection(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return;
    buf->impl->clearSelection();
}

void ldq_term_buffer_start_selection(LdqTermBuffer* buf, LdqTermPos anchor) {
    if (!buf || !buf->impl) return;
    buf->impl->startSelection(TermPos{anchor.line, anchor.col});
}

void ldq_term_buffer_update_selection(LdqTermBuffer* buf, LdqTermPos active) {
    if (!buf || !buf->impl) return;
    buf->impl->updateSelection(TermPos{active.line, active.col});
}

void ldq_term_buffer_set_selection_range(LdqTermBuffer* buf, LdqTermPos anchor, LdqTermPos active) {
    if (!buf || !buf->impl) return;
    buf->impl->setSelectionRange(TermPos{anchor.line, anchor.col}, TermPos{active.line, active.col});
}

int32_t ldq_term_buffer_snap_selection_boundary(const LdqTermBuffer* buf, int32_t abs_line, float frac_col) {
    if (!buf || !buf->impl) return 0;
    return buf->impl->snapSelectionBoundary(abs_line, frac_col);
}

void ldq_term_buffer_select_word_at(LdqTermBuffer* buf, LdqTermPos pos) {
    if (!buf || !buf->impl) return;
    buf->impl->selectWordAt(TermPos{pos.line, pos.col});
}

void ldq_term_buffer_select_line_at(LdqTermBuffer* buf, int32_t abs_line) {
    if (!buf || !buf->impl) return;
    buf->impl->selectLineAt(abs_line);
}

bool ldq_term_buffer_get_word_range_at(const LdqTermBuffer* buf, LdqTermPos pos, LdqTermPos* out_start, LdqTermPos* out_end) {
    if (!buf || !buf->impl || !out_start || !out_end) return false;
    TermPos s{}, e{};
    if (!buf->impl->getWordRangeAt(TermPos{pos.line, pos.col}, s, e)) return false;
    *out_start = LdqTermPos{s.line, s.col};
    *out_end = LdqTermPos{e.line, e.col};
    return true;
}

bool ldq_term_buffer_get_logical_line_range_at(const LdqTermBuffer* buf, int32_t abs_line, LdqTermPos* out_start, LdqTermPos* out_end) {
    if (!buf || !buf->impl || !out_start || !out_end) return false;
    TermPos s{}, e{};
    if (!buf->impl->getLogicalLineRangeAt(abs_line, s, e)) return false;
    *out_start = LdqTermPos{s.line, s.col};
    *out_end = LdqTermPos{e.line, e.col};
    return true;
}

void ldq_term_buffer_select_all(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return;
    buf->impl->selectAll();
}

int32_t ldq_term_buffer_viewport_row_to_abs(const LdqTermBuffer* buf, int32_t view_row) {
    if (!buf || !buf->impl) return 0;
    return buf->impl->viewportRowToAbsLine(view_row);
}

LdqTermPos ldq_term_buffer_viewport_to_abs(const LdqTermBuffer* buf, int32_t view_row, int32_t col) {
    if (!buf || !buf->impl) return LdqTermPos{0, 0};
    TermPos p = buf->impl->viewportToAbs(view_row, col);
    return LdqTermPos{p.line, p.col};
}

char* ldq_term_buffer_copy_selected_text(const LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return nullptr;
    return dupString(buf->impl->getSelectedTextUtf8(false));
}

char* ldq_term_buffer_copy_selected_text_single_line(const LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return nullptr;
    return dupString(buf->impl->getSelectedTextUtf8(true));
}

char* ldq_term_buffer_copy_url_at_viewport(const LdqTermBuffer* buf, int32_t view_row, int32_t col) {
    if (!buf || !buf->impl) return nullptr;
    return dupString(buf->impl->urlAtViewportCell(view_row, col));
}

char* ldq_term_buffer_copy_url_span_at_viewport(const LdqTermBuffer* buf,
                                                int32_t view_row,
                                                int32_t col,
                                                int32_t* out_start_col,
                                                int32_t* out_end_col) {
    if (out_start_col) *out_start_col = 0;
    if (out_end_col) *out_end_col = 0;
    if (!buf || !buf->impl) return nullptr;
    std::string url;
    int sc = 0, ec = 0;
    if (!buf->impl->urlSpanAtViewportCell(view_row, col, url, sc, ec)) {
        return nullptr;
    }
    if (out_start_col) *out_start_col = sc;
    if (out_end_col) *out_end_col = ec;
    return dupString(url);
}

char* ldq_term_buffer_copy_last_title(const LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return nullptr;
    return dupString(buf->impl->lastTitle());
}

void ldq_term_free_string(char* str) {
    std::free(str);
}

int32_t ldq_term_buffer_get_viewport_row(const LdqTermBuffer* buf,
                                         int32_t view_row,
                                         LdqTermCell* out_cells,
                                         int32_t max_cols) {
    if (!buf || !buf->impl || !out_cells || max_cols <= 0) return 0;
    int count = std::min(buf->impl->cols(), static_cast<int>(max_cols));
    RenderCell rc{};
    for (int col = 0; col < count; ++col) {
        LdqTermCell& dst = out_cells[col];
        if (!buf->impl->getViewportCell(view_row, col, rc)) {
            std::memset(&dst, 0, sizeof(dst));
            dst.width = 1;
            continue;
        }
        int copyN = std::min<int>(rc.charCount, LDQ_TERM_MAX_CHARS_PER_CELL);
        for (int k = 0; k < LDQ_TERM_MAX_CHARS_PER_CELL; ++k) {
            dst.chars[k] = (k < copyN) ? rc.chars[k] : 0;
        }
        dst.char_count = static_cast<uint8_t>(copyN);
        dst.width = rc.width;
        dst.underline = rc.underline;
        uint8_t flags = 0;
        if (rc.bold) flags |= 0x01;
        if (rc.italic) flags |= 0x02;
        if (rc.strike) flags |= 0x04;
        if (rc.reverse) flags |= 0x08;
        if (rc.conceal) flags |= 0x10;
        if (rc.selected) flags |= 0x20;
        dst.flags = flags;
        dst.fg = rc.fg;
        dst.bg = rc.bg;
    }
    return count;
}

char* ldq_term_buffer_copy_ghost_suggestion(const LdqTermBuffer* buf, LdqTermGhostMeta* out_meta) {
    if (out_meta) {
        out_meta->active = false;
        out_meta->row = 0;
        out_meta->col = 0;
        out_meta->cursor_at_end = false;
    }
    if (!buf || !buf->impl || !buf->impl->canRenderGhost()) return nullptr;
    const ldq::termui::TermGhostSuggestion& g = buf->impl->ghostSuggestion();
    if (!g.active || g.suffix.empty()) return nullptr;
    if (out_meta) {
        out_meta->active = true;
        out_meta->row = g.row;
        out_meta->col = g.col;
        out_meta->cursor_at_end = g.cursorAtEnd;
    }
    return dupString(g.suffix);
}

void ldq_term_buffer_clear_ghost_suggestion(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return;
    buf->impl->clearGhostSuggestion();
}

bool ldq_term_buffer_can_accept_ghost(const LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return false;
    return buf->impl->canAcceptGhostAtCursor();
}

char* ldq_term_buffer_consume_ghost_all(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return nullptr;
    std::string s = buf->impl->consumeGhostAll();
    return s.empty() ? nullptr : dupString(s);
}

char* ldq_term_buffer_consume_ghost_next_word(LdqTermBuffer* buf) {
    if (!buf || !buf->impl) return nullptr;
    std::string s = buf->impl->consumeGhostNextWord();
    return s.empty() ? nullptr : dupString(s);
}

void ldq_term_buffer_on_local_typed_char(LdqTermBuffer* buf, uint32_t codepoint) {
    if (!buf || !buf->impl) return;
    buf->impl->onLocalTypedChar(codepoint);
}

int32_t ldq_term_codepoint_display_width(uint32_t codepoint) {
    return TerminalBuffer::codepointDisplayWidth(codepoint);
}

} // extern "C"
