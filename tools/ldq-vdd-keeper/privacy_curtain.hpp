#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <windows.h>
#include <objidl.h>
#include <wincodec.h>

#include <algorithm>
using std::max;
using std::min;
#include <gdiplus.h>

#include <atomic>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

namespace ldq::vdd_keeper {

enum class PrivacyFitMode {
  Contain = 0,
  Cover = 1,
  Center = 2,
  Stretch = 3,
};

struct PrivacyDisplayConfig {
  PrivacyFitMode fit_mode = PrivacyFitMode::Contain;
  float cover_offset_x = 0.5f;
  float cover_offset_y = 0.5f;
  std::wstring selected_id;
  std::wstring image_path;
};

struct PrivacyActiveConfig {
  bool screensaver_mode = false;
  PrivacyFitMode fit_mode = PrivacyFitMode::Contain;
  std::wstring selected_id = L"builtin-logo";
  std::wstring image_path;
  std::unordered_map<std::wstring, PrivacyDisplayConfig> display_configs;
};

struct FloatRect {
  float x = 0.0f;
  float y = 0.0f;
  float w = 0.0f;
  float h = 0.0f;
};

inline float clamp_privacy_offset(float v) {
  if (!std::isfinite(v)) return 0.5f;
  return std::clamp(v, 0.0f, 1.0f);
}

inline std::wstring to_lower_wide_local(std::wstring s) {
  std::transform(s.begin(), s.end(), s.begin(), [](wchar_t ch) {
    return static_cast<wchar_t>(::towlower(ch));
  });
  return s;
}

inline PrivacyFitMode parse_privacy_fit_mode(const std::string& v) {
  if (v == "cover") return PrivacyFitMode::Cover;
  if (v == "center") return PrivacyFitMode::Center;
  if (v == "stretch") return PrivacyFitMode::Stretch;
  return PrivacyFitMode::Contain;
}

inline PrivacyDisplayConfig resolve_display_privacy_config(
    const PrivacyActiveConfig& cfg,
    const std::wstring& device_id) {
  if (!device_id.empty()) {
    auto it = cfg.display_configs.find(to_lower_wide_local(device_id));
    if (it != cfg.display_configs.end()) {
      PrivacyDisplayConfig out = it->second;
      if (out.selected_id.empty()) {
        out.selected_id = cfg.selected_id;
        out.image_path = cfg.image_path;
      }
      return out;
    }
  }
  return PrivacyDisplayConfig{cfg.fit_mode, 0.5f, 0.5f, cfg.selected_id, cfg.image_path};
}

inline FloatRect compute_privacy_fit_rect(
    float dst_w,
    float dst_h,
    float src_w,
    float src_h,
    PrivacyFitMode fit,
    float cover_offset_x = 0.5f,
    float cover_offset_y = 0.5f) {
  const float dw = std::max(1.0f, dst_w);
  const float dh = std::max(1.0f, dst_h);
  const float sw = std::max(1.0f, src_w);
  const float sh = std::max(1.0f, src_h);
  switch (fit) {
    case PrivacyFitMode::Stretch:
      return {0.0f, 0.0f, dw, dh};
    case PrivacyFitMode::Center:
      return {(dw - sw) * 0.5f, (dh - sh) * 0.5f, sw, sh};
    case PrivacyFitMode::Cover: {
      const float s = std::max(dw / sw, dh / sh);
      const float w = sw * s;
      const float h = sh * s;
      const float ox = clamp_privacy_offset(cover_offset_x);
      const float oy = clamp_privacy_offset(cover_offset_y);
      const float ov_x = std::max(0.0f, w - dw);
      const float ov_y = std::max(0.0f, h - dh);
      return {-ov_x * ox, -ov_y * oy, w, h};
    }
    case PrivacyFitMode::Contain:
    default: {
      const float s = std::min(dw / sw, dh / sh);
      const float w = sw * s;
      const float h = sh * s;
      return {(dw - w) * 0.5f, (dh - h) * 0.5f, w, h};
    }
  }
}

inline std::wstring utf8_to_wide_local(const std::string& s) {
  if (s.empty()) return {};
  int need = ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (need <= 0) return {};
  std::wstring out(static_cast<size_t>(need), L'\0');
  ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), out.data(), need);
  return out;
}

inline std::wstring privacy_conf_path_local() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 48) {
    return std::wstring(prog_data) + L"\\ldq-remote\\privacy_active.conf";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"privacy_active.conf";
}

