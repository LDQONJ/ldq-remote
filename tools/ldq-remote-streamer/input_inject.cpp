#include "input_inject.hpp"
#include "protocol.hpp"

#include <windows.h>
#include <imm.h>
#include <mmsystem.h>
#include <objbase.h>
#include <oleauto.h>
#include <oleacc.h>
#include <wtsapi32.h>
#include <UIAutomation.h>
#include <wrl/client.h>
#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cwchar>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#pragma comment(lib, "wtsapi32.lib")
#pragma comment(lib, "imm32.lib")

namespace ldq {

namespace {

UINT send_tagged_input(UINT count, INPUT* inputs) {
  if (!inputs || count == 0) return 0;
  for (UINT i = 0; i < count; ++i) {
    if (inputs[i].type == INPUT_KEYBOARD) {
      inputs[i].ki.dwExtraInfo = kLdqRemoteInputExtraInfo;
    } else if (inputs[i].type == INPUT_MOUSE) {
      inputs[i].mi.dwExtraInfo = kLdqRemoteInputExtraInfo;
    }
  }
  return ::SendInput(count, inputs, sizeof(INPUT));
}

HostInputBlockFilterState g_hook_filter_state{};
std::atomic<bool> g_block_all_input{false};
std::mutex g_confine_mu;
bool g_confine_enabled = false;
RECT g_confine_rect{};

LRESULT CALLBACK ll_keyboard_proc(int nCode, WPARAM wParam, LPARAM lParam) {
  if (nCode == HC_ACTION && lParam != 0 && g_block_all_input.load()) {
    const auto* kb = reinterpret_cast<const KBDLLHOOKSTRUCT*>(lParam);
    if (should_block_host_key(g_hook_filter_state, wParam, *kb)) {
      return 1;
    }
  }
  return ::CallNextHookEx(nullptr, nCode, wParam, lParam);
}

LRESULT CALLBACK ll_mouse_proc(int nCode, WPARAM wParam, LPARAM lParam) {
  if (nCode == HC_ACTION && lParam != 0) {
    const auto* ms = reinterpret_cast<const MSLLHOOKSTRUCT*>(lParam);
    if (g_block_all_input.load() && should_block_host_mouse(g_hook_filter_state, wParam, *ms)) {
      return 1;
    }
    constexpr DWORD kInjectedMouseFlags = LLMHF_INJECTED | 0x02U;
    if (ms->dwExtraInfo != kLdqRemoteInputExtraInfo && (ms->flags & kInjectedMouseFlags) == 0) {
      bool confine = false;
      RECT rc{};
      {
        std::lock_guard<std::mutex> lk(g_confine_mu);
        confine = g_confine_enabled;
        rc = g_confine_rect;
      }
      if (confine && rc.right > rc.left && rc.bottom > rc.top) {
        const LONG cx = std::clamp<LONG>(ms->pt.x, rc.left, rc.right - 1);
        const LONG cy = std::clamp<LONG>(ms->pt.y, rc.top, rc.bottom - 1);
        if (cx != ms->pt.x || cy != ms->pt.y) {
          ::SetCursorPos(cx, cy);
          if (wParam == WM_MOUSEMOVE) {
            return 1;
          }
        }
      }
    }
  }
  return ::CallNextHookEx(nullptr, nCode, wParam, lParam);
}

uint8_t host_mouse_button_bit(WPARAM wParam, DWORD mouseData) {
  switch (wParam) {
    case WM_LBUTTONDOWN:
    case WM_LBUTTONUP:
      return 0x01;
    case WM_RBUTTONDOWN:
    case WM_RBUTTONUP:
      return 0x02;
    case WM_MBUTTONDOWN:
    case WM_MBUTTONUP:
      return 0x04;
    case WM_XBUTTONDOWN:
    case WM_XBUTTONUP: {
      const WORD xbtn = HIWORD(mouseData);
      if (xbtn == XBUTTON1) return 0x08;
      if (xbtn == XBUTTON2) return 0x10;
      return 0x20;
    }
    default:
      return 0;
  }
}

class HostInputBlocker {
 public:
  bool set_blocked(bool blocked) {
    bool need_hook = false;
    {
      std::lock_guard<std::mutex> lk(g_confine_mu);
      g_block_all_input.store(blocked);
      need_hook = blocked || g_confine_enabled;
    }
    return set_hook_installed(need_hook);
  }

  bool set_confine(bool enabled, const RECT& rect) {
    bool need_hook = false;
    {
      std::lock_guard<std::mutex> lk(g_confine_mu);
      g_confine_enabled = enabled && (rect.right > rect.left) && (rect.bottom > rect.top);
      g_confine_rect = g_confine_enabled ? rect : RECT{};
      need_hook = g_block_all_input.load() || g_confine_enabled;
    }
    return set_hook_installed(need_hook);
  }

  bool set_hook_installed(bool installed) {
    if (!installed) {
      std::thread t;
      DWORD tid = 0;
      {
        std::lock_guard<std::mutex> lk(mu_);
        tid = thread_id_;
        stop_requested_.store(true);
        if (tid != 0) {
          ::PostThreadMessageW(tid, WM_QUIT, 0, 0);
        }
        if (hook_thread_.joinable()) {
          t = std::move(hook_thread_);
        }
      }
      if (t.joinable()) {
        t.join();
      }
      return false;
    }

    std::lock_guard<std::mutex> lk(mu_);
    if (hooked_.load() && hook_thread_.joinable()) {
      return true;
    }
    if (hook_thread_.joinable()) {
      hook_thread_.join();
    }

    HANDLE ready_ev = ::CreateEventW(nullptr, TRUE, FALSE, nullptr);
    if (!ready_ev) {
      return false;
    }
    stop_requested_.store(false);
    hooked_.store(false);
    thread_id_ = 0;

    hook_thread_ = std::thread([this, ready_ev]() {
      HDESK desk = ::OpenDesktopW(
          L"Default",
          0,
          FALSE,
          DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_HOOKCONTROL);
      if (!desk) {
        desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
      }
      if (desk) {
        ::SetThreadDesktop(desk);
      }

      MSG msg{};
      ::PeekMessageW(&msg, nullptr, WM_USER, WM_USER, PM_NOREMOVE);
      g_hook_filter_state.reset();

      HMODULE mod = ::GetModuleHandleW(nullptr);
      HHOOK kbd_hook = ::SetWindowsHookExW(WH_KEYBOARD_LL, ll_keyboard_proc, mod, 0);
      HHOOK mouse_hook = ::SetWindowsHookExW(WH_MOUSE_LL, ll_mouse_proc, mod, 0);
      const bool ok = (kbd_hook != nullptr && mouse_hook != nullptr);
      if (ok) {
        thread_id_ = ::GetCurrentThreadId();
        hooked_.store(true);
      }
      ::SetEvent(ready_ev);

      if (ok && !stop_requested_.load()) {
        while (!stop_requested_.load() && ::GetMessageW(&msg, nullptr, 0, 0) > 0) {
          ::DispatchMessageW(&msg);
        }
      }

      hooked_.store(false);
      thread_id_ = 0;
      g_hook_filter_state.reset();
      if (kbd_hook) ::UnhookWindowsHookEx(kbd_hook);
      if (mouse_hook) ::UnhookWindowsHookEx(mouse_hook);
      if (desk) ::CloseDesktop(desk);
    });

    ::WaitForSingleObject(ready_ev, 2000);
    ::CloseHandle(ready_ev);
    const bool active = hooked_.load();
    if (!active && hook_thread_.joinable()) {
      hook_thread_.join();
    }
    return active;
  }

  bool is_hooked() const {
    return hooked_.load();
  }

 private:
  std::mutex mu_;
  std::thread hook_thread_;
  std::atomic<bool> hooked_{false};
  std::atomic<bool> stop_requested_{false};
  std::atomic<DWORD> thread_id_{0};
};

HostInputBlocker g_host_input_blocker;

std::wstring query_desktop_name(HDESK desk) {
  if (!desk) return {};
  wchar_t buf[128]{};
  DWORD needed = 0;
  if (::GetUserObjectInformationW(desk, UOI_NAME, buf, sizeof(buf), &needed)) {
    return std::wstring(buf);
  }
  return {};
}

void ensure_input_desktop() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, MAXIMUM_ALLOWED);
  }
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, GENERIC_ALL);
  }
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, DESKTOP_WRITEOBJECTS | DESKTOP_READOBJECTS | DESKTOP_SWITCHDESKTOP);
  }
  if (desk) {
    std::wstring cur_name = query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
    std::wstring dst_name = query_desktop_name(desk);
    if (cur_name.empty() || dst_name.empty() || _wcsicmp(cur_name.c_str(), dst_name.c_str()) != 0) {
      ::SetThreadDesktop(desk);
    }
    ::CloseDesktop(desk);
  }
}

void map_to_virtual_desktop(
    const DesktopRect& rect,
    uint16_t x,
    uint16_t y,
    uint32_t stream_w,
    uint32_t stream_h,
    LONG& out_vx,
    LONG& out_vy) {
  int vx_origin = ::GetSystemMetrics(SM_XVIRTUALSCREEN);
  int vy_origin = ::GetSystemMetrics(SM_YVIRTUALSCREEN);
  int vx_width = std::max(1, ::GetSystemMetrics(SM_CXVIRTUALSCREEN));
  int vy_height = std::max(1, ::GetSystemMetrics(SM_CYVIRTUALSCREEN));

  double px = rect.left + (static_cast<double>(x) / std::max<uint32_t>(1, stream_w)) * rect.width;
  double py = rect.top + (static_cast<double>(y) / std::max<uint32_t>(1, stream_h)) * rect.height;

  double norm_x = ((px - vx_origin) * 65535.0) / std::max(1, vx_width - 1);
  double norm_y = ((py - vy_origin) * 65535.0) / std::max(1, vy_height - 1);

  out_vx = static_cast<LONG>(std::clamp(norm_x + 0.5, 0.0, 65535.0));
  out_vy = static_cast<LONG>(std::clamp(norm_y + 0.5, 0.0, 65535.0));
}

void map_stream_point_to_screen_pixel(
    const DesktopRect& rect,
    uint16_t x,
    uint16_t y,
    uint32_t stream_w,
    uint32_t stream_h,
    LONG& out_px,
    LONG& out_py) {
  const uint32_t sw = std::max<uint32_t>(1, stream_w);
  const uint32_t sh = std::max<uint32_t>(1, stream_h);
  const double cx = std::clamp<double>(static_cast<double>(x), 0.0, static_cast<double>(sw));
  const double cy = std::clamp<double>(static_cast<double>(y), 0.0, static_cast<double>(sh));
  const int rw = std::max(1, rect.width);
  const int rh = std::max(1, rect.height);
  const double px = static_cast<double>(rect.left) + (cx / static_cast<double>(sw)) * static_cast<double>(rw);
  const double py = static_cast<double>(rect.top) + (cy / static_cast<double>(sh)) * static_cast<double>(rh);
  out_px = std::clamp<LONG>(static_cast<LONG>(std::llround(px)), rect.left, rect.left + rw - 1);
  out_py = std::clamp<LONG>(static_cast<LONG>(std::llround(py)), rect.top, rect.top + rh - 1);
}

constexpr size_t kMaxTouchSlots = 10;

struct ActiveTouchSlot {
  bool active = false;
  uint8_t remote_id = 0;
  LONG px = 0;
  LONG py = 0;
};

struct TouchInjectionState {
  std::mutex mu;
  std::atomic<bool> has_active_slots{false};
  std::atomic<bool> touch_cursor_suppressed{false};
  bool initialized = false;
  std::wstring initialized_desktop;
  int64_t last_init_attempt_ms = 0;
  int64_t last_error_log_ms = 0;
  int64_t last_client_event_ms = 0;
  int64_t last_inject_ok_ms = 0;
  uint32_t suppressed_error_logs = 0;
  DesktopRect last_rect{};
  bool has_last_rect = false;
  std::array<ActiveTouchSlot, kMaxTouchSlots> slots{};
  bool winlogon_mouse_down = false;
  uint8_t winlogon_pointer_id = 0;

  void refresh_active_flag_locked() {
    bool any = false;
    for (const auto& s : slots) {
      if (s.active) {
        any = true;
        break;
      }
    }
    has_active_slots.store(any, std::memory_order_release);
  }
};

TouchInjectionState g_touch_state;

using InitializeTouchInjectionFn = BOOL(WINAPI*)(UINT32 maxCount, DWORD dwMode);
using InjectTouchInputFn = BOOL(WINAPI*)(UINT32 count, const POINTER_TOUCH_INFO* contacts);

bool resolve_touch_api(InitializeTouchInjectionFn& out_init, InjectTouchInputFn& out_inject) {
  HMODULE user32 = ::GetModuleHandleW(L"user32.dll");
  if (!user32) {
    user32 = ::LoadLibraryW(L"user32.dll");
  }
  if (!user32) return false;
  out_init = reinterpret_cast<InitializeTouchInjectionFn>(::GetProcAddress(user32, "InitializeTouchInjection"));
  out_inject = reinterpret_cast<InjectTouchInputFn>(::GetProcAddress(user32, "InjectTouchInput"));
  return out_init != nullptr && out_inject != nullptr;
}

using CreateSyntheticPointerDeviceFn =
    HSYNTHETICPOINTERDEVICE(WINAPI*)(POINTER_INPUT_TYPE pointerType, ULONG maxCount, POINTER_FEEDBACK_MODE mode);
using InjectSyntheticPointerInputFn =
    BOOL(WINAPI*)(HSYNTHETICPOINTERDEVICE device, const POINTER_TYPE_INFO* pointerInfo, UINT32 count);
using DestroySyntheticPointerDeviceFn = VOID(WINAPI*)(HSYNTHETICPOINTERDEVICE device);

bool resolve_pen_api(
    CreateSyntheticPointerDeviceFn& out_create,
    InjectSyntheticPointerInputFn& out_inject,
    DestroySyntheticPointerDeviceFn& out_destroy) {
  HMODULE user32 = ::GetModuleHandleW(L"user32.dll");
  if (!user32) {
    user32 = ::LoadLibraryW(L"user32.dll");
  }
  if (!user32) return false;
  out_create = reinterpret_cast<CreateSyntheticPointerDeviceFn>(
      ::GetProcAddress(user32, "CreateSyntheticPointerDevice"));
  out_inject = reinterpret_cast<InjectSyntheticPointerInputFn>(
      ::GetProcAddress(user32, "InjectSyntheticPointerInput"));
  out_destroy = reinterpret_cast<DestroySyntheticPointerDeviceFn>(
      ::GetProcAddress(user32, "DestroySyntheticPointerDevice"));
  return out_create != nullptr && out_inject != nullptr && out_destroy != nullptr;
}

struct PenTrackState {
  bool in_range = false;
  bool in_contact = false;
  bool inverted = false;
  bool stroke_eraser = false;
  LONG last_px = 0;
  LONG last_py = 0;
  uint8_t last_flags = 0;
  uint16_t last_pressure = 0;
  int8_t last_tilt_x = 0;
  int8_t last_tilt_y = 0;
  uint16_t last_rotation = 0;

  void reset_tracking() {
    in_range = false;
    in_contact = false;
    inverted = false;
    stroke_eraser = false;
    last_flags = 0;
    last_pressure = 0;
    last_tilt_x = 0;
    last_tilt_y = 0;
    last_rotation = 0;
  }
};

struct PenTimestampClock {
  bool initialized = false;
  DWORD last_dw_time = 0;
  bool has_last_client_ts = false;
  uint32_t last_client_ts = 0;
  int64_t last_host_steady_ms = 0;

  void reset() {
    initialized = false;
    last_dw_time = 0;
    has_last_client_ts = false;
    last_client_ts = 0;
    last_host_steady_ms = 0;
  }

  static DWORD nonzero_dw(DWORD v) {
    return (v == 0) ? 1U : v;
  }

  DWORD advance_by(DWORD delta_ms) {
    if (delta_ms == 0) delta_ms = 1;
    DWORD next = last_dw_time + delta_ms;
    if (next == 0) next = 1;
    last_dw_time = next;
    return next;
  }

  // Assigns strictly increasing non-zero Win32 dwTime values to every injected PT_PEN frame,
  // using a 1ms soft phase-locked loop (PLL) that preserves the client's hardware digitizer
  // cadence across network bursts while keeping dwTime tightly aligned to host wall time so
  // win32k / DirectInk wet-ink prediction never divides by dt=0/1ms or extrapolates across lag.
  void assign_event_timestamps(
      std::vector<POINTER_TYPE_INFO>& frames,
      bool has_client_ts,
      uint32_t client_ts,
      DWORD host_tick_ms,
      int64_t host_steady_ms,
      uint8_t phase) {
    if (frames.empty()) return;
    const DWORD min_step = (phase == PEN_PHASE_MOVE) ? 6U : 1U;
    const DWORD safe_host = nonzero_dw(host_tick_ms);
    const bool idle_gap =
        !initialized || (last_host_steady_ms > 0 && (host_steady_ms - last_host_steady_ms) > 500);

    DWORD first_ts = 0;
    if (!initialized) {
      first_ts = safe_host;
      initialized = true;
    } else if (idle_gap || phase == PEN_PHASE_DOWN) {
      // Re-anchor cleanly at every stroke start (or after idle) so accumulated drift starts at 0ms.
      const int32_t forward = static_cast<int32_t>(safe_host - last_dw_time);
      first_ts = (forward >= static_cast<int32_t>(min_step))
                     ? safe_host
                     : nonzero_dw(last_dw_time + min_step);
    } else if (has_client_ts && has_last_client_ts) {
      const int32_t raw_dt = static_cast<int32_t>(client_ts - last_client_ts);
      DWORD step = (phase == PEN_PHASE_MOVE) ? 8U : min_step;
      if (raw_dt > 0 && raw_dt <= 250) {
        step = std::max<DWORD>(min_step, static_cast<DWORD>(raw_dt));
      } else if (raw_dt > 250 && raw_dt <= 500) {
        step = static_cast<DWORD>(raw_dt);
      } else {
        const int32_t host_dt = static_cast<int32_t>(safe_host - last_dw_time);
        if (host_dt >= static_cast<int32_t>(min_step) && host_dt <= 250) {
          step = static_cast<DWORD>(host_dt);
        }
      }
      // Soft PLL against host 1ms clock: nudge step gently (never below min_step) so sample
      // timestamps never lead or lag wall-clock by enough to trigger backward/forward spikes.
      const DWORD projected = nonzero_dw(last_dw_time + step);
      const int32_t lead_ms = static_cast<int32_t>(projected - safe_host);
      if (lead_ms > 20) {
        const DWORD trim = std::min<DWORD>(2U, static_cast<DWORD>(lead_ms / 15));
        const DWORD nudged = (step > min_step + trim) ? (step - trim) : min_step;
        first_ts = nonzero_dw(last_dw_time + nudged);
      } else if (lead_ms < -400) {
        const int32_t catchup = static_cast<int32_t>(safe_host - last_dw_time);
        first_ts = (catchup >= static_cast<int32_t>(min_step))
                       ? safe_host
                       : nonzero_dw(last_dw_time + min_step);
      } else if (lead_ms < -25) {
        const DWORD boost = std::min<DWORD>(3U, static_cast<DWORD>((-lead_ms) / 15));
        first_ts = nonzero_dw(last_dw_time + step + boost);
      } else {
        first_ts = projected;
      }
    } else {
      const int32_t host_dt = static_cast<int32_t>(safe_host - last_dw_time);
      first_ts = (host_dt >= static_cast<int32_t>(min_step))
                     ? safe_host
                     : nonzero_dw(last_dw_time + min_step);
    }

    last_dw_time = first_ts;
    frames[0].penInfo.pointerInfo.dwTime = first_ts;
    for (size_t i = 1; i < frames.size(); ++i) {
      frames[i].penInfo.pointerInfo.dwTime = advance_by(1);
    }
    if (has_client_ts) {
      has_last_client_ts = true;
      last_client_ts = client_ts;
    } else {
      has_last_client_ts = false;
    }
    last_host_steady_ms = host_steady_ms;
  }

  DWORD next_for_keepalive(DWORD host_tick_ms, int64_t host_steady_ms) {
    const DWORD safe_host = nonzero_dw(host_tick_ms);
    if (!initialized) {
      initialized = true;
      last_dw_time = safe_host;
      last_host_steady_ms = host_steady_ms;
      return safe_host;
    }
    const int32_t host_dt = static_cast<int32_t>(safe_host - last_dw_time);
    const DWORD chosen = (host_dt >= 1) ? safe_host : nonzero_dw(last_dw_time + 1U);
    last_dw_time = chosen;
    last_host_steady_ms = host_steady_ms;
    return chosen;
  }
};

struct PenInjectionState {
  std::mutex mu;
  std::atomic<bool> active_flag{false};
  HSYNTHETICPOINTERDEVICE device = nullptr;
  std::wstring initialized_desktop;
  int64_t last_init_attempt_ms = 0;
  int64_t last_error_log_ms = 0;
  int64_t last_client_event_ms = 0;
  int64_t last_inject_ok_ms = 0;
  uint32_t suppressed_error_logs = 0;
  uint32_t diag_logs_emitted = 0;
  bool hover_enter_logged = false;
  bool stroke_move_logged = false;
  PenTrackState track{};
  PenTimestampClock ts_clock{};
  bool winlogon_mouse_down = false;

  void refresh_active_flag_locked() {
    active_flag.store(track.in_range || track.in_contact, std::memory_order_release);
  }
};

PenInjectionState g_pen_state;

