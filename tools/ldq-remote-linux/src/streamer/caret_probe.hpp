#pragma once

#include "protocol.hpp"

#include <cstdint>
#include <memory>
#include <string>

namespace ldq::linux_streamer {

struct CaretRect {
  int left = 0;
  int top = 0;
  int right = 0;
  int bottom = 0;
};

struct DesktopRect {
  int left = 0;
  int top = 0;
  int width = 0;
  int height = 0;
};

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
 * Mirrors Windows CaretValidityDebouncer (450ms hold, 4px jitter tolerance).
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
 * Retains the most recent authoritative exact caret on the same focused accessible
 * across brief blink/IME commit gaps so lower-priority box fallbacks do not jitter.
 */
class OsCaretHoldTracker {
 public:
  explicit OsCaretHoldTracker(int64_t hold_ms = 750) : hold_ms_(hold_ms) {}

  void record_os_caret(const std::string& node_key, const CaretFocusSample& sample, int64_t now_ms) {
    if (node_key.empty() || !sample.valid) {
      return;
    }
    node_key_ = node_key;
    sample_ = sample;
    last_seen_ms_ = now_ms;
  }

  bool try_hold_for_same_node(const std::string& active_node_key, int64_t now_ms, CaretFocusSample& out_sample) {
    if (!sample_.valid || node_key_.empty() || active_node_key != node_key_) {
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
    node_key_.clear();
    sample_ = CaretFocusSample{};
    last_seen_ms_ = 0;
  }

 private:
  int64_t hold_ms_ = 750;
  std::string node_key_;
  CaretFocusSample sample_{};
  int64_t last_seen_ms_ = 0;
};

struct HostImeStateSample {
  uint8_t mode = IME_MODE_UNKNOWN;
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

// Pure coordinate-mapping & validation helpers (shared with self-tests).
bool map_screen_rect_to_caret_sample(
    const CaretRect& screen_rc,
    const DesktopRect& desktop_rect,
    uint32_t stream_w,
    uint32_t stream_h,
    const char* source,
    CaretFocusSample& out_sample);

bool is_plausible_caret_rect(
    const CaretRect& rc,
    const CaretRect* opt_focused_rc,
    const DesktopRect& desktop_rect);

bool is_plausible_exact_caret_width(const CaretRect& rc);

CaretRect collapsed_char_edge_rect(const CaretRect& char_rc, bool leading_edge);

bool try_map_focused_input_box(
    const CaretRect& rc,
    bool is_input_role_or_editable,
    const DesktopRect& desktop_rect,
    uint32_t stream_w,
    uint32_t stream_h,
    CaretFocusSample& out_sample);

uint8_t classify_linux_ime_engine(int fcitx_state, const std::string& engine_name);
uint8_t resolve_ime_toggle_target_mode(uint8_t requested_mode, uint8_t current_mode);

/**
 * Probes active Linux text caret / focused input box (via AT-SPI2 over GDBus)
 * and host IME state (via Fcitx5 / IBus D-Bus).
 * Must be created, polled, and destroyed on the same background thread.
 */
class LinuxCaretProbeSession {
 public:
  LinuxCaretProbeSession();
  ~LinuxCaretProbeSession();

  LinuxCaretProbeSession(const LinuxCaretProbeSession&) = delete;
  LinuxCaretProbeSession& operator=(const LinuxCaretProbeSession&) = delete;

  CaretFocusSample probe(const DesktopRect& rect, uint32_t stream_w, uint32_t stream_h);
  HostImeStateSample probe_ime_state();
  bool toggle_ime_mode(uint8_t requested_mode);

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

int run_caret_probe_self_test();

}  // namespace ldq::linux_streamer