inline PrivacyActiveConfig load_privacy_active_config(const std::wstring& path = privacy_conf_path_local()) {
  PrivacyActiveConfig cfg{};
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr,
                            OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) {
    return cfg;
  }
  std::string data;
  char buf[1024];
  DWORD nread = 0;
  while (data.size() < 32768 && ::ReadFile(hf, buf, sizeof(buf), &nread, nullptr) && nread > 0) {
    data.append(buf, nread);
  }
  ::CloseHandle(hf);

  size_t pos = 0;
  while (pos < data.size()) {
    size_t nl = data.find('\n', pos);
    std::string line = (nl == std::string::npos) ? data.substr(pos) : data.substr(pos, nl - pos);
    pos = (nl == std::string::npos) ? data.size() : nl + 1;
    if (!line.empty() && line.back() == '\r') line.pop_back();
    size_t eq = line.find('=');
    if (eq == std::string::npos) continue;
    std::string k = line.substr(0, eq);
    std::string v = line.substr(eq + 1);
    if (k == "mode") {
      cfg.screensaver_mode = (v == "screensaver");
    } else if (k == "fit") {
      cfg.fit_mode = parse_privacy_fit_mode(v);
    } else if (k == "selected") {
      cfg.selected_id = utf8_to_wide_local(v);
    } else if (k == "image_path") {
      cfg.image_path = utf8_to_wide_local(v);
    } else if (k.rfind("display.", 0) == 0 && k.size() > 8) {
      std::wstring disp_id = to_lower_wide_local(utf8_to_wide_local(k.substr(8)));
      if (!disp_id.empty()) {
        PrivacyDisplayConfig dc = cfg.display_configs[disp_id];
        size_t c1 = v.find(',');
        if (c1 == std::string::npos) {
          dc.fit_mode = parse_privacy_fit_mode(v);
        } else {
          dc.fit_mode = parse_privacy_fit_mode(v.substr(0, c1));
          size_t c2 = v.find(',', c1 + 1);
          if (c2 != std::string::npos) {
            dc.cover_offset_x = clamp_privacy_offset(static_cast<float>(std::strtod(v.substr(c1 + 1, c2 - c1 - 1).c_str(), nullptr)));
            size_t c3 = v.find(',', c2 + 1);
            if (c3 == std::string::npos) {
              dc.cover_offset_y = clamp_privacy_offset(static_cast<float>(std::strtod(v.substr(c2 + 1).c_str(), nullptr)));
            } else {
              dc.cover_offset_y = clamp_privacy_offset(static_cast<float>(std::strtod(v.substr(c2 + 1, c3 - c2 - 1).c_str(), nullptr)));
              dc.selected_id = utf8_to_wide_local(v.substr(c3 + 1));
            }
          }
        }
        cfg.display_configs[disp_id] = dc;
      }
    } else if (k.rfind("display_img.", 0) == 0 && k.size() > 12) {
      std::wstring disp_id = to_lower_wide_local(utf8_to_wide_local(k.substr(12)));
      if (!disp_id.empty()) {
        auto& dc = cfg.display_configs[disp_id];
        dc.image_path = utf8_to_wide_local(v);
      }
    }
  }
  return cfg;
}

class PrivacyCurtainHost {
 public:
  PrivacyCurtainHost() = default;
  ~PrivacyCurtainHost() { stop(); }

  PrivacyCurtainHost(const PrivacyCurtainHost&) = delete;
  PrivacyCurtainHost& operator=(const PrivacyCurtainHost&) = delete;

  void start() {
    std::lock_guard<std::mutex> lk(mu_);
    if (started_) return;
    started_ = true;
    ready_ev_ = ::CreateEventW(nullptr, TRUE, FALSE, nullptr);
    ui_thread_ = std::thread([this]() { ui_thread_main(); });
    if (ready_ev_) {
      ::WaitForSingleObject(ready_ev_, 2500);
      ::CloseHandle(ready_ev_);
      ready_ev_ = nullptr;
    }
  }

  void stop() {
    std::thread t;
    HWND ctrl = nullptr;
    {
      std::lock_guard<std::mutex> lk(mu_);
      if (!started_) return;
      ctrl = ctrl_hwnd_;
      started_ = false;
      t = std::move(ui_thread_);
    }
    if (ctrl && ::IsWindow(ctrl)) {
      ::PostMessageW(ctrl, kMsgShutdown, 0, 0);
    }
    if (t.joinable()) {
      t.join();
    }
  }

  void set_enabled(bool enabled) {
    want_enabled_.store(enabled);
    HWND ctrl = ctrl_hwnd_.load();
    if (ctrl && ::IsWindow(ctrl)) {
      ::PostMessageW(ctrl, kMsgSyncState, enabled ? 1 : 0, 0);
    }
  }

  void reload_config() {
    HWND ctrl = ctrl_hwnd_.load();
    if (ctrl && ::IsWindow(ctrl)) {
      ::PostMessageW(ctrl, kMsgReloadConfig, 0, 0);
    }
  }

  bool is_showing() const {
    return showing_.load();
  }

 private:
  static constexpr UINT kMsgSyncState = WM_APP + 11;
  static constexpr UINT kMsgReloadConfig = WM_APP + 12;
  static constexpr UINT kMsgShutdown = WM_APP + 13;
  static constexpr UINT_PTR kTimerRebuild = 1;
  static constexpr UINT_PTR kTimerTopmostGuard = 2;
  static constexpr DWORD kExcludeFromCapture = 0x00000011;  // WDA_EXCLUDEFROMCAPTURE
  static constexpr DWORD kDwmwaDisallowPeek = 11;           // DWMWA_DISALLOW_PEEK
  static constexpr DWORD kDwmwaExcludedFromPeek = 12;       // DWMWA_EXCLUDED_FROM_PEEK