void populate_pointer_pen_info(
    POINTER_TYPE_INFO& pti,
    LONG px,
    LONG py,
    DWORD pointer_flags,
    uint8_t wire_flags,
    uint16_t pressure,
    int8_t tilt_x,
    int8_t tilt_y,
    uint16_t rotation) {
  pti = {};
  pti.type = PT_PEN;
  pti.penInfo.pointerInfo.pointerType = PT_PEN;
  pti.penInfo.pointerInfo.pointerId = 0;
  pti.penInfo.pointerInfo.pointerFlags = pointer_flags;
  pti.penInfo.pointerInfo.ptPixelLocation.x = px;
  pti.penInfo.pointerInfo.ptPixelLocation.y = py;

  const bool in_contact = (pointer_flags & POINTER_FLAG_INCONTACT) != 0;
  const bool departing = (pointer_flags & POINTER_FLAG_INRANGE) == 0;

  PEN_FLAGS pf = PEN_FLAG_NONE;
  if (!departing) {
    if ((wire_flags & PEN_WIRE_FLAG_BARREL) != 0) {
      pf |= PEN_FLAG_BARREL;
    }
    if ((wire_flags & PEN_WIRE_FLAG_INVERTED) != 0) {
      pf |= PEN_FLAG_INVERTED;
    }
    if (in_contact && (wire_flags & PEN_WIRE_FLAG_ERASER) != 0) {
      pf |= PEN_FLAG_ERASER;
    }
  }
  pti.penInfo.penFlags = pf;

  PEN_MASK pm = PEN_MASK_NONE;
  if (in_contact) {
    pm |= PEN_MASK_PRESSURE;
    pti.penInfo.pressure =
        ((wire_flags & PEN_WIRE_FLAG_HAS_PRESSURE) != 0)
            ? std::clamp<UINT32>(static_cast<UINT32>(pressure), 1U, 1024U)
            : 512U;
  }
  if (!departing && (wire_flags & PEN_WIRE_FLAG_HAS_TILT) != 0) {
    pm |= PEN_MASK_TILT_X | PEN_MASK_TILT_Y;
    pti.penInfo.tiltX = std::clamp<INT32>(static_cast<INT32>(tilt_x), -90, 90);
    pti.penInfo.tiltY = std::clamp<INT32>(static_cast<INT32>(tilt_y), -90, 90);
  }
  if (!departing && (wire_flags & PEN_WIRE_FLAG_HAS_ROTATION) != 0) {
    pm |= PEN_MASK_ROTATION;
    pti.penInfo.rotation = static_cast<UINT32>(rotation % 360U);
  }
  pti.penInfo.penMask = pm;
}

void plan_pen_transition(
    PenTrackState& state,
    const PenInputEvent& ev,
    LONG px,
    LONG py,
    std::vector<POINTER_TYPE_INFO>& out_frames) {
  out_frames.clear();
  const bool want_inv = (ev.flags & PEN_WIRE_FLAG_INVERTED) != 0;
  const bool want_eraser = (ev.flags & PEN_WIRE_FLAG_ERASER) != 0;

  switch (ev.phase) {
    case PEN_PHASE_HOVER: {
      if (state.in_contact) {
        POINTER_TYPE_INFO up_frame{};
        populate_pointer_pen_info(
            up_frame,
            state.last_px,
            state.last_py,
            POINTER_FLAG_INRANGE | POINTER_FLAG_UP,
            state.last_flags,
            0,
            state.last_tilt_x,
            state.last_tilt_y,
            state.last_rotation);
        out_frames.push_back(up_frame);
        state.in_contact = false;
        state.in_range = true;
      }
      if (state.in_range && state.inverted != want_inv) {
        POINTER_TYPE_INFO depart{};
        populate_pointer_pen_info(
            depart, state.last_px, state.last_py, POINTER_FLAG_UPDATE, 0, 0, 0, 0, 0);
        out_frames.push_back(depart);
        state.in_range = false;
      }
      state.last_px = px;
      state.last_py = py;
      state.last_flags = ev.flags;
      state.inverted = want_inv;
      state.stroke_eraser = want_eraser;
      state.last_pressure = 0;
      state.last_tilt_x = ev.tilt_x;
      state.last_tilt_y = ev.tilt_y;
      state.last_rotation = ev.rotation;
      state.in_range = true;

      POINTER_TYPE_INFO hover{};
      populate_pointer_pen_info(
          hover,
          px,
          py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE,
          ev.flags,
          0,
          ev.tilt_x,
          ev.tilt_y,
          ev.rotation);
      out_frames.push_back(hover);
      break;
    }
    case PEN_PHASE_DOWN: {
      if (state.in_contact) {
        uint8_t eff_flags = ev.flags;
        if (state.inverted) {
          eff_flags |= PEN_WIRE_FLAG_INVERTED;
        } else {
          eff_flags = static_cast<uint8_t>(eff_flags & ~PEN_WIRE_FLAG_INVERTED);
        }
        if (state.stroke_eraser) {
          eff_flags |= PEN_WIRE_FLAG_ERASER;
        } else {
          eff_flags = static_cast<uint8_t>(eff_flags & ~PEN_WIRE_FLAG_ERASER);
        }
        state.last_px = px;
        state.last_py = py;
        state.last_flags = eff_flags;
        state.last_pressure = ev.pressure;
        state.last_tilt_x = ev.tilt_x;
        state.last_tilt_y = ev.tilt_y;
        state.last_rotation = ev.rotation;
        POINTER_TYPE_INFO upd{};
        populate_pointer_pen_info(
            upd,
            px,
            py,
            POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_UPDATE,
            eff_flags,
            ev.pressure,
            ev.tilt_x,
            ev.tilt_y,
            ev.rotation);
        out_frames.push_back(upd);
        break;
      }
      if (state.in_range && state.inverted != want_inv) {
        POINTER_TYPE_INFO depart{};
        populate_pointer_pen_info(
            depart, state.last_px, state.last_py, POINTER_FLAG_UPDATE, 0, 0, 0, 0, 0);
        out_frames.push_back(depart);
        state.in_range = false;
      }
      if (!state.in_range || state.last_px != px || state.last_py != py) {
        // Ensure win32k sees the pen hovering at the touchdown coordinate before POINTER_FLAG_DOWN.
        POINTER_TYPE_INFO pre_hover{};
        populate_pointer_pen_info(
            pre_hover,
            px,
            py,
            POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE,
            ev.flags,
            0,
            ev.tilt_x,
            ev.tilt_y,
            ev.rotation);
        out_frames.push_back(pre_hover);
      }
      state.last_px = px;
      state.last_py = py;
      state.last_flags = ev.flags;
      state.inverted = want_inv;
      state.stroke_eraser = want_eraser;
      state.last_pressure = ev.pressure;
      state.last_tilt_x = ev.tilt_x;
      state.last_tilt_y = ev.tilt_y;
      state.last_rotation = ev.rotation;
      state.in_range = true;
      state.in_contact = true;

      POINTER_TYPE_INFO down{};
      populate_pointer_pen_info(
          down,
          px,
          py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_DOWN,
          ev.flags,
          ev.pressure,
          ev.tilt_x,
          ev.tilt_y,
          ev.rotation);
      out_frames.push_back(down);
      break;
    }
    case PEN_PHASE_MOVE: {
      if (!state.in_contact) {
        break;
      }
      // Keep inverted/eraser mode consistent for the active stroke; barrel, pressure, and tilt update live.
      uint8_t eff_flags = ev.flags;
      if (state.inverted) {
        eff_flags |= PEN_WIRE_FLAG_INVERTED;
      } else {
        eff_flags = static_cast<uint8_t>(eff_flags & ~PEN_WIRE_FLAG_INVERTED);
      }
      if (state.stroke_eraser) {
        eff_flags |= PEN_WIRE_FLAG_ERASER;
      } else {
        eff_flags = static_cast<uint8_t>(eff_flags & ~PEN_WIRE_FLAG_ERASER);
      }
      state.last_px = px;
      state.last_py = py;
      state.last_flags = eff_flags;
      state.last_pressure = ev.pressure;
      state.last_tilt_x = ev.tilt_x;
      state.last_tilt_y = ev.tilt_y;
      state.last_rotation = ev.rotation;

      POINTER_TYPE_INFO mv{};
      populate_pointer_pen_info(
          mv,
          px,
          py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_UPDATE,
          eff_flags,
          ev.pressure,
          ev.tilt_x,
          ev.tilt_y,
          ev.rotation);
      out_frames.push_back(mv);
      break;
    }
    case PEN_PHASE_UP: {
      if (!state.in_contact) {
        break;
      }
      // Keep UP coordinates aligned with the last contact sample and transition smoothly to hover range.
      POINTER_TYPE_INFO up{};
      populate_pointer_pen_info(
          up,
          state.last_px,
          state.last_py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_UP,
          state.last_flags,
          0,
          state.last_tilt_x,
          state.last_tilt_y,
          state.last_rotation);
      out_frames.push_back(up);
      state.in_contact = false;
      state.in_range = true;
      state.last_pressure = 0;
      break;
    }
    case PEN_PHASE_HOVER_EXIT: {
      if (state.in_contact) {
        POINTER_TYPE_INFO up{};
        populate_pointer_pen_info(
            up, state.last_px, state.last_py, POINTER_FLAG_UP, 0, 0, 0, 0, 0);
        out_frames.push_back(up);
      } else if (state.in_range) {
        POINTER_TYPE_INFO depart{};
        populate_pointer_pen_info(
            depart, state.last_px, state.last_py, POINTER_FLAG_UPDATE, 0, 0, 0, 0, 0);
        out_frames.push_back(depart);
      }
      state.reset_tracking();
      break;
    }
    case PEN_PHASE_CANCEL:
    default: {
      if (state.in_contact) {
        POINTER_TYPE_INFO cancel{};
        populate_pointer_pen_info(
            cancel,
            state.last_px,
            state.last_py,
            POINTER_FLAG_UP | POINTER_FLAG_CANCELED,
            0,
            0,
            0,
            0,
            0);
        out_frames.push_back(cancel);
      } else if (state.in_range) {
        POINTER_TYPE_INFO cancel{};
        populate_pointer_pen_info(
            cancel,
            state.last_px,
            state.last_py,
            POINTER_FLAG_UPDATE | POINTER_FLAG_CANCELED,
            0,
            0,
            0,
            0,
            0);
        out_frames.push_back(cancel);
      }
      state.reset_tracking();
      break;
    }
  }
}

std::wstring current_thread_desktop_name() {
  return query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
}

void populate_pointer_touch_info(
    POINTER_TOUCH_INFO& info,
    UINT32 slot_id,
    LONG px,
    LONG py,
    DWORD flags,
    UINT32 pressure,
    const DesktopRect* bounds = nullptr) {
  constexpr LONG kContactRadiusPx = 6;
  info = {};
  info.pointerInfo.pointerType = PT_TOUCH;
  info.pointerInfo.pointerId = slot_id;
  info.pointerInfo.pointerFlags = flags;
  info.pointerInfo.ptPixelLocation.x = px;
  info.pointerInfo.ptPixelLocation.y = py;
  // Win32 InjectTouchInput strictly rejects non-zero ptPixelLocationRaw and rcContactRaw with ERROR_INVALID_PARAMETER (87).
  info.touchFlags = TOUCH_FLAG_NONE;
  info.touchMask = TOUCH_MASK_CONTACTAREA | TOUCH_MASK_ORIENTATION | TOUCH_MASK_PRESSURE;
  info.orientation = 90;
  info.pressure = pressure;
  LONG left = px - kContactRadiusPx;
  LONG top = py - kContactRadiusPx;
  LONG right = px + kContactRadiusPx;
  LONG bottom = py + kContactRadiusPx;
  if (bounds && bounds->width > 0 && bounds->height > 0) {
    const LONG min_x = bounds->left;
    const LONG min_y = bounds->top;
    const LONG max_x = bounds->left + bounds->width - 1;
    const LONG max_y = bounds->top + bounds->height - 1;
    left = std::clamp(left, min_x, max_x);
    top = std::clamp(top, min_y, max_y);
    right = std::clamp(right, left, max_x);
    bottom = std::clamp(bottom, top, max_y);
  }
  info.rcContact.left = left;
  info.rcContact.top = top;
  info.rcContact.right = right;
  info.rcContact.bottom = bottom;
}

bool is_winlogon_desktop_active_early() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, DESKTOP_READOBJECTS);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
  }
  if (!desk) return false;
  std::wstring name = query_desktop_name(desk);
  ::CloseDesktop(desk);
  return !name.empty() && _wcsicmp(name.c_str(), L"Winlogon") == 0;
}

int64_t steady_now_ms() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

std::atomic<int64_t> g_last_mouse_btn_ms{0};
std::atomic<LONG> g_last_mouse_btn_x{0};
std::atomic<LONG> g_last_mouse_btn_y{0};

void note_mouse_button_activity(LONG px, LONG py) {
  g_last_mouse_btn_x.store(px, std::memory_order_relaxed);
  g_last_mouse_btn_y.store(py, std::memory_order_relaxed);
  g_last_mouse_btn_ms.store(steady_now_ms(), std::memory_order_release);
}

}  // namespace

bool should_defer_cursor_probe_for_mouse_activity(
    int64_t now_ms,
    int64_t last_btn_ms,
    POINT btn_pt,
    POINT cur_pt,
    DWORD dblclk_time_ms,
    int dblclk_cx,
    int dblclk_cy) {
  if (last_btn_ms <= 0 || now_ms < last_btn_ms) {
    return false;
  }
  const int64_t guard_ms = std::clamp<int64_t>(static_cast<int64_t>(dblclk_time_ms), 200LL, 1000LL) + 100LL;
  if ((now_ms - last_btn_ms) >= guard_ms) {
    return false;
  }
  const int tol_x = std::max(4, dblclk_cx);
  const int tol_y = std::max(4, dblclk_cy);
  return std::abs(cur_pt.x - btn_pt.x) <= tol_x && std::abs(cur_pt.y - btn_pt.y) <= tol_y;
}

bool should_defer_thread_input_cursor_probe(POINT cur_pt) {
  const int64_t last_btn_ms = g_last_mouse_btn_ms.load(std::memory_order_acquire);
  if (last_btn_ms <= 0) {
    return false;
  }
  const POINT btn_pt{
      g_last_mouse_btn_x.load(std::memory_order_relaxed),
      g_last_mouse_btn_y.load(std::memory_order_relaxed),
  };
  return should_defer_cursor_probe_for_mouse_activity(
      steady_now_ms(),
      last_btn_ms,
      btn_pt,
      cur_pt,
      ::GetDoubleClickTime(),
      ::GetSystemMetrics(SM_CXDOUBLECLK),
      ::GetSystemMetrics(SM_CYDOUBLECLK));
}

namespace {

bool map_screen_rect_to_caret_sample(
    const RECT& screen_rc,
    const DesktopRect& rect,
    uint32_t stream_w,
    uint32_t stream_h,
    const char* source,
    CaretFocusSample& out_sample) {
  if (rect.width <= 0 || rect.height <= 0 || stream_w == 0 || stream_h == 0) {
    return false;
  }
  const int rect_right = rect.left + rect.width;
  const int rect_bottom = rect.top + rect.height;
  if (screen_rc.right < rect.left || screen_rc.left > rect_right ||
      screen_rc.bottom <= rect.top || screen_rc.top >= rect_bottom) {
    return false;
  }
  const long h_px = screen_rc.bottom - screen_rc.top;
  if (h_px < 4 || h_px > 240) {
    return false;
  }
  const double cx = 0.5 * (static_cast<double>(screen_rc.left) + static_cast<double>(screen_rc.right));
  const double clamped_x = std::clamp(cx, static_cast<double>(rect.left), static_cast<double>(rect_right - 1));
  const double clamped_y = std::clamp(static_cast<double>(screen_rc.bottom), static_cast<double>(rect.top), static_cast<double>(rect_bottom));

  const double sx = ((clamped_x - rect.left) * static_cast<double>(stream_w)) / static_cast<double>(rect.width);
  const double sy = ((clamped_y - rect.top) * static_cast<double>(stream_h)) / static_cast<double>(rect.height);
  const double sh = (static_cast<double>(h_px) * static_cast<double>(stream_h)) / static_cast<double>(rect.height);

  const long w_px = std::max<long>(0L, screen_rc.right - screen_rc.left);
  out_sample.valid = true;
  out_sample.x = static_cast<uint16_t>(
      std::clamp(sx + 0.5, 0.0, static_cast<double>(std::min<uint32_t>(stream_w - 1, 65535))));
  out_sample.y = static_cast<uint16_t>(
      std::clamp(sy + 0.5, 0.0, static_cast<double>(std::min<uint32_t>(stream_h, 65535))));
  out_sample.height = static_cast<uint16_t>(std::clamp(sh + 0.5, 1.0, 65535.0));
  out_sample.source = source ? source : "unknown";
  out_sample.raw_width = static_cast<uint16_t>(std::min<long>(w_px, 65535L));
  return true;
}

bool is_plausible_caret_rect(
    const RECT& rc,
    HWND hwnd_caret,
    const RECT* opt_focused_rc,
    const DesktopRect& desktop_rect) {
  if (opt_focused_rc) {
    const long fw = opt_focused_rc->right - opt_focused_rc->left;
    const long fh = opt_focused_rc->bottom - opt_focused_rc->top;
    const bool usable_focused_rc =
        (fw >= 16 && fh >= 8) && !(fw >= desktop_rect.width - 16 && fh >= desktop_rect.height - 16);
    if (usable_focused_rc) {
      const long margin = 24;
      if (rc.right < opt_focused_rc->left - margin ||
          rc.left > opt_focused_rc->right + margin ||
          rc.bottom < opt_focused_rc->top - margin ||
          rc.top > opt_focused_rc->bottom + margin) {
        return false;
      }
    }
  }
  // Reject framework placeholder carets left at client (0, 0) of large non-Edit container HWNDs
  // (e.g. Qt6/Weixin QWindow, Chromium Chrome_WidgetWin) which otherwise override real mouse fallback.
  if (hwnd_caret && ::IsWindow(hwnd_caret)) {
    RECT client_rc{};
    ::GetClientRect(hwnd_caret, &client_rc);
    const long cw = client_rc.right - client_rc.left;
    const long ch = client_rc.bottom - client_rc.top;
    POINT tl{0, 0};
    ::ClientToScreen(hwnd_caret, &tl);
    if (cw >= 600 && ch >= 400 &&
        rc.left <= tl.x + 2 && rc.top <= tl.y + 2 && (rc.right - rc.left) <= 4) {
      wchar_t cls[64]{};
      ::GetClassNameW(hwnd_caret, cls, 64);
      const bool native_edit =
          (_wcsicmp(cls, L"Edit") == 0) ||
          (_wcsnicmp(cls, L"RichEdit", 8) == 0) ||
          (_wcsnicmp(cls, L"RICHEDIT", 8) == 0) ||
          (_wcsicmp(cls, L"Scintilla") == 0);
      if (!native_edit) {
        return false;
      }
    }
  }
  // Reject bogus uninitialized (0,0) corner caret inside maximized top-level hosts without Edit box confirmation.
  HWND fg = ::GetForegroundWindow();
  if (fg && ::IsWindow(fg)) {
    RECT fg_rc{};
    if (::GetWindowRect(fg, &fg_rc)) {
      const long fgw = fg_rc.right - fg_rc.left;
      const long fgh = fg_rc.bottom - fg_rc.top;
      if (fgw >= 600 && fgh >= 400 &&
          rc.left <= desktop_rect.left + 4 && rc.top <= desktop_rect.top + 28 &&
          (rc.right - rc.left) <= 4) {
        return false;
      }
    }
  }
  return true;
}

bool is_plausible_uia_caret_range_width(const RECT& rc) {
  const long w = rc.right - rc.left;
  const long h = rc.bottom - rc.top;
  if (w < 0 || h < 4 || h > 240) {
    return false;
  }
  // IUIAutomationTextPattern2::GetCaretRange returns a degenerate caret range (0..few px,
  // or single cell block cursor). Reject wide full-line / container boxes returned by Chromium/Electron.
  const long max_caret_w = std::max<long>(96L, h * 4L);
  return w <= max_caret_w;
}

bool try_msaa_objid_caret(
    HWND hwnd,
    const RECT* opt_focused_rc,
    const DesktopRect& rect,
    uint32_t stream_w,
    uint32_t stream_h,
    const char* source,
    CaretFocusSample& out_sample) {
  if (!hwnd || !::IsWindow(hwnd) || !::IsWindowVisible(hwnd)) {
    return false;
  }
  Microsoft::WRL::ComPtr<IAccessible> acc;
  if (FAILED(::AccessibleObjectFromWindow(hwnd, OBJID_CARET, IID_IAccessible, reinterpret_cast<void**>(acc.GetAddressOf()))) || !acc) {
    return false;
  }
  VARIANT var_self{};
  var_self.vt = VT_I4;
  var_self.lVal = CHILDID_SELF;
  VARIANT var_state{};
  if (SUCCEEDED(acc->get_accState(var_self, &var_state)) &&
      var_state.vt == VT_I4 &&
      (var_state.lVal & STATE_SYSTEM_INVISIBLE) != 0) {
    ::VariantClear(&var_state);
    return false;
  }
  ::VariantClear(&var_state);

  long px = 0, py = 0, pw = 0, ph = 0;
  if (FAILED(acc->accLocation(&px, &py, &pw, &ph, var_self))) {
    return false;
  }
  if (pw < 0 || pw > 64 || ph < 4 || ph > 240) {
    return false;
  }
  RECT rc{px, py, px + pw, py + ph};
  if (!is_plausible_caret_rect(rc, hwnd, opt_focused_rc, rect)) {
    return false;
  }
  return map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, source ? source : "msaa-caret", out_sample);
}

