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
};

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

void inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock = false,
    bool desired_numlock_on = false);
void inject_text_utf8(std::string_view text_utf8);
int run_text_input_self_test();
int run_caret_probe_self_test();
int run_touch_mapping_self_test();
INPUT build_absolute_mouse_move_input(const DesktopRect& rect, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
int run_mouse_move_coalesce_self_test();
int run_numlock_sync_self_test();
void inject_mouse_move(const DesktopRect& rect, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
void inject_mouse_button(const DesktopRect& rect, uint8_t button, bool is_down, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h);
void inject_mouse_scroll(int16_t dx, int16_t dy);
void inject_touch_frame(const DesktopRect& rect, const TouchContactEvent* contacts, size_t count, uint32_t stream_w, uint32_t stream_h);
void reset_touch_injection();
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
bool is_host_input_blocked();
int run_host_input_block_self_test();

bool is_windows_session_locked();
bool lock_windows_workstation();
void attempt_auto_unlock_with_password(std::string password_utf8, uint32_t initial_delay_ms = 150);

}  // namespace ldq