  static HRESULT set_dwm_bool_attr(HWND hwnd, DWORD attr, BOOL value) {
    using DwmSetWindowAttributeFn = HRESULT(WINAPI*)(HWND, DWORD, LPCVOID, DWORD);
    static DwmSetWindowAttributeFn fn = []() -> DwmSetWindowAttributeFn {
      HMODULE mod = ::GetModuleHandleW(L"dwmapi.dll");
      if (!mod) mod = ::LoadLibraryW(L"dwmapi.dll");
      return mod ? reinterpret_cast<DwmSetWindowAttributeFn>(::GetProcAddress(mod, "DwmSetWindowAttribute")) : nullptr;
    }();
    if (!fn) return E_NOTIMPL;
    return fn(hwnd, attr, &value, sizeof(value));
  }

  static bool is_peek_skip_class(const wchar_t* cls) {
    return _wcsicmp(cls, kCurtainClass) == 0 ||
           _wcsicmp(cls, kCtrlClass) == 0 ||
           _wcsicmp(cls, L"Shell_TrayWnd") == 0 ||
           _wcsicmp(cls, L"Shell_SecondaryTrayWnd") == 0 ||
           _wcsicmp(cls, L"Progman") == 0 ||
           _wcsicmp(cls, L"WorkerW") == 0 ||
           _wcsicmp(cls, L"NotifyIconOverflowWindow") == 0;
  }

  static BOOL CALLBACK suppress_peek_enum_proc(HWND hwnd, LPARAM lp) {
    auto* self = reinterpret_cast<PrivacyCurtainHost*>(lp);
    if (!self || !::IsWindow(hwnd) || !::IsWindowVisible(hwnd)) {
      return TRUE;
    }
    DWORD pid = 0;
    ::GetWindowThreadProcessId(hwnd, &pid);
    if (pid == 0 || pid == self->self_pid_) {
      return TRUE;
    }
    wchar_t cls[96]{};
    if (::GetClassNameW(hwnd, cls, 96) > 0 && is_peek_skip_class(cls)) {
      return TRUE;
    }
    auto it = self->peek_suppressed_hwnds_.find(hwnd);
    if (it != self->peek_suppressed_hwnds_.end() && it->second == pid) {
      return TRUE;
    }
    if (SUCCEEDED(set_dwm_bool_attr(hwnd, kDwmwaDisallowPeek, TRUE))) {
      self->peek_suppressed_hwnds_[hwnd] = pid;
    }
    return TRUE;
  }

  void sync_peek_suppression_ui() {
    for (auto it = peek_suppressed_hwnds_.begin(); it != peek_suppressed_hwnds_.end();) {
      DWORD cur_pid = 0;
      if (!::IsWindow(it->first) || ::GetWindowThreadProcessId(it->first, &cur_pid) == 0 || cur_pid != it->second) {
        it = peek_suppressed_hwnds_.erase(it);
      } else {
        ++it;
      }
    }
    ::EnumWindows(suppress_peek_enum_proc, reinterpret_cast<LPARAM>(this));
  }

  void restore_peek_suppression_ui() {
    for (const auto& kv : peek_suppressed_hwnds_) {
      DWORD cur_pid = 0;
      if (::IsWindow(kv.first) && ::GetWindowThreadProcessId(kv.first, &cur_pid) != 0 && cur_pid == kv.second) {
        (void)set_dwm_bool_attr(kv.first, kDwmwaDisallowPeek, FALSE);
      }
    }
    peek_suppressed_hwnds_.clear();
  }

  struct DecodedImage {
    std::vector<uint8_t> bgra;
    UINT width = 0;
    UINT height = 0;
    std::unique_ptr<Gdiplus::Bitmap> bitmap;
  };

  static bool is_parsec_device_name(const std::wstring& gdi_name) {
    UINT32 num_paths = 0, num_modes = 0;
    if (::GetDisplayConfigBufferSizes(QDC_ONLY_ACTIVE_PATHS, &num_paths, &num_modes) != ERROR_SUCCESS) {
      return false;
    }
    std::vector<DISPLAYCONFIG_PATH_INFO> paths(num_paths);
    std::vector<DISPLAYCONFIG_MODE_INFO> modes(num_modes);
    if (::QueryDisplayConfig(QDC_ONLY_ACTIVE_PATHS, &num_paths, paths.data(), &num_modes, modes.data(), nullptr) !=
        ERROR_SUCCESS) {
      return false;
    }
    for (UINT32 i = 0; i < num_paths; ++i) {
      DISPLAYCONFIG_SOURCE_DEVICE_NAME sname{};
      sname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME;
      sname.header.size = sizeof(sname);
      sname.header.adapterId = paths[i].sourceInfo.adapterId;
      sname.header.id = paths[i].sourceInfo.id;
      if (::DisplayConfigGetDeviceInfo(&sname.header) != ERROR_SUCCESS) continue;
      if (_wcsicmp(sname.viewGdiDeviceName, gdi_name.c_str()) != 0) continue;

      DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
      tname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_TARGET_NAME;
      tname.header.size = sizeof(tname);
      tname.header.adapterId = paths[i].targetInfo.adapterId;
      tname.header.id = paths[i].targetInfo.id;
      if (::DisplayConfigGetDeviceInfo(&tname.header) == ERROR_SUCCESS) {
        std::wstring friendly = tname.monitorFriendlyDeviceName;
        std::wstring devpath = tname.monitorDevicePath;
        if (friendly.find(L"Parsec") != std::wstring::npos ||
            friendly.find(L"PSCCDD") != std::wstring::npos ||
            devpath.find(L"Parsec") != std::wstring::npos ||
            devpath.find(L"PSCCDD") != std::wstring::npos ||
            devpath.find(L"mtt1337") != std::wstring::npos) {
          return true;
        }
      }
    }
    return false;
  }