bool try_map_compact_focused_input_box(
    const RECT& rc,
    CONTROLTYPEID ctrl_type,
    bool has_text_or_value_pattern,
    const DesktopRect& rect,
    uint32_t stream_w,
    uint32_t stream_h,
    CaretFocusSample& out_sample) {
  const bool is_input_role =
      (ctrl_type == UIA_EditControlTypeId ||
       ctrl_type == UIA_DocumentControlTypeId ||
       ctrl_type == UIA_ComboBoxControlTypeId ||
       has_text_or_value_pattern);
  if (!is_input_role) {
    return false;
  }
  const long w = rc.right - rc.left;
  const long h = rc.bottom - rc.top;
  if (w < 24 || h < 10) {
    return false;
  }
  const long max_compact_h = std::min<long>(160L, std::max<long>(60L, rect.height / 5));
  if (h <= max_compact_h) {
    return map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, "uia-edit-compact", out_sample);
  }
  return false;
}

bool try_map_composer_focused_input_box(
    const RECT& rc,
    CONTROLTYPEID ctrl_type,
    bool has_text_or_value_pattern,
    const DesktopRect& rect,
    uint32_t stream_w,
    uint32_t stream_h,
    CaretFocusSample& out_sample) {
  const bool is_input_role =
      (ctrl_type == UIA_EditControlTypeId ||
       ctrl_type == UIA_DocumentControlTypeId ||
       ctrl_type == UIA_ComboBoxControlTypeId ||
       has_text_or_value_pattern);
  if (!is_input_role) {
    return false;
  }
  const long w = rc.right - rc.left;
  const long h = rc.bottom - rc.top;
  if (w < 24 || h < 10) {
    return false;
  }
  // Bottom-docked rich chat/IM composers (e.g. WeChat/QQ/Slack composer spanning lower band of window).
  const long min_lower_top = rect.top + (rect.height * 2) / 5;
  const long max_composer_h = (rect.height * 11) / 20;
  if (rc.top >= min_lower_top && h <= max_composer_h) {
    const long anchor_bottom = std::clamp<long>(rc.top + (h * 45) / 100, rc.top + 48, rc.bottom);
    RECT anchor_rc{rc.left, std::max<long>(rc.top, anchor_bottom - 24), rc.right, anchor_bottom};
    return map_screen_rect_to_caret_sample(anchor_rc, rect, stream_w, stream_h, "uia-composer", out_sample);
  }
  return false;
}

bool try_map_focused_input_box(
    const RECT& rc,
    CONTROLTYPEID ctrl_type,
    bool has_text_or_value_pattern,
    const DesktopRect& rect,
    uint32_t stream_w,
    uint32_t stream_h,
    CaretFocusSample& out_sample) {
  return try_map_compact_focused_input_box(
             rc, ctrl_type, has_text_or_value_pattern, rect, stream_w, stream_h, out_sample) ||
         try_map_composer_focused_input_box(
             rc, ctrl_type, has_text_or_value_pattern, rect, stream_w, stream_h, out_sample);
}

bool extract_bounding_rect_from_uia_range(
    IUIAutomationTextRange* range,
    RECT& out_rc,
    bool allow_line_expand = true,
    bool* out_used_line_expand = nullptr) {
  if (out_used_line_expand) {
    *out_used_line_expand = false;
  }
  if (!range) return false;
  auto read_rects = [](IUIAutomationTextRange* r, RECT& rc) -> bool {
    SAFEARRAY* sa = nullptr;
    if (FAILED(r->GetBoundingRectangles(&sa)) || !sa) {
      return false;
    }
    bool ok = false;
    LONG lbound = 0, ubound = -1;
    if (SUCCEEDED(::SafeArrayGetLBound(sa, 1, &lbound)) &&
        SUCCEEDED(::SafeArrayGetUBound(sa, 1, &ubound))) {
      const LONG count = ubound - lbound + 1;
      double* vals = nullptr;
      if (count >= 4 &&
          SUCCEEDED(::SafeArrayAccessData(sa, reinterpret_cast<void**>(&vals))) &&
          vals) {
        for (LONG idx = ((count / 4) - 1) * 4; idx >= 0; idx -= 4) {
          const double l = vals[idx];
          const double t = vals[idx + 1];
          const double w = vals[idx + 2];
          const double h = vals[idx + 3];
          if (h >= 4.0 && h <= 240.0 && w >= 0.0) {
            rc.left = static_cast<LONG>(l);
            rc.top = static_cast<LONG>(t);
            rc.right = static_cast<LONG>(l + w);
            rc.bottom = static_cast<LONG>(t + h);
            ok = true;
            break;
          }
        }
        ::SafeArrayUnaccessData(sa);
      }
    }
    ::SafeArrayDestroy(sa);
    return ok;
  };

  if (read_rects(range, out_rc)) {
    return true;
  }
  if (!allow_line_expand) {
    return false;
  }
  Microsoft::WRL::ComPtr<IUIAutomationTextRange> clone;
  if (SUCCEEDED(range->Clone(&clone)) && clone) {
    if (SUCCEEDED(clone->ExpandToEnclosingUnit(TextUnit_Line))) {
      if (read_rects(clone.Get(), out_rc)) {
        if (out_used_line_expand) {
          *out_used_line_expand = true;
        }
        return true;
      }
    }
  }
  return false;
}

std::mutex g_numlock_mu;
NumLockSyncTracker g_numlock_tracker;

int64_t monotonic_ms_now() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

bool query_host_numlock_on() {
  MSG msg{};
  ::PeekMessageW(&msg, nullptr, 0, 0, PM_NOREMOVE);

  HWND fg = ::GetForegroundWindow();
  if (!fg) {
    fg = ::GetShellWindow();
  }
  const DWORD cur_tid = ::GetCurrentThreadId();
  const DWORD fg_tid = (fg && !::IsHungAppWindow(fg)) ? ::GetWindowThreadProcessId(fg, nullptr) : 0;
  bool attached = false;
  if (fg_tid != 0 && fg_tid != cur_tid) {
    attached = (::AttachThreadInput(cur_tid, fg_tid, TRUE) != FALSE);
  }
  const SHORT ks = ::GetKeyState(VK_NUMLOCK);
  if (attached) {
    ::AttachThreadInput(cur_tid, fg_tid, FALSE);
  }
  return (ks & 0x0001) != 0;
}

struct TrackedModifierEntry {
  uint16_t scancode;
  bool extended;
  const char* name;
};

constexpr std::array<TrackedModifierEntry, 8> kTrackedRemoteModifiers = {{
    {0x2A, false, "LShift"},
    {0x36, false, "RShift"},
    {0x1D, false, "LCtrl"},
    {0x1D, true, "RCtrl"},
    {0x38, false, "LAlt"},
    {0x38, true, "RAlt"},
    {0x5B, true, "LWin"},
    {0x5C, true, "RWin"},
}};

struct RemoteModifierTracker {
  uint8_t held_mask = 0;

  static int index_of(uint16_t scancode, bool extended) {
    for (size_t i = 0; i < kTrackedRemoteModifiers.size(); ++i) {
      if (kTrackedRemoteModifiers[i].scancode == scancode &&
          kTrackedRemoteModifiers[i].extended == extended) {
        return static_cast<int>(i);
      }
    }
    return -1;
  }

  void on_key(uint16_t scancode, bool is_down, bool extended) {
    const int idx = index_of(scancode, extended);
    if (idx < 0) return;
    const uint8_t bit = static_cast<uint8_t>(1U << idx);
    if (is_down) {
      held_mask |= bit;
    } else {
      held_mask &= static_cast<uint8_t>(~bit);
    }
  }

  std::vector<TrackedModifierEntry> drain_held() {
    std::vector<TrackedModifierEntry> out;
    const uint8_t mask = held_mask;
    held_mask = 0;
    for (size_t i = 0; i < kTrackedRemoteModifiers.size(); ++i) {
      if ((mask & (1U << i)) != 0) {
        out.push_back(kTrackedRemoteModifiers[i]);
      }
    }
    return out;
  }
};

std::mutex g_remote_mod_mu;
RemoteModifierTracker g_remote_mod_tracker;

}  // namespace

void track_remote_key_scancode(uint16_t scancode, bool is_down, bool extended) {
  std::lock_guard<std::mutex> lk(g_remote_mod_mu);
  g_remote_mod_tracker.on_key(scancode, is_down, extended);
}

void release_remote_held_modifiers() {
  std::vector<TrackedModifierEntry> held;
  {
    std::lock_guard<std::mutex> lk(g_remote_mod_mu);
    held = g_remote_mod_tracker.drain_held();
  }
  if (held.empty()) return;
  std::string names;
  for (size_t i = 0; i < held.size(); ++i) {
    if (i > 0) names += ",";
    names += held[i].name;
    inject_key_scancode(held[i].scancode, false, held[i].extended);
  }
  std::printf("[input] released %zu held remote modifier(s) on disconnect: %s\n",
              held.size(), names.c_str());
  std::fflush(stdout);
}

void inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock,
    bool desired_numlock_on) {
  ensure_input_desktop();

  bool need_numlock_toggle = false;
  if (has_numlock || (scancode == 0x45 && is_down)) {
    const bool raw_os_on = query_host_numlock_on();
    const int64_t now_ms = monotonic_ms_now();
    std::lock_guard<std::mutex> lk(g_numlock_mu);
    need_numlock_toggle = g_numlock_tracker.should_toggle_before_key(
        scancode, extended, is_down, has_numlock, desired_numlock_on, raw_os_on, now_ms);
  }

  INPUT key_in{};
  key_in.type = INPUT_KEYBOARD;
  key_in.ki.wScan = scancode;
  key_in.ki.dwFlags = KEYEVENTF_SCANCODE;
  if (extended) key_in.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
  if (!is_down) key_in.ki.dwFlags |= KEYEVENTF_KEYUP;

  if (need_numlock_toggle) {
    // Inject VK_NUMLOCK down+up atomically ahead of the keypad scancode so Win32
    // translates non-extended 0x47..0x53 according to the remote viewer's NumLock intent.
    INPUT batch[3]{};
    batch[0].type = INPUT_KEYBOARD;
    batch[0].ki.wVk = VK_NUMLOCK;
    batch[0].ki.wScan = 0x45;
    batch[0].ki.dwFlags = KEYEVENTF_EXTENDEDKEY;

    batch[1] = batch[0];
    batch[1].ki.dwFlags = KEYEVENTF_EXTENDEDKEY | KEYEVENTF_KEYUP;

    batch[2] = key_in;
    if (send_tagged_input(3, batch) != 3) {
      std::lock_guard<std::mutex> lk(g_numlock_mu);
      g_numlock_tracker.cancel_pending();
    }
    return;
  }

  send_tagged_input(1, &key_in);
}

INPUT build_absolute_mouse_move_input(
    const DesktopRect& rect,
    uint16_t x,
    uint16_t y,
    uint32_t stream_w,
    uint32_t stream_h) {
  LONG vx = 0, vy = 0;
  map_to_virtual_desktop(rect, x, y, stream_w, stream_h, vx, vy);
  INPUT in{};
  in.type = INPUT_MOUSE;
  in.mi.dx = vx;
  in.mi.dy = vy;
  // Omit MOUSEEVENTF_MOVE_NOCOALESCE so win32k can coalesce intermediate WM_MOUSEMOVE
  // messages when slow soft-GPU/GDI windows (e.g. Explorer selection marquee) fall behind.
  in.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
  return in;
}

void inject_mouse_move(const DesktopRect& rect, uint16_t x, uint16_t y, uint32_t stream_w, uint32_t stream_h) {
  g_touch_state.touch_cursor_suppressed.store(false, std::memory_order_release);
  ensure_input_desktop();
  INPUT in = build_absolute_mouse_move_input(rect, x, y, stream_w, stream_h);
  send_tagged_input(1, &in);
}

