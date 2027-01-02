#ifndef LDQ_TERM_CORE_H
#define LDQ_TERM_CORE_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define LDQ_TERM_MAX_CHARS_PER_CELL 6
#define LDQ_TERM_WIDE_TAIL_SENTINEL 0xFFFFFFFFu

/* Key modifiers matching libvterm VTermModifier */
#define LDQ_TERM_MOD_NONE  0x00
#define LDQ_TERM_MOD_SHIFT 0x01
#define LDQ_TERM_MOD_ALT   0x02
#define LDQ_TERM_MOD_CTRL  0x04

/* Key codes matching libvterm VTermKey */
#define LDQ_TERM_KEY_NONE      0
#define LDQ_TERM_KEY_ENTER     1
#define LDQ_TERM_KEY_TAB       2
#define LDQ_TERM_KEY_BACKSPACE 3
#define LDQ_TERM_KEY_ESCAPE    4
#define LDQ_TERM_KEY_UP        5
#define LDQ_TERM_KEY_DOWN      6
#define LDQ_TERM_KEY_LEFT      7
#define LDQ_TERM_KEY_RIGHT     8
#define LDQ_TERM_KEY_INS       9
#define LDQ_TERM_KEY_DEL       10
#define LDQ_TERM_KEY_HOME      11
#define LDQ_TERM_KEY_END       12
#define LDQ_TERM_KEY_PAGEUP    13
#define LDQ_TERM_KEY_PAGEDOWN  14
#define LDQ_TERM_KEY_FUNC_0    256

/* Mouse modes matching libvterm VTERM_PROP_MOUSE_* */
#define LDQ_TERM_MOUSE_NONE  0
#define LDQ_TERM_MOUSE_CLICK 1
#define LDQ_TERM_MOUSE_DRAG  2
#define LDQ_TERM_MOUSE_MOVE  3

/* Selection masks matching libvterm VTermSelectionMask */
#define LDQ_TERM_SELECTION_CLIPBOARD (1 << 0)
#define LDQ_TERM_SELECTION_PRIMARY   (1 << 1)
#define LDQ_TERM_SELECTION_SECONDARY (1 << 2)
#define LDQ_TERM_SELECTION_SELECT    (1 << 3)

/* Notification kinds matching TermNotificationKind */
#define LDQ_TERM_NOTIFY_BELL   0
#define LDQ_TERM_NOTIFY_OSC9   1
#define LDQ_TERM_NOTIFY_OSC99  2
#define LDQ_TERM_NOTIFY_OSC777 3

typedef struct LdqTermColorScheme {
    const char* id;
    const char* name;
    bool is_light;
    uint32_t bg;
    uint32_t fg;
    uint32_t cursor;
    uint32_t cursor_accent;
    uint32_t strip_bg;
    uint32_t tab_hover_bg;
    uint32_t text_primary;
    uint32_t text_muted;
    uint32_t ansi[16];
} LdqTermColorScheme;

typedef struct LdqTermCell {
    uint32_t chars[LDQ_TERM_MAX_CHARS_PER_CELL];
    uint8_t char_count;
    uint8_t width;
    uint8_t underline;
    uint8_t flags; /* bit0=bold, bit1=italic, bit2=strike, bit3=reverse, bit4=conceal, bit5=selected */
    uint32_t fg;
    uint32_t bg;
} LdqTermCell;

typedef struct LdqTermState {
    int32_t cols;
    int32_t rows;
    int32_t scrollback_size;
    int32_t scroll_offset;
    int32_t total_lines;
    int32_t cursor_row;
    int32_t cursor_col;
    int32_t mouse_mode;
    bool alt_screen;
    bool framed_mode;
    bool win32_input_mode;
    bool bracketed_paste;
    bool cursor_visible;
    bool has_selection;
} LdqTermState;

typedef struct LdqTermPos {
    int32_t line;
    int32_t col;
} LdqTermPos;

typedef struct LdqTermBuffer LdqTermBuffer;

typedef void (*LdqTermOutputCallback)(const char* data, size_t len, void* user_data);
typedef void (*LdqTermTitleCallback)(const char* utf8_title, void* user_data);
typedef void (*LdqTermClipboardCallback)(int32_t selection_mask, const char* utf8_text, size_t len, void* user_data);
typedef void (*LdqTermNotificationCallback)(int32_t kind, const char* utf8_title, const char* utf8_body, void* user_data);

/* Color scheme registry */
int32_t ldq_term_scheme_count(void);
bool ldq_term_scheme_at(int32_t index, LdqTermColorScheme* out_scheme);
bool ldq_term_scheme_find(const char* id, LdqTermColorScheme* out_scheme);
void ldq_term_scheme_resolve(const char* scheme_id,
                             const char* theme_override,
                             const char* app_theme,
                             LdqTermColorScheme* out_scheme);

/* Terminal buffer lifecycle & I/O */
LdqTermBuffer* ldq_term_buffer_create(int32_t cols, int32_t rows, const char* scheme_id, bool fallback_light);
void ldq_term_buffer_destroy(LdqTermBuffer* buf);

void ldq_term_buffer_set_callbacks(LdqTermBuffer* buf,
                                   LdqTermOutputCallback on_output,
                                   LdqTermTitleCallback on_title,
                                   void* user_data);

void ldq_term_buffer_set_clipboard_callback(LdqTermBuffer* buf,
                                            LdqTermClipboardCallback on_clipboard,
                                            void* user_data);

void ldq_term_buffer_set_notification_callback(LdqTermBuffer* buf,
                                               LdqTermNotificationCallback on_notification,
                                               void* user_data);