  struct MonitorTarget {
    RECT rect{};
    std::wstring device_id;
  };

  struct CurtainWindowEntry {
    HWND hwnd = nullptr;
    std::wstring device_id;
  };

  static BOOL CALLBACK enum_phys_monitors_proc(HMONITOR hmon, HDC, LPRECT, LPARAM lp) {
    auto* targets = reinterpret_cast<std::vector<MonitorTarget>*>(lp);
    MONITORINFOEXW mi{};
    mi.cbSize = sizeof(mi);
    if (!::GetMonitorInfoW(hmon, &mi)) return TRUE;
    if (is_parsec_device_name(mi.szDevice)) return TRUE;
    if (mi.rcMonitor.right > mi.rcMonitor.left && mi.rcMonitor.bottom > mi.rcMonitor.top) {
      targets->push_back(MonitorTarget{mi.rcMonitor, mi.szDevice});
    }
    return TRUE;
  }

  static std::vector<MonitorTarget> enumerate_physical_monitor_targets() {
    std::vector<MonitorTarget> targets;
    ::EnumDisplayMonitors(nullptr, nullptr, enum_phys_monitors_proc, reinterpret_cast<LPARAM>(&targets));
    return targets;
  }

  static std::unique_ptr<DecodedImage> decode_image_wic(const std::wstring& path) {
    IWICImagingFactory* factory = nullptr;
    HRESULT hr = ::CoCreateInstance(CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER,
                                    IID_PPV_ARGS(&factory));
    if (FAILED(hr) || !factory) return nullptr;

    IWICBitmapDecoder* decoder = nullptr;
    hr = factory->CreateDecoderFromFilename(path.c_str(), nullptr, GENERIC_READ,
                                            WICDecodeMetadataCacheOnDemand, &decoder);
    if (FAILED(hr) || !decoder) {
      factory->Release();
      return nullptr;
    }

    IWICBitmapFrameDecode* frame = nullptr;
    hr = decoder->GetFrame(0, &frame);
    if (FAILED(hr) || !frame) {
      decoder->Release();
      factory->Release();
      return nullptr;
    }

    IWICFormatConverter* conv = nullptr;
    hr = factory->CreateFormatConverter(&conv);
    if (FAILED(hr) || !conv) {
      frame->Release();
      decoder->Release();
      factory->Release();
      return nullptr;
    }

    hr = conv->Initialize(frame, GUID_WICPixelFormat32bppPBGRA,
                          WICBitmapDitherTypeNone, nullptr, 0.0, WICBitmapPaletteTypeCustom);
    UINT w = 0, h = 0;
    if (SUCCEEDED(hr)) {
      hr = conv->GetSize(&w, &h);
    }
    std::unique_ptr<DecodedImage> out;
    if (SUCCEEDED(hr) && w > 0 && h > 0 && w <= 16384 && h <= 16384) {
      const UINT stride = w * 4;
      const size_t bytes = static_cast<size_t>(stride) * static_cast<size_t>(h);
      if (bytes <= 256u * 1024u * 1024u) {
        auto img = std::make_unique<DecodedImage>();
        img->width = w;
        img->height = h;
        img->bgra.resize(bytes);
        hr = conv->CopyPixels(nullptr, stride, static_cast<UINT>(bytes), img->bgra.data());
        if (SUCCEEDED(hr)) {
          img->bitmap = std::make_unique<Gdiplus::Bitmap>(
              static_cast<INT>(w), static_cast<INT>(h), static_cast<INT>(stride),
              PixelFormat32bppPARGB, img->bgra.data());
          if (img->bitmap->GetLastStatus() == Gdiplus::Ok) {
            out = std::move(img);
          }
        }
      }
    }

    conv->Release();
    frame->Release();
    decoder->Release();
    factory->Release();
    return out;
  }

  static void add_rounded_rect_path(Gdiplus::GraphicsPath& path, float x, float y, float w, float h, float r) {
    const float d = r * 2.0f;
    path.StartFigure();
    path.AddArc(x, y, d, d, 180.0f, 90.0f);
    path.AddArc(x + w - d, y, d, d, 270.0f, 90.0f);
    path.AddArc(x + w - d, y + h - d, d, d, 0.0f, 90.0f);
    path.AddArc(x, y + h - d, d, d, 90.0f, 90.0f);
    path.CloseFigure();
  }