void inject_mouse_button(
    const DesktopRect& rect,
    uint8_t button,
    bool is_down,
    uint16_t x,
    uint16_t y,
    uint32_t stream_w,
    uint32_t stream_h) {
  g_touch_state.touch_cursor_suppressed.store(false, std::memory_order_release);
  LONG px = 0, py = 0;
  map_stream_point_to_screen_pixel(rect, x, y, stream_w, stream_h, px, py);
  note_mouse_button_activity(px, py);
  ensure_input_desktop();
  LONG vx = 0, vy = 0;
  map_to_virtual_desktop(rect, x, y, stream_w, stream_h, vx, vy);

  static std::atomic<int64_t> g_last_winlogon_left_down_ms{0};
  const bool on_winlogon = (button == 1) && is_winlogon_desktop_active_early();

  INPUT in[2]{};
  in[0].type = INPUT_MOUSE;
  in[0].mi.dx = vx;
  in[0].mi.dy = vy;
  in[0].mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;

  in[1].type = INPUT_MOUSE;
  switch (button) {
    case 1:
      in[1].mi.dwFlags = is_down ? MOUSEEVENTF_LEFTDOWN : MOUSEEVENTF_LEFTUP;
      break;
    case 2:
      in[1].mi.dwFlags = is_down ? MOUSEEVENTF_RIGHTDOWN : MOUSEEVENTF_RIGHTUP;
      break;
    case 3:
      in[1].mi.dwFlags = is_down ? MOUSEEVENTF_MIDDLEDOWN : MOUSEEVENTF_MIDDLEUP;
      break;
    case 4:
      in[1].mi.dwFlags = is_down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP;
      in[1].mi.mouseData = XBUTTON1;
      break;
    case 5:
      in[1].mi.dwFlags = is_down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP;
      in[1].mi.mouseData = XBUTTON2;
      break;
    default:
      send_tagged_input(1, &in[0]);
      return;
  }

  if (on_winlogon) {
    // LockApp / LogonUI often ignores instantaneous 0ms move+down+up taps on Winlogon desktop.
    ::SetThreadExecutionState(ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
    if (is_down) {
      send_tagged_input(1, &in[0]);
      ::Sleep(12);
      g_last_winlogon_left_down_ms.store(steady_now_ms());
      send_tagged_input(1, &in[1]);
      return;
    } else {
      int64_t down_ms = g_last_winlogon_left_down_ms.load();
      int64_t elapsed = (down_ms > 0) ? (steady_now_ms() - down_ms) : 100;
      if (elapsed >= 0 && elapsed < 28) {
        ::Sleep(static_cast<DWORD>(28 - elapsed));
      }
      send_tagged_input(2, in);
      return;
    }
  }
  send_tagged_input(2, in);
}

void inject_mouse_scroll(int16_t dx, int16_t dy) {
  g_touch_state.touch_cursor_suppressed.store(false, std::memory_order_release);
  ensure_input_desktop();
  if (dy != 0) {
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dwFlags = MOUSEEVENTF_WHEEL;
    in.mi.mouseData = static_cast<DWORD>(dy);
    send_tagged_input(1, &in);
  }
  if (dx != 0) {
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dwFlags = MOUSEEVENTF_HWHEEL;
    in.mi.mouseData = static_cast<DWORD>(dx);
    send_tagged_input(1, &in);
  }
}

void inject_special_action(uint8_t action) {
  if (action == 1) {
    // Win tap
    inject_key_scancode(0x5B, true, true);
    inject_key_scancode(0x5B, false, true);
  } else if (action == 2) {
    // SendSAS(FALSE) works when running as SYSTEM; otherwise scancode Ctrl+Alt+Del does not open SAS on Windows.
    using SendSASFn = VOID(WINAPI*)(BOOL);
    HMODULE sas = ::GetModuleHandleW(L"sas.dll");
    if (!sas) {
      sas = ::LoadLibraryW(L"sas.dll");
    }
    if (sas) {
      auto fn = reinterpret_cast<SendSASFn>(::GetProcAddress(sas, "SendSAS"));
      if (fn) {
        fn(FALSE);
        return;
      }
    }
    inject_key_scancode(0x1D, true, false);
    inject_key_scancode(0x38, true, false);
    inject_key_scancode(0x53, true, true);
    inject_key_scancode(0x53, false, true);
    inject_key_scancode(0x38, false, false);
    inject_key_scancode(0x1D, false, false);
  }
}

void inject_touch_frame_single_batch(
    const DesktopRect& rect,
    const TouchContactEvent* contacts,
    size_t count,
    uint32_t stream_w,
    uint32_t stream_h,
    InitializeTouchInjectionFn init_fn,
    InjectTouchInputFn inject_fn) {
  std::vector<POINTER_TOUCH_INFO> frame;
  frame.reserve(kMaxTouchSlots);
  {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    const std::wstring desk_name = current_thread_desktop_name();
    const bool desktop_changed =
        !desk_name.empty() && _wcsicmp(desk_name.c_str(), g_touch_state.initialized_desktop.c_str()) != 0;
    if (!g_touch_state.initialized || desktop_changed) {
      const int64_t now_ms = steady_now_ms();
      if (!desktop_changed && g_touch_state.last_init_attempt_ms > 0 &&
          (now_ms - g_touch_state.last_init_attempt_ms) < 3000) {
        return;
      }
      g_touch_state.last_init_attempt_ms = now_ms;
      if (!init_fn(static_cast<UINT32>(kMaxTouchSlots), TOUCH_FEEDBACK_DEFAULT)) {
        const DWORD init_err = ::GetLastError();
        std::fprintf(stderr, "[touch] InitializeTouchInjection failed (err=%lu)\n", init_err);
        return;
      }
      g_touch_state.initialized = true;
      g_touch_state.initialized_desktop = desk_name;
      g_touch_state.slots = {};
      g_touch_state.refresh_active_flag_locked();
    }

    const int64_t now_ms = steady_now_ms();
    g_touch_state.last_client_event_ms = now_ms;
    g_touch_state.last_rect = rect;
    g_touch_state.has_last_rect = true;

    std::array<DWORD, kMaxTouchSlots> slot_flags{};
    std::array<bool, kMaxTouchSlots> slot_release{};
    for (size_t s = 0; s < kMaxTouchSlots; ++s) {
      if (g_touch_state.slots[s].active) {
        slot_flags[s] = POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
      }
    }

    for (size_t i = 0; i < count; ++i) {
      const TouchContactEvent& ev = contacts[i];
      int idx = -1;
      for (size_t s = 0; s < kMaxTouchSlots; ++s) {
        if (g_touch_state.slots[s].active && g_touch_state.slots[s].remote_id == ev.id) {
          idx = static_cast<int>(s);
          break;
        }
      }
      LONG px = 0, py = 0;
      map_stream_point_to_screen_pixel(rect, ev.x, ev.y, stream_w, stream_h, px, py);

      if (ev.phase == TOUCH_PHASE_DOWN) {
        if (idx < 0) {
          for (size_t s = 0; s < kMaxTouchSlots; ++s) {
            if (!g_touch_state.slots[s].active) {
              idx = static_cast<int>(s);
              break;
            }
          }
          if (idx < 0) continue;
          g_touch_state.slots[idx].active = true;
          g_touch_state.slots[idx].remote_id = ev.id;
          g_touch_state.slots[idx].px = px;
          g_touch_state.slots[idx].py = py;
          slot_flags[idx] = POINTER_FLAG_DOWN | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
        } else {
          g_touch_state.slots[idx].px = px;
          g_touch_state.slots[idx].py = py;
          slot_flags[idx] = POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
        }
      } else if (ev.phase == TOUCH_PHASE_MOVE) {
        // Only update already-active contacts; do not synthesize fresh DOWN from orphan MOVE packets.
        if (idx >= 0) {
          g_touch_state.slots[idx].px = px;
          g_touch_state.slots[idx].py = py;
          slot_flags[idx] = POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
        }
      } else if (ev.phase == TOUCH_PHASE_UP || ev.phase == TOUCH_PHASE_CANCEL) {
        if (ev.phase == TOUCH_PHASE_CANCEL && ev.id == 0xFF) {
          for (size_t s = 0; s < kMaxTouchSlots; ++s) {
            if (g_touch_state.slots[s].active) {
              slot_flags[s] = POINTER_FLAG_UP | POINTER_FLAG_CANCELED;
              slot_release[s] = true;
            }
          }
        } else if (idx >= 0) {
          // Win32 InjectTouchInput requires UP/CANCEL coordinates to match the previous DOWN/UPDATE frame.
          slot_flags[idx] = (ev.phase == TOUCH_PHASE_CANCEL)
                                ? (POINTER_FLAG_UP | POINTER_FLAG_CANCELED)
                                : POINTER_FLAG_UP;
          slot_release[idx] = true;
        }
      }
    }

    for (size_t s = 0; s < kMaxTouchSlots; ++s) {
      if (slot_flags[s] == 0) continue;
      POINTER_TOUCH_INFO info{};
      const bool releasing = slot_release[s];
      populate_pointer_touch_info(
          info,
          static_cast<UINT32>(s),
          g_touch_state.slots[s].px,
          g_touch_state.slots[s].py,
          slot_flags[s],
          releasing ? 0U : 512U,
          &rect);
      frame.push_back(info);
      if (releasing) {
        g_touch_state.slots[s] = {};
      }
    }
    g_touch_state.refresh_active_flag_locked();
  }

  if (!frame.empty()) {
    if (!inject_fn(static_cast<UINT32>(frame.size()), frame.data())) {
      const DWORD err = ::GetLastError();
      std::lock_guard<std::mutex> lk(g_touch_state.mu);
      // Never blindly reset `initialized = false` on ERROR_INVALID_PARAMETER (87): repeatedly
      // calling InitializeTouchInjection on every frame floods win32k/DWM and freezes the desktop.
      g_touch_state.slots = {};
      g_touch_state.refresh_active_flag_locked();
      if (err == ERROR_NOT_READY || err == ERROR_INVALID_HANDLE) {
        g_touch_state.initialized = false;
      }
      const int64_t now_ms = steady_now_ms();
      if (g_touch_state.last_error_log_ms == 0 || (now_ms - g_touch_state.last_error_log_ms) >= 1000) {
        std::fprintf(
            stderr,
            "[touch] InjectTouchInput failed (err=%lu, count=%zu, flags0=0x%lx, pt0=(%ld,%ld), suppressed=%u)\n",
            err,
            frame.size(),
            frame[0].pointerInfo.pointerFlags,
            frame[0].pointerInfo.ptPixelLocation.x,
            frame[0].pointerInfo.ptPixelLocation.y,
            g_touch_state.suppressed_error_logs);
        g_touch_state.last_error_log_ms = now_ms;
        g_touch_state.suppressed_error_logs = 0;
      } else {
        g_touch_state.suppressed_error_logs += 1;
      }
    } else {
      std::lock_guard<std::mutex> lk(g_touch_state.mu);
      g_touch_state.last_inject_ok_ms = steady_now_ms();
    }
  }
}

bool has_active_touch_contacts() {
  return g_touch_state.has_active_slots.load(std::memory_order_acquire);
}

bool is_touch_cursor_suppressed() {
  return g_touch_state.touch_cursor_suppressed.load(std::memory_order_acquire);
}

void tick_touch_keepalive() {
  if (!has_active_touch_contacts()) return;
  if (is_winlogon_desktop_active_early()) return;

  InitializeTouchInjectionFn init_fn = nullptr;
  InjectTouchInputFn inject_fn = nullptr;
  if (!resolve_touch_api(init_fn, inject_fn)) return;

  std::vector<POINTER_TOUCH_INFO> frame;
  frame.reserve(kMaxTouchSlots);
  bool stale_cancel = false;
  {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    if (!g_touch_state.initialized) {
      g_touch_state.slots = {};
      g_touch_state.refresh_active_flag_locked();
      return;
    }
    const int64_t now_ms = steady_now_ms();
    if (g_touch_state.last_client_event_ms > 0 && (now_ms - g_touch_state.last_client_event_ms) >= 15000) {
      stale_cancel = true;
    } else if (g_touch_state.last_inject_ok_ms > 0 && (now_ms - g_touch_state.last_inject_ok_ms) < 28) {
      return;
    }

    const DesktopRect* bounds_ptr = g_touch_state.has_last_rect ? &g_touch_state.last_rect : nullptr;
    for (size_t s = 0; s < kMaxTouchSlots; ++s) {
      if (!g_touch_state.slots[s].active) continue;
      POINTER_TOUCH_INFO info{};
      const DWORD flags = stale_cancel
                              ? (POINTER_FLAG_UP | POINTER_FLAG_CANCELED)
                              : (POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT);
      populate_pointer_touch_info(
          info,
          static_cast<UINT32>(s),
          g_touch_state.slots[s].px,
          g_touch_state.slots[s].py,
          flags,
          stale_cancel ? 0U : 512U,
          bounds_ptr);
      frame.push_back(info);
      if (stale_cancel) {
        g_touch_state.slots[s] = {};
      }
    }
    if (stale_cancel) {
      g_touch_state.refresh_active_flag_locked();
    }
  }

  if (frame.empty()) {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    g_touch_state.refresh_active_flag_locked();
    return;
  }

  ensure_input_desktop();
  if (inject_fn(static_cast<UINT32>(frame.size()), frame.data())) {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    g_touch_state.last_inject_ok_ms = steady_now_ms();
  } else {
    const DWORD err = ::GetLastError();
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    g_touch_state.slots = {};
    g_touch_state.refresh_active_flag_locked();
    if (err == ERROR_NOT_READY || err == ERROR_INVALID_HANDLE) {
      g_touch_state.initialized = false;
    }
    const int64_t now_ms = steady_now_ms();
    if (g_touch_state.last_error_log_ms == 0 || (now_ms - g_touch_state.last_error_log_ms) >= 1000) {
      std::fprintf(
          stderr,
          "[touch] keepalive InjectTouchInput failed (err=%lu, count=%zu, stale_cancel=%d)\n",
          err,
          frame.size(),
          stale_cancel ? 1 : 0);
      g_touch_state.last_error_log_ms = now_ms;
    }
  }
}

void inject_touch_frame(
    const DesktopRect& rect,
    const TouchContactEvent* contacts,
    size_t count,
    uint32_t stream_w,
    uint32_t stream_h) {
  if (!contacts || count == 0) return;
  ensure_input_desktop();

  if (is_winlogon_desktop_active_early()) {
    // Winlogon isolated desktop blocks InjectTouchInput; fall back to primary single-pointer mouse events.
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    const TouchContactEvent* target = nullptr;
    if (g_touch_state.winlogon_mouse_down) {
      for (size_t i = 0; i < count; ++i) {
        if (contacts[i].id == g_touch_state.winlogon_pointer_id) {
          target = &contacts[i];
          break;
        }
      }
    }
    if (!target) {
      target = &contacts[0];
    }
    if (target->phase == TOUCH_PHASE_DOWN) {
      g_touch_state.winlogon_mouse_down = true;
      g_touch_state.winlogon_pointer_id = target->id;
      inject_mouse_button(rect, 1, true, target->x, target->y, stream_w, stream_h);
    } else if (target->phase == TOUCH_PHASE_MOVE && g_touch_state.winlogon_mouse_down) {
      inject_mouse_move(rect, target->x, target->y, stream_w, stream_h);
    } else if ((target->phase == TOUCH_PHASE_UP || target->phase == TOUCH_PHASE_CANCEL) &&
               g_touch_state.winlogon_mouse_down) {
      inject_mouse_button(rect, 1, false, target->x, target->y, stream_w, stream_h);
      g_touch_state.winlogon_mouse_down = false;
    }
    return;
  }

  InitializeTouchInjectionFn init_fn = nullptr;
  InjectTouchInputFn inject_fn = nullptr;
  if (!resolve_touch_api(init_fn, inject_fn)) {
    return;
  }

  // Mark native touch pointer mode active BEFORE InjectTouchInput triggers Windows CURSOR_SUPPRESSED,
  // so DxgiCapturer does not invoke AttachThreadInput cursor probing (which synthesizes WM_MOUSEMOVE
  // and dismisses Chromium/Edge touch selection handles and quick menus ~500ms after WM_POINTERUP).
  g_touch_state.touch_cursor_suppressed.store(true, std::memory_order_release);

  // If the same contact id appears multiple times in one packet (e.g. DOWN followed by MOVE/UP),
  // split into sequential frames so each phase transition is delivered cleanly.
  size_t batch_start = 0;
  while (batch_start < count) {
    size_t batch_end = batch_start + 1;
    while (batch_end < count) {
      bool duplicate_id = false;
      for (size_t j = batch_start; j < batch_end; ++j) {
        if (contacts[j].id == contacts[batch_end].id) {
          duplicate_id = true;
          break;
        }
      }
      if (duplicate_id) break;
      ++batch_end;
    }
    inject_touch_frame_single_batch(
        rect,
        contacts + batch_start,
        batch_end - batch_start,
        stream_w,
        stream_h,
        init_fn,
        inject_fn);
    batch_start = batch_end;
  }
}

void cancel_active_touch_contacts_keep_suppressed() {
  std::vector<POINTER_TOUCH_INFO> cancel_frame;
  {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    for (size_t s = 0; s < kMaxTouchSlots; ++s) {
      if (!g_touch_state.slots[s].active) continue;
      POINTER_TOUCH_INFO info{};
      populate_pointer_touch_info(
          info,
          static_cast<UINT32>(s),
          g_touch_state.slots[s].px,
          g_touch_state.slots[s].py,
          POINTER_FLAG_UP | POINTER_FLAG_CANCELED,
          0U);
      cancel_frame.push_back(info);
      g_touch_state.slots[s] = {};
    }
    g_touch_state.refresh_active_flag_locked();
  }
  if (!cancel_frame.empty() && !is_winlogon_desktop_active_early()) {
    InitializeTouchInjectionFn init_fn = nullptr;
    InjectTouchInputFn inject_fn = nullptr;
    if (resolve_touch_api(init_fn, inject_fn)) {
      ensure_input_desktop();
      inject_fn(static_cast<UINT32>(cancel_frame.size()), cancel_frame.data());
    }
  }
}

void reset_touch_injection() {
  std::vector<POINTER_TOUCH_INFO> cancel_frame;
  {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    for (size_t s = 0; s < kMaxTouchSlots; ++s) {
      if (!g_touch_state.slots[s].active) continue;
      POINTER_TOUCH_INFO info{};
      populate_pointer_touch_info(
          info,
          static_cast<UINT32>(s),
          g_touch_state.slots[s].px,
          g_touch_state.slots[s].py,
          POINTER_FLAG_UP | POINTER_FLAG_CANCELED,
          0U);
      cancel_frame.push_back(info);
      g_touch_state.slots[s] = {};
    }
    g_touch_state.winlogon_mouse_down = false;
    g_touch_state.touch_cursor_suppressed.store(false, std::memory_order_release);
    g_touch_state.refresh_active_flag_locked();
  }
  if (!cancel_frame.empty() && !is_winlogon_desktop_active_early()) {
    InitializeTouchInjectionFn init_fn = nullptr;
    InjectTouchInputFn inject_fn = nullptr;
    if (resolve_touch_api(init_fn, inject_fn)) {
      ensure_input_desktop();
      inject_fn(static_cast<UINT32>(cancel_frame.size()), cancel_frame.data());
    }
  }
}

bool has_active_pen_state() {
  return g_pen_state.active_flag.load(std::memory_order_acquire);
}

void inject_pen_event(
    const DesktopRect& rect,
    const PenInputEvent& ev,
    uint32_t stream_w,
    uint32_t stream_h) {
  ensure_input_desktop();

  if (is_winlogon_desktop_active_early()) {
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    if (ev.phase == PEN_PHASE_HOVER) {
      inject_mouse_move(rect, ev.x, ev.y, stream_w, stream_h);
    } else if (ev.phase == PEN_PHASE_DOWN) {
      g_pen_state.winlogon_mouse_down = true;
      inject_mouse_button(rect, 1, true, ev.x, ev.y, stream_w, stream_h);
    } else if (ev.phase == PEN_PHASE_MOVE && g_pen_state.winlogon_mouse_down) {
      inject_mouse_move(rect, ev.x, ev.y, stream_w, stream_h);
    } else if ((ev.phase == PEN_PHASE_UP || ev.phase == PEN_PHASE_CANCEL || ev.phase == PEN_PHASE_HOVER_EXIT) &&
               g_pen_state.winlogon_mouse_down) {
      inject_mouse_button(rect, 1, false, ev.x, ev.y, stream_w, stream_h);
      g_pen_state.winlogon_mouse_down = false;
    }
    return;
  }

  CreateSyntheticPointerDeviceFn create_fn = nullptr;
  InjectSyntheticPointerInputFn inject_fn = nullptr;
  DestroySyntheticPointerDeviceFn destroy_fn = nullptr;
  if (!resolve_pen_api(create_fn, inject_fn, destroy_fn)) {
    return;
  }

  // Suppress AttachThreadInput cursor probing during native PT_PEN injection (just like PT_TOUCH),
  // while still allowing DXGI hardware pen cursor updates to stream cleanly.
  g_touch_state.touch_cursor_suppressed.store(true, std::memory_order_release);
  if (has_active_touch_contacts()) {
    cancel_active_touch_contacts_keep_suppressed();
  }

  LONG px = 0, py = 0;
  map_stream_point_to_screen_pixel(rect, ev.x, ev.y, stream_w, stream_h, px, py);

  std::vector<POINTER_TYPE_INFO> frames;
  frames.reserve(3);
  HSYNTHETICPOINTERDEVICE dev = nullptr;
  bool just_created = false;
  bool should_log_diag = false;
  {
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    const std::wstring desk_name = current_thread_desktop_name();
    const bool desktop_changed =
        g_pen_state.device != nullptr &&
        !desk_name.empty() &&
        _wcsicmp(desk_name.c_str(), g_pen_state.initialized_desktop.c_str()) != 0;
    if (desktop_changed) {
      destroy_fn(g_pen_state.device);
      g_pen_state.device = nullptr;
      g_pen_state.initialized_desktop.clear();
      g_pen_state.track.reset_tracking();
      g_pen_state.ts_clock.reset();
      g_pen_state.refresh_active_flag_locked();
    }
    if (g_pen_state.device == nullptr) {
      const int64_t now_ms = steady_now_ms();
      if (!desktop_changed && g_pen_state.last_init_attempt_ms > 0 &&
          (now_ms - g_pen_state.last_init_attempt_ms) < 3000) {
        return;
      }
      g_pen_state.last_init_attempt_ms = now_ms;
      HSYNTHETICPOINTERDEVICE created = create_fn(PT_PEN, 1, POINTER_FEEDBACK_DEFAULT);
      if (!created) {
        const DWORD init_err = ::GetLastError();
        std::fprintf(stderr, "[pen] CreateSyntheticPointerDevice(PT_PEN) failed (err=%lu, desktop=%ls)\n",
                     init_err,
                     desk_name.empty() ? L"?" : desk_name.c_str());
        std::fflush(stderr);
        return;
      }
      std::fprintf(stderr, "[pen] CreateSyntheticPointerDevice(PT_PEN) ok (dev=0x%p, desktop=%ls)\n",
                   created,
                   desk_name.empty() ? L"?" : desk_name.c_str());
      std::fflush(stderr);
      g_pen_state.device = created;
      g_pen_state.initialized_desktop = desk_name;
      g_pen_state.track.reset_tracking();
      g_pen_state.ts_clock.reset();
      g_pen_state.refresh_active_flag_locked();
      just_created = true;
    }

    dev = g_pen_state.device;
    const int64_t now_steady_ms = steady_now_ms();
    g_pen_state.last_client_event_ms = now_steady_ms;
    const bool was_in_range = g_pen_state.track.in_range;
    plan_pen_transition(g_pen_state.track, ev, px, py, frames);
    if (!frames.empty()) {
      g_pen_state.ts_clock.assign_event_timestamps(
          frames,
          ev.has_event_time,
          ev.event_time_ms,
          ::timeGetTime(),
          now_steady_ms,
          ev.phase);
    }
    g_pen_state.refresh_active_flag_locked();

    if (ev.phase == PEN_PHASE_DOWN) {
      g_pen_state.stroke_move_logged = false;
      g_pen_state.hover_enter_logged = true;
    } else if (ev.phase == PEN_PHASE_HOVER_EXIT || ev.phase == PEN_PHASE_CANCEL) {
      g_pen_state.hover_enter_logged = false;
      g_pen_state.stroke_move_logged = false;
    }
    if (g_pen_state.diag_logs_emitted < 80) {
      if (ev.phase == PEN_PHASE_DOWN || ev.phase == PEN_PHASE_UP ||
          ev.phase == PEN_PHASE_HOVER_EXIT || ev.phase == PEN_PHASE_CANCEL) {
        should_log_diag = true;
      } else if (ev.phase == PEN_PHASE_HOVER && (!was_in_range || !g_pen_state.hover_enter_logged)) {
        g_pen_state.hover_enter_logged = true;
        should_log_diag = true;
      } else if (ev.phase == PEN_PHASE_MOVE && !g_pen_state.stroke_move_logged && !frames.empty()) {
        g_pen_state.stroke_move_logged = true;
        should_log_diag = true;
      }
      if (should_log_diag) {
        g_pen_state.diag_logs_emitted += 1;
      }
    }
  }

  bool all_ok = true;
  DWORD last_err = 0;
  for (size_t i = 0; i < frames.size(); ++i) {
    const auto& frame = frames[i];
    if (!inject_fn(dev, &frame, 1)) {
      all_ok = false;
      last_err = ::GetLastError();
      const DWORD err = last_err;
      std::lock_guard<std::mutex> lk(g_pen_state.mu);
      g_pen_state.track.reset_tracking();
      g_pen_state.refresh_active_flag_locked();
      if ((err == ERROR_NOT_READY || err == ERROR_INVALID_HANDLE) && g_pen_state.device == dev) {
        destroy_fn(g_pen_state.device);
        g_pen_state.device = nullptr;
        g_pen_state.initialized_desktop.clear();
        g_pen_state.ts_clock.reset();
      }
      const int64_t now_ms = steady_now_ms();
      if (g_pen_state.last_error_log_ms == 0 || (now_ms - g_pen_state.last_error_log_ms) >= 1000) {
        std::fprintf(
            stderr,
            "[pen] InjectSyntheticPointerInput failed (err=%lu, phase=%u, flags=0x%lx, penFlags=0x%lx, pt=(%ld,%ld), suppressed=%u)\n",
            err,
            static_cast<unsigned>(ev.phase),
            static_cast<unsigned long>(frame.penInfo.pointerInfo.pointerFlags),
            static_cast<unsigned long>(frame.penInfo.penFlags),
            frame.penInfo.pointerInfo.ptPixelLocation.x,
            frame.penInfo.pointerInfo.ptPixelLocation.y,
            g_pen_state.suppressed_error_logs);
        std::fflush(stderr);
        g_pen_state.last_error_log_ms = now_ms;
        g_pen_state.suppressed_error_logs = 0;
      } else {
        g_pen_state.suppressed_error_logs += 1;
      }
      break;
    } else {
      std::lock_guard<std::mutex> lk(g_pen_state.mu);
      g_pen_state.last_inject_ok_ms = steady_now_ms();
      // When the synthetic pen VHF device was just created on a cold DOWN, pause briefly after
      // the leading HOVER frame so win32k finishes binding the virtual pen before POINTER_FLAG_DOWN.
      if (just_created && i + 1 < frames.size() &&
          (frame.penInfo.pointerInfo.pointerFlags & POINTER_FLAG_INCONTACT) == 0 &&
          (frames[i + 1].penInfo.pointerInfo.pointerFlags & POINTER_FLAG_DOWN) != 0) {
        ::Sleep(20);
      }
    }
  }
  if (should_log_diag) {
    std::fprintf(
        stderr,
        "[pen] rx phase=%u flags=0x%02x stream=(%u,%u) px=(%ld,%ld) pres=%u tilt=(%d,%d) frames=%zu ok=%d err=%lu\n",
        static_cast<unsigned>(ev.phase),
        static_cast<unsigned>(ev.flags),
        static_cast<unsigned>(ev.x),
        static_cast<unsigned>(ev.y),
        px,
        py,
        static_cast<unsigned>(ev.pressure),
        static_cast<int>(ev.tilt_x),
        static_cast<int>(ev.tilt_y),
        frames.size(),
        all_ok ? 1 : 0,
        last_err);
    std::fflush(stderr);
  }
}

void tick_pen_keepalive() {
  if (!has_active_pen_state()) return;
  if (is_winlogon_desktop_active_early()) return;

  CreateSyntheticPointerDeviceFn create_fn = nullptr;
  InjectSyntheticPointerInputFn inject_fn = nullptr;
  DestroySyntheticPointerDeviceFn destroy_fn = nullptr;
  if (!resolve_pen_api(create_fn, inject_fn, destroy_fn)) return;

  HSYNTHETICPOINTERDEVICE dev = nullptr;
  POINTER_TYPE_INFO frame{};
  bool have_frame = false;
  bool stale_end = false;
  {
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    if (!g_pen_state.device || (!g_pen_state.track.in_range && !g_pen_state.track.in_contact)) {
      g_pen_state.track.reset_tracking();
      g_pen_state.refresh_active_flag_locked();
      return;
    }
    const int64_t now_ms = steady_now_ms();
    const int64_t stale_limit_ms = g_pen_state.track.in_contact ? 15000 : 5000;
    if (g_pen_state.last_client_event_ms > 0 &&
        (now_ms - g_pen_state.last_client_event_ms) >= stale_limit_ms) {
      stale_end = true;
    } else if (g_pen_state.last_inject_ok_ms > 0 && (now_ms - g_pen_state.last_inject_ok_ms) < 120) {
      // Keep PT_PEN keepalive at 120ms (empirically verified safe against timeout) so brief
      // Wi-Fi jitter during active strokes never injects fake zero-velocity stationary samples.
      return;
    }

    dev = g_pen_state.device;
    if (stale_end) {
      const DWORD flags = g_pen_state.track.in_contact
                              ? (POINTER_FLAG_UP | POINTER_FLAG_CANCELED)
                              : POINTER_FLAG_UPDATE;
      populate_pointer_pen_info(
          frame, g_pen_state.track.last_px, g_pen_state.track.last_py, flags, 0, 0, 0, 0, 0);
      frame.penInfo.pointerInfo.dwTime = g_pen_state.ts_clock.next_for_keepalive(::timeGetTime(), now_ms);
      g_pen_state.track.reset_tracking();
      g_pen_state.refresh_active_flag_locked();
      have_frame = true;
    } else if (g_pen_state.track.in_contact) {
      populate_pointer_pen_info(
          frame,
          g_pen_state.track.last_px,
          g_pen_state.track.last_py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_UPDATE,
          g_pen_state.track.last_flags,
          g_pen_state.track.last_pressure,
          g_pen_state.track.last_tilt_x,
          g_pen_state.track.last_tilt_y,
          g_pen_state.track.last_rotation);
      frame.penInfo.pointerInfo.dwTime = g_pen_state.ts_clock.next_for_keepalive(::timeGetTime(), now_ms);
      have_frame = true;
    } else if (g_pen_state.track.in_range) {
      populate_pointer_pen_info(
          frame,
          g_pen_state.track.last_px,
          g_pen_state.track.last_py,
          POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE,
          g_pen_state.track.last_flags,
          0,
          g_pen_state.track.last_tilt_x,
          g_pen_state.track.last_tilt_y,
          g_pen_state.track.last_rotation);
      frame.penInfo.pointerInfo.dwTime = g_pen_state.ts_clock.next_for_keepalive(::timeGetTime(), now_ms);
      have_frame = true;
    }
  }

  if (!have_frame || !dev) return;

  ensure_input_desktop();
  if (inject_fn(dev, &frame, 1)) {
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    g_pen_state.last_inject_ok_ms = steady_now_ms();
  } else {
    const DWORD err = ::GetLastError();
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    g_pen_state.track.reset_tracking();
    g_pen_state.refresh_active_flag_locked();
    if ((err == ERROR_NOT_READY || err == ERROR_INVALID_HANDLE) && g_pen_state.device == dev) {
      destroy_fn(g_pen_state.device);
      g_pen_state.device = nullptr;
      g_pen_state.initialized_desktop.clear();
      g_pen_state.ts_clock.reset();
    }
    const int64_t now_ms = steady_now_ms();
    if (g_pen_state.last_error_log_ms == 0 || (now_ms - g_pen_state.last_error_log_ms) >= 1000) {
      std::fprintf(
          stderr,
          "[pen] keepalive InjectSyntheticPointerInput failed (err=%lu, stale_end=%d)\n",
          err,
          stale_end ? 1 : 0);
      std::fflush(stderr);
      g_pen_state.last_error_log_ms = now_ms;
    }
  }
}

void reset_pen_injection() {
  CreateSyntheticPointerDeviceFn create_fn = nullptr;
  InjectSyntheticPointerInputFn inject_fn = nullptr;
  DestroySyntheticPointerDeviceFn destroy_fn = nullptr;
  const bool has_api = resolve_pen_api(create_fn, inject_fn, destroy_fn);

  HSYNTHETICPOINTERDEVICE dev_to_destroy = nullptr;
  POINTER_TYPE_INFO cancel_frame{};
  bool send_cancel = false;
  {
    std::lock_guard<std::mutex> lk(g_pen_state.mu);
    dev_to_destroy = g_pen_state.device;
    if (dev_to_destroy && (g_pen_state.track.in_contact || g_pen_state.track.in_range)) {
      const DWORD flags = g_pen_state.track.in_contact
                              ? (POINTER_FLAG_UP | POINTER_FLAG_CANCELED)
                              : (POINTER_FLAG_UPDATE | POINTER_FLAG_CANCELED);
      populate_pointer_pen_info(
          cancel_frame, g_pen_state.track.last_px, g_pen_state.track.last_py, flags, 0, 0, 0, 0, 0);
      cancel_frame.penInfo.pointerInfo.dwTime =
          g_pen_state.ts_clock.next_for_keepalive(::timeGetTime(), steady_now_ms());
      send_cancel = true;
    }
    g_pen_state.device = nullptr;
    g_pen_state.initialized_desktop.clear();
    g_pen_state.winlogon_mouse_down = false;
    g_pen_state.diag_logs_emitted = 0;
    g_pen_state.hover_enter_logged = false;
    g_pen_state.stroke_move_logged = false;
    g_pen_state.track.reset_tracking();
    g_pen_state.ts_clock.reset();
    g_pen_state.refresh_active_flag_locked();
  }

  if (dev_to_destroy && has_api) {
    if (send_cancel && !is_winlogon_desktop_active_early()) {
      ensure_input_desktop();
      inject_fn(dev_to_destroy, &cancel_frame, 1);
    }
    destroy_fn(dev_to_destroy);
  }
}

namespace {

bool is_winlogon_desktop_active() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, DESKTOP_READOBJECTS);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
  }
  if (!desk) return false;
  std::wstring name = query_desktop_name(desk);
  ::CloseDesktop(desk);
  return !name.empty() && _wcsicmp(name.c_str(), L"Winlogon") == 0;
}

