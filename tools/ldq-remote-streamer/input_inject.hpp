#pragma once

#include "dxgi_capture.hpp"
#include <windows.h>
#include <cstdint>
#include <string>
#include <string_view>

namespace ldq {

struct CaretFocusSample {
  bool valid = false;
  uint16_t x = 0;
  uint16_t y = 0;
  uint16_t height = 0;
  const char* source = "none";
  uint16_t raw_width = 0;
};

/**
 * Suppresses brief valid->invalid probe glitches (e.g. Electron/IME commit transitions)
 * so remote viewports do not drop down and snap back up while typing.
 */
class CaretValidityDebouncer {
 public:
  explicit CaretValidityDebouncer(int64_t invalid_hold_ms = 450)
      : invalid_hold_ms_(invalid_hold_ms) {}

  bool filter(const CaretFocusSample& sample, int64_t now_ms, CaretFocusSample& out_emit) {
    auto diff_over = [](uint16_t a, uint16_t b) {
      return (a > b ? a - b : b - a) > 4;
    };
    if (sample.valid) {
      invalid_pending_ = false;
      invalid_since_ms_ = 0;
      const bool changed = !has_sent_ ||
                           !last_sent_.valid ||
                           diff_over(sample.x, last_sent_.x) ||
                           diff_over(sample.y, last_sent_.y) ||
                           diff_over(sample.height, last_sent_.height);
      if (!changed) {
        return false;
      }
      has_sent_ = true;
      last_sent_ = sample;
      out_emit = sample;
      return true;
    }

    if (!has_sent_) {
      has_sent_ = true;
      last_sent_ = sample;
      out_emit = sample;
      return true;
    }
    if (!last_sent_.valid) {
      return false;
    }
    if (!invalid_pending_) {
      invalid_pending_ = true;
      invalid_since_ms_ = now_ms;
      return false;
    }
    const int64_t elapsed_ms = now_ms - invalid_since_ms_;
    if (elapsed_ms >= 0 && elapsed_ms < invalid_hold_ms_) {
      return false;
    }
    invalid_pending_ = false;
    invalid_since_ms_ = 0;
    last_sent_ = sample;
    out_emit = sample;
    return true;
  }

 private:
  int64_t invalid_hold_ms_ = 450;
  bool has_sent_ = false;
  CaretFocusSample last_sent_{};
  bool invalid_pending_ = false;
  int64_t invalid_since_ms_ = 0;
};

/**
 * Retains the most recent authoritative OS caret (Win32 GTI or MSAA OBJID_CARET) on the same
 * focused HWND across brief blink-off (~530ms) and IME commit redraw (~50-150ms) gaps so
 * lower-priority UIA line-expansion heuristics cannot transiently yank the caret elsewhere.
 */
class OsCaretHoldTracker {
 public:
  explicit OsCaretHoldTracker(int64_t hold_ms = 750) : hold_ms_(hold_ms) {}

  void record_os_caret(HWND hwnd, const CaretFocusSample& sample, int64_t now_ms) {
    if (!hwnd || !sample.valid) {
      return;
    }
    hwnd_ = hwnd;
    sample_ = sample;
    last_seen_ms_ = now_ms;
  }

  bool try_hold_for_same_hwnd(HWND active_hwnd, int64_t now_ms, CaretFocusSample& out_sample) {
    if (!sample_.valid || !hwnd_ || active_hwnd != hwnd_) {
      clear();
      return false;
    }
    const int64_t elapsed_ms = now_ms - last_seen_ms_;
    if (elapsed_ms < 0 || elapsed_ms >= hold_ms_) {
      clear();
      return false;
    }
    out_sample = sample_;
    out_sample.source = "os-caret-hold";
    return true;
  }

  void clear() {
    hwnd_ = nullptr;
    sample_ = CaretFocusSample{};
    last_seen_ms_ = 0;
  }

 private:
  int64_t hold_ms_ = 750;
  HWND hwnd_ = nullptr;
  CaretFocusSample sample_{};
  int64_t last_seen_ms_ = 0;
};

struct HostImeStateSample {
  uint8_t mode = 0; // IME_MODE_UNKNOWN / ENGLISH / CHINESE
  bool caps_lock = false;
  bool conversion_open = false;