  static float get_window_dpi_scale(HWND hwnd, HDC hdc) {
    UINT dpi = 0;
    using GetDpiForWindowFn = UINT(WINAPI*)(HWND);
    static GetDpiForWindowFn fn = []() -> GetDpiForWindowFn {
      HMODULE mod = ::GetModuleHandleW(L"user32.dll");
      return mod ? reinterpret_cast<GetDpiForWindowFn>(::GetProcAddress(mod, "GetDpiForWindow")) : nullptr;
    }();
    if (fn && hwnd) {
      dpi = fn(hwnd);
    }
    if (dpi == 0 && hdc) {
      int lx = ::GetDeviceCaps(hdc, LOGPIXELSX);
      if (lx > 0) dpi = static_cast<UINT>(lx);
    }
    if (dpi == 0) dpi = 96;
    return std::clamp(static_cast<float>(dpi) / 96.0f, 1.0f, 4.0f);
  }

  static void draw_builtin_logo_screensaver(Gdiplus::Graphics& g, float dst_w, float dst_h, float dpi_scale) {
    g.SetSmoothingMode(Gdiplus::SmoothingModeHighQuality);
    g.SetTextRenderingHint(Gdiplus::TextRenderingHintAntiAliasGridFit);
    g.SetPixelOffsetMode(Gdiplus::PixelOffsetModeHighQuality);

    // Draw vector logo and caption at DPI-scaled logical size instead of stretching a 16:9 canvas,
    // so physical size stays consistent across landscape 2K and portrait high-DPI 4K monitors.
    const float base_logo = 120.0f * dpi_scale;
    const float max_logo = std::min(dst_w, dst_h) * 0.34f;
    const float logo_size = std::max(32.0f, std::min(base_logo, max_logo));
    const float ratio = logo_size / 120.0f;
    const float gap = 24.0f * ratio;
    const float font_px = 27.0f * ratio;
    const float text_box_h = font_px * 1.6f;
    const float group_h = logo_size + gap + font_px * 1.25f;
    const float top_y = std::max(0.0f, (dst_h - group_h) * 0.48f);
    const float logo_x = (dst_w - logo_size) * 0.5f;
    const float logo_y = top_y;

    Gdiplus::GraphicsState saved_root = g.Save();
    g.SetClip(Gdiplus::RectF(0.0f, 0.0f, dst_w, dst_h));

    Gdiplus::SolidBrush black_brush(Gdiplus::Color(255, 0, 0, 0));
    g.FillRectangle(&black_brush, 0.0f, 0.0f, dst_w, dst_h);

    Gdiplus::GraphicsState saved_logo = g.Save();
    g.TranslateTransform(logo_x, logo_y);
    g.ScaleTransform(logo_size / 100.0f, logo_size / 100.0f);

    Gdiplus::GraphicsPath squircle;
    squircle.StartFigure();
    squircle.AddBezier(50.0f, 0.0f, 10.0f, 0.0f, 0.0f, 10.0f, 0.0f, 50.0f);
    squircle.AddBezier(0.0f, 50.0f, 0.0f, 90.0f, 10.0f, 100.0f, 50.0f, 100.0f);
    squircle.AddBezier(50.0f, 100.0f, 90.0f, 100.0f, 100.0f, 90.0f, 100.0f, 50.0f);
    squircle.AddBezier(100.0f, 50.0f, 100.0f, 10.0f, 90.0f, 0.0f, 50.0f, 0.0f);
    squircle.CloseFigure();
    Gdiplus::SolidBrush white_brush(Gdiplus::Color(255, 255, 255, 255));
    g.FillPath(&white_brush, &squircle);

    g.TranslateTransform(50.0f, 50.0f);
    g.ScaleTransform(1.3889f, 1.3889f);
    g.TranslateTransform(-54.0f, -54.0f);

    Gdiplus::SolidBrush blue_brush(Gdiplus::Color(255, 0, 120, 255));

    // Monitor frame with inner cutout (even-odd).
    Gdiplus::GraphicsPath frame(Gdiplus::FillModeAlternate);
    add_rounded_rect_path(frame, 29.72f, 31.56f, 48.56f, 37.54f, 5.85f);
    add_rounded_rect_path(frame, 33.94f, 35.78f, 40.12f, 29.10f, 1.90f);
    g.FillPath(&blue_brush, &frame);

    // Stand base.
    Gdiplus::GraphicsPath stand;
    stand.StartFigure();
    stand.AddLine(48.56f, 68.96f, 48.56f, 69.84f);
    stand.AddBezier(48.56f, 69.84f, 48.56f, 71.88f, 46.86f, 72.90f, 44.82f, 72.90f);
    stand.AddLine(44.82f, 72.90f, 43.87f, 72.90f);
    stand.AddArc(42.10f, 72.90f, 3.54f, 3.54f, 270.0f, -180.0f);
    stand.AddLine(43.87f, 76.44f, 64.13f, 76.44f);
    stand.AddArc(62.36f, 72.90f, 3.54f, 3.54f, 90.0f, -180.0f);
    stand.AddLine(64.13f, 72.90f, 63.18f, 72.90f);
    stand.AddBezier(63.18f, 72.90f, 61.14f, 72.90f, 59.44f, 71.88f, 59.44f, 69.84f);
    stand.AddLine(59.44f, 69.84f, 59.44f, 68.96f);
    stand.CloseFigure();
    g.FillPath(&blue_brush, &stand);

    // Inner "L" glyph.
    Gdiplus::GraphicsPath letter_l;
    letter_l.StartFigure();
    letter_l.AddArc(48.36f, 41.21f, 4.22f, 4.22f, 180.0f, 180.0f);
    letter_l.AddLine(52.58f, 43.32f, 52.58f, 54.82f);
    letter_l.AddArc(52.58f, 54.42f, 0.80f, 0.80f, 180.0f, -90.0f);
    letter_l.AddLine(52.98f, 55.22f, 57.54f, 55.22f);
    letter_l.AddArc(55.43f, 55.22f, 4.22f, 4.22f, 270.0f, 180.0f);
    letter_l.AddLine(57.54f, 59.44f, 49.58f, 59.44f);
    letter_l.AddArc(48.36f, 57.00f, 2.44f, 2.44f, 90.0f, 90.0f);
    letter_l.CloseFigure();
    g.FillPath(&blue_brush, &letter_l);

    g.Restore(saved_logo);

    // Caption below logo: "LDQ远程接管中".
    Gdiplus::FontFamily family(L"Microsoft YaHei UI");
    Gdiplus::FontFamily fallback_family(L"Segoe UI");
    const Gdiplus::FontFamily& use_fam = (family.GetLastStatus() == Gdiplus::Ok) ? family : fallback_family;
    Gdiplus::Font font(&use_fam, font_px, Gdiplus::FontStyleRegular, Gdiplus::UnitPixel);
    Gdiplus::StringFormat fmt;
    fmt.SetAlignment(Gdiplus::StringAlignmentCenter);
    fmt.SetLineAlignment(Gdiplus::StringAlignmentNear);
    Gdiplus::RectF layout(0.0f, logo_y + logo_size + gap, dst_w, text_box_h);
    g.DrawString(L"LDQ远程接管中", -1, &font, layout, &fmt, &white_brush);

    g.Restore(saved_root);
  }