std::wstring query_foreground_exe_basename() {
  HWND fg = ::GetForegroundWindow();
  if (!fg) return {};
  DWORD pid = 0;
  ::GetWindowThreadProcessId(fg, &pid);
  if (pid == 0) return {};
  HANDLE proc = ::OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, pid);
  if (!proc) return {};
  wchar_t path[MAX_PATH]{};
  DWORD len = MAX_PATH;
  std::wstring base;
  if (::QueryFullProcessImageNameW(proc, 0, path, &len) && len > 0) {
    std::wstring full(path, len);
    size_t pos = full.find_last_of(L"\\/");
    base = (pos == std::wstring::npos) ? full : full.substr(pos + 1);
  }
  ::CloseHandle(proc);
  return base;
}

std::wstring utf8_to_utf16_secure(const std::string& s) {
  if (s.empty()) return {};
  int needed = ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (needed <= 0) return {};
  std::wstring out(static_cast<size_t>(needed), L'\0');
  ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), out.data(), needed);
  return out;
}

void inject_unicode_char(wchar_t ch) {
  INPUT in[2]{};
  in[0].type = INPUT_KEYBOARD;
  in[0].ki.wScan = static_cast<WORD>(ch);
  in[0].ki.dwFlags = KEYEVENTF_UNICODE;
  in[1] = in[0];
  in[1].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
  send_tagged_input(2, in);
}

void inject_unicode_surrogate_pair(wchar_t high, wchar_t low) {
  INPUT in[4]{};
  in[0].type = INPUT_KEYBOARD;
  in[0].ki.wScan = static_cast<WORD>(high);
  in[0].ki.dwFlags = KEYEVENTF_UNICODE;
  in[1].type = INPUT_KEYBOARD;
  in[1].ki.wScan = static_cast<WORD>(low);
  in[1].ki.dwFlags = KEYEVENTF_UNICODE;
  in[2] = in[0];
  in[2].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
  in[3] = in[1];
  in[3].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
  send_tagged_input(4, in);
}

std::string_view truncate_utf8_prefix(std::string_view s, size_t max_bytes) {
  if (s.size() <= max_bytes) return s;
  size_t cut = max_bytes;
  while (cut > 0 && (static_cast<uint8_t>(s[cut]) & 0xC0U) == 0x80U) {
    --cut;
  }
  return s.substr(0, cut);
}

void press_scancode_hold(uint16_t sc, bool extended, DWORD hold_ms) {
  inject_key_scancode(sc, true, extended);
  if (hold_ms > 0) {
    ::Sleep(hold_ms);
  }
  inject_key_scancode(sc, false, extended);
}

RECT get_primary_monitor_rect() {
  HMONITOR mon = ::MonitorFromPoint(POINT{0, 0}, MONITOR_DEFAULTTOPRIMARY);
  MONITORINFO mi{};
  mi.cbSize = sizeof(mi);
  if (mon && ::GetMonitorInfoW(mon, &mi)) {
    return mi.rcMonitor;
  }
  int w = std::max(640, ::GetSystemMetrics(SM_CXSCREEN));
  int h = std::max(480, ::GetSystemMetrics(SM_CYSCREEN));
  return RECT{0, 0, w, h};
}

void click_desktop_point(int px, int py) {
  ensure_input_desktop();
  int vx_origin = ::GetSystemMetrics(SM_XVIRTUALSCREEN);
  int vy_origin = ::GetSystemMetrics(SM_YVIRTUALSCREEN);
  int vx_width = std::max(1, ::GetSystemMetrics(SM_CXVIRTUALSCREEN));
  int vy_height = std::max(1, ::GetSystemMetrics(SM_CYVIRTUALSCREEN));
  double norm_x = ((static_cast<double>(px) - vx_origin) * 65535.0) / std::max(1, vx_width - 1);
  double norm_y = ((static_cast<double>(py) - vy_origin) * 65535.0) / std::max(1, vy_height - 1);
  LONG ax = static_cast<LONG>(std::clamp(norm_x + 0.5, 0.0, 65535.0));
  LONG ay = static_cast<LONG>(std::clamp(norm_y + 0.5, 0.0, 65535.0));

  INPUT mv{};
  mv.type = INPUT_MOUSE;
  mv.mi.dx = ax;
  mv.mi.dy = ay;
  mv.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
  send_tagged_input(1, &mv);
  ::Sleep(25);

  INPUT down{};
  down.type = INPUT_MOUSE;
  down.mi.dx = ax;
  down.mi.dy = ay;
  down.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK | MOUSEEVENTF_LEFTDOWN;
  send_tagged_input(1, &down);
  ::Sleep(35);

  INPUT up{};
  up.type = INPUT_MOUSE;
  up.mi.dx = ax;
  up.mi.dy = ay;
  up.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK | MOUSEEVENTF_LEFTUP;
  send_tagged_input(1, &up);
}

struct ScopedComInit {
  bool should_uninit = false;
  ScopedComInit() {
    HRESULT hr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    should_uninit = (hr == S_OK || hr == S_FALSE);
  }
  ~ScopedComInit() {
    if (should_uninit) {
      ::CoUninitialize();
    }
  }
};

struct LogonUiaProbe {
  bool uia_ready = false;
  bool edit_found = false;
  bool edit_is_password = false;
  bool edit_focused = false;
  RECT edit_rect{};
  Microsoft::WRL::ComPtr<IUIAutomationElement> edit_elem;

  bool ok_button_found = false;
  RECT ok_rect{};
};

bool probe_uia_in_window(IUIAutomation* uia, HWND hwnd, LogonUiaProbe& res) {
  if (!uia || !hwnd || !::IsWindow(hwnd)) return false;
  Microsoft::WRL::ComPtr<IUIAutomationElement> root;
  if (FAILED(uia->ElementFromHandle(hwnd, &root)) || !root) {
    return false;
  }
  res.uia_ready = true;

  VARIANT vtEdit{};
  vtEdit.vt = VT_I4;
  vtEdit.lVal = UIA_EditControlTypeId;
  Microsoft::WRL::ComPtr<IUIAutomationCondition> editCond;
  if (SUCCEEDED(uia->CreatePropertyCondition(UIA_ControlTypePropertyId, vtEdit, &editCond)) && editCond) {
    Microsoft::WRL::ComPtr<IUIAutomationElementArray> edits;
    if (SUCCEEDED(root->FindAll(TreeScope_Descendants, editCond.Get(), &edits)) && edits) {
      int len = 0;
      edits->get_Length(&len);
      for (int i = 0; i < len; ++i) {
        Microsoft::WRL::ComPtr<IUIAutomationElement> el;
        if (FAILED(edits->GetElement(i, &el)) || !el) continue;
        BOOL en = FALSE;
        BOOL off = TRUE;
        RECT rc{};
        el->get_CurrentIsEnabled(&en);
        el->get_CurrentIsOffscreen(&off);
        if (FAILED(el->get_CurrentBoundingRectangle(&rc))) continue;
        if (!en || off || (rc.right - rc.left) < 24 || (rc.bottom - rc.top) < 12) continue;

        BOOL is_pw = FALSE;
        BOOL hf = FALSE;
        el->get_CurrentIsPassword(&is_pw);
        el->get_CurrentHasKeyboardFocus(&hf);
        if (!res.edit_found || (is_pw && !res.edit_is_password)) {
          res.edit_found = true;
          res.edit_is_password = (is_pw != FALSE);
          res.edit_focused = (hf != FALSE);
          res.edit_rect = rc;
          res.edit_elem = el;
          if (res.edit_is_password) break;
        }
      }
    }
  }

  if (!res.edit_found && !res.ok_button_found) {
    VARIANT vtBtn{};
    vtBtn.vt = VT_I4;
    vtBtn.lVal = UIA_ButtonControlTypeId;
    Microsoft::WRL::ComPtr<IUIAutomationCondition> btnCond;
    if (SUCCEEDED(uia->CreatePropertyCondition(UIA_ControlTypePropertyId, vtBtn, &btnCond)) && btnCond) {
      Microsoft::WRL::ComPtr<IUIAutomationElementArray> btns;
      if (SUCCEEDED(root->FindAll(TreeScope_Descendants, btnCond.Get(), &btns)) && btns) {
        int len = 0;
        btns->get_Length(&len);
        for (int i = 0; i < len; ++i) {
          Microsoft::WRL::ComPtr<IUIAutomationElement> el;
          if (FAILED(btns->GetElement(i, &el)) || !el) continue;
          BOOL en = FALSE;
          BOOL off = TRUE;
          RECT rc{};
          el->get_CurrentIsEnabled(&en);
          el->get_CurrentIsOffscreen(&off);
          if (FAILED(el->get_CurrentBoundingRectangle(&rc))) continue;
          if (!en || off || (rc.right - rc.left) < 24 || (rc.bottom - rc.top) < 12) continue;

          BSTR bname = nullptr;
          if (SUCCEEDED(el->get_CurrentName(&bname)) && bname) {
            bool match_ok = (_wcsicmp(bname, L"确定") == 0 || _wcsicmp(bname, L"OK") == 0);
            ::SysFreeString(bname);
            if (match_ok) {
              res.ok_button_found = true;
              res.ok_rect = rc;
              break;
            }
          }
        }
      }
    }
  }
  return res.edit_found || res.ok_button_found;
}

struct DesktopUiaEnumCtx {
  IUIAutomation* uia = nullptr;
  HWND skip_hwnd = nullptr;
  LogonUiaProbe* res = nullptr;
  int checked = 0;
};

BOOL CALLBACK enum_winlogon_window_uia_proc(HWND hwnd, LPARAM lp) {
  auto* ctx = reinterpret_cast<DesktopUiaEnumCtx*>(lp);
  if (!ctx || !ctx->uia || !ctx->res || ctx->res->edit_found || ctx->checked >= 6) {
    return FALSE;
  }
  if (hwnd == ctx->skip_hwnd || !::IsWindowVisible(hwnd)) {
    return TRUE;
  }
  RECT rc{};
  if (!::GetWindowRect(hwnd, &rc) || (rc.right - rc.left) < 120 || (rc.bottom - rc.top) < 60) {
    return TRUE;
  }
  ++ctx->checked;
  if (probe_uia_in_window(ctx->uia, hwnd, *ctx->res) && ctx->res->edit_found) {
    return FALSE;
  }
  return TRUE;
}

LogonUiaProbe probe_logon_uia() {
  LogonUiaProbe res;
  ensure_input_desktop();

  Microsoft::WRL::ComPtr<IUIAutomation> uia;
  if (FAILED(::CoCreateInstance(CLSID_CUIAutomation, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&uia))) || !uia) {
    return res;
  }

  HWND fg = ::GetForegroundWindow();
  if (fg) {
    probe_uia_in_window(uia.Get(), fg, res);
  }
  if (!res.edit_found && is_winlogon_desktop_active()) {
    DesktopUiaEnumCtx ctx{uia.Get(), fg, &res, 0};
    ::EnumDesktopWindows(::GetThreadDesktop(::GetCurrentThreadId()), enum_winlogon_window_uia_proc, reinterpret_cast<LPARAM>(&ctx));
  }
  return res;
}

bool focus_and_confirm_edit(LogonUiaProbe& probe) {
  if (!probe.edit_found) {
    return false;
  }
  if (probe.edit_focused) {
    return true;
  }
  for (int click_try = 0; click_try < 2; ++click_try) {
    int cx = (probe.edit_rect.left + probe.edit_rect.right) / 2;
    int cy = (probe.edit_rect.top + probe.edit_rect.bottom) / 2;
    if (probe.edit_elem) {
      probe.edit_elem->SetFocus();
    }
    probe.edit_elem.Reset();
    click_desktop_point(cx, cy);
    ::Sleep(click_try == 0 ? 220 : 280);
    if (!is_windows_session_locked()) {
      return false;
    }
    LogonUiaProbe recheck = probe_logon_uia();
    if (!recheck.edit_found) {
      return false;
    }
    probe = std::move(recheck);
    if (probe.edit_focused) {
      return true;
    }
  }
  return false;
}

}  // namespace

bool is_windows_session_locked() {
  LPWSTR buf = nullptr;
  DWORD bytes = 0;
  bool wts_locked = false;
  if (::WTSQuerySessionInformationW(
          WTS_CURRENT_SERVER_HANDLE,
          WTS_CURRENT_SESSION,
          WTSSessionInfoEx,
          &buf,
          &bytes) &&
      buf && bytes >= sizeof(WTSINFOEXW)) {
    const auto* info = reinterpret_cast<const WTSINFOEXW*>(buf);
    if (info->Level == 1) {
      // On Windows 8/10/11: WTS_SESSIONSTATE_LOCK (0x0) = locked, WTS_SESSIONSTATE_UNLOCK (0x1) = unlocked.
      wts_locked = (info->Data.WTSInfoExLevel1.SessionFlags == WTS_SESSIONSTATE_LOCK);
    }
    ::WTSFreeMemory(buf);
  } else if (buf) {
    ::WTSFreeMemory(buf);
  }
  return wts_locked || is_winlogon_desktop_active();
}

bool lock_windows_workstation() {
  if (is_windows_session_locked()) {
    return true;
  }

  DWORD sid = ::WTSGetActiveConsoleSessionId();
  HANDLE user_tok = nullptr;
  if (sid != 0xFFFFFFFF && ::WTSQueryUserToken(sid, &user_tok) && user_tok) {
    wchar_t self_path[MAX_PATH]{};
    DWORD n = ::GetModuleFileNameW(nullptr, self_path, MAX_PATH);
    if (n > 0 && n < MAX_PATH) {
      std::wstring cmd = std::wstring(L"\"") + self_path + L"\" --lock-workstation";
      std::wstring desktop = L"winsta0\\default";
      STARTUPINFOW si{};
      si.cb = sizeof(si);
      si.lpDesktop = desktop.data();
      PROCESS_INFORMATION pi{};
      if (::CreateProcessAsUserW(
              user_tok,
              self_path,
              cmd.data(),
              nullptr,
              nullptr,
              FALSE,
              CREATE_NO_WINDOW,
              nullptr,
              nullptr,
              &si,
              &pi)) {
        ::WaitForSingleObject(pi.hProcess, 2000);
        ::CloseHandle(pi.hThread);
        ::CloseHandle(pi.hProcess);
        ::CloseHandle(user_tok);
        std::printf("[auth] locked active Windows session (sid=%lu)\n", sid);
        std::fflush(stdout);
        return true;
      }
    }
    ::CloseHandle(user_tok);
  }

  BOOL ok = ::LockWorkStation();
  std::printf("[auth] fallback LockWorkStation ok=%d\n", ok ? 1 : 0);
  std::fflush(stdout);
  return ok != FALSE;
}