  bool operator==(const HostImeStateSample& other) const {
    return mode == other.mode &&
           caps_lock == other.caps_lock &&
           conversion_open == other.conversion_open;
  }
  bool operator!=(const HostImeStateSample& other) const {
    return !(*this == other);
  }
};

uint8_t classify_windows_ime_mode(
    uint16_t primary_lang,
    bool is_ime_hkl,
    bool has_open_status,
    bool open_status,
    bool has_conv_mode,
    DWORD conv_mode,
    bool caps_lock);

uint8_t resolve_ime_toggle_target_mode(uint8_t requested_mode, uint8_t current_mode);

/**
 * Probes the active Windows text caret / focused input box in stream coordinates.
 * Must be created and destroyed on the same COM-initialized background thread.
 */
class CaretProbeSession {
 public:
  CaretProbeSession();
  ~CaretProbeSession();
  CaretProbeSession(const CaretProbeSession&) = delete;
  CaretProbeSession& operator=(const CaretProbeSession&) = delete;

  CaretFocusSample probe(const DesktopRect& rect, uint32_t stream_w, uint32_t stream_h);
  HostImeStateSample probe_ime_state();
  void toggle_ime_mode(uint8_t requested_mode);

 private:
  struct Impl;
  Impl* impl_ = nullptr;
};

struct TouchContactEvent {
  uint8_t id = 0;
  uint8_t phase = 0; // TOUCH_PHASE_DOWN/MOVE/UP/CANCEL
  uint16_t x = 0;
  uint16_t y = 0;
};

struct PenInputEvent {
  uint8_t phase = 0; // PEN_PHASE_HOVER/DOWN/MOVE/UP/HOVER_EXIT/CANCEL
  uint8_t flags = 0; // PEN_WIRE_FLAG_*
  uint16_t x = 0;
  uint16_t y = 0;
  uint16_t pressure = 0; // 0..1024
  int8_t tilt_x = 0;     // -90..90 degrees
  int8_t tilt_y = 0;     // -90..90 degrees
  uint16_t rotation = 0; // 0..359 degrees
  uint32_t event_time_ms = 0;
  bool has_event_time = false;
};

void inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock = false,
    bool desired_numlock_on = false);
void track_remote_key_scancode(uint16_t scancode, bool is_down, bool extended);
void release_remote_held_modifiers();
int run_remote_modifier_cleanup_self_test();
void inject_text_utf8(std::string_view text_utf8);
int run_text_input_self_test();
int run_caret_probe_self_test();
int run_touch_mapping_self_test();
int run_pen_mapping_self_test();
INPUT build_absolute_mouse_move_input(const DesktopRect& rect, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
int run_mouse_move_coalesce_self_test();
int run_numlock_sync_self_test();
void inject_mouse_move(const DesktopRect& rect, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
void inject_mouse_button(const DesktopRect& rect, uint8_t button, bool is_down, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
void inject_mouse_scroll(int16_t dx, int16_t dy);
bool should_defer_cursor_probe_for_mouse_activity(
    int64_t now_ms,
    int64_t last_btn_ms,
    POINT btn_pt,
    POINT cur_pt,
    DWORD dblclk_time_ms,
    int dblclk_cx,
    int dblclk_cy);
bool should_defer_thread_input_cursor_probe(POINT cur_pt);
void inject_touch_frame(const DesktopRect& rect, const TouchContactEvent* contacts, size_t count, uint32_t stream_w, uint32_t stream_h);
bool has_active_touch_contacts();
bool is_touch_cursor_suppressed();
void tick_touch_keepalive();
void reset_touch_injection();
void inject_pen_event(const DesktopRect& rect, const PenInputEvent& ev, uint32_t stream_w, uint32_t stream_h);
bool has_active_pen_state();
void tick_pen_keepalive();
void reset_pen_injection();
void inject_special_action(uint8_t action);

constexpr ULONG_PTR kLdqRemoteInputExtraInfo = static_cast<ULONG_PTR>(0x4C445152UL);

struct HostInputBlockFilterState {
  bool swallowed_vks[256]{};
  uint8_t swallowed_mouse_mask = 0;

  void reset() {
    for (bool& v : swallowed_vks) v = false;
    swallowed_mouse_mask = 0;
  }
};

bool should_block_host_key(HostInputBlockFilterState& state, WPARAM wParam, const KBDLLHOOKSTRUCT& kb);
bool should_block_host_mouse(HostInputBlockFilterState& state, WPARAM wParam, const MSLLHOOKSTRUCT& ms);
bool set_host_input_blocked(bool blocked);
bool set_host_cursor_confine(bool enabled, const RECT& rect);
bool is_host_input_blocked();
int run_host_input_block_self_test();

bool is_windows_session_locked();
bool lock_windows_workstation();
void attempt_auto_unlock_with_password(std::string password_utf8, uint32_t initial_delay_ms = 150);

}  // namespace ldq