  void load_config_and_image_ui() {
    cfg_ = load_privacy_active_config();
    std::unordered_map<std::wstring, bool> wanted;
    if (cfg_.selected_id != L"builtin-logo" && !cfg_.image_path.empty()) {
      wanted[cfg_.image_path] = true;
    }
    for (const auto& kv : cfg_.display_configs) {
      const auto& dc = kv.second;
      if (dc.selected_id != L"builtin-logo" && !dc.image_path.empty()) {
        wanted[dc.image_path] = true;
      }
    }
    for (auto it = decoded_cache_.begin(); it != decoded_cache_.end();) {
      if (wanted.find(it->first) == wanted.end()) {
        it = decoded_cache_.erase(it);
      } else {
        ++it;
      }
    }
    for (const auto& kv : wanted) {
      if (decoded_cache_.find(kv.first) == decoded_cache_.end()) {
        auto dec = decode_image_wic(kv.first);
        if (dec) {
          decoded_cache_[kv.first] = std::move(dec);
        }
      }
    }
  }

  void paint_window(HWND hwnd) {
    PAINTSTRUCT ps{};
    HDC hdc = ::BeginPaint(hwnd, &ps);
    RECT rc{};
    ::GetClientRect(hwnd, &rc);
    const int w = rc.right - rc.left;
    const int h = rc.bottom - rc.top;
    if (w > 0 && h > 0) {
      HDC mem_dc = ::CreateCompatibleDC(hdc);
      HBITMAP mem_bmp = ::CreateCompatibleBitmap(hdc, w, h);
      HGDIOBJ old_bmp = ::SelectObject(mem_dc, mem_bmp);
      {
        Gdiplus::Graphics g(mem_dc);
        Gdiplus::SolidBrush black(Gdiplus::Color(255, 0, 0, 0));
        g.FillRectangle(&black, 0, 0, w, h);
        std::wstring disp_id;
        for (const auto& entry : curtain_entries_) {
          if (entry.hwnd == hwnd) {
            disp_id = entry.device_id;
            break;
          }
        }
        const PrivacyDisplayConfig dc = resolve_display_privacy_config(cfg_, disp_id);
        DecodedImage* decoded = nullptr;
        if (dc.selected_id != L"builtin-logo" && !dc.image_path.empty()) {
          auto it = decoded_cache_.find(dc.image_path);
          if (it != decoded_cache_.end()) {
            decoded = it->second.get();
          }
        }
        if (decoded && decoded->bitmap && decoded->width > 0 && decoded->height > 0) {
          g.SetInterpolationMode(Gdiplus::InterpolationModeHighQualityBicubic);
          g.SetPixelOffsetMode(Gdiplus::PixelOffsetModeHighQuality);
          const FloatRect dr = compute_privacy_fit_rect(
              static_cast<float>(w), static_cast<float>(h),
              static_cast<float>(decoded->width), static_cast<float>(decoded->height),
              dc.fit_mode, dc.cover_offset_x, dc.cover_offset_y);
          g.DrawImage(decoded->bitmap.get(), dr.x, dr.y, dr.w, dr.h);
        } else {
          const float dpi_scale = get_window_dpi_scale(hwnd, hdc);
          draw_builtin_logo_screensaver(g, static_cast<float>(w), static_cast<float>(h), dpi_scale);
        }
      }
      ::BitBlt(hdc, 0, 0, w, h, mem_dc, 0, 0, SRCCOPY);
      ::SelectObject(mem_dc, old_bmp);
      ::DeleteObject(mem_bmp);
      ::DeleteDC(mem_dc);
    }
    ::EndPaint(hwnd, &ps);
  }