void attempt_auto_unlock_with_password(std::string password_utf8, uint32_t initial_delay_ms) {
  auto wipe_utf8 = [&]() {
    if (!password_utf8.empty()) {
      ::SecureZeroMemory(password_utf8.data(), password_utf8.size());
      password_utf8.clear();
    }
  };

  if (password_utf8.empty()) {
    return;
  }

  if (initial_delay_ms > 0) {
    ::Sleep(initial_delay_ms);
  }

  // Wait briefly for lock/Winlogon transition if LockWorkStation ran moments earlier.
  for (int i = 0; i < 15 && !is_winlogon_desktop_active(); ++i) {
    ::Sleep(100);
    if (!is_windows_session_locked()) {
      std::printf("[auth] desktop already unlocked, skipping password entry\n");
      std::fflush(stdout);
      wipe_utf8();
      return;
    }
  }
  if (!is_windows_session_locked()) {
    std::printf("[auth] desktop already unlocked, skipping password entry\n");
    std::fflush(stdout);
    wipe_utf8();
    return;
  }

  ::SetThreadExecutionState(ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
  ensure_input_desktop();
  ScopedComInit com_init;

  // Wake display / dismiss sleep overlay with a tiny 1px relative pointer nudge.
  INPUT nudge{};
  nudge.type = INPUT_MOUSE;
  nudge.mi.dx = 1;
  nudge.mi.dy = 0;
  nudge.mi.dwFlags = MOUSEEVENTF_MOVE;
  send_tagged_input(1, &nudge);
  ::Sleep(150);

  if (!is_windows_session_locked()) {
    wipe_utf8();
    return;
  }

  ensure_input_desktop();
  std::wstring fg_before = query_foreground_exe_basename();
  std::printf("[auth] unlock start winlogon=%d fg=%ls settleMs=%u\n",
              is_winlogon_desktop_active() ? 1 : 0,
              fg_before.empty() ? L"<none>" : fg_before.c_str(),
              static_cast<unsigned>(initial_delay_ms));
  std::fflush(stdout);

  bool ready_to_type = false;
  bool clicked_curtain = false;
  for (int attempt = 0; attempt < 4 && !ready_to_type; ++attempt) {
    if (!is_windows_session_locked() || !is_winlogon_desktop_active()) {
      wipe_utf8();
      return;
    }

    LogonUiaProbe probe = probe_logon_uia();
    std::wstring cur_fg = query_foreground_exe_basename();
    std::printf("[auth] probe attempt=%d uia=%d edit=%d(pw=%d,focus=%d) ok_btn=%d fg=%ls\n",
                attempt,
                probe.uia_ready ? 1 : 0,
                probe.edit_found ? 1 : 0,
                probe.edit_is_password ? 1 : 0,
                probe.edit_focused ? 1 : 0,
                probe.ok_button_found ? 1 : 0,
                cur_fg.empty() ? L"<none>" : cur_fg.c_str());
    std::fflush(stdout);

    if (probe.edit_found) {
      if (focus_and_confirm_edit(probe)) {
        ready_to_type = true;
        break;
      }
      if (!is_windows_session_locked()) {
        wipe_utf8();
        return;
      }
      // If a curtain overlay intercepted the click, wait briefly for slide-up transition and re-check.
      ::Sleep(250);
      continue;
    }

    if (probe.ok_button_found) {
      int ox = (probe.ok_rect.left + probe.ok_rect.right) / 2;
      int oy = (probe.ok_rect.top + probe.ok_rect.bottom) / 2;
      probe = {};
      click_desktop_point(ox, oy);
      if (attempt > 0) {
        ::Sleep(80);
        press_scancode_hold(0x39, false, 35);
      }
      ::Sleep(450);
      continue;
    }

    probe = {};
    RECT pri = get_primary_monitor_rect();
    int pri_cx = pri.left + (pri.right - pri.left) / 2;
    int pri_qy = pri.top + (pri.bottom - pri.top) / 4;
    click_desktop_point(pri_cx, pri_qy);
    clicked_curtain = true;
    bool sent_space_this_attempt = false;
    if (attempt > 0) {
      ::Sleep(100);
      press_scancode_hold(0x39, false, 35);  // Space fallback alongside click
      sent_space_this_attempt = true;
    }
    for (int p = 0; p < 8; ++p) {
      ::Sleep(120);
      if (!is_windows_session_locked()) {
        wipe_utf8();
        return;
      }
      LogonUiaProbe fast = probe_logon_uia();
      if (fast.edit_found && (fast.edit_focused || p >= 2)) {
        if (focus_and_confirm_edit(fast)) {
          ready_to_type = true;
          break;
        }
        if (!is_windows_session_locked()) {
          wipe_utf8();
          return;
        }
      }
      if (!fast.edit_found && !fast.ok_button_found && !sent_space_this_attempt && p == 1) {
        press_scancode_hold(0x39, false, 35);
        sent_space_this_attempt = true;
      }
    }
  }

  if (!clicked_curtain && !ready_to_type) {
    RECT pri = get_primary_monitor_rect();
    click_desktop_point(pri.left + (pri.right - pri.left) / 2, pri.top + (pri.bottom - pri.top) / 4);
    ::Sleep(150);
    press_scancode_hold(0x39, false, 35);
    ::Sleep(650);
    LogonUiaProbe late = probe_logon_uia();
    if (late.edit_found && focus_and_confirm_edit(late)) {
      ready_to_type = true;
    }
  }

  ensure_input_desktop();
  std::wstring fg_exe = query_foreground_exe_basename();
  std::printf("[auth] unlock typing ready winlogon=%d fg=%ls uia_matched=%d\n",
              is_winlogon_desktop_active() ? 1 : 0,
              fg_exe.empty() ? L"<none>" : fg_exe.c_str(),
              ready_to_type ? 1 : 0);
  std::fflush(stdout);

  if (!is_windows_session_locked() || !is_winlogon_desktop_active()) {
    std::printf("[auth] session left Winlogon before unlock input; aborting password entry\n");
    std::fflush(stdout);
    wipe_utf8();
    return;
  }

  ensure_input_desktop();
  std::wstring pw16 = utf8_to_utf16_secure(password_utf8);
  wipe_utf8();
  if (pw16.empty()) {
    return;
  }

  auto wipe_pw16 = [&]() {
    if (!pw16.empty()) {
      ::SecureZeroMemory(pw16.data(), pw16.size() * sizeof(wchar_t));
      pw16.clear();
    }
  };

  // Release any potentially stuck modifiers, then clear the focused box with Ctrl+A + Backspace.
  inject_key_scancode(0x2A, false, false);  // LShift up
  inject_key_scancode(0x1D, false, false);  // LCtrl up
  inject_key_scancode(0x38, false, false);  // LAlt up
  ::Sleep(20);

  inject_key_scancode(0x1D, true, false);   // LCtrl down
  ::Sleep(15);
  inject_key_scancode(0x1E, true, false);   // A down
  ::Sleep(20);
  inject_key_scancode(0x1E, false, false);  // A up
  ::Sleep(15);
  inject_key_scancode(0x1D, false, false);  // LCtrl up
  ::Sleep(30);
  press_scancode_hold(0x0E, false, 20);     // Backspace
  ::Sleep(100);

  HKL us_hkl = ::LoadKeyboardLayoutW(L"00000409", KLF_NOTELLSHELL);
  if (!us_hkl) {
    us_hkl = ::GetKeyboardLayout(0);
  }
  const bool caps_on = (::GetKeyState(VK_CAPITAL) & 0x0001) != 0;

  for (size_t i = 0; i < pw16.size(); ++i) {
    if (!is_winlogon_desktop_active()) {
      wipe_pw16();
      return;
    }
    const wchar_t ch = pw16[i];
    if (ch >= 0x20 && ch <= 0x7E) {
      SHORT vk_res = ::VkKeyScanExW(ch, us_hkl);
      if (vk_res != -1 && (HIBYTE(vk_res) & 0x06) == 0) {
        BYTE vk = LOBYTE(vk_res);
        bool need_shift = (HIBYTE(vk_res) & 0x01) != 0;
        if (caps_on && ((ch >= L'a' && ch <= L'z') || (ch >= L'A' && ch <= L'Z'))) {
          need_shift = !need_shift;
        }
        UINT scan = ::MapVirtualKeyExW(vk, MAPVK_VK_TO_VSC_EX, us_hkl);
        if (scan != 0) {
          bool ext = ((scan >> 8) == 0xE0 || (scan >> 8) == 0xE1);
          uint16_t sc = static_cast<uint16_t>(scan & 0xFF);
          if (need_shift) {
            inject_key_scancode(0x2A, true, false);
            ::Sleep(10);
          }
          press_scancode_hold(sc, ext, 15);
          if (need_shift) {
            ::Sleep(10);
            inject_key_scancode(0x2A, false, false);
          }
          ::Sleep(20);
          continue;
        }
      }
    }
    inject_unicode_char(ch);
    ::Sleep(20);
  }

  wipe_pw16();
  ::Sleep(150);

  if (is_winlogon_desktop_active() && is_windows_session_locked()) {
    press_scancode_hold(0x1C, false, 25);  // Enter
    std::printf("[auth] submitted Windows unlock credentials\n");
    std::fflush(stdout);
    for (int w = 0; w < 15; ++w) {
      ::Sleep(100);
      if (!is_windows_session_locked() && !is_winlogon_desktop_active()) {
        std::printf("[auth] unlock confirmed on Default desktop (%dms)\n", (w + 1) * 100);
        std::fflush(stdout);
        break;
      }
    }
  }
}

void inject_text_utf8(std::string_view text_utf8) {
  if (text_utf8.empty()) return;
  constexpr size_t kMaxBytes = 64 * 1024;
  std::string_view bounded = truncate_utf8_prefix(text_utf8, kMaxBytes);
  std::wstring u16 = utf8_to_utf16_secure(std::string(bounded));
  if (u16.empty()) return;

  ensure_input_desktop();
  for (size_t i = 0; i < u16.size(); ++i) {
    wchar_t ch = u16[i];
    if (ch == L'\r') {
      if (i + 1 < u16.size() && u16[i + 1] == L'\n') {
        ++i;
      }
      press_scancode_hold(0x1C, false, 0);
      continue;
    }
    if (ch == L'\n') {
      press_scancode_hold(0x1C, false, 0);
      continue;
    }
    if (ch == L'\t') {
      press_scancode_hold(0x0F, false, 0);
      continue;
    }
    if (ch == L'\b') {
      press_scancode_hold(0x0E, false, 0);
      continue;
    }
    if (ch >= 0xD800 && ch <= 0xDBFF && (i + 1) < u16.size()) {
      wchar_t low = u16[i + 1];
      if (low >= 0xDC00 && low <= 0xDFFF) {
        inject_unicode_surrogate_pair(ch, low);
        ++i;
        continue;
      }
    }
    inject_unicode_char(ch);
  }
}

int run_text_input_self_test() {
  const std::string chinese_and_emoji = "\xE4\xBD\xA0\xE5\xA5\xBD\n\t\xF0\x9F\x9A\x80"; // "你好\n\t🚀"
  std::wstring u16 = utf8_to_utf16_secure(chinese_and_emoji);
  if (u16.size() != 6 || u16[0] != 0x4F60 || u16[1] != 0x597D || u16[2] != L'\n' ||
      u16[3] != L'\t' || u16[4] != 0xD83D || u16[5] != 0xDE80) {
    std::fprintf(stderr, "[text-test] FAILED utf8->utf16 decoding len=%zu\n", u16.size());
    return 1;
  }
  const std::string two_cjk = "\xE4\xBD\xA0\xE5\xA5\xBD"; // 6 bytes
  if (truncate_utf8_prefix(two_cjk, 4).size() != 3 || truncate_utf8_prefix(two_cjk, 6).size() != 6) {
    std::fprintf(stderr, "[text-test] FAILED utf8 boundary truncation\n");
    return 1;
  }
  std::printf("[text-test] PASS utf8->utf16 Chinese/newline/tab/surrogate-pair and boundary truncation\n");
  return 0;
}

struct CaretProbeSession::Impl {
  std::wstring attached_desktop;
  Microsoft::WRL::ComPtr<IUIAutomation> uia;
  OsCaretHoldTracker os_caret_hold{750};

  void sync_desktop_and_uia() {
    HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
    if (!desk) {
      desk = ::OpenInputDesktop(0, FALSE, MAXIMUM_ALLOWED);
    }
    if (desk) {
      std::wstring dst = query_desktop_name(desk);
      std::wstring cur = query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
      if (!dst.empty() && _wcsicmp(cur.c_str(), dst.c_str()) != 0) {
        uia.Reset();
        os_caret_hold.clear();
        if (::SetThreadDesktop(desk)) {
          attached_desktop = dst;
        }
      } else if (!dst.empty() && _wcsicmp(attached_desktop.c_str(), dst.c_str()) != 0) {
        uia.Reset();
        os_caret_hold.clear();
        attached_desktop = dst;
      }
      ::CloseDesktop(desk);
    }
    if (!uia) {
      ::CoCreateInstance(CLSID_CUIAutomation, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&uia));
    }
  }
};

CaretProbeSession::CaretProbeSession() : impl_(new Impl()) {}

CaretProbeSession::~CaretProbeSession() {
  delete impl_;
  impl_ = nullptr;
}

CaretFocusSample CaretProbeSession::probe(const DesktopRect& rect, uint32_t stream_w, uint32_t stream_h) {
  CaretFocusSample out{};
  if (!impl_) return out;

  impl_->sync_desktop_and_uia();

  GUITHREADINFO gti{};
  gti.cbSize = sizeof(GUITHREADINFO);
  const bool has_gti = (::GetGUIThreadInfo(0, &gti) != FALSE);

  HWND fg = ::GetForegroundWindow();
  DWORD fg_pid = 0;
  RECT fg_rc{};
  bool has_fg_rc = false;
  if (fg && ::IsWindow(fg)) {
    ::GetWindowThreadProcessId(fg, &fg_pid);
    if (::GetWindowRect(fg, &fg_rc) && fg_rc.right > fg_rc.left && fg_rc.bottom > fg_rc.top) {
      has_fg_rc = true;
    }
  }
  DWORD focus_pid = 0;
  if (has_gti && gti.hwndFocus && ::IsWindow(gti.hwndFocus)) {
    ::GetWindowThreadProcessId(gti.hwndFocus, &focus_pid);
  }

  Microsoft::WRL::ComPtr<IUIAutomationElement> focused;
  RECT focused_rc{};
  bool has_focused_rc = false;
  BOOL focused_enabled = FALSE;
  CONTROLTYPEID ctrl_type = 0;
  if (impl_->uia && SUCCEEDED(impl_->uia->GetFocusedElement(&focused)) && focused) {
    int uia_pid = 0;
    if (SUCCEEDED(focused->get_CurrentProcessId(&uia_pid)) && uia_pid > 0 &&
        (fg_pid != 0 || focus_pid != 0) &&
        static_cast<DWORD>(uia_pid) != fg_pid &&
        static_cast<DWORD>(uia_pid) != focus_pid) {
      focused.Reset();
    }
  }
  if (focused) {
    BOOL off = TRUE;
    if (SUCCEEDED(focused->get_CurrentIsOffscreen(&off)) && !off &&
        SUCCEEDED(focused->get_CurrentBoundingRectangle(&focused_rc)) &&
        focused_rc.right > focused_rc.left &&
        focused_rc.bottom > focused_rc.top) {
      has_focused_rc = true;
    }
    (void)focused->get_CurrentIsEnabled(&focused_enabled);
    (void)focused->get_CurrentControlType(&ctrl_type);
  }
  const RECT* focused_rc_ptr = has_focused_rc ? &focused_rc : nullptr;
  const int64_t now_ms = monotonic_ms_now();
  HWND msaa_hwnd = (has_gti && gti.hwndFocus) ? gti.hwndFocus : fg;
  HWND os_hold_hwnd = msaa_hwnd ? msaa_hwnd : (has_gti ? gti.hwndCaret : nullptr);

  // 1. Classic Win32 GUI caret (validated against dummy (0,0) frame placeholders).
  if (has_gti &&
      gti.hwndCaret &&
      ::IsWindowVisible(gti.hwndCaret) &&
      gti.rcCaret.bottom > gti.rcCaret.top) {
    POINT tl{gti.rcCaret.left, gti.rcCaret.top};
    POINT br{gti.rcCaret.right, gti.rcCaret.bottom};
    if (::ClientToScreen(gti.hwndCaret, &tl) && ::ClientToScreen(gti.hwndCaret, &br)) {
      RECT screen_rc{tl.x, tl.y, br.x, br.y};
      if (is_plausible_caret_rect(screen_rc, gti.hwndCaret, focused_rc_ptr, rect) &&
          map_screen_rect_to_caret_sample(screen_rc, rect, stream_w, stream_h, "gti", out)) {
        impl_->os_caret_hold.record_os_caret(os_hold_hwnd, out, now_ms);
        return out;
      }
    }
  }

  // 2. OS system caret via MSAA OBJID_CARET (Chromium/Electron AXSystemCaretWin, Qt6, Win32).
  // Preferred over UIA TextPattern2 because Electron/VSCode UIA GetCaretRange can jump to stale
  // or line-expanded header rects on IME candidate commit/punctuation while OBJID_CARET stays exact.
  if (try_msaa_objid_caret(msaa_hwnd, focused_rc_ptr, rect, stream_w, stream_h, "msaa-caret", out)) {
    impl_->os_caret_hold.record_os_caret(os_hold_hwnd, out, now_ms);
    return out;
  }

  // 3. UI Automation exact caret/selection (Windows Terminal, Win11 Notepad, LogonUI, WPF/WinUI3).
  Microsoft::WRL::ComPtr<IUIAutomationTextPattern2> text2;
  Microsoft::WRL::ComPtr<IUIAutomationTextPattern> text1;
  Microsoft::WRL::ComPtr<IUIAutomationTextRange> text2_range;
  Microsoft::WRL::ComPtr<IUIAutomationTextRange> text1_range;
  bool has_text_or_value = false;
  if (focused) {
    if (SUCCEEDED(focused->GetCurrentPatternAs(UIA_TextPattern2Id, IID_PPV_ARGS(&text2))) && text2) {
      has_text_or_value = true;
      BOOL is_active = FALSE;
      Microsoft::WRL::ComPtr<IUIAutomationTextRange> range;
      if (SUCCEEDED(text2->GetCaretRange(&is_active, &range)) && is_active && range) {
        text2_range = range;
        RECT rc{};
        if (extract_bounding_rect_from_uia_range(range.Get(), rc, /*allow_line_expand=*/false) &&
            is_plausible_uia_caret_range_width(rc) &&
            is_plausible_caret_rect(rc, nullptr, focused_rc_ptr, rect) &&
            map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, "uia-text2", out)) {
          return out;
        }
      }
    }

    if (SUCCEEDED(focused->GetCurrentPatternAs(UIA_TextPatternId, IID_PPV_ARGS(&text1))) && text1) {
      has_text_or_value = true;
      Microsoft::WRL::ComPtr<IUIAutomationTextRangeArray> sel;
      if (SUCCEEDED(text1->GetSelection(&sel)) && sel) {
        int len = 0;
        sel->get_Length(&len);
        if (len > 0) {
          Microsoft::WRL::ComPtr<IUIAutomationTextRange> range;
          if (SUCCEEDED(sel->GetElement(len - 1, &range)) && range) {
            text1_range = range;
            RECT rc{};
            if (extract_bounding_rect_from_uia_range(range.Get(), rc, /*allow_line_expand=*/false) &&
                is_plausible_caret_rect(rc, nullptr, focused_rc_ptr, rect) &&
                map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, "uia-text1", out)) {
              return out;
            }
          }
        }
      }
    }

    if (!has_text_or_value) {
      Microsoft::WRL::ComPtr<IUnknown> val_unk;
      if (SUCCEEDED(focused->GetCurrentPattern(UIA_ValuePatternId, &val_unk)) && val_unk) {
        has_text_or_value = true;
      }
    }
  }

  // 4. Relaxed MSAA OBJID_CARET validated against foreground window rect when UIA focused element
  // transiently bounced to a non-Edit container (e.g. Electron ARIA/webview node during IME commit).
  const bool focused_is_dedicated_edit =
      focused && has_focused_rc && focused_enabled &&
      (ctrl_type == UIA_EditControlTypeId || ctrl_type == UIA_ComboBoxControlTypeId);
  if (!focused_is_dedicated_edit &&
      has_fg_rc &&
      try_msaa_objid_caret(msaa_hwnd, &fg_rc, rect, stream_w, stream_h, "msaa-caret-fg", out)) {
    impl_->os_caret_hold.record_os_caret(os_hold_hwnd, out, now_ms);
    return out;
  }

  // 4b. Retain the recent OS caret on the exact same HWND across brief caret blink-off (~530ms)
  // and Electron/IME commit redraw (~50-150ms) gaps so lower-priority UIA line-expansion fallbacks
  // (e.g. VSCode uia-text1-line jumping to panel header y=175) never yank the remote viewport.
  if (impl_->os_caret_hold.try_hold_for_same_hwnd(os_hold_hwnd, now_ms, out)) {
    return out;
  }

  // 5. Compact focused UIA edit box (keeps caret anchored when MSAA caret blinks invisible).
  if (focused && has_focused_rc && focused_enabled &&
      try_map_compact_focused_input_box(focused_rc, ctrl_type, has_text_or_value, rect, stream_w, stream_h, out)) {
    return out;
  }

  // 6. Line-expanded UIA fallback (needed by Windows Terminal TextPattern1 where collapsed selection
  // returns empty bounding rects until expanded to TextUnit_Line). Prefer text1 over text2.
  if (text1_range) {
    RECT rc{};
    if (extract_bounding_rect_from_uia_range(text1_range.Get(), rc, /*allow_line_expand=*/true) &&
        is_plausible_caret_rect(rc, nullptr, focused_rc_ptr, rect) &&
        map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, "uia-text1-line", out)) {
      return out;
    }
  }
  if (text2_range) {
    RECT rc{};
    if (extract_bounding_rect_from_uia_range(text2_range.Get(), rc, /*allow_line_expand=*/true) &&
        is_plausible_caret_rect(rc, nullptr, focused_rc_ptr, rect) &&
        map_screen_rect_to_caret_sample(rc, rect, stream_w, stream_h, "uia-text2-line", out)) {
      return out;
    }
  }

  // 7. Bottom-docked rich chat/IM composer fallback (e.g. WeChat/QQ/Slack lower band).
  if (focused && has_focused_rc && focused_enabled &&
      try_map_composer_focused_input_box(focused_rc, ctrl_type, has_text_or_value, rect, stream_w, stream_h, out)) {
    return out;
  }

  return out;
}

uint8_t classify_windows_ime_mode(
    uint16_t primary_lang,
    bool is_ime_hkl,
    bool has_open_status,
    bool open_status,
    bool has_conv_mode,
    DWORD conv_mode,
    bool caps_lock) {
  (void)is_ime_hkl;
  if (primary_lang != LANG_CHINESE) {
    return IME_MODE_ENGLISH;
  }
  if (caps_lock) {
    // On Windows Chinese IMEs, active CapsLock forces uppercase English output.
    return IME_MODE_ENGLISH;
  }
  if (has_open_status && !open_status) {
    return IME_MODE_ENGLISH;
  }
  if (has_conv_mode) {
    return ((conv_mode & IME_CMODE_NATIVE) != 0) ? IME_MODE_CHINESE : IME_MODE_ENGLISH;
  }
  if (has_open_status && open_status) {
    return IME_MODE_CHINESE;
  }
  return IME_MODE_UNKNOWN;
}

uint8_t resolve_ime_toggle_target_mode(uint8_t requested_mode, uint8_t current_mode) {
  if (requested_mode == IME_MODE_ENGLISH || requested_mode == IME_MODE_CHINESE) {
    return requested_mode;
  }
  return (current_mode == IME_MODE_CHINESE) ? IME_MODE_ENGLISH : IME_MODE_CHINESE;
}

namespace {

struct WindowsImeTargetInfo {
  HWND target_hwnd = nullptr;
  HWND ime_wnd = nullptr;
  HKL hkl = nullptr;
  uint16_t primary_lang = 0;
  bool is_ime_hkl = false;
  bool caps_lock = false;
  bool has_open_status = false;
  bool open_status = false;
  bool has_conv_mode = false;
  DWORD conv_mode = 0;
};

WindowsImeTargetInfo query_foreground_ime_target() {
  WindowsImeTargetInfo info{};
  GUITHREADINFO gti{};
  gti.cbSize = sizeof(gti);
  const bool has_gti = (::GetGUIThreadInfo(0, &gti) != FALSE);
  HWND fg = ::GetForegroundWindow();

  HWND candidates[3]{
      has_gti ? gti.hwndFocus : nullptr,
      has_gti ? gti.hwndActive : nullptr,
      fg,
  };

  DWORD tid = 0;
  for (HWND h : candidates) {
    if (h && ::IsWindow(h)) {
      info.target_hwnd = h;
      tid = ::GetWindowThreadProcessId(h, nullptr);
      if (tid != 0) break;
    }
  }
  info.hkl = tid ? ::GetKeyboardLayout(tid) : ::GetKeyboardLayout(0);
  info.primary_lang = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(info.hkl)));
  info.is_ime_hkl = (info.hkl != nullptr) && (::ImmIsIME(info.hkl) != FALSE);
  info.caps_lock = (::GetKeyState(VK_CAPITAL) & 0x0001) != 0;

  if (info.primary_lang == LANG_CHINESE) {
    constexpr UINT kImcGetConversionMode = 0x0001;
    constexpr UINT kImcGetOpenStatus = 0x0005;
    for (HWND h : candidates) {
      if (h && ::IsWindow(h)) {
        HWND iw = ::ImmGetDefaultIMEWnd(h);
        if (iw && ::IsWindow(iw)) {
          info.ime_wnd = iw;
          break;
        }
      }
    }
    if (info.ime_wnd) {
      DWORD_PTR open_res = 0;
      if (::SendMessageTimeoutW(
              info.ime_wnd,
              WM_IME_CONTROL,
              kImcGetOpenStatus,
              0,
              SMTO_ABORTIFHUNG | SMTO_BLOCK,
              30,
              &open_res) != 0) {
        info.has_open_status = true;
        info.open_status = (open_res != 0);
      }
      DWORD_PTR conv_res = 0;
      if (::SendMessageTimeoutW(
              info.ime_wnd,
              WM_IME_CONTROL,
              kImcGetConversionMode,
              0,
              SMTO_ABORTIFHUNG | SMTO_BLOCK,
              30,
              &conv_res) != 0) {
        info.has_conv_mode = true;
        info.conv_mode = static_cast<DWORD>(conv_res);
      }
    }
  }
  return info;
}