void ldq_term_buffer_set_notifications_suppressed(LdqTermBuffer* buf, bool suppressed);

void ldq_term_buffer_apply_scheme(LdqTermBuffer* buf, const LdqTermColorScheme* scheme);
void ldq_term_buffer_set_contrast_boost(LdqTermBuffer* buf, int32_t mode);
void ldq_term_buffer_write(LdqTermBuffer* buf, const void* data, size_t len);
void ldq_term_buffer_append_local_text(LdqTermBuffer* buf, const char* utf8_text);
void ldq_term_buffer_resize(LdqTermBuffer* buf, int32_t cols, int32_t rows);

/* Encoding helpers */
void ldq_term_buffer_send_unichar(LdqTermBuffer* buf, uint32_t codepoint, int32_t vterm_mod);
void ldq_term_buffer_send_key(LdqTermBuffer* buf, int32_t vterm_key, int32_t vterm_mod);
void ldq_term_buffer_send_paste(LdqTermBuffer* buf, const char* utf8_text);
void ldq_term_buffer_send_mouse_move(LdqTermBuffer* buf, int32_t row, int32_t col, int32_t vterm_mod);
void ldq_term_buffer_send_mouse_button(LdqTermBuffer* buf, int32_t button, bool pressed, int32_t vterm_mod);
void ldq_term_buffer_set_focus(LdqTermBuffer* buf, bool focused);

/* State & scrolling */
void ldq_term_buffer_get_state(const LdqTermBuffer* buf, LdqTermState* out_state);
bool ldq_term_buffer_consume_dirty(LdqTermBuffer* buf);
void ldq_term_buffer_mark_dirty(LdqTermBuffer* buf);
void ldq_term_buffer_scroll_by(LdqTermBuffer* buf, int32_t delta_lines);
void ldq_term_buffer_scroll_to_offset(LdqTermBuffer* buf, int32_t offset);
void ldq_term_buffer_scroll_to_bottom(LdqTermBuffer* buf);

/* Selection & URL inspection */
void ldq_term_buffer_clear_selection(LdqTermBuffer* buf);
void ldq_term_buffer_start_selection(LdqTermBuffer* buf, LdqTermPos anchor);
void ldq_term_buffer_update_selection(LdqTermBuffer* buf, LdqTermPos active);
void ldq_term_buffer_set_selection_range(LdqTermBuffer* buf, LdqTermPos anchor, LdqTermPos active);
int32_t ldq_term_buffer_snap_selection_boundary(const LdqTermBuffer* buf, int32_t abs_line, float frac_col);
void ldq_term_buffer_select_word_at(LdqTermBuffer* buf, LdqTermPos pos);
void ldq_term_buffer_select_line_at(LdqTermBuffer* buf, int32_t abs_line);
bool ldq_term_buffer_get_word_range_at(const LdqTermBuffer* buf, LdqTermPos pos, LdqTermPos* out_start, LdqTermPos* out_end);
bool ldq_term_buffer_get_logical_line_range_at(const LdqTermBuffer* buf, int32_t abs_line, LdqTermPos* out_start, LdqTermPos* out_end);
void ldq_term_buffer_select_all(LdqTermBuffer* buf);
int32_t ldq_term_buffer_viewport_row_to_abs(const LdqTermBuffer* buf, int32_t view_row);
LdqTermPos ldq_term_buffer_viewport_to_abs(const LdqTermBuffer* buf, int32_t view_row, int32_t col);

/* Returns malloc'd UTF-8 C string; caller must free with ldq_term_free_string. */
char* ldq_term_buffer_copy_selected_text(const LdqTermBuffer* buf);
char* ldq_term_buffer_copy_selected_text_single_line(const LdqTermBuffer* buf);
char* ldq_term_buffer_copy_url_at_viewport(const LdqTermBuffer* buf, int32_t view_row, int32_t col);
char* ldq_term_buffer_copy_url_span_at_viewport(const LdqTermBuffer* buf,
                                                int32_t view_row,
                                                int32_t col,
                                                int32_t* out_start_col,
                                                int32_t* out_end_col);
char* ldq_term_buffer_copy_last_title(const LdqTermBuffer* buf);
void ldq_term_free_string(char* str);

/* Copies up to max_cols cells of viewport row `view_row`; returns number of cells written. */
int32_t ldq_term_buffer_get_viewport_row(const LdqTermBuffer* buf,
                                         int32_t view_row,
                                         LdqTermCell* out_cells,
                                         int32_t max_cols);

/* Inline ghost command suggestion (populated via private OSC 7771) */
typedef struct {
    bool active;
    int32_t row;
    int32_t col;
    bool cursor_at_end;
} LdqTermGhostMeta;

/* Fills out_meta and returns malloc'd UTF-8 suffix (or NULL if inactive). Caller frees via ldq_term_free_string. */
char* ldq_term_buffer_copy_ghost_suggestion(const LdqTermBuffer* buf, LdqTermGhostMeta* out_meta);
void ldq_term_buffer_clear_ghost_suggestion(LdqTermBuffer* buf);
bool ldq_term_buffer_can_accept_ghost(const LdqTermBuffer* buf);
char* ldq_term_buffer_consume_ghost_all(LdqTermBuffer* buf);
char* ldq_term_buffer_consume_ghost_next_word(LdqTermBuffer* buf);
void ldq_term_buffer_on_local_typed_char(LdqTermBuffer* buf, uint32_t codepoint);
int32_t ldq_term_codepoint_display_width(uint32_t codepoint);

#ifdef __cplusplus
}
#endif

#endif /* LDQ_TERM_CORE_H */