  void destroy_curtains_ui() {
    for (const auto& entry : curtain_entries_) {
      if (::IsWindow(entry.hwnd)) {
        ::DestroyWindow(entry.hwnd);
      }
    }
    curtain_entries_.clear();
    showing_.store(false);
    restore_peek_suppression_ui();
  }

  void rebuild_curtains_ui() {
    if (!want_enabled_.load()) {
      destroy_curtains_ui();
      return;
    }

    auto targets = enumerate_physical_monitor_targets();
    if (targets.empty()) {
      destroy_curtains_ui();
      return;
    }

    sync_peek_suppression_ui();

    // Reposition existing curtain HWNDs in-place on display rotation/mode shifts to avoid
    // destroying and recreating topmost layered windows during WM_DISPLAYCHANGE.
    if (curtain_entries_.size() == targets.size()) {
      bool all_valid = true;
      for (const auto& entry : curtain_entries_) {
        if (!::IsWindow(entry.hwnd)) {
          all_valid = false;
          break;
        }
      }
      if (all_valid) {
        for (size_t i = 0; i < targets.size(); ++i) {
          const auto& r = targets[i].rect;
          curtain_entries_[i].device_id = targets[i].device_id;
          HWND hw = curtain_entries_[i].hwnd;
          ::SetWindowPos(hw, HWND_TOPMOST, r.left, r.top, r.right - r.left, r.bottom - r.top,
                         SWP_SHOWWINDOW | SWP_NOACTIVATE);
          ::InvalidateRect(hw, nullptr, FALSE);
        }
        showing_.store(true);
        return;
      }
    }

    for (const auto& entry : curtain_entries_) {
      if (::IsWindow(entry.hwnd)) {
        ::DestroyWindow(entry.hwnd);
      }
    }
    curtain_entries_.clear();
    showing_.store(false);

    HINSTANCE hinst = ::GetModuleHandleW(nullptr);
    for (const auto& target : targets) {
      const auto& r = target.rect;
      HWND hw = ::CreateWindowExW(
          WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE,
          kCurtainClass,
          L"LDQ Privacy Screen",
          WS_POPUP | WS_VISIBLE | WS_CLIPCHILDREN | WS_CLIPSIBLINGS,
          r.left, r.top, r.right - r.left, r.bottom - r.top,
          nullptr, nullptr, hinst, this);
      if (!hw) continue;
      ::SetWindowDisplayAffinity(hw, kExcludeFromCapture);
      (void)set_dwm_bool_attr(hw, kDwmwaExcludedFromPeek, TRUE);
      (void)set_dwm_bool_attr(hw, kDwmwaDisallowPeek, TRUE);
      ::SetWindowPos(hw, HWND_TOPMOST, r.left, r.top, r.right - r.left, r.bottom - r.top,
                     SWP_SHOWWINDOW | SWP_NOACTIVATE);
      ::InvalidateRect(hw, nullptr, FALSE);
      ::UpdateWindow(hw);
      curtain_entries_.push_back(CurtainWindowEntry{hw, target.device_id});
    }
    showing_.store(!curtain_entries_.empty());
    if (!showing_.load()) {
      restore_peek_suppression_ui();
    }
  }

  void assert_topmost_ui() {
    sync_peek_suppression_ui();
    for (const auto& entry : curtain_entries_) {
      if (::IsWindow(entry.hwnd)) {
        ::SetWindowPos(entry.hwnd, HWND_TOPMOST, 0, 0, 0, 0,
                       SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_SHOWWINDOW);
      }
    }
  }

  static LRESULT CALLBACK ctrl_wnd_proc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    PrivacyCurtainHost* self = nullptr;
    if (msg == WM_NCCREATE) {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<PrivacyCurtainHost*>(cs->lpCreateParams);
      ::SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
    } else {
      self = reinterpret_cast<PrivacyCurtainHost*>(::GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    }
    if (!self) return ::DefWindowProcW(hwnd, msg, wp, lp);

    switch (msg) {
      case kMsgSyncState: {
        const bool en = (wp != 0);
        if (!en) {
          ::KillTimer(hwnd, kTimerTopmostGuard);
          self->destroy_curtains_ui();
        } else {
          self->load_config_and_image_ui();
          self->rebuild_curtains_ui();
          ::SetTimer(hwnd, kTimerTopmostGuard, 500, nullptr);
        }
        return 0;
      }
      case kMsgReloadConfig:
        self->load_config_and_image_ui();
        if (self->want_enabled_.load()) {
          for (const auto& entry : self->curtain_entries_) {
            if (::IsWindow(entry.hwnd)) {
              ::InvalidateRect(entry.hwnd, nullptr, FALSE);
              ::UpdateWindow(entry.hwnd);
            }
          }
          if (self->curtain_entries_.empty()) {
            self->rebuild_curtains_ui();
          }
        }
        return 0;
      case WM_DISPLAYCHANGE:
        if (self->want_enabled_.load()) {
          ::SetTimer(hwnd, kTimerRebuild, 180, nullptr);
        }
        return 0;
      case WM_TIMER:
        if (wp == kTimerRebuild) {
          ::KillTimer(hwnd, kTimerRebuild);
          if (self->want_enabled_.load()) {
            self->rebuild_curtains_ui();
          }
        } else if (wp == kTimerTopmostGuard) {
          if (self->want_enabled_.load()) {
            self->assert_topmost_ui();
          }
        }
        return 0;
      case kMsgShutdown:
        ::KillTimer(hwnd, kTimerRebuild);
        ::KillTimer(hwnd, kTimerTopmostGuard);
        self->destroy_curtains_ui();
        ::DestroyWindow(hwnd);
        return 0;
      case WM_DESTROY:
        ::PostQuitMessage(0);
        return 0;
      default:
        return ::DefWindowProcW(hwnd, msg, wp, lp);
    }
  }