HKL find_installed_chinese_ime_hkl() {
  const int count = ::GetKeyboardLayoutList(0, nullptr);
  if (count <= 0) return nullptr;
  std::vector<HKL> list(static_cast<size_t>(count));
  const int got = ::GetKeyboardLayoutList(count, list.data());
  HKL lang_fallback = nullptr;
  for (int i = 0; i < got; ++i) {
    HKL h = list[static_cast<size_t>(i)];
    if (!h) continue;
    const uint16_t pl = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(h)));
    if (pl == LANG_CHINESE && ::ImmIsIME(h)) {
      return h;
    }
    if (!lang_fallback && pl == LANG_CHINESE) {
      lang_fallback = h;
    }
  }
  if (lang_fallback) return lang_fallback;
  for (int i = 0; i < got; ++i) {
    if (list[static_cast<size_t>(i)] && ::ImmIsIME(list[static_cast<size_t>(i)])) {
      return list[static_cast<size_t>(i)];
    }
  }
  return nullptr;
}

void send_ctrl_space_tap() {
  inject_key_scancode(0x1D, true, false);  // LCtrl down
  ::Sleep(10);
  press_scancode_hold(0x39, false, 15);    // Space
  ::Sleep(10);
  inject_key_scancode(0x1D, false, false); // LCtrl up
}

}  // namespace

HostImeStateSample CaretProbeSession::probe_ime_state() {
  HostImeStateSample out{};
  if (!impl_) return out;

  impl_->sync_desktop_and_uia();
  const WindowsImeTargetInfo info = query_foreground_ime_target();
  out.caps_lock = info.caps_lock;
  out.conversion_open = info.open_status;
  out.mode = classify_windows_ime_mode(
      info.primary_lang,
      info.is_ime_hkl,
      info.has_open_status,
      info.open_status,
      info.has_conv_mode,
      info.conv_mode,
      info.caps_lock);
  return out;
}

void CaretProbeSession::toggle_ime_mode(uint8_t requested_mode) {
  if (!impl_) return;
  impl_->sync_desktop_and_uia();

  const HostImeStateSample before = probe_ime_state();
  const uint8_t desired = resolve_ime_toggle_target_mode(requested_mode, before.mode);
  const WindowsImeTargetInfo info = query_foreground_ime_target();

  constexpr UINT kImcSetConversionMode = 0x0002;
  constexpr UINT kImcSetOpenStatus = 0x0006;

  if (desired == IME_MODE_CHINESE) {
    if (info.caps_lock) {
      press_scancode_hold(0x3A, false, 15);  // CapsLock off
      ::Sleep(20);
    }
    if (info.primary_lang != LANG_CHINESE) {
      if (HKL zh_hkl = find_installed_chinese_ime_hkl(); zh_hkl && info.target_hwnd) {
        ::PostMessageW(info.target_hwnd, WM_INPUTLANGCHANGEREQUEST, 0, reinterpret_cast<LPARAM>(zh_hkl));
        ::Sleep(45);
      }
    }
    const WindowsImeTargetInfo after_layout = query_foreground_ime_target();
    if (after_layout.ime_wnd) {
      DWORD_PTR res = 0;
      ::SendMessageTimeoutW(
          after_layout.ime_wnd, WM_IME_CONTROL, kImcSetOpenStatus, 1,
          SMTO_ABORTIFHUNG | SMTO_BLOCK, 30, &res);
      const DWORD next_conv = after_layout.conv_mode | IME_CMODE_NATIVE | IME_CMODE_SYMBOL;
      ::SendMessageTimeoutW(
          after_layout.ime_wnd, WM_IME_CONTROL, kImcSetConversionMode, static_cast<LPARAM>(next_conv),
          SMTO_ABORTIFHUNG | SMTO_BLOCK, 30, &res);
      ::Sleep(25);
    }
    if (probe_ime_state().mode != IME_MODE_CHINESE) {
      const WindowsImeTargetInfo cur = query_foreground_ime_target();
      if (cur.primary_lang == LANG_CHINESE) {
        press_scancode_hold(0x2A, false, 15);  // LShift fallback
        ::Sleep(30);
        if (probe_ime_state().mode != IME_MODE_CHINESE) {
          send_ctrl_space_tap();
          ::Sleep(30);
        }
      }
    }
    return;
  }

  // desired == IME_MODE_ENGLISH
  if (info.primary_lang != LANG_CHINESE) {
    return;
  }
  if (info.ime_wnd) {
    DWORD_PTR res = 0;
    ::SendMessageTimeoutW(
        info.ime_wnd, WM_IME_CONTROL, kImcSetConversionMode, 0,
        SMTO_ABORTIFHUNG | SMTO_BLOCK, 30, &res);
    ::Sleep(25);
    if (probe_ime_state().mode != IME_MODE_ENGLISH) {
      ::SendMessageTimeoutW(
          info.ime_wnd, WM_IME_CONTROL, kImcSetOpenStatus, 0,
          SMTO_ABORTIFHUNG | SMTO_BLOCK, 30, &res);
      ::Sleep(25);
    }
  }
  if (probe_ime_state().mode != IME_MODE_ENGLISH) {
    press_scancode_hold(0x2A, false, 15);  // LShift fallback
    ::Sleep(30);
    if (probe_ime_state().mode != IME_MODE_ENGLISH) {
      send_ctrl_space_tap();
      ::Sleep(30);
    }
  }
}

int run_caret_probe_self_test() {
  DesktopRect mon{0, 0, 2800, 1752};
  CaretFocusSample sample{};

  // 1. Terminal prompt line near bottom of 2800x1752 screen maps accurately to stream coordinates (e.g. 1920x1200).
  RECT prompt_caret{260, 1590, 262, 1614};
  if (!map_screen_rect_to_caret_sample(prompt_caret, mon, 1920, 1200, "test", sample) ||
      !sample.valid || sample.y < 1100 || sample.y > 1110 || sample.height < 14 || sample.height > 20) {
    std::fprintf(stderr, "[caret-test] FAILED prompt scaling valid=%d x=%u y=%u h=%u\n",
                 sample.valid ? 1 : 0, sample.x, sample.y, sample.height);
    return 1;
  }

  // 2. Oversized container / full-screen pane (e.g. 2800x1752 desktop or giant pane) is strictly rejected (> 240px).
  RECT giant_pane{0, 0, 2800, 1752};
  CaretFocusSample rejected{};
  if (map_screen_rect_to_caret_sample(giant_pane, mon, 2800, 1752, "test", rejected) || rejected.valid) {
    std::fprintf(stderr, "[caret-test] FAILED oversized rect was not rejected\n");
    return 1;
  }

  // 3. Off-monitor focus on secondary monitor is rejected.
  RECT other_monitor{2810, 400, 2812, 424};
  CaretFocusSample offmon{};
  if (map_screen_rect_to_caret_sample(other_monitor, mon, 2800, 1752, "test", offmon) || offmon.valid) {
    std::fprintf(stderr, "[caret-test] FAILED off-monitor rect was not rejected\n");
    return 1;
  }

  // 4. Bottom-docked WeChat-like composer box [0, 1230, 2800, 1680] anchors in typing area (~1432), while full-screen Edit is rejected.
  RECT wechat_composer{0, 1230, 2800, 1680};
  CaretFocusSample composer_sample{};
  if (!try_map_focused_input_box(wechat_composer, UIA_DocumentControlTypeId, true, mon, 2800, 1752, composer_sample) ||
      !composer_sample.valid || composer_sample.y < 1300 || composer_sample.y > 1680) {
    std::fprintf(stderr, "[caret-test] FAILED bottom composer mapping valid=%d y=%u\n",
                 composer_sample.valid ? 1 : 0, composer_sample.y);
    return 1;
  }
  CaretFocusSample fullscreen_doc{};
  if (try_map_focused_input_box(giant_pane, UIA_DocumentControlTypeId, true, mon, 2800, 1752, fullscreen_doc) ||
      fullscreen_doc.valid) {
    std::fprintf(stderr, "[caret-test] FAILED fullscreen Document was not rejected\n");
    return 1;
  }

  // 5. Bogus (0,0) caret outside focused bottom composer must be rejected.
  RECT bogus_origin{0, 0, 1, 20};
  if (is_plausible_caret_rect(bogus_origin, nullptr, &wechat_composer, mon)) {
    std::fprintf(stderr, "[caret-test] FAILED out-of-focus origin caret was not rejected\n");
    return 1;
  }

  // 5b. Full-pane header line rect (e.g. VSCode 1200px wide line at y=150..175) must not qualify
  // as an exact UIA TextPattern2 caret rect, while narrow carets pass.
  RECT wide_header_line{1549, 150, 2749, 175};
  if (is_plausible_uia_caret_range_width(wide_header_line)) {
    std::fprintf(stderr, "[caret-test] FAILED wide full-line rect was accepted as exact uia-text2 caret\n");
    return 1;
  }
  RECT narrow_caret{1698, 1339, 1700, 1376};
  if (!is_plausible_uia_caret_range_width(narrow_caret)) {
    std::fprintf(stderr, "[caret-test] FAILED narrow caret rect was rejected by uia-text2 width check\n");
    return 1;
  }

  // 6. Debouncer holds transient valid->invalid flicker across IME/Electron commits while
  // allowing sustained invalid state after invalid_hold_ms.
  {
    CaretValidityDebouncer debouncer(450);
    CaretFocusSample emit{};
    CaretFocusSample editor_valid{true, 400, 900, 22, "uia-text2"};
    CaretFocusSample invalid_sample{false, 0, 0, 0, "none"};
    if (!debouncer.filter(editor_valid, 1000, emit) || !emit.valid) {
      std::fprintf(stderr, "[caret-test] FAILED debouncer initial valid pass-through\n");
      return 1;
    }
    if (debouncer.filter(invalid_sample, 1020, emit) ||
        debouncer.filter(invalid_sample, 1200, emit) ||
        debouncer.filter(invalid_sample, 1400, emit)) {
      std::fprintf(stderr, "[caret-test] FAILED debouncer emitted transient invalid inside hold window\n");
      return 1;
    }
    // Recovering valid sample resets pending invalid streak cleanly.
    CaretFocusSample recovered{true, 402, 900, 22, "uia-text2"};
    if (debouncer.filter(recovered, 1420, emit)) {
      std::fprintf(stderr, "[caret-test] FAILED debouncer emitted sub-tolerance valid jitter\n");
      return 1;
    }
    // New invalid streak held >= 450ms finally emits invalid.
    if (debouncer.filter(invalid_sample, 2000, emit) ||
        debouncer.filter(invalid_sample, 2300, emit) ||
        !debouncer.filter(invalid_sample, 2450, emit) ||
        emit.valid) {
      std::fprintf(stderr, "[caret-test] FAILED debouncer did not emit sustained invalid after hold window\n");
      return 1;
    }
  }

  // 6b. OsCaretHoldTracker bridges brief OS caret blink/IME commit invisibility on the same HWND,
  // clears immediately on HWND change, and expires once invisibility exceeds hold_ms.
  {
    OsCaretHoldTracker hold(750);
    HWND vscode_hwnd = reinterpret_cast<HWND>(static_cast<uintptr_t>(0x1001));
    HWND term_hwnd = reinterpret_cast<HWND>(static_cast<uintptr_t>(0x2002));
    CaretFocusSample live_os{true, 2140, 1412, 37, "msaa-caret", 1};
    CaretFocusSample held{};
    hold.record_os_caret(vscode_hwnd, live_os, 1000);
    if (!hold.try_hold_for_same_hwnd(vscode_hwnd, 1120, held) || !held.valid || held.y != 1412) {
      std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker did not hold within IME commit window\n");
      return 1;
    }
    if (!hold.try_hold_for_same_hwnd(vscode_hwnd, 1650, held) || held.y != 1412) {
      std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker did not hold across blink-off cycle\n");
      return 1;
    }
    if (hold.try_hold_for_same_hwnd(vscode_hwnd, 1750, held)) {
      std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker did not expire after hold_ms\n");
      return 1;
    }
    hold.record_os_caret(vscode_hwnd, live_os, 2000);
    if (hold.try_hold_for_same_hwnd(term_hwnd, 2050, held)) {
      std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker leaked across HWND switch\n");
      return 1;
    }
  }

  // 7. Live COM probe smoke check succeeds without crashing.
  CaretProbeSession session;
  (void)session.probe(mon, 2800, 1752);
  (void)session.probe_ime_state();

  // 8. Windows IME mode classification covers English HKL, Chinese native/alphanumeric, and CapsLock.
  if (classify_windows_ime_mode(LANG_ENGLISH, false, false, false, false, 0, false) != IME_MODE_ENGLISH ||
      classify_windows_ime_mode(LANG_CHINESE, true, true, true, true, IME_CMODE_NATIVE, false) != IME_MODE_CHINESE ||
      classify_windows_ime_mode(LANG_CHINESE, true, true, true, true, 0, false) != IME_MODE_ENGLISH ||
      classify_windows_ime_mode(LANG_CHINESE, true, true, false, true, IME_CMODE_NATIVE, false) != IME_MODE_ENGLISH ||
      classify_windows_ime_mode(LANG_CHINESE, true, true, true, true, IME_CMODE_NATIVE, true) != IME_MODE_ENGLISH ||
      classify_windows_ime_mode(LANG_CHINESE, true, false, false, false, 0, false) != IME_MODE_UNKNOWN ||
      resolve_ime_toggle_target_mode(IME_MODE_UNKNOWN, IME_MODE_CHINESE) != IME_MODE_ENGLISH ||
      resolve_ime_toggle_target_mode(IME_MODE_UNKNOWN, IME_MODE_ENGLISH) != IME_MODE_CHINESE ||
      resolve_ime_toggle_target_mode(IME_MODE_CHINESE, IME_MODE_CHINESE) != IME_MODE_CHINESE ||
      resolve_ime_toggle_target_mode(IME_MODE_ENGLISH, IME_MODE_CHINESE) != IME_MODE_ENGLISH) {
    std::fprintf(stderr, "[caret-test] FAILED Windows IME mode classification\n");
    return 1;
  }

  std::printf("[caret-test] PASS caret stream mapping, bottom-composer anchor, dummy-origin rejection, off-monitor guard, debounce, and live probe\n");
  return 0;
}

int run_touch_mapping_self_test() {
  LONG px = 0, py = 0;
  DesktopRect right_ext{1920, 0, 2800, 1752};
  map_stream_point_to_screen_pixel(right_ext, 0, 0, 2800, 1752, px, py);
  if (px != 1920 || py != 0) {
    std::fprintf(stderr, "[touch-test] FAILED right-origin mapping (%ld,%ld)\n", px, py);
    return 1;
  }
  map_stream_point_to_screen_pixel(right_ext, 1400, 876, 2800, 1752, px, py);
  if (px != 3320 || py != 876) {
    std::fprintf(stderr, "[touch-test] FAILED right-center mapping (%ld,%ld)\n", px, py);
    return 1;
  }
  map_stream_point_to_screen_pixel(right_ext, 2800, 1752, 2800, 1752, px, py);
  if (px != 4719 || py != 1751) {
    std::fprintf(stderr, "[touch-test] FAILED right-edge clamp (%ld,%ld)\n", px, py);
    return 1;
  }

  // Negative left/top origins must map accurately into negative screen space.
  DesktopRect left_portrait{-1752, 0, 1752, 2800};
  map_stream_point_to_screen_pixel(left_portrait, 0, 0, 1752, 2800, px, py);
  if (px != -1752 || py != 0) {
    std::fprintf(stderr, "[touch-test] FAILED negative left-origin mapping (%ld,%ld)\n", px, py);
    return 1;
  }
  map_stream_point_to_screen_pixel(left_portrait, 876, 1400, 1752, 2800, px, py);
  if (px != -876 || py != 1400) {
    std::fprintf(stderr, "[touch-test] FAILED negative left-center mapping (%ld,%ld)\n", px, py);
    return 1;
  }
  map_stream_point_to_screen_pixel(left_portrait, 1752, 2800, 1752, 2800, px, py);
  if (px != -1 || py != 2799) {
    std::fprintf(stderr, "[touch-test] FAILED negative left-edge clamp (%ld,%ld)\n", px, py);
    return 1;
  }

  DesktopRect top_ext{0, -1752, 2800, 1752};
  map_stream_point_to_screen_pixel(top_ext, 1400, 876, 2800, 1752, px, py);
  if (px != 1400 || py != -876) {
    std::fprintf(stderr, "[touch-test] FAILED negative top mapping (%ld,%ld)\n", px, py);
    return 1;
  }

  DesktopRect bottom_ext{0, 1080, 2800, 1752};
  map_stream_point_to_screen_pixel(bottom_ext, 0, 0, 2800, 1752, px, py);
  if (px != 0 || py != 1080) {
    std::fprintf(stderr, "[touch-test] FAILED bottom-origin mapping (%ld,%ld)\n", px, py);
    return 1;
  }

  POINTER_TOUCH_INFO edge_info{};
  populate_pointer_touch_info(
      edge_info,
      0,
      right_ext.left,
      right_ext.top,
      POINTER_FLAG_DOWN | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT,
      512U,
      &right_ext);
  if (edge_info.rcContact.left < right_ext.left ||
      edge_info.rcContact.top < right_ext.top ||
      edge_info.rcContact.right > right_ext.left + right_ext.width - 1 ||
      edge_info.rcContact.bottom > right_ext.top + right_ext.height - 1 ||
      edge_info.pointerInfo.ptPixelLocationRaw.x != 0 ||
      edge_info.pointerInfo.ptPixelLocationRaw.y != 0 ||
      edge_info.rcContactRaw.left != 0 ||
      edge_info.rcContactRaw.top != 0 ||
      edge_info.rcContactRaw.right != 0 ||
      edge_info.rcContactRaw.bottom != 0) {
    std::fprintf(stderr, "[touch-test] FAILED touch contact bounds clamp or non-zero raw fields\n");
    return 1;
  }

  std::printf("[touch-test] PASS extended monitor touch pixel mapping across right/left/top/bottom quadrants\n");
  return 0;
}

