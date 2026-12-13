#include "input_inject.hpp"
#include "protocol.hpp"

#include <windows.h>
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

LRESULT CALLBACK ll_keyboard_proc(int nCode, WPARAM wParam, LPARAM lParam) {
  if (nCode == HC_ACTION && lParam != 0) {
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
    if (should_block_host_mouse(g_hook_filter_state, wParam, *ms)) {
      return 1;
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
    if (!blocked) {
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
  bool initialized = false;
  std::wstring initialized_desktop;
  std::array<ActiveTouchSlot, kMaxTouchSlots> slots{};
  bool winlogon_mouse_down = false;
  uint8_t winlogon_pointer_id = 0;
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

std::wstring current_thread_desktop_name() {
  return query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
}

void populate_pointer_touch_info(POINTER_TOUCH_INFO& info, UINT32 slot_id, LONG px, LONG py, DWORD flags, UINT32 pressure) {
  info = {};
  info.pointerInfo.pointerType = PT_TOUCH;
  info.pointerInfo.pointerId = slot_id;
  info.pointerInfo.pointerFlags = flags;
  info.pointerInfo.ptPixelLocation.x = px;
  info.pointerInfo.ptPixelLocation.y = py;
  info.touchFlags = TOUCH_FLAG_NONE;
  info.touchMask = TOUCH_MASK_CONTACTAREA | TOUCH_MASK_ORIENTATION | TOUCH_MASK_PRESSURE;
  info.orientation = 0;
  info.pressure = pressure;
  info.rcContact.left = px - 2;
  info.rcContact.top = py - 2;
  info.rcContact.right = px + 2;
  info.rcContact.bottom = py + 2;
  info.rcContactRaw = info.rcContact;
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

}  // namespace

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
      inject_mouse_button(rect, 0, true, target->x, target->y, stream_w, stream_h);
    } else if (target->phase == TOUCH_PHASE_MOVE && g_touch_state.winlogon_mouse_down) {
      inject_mouse_move(rect, target->x, target->y, stream_w, stream_h);
    } else if ((target->phase == TOUCH_PHASE_UP || target->phase == TOUCH_PHASE_CANCEL) &&
               g_touch_state.winlogon_mouse_down) {
      inject_mouse_button(rect, 0, false, target->x, target->y, stream_w, stream_h);
      g_touch_state.winlogon_mouse_down = false;
    }
    return;
  }

  InitializeTouchInjectionFn init_fn = nullptr;
  InjectTouchInputFn inject_fn = nullptr;
  if (!resolve_touch_api(init_fn, inject_fn)) {
    return;
  }

  std::vector<POINTER_TOUCH_INFO> frame;
  frame.reserve(kMaxTouchSlots);
  {
    std::lock_guard<std::mutex> lk(g_touch_state.mu);
    const std::wstring desk_name = current_thread_desktop_name();
    if (!g_touch_state.initialized ||
        (!desk_name.empty() && _wcsicmp(desk_name.c_str(), g_touch_state.initialized_desktop.c_str()) != 0)) {
      if (!init_fn(static_cast<UINT32>(kMaxTouchSlots), TOUCH_FEEDBACK_DEFAULT)) {
        return;
      }
      g_touch_state.initialized = true;
      g_touch_state.initialized_desktop = desk_name;
      g_touch_state.slots = {};
    }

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

      if (ev.phase == TOUCH_PHASE_DOWN || (ev.phase == TOUCH_PHASE_MOVE && idx < 0)) {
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
        if (idx >= 0) {
          g_touch_state.slots[idx].px = px;
          g_touch_state.slots[idx].py = py;
          slot_flags[idx] = POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
        }
      } else if (ev.phase == TOUCH_PHASE_UP || ev.phase == TOUCH_PHASE_CANCEL) {
        if (idx >= 0) {
          g_touch_state.slots[idx].px = px;
          g_touch_state.slots[idx].py = py;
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
          releasing ? 0U : 512U);
      frame.push_back(info);
      if (releasing) {
        g_touch_state.slots[s] = {};
      }
    }
  }

  if (!frame.empty()) {
    if (!inject_fn(static_cast<UINT32>(frame.size()), frame.data())) {
      const DWORD err = ::GetLastError();
      std::fprintf(stderr, "[touch] InjectTouchInput failed (err=%lu, count=%zu)\n", err, frame.size());
      std::lock_guard<std::mutex> lk(g_touch_state.mu);
      g_touch_state.initialized = false;
      g_touch_state.slots = {};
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

  std::printf("[touch-test] PASS extended monitor touch pixel mapping across right/left/top/bottom quadrants\n");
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

bool is_host_input_blocked() {
  return g_host_input_blocker.is_hooked();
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

}  // namespace ldq