  static LRESULT CALLBACK curtain_wnd_proc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
    PrivacyCurtainHost* self = nullptr;
    if (msg == WM_NCCREATE) {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<PrivacyCurtainHost*>(cs->lpCreateParams);
      ::SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
    } else {
      self = reinterpret_cast<PrivacyCurtainHost*>(::GetWindowLongPtrW(hwnd, GWLP_USERDATA));
    }
    if (!self) return ::DefWindowProcW(hwnd, msg, wp, lp);

    switch (msg) {
      case WM_PAINT:
        self->paint_window(hwnd);
        return 0;
      case WM_ERASEBKGND:
        return 1;
      case WM_MOUSEACTIVATE:
        return MA_NOACTIVATEANDEAT;
      case WM_SETCURSOR:
        ::SetCursor(nullptr);
        return TRUE;
      case WM_CLOSE:
        return 0;
      default:
        return ::DefWindowProcW(hwnd, msg, wp, lp);
    }
  }

  void ui_thread_main() {
    HRESULT hr_com = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
    Gdiplus::GdiplusStartupInput gdi_in{};
    ULONG_PTR gdi_token = 0;
    const bool gdi_ok = (Gdiplus::GdiplusStartup(&gdi_token, &gdi_in, nullptr) == Gdiplus::Ok);

    HINSTANCE hinst = ::GetModuleHandleW(nullptr);
    WNDCLASSEXW ctrl_wc{};
    ctrl_wc.cbSize = sizeof(ctrl_wc);
    ctrl_wc.lpfnWndProc = ctrl_wnd_proc;
    ctrl_wc.hInstance = hinst;
    ctrl_wc.lpszClassName = kCtrlClass;
    ::RegisterClassExW(&ctrl_wc);

    WNDCLASSEXW curtain_wc{};
    curtain_wc.cbSize = sizeof(curtain_wc);
    curtain_wc.lpfnWndProc = curtain_wnd_proc;
    curtain_wc.hInstance = hinst;
    curtain_wc.hbrBackground = static_cast<HBRUSH>(::GetStockObject(BLACK_BRUSH));
    curtain_wc.lpszClassName = kCurtainClass;
    ::RegisterClassExW(&curtain_wc);

    HWND ctrl = ::CreateWindowExW(0, kCtrlClass, L"LDQ Privacy Ctrl", 0, 0, 0, 0, 0,
                                  nullptr, nullptr, hinst, this);
    ctrl_hwnd_.store(ctrl);
    if (ready_ev_) {
      ::SetEvent(ready_ev_);
    }

    if (ctrl && want_enabled_.load()) {
      ::PostMessageW(ctrl, kMsgSyncState, 1, 0);
    }

    MSG msg{};
    while (::GetMessageW(&msg, nullptr, 0, 0) > 0) {
      ::TranslateMessage(&msg);
      ::DispatchMessageW(&msg);
    }

    ctrl_hwnd_.store(nullptr);
    destroy_curtains_ui();
    decoded_cache_.clear();
    if (gdi_ok) {
      Gdiplus::GdiplusShutdown(gdi_token);
    }
    if (SUCCEEDED(hr_com)) {
      ::CoUninitialize();
    }
  }

  static constexpr const wchar_t* kCtrlClass = L"LdqPrivacyCurtainCtrlWnd";
  static constexpr const wchar_t* kCurtainClass = L"LdqPrivacyCurtainWnd";

  std::mutex mu_;
  bool started_ = false;
  HANDLE ready_ev_ = nullptr;
  std::thread ui_thread_;
  std::atomic<HWND> ctrl_hwnd_{nullptr};
  std::atomic<bool> want_enabled_{false};
  std::atomic<bool> showing_{false};
  PrivacyActiveConfig cfg_{};
  std::unordered_map<std::wstring, std::unique_ptr<DecodedImage>> decoded_cache_;
  std::vector<CurtainWindowEntry> curtain_entries_;
  DWORD self_pid_ = ::GetCurrentProcessId();
  std::unordered_map<HWND, DWORD> peek_suppressed_hwnds_;
};

}  // namespace ldq::vdd_keeper