int run_pen_mapping_self_test() {
  CreateSyntheticPointerDeviceFn create_fn = nullptr;
  InjectSyntheticPointerInputFn inject_fn = nullptr;
  DestroySyntheticPointerDeviceFn destroy_fn = nullptr;
  if (!resolve_pen_api(create_fn, inject_fn, destroy_fn)) {
    std::fprintf(stderr, "[pen-test] FAILED user32 synthetic pointer APIs not exported\n");
    return 1;
  }

  // 1. Verify full hover -> down -> move -> up (back to hover) -> inverted flip -> hover exit state machine.
  PenTrackState st{};
  std::vector<POINTER_TYPE_INFO> frames;

  PenInputEvent hover_ev{};
  hover_ev.phase = PEN_PHASE_HOVER;
  hover_ev.flags = PEN_WIRE_FLAG_BARREL | PEN_WIRE_FLAG_HAS_TILT;
  hover_ev.tilt_x = 24;
  hover_ev.tilt_y = -18;
  plan_pen_transition(st, hover_ev, 400, 300, frames);
  if (frames.size() != 1 ||
      frames[0].type != PT_PEN ||
      frames[0].penInfo.pointerInfo.pointerType != PT_PEN ||
      frames[0].penInfo.pointerInfo.pointerId != 0 ||
      frames[0].penInfo.pointerInfo.pointerFlags != (POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE) ||
      frames[0].penInfo.penFlags != PEN_FLAG_BARREL ||
      frames[0].penInfo.penMask != (PEN_MASK_TILT_X | PEN_MASK_TILT_Y) ||
      frames[0].penInfo.tiltX != 24 ||
      frames[0].penInfo.tiltY != -18 ||
      frames[0].penInfo.pressure != 0 ||
      frames[0].penInfo.pointerInfo.ptPixelLocationRaw.x != 0 ||
      frames[0].penInfo.pointerInfo.ptPixelLocationRaw.y != 0) {
    std::fprintf(stderr, "[pen-test] FAILED hover enter frame validation\n");
    return 1;
  }

  // 1a. Cold DOWN from idle emits leading hover enter + DOWN at the touchdown point.
  {
    PenTrackState cold{};
    PenInputEvent cold_down{};
    cold_down.phase = PEN_PHASE_DOWN;
    cold_down.flags = PEN_WIRE_FLAG_HAS_PRESSURE;
    cold_down.pressure = 500;
    plan_pen_transition(cold, cold_down, 320, 240, frames);
    if (frames.size() != 2 ||
        frames[0].penInfo.pointerInfo.pointerFlags != (POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE) ||
        frames[0].penInfo.pointerInfo.ptPixelLocation.x != 320 ||
        frames[0].penInfo.pointerInfo.ptPixelLocation.y != 240 ||
        frames[1].penInfo.pointerInfo.pointerFlags !=
            (POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_DOWN) ||
        frames[1].penInfo.pressure != 500) {
      std::fprintf(stderr, "[pen-test] FAILED cold down pre-hover frame validation\n");
      return 1;
    }
  }

  // 1b. Hover -> DOWN at jumped coordinate emits hover-move + DOWN; DOWN at same hover coordinate emits single DOWN.
  PenInputEvent down_ev{};
  down_ev.phase = PEN_PHASE_DOWN;
  down_ev.flags = PEN_WIRE_FLAG_HAS_PRESSURE | PEN_WIRE_FLAG_HAS_TILT;
  down_ev.pressure = 640;
  down_ev.tilt_x = 12;
  down_ev.tilt_y = 30;
  plan_pen_transition(st, down_ev, 410, 305, frames);
  if (frames.size() != 2 ||
      frames[0].penInfo.pointerInfo.pointerFlags != (POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE) ||
      frames[0].penInfo.pointerInfo.ptPixelLocation.x != 410 ||
      frames[0].penInfo.pointerInfo.ptPixelLocation.y != 305 ||
      frames[1].penInfo.pointerInfo.pointerFlags !=
          (POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_DOWN) ||
      frames[1].penInfo.pressure != 640 ||
      (frames[1].penInfo.penMask & PEN_MASK_PRESSURE) == 0 ||
      !st.in_contact || !st.in_range) {
    std::fprintf(stderr, "[pen-test] FAILED pen down frame validation\n");
    return 1;
  }

  // Zero pressure during contact must clamp to >= 1 so Windows Ink apps still register feather-light strokes.
  PenInputEvent move_ev{};
  move_ev.phase = PEN_PHASE_MOVE;
  move_ev.flags = PEN_WIRE_FLAG_HAS_PRESSURE | PEN_WIRE_FLAG_BARREL | PEN_WIRE_FLAG_INVERTED;
  move_ev.pressure = 0;
  plan_pen_transition(st, move_ev, 450, 320, frames);
  if (frames.size() != 1 ||
      frames[0].penInfo.pointerInfo.pointerFlags !=
          (POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT | POINTER_FLAG_UPDATE) ||
      frames[0].penInfo.pressure != 1 ||
      (frames[0].penInfo.penFlags & PEN_FLAG_BARREL) == 0 ||
      (frames[0].penInfo.penFlags & PEN_FLAG_INVERTED) != 0) {
    std::fprintf(stderr, "[pen-test] FAILED pen move pressure clamp / mid-stroke invert lock\n");
    return 1;
  }

  // UP preserves last contact pixel location and returns smoothly to hover range.
  PenInputEvent up_ev{};
  up_ev.phase = PEN_PHASE_UP;
  plan_pen_transition(st, up_ev, 999, 999, frames);
  if (frames.size() != 1 ||
      frames[0].penInfo.pointerInfo.pointerFlags != (POINTER_FLAG_INRANGE | POINTER_FLAG_UP) ||
      frames[0].penInfo.pointerInfo.ptPixelLocation.x != 450 ||
      frames[0].penInfo.pointerInfo.ptPixelLocation.y != 320 ||
      st.in_contact || !st.in_range) {
    std::fprintf(stderr, "[pen-test] FAILED pen up -> hover transition\n");
    return 1;
  }

  // Flipping to inverted eraser while hovering must emit clean depart + inverted hover enter.
  PenInputEvent inv_hover{};
  inv_hover.phase = PEN_PHASE_HOVER;
  inv_hover.flags = PEN_WIRE_FLAG_INVERTED | PEN_WIRE_FLAG_ERASER;
  plan_pen_transition(st, inv_hover, 460, 330, frames);
  if (frames.size() != 2 ||
      frames[0].penInfo.pointerInfo.pointerFlags != POINTER_FLAG_UPDATE ||
      frames[0].penInfo.penFlags != PEN_FLAG_NONE ||
      frames[1].penInfo.pointerInfo.pointerFlags != (POINTER_FLAG_INRANGE | POINTER_FLAG_UPDATE) ||
      frames[1].penInfo.penFlags != PEN_FLAG_INVERTED) {
    std::fprintf(stderr, "[pen-test] FAILED inverted hover flip transition\n");
    return 1;
  }

  // Inverted eraser contact at the same hover point emits a single DOWN with PEN_FLAG_INVERTED | PEN_FLAG_ERASER.
  PenInputEvent eraser_down{};
  eraser_down.phase = PEN_PHASE_DOWN;
  eraser_down.flags = PEN_WIRE_FLAG_INVERTED | PEN_WIRE_FLAG_ERASER | PEN_WIRE_FLAG_HAS_PRESSURE;
  eraser_down.pressure = 500;
  plan_pen_transition(st, eraser_down, 460, 330, frames);
  if (frames.size() != 1 ||
      frames[0].penInfo.penFlags != (PEN_FLAG_INVERTED | PEN_FLAG_ERASER)) {
    std::fprintf(stderr, "[pen-test] FAILED inverted eraser contact flags\n");
    return 1;
  }

  // Hover exit while still in contact departs cleanly with POINTER_FLAG_UP.
  PenInputEvent exit_ev{};
  exit_ev.phase = PEN_PHASE_HOVER_EXIT;
  plan_pen_transition(st, exit_ev, 0, 0, frames);
  if (frames.size() != 1 ||
      frames[0].penInfo.pointerInfo.pointerFlags != POINTER_FLAG_UP ||
      st.in_contact || st.in_range) {
    std::fprintf(stderr, "[pen-test] FAILED hover exit while in contact\n");
    return 1;
  }

  // Orphan MOVE when not in contact emits nothing.
  plan_pen_transition(st, move_ev, 500, 500, frames);
  if (!frames.empty()) {
    std::fprintf(stderr, "[pen-test] FAILED orphan move must be ignored\n");
    return 1;
  }

  // 1c. Verify monotonic hardware dwTime clock preserves client spacing across 0ms bursts
  //     and enforces >= 4ms spacing for legacy 12-byte clients without timestamps.
  {
    PenTimestampClock clk{};
    std::vector<POINTER_TYPE_INFO> f2(2);
    clk.assign_event_timestamps(f2, true, 10000, 50000, 1000, PEN_PHASE_DOWN);
    if (f2[0].penInfo.pointerInfo.dwTime != 50000 || f2[1].penInfo.pointerInfo.dwTime != 50001) {
      std::fprintf(stderr, "[pen-test] FAILED multi-frame initial dwTime assignment\n");
      return 1;
    }
    std::vector<POINTER_TYPE_INFO> fm(1);
    // Simulate 3 MOVE packets arriving in a 0ms host burst with 8ms Android hardware cadence.
    clk.assign_event_timestamps(fm, true, 10008, 50001, 1001, PEN_PHASE_MOVE);
    const DWORD t1 = fm[0].penInfo.pointerInfo.dwTime;
    clk.assign_event_timestamps(fm, true, 10016, 50001, 1001, PEN_PHASE_MOVE);
    const DWORD t2 = fm[0].penInfo.pointerInfo.dwTime;
    clk.assign_event_timestamps(fm, true, 10024, 50001, 1001, PEN_PHASE_MOVE);
    const DWORD t3 = fm[0].penInfo.pointerInfo.dwTime;
    if (t1 != 50009 || t2 != 50017 || (t3 - t2) < 6 || (t3 - t2) > 8) {
      std::fprintf(stderr, "[pen-test] FAILED burst hardware dwTime pacing: %lu %lu %lu\n", t1, t2, t3);
      return 1;
    }
    // Even under heavy positive lead (> 250ms), soft PLL must never collapse MOVE dt below 6ms.
    clk.assign_event_timestamps(fm, true, 10032, 49500, 1002, PEN_PHASE_MOVE);
    const DWORD t4 = fm[0].penInfo.pointerInfo.dwTime;
    if ((t4 - t3) < 6) {
      std::fprintf(stderr, "[pen-test] FAILED soft PLL collapsed MOVE dt below 6ms: %lu\n", t4 - t3);
      return 1;
    }
    // Legacy client without hardware timestamp still advances by >= 6ms per MOVE burst.
    PenTimestampClock leg{};
    leg.assign_event_timestamps(fm, false, 0, 60000, 2000, PEN_PHASE_DOWN);
    leg.assign_event_timestamps(fm, false, 0, 60000, 2000, PEN_PHASE_MOVE);
    const DWORD l1 = fm[0].penInfo.pointerInfo.dwTime;
    leg.assign_event_timestamps(fm, false, 0, 60000, 2000, PEN_PHASE_MOVE);
    const DWORD l2 = fm[0].penInfo.pointerInfo.dwTime;
    if (l1 != 60006 || l2 != 60012) {
      std::fprintf(stderr, "[pen-test] FAILED legacy burst dwTime pacing: %lu %lu\n", l1, l2);
      return 1;
    }
  }

  // 2. Non-intrusive CreateSyntheticPointerDevice + DestroySyntheticPointerDevice lifecycle check (zero input injected).
  HSYNTHETICPOINTERDEVICE dev = create_fn(PT_PEN, 1, POINTER_FEEDBACK_DEFAULT);
  if (!dev) {
    std::fprintf(stderr, "[pen-test] FAILED CreateSyntheticPointerDevice(PT_PEN) err=%lu\n", ::GetLastError());
    return 1;
  }
  destroy_fn(dev);

  std::printf("[pen-test] PASS PT_PEN state transitions, pressure/tilt/barrel/eraser flags, and synthetic device lifecycle\n");
  return 0;
}

bool should_block_host_key(HostInputBlockFilterState& state, WPARAM wParam, const KBDLLHOOKSTRUCT& kb) {
  constexpr DWORD kInjectedKeyFlags = LLKHF_INJECTED | 0x02U;
  if (kb.dwExtraInfo == kLdqRemoteInputExtraInfo || (kb.flags & kInjectedKeyFlags) != 0) {
    return false;
  }
  const uint32_t vk = kb.vkCode;
  const bool is_up = (wParam == WM_KEYUP || wParam == WM_SYSKEYUP);
  const bool is_down = (wParam == WM_KEYDOWN || wParam == WM_SYSKEYDOWN);
  if (is_up) {
    if (vk < 256 && state.swallowed_vks[vk]) {
      state.swallowed_vks[vk] = false;
      return true;
    }
    return false;
  }
  if (is_down && vk < 256) {
    state.swallowed_vks[vk] = true;
  }
  return true;
}

bool should_block_host_mouse(HostInputBlockFilterState& state, WPARAM wParam, const MSLLHOOKSTRUCT& ms) {
  constexpr DWORD kInjectedMouseFlags = LLMHF_INJECTED | 0x02U;
  if (ms.dwExtraInfo == kLdqRemoteInputExtraInfo || (ms.flags & kInjectedMouseFlags) != 0) {
    return false;
  }
  const uint8_t bit = host_mouse_button_bit(wParam, ms.mouseData);
  const bool is_up = (wParam == WM_LBUTTONUP || wParam == WM_RBUTTONUP ||
                      wParam == WM_MBUTTONUP || wParam == WM_XBUTTONUP);
  if (is_up && bit != 0) {
    if ((state.swallowed_mouse_mask & bit) != 0) {
      state.swallowed_mouse_mask &= static_cast<uint8_t>(~bit);
      return true;
    }
    return false;
  }
  if (bit != 0) {
    state.swallowed_mouse_mask |= bit;
  }
  return true;
}

bool set_host_input_blocked(bool blocked) {
  return g_host_input_blocker.set_blocked(blocked);
}

bool set_host_cursor_confine(bool enabled, const RECT& rect) {
  return g_host_input_blocker.set_confine(enabled, rect);
}

bool is_host_input_blocked() {
  return g_block_all_input.load() && g_host_input_blocker.is_hooked();
}

int run_host_input_block_self_test() {
  HostInputBlockFilterState state;

  // 1. Remote injected keyboard & mouse events must pass cleanly.
  KBDLLHOOKSTRUCT remote_kb{};
  remote_kb.vkCode = 'A';
  remote_kb.flags = LLKHF_INJECTED;
  remote_kb.dwExtraInfo = kLdqRemoteInputExtraInfo;
  if (should_block_host_key(state, WM_KEYDOWN, remote_kb)) {
    std::fprintf(stderr, "[input-block-test] FAILED: blocked remote injected key\n");
    return 1;
  }

  KBDLLHOOKSTRUCT tag_only_kb{};
  tag_only_kb.vkCode = VK_RETURN;
  tag_only_kb.dwExtraInfo = kLdqRemoteInputExtraInfo;
  if (should_block_host_key(state, WM_KEYDOWN, tag_only_kb)) {
    std::fprintf(stderr, "[input-block-test] FAILED: blocked extraInfo-tagged key\n");
    return 1;
  }

  MSLLHOOKSTRUCT remote_ms{};
  remote_ms.flags = LLMHF_INJECTED;
  remote_ms.dwExtraInfo = kLdqRemoteInputExtraInfo;
  if (should_block_host_mouse(state, WM_LBUTTONDOWN, remote_ms) ||
      should_block_host_mouse(state, WM_MOUSEMOVE, remote_ms)) {
    std::fprintf(stderr, "[input-block-test] FAILED: blocked remote injected mouse event\n");
    return 1;
  }

  // 2. Physical keys/mouse presses must be blocked down+up, while pre-existing release passes once.
  KBDLLHOOKSTRUCT phys_shift{};
  phys_shift.vkCode = VK_LSHIFT;
  if (should_block_host_key(state, WM_KEYUP, phys_shift)) {
    std::fprintf(stderr, "[input-block-test] FAILED: expected pre-existing physical key-up passthrough\n");
    return 1;
  }

  KBDLLHOOKSTRUCT phys_k{};
  phys_k.vkCode = 'K';
  if (!should_block_host_key(state, WM_KEYDOWN, phys_k) ||
      !should_block_host_key(state, WM_KEYUP, phys_k)) {
    std::fprintf(stderr, "[input-block-test] FAILED: physical key press+release not blocked\n");
    return 1;
  }

  MSLLHOOKSTRUCT phys_ms{};
  if (should_block_host_mouse(state, WM_LBUTTONUP, phys_ms)) {
    std::fprintf(stderr, "[input-block-test] FAILED: expected pre-existing physical left-up passthrough\n");
    return 1;
  }
  if (!should_block_host_mouse(state, WM_MOUSEMOVE, phys_ms) ||
      !should_block_host_mouse(state, WM_MOUSEWHEEL, phys_ms) ||
      !should_block_host_mouse(state, WM_LBUTTONDOWN, phys_ms) ||
      !should_block_host_mouse(state, WM_LBUTTONUP, phys_ms)) {
    std::fprintf(stderr, "[input-block-test] FAILED: physical mouse move/wheel/click not blocked\n");
    return 1;
  }

  // 3. Real Win32 hook install/teardown lifecycle check.
  if (!set_host_input_blocked(true) || !is_host_input_blocked()) {
    std::fprintf(stderr, "[input-block-test] FAILED: live Win32 hook install failed\n");
    set_host_input_blocked(false);
    return 1;
  }
  set_host_input_blocked(false);
  if (is_host_input_blocked()) {
    std::fprintf(stderr, "[input-block-test] FAILED: live Win32 hook teardown failed\n");
    return 1;
  }

  std::printf("[input-block-test] PASS filter logic (remote allowed, physical blocked, no stuck modifiers) and hook lifecycle\n");
  return 0;
}

int run_mouse_move_coalesce_self_test() {
  const DesktopRect vscreen{
      ::GetSystemMetrics(SM_XVIRTUALSCREEN),
      ::GetSystemMetrics(SM_YVIRTUALSCREEN),
      std::max(1, ::GetSystemMetrics(SM_CXVIRTUALSCREEN)),
      std::max(1, ::GetSystemMetrics(SM_CYVIRTUALSCREEN))};
  const INPUT mid = build_absolute_mouse_move_input(vscreen, 960, 600, 1920, 1200);
  if (mid.type != INPUT_MOUSE) {
    std::fprintf(stderr, "[mouse-move-test] FAILED expected INPUT_MOUSE\n");
    return 1;
  }
  const DWORD requiredFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
  if ((mid.mi.dwFlags & requiredFlags) != requiredFlags) {
    std::fprintf(stderr, "[mouse-move-test] FAILED missing required move flags (0x%lx)\n", mid.mi.dwFlags);
    return 1;
  }
  if ((mid.mi.dwFlags & MOUSEEVENTF_MOVE_NOCOALESCE) != 0) {
    std::fprintf(stderr, "[mouse-move-test] FAILED MOUSEEVENTF_MOVE_NOCOALESCE must not be set\n");
    return 1;
  }
  if (mid.mi.dx < 32000 || mid.mi.dx > 33500 || mid.mi.dy < 32000 || mid.mi.dy > 33500) {
    std::fprintf(stderr, "[mouse-move-test] FAILED unexpected center mapping (%ld,%ld)\n", mid.mi.dx, mid.mi.dy);
    return 1;
  }

  std::printf("[mouse-move-test] PASS absolute mouse move allows win32k coalescing and maps coordinates cleanly\n");
  return 0;
}

int run_numlock_sync_self_test() {
  // 1. Numpad digit & decimal predicate matches only non-extended 0x47..0x53 numeric/decimal keys.
  const uint16_t numpad_codes[] = {0x47, 0x48, 0x49, 0x4B, 0x4C, 0x4D, 0x4F, 0x50, 0x51, 0x52, 0x53};
  for (uint16_t sc : numpad_codes) {
    if (!is_numpad_digit_or_decimal_scancode(sc, false) || is_numpad_digit_or_decimal_scancode(sc, true)) {
      std::fprintf(stderr, "[numlock-test] FAILED predicate for scancode 0x%02X\n", sc);
      return 1;
    }
  }
  // Dedicated non-numpad / non-toggle keypad keys must never match.
  const uint16_t non_numlock_codes[] = {0x1C, 0x35, 0x37, 0x45, 0x4A, 0x4E, 0x59, 0x1E};
  for (uint16_t sc : non_numlock_codes) {
    if (is_numpad_digit_or_decimal_scancode(sc, false) || is_numpad_digit_or_decimal_scancode(sc, true)) {
      std::fprintf(stderr, "[numlock-test] FAILED unexpected match for scancode 0x%02X\n", sc);
      return 1;
    }
  }

  // 2. State machine toggles once when mismatch exists, coalesces within grace window, and clears on OS catch-up.
  NumLockSyncTracker tracker;
  if (!tracker.should_toggle_before_key(0x50, false, true, true, true, false, 1000)) {
    std::fprintf(stderr, "[numlock-test] FAILED expected toggle when host NumLock is OFF and remote wants ON\n");
    return 1;
  }
  if (tracker.should_toggle_before_key(0x4F, false, true, true, true, false, 1015)) {
    std::fprintf(stderr, "[numlock-test] FAILED rapid repeat toggled twice before OS caught up\n");
    return 1;
  }
  // Key-up never triggers toggle.
  if (tracker.should_toggle_before_key(0x50, false, false, true, true, false, 1020)) {
    std::fprintf(stderr, "[numlock-test] FAILED key-up must not toggle NumLock\n");
    return 1;
  }
  // Once OS reflects ON, subsequent physical host flip back to OFF triggers fresh sync immediately.
  if (tracker.should_toggle_before_key(0x48, false, true, true, true, true, 1030)) {
    std::fprintf(stderr, "[numlock-test] FAILED toggled even though host already reached ON\n");
    return 1;
  }
  if (!tracker.should_toggle_before_key(0x48, false, true, true, true, false, 1040)) {
    std::fprintf(stderr, "[numlock-test] FAILED expected re-sync after host returned to OFF\n");
    return 1;
  }
  // After grace period expires without OS update, retry cleanly.
  if (!tracker.should_toggle_before_key(0x48, false, true, true, true, false, 1200)) {
    std::fprintf(stderr, "[numlock-test] FAILED expected retry after pending grace expiry\n");
    return 1;
  }
  // Legacy clients without has_numlock bit never trigger toggle.
  if (tracker.should_toggle_before_key(0x50, false, true, false, true, false, 2000)) {
    std::fprintf(stderr, "[numlock-test] FAILED legacy client without has_numlock must not toggle\n");
    return 1;
  }
  // Dedicated extended arrow key (Up = 0x48, extended = true) must never trigger toggle.
  if (tracker.should_toggle_before_key(0x48, true, true, true, true, false, 2010)) {
    std::fprintf(stderr, "[numlock-test] FAILED extended nav key must not toggle NumLock\n");
    return 1;
  }
  // Windows Viewer turning NumLock OFF forces host NumLock OFF too.
  if (!tracker.should_toggle_before_key(0x50, false, true, true, false, true, 2020)) {
    std::fprintf(stderr, "[numlock-test] FAILED expected toggle OFF when remote has NumLock OFF\n");
    return 1;
  }

  std::printf("[numlock-test] PASS numpad digit/decimal NumLock sync predicate and anti-double-toggle tracker\n");
  return 0;
}

int run_remote_modifier_cleanup_self_test() {
  RemoteModifierTracker tracker;
  tracker.on_key(0x2A, true, false);  // LShift down
  tracker.on_key(0x1D, true, true);   // RCtrl down
  tracker.on_key(0x1E, true, false);  // 'A' ignored
  tracker.on_key(0x2A, true, false);  // repeat LShift down stays idempotent
  tracker.on_key(0x1D, false, false); // LCtrl up must NOT clear RCtrl
  auto held1 = tracker.drain_held();
  if (held1.size() != 2 ||
      held1[0].scancode != 0x2A || held1[0].extended != false ||
      held1[1].scancode != 0x1D || held1[1].extended != true) {
    std::fprintf(stderr, "[mod-cleanup-test] FAILED expected LShift+RCtrl held, got %zu\n", held1.size());
    return 1;
  }
  if (!tracker.drain_held().empty()) {
    std::fprintf(stderr, "[mod-cleanup-test] FAILED drain_held was not idempotent\n");
    return 1;
  }
  tracker.on_key(0x1D, true, false);  // LCtrl down
  tracker.on_key(0x36, true, false);  // RShift down
  tracker.on_key(0x1D, false, false); // LCtrl up
  auto held2 = tracker.drain_held();
  if (held2.size() != 1 || held2[0].scancode != 0x36 || held2[0].extended != false) {
    std::fprintf(stderr, "[mod-cleanup-test] FAILED expected only RShift held, got %zu\n", held2.size());
    return 1;
  }
  std::printf("[mod-cleanup-test] PASS remote modifier press/release tracking and idempotent drain\n");
  return 0;
}

}  // namespace ldq
