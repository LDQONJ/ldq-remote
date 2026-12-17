#include "dxgi_capture.hpp"
#include "input_inject.hpp"
#include "mf_encoder.hpp"

#if defined(_M_AMD64) || defined(_M_IX86) || defined(__x86_64__) || defined(__i386__)
#define LDQ_HAS_SSE2 1
#include <emmintrin.h>
#elif defined(_M_ARM64) || defined(__aarch64__)
#define LDQ_HAS_NEON 1
#include <arm_neon.h>
#endif

#include <algorithm>
#include <cmath>
#include <condition_variable>
#include <cstdio>
#include <cstring>
#include <cwchar>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <chrono>
#include <wtsapi32.h>

#pragma comment(lib, "d3d11.lib")
#pragma comment(lib, "dxgi.lib")
#pragma comment(lib, "gdi32.lib")

using Microsoft::WRL::ComPtr;

namespace ldq {

namespace {

std::wstring query_desktop_name(HDESK desk) {
  if (!desk) return {};
  wchar_t buf[128]{};
  DWORD needed = 0;
  if (::GetUserObjectInformationW(desk, UOI_NAME, buf, sizeof(buf), &needed)) {
    return std::wstring(buf);
  }
  return {};
}

bool is_default_desktop_name(const std::wstring& name) {
  return name.empty() || _wcsicmp(name.c_str(), L"Default") == 0;
}

std::string wide_to_utf8_cap(const wchar_t* ws) {
  if (!ws || !ws[0]) return {};
  int n = ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
  if (n <= 1) return {};
  std::string out(static_cast<size_t>(n - 1), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, out.data(), n, nullptr, nullptr);
  return out;
}

std::wstring find_primary_gdi_device_name() {
  DISPLAY_DEVICEW dd{};
  dd.cb = sizeof(dd);
  for (DWORD idx = 0; ::EnumDisplayDevicesW(nullptr, idx, &dd, 0); ++idx) {
    if ((dd.StateFlags & DISPLAY_DEVICE_ACTIVE) != 0 &&
        (dd.StateFlags & DISPLAY_DEVICE_PRIMARY_DEVICE) != 0) {
      return std::wstring(dd.DeviceName);
    }
    dd = {};
    dd.cb = sizeof(dd);
  }
  return {};
}

bool find_dxgi_hardware_adapter_by_vendor(
    const std::string& target_vendor,
    ComPtr<IDXGIAdapter1>& out_adapter,
    std::string* out_desc = nullptr) {
  out_adapter.Reset();
  if (out_desc) out_desc->clear();
  if (target_vendor.empty()) return false;
  ComPtr<IDXGIFactory1> factory;
  if (FAILED(::CreateDXGIFactory1(IID_PPV_ARGS(&factory))) || !factory) {
    return false;
  }
  for (UINT i = 0;; ++i) {
    ComPtr<IDXGIAdapter1> adapter;
    if (FAILED(factory->EnumAdapters1(i, &adapter)) || !adapter) {
      break;
    }
    DXGI_ADAPTER_DESC1 desc{};
    if (FAILED(adapter->GetDesc1(&desc))) {
      continue;
    }
    if ((desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0) {
      continue;
    }
    const std::string desc_utf8 = wide_to_utf8_cap(desc.Description);
    if (classify_dxgi_adapter_vendor(desc.VendorId, desc_utf8) == target_vendor) {
      out_adapter = adapter;
      if (out_desc) *out_desc = desc_utf8;
      return true;
    }
  }
  return false;
}

std::string query_adapter_vendor_for_d3d11_device(ID3D11Device* dev) {
  if (!dev) return {};
  ComPtr<IDXGIDevice> dxgi_dev;
  if (FAILED(dev->QueryInterface(IID_PPV_ARGS(&dxgi_dev))) || !dxgi_dev) {
    return {};
  }
  ComPtr<IDXGIAdapter> adapter;
  if (FAILED(dxgi_dev->GetAdapter(&adapter)) || !adapter) {
    return {};
  }
  DXGI_ADAPTER_DESC desc{};
  if (FAILED(adapter->GetDesc(&desc))) {
    return {};
  }
  return classify_dxgi_adapter_vendor(desc.VendorId, wide_to_utf8_cap(desc.Description));
}

bool is_d3d_exclusive_fullscreen_active() {
  using QueryUserNotificationStateFn = HRESULT(WINAPI*)(int*);
  static QueryUserNotificationStateFn fn = []() -> QueryUserNotificationStateFn {
    HMODULE mod = ::GetModuleHandleW(L"shell32.dll");
    if (!mod) mod = ::LoadLibraryW(L"shell32.dll");
    if (!mod) return nullptr;
    return reinterpret_cast<QueryUserNotificationStateFn>(
        ::GetProcAddress(mod, "SHQueryUserNotificationState"));
  }();
  if (!fn) return false;
  int state = 0;
  // QUNS_RUNNING_D3D_FULL_SCREEN == 3 in shellapi.h
  return SUCCEEDED(fn(&state)) && state == 3;
}

bool is_exclusive_fullscreen_on_rect(const DesktopRect& rect) {
  if (!is_d3d_exclusive_fullscreen_active()) {
    return false;
  }
  HWND fg = ::GetForegroundWindow();
  if (!fg) {
    return true;
  }
  RECT wr{};
  if (!::GetWindowRect(fg, &wr)) {
    return true;
  }
  const int inter_l = std::max<int>(static_cast<int>(wr.left), rect.left);
  const int inter_t = std::max<int>(static_cast<int>(wr.top), rect.top);
  const int inter_r = std::min<int>(static_cast<int>(wr.right), rect.left + rect.width);
  const int inter_b = std::min<int>(static_cast<int>(wr.bottom), rect.top + rect.height);
  if (inter_r <= inter_l || inter_b <= inter_t) {
    return false;
  }
  const int64_t inter_area = static_cast<int64_t>(inter_r - inter_l) * static_cast<int64_t>(inter_b - inter_t);
  const int64_t rect_area = static_cast<int64_t>(std::max(1, rect.width)) * static_cast<int64_t>(std::max(1, rect.height));
  return inter_area * 2 >= rect_area;
}

HDESK open_active_input_desktop() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, MAXIMUM_ALLOWED);
  }
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS | DESKTOP_SWITCHDESKTOP | GENERIC_READ);
  }
  return desk;
}

std::wstring query_active_input_desktop_name() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, DESKTOP_READOBJECTS);
  if (!desk) {
    desk = open_active_input_desktop();
  }
  if (!desk) {
    return {};
  }
  std::wstring name = query_desktop_name(desk);
  ::CloseDesktop(desk);
  return name;
}

bool switch_thread_to_input_desktop(HDC* release_gdi_dc = nullptr, std::wstring* bound_desktop_out = nullptr) {
  HDESK desk = open_active_input_desktop();
  if (!desk) {
    if (bound_desktop_out) {
      *bound_desktop_out = query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
    }
    return false;
  }

  std::wstring cur_name = query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
  std::wstring dst_name = query_desktop_name(desk);
  if (cur_name.empty() || dst_name.empty() || _wcsicmp(cur_name.c_str(), dst_name.c_str()) != 0) {
    if (release_gdi_dc && *release_gdi_dc) {
      ::ReleaseDC(nullptr, *release_gdi_dc);
      *release_gdi_dc = nullptr;
    }
    const BOOL set_ok = ::SetThreadDesktop(desk);
    const DWORD err = set_ok ? 0 : ::GetLastError();
    ::CloseDesktop(desk);
    if (!set_ok) {
      std::fprintf(stderr, "[dxgi] SetThreadDesktop(%ls -> %ls) failed (err=%lu)\n",
                   cur_name.empty() ? L"?" : cur_name.c_str(),
                   dst_name.empty() ? L"?" : dst_name.c_str(),
                   static_cast<unsigned long>(err));
      if (bound_desktop_out) {
        *bound_desktop_out = query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
      }
      return false;
    }
    if (bound_desktop_out) {
      *bound_desktop_out = !dst_name.empty() ? dst_name : query_desktop_name(::GetThreadDesktop(::GetCurrentThreadId()));
    }
    return true;
  }
  if (bound_desktop_out) {
    *bound_desktop_out = dst_name;
  }
  ::CloseDesktop(desk);
  return false;
}

HRESULT try_duplicate_output(IDXGIOutput* output, ID3D11Device* dev, ComPtr<IDXGIOutputDuplication>& dup_out, bool quick) {
  const int max_attempts = quick ? 2 : 6;
  const int wait_ms = quick ? 40 : 100;
  HRESULT hr = E_FAIL;
  ComPtr<IDXGIOutput5> output5;
  if (SUCCEEDED(output->QueryInterface(IID_PPV_ARGS(&output5))) && output5) {
    const DXGI_FORMAT fmts[] = {DXGI_FORMAT_B8G8R8A8_UNORM};
    for (int attempt = 0; attempt < max_attempts; ++attempt) {
      switch_thread_to_input_desktop();
      hr = output5->DuplicateOutput1(dev, 0, 1, fmts, &dup_out);
      if (SUCCEEDED(hr) && dup_out) {
        return hr;
      }
      if (attempt + 1 < max_attempts) {
        std::this_thread::sleep_for(std::chrono::milliseconds(wait_ms));
      }
    }
  }

  ComPtr<IDXGIOutput1> output1;
  if (FAILED(output->QueryInterface(IID_PPV_ARGS(&output1))) || !output1) {
    return hr;
  }
  for (int attempt = 0; attempt < max_attempts; ++attempt) {
    switch_thread_to_input_desktop();
    hr = output1->DuplicateOutput(dev, &dup_out);
    if (SUCCEEDED(hr) && dup_out) {
      return hr;
    }
    if (attempt + 1 < max_attempts) {
      std::this_thread::sleep_for(std::chrono::milliseconds(wait_ms));
    }
  }
  return hr;
}

uint16_t clamp_u16(int v, int max_v) {
  if (v < 0) return 0;
  if (v >= max_v) return static_cast<uint16_t>(max_v > 0 ? max_v - 1 : 0);
  return static_cast<uint16_t>(v);
}

inline uint8_t clamp_u8(int v) {
  return static_cast<uint8_t>(std::clamp(v, 0, 255));
}

inline uint8_t rgb_to_y_bt709_limited(int r, int g, int b) {
  return clamp_u8(((187 * r + 629 * g + 63 * b + 512) >> 10) + 16);
}

inline void rgb_sum4_to_uv_bt709_limited(int r_sum, int g_sum, int b_sum, uint8_t& out_u, uint8_t& out_v) {
  out_u = clamp_u8(((-103 * r_sum - 347 * g_sum + 450 * b_sum + 2048) >> 12) + 128);
  out_v = clamp_u8(((450 * r_sum - 409 * g_sum - 41 * b_sum + 2048) >> 12) + 128);
}

struct BilinearTable {
  uint32_t src_w = 0;
  uint32_t src_h = 0;
  uint32_t dst_w = 0;
  uint32_t dst_h = 0;
  std::vector<uint32_t> sx0;
  std::vector<uint32_t> sx1;
  std::vector<int> wx;
  std::vector<uint32_t> sy0;
  std::vector<uint32_t> sy1;
  std::vector<int> wy;

  void ensure(uint32_t sw, uint32_t sh, uint32_t dw, uint32_t dh) {
    if (src_w == sw && src_h == sh && dst_w == dw && dst_h == dh && sx0.size() == dw && sy0.size() == dh) {
      return;
    }
    src_w = sw;
    src_h = sh;
    dst_w = dw;
    dst_h = dh;
    sx0.resize(dw);
    sx1.resize(dw);
    wx.resize(dw);
    sy0.resize(dh);
    sy1.resize(dh);
    wy.resize(dh);
    for (uint32_t x = 0; x < dw; ++x) {
      double fx = ((static_cast<double>(x) + 0.5) * static_cast<double>(sw)) / static_cast<double>(dw) - 0.5;
      fx = std::clamp(fx, 0.0, static_cast<double>(sw > 0 ? sw - 1 : 0));
      uint32_t i0 = static_cast<uint32_t>(fx);
      uint32_t i1 = std::min(i0 + 1, sw > 0 ? sw - 1 : 0);
      sx0[x] = i0 * 4;
      sx1[x] = i1 * 4;
      wx[x] = static_cast<int>(std::lround((fx - static_cast<double>(i0)) * 256.0));
    }
    for (uint32_t y = 0; y < dh; ++y) {
      double fy = ((static_cast<double>(y) + 0.5) * static_cast<double>(sh)) / static_cast<double>(dh) - 0.5;
      fy = std::clamp(fy, 0.0, static_cast<double>(sh > 0 ? sh - 1 : 0));
      uint32_t i0 = static_cast<uint32_t>(fy);
      uint32_t i1 = std::min(i0 + 1, sh > 0 ? sh - 1 : 0);
      sy0[y] = i0;
      sy1[y] = i1;
      wy[y] = static_cast<int>(std::lround((fy - static_cast<double>(i0)) * 256.0));
    }
  }
};

void convert_bgra_band_unscaled(
    const uint8_t* src_bgra,
    uint32_t src_pitch,
    uint8_t* dst_nv12,
    uint32_t width,
    uint32_t height,
    uint32_t y_begin,
    uint32_t y_end) {
#if defined(LDQ_HAS_SSE2)
  const __m128i zero = _mm_setzero_si128();
  const __m128i coef_y = _mm_setr_epi16(63, 629, 187, 0, 63, 629, 187, 0);
  const __m128i coef_u = _mm_setr_epi16(450, -347, -103, 0, 450, -347, -103, 0);
  const __m128i coef_v = _mm_setr_epi16(-41, -409, 450, 0, -41, -409, 450, 0);
  const __m128i bias_512 = _mm_set1_epi32(512);
  const __m128i bias_2048 = _mm_set1_epi32(2048);
  const __m128i off_16 = _mm_set1_epi32(16);
  const __m128i off_128 = _mm_set1_epi32(128);
#endif

  uint8_t* uv_base = dst_nv12 + static_cast<size_t>(width) * height;
  for (uint32_t y = y_begin; y + 1 < y_end; y += 2) {
    const uint8_t* row0 = src_bgra + static_cast<size_t>(y) * src_pitch;
    const uint8_t* row1 = row0 + src_pitch;
    uint8_t* y_out0 = dst_nv12 + static_cast<size_t>(y) * width;
    uint8_t* y_out1 = y_out0 + width;
    uint8_t* uv_out = uv_base + static_cast<size_t>(y / 2) * width;

    uint32_t x = 0;
#if defined(LDQ_HAS_SSE2)
    for (; x + 4 <= width; x += 4) {
      const __m128i bgra0 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(row0 + x * 4));
      const __m128i bgra1 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(row1 + x * 4));

      const __m128i r0_01 = _mm_unpacklo_epi8(bgra0, zero);
      const __m128i r0_23 = _mm_unpackhi_epi8(bgra0, zero);
      const __m128i r1_01 = _mm_unpacklo_epi8(bgra1, zero);
      const __m128i r1_23 = _mm_unpackhi_epi8(bgra1, zero);

      auto store_y4 = [&](const __m128i& p01, const __m128i& p23, uint8_t* dst) {
        const __m128i m01 = _mm_madd_epi16(p01, coef_y);
        const __m128i m23 = _mm_madd_epi16(p23, coef_y);
        const __m128i ev = _mm_castps_si128(_mm_shuffle_ps(_mm_castsi128_ps(m01), _mm_castsi128_ps(m23), _MM_SHUFFLE(2, 0, 2, 0)));
        const __m128i od = _mm_castps_si128(_mm_shuffle_ps(_mm_castsi128_ps(m01), _mm_castsi128_ps(m23), _MM_SHUFFLE(3, 1, 3, 1)));
        const __m128i sum = _mm_add_epi32(_mm_add_epi32(ev, od), bias_512);
        const __m128i yi = _mm_add_epi32(_mm_srai_epi32(sum, 10), off_16);
        const __m128i p16 = _mm_packs_epi32(yi, yi);
        const __m128i p8 = _mm_packus_epi16(p16, p16);
        const uint32_t packed = static_cast<uint32_t>(_mm_cvtsi128_si32(p8));
        std::memcpy(dst, &packed, sizeof(packed));
      };

      store_y4(r0_01, r0_23, y_out0 + x);
      store_y4(r1_01, r1_23, y_out1 + x);

      const __m128i v01 = _mm_add_epi16(r0_01, r1_01);
      const __m128i v23 = _mm_add_epi16(r0_23, r1_23);
      const __m128i s0 = _mm_add_epi16(v01, _mm_shuffle_epi32(v01, _MM_SHUFFLE(1, 0, 3, 2)));
      const __m128i s1 = _mm_add_epi16(v23, _mm_shuffle_epi32(v23, _MM_SHUFFLE(1, 0, 3, 2)));
      const __m128i sum01 = _mm_unpacklo_epi64(s0, s1);

      const __m128i mu = _mm_madd_epi16(sum01, coef_u);
      const __m128i mv = _mm_madd_epi16(sum01, coef_v);
      const __m128i uv_ev = _mm_castps_si128(_mm_shuffle_ps(_mm_castsi128_ps(mu), _mm_castsi128_ps(mv), _MM_SHUFFLE(2, 0, 2, 0)));
      const __m128i uv_od = _mm_castps_si128(_mm_shuffle_ps(_mm_castsi128_ps(mu), _mm_castsi128_ps(mv), _MM_SHUFFLE(3, 1, 3, 1)));
      const __m128i uv_i32 = _mm_add_epi32(_mm_srai_epi32(_mm_add_epi32(_mm_add_epi32(uv_ev, uv_od), bias_2048), 12), off_128);
      const __m128i uv_interleaved = _mm_shuffle_epi32(uv_i32, _MM_SHUFFLE(3, 1, 2, 0));
      const __m128i uv16 = _mm_packs_epi32(uv_interleaved, uv_interleaved);
      const __m128i uv8 = _mm_packus_epi16(uv16, uv16);
      const uint32_t uv_packed = static_cast<uint32_t>(_mm_cvtsi128_si32(uv8));
      std::memcpy(uv_out + x, &uv_packed, sizeof(uv_packed));
    }
#elif defined(LDQ_HAS_NEON)
    auto store_y8 = [](uint8x8_t b, uint8x8_t g, uint8x8_t r, uint8_t* dst) {
      const uint16x8_t b16 = vmovl_u8(b);
      const uint16x8_t g16 = vmovl_u8(g);
      const uint16x8_t r16 = vmovl_u8(r);

      uint32x4_t lo = vdupq_n_u32(512);
      lo = vmlal_n_u16(lo, vget_low_u16(b16), 63);
      lo = vmlal_n_u16(lo, vget_low_u16(g16), 629);
      lo = vmlal_n_u16(lo, vget_low_u16(r16), 187);

      uint32x4_t hi = vdupq_n_u32(512);
      hi = vmlal_n_u16(hi, vget_high_u16(b16), 63);
      hi = vmlal_n_u16(hi, vget_high_u16(g16), 629);
      hi = vmlal_n_u16(hi, vget_high_u16(r16), 187);

      const uint16x8_t y16 = vaddq_u16(vcombine_u16(vshrn_n_u32(lo, 10), vshrn_n_u32(hi, 10)), vdupq_n_u16(16));
      vst1_u8(dst, vqmovn_u16(y16));
    };

    for (; x + 8 <= width; x += 8) {
      const uint8x8x4_t r0 = vld4_u8(row0 + x * 4);
      const uint8x8x4_t r1 = vld4_u8(row1 + x * 4);

      store_y8(r0.val[0], r0.val[1], r0.val[2], y_out0 + x);
      store_y8(r1.val[0], r1.val[1], r1.val[2], y_out1 + x);

      const int32x4_t bs = vreinterpretq_s32_u32(vpaddlq_u16(vaddl_u8(r0.val[0], r1.val[0])));
      const int32x4_t gs = vreinterpretq_s32_u32(vpaddlq_u16(vaddl_u8(r0.val[1], r1.val[1])));
      const int32x4_t rs = vreinterpretq_s32_u32(vpaddlq_u16(vaddl_u8(r0.val[2], r1.val[2])));

      int32x4_t u32 = vdupq_n_s32(2048);
      u32 = vmlaq_n_s32(u32, bs, 450);
      u32 = vmlaq_n_s32(u32, gs, -347);
      u32 = vmlaq_n_s32(u32, rs, -103);
      u32 = vaddq_s32(vshrq_n_s32(u32, 12), vdupq_n_s32(128));

      int32x4_t v32 = vdupq_n_s32(2048);
      v32 = vmlaq_n_s32(v32, rs, 450);
      v32 = vmlaq_n_s32(v32, gs, -409);
      v32 = vmlaq_n_s32(v32, bs, -41);
      v32 = vaddq_s32(vshrq_n_s32(v32, 12), vdupq_n_s32(128));

      const uint16x4_t u16 = vqmovun_s32(u32);
      const uint16x4_t v16 = vqmovun_s32(v32);
      const uint8x8_t u8 = vqmovn_u16(vcombine_u16(u16, u16));
      const uint8x8_t v8 = vqmovn_u16(vcombine_u16(v16, v16));
      const uint8x8x2_t uv = vzip_u8(u8, v8);
      vst1_u8(uv_out + x, uv.val[0]);
    }
#endif

    for (; x + 1 < width; x += 2) {
      const uint8_t* p00 = row0 + x * 4;
      const uint8_t* p01 = p00 + 4;
      const uint8_t* p10 = row1 + x * 4;
      const uint8_t* p11 = p10 + 4;
      y_out0[x] = rgb_to_y_bt709_limited(p00[2], p00[1], p00[0]);
      y_out0[x + 1] = rgb_to_y_bt709_limited(p01[2], p01[1], p01[0]);
      y_out1[x] = rgb_to_y_bt709_limited(p10[2], p10[1], p10[0]);
      y_out1[x + 1] = rgb_to_y_bt709_limited(p11[2], p11[1], p11[0]);
      int b_sum = p00[0] + p01[0] + p10[0] + p11[0];
      int g_sum = p00[1] + p01[1] + p10[1] + p11[1];
      int r_sum = p00[2] + p01[2] + p10[2] + p11[2];
      rgb_sum4_to_uv_bt709_limited(r_sum, g_sum, b_sum, uv_out[x], uv_out[x + 1]);
    }
  }
}

void convert_bgra_band_scaled(
    const uint8_t* src_bgra,
    uint32_t src_pitch,
    const BilinearTable& tbl,
    uint8_t* dst_nv12,
    uint32_t y_begin,
    uint32_t y_end) {
  const uint32_t width = tbl.dst_w;
  const uint32_t height = tbl.dst_h;
  uint8_t* uv_base = dst_nv12 + static_cast<size_t>(width) * height;

  auto sample_rgb = [&](const uint8_t* r0, const uint8_t* r1, int wy, int inv_wy, uint32_t x, int& out_r, int& out_g, int& out_b) {
    const uint32_t ox0 = tbl.sx0[x];
    const uint32_t ox1 = tbl.sx1[x];
    const int wx = tbl.wx[x];
    const int inv_wx = 256 - wx;
    const int w00 = inv_wx * inv_wy;
    const int w01 = wx * inv_wy;
    const int w10 = inv_wx * wy;
    const int w11 = wx * wy;
    const uint8_t* p00 = r0 + ox0;
    const uint8_t* p01 = r0 + ox1;
    const uint8_t* p10 = r1 + ox0;
    const uint8_t* p11 = r1 + ox1;
    out_b = (p00[0] * w00 + p01[0] * w01 + p10[0] * w10 + p11[0] * w11 + 32768) >> 16;
    out_g = (p00[1] * w00 + p01[1] * w01 + p10[1] * w10 + p11[1] * w11 + 32768) >> 16;
    out_r = (p00[2] * w00 + p01[2] * w01 + p10[2] * w10 + p11[2] * w11 + 32768) >> 16;
  };

  for (uint32_t y = y_begin; y + 1 < y_end; y += 2) {
    const uint8_t* s0_a = src_bgra + static_cast<size_t>(tbl.sy0[y]) * src_pitch;
    const uint8_t* s1_a = src_bgra + static_cast<size_t>(tbl.sy1[y]) * src_pitch;
    const int wy_a = tbl.wy[y];
    const int inv_wy_a = 256 - wy_a;

    const uint8_t* s0_b = src_bgra + static_cast<size_t>(tbl.sy0[y + 1]) * src_pitch;
    const uint8_t* s1_b = src_bgra + static_cast<size_t>(tbl.sy1[y + 1]) * src_pitch;
    const int wy_b = tbl.wy[y + 1];
    const int inv_wy_b = 256 - wy_b;

    uint8_t* y_out0 = dst_nv12 + static_cast<size_t>(y) * width;
    uint8_t* y_out1 = y_out0 + width;
    uint8_t* uv_out = uv_base + static_cast<size_t>(y / 2) * width;

    for (uint32_t x = 0; x + 1 < width; x += 2) {
      int r00, g00, b00, r01, g01, b01;
      int r10, g10, b10, r11, g11, b11;
      sample_rgb(s0_a, s1_a, wy_a, inv_wy_a, x, r00, g00, b00);
      sample_rgb(s0_a, s1_a, wy_a, inv_wy_a, x + 1, r01, g01, b01);
      sample_rgb(s0_b, s1_b, wy_b, inv_wy_b, x, r10, g10, b10);
      sample_rgb(s0_b, s1_b, wy_b, inv_wy_b, x + 1, r11, g11, b11);

      y_out0[x] = rgb_to_y_bt709_limited(r00, g00, b00);
      y_out0[x + 1] = rgb_to_y_bt709_limited(r01, g01, b01);
      y_out1[x] = rgb_to_y_bt709_limited(r10, g10, b10);
      y_out1[x + 1] = rgb_to_y_bt709_limited(r11, g11, b11);
      rgb_sum4_to_uv_bt709_limited(r00 + r01 + r10 + r11, g00 + g01 + g10 + g11, b00 + b01 + b10 + b11,
                                   uv_out[x], uv_out[x + 1]);
    }
  }
}

}  // namespace

struct DxgiCapturer::CpuWorkerPool {
  std::vector<std::thread> workers;
  BilinearTable bilinear_tbl;
  std::mutex mu;
  std::condition_variable cv_work;
  std::condition_variable cv_done;
  bool stop = false;
  uint64_t epoch = 0;
  uint32_t active_tasks = 0;
  uint32_t finished_tasks = 0;
  std::function<void(uint32_t)> task_fn;

  CpuWorkerPool() {
    uint32_t hc = std::thread::hardware_concurrency();
    uint32_t extra = (hc >= 4) ? std::clamp<uint32_t>(hc / 2 - 1, 1U, 7U) : 0U;
    for (uint32_t i = 0; i < extra; ++i) {
      workers.emplace_back([this, idx = i]() {
        uint64_t seen_epoch = 0;
        for (;;) {
          std::function<void(uint32_t)> fn;
          {
            std::unique_lock<std::mutex> lk(mu);
            cv_work.wait(lk, [&]() { return stop || (epoch != seen_epoch && idx + 1 < active_tasks); });
            if (stop) break;
            seen_epoch = epoch;
            fn = task_fn;
          }
          if (fn) {
            fn(idx);
          }
          {
            std::lock_guard<std::mutex> lk(mu);
            if (++finished_tasks >= active_tasks) {
              cv_done.notify_one();
            }
          }
        }
      });
    }
  }

  ~CpuWorkerPool() {
    {
      std::lock_guard<std::mutex> lk(mu);
      stop = true;
    }
    cv_work.notify_all();
    for (auto& w : workers) {
      if (w.joinable()) w.join();
    }
  }

  template <typename BandFn>
  void run_even_bands(uint32_t y_begin, uint32_t y_end, BandFn&& fn) {
    if (y_begin >= y_end) return;
    const uint32_t rows = y_end - y_begin;
    const uint32_t total_chunks = (workers.empty() || rows < 128) ? 1U : static_cast<uint32_t>(workers.size() + 1);
    if (total_chunks <= 1) {
      fn(y_begin, y_end);
      return;
    }

    auto chunk_bounds = [&](uint32_t idx) -> std::pair<uint32_t, uint32_t> {
      uint32_t a = y_begin + ((rows * idx) / total_chunks);
      uint32_t b = y_begin + ((rows * (idx + 1)) / total_chunks);
      if (idx > 0) a &= ~1U;
      if (idx + 1 < total_chunks) b &= ~1U;
      return {a, b};
    };

    {
      std::lock_guard<std::mutex> lk(mu);
      task_fn = [&](uint32_t worker_idx) {
        auto [a, b] = chunk_bounds(worker_idx);
        if (a < b) fn(a, b);
      };
      active_tasks = total_chunks;
      finished_tasks = 0;
      ++epoch;
    }
    cv_work.notify_all();

    {
      auto [a, b] = chunk_bounds(total_chunks - 1);
      if (a < b) fn(a, b);
    }

    {
      std::unique_lock<std::mutex> lk(mu);
      ++finished_tasks;
      cv_done.wait(lk, [&]() { return finished_tasks >= active_tasks; });
      task_fn = nullptr;
    }
  }
};

namespace {

constexpr DWORD kCursorSuppressedFlag = 0x00000002U;

HCURSOR read_class_cursor_no_attach(HWND hw) {
  if (!hw || !::IsWindow(hw)) {
    return nullptr;
  }
  HWND root = ::GetAncestor(hw, GA_ROOT);
  HCURSOR hc = reinterpret_cast<HCURSOR>(::GetClassLongPtrW(hw, GCLP_HCURSOR));
  if (!hc && root && root != hw) {
    hc = reinterpret_cast<HCURSOR>(::GetClassLongPtrW(root, GCLP_HCURSOR));
  }
  return hc;
}

}  // namespace

bool should_run_suppressed_cursor_probe(
    bool has_last_probe,
    bool same_pt,
    bool same_hwnd,
    int64_t elapsed_ms,
    bool defer_for_mouse_btn,
    bool settled_after_move) {
  if (defer_for_mouse_btn) {
    return false;
  }
  if (!has_last_probe) {
    return true;
  }
  if (!same_pt) {
    return elapsed_ms >= 8;
  }
  if (!same_hwnd) {
    return elapsed_ms >= 60;
  }
  // Perform at most one post-move settle probe after DoubleClickTime has elapsed;
  // never poll AttachThreadInput periodically while stationary.
  return !settled_after_move && elapsed_ms >= 650;
}

struct DxgiCapturer::SuppressedCursorProbe {
  std::mutex mu;
  std::condition_variable cv_req;
  std::condition_variable cv_done;
  std::thread worker;
  bool stop = false;
  bool has_request = false;
  bool in_flight = false;
  POINT req_pt{};
  uint64_t req_seq = 0;
  uint64_t done_seq = 0;
  HCURSOR cached_hc = nullptr;
  POINT last_probe_pt{LONG_MIN, LONG_MIN};
  HWND last_probe_hwnd = nullptr;
  bool settled_after_move = false;
  std::chrono::steady_clock::time_point last_probe_at{};

  SuppressedCursorProbe() {
    worker = std::thread([this]() { worker_loop(); });
  }

  ~SuppressedCursorProbe() {
    {
      std::lock_guard<std::mutex> lk(mu);
      stop = true;
    }
    cv_req.notify_all();
    if (worker.joinable()) {
      worker.join();
    }
  }

  HCURSOR resolve(POINT pt) {
    const bool defer_for_mouse_btn = should_defer_thread_input_cursor_probe(pt);
    std::unique_lock<std::mutex> lk(mu);
    const auto now = std::chrono::steady_clock::now();
    const bool has_last_probe = (last_probe_at.time_since_epoch().count() != 0);
    const bool same_pt = has_last_probe && (pt.x == last_probe_pt.x && pt.y == last_probe_pt.y);
    const int64_t elapsed_ms = has_last_probe
                                   ? std::chrono::duration_cast<std::chrono::milliseconds>(now - last_probe_at).count()
                                   : 0;
    bool same_hwnd = true;
    HWND cur_hwnd = last_probe_hwnd;
    if (has_last_probe && same_pt && !defer_for_mouse_btn && elapsed_ms >= 60) {
      cur_hwnd = ::WindowFromPoint(pt);
      same_hwnd = (cur_hwnd == last_probe_hwnd);
    }

    if (!should_run_suppressed_cursor_probe(
            has_last_probe, same_pt, same_hwnd, elapsed_ms, defer_for_mouse_btn, settled_after_move)) {
      if (cached_hc) {
        return cached_hc;
      }
      if (defer_for_mouse_btn) {
        HCURSOR safe_hc = read_class_cursor_no_attach(::WindowFromPoint(pt));
        return safe_hc ? safe_hc : ::LoadCursorW(nullptr, MAKEINTRESOURCEW(32512));
      }
      return nullptr;
    }
    if (in_flight) {
      return cached_hc;
    }

    const bool is_settle_probe = has_last_probe && same_pt && same_hwnd;
    settled_after_move = is_settle_probe;
    if (!same_pt || !same_hwnd) {
      last_probe_hwnd = (cur_hwnd != nullptr) ? cur_hwnd : ::WindowFromPoint(pt);
    }
    last_probe_pt = pt;
    last_probe_at = now;
    req_pt = pt;
    has_request = true;
    in_flight = true;
    const uint64_t my_seq = ++req_seq;
    cv_req.notify_one();

    cv_done.wait_for(lk, std::chrono::milliseconds(4), [&]() {
      return stop || done_seq >= my_seq;
    });
    return cached_hc;
  }

 private:
  static HCURSOR query_thread_cursor_checked(DWORD self_tid, HWND hw) {
    if (!hw || !::IsWindow(hw) || ::IsHungAppWindow(hw)) {
      return nullptr;
    }
    HWND root = ::GetAncestor(hw, GA_ROOT);
    if (root && ::IsHungAppWindow(root)) {
      return nullptr;
    }

    auto read_tid = [&](DWORD tid) -> HCURSOR {
      if (!tid) return nullptr;
      if (tid == self_tid) return ::GetCursor();
      if (!::AttachThreadInput(self_tid, tid, TRUE)) {
        return nullptr;
      }
      HCURSOR hc = ::GetCursor();
      ::AttachThreadInput(self_tid, tid, FALSE);
      return hc;
    };

    HCURSOR hc = read_tid(::GetWindowThreadProcessId(hw, nullptr));
    if (!hc && root && root != hw) {
      hc = read_tid(::GetWindowThreadProcessId(root, nullptr));
    }
    if (!hc) {
      hc = read_class_cursor_no_attach(hw);
    }
    return hc;
  }

  static HCURSOR probe_cursor_at(POINT pt, std::chrono::steady_clock::time_point& last_desk_sync) {
    if (is_touch_cursor_suppressed()) {
      return nullptr;
    }
    const auto now = std::chrono::steady_clock::now();
    if (last_desk_sync.time_since_epoch().count() == 0 ||
        (now - last_desk_sync) >= std::chrono::milliseconds(500)) {
      switch_thread_to_input_desktop();
      last_desk_sync = now;
    }

    const DWORD self_tid = ::GetCurrentThreadId();
    HCURSOR hc = nullptr;

    // Prefer the active foreground capture/resize-move window while dragging,
    // since fast border drags can transiently leave WindowFromPoint behind the pointer.
    if (HWND fg = ::GetForegroundWindow()) {
      DWORD fg_tid = ::GetWindowThreadProcessId(fg, nullptr);
      GUITHREADINFO gti{};
      gti.cbSize = sizeof(gti);
      if (fg_tid && ::GetGUIThreadInfo(fg_tid, &gti)) {
        const bool in_drag_or_menu =
            gti.hwndCapture != nullptr ||
            (gti.flags & (GUI_INMOVESIZE | GUI_INMENUMODE | GUI_POPUPMENUMODE)) != 0;
        if (in_drag_or_menu) {
          HWND drag_hwnd = gti.hwndCapture ? gti.hwndCapture : (gti.hwndActive ? gti.hwndActive : fg);
          hc = query_thread_cursor_checked(self_tid, drag_hwnd);
        }
      }
    }

    if (!hc) {
      hc = query_thread_cursor_checked(self_tid, ::WindowFromPoint(pt));
    }
    if (!hc) {
      hc = ::LoadCursorW(nullptr, MAKEINTRESOURCEW(32512));  // IDC_ARROW
    }
    return hc;
  }

  void worker_loop() {
    std::chrono::steady_clock::time_point last_desk_sync{};
    for (;;) {
      POINT pt{};
      uint64_t seq = 0;
      {
        std::unique_lock<std::mutex> lk(mu);
        cv_req.wait(lk, [&]() { return stop || has_request; });
        if (stop) break;
        pt = req_pt;
        seq = req_seq;
        has_request = false;
      }

      HCURSOR resolved = probe_cursor_at(pt, last_desk_sync);

      {
        std::lock_guard<std::mutex> lk(mu);
        if (resolved) {
          cached_hc = resolved;
        }
        done_seq = seq;
        in_flight = false;
      }
      cv_done.notify_all();
    }
  }
};

void fit_preserving_aspect(
    uint32_t cap_w,
    uint32_t cap_h,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t& out_w,
    uint32_t& out_h) {
  if (cap_w == 0 || cap_h == 0) {
    out_w = std::max<uint32_t>(320, req_w & ~1U);
    out_h = std::max<uint32_t>(240, req_h & ~1U);
    return;
  }
  if (req_w == 0 || req_h == 0) {
    const bool portrait = cap_h > cap_w;
    const uint32_t max_w = portrait ? 2400U : 3840U;
    const uint32_t max_h = portrait ? 3840U : 2400U;
    if (cap_w <= max_w && cap_h <= max_h) {
      out_w = std::max<uint32_t>(320, cap_w & ~1U);
      out_h = std::max<uint32_t>(240, cap_h & ~1U);
      return;
    }
    double sw = static_cast<double>(max_w) / static_cast<double>(cap_w);
    double sh = static_cast<double>(max_h) / static_cast<double>(cap_h);
    double scale = std::min(1.0, std::min(sw, sh));
    out_w = std::max<uint32_t>(320, static_cast<uint32_t>(std::lround(cap_w * scale)) & ~1U);
    out_h = std::max<uint32_t>(240, static_cast<uint32_t>(std::lround(cap_h * scale)) & ~1U);
    return;
  }
  double sw = static_cast<double>(req_w) / static_cast<double>(cap_w);
  double sh = static_cast<double>(req_h) / static_cast<double>(cap_h);
  double scale = std::min(1.0, std::min(sw, sh));
  out_w = std::max<uint32_t>(320, static_cast<uint32_t>(std::lround(cap_w * scale)) & ~1U);
  out_h = std::max<uint32_t>(240, static_cast<uint32_t>(std::lround(cap_h * scale)) & ~1U);
}

void dxgi_position_to_hotspot_stream(
    int pos_x,
    int pos_y,
    uint16_t hot_x,
    uint16_t hot_y,
    uint32_t capture_w,
    uint32_t capture_h,
    uint32_t stream_w,
    uint32_t stream_h,
    uint16_t& out_x,
    uint16_t& out_y) {
  // DXGI PointerPosition.Position is the top-left of the pointer sprite; convert back to
  // desktop hotspot before scaling into stream space so client hotX/hotY subtraction aligns 1:1.
  const int64_t hotspot_cap_x = static_cast<int64_t>(pos_x) + static_cast<int64_t>(hot_x);
  const int64_t hotspot_cap_y = static_cast<int64_t>(pos_y) + static_cast<int64_t>(hot_y);
  const int mapped_x = static_cast<int>((hotspot_cap_x * stream_w) / std::max<uint32_t>(1, capture_w));
  const int mapped_y = static_cast<int>((hotspot_cap_y * stream_h) / std::max<uint32_t>(1, capture_h));
  out_x = clamp_u16(mapped_x, static_cast<int>(stream_w));
  out_y = clamp_u16(mapped_y, static_cast<int>(stream_h));
}

DXGI_MODE_ROTATION normalize_dxgi_rotation(DXGI_MODE_ROTATION rot) {
  switch (rot) {
    case DXGI_MODE_ROTATION_ROTATE90:
    case DXGI_MODE_ROTATION_ROTATE180:
    case DXGI_MODE_ROTATION_ROTATE270:
      return rot;
    default:
      return DXGI_MODE_ROTATION_IDENTITY;
  }
}

DXGI_MODE_ROTATION inverse_dxgi_rotation(DXGI_MODE_ROTATION rot) {
  switch (normalize_dxgi_rotation(rot)) {
    case DXGI_MODE_ROTATION_ROTATE90:
      return DXGI_MODE_ROTATION_ROTATE270;
    case DXGI_MODE_ROTATION_ROTATE180:
      return DXGI_MODE_ROTATION_ROTATE180;
    case DXGI_MODE_ROTATION_ROTATE270:
      return DXGI_MODE_ROTATION_ROTATE90;
    default:
      return DXGI_MODE_ROTATION_IDENTITY;
  }
}

namespace {
int dxgi_rotation_degrees(DXGI_MODE_ROTATION rot) {
  switch (normalize_dxgi_rotation(rot)) {
    case DXGI_MODE_ROTATION_ROTATE90:
      return 90;
    case DXGI_MODE_ROTATION_ROTATE180:
      return 180;
    case DXGI_MODE_ROTATION_ROTATE270:
      return 270;
    default:
      return 0;
  }
}

D3D11_VIDEO_PROCESSOR_ROTATION to_vp_rotation(DXGI_MODE_ROTATION rot) {
  switch (normalize_dxgi_rotation(rot)) {
    case DXGI_MODE_ROTATION_ROTATE90:
      return D3D11_VIDEO_PROCESSOR_ROTATION_90;
    case DXGI_MODE_ROTATION_ROTATE180:
      return D3D11_VIDEO_PROCESSOR_ROTATION_180;
    case DXGI_MODE_ROTATION_ROTATE270:
      return D3D11_VIDEO_PROCESSOR_ROTATION_270;
    default:
      return D3D11_VIDEO_PROCESSOR_ROTATION_IDENTITY;
  }
}
}  // namespace

bool rotate_bgra_buffer(
    const uint8_t* src_bgra,
    uint32_t src_pitch,
    uint32_t src_w,
    uint32_t src_h,
    DXGI_MODE_ROTATION rotation,
    std::vector<uint8_t>& out_bgra,
    uint32_t& out_w,
    uint32_t& out_h) {
  out_w = 0;
  out_h = 0;
  if (!src_bgra || src_w == 0 || src_h == 0 || src_pitch < src_w * 4U) {
    return false;
  }
  const DXGI_MODE_ROTATION norm = normalize_dxgi_rotation(rotation);
  const bool swap_wh = (norm == DXGI_MODE_ROTATION_ROTATE90 || norm == DXGI_MODE_ROTATION_ROTATE270);
  const uint32_t dst_w = swap_wh ? src_h : src_w;
  const uint32_t dst_h = swap_wh ? src_w : src_h;
  out_bgra.resize(static_cast<size_t>(dst_w) * dst_h * 4U);

  if (norm == DXGI_MODE_ROTATION_IDENTITY) {
    const size_t row_bytes = static_cast<size_t>(dst_w) * 4U;
    for (uint32_t y = 0; y < dst_h; ++y) {
      std::memcpy(out_bgra.data() + static_cast<size_t>(y) * row_bytes,
                  src_bgra + static_cast<size_t>(y) * src_pitch,
                  row_bytes);
    }
    out_w = dst_w;
    out_h = dst_h;
    return true;
  }

  uint32_t* dst_px = reinterpret_cast<uint32_t*>(out_bgra.data());
  if (norm == DXGI_MODE_ROTATION_ROTATE90) {
    for (uint32_t dy = 0; dy < dst_h; ++dy) {
      uint32_t* drow = dst_px + static_cast<size_t>(dy) * dst_w;
      const uint32_t sx = dy;
      for (uint32_t dx = 0; dx < dst_w; ++dx) {
        const uint32_t sy = src_h - 1U - dx;
        const auto* srow = reinterpret_cast<const uint32_t*>(src_bgra + static_cast<size_t>(sy) * src_pitch);
        drow[dx] = srow[sx];
      }
    }
  } else if (norm == DXGI_MODE_ROTATION_ROTATE180) {
    for (uint32_t dy = 0; dy < dst_h; ++dy) {
      uint32_t* drow = dst_px + static_cast<size_t>(dy) * dst_w;
      const auto* srow = reinterpret_cast<const uint32_t*>(src_bgra + static_cast<size_t>(src_h - 1U - dy) * src_pitch);
      for (uint32_t dx = 0; dx < dst_w; ++dx) {
        drow[dx] = srow[src_w - 1U - dx];
      }
    }
  } else {
    for (uint32_t dy = 0; dy < dst_h; ++dy) {
      uint32_t* drow = dst_px + static_cast<size_t>(dy) * dst_w;
      const uint32_t sx = src_w - 1U - dy;
      for (uint32_t dx = 0; dx < dst_w; ++dx) {
        const uint32_t sy = dx;
        const auto* srow = reinterpret_cast<const uint32_t*>(src_bgra + static_cast<size_t>(sy) * src_pitch);
        drow[dx] = srow[sx];
      }
    }
  }

  out_w = dst_w;
  out_h = dst_h;
  return true;
}

const char* capture_pipeline_mode_tag(CapturePipelineMode mode) {
  switch (mode) {
    case CapturePipelineMode::kGdiCpu:
      return "gdi_cpu";
    case CapturePipelineMode::kGdiTargetGpu:
      return "gdi_gpu";
    case CapturePipelineMode::kDxgiSecureDesktop:
      return "dxgi_secure_desktop";
    case CapturePipelineMode::kDxgi:
    default:
      return "dxgi";
  }
}

CapturePipelineMode resolve_capture_pipeline_mode(
    const std::string& encoder_pref,
    const std::string& capture_mode_pref,
    bool is_default_desktop,
    const std::string& display_adapter_vendor,
    bool has_target_gpu_adapter,
    bool has_any_hardware_gpu) {
  const std::string norm = normalize_encoder_preference(encoder_pref);
  const std::string cap_mode = normalize_capture_mode_preference(capture_mode_pref);
  if (cap_mode != "gdi" || norm.empty() || !has_any_hardware_gpu) {
    return CapturePipelineMode::kDxgi;
  }
  if (norm == "cpu") {
    return is_default_desktop ? CapturePipelineMode::kGdiCpu : CapturePipelineMode::kDxgiSecureDesktop;
  }
  if (norm.rfind("gpu:", 0) == 0) {
    const std::string target_vendor = norm.substr(4);
    if (target_vendor == "nvidia") {
      return CapturePipelineMode::kDxgi;
    }
    if (!target_vendor.empty() && !display_adapter_vendor.empty() && display_adapter_vendor == target_vendor) {
      return CapturePipelineMode::kDxgi;
    }
    if (!is_default_desktop) {
      return CapturePipelineMode::kDxgiSecureDesktop;
    }
    return has_target_gpu_adapter ? CapturePipelineMode::kGdiTargetGpu : CapturePipelineMode::kGdiCpu;
  }
  return CapturePipelineMode::kDxgi;
}

bool should_reinit_for_desktop_change(
    const std::wstring& bound_desktop,
    const std::wstring& active_desktop,
    bool using_gdi_fallback,
    bool requested_force_gdi,
    bool offload_gdi_policy) {
  if (using_gdi_fallback && requested_force_gdi && !offload_gdi_policy) {
    return false;
  }
  if (active_desktop.empty()) {
    return false;
  }
  if (bound_desktop.empty()) {
    return true;
  }
  return _wcsicmp(bound_desktop.c_str(), active_desktop.c_str()) != 0;
}

bool bgra_buffers_differ_fast(const uint8_t* a, const uint8_t* b, size_t bytes) {
  if (!a || !b) return true;
  if (a == b || bytes == 0) return false;
  size_t i = 0;
#if defined(LDQ_HAS_SSE2)
  while (i + 64 <= bytes) {
    const __m128i va0 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(a + i));
    const __m128i vb0 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(b + i));
    const __m128i va1 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(a + i + 16));
    const __m128i vb1 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(b + i + 16));
    const __m128i va2 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(a + i + 32));
    const __m128i vb2 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(b + i + 32));
    const __m128i va3 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(a + i + 48));
    const __m128i vb3 = _mm_loadu_si128(reinterpret_cast<const __m128i*>(b + i + 48));
    const __m128i eq0 = _mm_cmpeq_epi8(va0, vb0);
    const __m128i eq1 = _mm_cmpeq_epi8(va1, vb1);
    const __m128i eq2 = _mm_cmpeq_epi8(va2, vb2);
    const __m128i eq3 = _mm_cmpeq_epi8(va3, vb3);
    const __m128i all_eq = _mm_and_si128(_mm_and_si128(eq0, eq1), _mm_and_si128(eq2, eq3));
    if (_mm_movemask_epi8(all_eq) != 0xFFFF) {
      return true;
    }
    i += 64;
  }
#elif defined(LDQ_HAS_NEON)
  while (i + 16 <= bytes) {
    const uint8x16_t va = vld1q_u8(a + i);
    const uint8x16_t vb = vld1q_u8(b + i);
    const uint8x16_t diff = veorq_u8(va, vb);
    if (vmaxvq_u8(diff) != 0) {
      return true;
    }
    i += 16;
  }
#endif
  while (i + 8 <= bytes) {
    uint64_t va = 0, vb = 0;
    std::memcpy(&va, a + i, 8);
    std::memcpy(&vb, b + i, 8);
    if (va != vb) return true;
    i += 8;
  }
  while (i < bytes) {
    if (a[i] != b[i]) return true;
    ++i;
  }
  return false;
}

double compute_bgra_rgb_divergence_pct(
    const uint8_t* a,
    size_t a_pitch,
    const uint8_t* b,
    size_t b_pitch,
    uint32_t width,
    uint32_t height,
    uint32_t sample_step) {
  if (!a || !b || width == 0 || height == 0) {
    return -1.0;
  }
  const uint32_t step = std::max<uint32_t>(1, sample_step);
  size_t total = 0;
  size_t diff = 0;
  for (uint32_t y = 0; y < height; y += step) {
    const uint8_t* ra = a + static_cast<size_t>(y) * a_pitch;
    const uint8_t* rb = b + static_cast<size_t>(y) * b_pitch;
    for (uint32_t x = 0; x < width; x += step) {
      const size_t off = static_cast<size_t>(x) * 4;
      const int db = std::abs(static_cast<int>(ra[off + 0]) - static_cast<int>(rb[off + 0]));
      const int dg = std::abs(static_cast<int>(ra[off + 1]) - static_cast<int>(rb[off + 1]));
      const int dr = std::abs(static_cast<int>(ra[off + 2]) - static_cast<int>(rb[off + 2]));
      ++total;
      if (db > 8 || dg > 8 || dr > 8) {
        ++diff;
      }
    }
  }
  if (total == 0) {
    return 0.0;
  }
  return (static_cast<double>(diff) * 100.0) / static_cast<double>(total);
}

namespace {

bool capture_gdi_bgra_snapshot(
    const DesktopRect& rect,
    uint32_t width,
    uint32_t height,
    std::vector<uint8_t>& out_bgra) {
  if (width == 0 || height == 0) {
    return false;
  }
  HDC screen_dc = ::GetDC(nullptr);
  if (!screen_dc) {
    return false;
  }
  HDC mem_dc = ::CreateCompatibleDC(screen_dc);
  if (!mem_dc) {
    ::ReleaseDC(nullptr, screen_dc);
    return false;
  }

  BITMAPINFO bmi{};
  bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
  bmi.bmiHeader.biWidth = static_cast<LONG>(width);
  bmi.bmiHeader.biHeight = -static_cast<LONG>(height);
  bmi.bmiHeader.biPlanes = 1;
  bmi.bmiHeader.biBitCount = 32;
  bmi.bmiHeader.biCompression = BI_RGB;
  void* bits = nullptr;
  HBITMAP dib = ::CreateDIBSection(mem_dc, &bmi, DIB_RGB_COLORS, &bits, nullptr, 0);
  if (!dib || !bits) {
    if (dib) ::DeleteObject(dib);
    ::DeleteDC(mem_dc);
    ::ReleaseDC(nullptr, screen_dc);
    return false;
  }

  HGDIOBJ old_obj = ::SelectObject(mem_dc, dib);
  const BOOL ok = ::BitBlt(
      mem_dc,
      0,
      0,
      static_cast<int>(width),
      static_cast<int>(height),
      screen_dc,
      rect.left,
      rect.top,
      SRCCOPY | CAPTUREBLT);
  if (ok) {
    const size_t total_bytes = static_cast<size_t>(width) * height * 4;
    out_bgra.resize(total_bytes);
    std::memcpy(out_bgra.data(), bits, total_bytes);
  }
  ::SelectObject(mem_dc, old_obj);
  ::DeleteObject(dib);
  ::DeleteDC(mem_dc);
  ::ReleaseDC(nullptr, screen_dc);
  return ok != FALSE;
}

}  // namespace

DxgiCapturer::DxgiCapturer() = default;

DxgiCapturer::~DxgiCapturer() {
  release_capture_resources();
}

void DxgiCapturer::release_capture_resources() {
  release_duplication();
  release_gdi_fallback();
  release_cpu_pipeline();
  suppressed_cursor_probe_.reset();
  logged_cursor_suppressed_ = false;
  last_extracted_cursor_dpi_ = 0;
  last_extracted_cursor_base_ = 0;
  last_cursor_env_refresh_at_ = {};
  nv12_staging_.Reset();
  nv12_tex_.Reset();
  vp_out_view_.Reset();
  vp_.Reset();
  vp_enum_.Reset();
  video_ctx_.Reset();
  video_dev_.Reset();
  last_bgra_tex_.Reset();
  output1_.Reset();
  output_.Reset();
  ctx_.Reset();
  device_.Reset();
}

void DxgiCapturer::release_duplication() {
  if (dup_) {
    dup_->ReleaseFrame();
    dup_.Reset();
  }
  last_shape_hash_ = 0;
  last_hot_x_ = 0;
  last_hot_y_ = 0;
  last_shape_w_ = 0;
  last_shape_h_ = 0;
  last_cursor_x_ = -1;
  last_cursor_y_ = -1;
  last_cursor_visible_ = false;
  dxgi_pointer_visible_ = true;
  dxgi_has_pointer_shape_ = false;
  dxgi_has_pointer_pos_ = false;
  dxgi_pointer_visible_ = true;
  dxgi_poll_ticks_ = 0;
  last_polled_hcursor_ = nullptr;
  last_applied_hcursor_ = nullptr;
  hcursor_change_pending_ = false;
  logged_cursor_suppressed_ = false;
  last_extracted_cursor_dpi_ = 0;
  last_extracted_cursor_base_ = 0;
  last_cursor_env_refresh_at_ = {};
}

void DxgiCapturer::release_gdi_fallback() {
  if (gdi_thread_.joinable()) {
    {
      std::lock_guard<std::mutex> lk(gdi_mu_);
      gdi_stop_ = true;
    }
    gdi_cv_.notify_all();
    gdi_thread_.join();
  }
  {
    std::lock_guard<std::mutex> lk(gdi_mu_);
    gdi_stop_ = false;
    gdi_thread_blocked_ = false;
    gdi_secure_desktop_detected_ = false;
    gdi_latest_slot_ = 0;
    gdi_reading_slot_ = -1;
    gdi_latest_seq_ = 0;
    gdi_consumed_seq_ = 0;
  }
  for (int i = 0; i < kGdiSlots; ++i) {
    if (gdi_dibs_[i]) {
      ::DeleteObject(gdi_dibs_[i]);
      gdi_dibs_[i] = nullptr;
    }
    gdi_bits_slots_[i] = nullptr;
  }
  use_gdi_fallback_ = false;
  gdi_bitblt_blocked_ = false;
  gdi_blocked_tick_ = 0;
  last_gdi_blocked_ = false;
  gdi_prev_bgra_valid_ = false;
  prev_bgra_buf_.clear();
  capture_warning_.clear();
  last_polled_hcursor_ = nullptr;
  last_applied_hcursor_ = nullptr;
  hcursor_change_pending_ = false;
  logged_cursor_suppressed_ = false;
  last_extracted_cursor_dpi_ = 0;
  last_extracted_cursor_base_ = 0;
  last_cursor_env_refresh_at_ = {};
}

void DxgiCapturer::release_cpu_pipeline() {
  bgra_staging_.Reset();
  use_cpu_pipeline_ = false;
  cpu_nv12_valid_ = false;
  prev_bgra_buf_.clear();
  cpu_nv12_buf_.clear();
  rotated_bgra_buf_.clear();
}

bool DxgiCapturer::sync_encoder_preference_without_reinit(
    const std::string& encoder_pref,
    const std::string& capture_mode_pref) {
  const std::string norm = normalize_encoder_preference(encoder_pref);
  const std::string cap_mode = normalize_capture_mode_preference(capture_mode_pref);
  if (norm == requested_encoder_pref_ && cap_mode == requested_capture_mode_pref_) {
    return true;
  }
  if (capture_mode_ == CapturePipelineMode::kDxgi && !use_gdi_fallback_) {
    if (cap_mode != "gdi") {
      const bool cur_cpu = (requested_encoder_pref_ == "cpu");
      const bool next_cpu = (norm == "cpu");
      if (cur_cpu == next_cpu) {
        requested_encoder_pref_ = norm;
        requested_capture_mode_pref_ = cap_mode;
        return true;
      }
      return false;
    }
    if (!use_cpu_pipeline_) {
      if (norm.empty() || norm == "gpu:nvidia") {
        requested_encoder_pref_ = norm;
        requested_capture_mode_pref_ = cap_mode;
        return true;
      }
      if (norm.rfind("gpu:", 0) == 0) {
        const std::string target_vendor = norm.substr(4);
        if (!target_vendor.empty() &&
            display_adapter_vendor_ == target_vendor &&
            capture_adapter_vendor_ == target_vendor) {
          requested_encoder_pref_ = norm;
          requested_capture_mode_pref_ = cap_mode;
          return true;
        }
      }
    } else if (is_software_adapter_ && norm == "cpu") {
      requested_encoder_pref_ = norm;
      requested_capture_mode_pref_ = cap_mode;
      return true;
    }
  }
  return false;
}

bool DxgiCapturer::init(uint32_t stream_w,
                        uint32_t stream_h,
                        bool force_gdi,
                        const wchar_t* preferred_gdi_device,
                        bool force_cpu_pipeline,
                        const std::string& target_encoder_pref,
                        const std::string& target_capture_mode_pref) {
  requested_w_ = stream_w;
  requested_h_ = stream_h;
  requested_force_gdi_ = force_gdi;
  requested_force_cpu_pipeline_ = force_cpu_pipeline;
  requested_encoder_pref_ = normalize_encoder_preference(target_encoder_pref);
  requested_capture_mode_pref_ = normalize_capture_mode_preference(target_capture_mode_pref);
  preferred_gdi_device_ = (preferred_gdi_device && *preferred_gdi_device) ? std::wstring(preferred_gdi_device) : std::wstring();
  release_capture_resources();
  capture_mode_ = CapturePipelineMode::kDxgi;
  display_adapter_vendor_.clear();
  capture_adapter_vendor_.clear();
  capture_warning_.clear();
  gdi_prev_bgra_valid_ = false;
  has_cached_frame_ = false;
  has_pending_dirty_frame_ = false;
  is_software_adapter_ = false;
  post_unlock_recheck_stage_ = 0;
  post_unlock_confirm_pending_ = false;
  last_desktop_check_at_ = std::chrono::steady_clock::now();
  last_fullscreen_check_at_ = {};
  last_gdi_mode_check_at_ = last_desktop_check_at_;
  last_shape_hash_ = 0;
  last_cursor_x_ = -1;
  last_cursor_y_ = -1;
  last_cursor_visible_ = false;
  dxgi_pointer_visible_ = true;
  switch_thread_to_input_desktop(nullptr, &bound_desktop_name_);
  const bool is_default_desktop = is_default_desktop_name(bound_desktop_name_);

  if (force_gdi) {
    if (requested_encoder_pref_.rfind("gpu:", 0) == 0) {
      return init_gdi_fallback(nullptr, stream_w, stream_h, requested_encoder_pref_.substr(4), CapturePipelineMode::kGdiTargetGpu);
    }
    if (requested_encoder_pref_ == "cpu" || requested_force_cpu_pipeline_) {
      return init_gdi_fallback(nullptr, stream_w, stream_h, "", CapturePipelineMode::kGdiCpu);
    }
    return init_gdi_fallback(nullptr, stream_w, stream_h, "", CapturePipelineMode::kDxgi);
  }

  ComPtr<IDXGIFactory1> factory;
  if (FAILED(::CreateDXGIFactory1(IID_PPV_ARGS(&factory)))) {
    std::fprintf(stderr, "[dxgi] CreateDXGIFactory1 failed\n");
    return false;
  }

  const std::string target_gpu_vendor =
      (requested_encoder_pref_.rfind("gpu:", 0) == 0) ? requested_encoder_pref_.substr(4) : std::string();
  bool has_any_hardware_gpu = false;
  bool has_target_gpu_adapter = false;

  bool has_preferred_rect = false;
  bool has_exact_pref_rect = false;
  DesktopRect preferred_rect{};
  std::wstring preferred_rect_gdi_dev;

  struct CandidateOutput {
    ComPtr<IDXGIAdapter1> adapter;
    ComPtr<IDXGIOutput> output;
    ComPtr<IDXGIOutput1> output1;
    DesktopRect rect;
    std::wstring device_name;
    std::string adapter_vendor;
    DXGI_MODE_ROTATION rotation = DXGI_MODE_ROTATION_IDENTITY;
    bool is_preferred_gdi = false;
    bool is_primary = false;
  };
  std::vector<CandidateOutput> candidates;

  for (UINT adapter_idx = 0;; ++adapter_idx) {
    ComPtr<IDXGIAdapter1> adapter;
    HRESULT ahr = factory->EnumAdapters1(adapter_idx, &adapter);
    if (FAILED(ahr) || !adapter) {
      break;
    }

    DXGI_ADAPTER_DESC1 adesc{};
    adapter->GetDesc1(&adesc);
    const bool adapter_is_sw = ((adesc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0);
    if (!adapter_is_sw) {
      has_any_hardware_gpu = true;
    }
    const std::string adapter_vendor = adapter_is_sw
                                           ? std::string()
                                           : classify_dxgi_adapter_vendor(adesc.VendorId, wide_to_utf8_cap(adesc.Description));
    if (!target_gpu_vendor.empty() && !adapter_is_sw && adapter_vendor == target_gpu_vendor) {
      has_target_gpu_adapter = true;
    }

    for (UINT out_idx = 0;; ++out_idx) {
      ComPtr<IDXGIOutput> output;
      HRESULT ohr = adapter->EnumOutputs(out_idx, &output);
      if (FAILED(ohr) || !output) {
        if (ohr != DXGI_ERROR_NOT_FOUND) {
          std::fprintf(stderr, "[dxgi] EnumOutputs(adapter=%u, out=%u) failed: 0x%08lX\n",
                       adapter_idx, out_idx, static_cast<unsigned long>(ohr));
        }
        break;
      }

      DXGI_OUTPUT_DESC desc{};
      if (FAILED(output->GetDesc(&desc))) {
        continue;
      }
      int ow = desc.DesktopCoordinates.right - desc.DesktopCoordinates.left;
      int oh = desc.DesktopCoordinates.bottom - desc.DesktopCoordinates.top;
      MONITORINFO mi{};
      mi.cbSize = sizeof(mi);
      bool is_primary = desc.Monitor && ::GetMonitorInfoW(desc.Monitor, &mi) && ((mi.dwFlags & MONITORINFOF_PRIMARY) != 0);
      bool is_pref_dev = preferred_gdi_device && *preferred_gdi_device && (_wcsicmp(desc.DeviceName, preferred_gdi_device) == 0);
      std::fprintf(stderr, "[dxgi] probe adapter=%u (%ls) output=%u (%ls) match=%d primary=%d attached=%d pos=(%ld,%ld) rect=%dx%d\n",
                   adapter_idx, adesc.Description, out_idx, desc.DeviceName,
                   is_pref_dev ? 1 : 0, is_primary ? 1 : 0, desc.AttachedToDesktop ? 1 : 0,
                   desc.DesktopCoordinates.left, desc.DesktopCoordinates.top, ow, oh);
      if (!desc.AttachedToDesktop || ow <= 0 || oh <= 0) {
        continue;
      }

      ComPtr<IDXGIOutput1> output1;
      if (FAILED(output.As(&output1))) {
        continue;
      }

      DesktopRect rc{desc.DesktopCoordinates.left, desc.DesktopCoordinates.top, ow, oh};
      if (is_pref_dev) {
        has_preferred_rect = true;
        has_exact_pref_rect = true;
        preferred_rect = rc;
        preferred_rect_gdi_dev = desc.DeviceName;
      } else if (!has_preferred_rect || (!has_exact_pref_rect && is_primary)) {
        has_preferred_rect = true;
        preferred_rect = rc;
        preferred_rect_gdi_dev = desc.DeviceName;
      }
      candidates.push_back({adapter, output, output1, rc, std::wstring(desc.DeviceName), adapter_vendor, normalize_dxgi_rotation(desc.Rotation), is_pref_dev, is_primary});
    }
  }

  std::stable_sort(candidates.begin(), candidates.end(), [](const CandidateOutput& a, const CandidateOutput& b) {
    if (a.is_preferred_gdi != b.is_preferred_gdi) {
      return a.is_preferred_gdi && !b.is_preferred_gdi;
    }
    return a.is_primary && !b.is_primary;
  });

  CapturePipelineMode desired_mode = CapturePipelineMode::kDxgi;
  if (!candidates.empty()) {
    display_adapter_vendor_ = candidates.front().adapter_vendor;
    desired_mode = resolve_capture_pipeline_mode(
        requested_encoder_pref_,
        requested_capture_mode_pref_,
        is_default_desktop,
        display_adapter_vendor_,
        has_target_gpu_adapter,
        has_any_hardware_gpu);
    if (desired_mode == CapturePipelineMode::kGdiTargetGpu) {
      std::printf("[dxgi] output %ls belongs to %s, target encoder is gpu:%s -> offloading capture+VP to target GPU via GDI (zero %s capture)\n",
                  candidates.front().device_name.c_str(),
                  display_adapter_vendor_.empty() ? "unknown" : display_adapter_vendor_.c_str(),
                  target_gpu_vendor.c_str(),
                  display_adapter_vendor_.empty() ? "display-gpu" : display_adapter_vendor_.c_str());
      std::fflush(stdout);
      return init_gdi_fallback(
          &candidates.front().rect,
          stream_w,
          stream_h,
          target_gpu_vendor,
          CapturePipelineMode::kGdiTargetGpu,
          &candidates.front().device_name);
    }
    if (desired_mode == CapturePipelineMode::kGdiCpu) {
      std::printf("[dxgi] target encoder \"%s\" on Default desktop -> offloading capture to pure-CPU GDI\n",
                  requested_encoder_pref_.c_str());
      std::fflush(stdout);
      return init_gdi_fallback(
          &candidates.front().rect,
          stream_w,
          stream_h,
          "",
          CapturePipelineMode::kGdiCpu,
          &candidates.front().device_name);
    }
    if (desired_mode == CapturePipelineMode::kDxgiSecureDesktop) {
      std::printf("[dxgi] secure desktop (%ls) active for encoder \"%s\" -> temporarily using DXGI on %s until unlock\n",
                  bound_desktop_name_.empty() ? L"Winlogon" : bound_desktop_name_.c_str(),
                  requested_encoder_pref_.c_str(),
                  display_adapter_vendor_.empty() ? "display-gpu" : display_adapter_vendor_.c_str());
      std::fflush(stdout);
    }
  }

  const bool effective_force_cpu_pipeline =
      force_cpu_pipeline && (desired_mode != CapturePipelineMode::kDxgiSecureDesktop);

  for (const auto& cand : candidates) {
      DXGI_ADAPTER_DESC1 adesc{};
      const bool is_sw_adapter = SUCCEEDED(cand.adapter->GetDesc1(&adesc)) &&
                                 ((adesc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0);

      D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
      D3D_FEATURE_LEVEL chosen{};
      ComPtr<ID3D11Device> dev;
      ComPtr<ID3D11DeviceContext> ctx;
      UINT flags = is_sw_adapter
                       ? D3D11_CREATE_DEVICE_BGRA_SUPPORT
                       : (D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT);
      HRESULT hr = ::D3D11CreateDevice(
          cand.adapter.Get(),
          D3D_DRIVER_TYPE_UNKNOWN,
          nullptr,
          flags,
          levels,
          static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
          D3D11_SDK_VERSION,
          &dev,
          &chosen,
          &ctx);
      if (FAILED(hr) && (flags & D3D11_CREATE_DEVICE_VIDEO_SUPPORT) != 0) {
        flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
        hr = ::D3D11CreateDevice(
            cand.adapter.Get(),
            D3D_DRIVER_TYPE_UNKNOWN,
            nullptr,
            flags,
            levels,
            static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
            D3D11_SDK_VERSION,
            &dev,
            &chosen,
            &ctx);
      }
      if (FAILED(hr)) {
        std::fprintf(stderr, "[dxgi] D3D11CreateDevice failed: 0x%08lX\n", static_cast<unsigned long>(hr));
        continue;
      }

      ComPtr<IDXGIOutputDuplication> test_dup;
      hr = try_duplicate_output(cand.output.Get(), dev.Get(), test_dup, false);
      if (FAILED(hr) || !test_dup) {
        std::fprintf(stderr, "[dxgi] DuplicateOutput failed (%dx%d): 0x%08lX\n",
                     cand.rect.width, cand.rect.height, static_cast<unsigned long>(hr));
        continue;
      }

      // Enable multithread protection because IMFDXGIDeviceManager shares this D3D11 device.
      ComPtr<ID3D10Multithread> mt;
      if (SUCCEEDED(dev.As(&mt))) {
        mt->SetMultithreadProtected(TRUE);
      }
      // Elevate WDDM GPU scheduling priority so desktop copy/NV12 Blt + NVENC sync are not
      // queued behind heavy 3D game command buffers.
      ComPtr<IDXGIDevice> dxgi_dev;
      if (SUCCEEDED(dev.As(&dxgi_dev)) && dxgi_dev) {
        HRESULT p_hr = dxgi_dev->SetGPUThreadPriority(5);
        if (FAILED(p_hr)) {
          p_hr = dxgi_dev->SetGPUThreadPriority(2);
        }
        if (FAILED(p_hr)) {
          std::fprintf(stderr, "[dxgi] SetGPUThreadPriority skipped (hr=0x%08lX)\n",
                       static_cast<unsigned long>(p_hr));
        }
      }

      device_ = dev;
      ctx_ = ctx;
      output_ = cand.output;
      output1_ = cand.output1;
      dup_ = test_dup;
      dup_fail_streak_ = 0;

      desktop_rect_ = cand.rect;
      active_gdi_device_ = cand.device_name;
      display_adapter_vendor_ = cand.adapter_vendor;
      capture_adapter_vendor_ = is_sw_adapter ? std::string() : cand.adapter_vendor;
      capture_mode_ = desired_mode;
      capture_w_ = static_cast<uint32_t>(std::max(1, desktop_rect_.width));
      capture_h_ = static_cast<uint32_t>(std::max(1, desktop_rect_.height));

      DXGI_OUTDUPL_DESC dupl_desc{};
      test_dup->GetDesc(&dupl_desc);
      DXGI_MODE_ROTATION rot = normalize_dxgi_rotation(dupl_desc.Rotation);
      if (dupl_desc.Rotation == DXGI_MODE_ROTATION_UNSPECIFIED) {
        rot = normalize_dxgi_rotation(cand.rotation);
      }
      output_rotation_ = rot;
      effective_rotation_ = rot;
      const bool swap_raw_wh = (rot == DXGI_MODE_ROTATION_ROTATE90 || rot == DXGI_MODE_ROTATION_ROTATE270);
      raw_w_ = swap_raw_wh ? capture_h_ : capture_w_;
      raw_h_ = swap_raw_wh ? capture_w_ : capture_h_;

      if (!allocate_last_bgra_texture(raw_w_, raw_h_)) {
        release_capture_resources();
        continue;
      }

      uint32_t target_w = 0, target_h = 0;
      fit_preserving_aspect(capture_w_, capture_h_, stream_w, stream_h, target_w, target_h);

      bool pipeline_ok = !effective_force_cpu_pipeline && !is_sw_adapter &&
                         ((flags & D3D11_CREATE_DEVICE_VIDEO_SUPPORT) != 0) &&
                         create_video_processor(target_w, target_h);
      if (!pipeline_ok) {
        std::printf("[dxgi] %s -> activating fast CPU BGRA->NV12 pipeline\n",
                    effective_force_cpu_pipeline
                        ? "CPU pipeline requested by encoder setting"
                        : (is_sw_adapter ? "software adapter detected" : "VideoProcessor unavailable"));
        pipeline_ok = create_cpu_pipeline(target_w, target_h, true);
      }
      if (!pipeline_ok) {
        release_capture_resources();
        continue;
      }

      is_software_adapter_ = is_sw_adapter;
      arm_desktop_transition_tracking();
      if (effective_rotation_ != DXGI_MODE_ROTATION_IDENTITY) {
        std::printf("[dxgi] capturing output %ux%u (raw %ux%u rot=%d) -> stream %ux%u (%s, mode=%s)\n",
                    capture_w_, capture_h_, raw_w_, raw_h_, dxgi_rotation_degrees(effective_rotation_),
                    stream_w_, stream_h_,
                    use_cpu_pipeline_ ? "DXGI+CPU-NV12" : "D3D11-ZeroCopy",
                    capture_mode_tag());
      } else {
        std::printf("[dxgi] capturing output %ux%u -> stream %ux%u (%s, mode=%s)\n",
                    capture_w_, capture_h_, stream_w_, stream_h_,
                    use_cpu_pipeline_ ? "DXGI+CPU-NV12" : "D3D11-ZeroCopy",
                    capture_mode_tag());
      }
      std::fflush(stdout);
      return true;
  }

  std::fprintf(stderr, "[dxgi] DuplicateOutput unavailable on all outputs, switching to GDI BitBlt capture\n");
  const CapturePipelineMode fb_mode =
      resolve_capture_pipeline_mode(
          requested_encoder_pref_,
          requested_capture_mode_pref_,
          is_default_desktop,
          display_adapter_vendor_,
          has_target_gpu_adapter,
          has_any_hardware_gpu);
  return init_gdi_fallback(
      has_preferred_rect ? &preferred_rect : nullptr,
      stream_w,
      stream_h,
      (fb_mode == CapturePipelineMode::kGdiTargetGpu) ? target_gpu_vendor : std::string(),
      fb_mode,
      preferred_rect_gdi_dev.empty() ? nullptr : &preferred_rect_gdi_dev);
}

bool DxgiCapturer::init_gdi_fallback(const DesktopRect* preferred_rect,
                                     uint32_t stream_w,
                                     uint32_t stream_h,
                                     const std::string& gdi_target_vendor,
                                     CapturePipelineMode mode,
                                     const std::wstring* resolved_gdi_device) {
  switch_thread_to_input_desktop(nullptr, &bound_desktop_name_);
  if (resolved_gdi_device && !resolved_gdi_device->empty()) {
    active_gdi_device_ = *resolved_gdi_device;
  } else if (!preferred_gdi_device_.empty()) {
    active_gdi_device_ = preferred_gdi_device_;
  } else {
    active_gdi_device_ = find_primary_gdi_device_name();
  }
  capture_adapter_vendor_.clear();
  capture_warning_.clear();
  gdi_prev_bgra_valid_ = false;
  prev_bgra_buf_.clear();

  if (preferred_rect && preferred_rect->width > 0 && preferred_rect->height > 0) {
    desktop_rect_ = *preferred_rect;
  } else {
    bool resolved_pref = false;
    const std::wstring& lookup_dev = !preferred_gdi_device_.empty() ? preferred_gdi_device_ : active_gdi_device_;
    if (!lookup_dev.empty()) {
      DEVMODEW dm{};
      dm.dmSize = sizeof(dm);
      if (::EnumDisplaySettingsW(lookup_dev.c_str(), ENUM_CURRENT_SETTINGS, &dm) &&
          dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0) {
        desktop_rect_ = {dm.dmPosition.x, dm.dmPosition.y, static_cast<int>(dm.dmPelsWidth), static_cast<int>(dm.dmPelsHeight)};
        resolved_pref = true;
      }
    }
    if (!resolved_pref) {
      desktop_rect_.left = 0;
      desktop_rect_.top = 0;
      desktop_rect_.width = ::GetSystemMetrics(SM_CXSCREEN);
      desktop_rect_.height = ::GetSystemMetrics(SM_CYSCREEN);
      if (desktop_rect_.width <= 0 || desktop_rect_.height <= 0) {
        desktop_rect_ = {0, 0, 1920, 1080};
      }
    }
  }
  capture_w_ = static_cast<uint32_t>(std::max(1, desktop_rect_.width));
  capture_h_ = static_cast<uint32_t>(std::max(1, desktop_rect_.height));
  raw_w_ = capture_w_;
  raw_h_ = capture_h_;
  output_rotation_ = DXGI_MODE_ROTATION_IDENTITY;
  effective_rotation_ = DXGI_MODE_ROTATION_IDENTITY;

  uint32_t target_w = 0, target_h = 0;
  fit_preserving_aspect(capture_w_, capture_h_, stream_w, stream_h, target_w, target_h);

  const bool want_pure_cpu = (mode == CapturePipelineMode::kGdiCpu) || requested_force_cpu_pipeline_;
  bool gpu_vp_ok = false;
  if (!want_pure_cpu) {
    D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
    D3D_FEATURE_LEVEL chosen{};
    UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
    HRESULT hr = E_FAIL;
    if (!gdi_target_vendor.empty()) {
      ComPtr<IDXGIAdapter1> target_adapter;
      std::string adapter_desc;
      if (find_dxgi_hardware_adapter_by_vendor(gdi_target_vendor, target_adapter, &adapter_desc) && target_adapter) {
        hr = ::D3D11CreateDevice(
            target_adapter.Get(),
            D3D_DRIVER_TYPE_UNKNOWN,
            nullptr,
            flags,
            levels,
            static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
            D3D11_SDK_VERSION,
            &device_,
            &chosen,
            &ctx_);
        if (FAILED(hr)) {
          std::fprintf(stderr, "[gdi-offload] target GPU (%s / %s) D3D11CreateDevice failed (0x%08lX), using pure-CPU NV12\n",
                       gdi_target_vendor.c_str(), adapter_desc.c_str(), static_cast<unsigned long>(hr));
        }
      } else {
        std::fprintf(stderr, "[gdi-offload] target GPU adapter (%s) not found, using pure-CPU NV12\n",
                     gdi_target_vendor.c_str());
      }
    } else {
      hr = ::D3D11CreateDevice(
          nullptr,
          D3D_DRIVER_TYPE_HARDWARE,
          nullptr,
          flags,
          levels,
          static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
          D3D11_SDK_VERSION,
          &device_,
          &chosen,
          &ctx_);
      if (FAILED(hr)) {
        std::fprintf(stderr, "[gdi-fallback] hardware D3D11 unavailable (0x%08lX), using pure-CPU capture\n",
                     static_cast<unsigned long>(hr));
      }
    }
    if (SUCCEEDED(hr) && device_ && ctx_) {
      ComPtr<ID3D10Multithread> mt;
      if (SUCCEEDED(device_.As(&mt))) {
        mt->SetMultithreadProtected(TRUE);
      }
      ComPtr<IDXGIDevice> dxgi_dev;
      if (SUCCEEDED(device_.As(&dxgi_dev)) && dxgi_dev) {
        if (FAILED(dxgi_dev->SetGPUThreadPriority(5))) {
          (void)dxgi_dev->SetGPUThreadPriority(2);
        }
      }
      D3D11_TEXTURE2D_DESC td{};
      td.Width = capture_w_;
      td.Height = capture_h_;
      td.MipLevels = 1;
      td.ArraySize = 1;
      td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
      td.SampleDesc.Count = 1;
      td.Usage = D3D11_USAGE_DEFAULT;
      td.BindFlags = D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET;
      if (SUCCEEDED(device_->CreateTexture2D(&td, nullptr, &last_bgra_tex_)) &&
          create_video_processor(target_w, target_h)) {
        gpu_vp_ok = true;
        capture_adapter_vendor_ = !gdi_target_vendor.empty()
                                      ? gdi_target_vendor
                                      : query_adapter_vendor_for_d3d11_device(device_.Get());
      }
    }
  }

  if (!gpu_vp_ok) {
    nv12_staging_.Reset();
    nv12_tex_.Reset();
    vp_out_view_.Reset();
    vp_.Reset();
    vp_enum_.Reset();
    video_ctx_.Reset();
    video_dev_.Reset();
    last_bgra_tex_.Reset();
    ctx_.Reset();
    device_.Reset();
    capture_adapter_vendor_.clear();
    if (!create_cpu_pipeline(target_w, target_h, false)) {
      return false;
    }
    capture_mode_ = CapturePipelineMode::kGdiCpu;
  } else {
    capture_mode_ = CapturePipelineMode::kGdiTargetGpu;
  }

  HDC init_screen_dc = ::GetDC(nullptr);
  if (!init_screen_dc) return false;
  HDC init_mem_dc = ::CreateCompatibleDC(init_screen_dc);
  if (!init_mem_dc) {
    ::ReleaseDC(nullptr, init_screen_dc);
    release_gdi_fallback();
    return false;
  }

  BITMAPINFO bmi{};
  bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
  bmi.bmiHeader.biWidth = static_cast<LONG>(capture_w_);
  bmi.bmiHeader.biHeight = -static_cast<LONG>(capture_h_);
  bmi.bmiHeader.biPlanes = 1;
  bmi.bmiHeader.biBitCount = 32;
  bmi.bmiHeader.biCompression = BI_RGB;
  for (int i = 0; i < kGdiSlots; ++i) {
    void* bits = nullptr;
    gdi_dibs_[i] = ::CreateDIBSection(init_mem_dc, &bmi, DIB_RGB_COLORS, &bits, nullptr, 0);
    if (!gdi_dibs_[i] || !bits) {
      ::DeleteDC(init_mem_dc);
      ::ReleaseDC(nullptr, init_screen_dc);
      release_gdi_fallback();
      return false;
    }
    gdi_bits_slots_[i] = static_cast<uint8_t*>(bits);
  }

  // Prime slot 0 synchronously before spawning the background GDI producer thread so the
  // initial frame is ready immediately (including one-shot tests and instant first IDR).
  {
    HGDIOBJ old0 = ::SelectObject(init_mem_dc, gdi_dibs_[0]);
    const BOOL init_ok = ::BitBlt(
        init_mem_dc,
        0,
        0,
        static_cast<int>(capture_w_),
        static_cast<int>(capture_h_),
        init_screen_dc,
        desktop_rect_.left,
        desktop_rect_.top,
        SRCCOPY);
    ::SelectObject(init_mem_dc, old0);
    if (init_ok) {
      gdi_latest_slot_ = 0;
      gdi_latest_seq_ = 1;
      gdi_consumed_seq_ = 0;
      gdi_thread_blocked_ = false;
    } else {
      gdi_latest_slot_ = 0;
      gdi_latest_seq_ = 0;
      gdi_consumed_seq_ = 0;
    }
  }
  ::DeleteDC(init_mem_dc);
  ::ReleaseDC(nullptr, init_screen_dc);

  use_gdi_fallback_ = true;
  gdi_stop_ = false;
  gdi_reading_slot_ = -1;
  gdi_secure_desktop_detected_ = false;
  last_gdi_mode_check_at_ = std::chrono::steady_clock::now();
  arm_desktop_transition_tracking();
  update_gdi_capture_warning_if_due(true);
  gdi_thread_ = std::thread([this]() { gdi_capture_thread_loop(); });

  std::printf("[gdi-fallback] capturing desktop %ux%u -> stream %ux%u (%s, target=%s, mode=%s, async_3buf)\n",
              capture_w_, capture_h_, stream_w_, stream_h_,
              use_cpu_pipeline_ ? "Pure-CPU-NV12" : "D3D11-VideoProcessor",
              capture_adapter_vendor_.empty() ? "cpu" : capture_adapter_vendor_.c_str(),
              capture_mode_tag());
  std::fflush(stdout);
  return true;
}

void DxgiCapturer::gdi_capture_thread_loop() {
  ::SetThreadPriority(::GetCurrentThread(), THREAD_PRIORITY_ABOVE_NORMAL);
  HDC screen_dc = ::GetDC(nullptr);
  HDC mem_dc = screen_dc ? ::CreateCompatibleDC(screen_dc) : nullptr;
  HGDIOBJ old_obj = nullptr;
  bool selected_once = false;
  int idle_streak = 0;
  int local_blocked_tick = 0;
  const size_t bgra_bytes = static_cast<size_t>(capture_w_) * capture_h_ * 4U;

  auto paint_lock_banner_into_slot = [&](int slot) {
    if (!mem_dc || slot < 0 || slot >= kGdiSlots || !gdi_dibs_[slot]) return;
    HGDIOBJ prev = ::SelectObject(mem_dc, gdi_dibs_[slot]);
    if (!selected_once) {
      old_obj = prev;
      selected_once = true;
    }
    RECT full_rc{0, 0, static_cast<LONG>(capture_w_), static_cast<LONG>(capture_h_)};
    HBRUSH bg = ::CreateSolidBrush(RGB(18, 24, 38));
    ::FillRect(mem_dc, &full_rc, bg);
    ::DeleteObject(bg);

    ::SetBkMode(mem_dc, TRANSPARENT);
    ::SetTextColor(mem_dc, RGB(226, 232, 240));
    HFONT font = ::CreateFontW(
        static_cast<int>(std::max<uint32_t>(28, capture_h_ / 28)),
        0, 0, 0, FW_SEMIBOLD, FALSE, FALSE, FALSE, DEFAULT_CHARSET,
        OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS, CLEARTYPE_QUALITY, DEFAULT_PITCH, L"Microsoft YaHei UI");
    HGDIOBJ old_font = font ? ::SelectObject(mem_dc, font) : nullptr;
    const wchar_t* msg =
        L"Windows 当前处于锁屏或 UAC 安全桌面 (E_ACCESSDENIED)\n"
        L"请在电脑端解锁屏幕，解锁后串流画面将自动恢复";
    RECT text_rc{0, 0, static_cast<LONG>(capture_w_) - 120, static_cast<LONG>(capture_h_)};
    int th = ::DrawTextW(mem_dc, msg, -1, &text_rc, DT_CENTER | DT_WORDBREAK | DT_CALCRECT);
    RECT draw_rc{
        60,
        std::max<LONG>(0, (static_cast<LONG>(capture_h_) - th) / 2),
        static_cast<LONG>(capture_w_) - 60,
        static_cast<LONG>(capture_h_)};
    ::DrawTextW(mem_dc, msg, -1, &draw_rc, DT_CENTER | DT_WORDBREAK);
    if (old_font) ::SelectObject(mem_dc, old_font);
    if (font) ::DeleteObject(font);
  };

  for (;;) {
    int write_slot = -1;
    int latest_slot_snap = 0;
    uint64_t latest_seq_snap = 0;
    {
      std::unique_lock<std::mutex> lk(gdi_mu_);
      if (gdi_stop_) break;
      for (int s = 0; s < kGdiSlots; ++s) {
        if (s != gdi_latest_slot_ && s != gdi_reading_slot_) {
          write_slot = s;
          break;
        }
      }
      latest_slot_snap = gdi_latest_slot_;
      latest_seq_snap = gdi_latest_seq_;
    }
    if (write_slot < 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(1));
      continue;
    }

    switch_thread_to_input_desktop(&screen_dc);
    if (!screen_dc) {
      screen_dc = ::GetDC(nullptr);
    }
    if (screen_dc && !mem_dc) {
      mem_dc = ::CreateCompatibleDC(screen_dc);
      selected_once = false;
      old_obj = nullptr;
    }
    if (!screen_dc || !mem_dc) {
      std::unique_lock<std::mutex> lk(gdi_mu_);
      gdi_cv_.wait_for(lk, std::chrono::milliseconds(20), [&]() { return gdi_stop_; });
      if (gdi_stop_) break;
      continue;
    }

    HGDIOBJ prev = ::SelectObject(mem_dc, gdi_dibs_[write_slot]);
    if (!selected_once) {
      old_obj = prev;
      selected_once = true;
    }

    const BOOL blt_ok = ::BitBlt(
        mem_dc,
        0,
        0,
        static_cast<int>(capture_w_),
        static_cast<int>(capture_h_),
        screen_dc,
        desktop_rect_.left,
        desktop_rect_.top,
        SRCCOPY);
    if (!blt_ok) {
      const DWORD err = ::GetLastError();
      if (!requested_force_gdi_ && requested_capture_mode_pref_ == "gdi" && !requested_encoder_pref_.empty()) {
        const std::wstring active_desk = query_active_input_desktop_name();
        if (!active_desk.empty() && !is_default_desktop_name(active_desk)) {
          {
            std::lock_guard<std::mutex> lk(gdi_mu_);
            gdi_secure_desktop_detected_ = true;
          }
          gdi_cv_.notify_one();
          std::unique_lock<std::mutex> lk(gdi_mu_);
          gdi_cv_.wait_for(lk, std::chrono::milliseconds(20), [&]() { return gdi_stop_; });
          if (gdi_stop_) break;
          continue;
        }
      }
      ::ReleaseDC(nullptr, screen_dc);
      screen_dc = ::GetDC(nullptr);
      if ((local_blocked_tick++ % 15) == 0 || latest_seq_snap == 0) {
        paint_lock_banner_into_slot(write_slot);
        std::lock_guard<std::mutex> lk(gdi_mu_);
        if (!gdi_thread_blocked_) {
          std::fprintf(stderr,
                       "[gdi-fallback] BitBlt blocked (err=%lu) - Windows is likely on Lock Screen / UAC (Winlogon)\n",
                       static_cast<unsigned long>(err));
        }
        gdi_thread_blocked_ = true;
        gdi_latest_slot_ = write_slot;
        ++gdi_latest_seq_;
        gdi_cv_.notify_one();
      }
      std::unique_lock<std::mutex> lk(gdi_mu_);
      gdi_cv_.wait_for(lk, std::chrono::milliseconds(30), [&]() { return gdi_stop_; });
      if (gdi_stop_) break;
      continue;
    }

    local_blocked_tick = 0;
    const bool was_blocked = gdi_thread_blocked_;
    const bool changed =
        (latest_seq_snap == 0) ||
        was_blocked ||
        bgra_buffers_differ_fast(
            gdi_bits_slots_[write_slot],
            gdi_bits_slots_[latest_slot_snap],
            bgra_bytes);
    if (changed) {
      idle_streak = 0;
      std::lock_guard<std::mutex> lk(gdi_mu_);
      if (was_blocked) {
        std::fprintf(stderr, "[gdi-fallback] desktop unlocked, BitBlt resumed\n");
      }
      gdi_thread_blocked_ = false;
      gdi_secure_desktop_detected_ = false;
      gdi_latest_slot_ = write_slot;
      ++gdi_latest_seq_;
      gdi_cv_.notify_one();
    } else {
      ++idle_streak;
      if (idle_streak >= 4) {
        std::unique_lock<std::mutex> lk(gdi_mu_);
        gdi_cv_.wait_for(lk, std::chrono::milliseconds(30), [&]() { return gdi_stop_; });
        if (gdi_stop_) break;
      }
    }
  }

  if (mem_dc) {
    if (selected_once && old_obj) {
      ::SelectObject(mem_dc, old_obj);
    }
    ::DeleteDC(mem_dc);
  }
  if (screen_dc) {
    ::ReleaseDC(nullptr, screen_dc);
  }
}

void DxgiCapturer::update_gdi_capture_warning_if_due(bool force) {
  if (!use_gdi_fallback_) {
    capture_warning_.clear();
    return;
  }
  const auto now = std::chrono::steady_clock::now();
  if (!force && last_fullscreen_check_at_.time_since_epoch().count() != 0 &&
      (now - last_fullscreen_check_at_) < std::chrono::milliseconds(500)) {
    return;
  }
  last_fullscreen_check_at_ = now;
  if (gdi_bitblt_blocked_) {
    capture_warning_ = "gdi_blocked";
    return;
  }
  if (is_exclusive_fullscreen_on_rect(desktop_rect_)) {
    if (capture_warning_ != "exclusive_fullscreen") {
      std::fprintf(stderr, "[gdi-offload] detected D3D exclusive fullscreen on captured display (%dx%d)\n",
                   desktop_rect_.width, desktop_rect_.height);
    }
    capture_warning_ = "exclusive_fullscreen";
  } else {
    if (!capture_warning_.empty()) {
      std::printf("[gdi-offload] exclusive fullscreen warning cleared\n");
      std::fflush(stdout);
    }
    capture_warning_.clear();
  }
}

int DxgiCapturer::acquire_gdi_frame(uint32_t timeout_ms, bool force_reuse_cached, CursorUpdate* cursor_out, bool render_nv12) {
  {
    const auto now_mode = std::chrono::steady_clock::now();
    if (!active_gdi_device_.empty() &&
        (now_mode - last_gdi_mode_check_at_) >= std::chrono::milliseconds(1000)) {
      last_gdi_mode_check_at_ = now_mode;
      DEVMODEW dm{};
      dm.dmSize = sizeof(dm);
      if (::EnumDisplaySettingsW(active_gdi_device_.c_str(), ENUM_CURRENT_SETTINGS, &dm) &&
          dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0 &&
          (dm.dmPelsWidth != capture_w_ ||
           dm.dmPelsHeight != capture_h_ ||
           dm.dmPosition.x != desktop_rect_.left ||
           dm.dmPosition.y != desktop_rect_.top)) {
        reinit_for_mode_change("GDI display resolution or position changed");
        return is_ready() ? 0 : -1;
      }
    }
  }

  if (cursor_out) {
    CURSORINFO ci{};
    ci.cbSize = sizeof(ci);
    if (::GetCursorInfo(&ci)) {
      HCURSOR eff_hc = nullptr;
      bool visible = false;
      bool suppressed = false;
      resolve_effective_cursor_from_ci(ci, eff_hc, visible, suppressed, is_touch_cursor_suppressed());
      uint16_t mapped_x = 0, mapped_y = 0;
      map_screen_cursor_to_stream(ci.ptScreenPos, mapped_x, mapped_y);
      if (static_cast<int>(mapped_x) != last_cursor_x_ ||
          static_cast<int>(mapped_y) != last_cursor_y_ ||
          visible != last_cursor_visible_) {
        last_cursor_x_ = mapped_x;
        last_cursor_y_ = mapped_y;
        last_cursor_visible_ = visible;
        cursor_out->position_changed = true;
        cursor_out->visible = visible;
        cursor_out->x = mapped_x;
        cursor_out->y = mapped_y;
      }
      CURSORINFO eff_ci = ci;
      eff_ci.hCursor = eff_hc;
      if (visible) {
        eff_ci.flags |= CURSOR_SHOWING;
      }
      poll_hcursor_shape_from_ci(eff_ci, *cursor_out, true, false);
    }
  }

  if (!render_nv12 && has_cached_frame_) {
    if (timeout_ms > 0) {
      std::unique_lock<std::mutex> lk(gdi_mu_);
      gdi_cv_.wait_for(lk, std::chrono::milliseconds(std::min<uint32_t>(timeout_ms, 2U)), [&]() {
        return gdi_stop_ || gdi_secure_desktop_detected_ || (gdi_latest_seq_ != gdi_consumed_seq_);
      });
    }
    return 0;
  }

  const uint8_t* src_bits = nullptr;
  bool blocked_now = false;
  bool secure_desk_hit = false;
  {
    std::unique_lock<std::mutex> lk(gdi_mu_);
    if (!gdi_secure_desktop_detected_ &&
        gdi_latest_seq_ == gdi_consumed_seq_ &&
        !(force_reuse_cached && has_cached_frame_) &&
        timeout_ms > 0) {
      gdi_cv_.wait_for(lk, std::chrono::milliseconds(std::min<uint32_t>(timeout_ms, 4U)), [&]() {
        return gdi_stop_ || gdi_secure_desktop_detected_ || (gdi_latest_seq_ != gdi_consumed_seq_);
      });
    }
    if (gdi_secure_desktop_detected_) {
      secure_desk_hit = true;
    } else if (gdi_latest_seq_ != gdi_consumed_seq_) {
      gdi_reading_slot_ = gdi_latest_slot_;
      gdi_consumed_seq_ = gdi_latest_seq_;
      src_bits = gdi_bits_slots_[gdi_reading_slot_];
      blocked_now = gdi_thread_blocked_;
    }
  }

  if (secure_desk_hit) {
    const std::wstring active_desk = query_active_input_desktop_name();
    if (!active_desk.empty() && !is_default_desktop_name(active_desk)) {
      reinit_for_desktop_transition(L"GDI BitBlt blocked on secure desktop", active_desk);
      return is_ready() ? 0 : -1;
    }
  }

  if (!src_bits) {
    update_gdi_capture_warning_if_due(false);
    if (force_reuse_cached && has_cached_frame_ && (!use_cpu_pipeline_ || cpu_nv12_valid_)) {
      has_pending_dirty_frame_ = false;
      return 1;
    }
    return 0;
  }

  const bool blocked_changed = (gdi_bitblt_blocked_ != blocked_now);
  gdi_bitblt_blocked_ = blocked_now;
  update_gdi_capture_warning_if_due(false);

  if (use_cpu_pipeline_) {
    const bool force_full = blocked_changed || (last_gdi_blocked_ != gdi_bitblt_blocked_) || !cpu_nv12_valid_;
    last_gdi_blocked_ = gdi_bitblt_blocked_;
    const bool changed = convert_bgra_to_cpu_nv12(src_bits, capture_w_ * 4, !force_full);
    has_cached_frame_ = true;
    has_pending_dirty_frame_ = false;
    if (!changed && !force_reuse_cached) {
      return 0;
    }
    return 1;
  }

  last_gdi_blocked_ = gdi_bitblt_blocked_;
  ctx_->UpdateSubresource(last_bgra_tex_.Get(), 0, nullptr, src_bits, capture_w_ * 4, 0);
  has_cached_frame_ = true;
  has_pending_dirty_frame_ = false;

  return render_last_bgra_to_nv12_vp() ? 1 : -1;
}

bool DxgiCapturer::prime_initial_frame_from_gdi() {
  if (use_gdi_fallback_ || has_cached_frame_) {
    return has_cached_frame_;
  }
  if (!device_ || !ctx_ || !last_bgra_tex_ || capture_w_ == 0 || capture_h_ == 0) {
    return false;
  }

  switch_thread_to_input_desktop();
  std::vector<uint8_t> gdi_bgra;
  if (!capture_gdi_bgra_snapshot(desktop_rect_, capture_w_, capture_h_, gdi_bgra)) {
    return false;
  }
  const uint32_t tex_w = raw_w_ > 0 ? raw_w_ : capture_w_;
  const uint32_t tex_h = raw_h_ > 0 ? raw_h_ : capture_h_;
  if (effective_rotation_ != DXGI_MODE_ROTATION_IDENTITY) {
    std::vector<uint8_t> raw_bgra;
    uint32_t rw = 0, rh = 0;
    if (!rotate_bgra_buffer(
            gdi_bgra.data(),
            capture_w_ * 4U,
            capture_w_,
            capture_h_,
            inverse_dxgi_rotation(effective_rotation_),
            raw_bgra,
            rw,
            rh) ||
        rw != tex_w || rh != tex_h) {
      return false;
    }
    ctx_->UpdateSubresource(last_bgra_tex_.Get(), 0, nullptr, raw_bgra.data(), tex_w * 4U, 0);
  } else {
    ctx_->UpdateSubresource(last_bgra_tex_.Get(), 0, nullptr, gdi_bgra.data(), capture_w_ * 4U, 0);
  }
  has_cached_frame_ = true;
  has_pending_dirty_frame_ = true;
  cpu_nv12_valid_ = false;
  std::printf("[dxgi] primed initial desktop frame via GDI BitBlt (%ux%u)\n", capture_w_, capture_h_);
  return has_cached_frame_;
}

bool DxgiCapturer::allocate_last_bgra_texture(uint32_t tex_w, uint32_t tex_h) {
  if (!device_ || tex_w == 0 || tex_h == 0) return false;
  D3D11_TEXTURE2D_DESC td{};
  td.Width = tex_w;
  td.Height = tex_h;
  td.MipLevels = 1;
  td.ArraySize = 1;
  td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  td.SampleDesc.Count = 1;
  td.Usage = D3D11_USAGE_DEFAULT;
  td.BindFlags = D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET;
  ComPtr<ID3D11Texture2D> next_tex;
  if (FAILED(device_->CreateTexture2D(&td, nullptr, &next_tex))) {
    return false;
  }
  last_bgra_tex_ = next_tex;
  return true;
}

bool DxgiCapturer::render_last_bgra_to_nv12_vp() {
  if (!video_dev_ || !video_ctx_ || !vp_enum_ || !vp_ || !vp_out_view_ || !last_bgra_tex_) {
    return false;
  }
  ComPtr<ID3D11VideoProcessorInputView> in_view;
  D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC iv_desc{};
  iv_desc.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
  if (FAILED(video_dev_->CreateVideoProcessorInputView(last_bgra_tex_.Get(), vp_enum_.Get(), &iv_desc, &in_view))) {
    return false;
  }
  D3D11_VIDEO_PROCESSOR_STREAM stream{};
  stream.Enable = TRUE;
  stream.pInputSurface = in_view.Get();
  return SUCCEEDED(video_ctx_->VideoProcessorBlt(vp_.Get(), vp_out_view_.Get(), 0, 1, &stream));
}

bool DxgiCapturer::has_output_mode_changed() const {
  if (!output_) return false;
  DXGI_OUTPUT_DESC out_desc{};
  if (FAILED(output_->GetDesc(&out_desc))) {
    return false;
  }
  const uint32_t new_w = static_cast<uint32_t>(std::max<LONG>(1, out_desc.DesktopCoordinates.right - out_desc.DesktopCoordinates.left));
  const uint32_t new_h = static_cast<uint32_t>(std::max<LONG>(1, out_desc.DesktopCoordinates.bottom - out_desc.DesktopCoordinates.top));
  DXGI_MODE_ROTATION new_rot = normalize_dxgi_rotation(out_desc.Rotation);
  if (dup_) {
    DXGI_OUTDUPL_DESC dupl_desc{};
    dup_->GetDesc(&dupl_desc);
    if (dupl_desc.Rotation != DXGI_MODE_ROTATION_UNSPECIFIED) {
      new_rot = normalize_dxgi_rotation(dupl_desc.Rotation);
    }
  }
  return new_w != capture_w_ ||
         new_h != capture_h_ ||
         out_desc.DesktopCoordinates.left != desktop_rect_.left ||
         out_desc.DesktopCoordinates.top != desktop_rect_.top ||
         new_rot != output_rotation_;
}

bool DxgiCapturer::reinit_for_mode_change(const char* reason) {
  const uint32_t reinit_w = requested_w_ > 0 ? requested_w_ : stream_w_;
  const uint32_t reinit_h = requested_h_ > 0 ? requested_h_ : stream_h_;
  dup_fail_streak_ = 0;
  std::fprintf(stderr, "[dxgi] %s, reinitializing capturer\n", reason ? reason : "output mode changed");
  return init(reinit_w,
              reinit_h,
              requested_force_gdi_,
              preferred_gdi_device_.empty() ? nullptr : preferred_gdi_device_.c_str(),
              requested_force_cpu_pipeline_,
              requested_encoder_pref_,
              requested_capture_mode_pref_);
}

bool DxgiCapturer::adapt_pre_rotated_texture_shape(uint32_t tex_w, uint32_t tex_h) {
  if (tex_w != capture_w_ || tex_h != capture_h_ ||
      capture_w_ == capture_h_ ||
      (output_rotation_ != DXGI_MODE_ROTATION_ROTATE90 && output_rotation_ != DXGI_MODE_ROTATION_ROTATE270)) {
    return false;
  }
  raw_w_ = tex_w;
  raw_h_ = tex_h;
  effective_rotation_ = DXGI_MODE_ROTATION_IDENTITY;
  if (!allocate_last_bgra_texture(raw_w_, raw_h_)) {
    return false;
  }
  const uint32_t cur_sw = stream_w_;
  const uint32_t cur_sh = stream_h_;
  if (use_cpu_pipeline_) {
    bgra_staging_.Reset();
    if (!create_cpu_pipeline(cur_sw, cur_sh, true)) {
      return false;
    }
  } else if (!create_video_processor(cur_sw, cur_sh)) {
    if (!create_cpu_pipeline(cur_sw, cur_sh, true)) {
      return false;
    }
  }
  std::printf("[dxgi] adapted pre-rotated duplication texture %ux%u -> rotation disabled\n", raw_w_, raw_h_);
  std::fflush(stdout);
  return true;
}

bool DxgiCapturer::create_duplication(bool quick, bool* out_mode_changed) {
  if (out_mode_changed) *out_mode_changed = false;
  release_duplication();
  if (!output_ || !device_) return false;
  HRESULT hr = try_duplicate_output(output_.Get(), device_.Get(), dup_, quick);
  if (FAILED(hr) || !dup_) {
    return false;
  }
  if (has_output_mode_changed()) {
    if (out_mode_changed) *out_mode_changed = true;
    release_duplication();
    return false;
  }
  return true;
}

bool DxgiCapturer::create_video_processor(uint32_t stream_w, uint32_t stream_h) {
  stream_w_ = std::max<uint32_t>(320, stream_w & ~1U);
  stream_h_ = std::max<uint32_t>(240, stream_h & ~1U);

  vp_out_view_.Reset();
  vp_.Reset();
  vp_enum_.Reset();
  nv12_tex_.Reset();
  nv12_staging_.Reset();

  if (FAILED(device_.As(&video_dev_)) || FAILED(ctx_.As(&video_ctx_))) {
    std::fprintf(stderr, "[dxgi] D3D11 VideoProcessor interfaces unavailable\n");
    return false;
  }

  const uint32_t input_w = raw_w_ > 0 ? raw_w_ : capture_w_;
  const uint32_t input_h = raw_h_ > 0 ? raw_h_ : capture_h_;
  const D3D11_VIDEO_PROCESSOR_ROTATION vp_rot = to_vp_rotation(effective_rotation_);

  D3D11_VIDEO_PROCESSOR_CONTENT_DESC cdesc{};
  cdesc.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
  cdesc.InputWidth = input_w;
  cdesc.InputHeight = input_h;
  cdesc.OutputWidth = stream_w_;
  cdesc.OutputHeight = stream_h_;
  cdesc.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;

  if (FAILED(video_dev_->CreateVideoProcessorEnumerator(&cdesc, &vp_enum_))) {
    std::fprintf(stderr, "[dxgi] CreateVideoProcessorEnumerator failed\n");
    return false;
  }
  if (vp_rot != D3D11_VIDEO_PROCESSOR_ROTATION_IDENTITY) {
    D3D11_VIDEO_PROCESSOR_CAPS caps{};
    if (FAILED(vp_enum_->GetVideoProcessorCaps(&caps)) ||
        (caps.FeatureCaps & D3D11_VIDEO_PROCESSOR_FEATURE_CAPS_ROTATION) == 0) {
      std::fprintf(stderr, "[dxgi] VideoProcessor lacks rotation capability (rot=%d)\n",
                   dxgi_rotation_degrees(effective_rotation_));
      vp_enum_.Reset();
      return false;
    }
  }
  if (FAILED(video_dev_->CreateVideoProcessor(vp_enum_.Get(), 0, &vp_))) {
    std::fprintf(stderr, "[dxgi] CreateVideoProcessor failed\n");
    return false;
  }

  D3D11_TEXTURE2D_DESC nv12_desc{};
  nv12_desc.Width = stream_w_;
  nv12_desc.Height = stream_h_;
  nv12_desc.MipLevels = 1;
  nv12_desc.ArraySize = 1;
  nv12_desc.Format = DXGI_FORMAT_NV12;
  nv12_desc.SampleDesc.Count = 1;
  nv12_desc.Usage = D3D11_USAGE_DEFAULT;
  nv12_desc.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_VIDEO_ENCODER;
  if (FAILED(device_->CreateTexture2D(&nv12_desc, nullptr, &nv12_tex_))) {
    // Fallback without BIND_VIDEO_ENCODER for drivers that dislike that flag on VideoProcessor outputs.
    nv12_desc.BindFlags = D3D11_BIND_RENDER_TARGET;
    if (FAILED(device_->CreateTexture2D(&nv12_desc, nullptr, &nv12_tex_))) {
      std::fprintf(stderr, "[dxgi] CreateTexture2D NV12 failed\n");
      return false;
    }
  }

  D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ov_desc{};
  ov_desc.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
  if (FAILED(video_dev_->CreateVideoProcessorOutputView(nv12_tex_.Get(), vp_enum_.Get(), &ov_desc, &vp_out_view_))) {
    std::fprintf(stderr, "[dxgi] CreateVideoProcessorOutputView failed\n");
    return false;
  }

  D3D11_TEXTURE2D_DESC st_desc = nv12_desc;
  st_desc.Usage = D3D11_USAGE_STAGING;
  st_desc.BindFlags = 0;
  st_desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
  if (FAILED(device_->CreateTexture2D(&st_desc, nullptr, &nv12_staging_))) {
    std::fprintf(stderr, "[dxgi] CreateTexture2D NV12 staging failed\n");
    return false;
  }

  // Configure RGB -> BT.709 YUV color space, rotation, and scaling rectangles.
  RECT src_rc{0, 0, static_cast<LONG>(input_w), static_cast<LONG>(input_h)};
  RECT dst_rc{0, 0, static_cast<LONG>(stream_w_), static_cast<LONG>(stream_h_)};
  video_ctx_->VideoProcessorSetStreamSourceRect(vp_.Get(), 0, TRUE, &src_rc);
  video_ctx_->VideoProcessorSetStreamDestRect(vp_.Get(), 0, TRUE, &dst_rc);
  video_ctx_->VideoProcessorSetOutputTargetRect(vp_.Get(), TRUE, &dst_rc);
  video_ctx_->VideoProcessorSetStreamRotation(
      vp_.Get(), 0, vp_rot != D3D11_VIDEO_PROCESSOR_ROTATION_IDENTITY, vp_rot);

  D3D11_VIDEO_PROCESSOR_COLOR_SPACE in_cs{};
  in_cs.RGB_Range = 0;       // Full range sRGB desktop
  in_cs.YCbCr_Matrix = 1;    // BT.709
  in_cs.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255;
  video_ctx_->VideoProcessorSetStreamColorSpace(vp_.Get(), 0, &in_cs);

  D3D11_VIDEO_PROCESSOR_COLOR_SPACE out_cs{};
  out_cs.YCbCr_Matrix = 1;   // BT.709
  out_cs.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
  video_ctx_->VideoProcessorSetOutputColorSpace(vp_.Get(), &out_cs);
  gdi_prev_bgra_valid_ = false;
  ++capture_generation_;
  return true;
}

bool DxgiCapturer::create_cpu_pipeline(uint32_t stream_w, uint32_t stream_h, bool need_d3d_staging) {
  stream_w_ = std::max<uint32_t>(320, stream_w & ~1U);
  stream_h_ = std::max<uint32_t>(240, stream_h & ~1U);

  nv12_staging_.Reset();
  nv12_tex_.Reset();
  vp_out_view_.Reset();
  vp_.Reset();
  vp_enum_.Reset();
  video_ctx_.Reset();
  video_dev_.Reset();

  if (need_d3d_staging) {
    if (!device_ || !ctx_) return false;
    const uint32_t stage_w = raw_w_ > 0 ? raw_w_ : capture_w_;
    const uint32_t stage_h = raw_h_ > 0 ? raw_h_ : capture_h_;
    bool need_recreate = !bgra_staging_;
    if (bgra_staging_) {
      D3D11_TEXTURE2D_DESC existing{};
      bgra_staging_->GetDesc(&existing);
      if (existing.Width != stage_w || existing.Height != stage_h) {
        need_recreate = true;
      }
    }
    if (need_recreate) {
      bgra_staging_.Reset();
      D3D11_TEXTURE2D_DESC st{};
      st.Width = stage_w;
      st.Height = stage_h;
      st.MipLevels = 1;
      st.ArraySize = 1;
      st.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
      st.SampleDesc.Count = 1;
      st.Usage = D3D11_USAGE_STAGING;
      st.BindFlags = 0;
      st.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
      if (FAILED(device_->CreateTexture2D(&st, nullptr, &bgra_staging_))) {
        std::fprintf(stderr, "[dxgi] CreateTexture2D BGRA staging failed\n");
        return false;
      }
    }
  } else {
    bgra_staging_.Reset();
  }

  if (!cpu_pool_) {
    cpu_pool_ = std::make_unique<CpuWorkerPool>();
  }
  const size_t nv12_size = static_cast<size_t>(stream_w_) * stream_h_ * 3 / 2;
  cpu_nv12_buf_.assign(nv12_size, 0);
  // Pre-seed NV12 neutral chroma in case partial updates occur.
  std::memset(cpu_nv12_buf_.data() + static_cast<size_t>(stream_w_) * stream_h_, 128, nv12_size - static_cast<size_t>(stream_w_) * stream_h_);
  prev_bgra_buf_.clear();
  cpu_nv12_valid_ = false;
  use_cpu_pipeline_ = true;
  ++capture_generation_;
  return true;
}

bool DxgiCapturer::convert_bgra_to_cpu_nv12(const uint8_t* src_bgra, uint32_t src_pitch, bool detect_dirty_rows) {
  if (!src_bgra || capture_w_ == 0 || capture_h_ == 0 || stream_w_ == 0 || stream_h_ == 0) {
    return false;
  }
  if (!cpu_pool_) {
    cpu_pool_ = std::make_unique<CpuWorkerPool>();
  }
  const size_t row_bytes = static_cast<size_t>(capture_w_) * 4;
  const size_t bgra_bytes = row_bytes * capture_h_;
  const size_t nv12_bytes = static_cast<size_t>(stream_w_) * stream_h_ * 3 / 2;
  if (cpu_nv12_buf_.size() != nv12_bytes) {
    cpu_nv12_buf_.resize(nv12_bytes);
    cpu_nv12_valid_ = false;
  }

  uint32_t src_y_min = 0;
  uint32_t src_y_max = capture_h_ - 1;
  if (detect_dirty_rows && cpu_nv12_valid_ && prev_bgra_buf_.size() == bgra_bytes) {
    bool found_dirty = false;
    src_y_min = capture_h_;
    src_y_max = 0;
    for (uint32_t y = 0; y < capture_h_; ++y) {
      const uint8_t* srow = src_bgra + static_cast<size_t>(y) * src_pitch;
      uint8_t* prow = prev_bgra_buf_.data() + static_cast<size_t>(y) * row_bytes;
      if (std::memcmp(srow, prow, row_bytes) != 0) {
        if (!found_dirty) {
          src_y_min = y;
          found_dirty = true;
        }
        src_y_max = y;
        std::memcpy(prow, srow, row_bytes);
      }
    }
    if (!found_dirty) {
      return false;
    }
  } else {
    prev_bgra_buf_.resize(bgra_bytes);
    for (uint32_t y = 0; y < capture_h_; ++y) {
      std::memcpy(prev_bgra_buf_.data() + static_cast<size_t>(y) * row_bytes,
                  src_bgra + static_cast<size_t>(y) * src_pitch,
                  row_bytes);
    }
  }

  const bool unscaled = (capture_w_ == stream_w_ && capture_h_ == stream_h_);
  uint32_t out_y0 = 0;
  uint32_t out_y1 = stream_h_;
  if (unscaled) {
    out_y0 = src_y_min & ~1U;
    out_y1 = std::min<uint32_t>(stream_h_, (src_y_max + 2U) & ~1U);
    cpu_pool_->run_even_bands(out_y0, out_y1, [&](uint32_t a, uint32_t b) {
      convert_bgra_band_unscaled(src_bgra, src_pitch, cpu_nv12_buf_.data(), stream_w_, stream_h_, a, b);
    });
  } else {
    cpu_pool_->bilinear_tbl.ensure(capture_w_, capture_h_, stream_w_, stream_h_);
    const auto& tbl = cpu_pool_->bilinear_tbl;
    if (detect_dirty_rows && cpu_nv12_valid_) {
      uint32_t first_out = stream_h_;
      uint32_t last_out = 0;
      for (uint32_t dy = 0; dy < stream_h_; ++dy) {
        if (tbl.sy1[dy] >= src_y_min && tbl.sy0[dy] <= src_y_max) {
          if (first_out == stream_h_) first_out = dy;
          last_out = dy;
        }
      }
      if (first_out >= stream_h_) {
        return false;
      }
      out_y0 = first_out & ~1U;
      out_y1 = std::min<uint32_t>(stream_h_, (last_out + 2U) & ~1U);
    }
    cpu_pool_->run_even_bands(out_y0, out_y1, [&](uint32_t a, uint32_t b) {
      convert_bgra_band_scaled(src_bgra, src_pitch, tbl, cpu_nv12_buf_.data(), a, b);
    });
  }

  cpu_nv12_valid_ = true;
  return true;
}

bool DxgiCapturer::convert_texture_to_cpu_nv12() {
  if (!use_cpu_pipeline_ || !ctx_ || !last_bgra_tex_ || !bgra_staging_) {
    return false;
  }
  ctx_->CopyResource(bgra_staging_.Get(), last_bgra_tex_.Get());
  D3D11_MAPPED_SUBRESOURCE mapped{};
  if (FAILED(ctx_->Map(bgra_staging_.Get(), 0, D3D11_MAP_READ, 0, &mapped)) || !mapped.pData) {
    return false;
  }
  if (effective_rotation_ != DXGI_MODE_ROTATION_IDENTITY && !use_gdi_fallback_) {
    const uint32_t sw = raw_w_ > 0 ? raw_w_ : capture_w_;
    const uint32_t sh = raw_h_ > 0 ? raw_h_ : capture_h_;
    uint32_t rot_w = 0, rot_h = 0;
    const bool rot_ok = rotate_bgra_buffer(
        static_cast<const uint8_t*>(mapped.pData),
        mapped.RowPitch,
        sw,
        sh,
        effective_rotation_,
        rotated_bgra_buf_,
        rot_w,
        rot_h);
    ctx_->Unmap(bgra_staging_.Get(), 0);
    if (!rot_ok || rot_w != capture_w_ || rot_h != capture_h_) {
      return false;
    }
    convert_bgra_to_cpu_nv12(rotated_bgra_buf_.data(), capture_w_ * 4U, cpu_nv12_valid_);
    return cpu_nv12_valid_;
  }
  convert_bgra_to_cpu_nv12(static_cast<const uint8_t*>(mapped.pData), mapped.RowPitch, cpu_nv12_valid_);
  ctx_->Unmap(bgra_staging_.Get(), 0);
  return cpu_nv12_valid_;
}

bool DxgiCapturer::update_output_size(uint32_t stream_w, uint32_t stream_h) {
  requested_w_ = stream_w;
  requested_h_ = stream_h;
  uint32_t target_w = 0, target_h = 0;
  fit_preserving_aspect(capture_w_, capture_h_, stream_w, stream_h, target_w, target_h);
  if (target_w == stream_w_ && target_h == stream_h_) {
    return true;
  }
  if (use_cpu_pipeline_) {
    return create_cpu_pipeline(target_w, target_h, !use_gdi_fallback_);
  }
  return create_video_processor(target_w, target_h);
}

void DxgiCapturer::arm_desktop_transition_tracking() {
  post_unlock_confirm_pending_ = false;
  if (!bound_desktop_name_.empty() && _wcsicmp(bound_desktop_name_.c_str(), L"Default") != 0) {
    saw_non_default_desktop_ = true;
    post_unlock_recheck_stage_ = 0;
  } else if (!bound_desktop_name_.empty() &&
             _wcsicmp(bound_desktop_name_.c_str(), L"Default") == 0 &&
             saw_non_default_desktop_ &&
             is_software_adapter_ &&
             use_cpu_pipeline_ &&
             !use_gdi_fallback_) {
    saw_non_default_desktop_ = false;
    // Schedule post-unlock sanity checks (+1.5s, +3.5s, +6.0s) in case WARP DXGI stays bound
    // to a pre-StartShell logon frame while Default finishes starting Explorer.
    post_unlock_recheck_stage_ = 1;
    post_unlock_recheck_at_ = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
  } else {
    saw_non_default_desktop_ = false;
    post_unlock_recheck_stage_ = 0;
  }
}

double DxgiCapturer::sample_gdi_divergence_pct() const {
  if (capture_w_ == 0 || capture_h_ == 0) {
    return -1.0;
  }
  const size_t expected_bgra = static_cast<size_t>(capture_w_) * capture_h_ * 4;
  if (prev_bgra_buf_.size() != expected_bgra) {
    return -1.0;
  }
  std::vector<uint8_t> gdi_bgra;
  if (!capture_gdi_bgra_snapshot(desktop_rect_, capture_w_, capture_h_, gdi_bgra)) {
    return -1.0;
  }
  return compute_bgra_rgb_divergence_pct(
      gdi_bgra.data(),
      static_cast<size_t>(capture_w_) * 4,
      prev_bgra_buf_.data(),
      static_cast<size_t>(capture_w_) * 4,
      capture_w_,
      capture_h_,
      8);
}

bool DxgiCapturer::reinit_for_desktop_transition(const wchar_t* reason, const std::wstring& active_desktop) {
  const uint32_t reinit_w = requested_w_ > 0 ? requested_w_ : stream_w_;
  const uint32_t reinit_h = requested_h_ > 0 ? requested_h_ : stream_h_;
  const std::wstring prev_bound = bound_desktop_name_;
  dup_fail_streak_ = 0;
  std::fprintf(stderr,
               "[dxgi] %ls (%ls -> %ls), reinitializing capturer\n",
               reason ? reason : L"desktop transition",
               prev_bound.empty() ? L"?" : prev_bound.c_str(),
               active_desktop.empty() ? L"?" : active_desktop.c_str());
  const bool ok = init(
      reinit_w,
      reinit_h,
      requested_force_gdi_,
      preferred_gdi_device_.empty() ? nullptr : preferred_gdi_device_.c_str(),
      requested_force_cpu_pipeline_,
      requested_encoder_pref_,
      requested_capture_mode_pref_);
  const auto now = std::chrono::steady_clock::now();
  if (!active_desktop.empty() &&
      _wcsicmp(bound_desktop_name_.c_str(), prev_bound.c_str()) == 0 &&
      _wcsicmp(bound_desktop_name_.c_str(), active_desktop.c_str()) != 0) {
    // Back off slightly if SetThreadDesktop was transiently blocked while switching desktops.
    last_desktop_check_at_ = now + std::chrono::milliseconds(300);
  } else {
    last_desktop_check_at_ = now;
  }
  return ok;
}

bool DxgiCapturer::check_desktop_transition_or_stale(bool force_check) {
  const auto now = std::chrono::steady_clock::now();
  if (!force_check && (now < last_desktop_check_at_ || (now - last_desktop_check_at_) < std::chrono::milliseconds(80))) {
    return false;
  }
  last_desktop_check_at_ = now;

  const std::wstring active_desktop = query_active_input_desktop_name();
  const bool offload_gdi_policy = (requested_capture_mode_pref_ == "gdi") && !requested_encoder_pref_.empty();
  if (should_reinit_for_desktop_change(
          bound_desktop_name_, active_desktop, use_gdi_fallback_, requested_force_gdi_, offload_gdi_policy)) {
    reinit_for_desktop_transition(L"active input desktop changed", active_desktop);
    return true;
  }

  if (!use_gdi_fallback_ &&
      is_software_adapter_ &&
      post_unlock_recheck_stage_ > 0 &&
      now >= post_unlock_recheck_at_ &&
      !active_desktop.empty() &&
      _wcsicmp(active_desktop.c_str(), L"Default") == 0) {
    constexpr double kDivergenceThresholdPct = 10.0;
    const double diff_pct = sample_gdi_divergence_pct();
    if (diff_pct > kDivergenceThresholdPct) {
      if (!post_unlock_confirm_pending_) {
        post_unlock_confirm_pending_ = true;
        post_unlock_recheck_at_ = now + std::chrono::milliseconds(250);
        return false;
      }
      post_unlock_recheck_stage_ = 0;
      post_unlock_confirm_pending_ = false;
      wchar_t reason_buf[128]{};
      std::swprintf(
          reason_buf,
          sizeof(reason_buf) / sizeof(reason_buf[0]),
          L"software adapter duplication diverged from Default (diff=%.1f%%)",
          diff_pct);
      reinit_for_desktop_transition(reason_buf, active_desktop);
      return true;
    }

    post_unlock_confirm_pending_ = false;
    static constexpr int kFollowupDelayMs[] = {0, 2000, 2500};
    if (post_unlock_recheck_stage_ >= 1 && post_unlock_recheck_stage_ < 3) {
      post_unlock_recheck_at_ = now + std::chrono::milliseconds(kFollowupDelayMs[post_unlock_recheck_stage_]);
      ++post_unlock_recheck_stage_;
    } else {
      post_unlock_recheck_stage_ = 0;
    }
  }
  return false;
}

int DxgiCapturer::acquire_nv12_frame(
    uint32_t timeout_ms,
    bool force_reuse_cached,
    CursorUpdate* cursor_out,
    bool render_nv12) {
  if (check_desktop_transition_or_stale(false)) {
    return is_ready() ? 0 : -1;
  }
  if (use_gdi_fallback_) {
    return acquire_gdi_frame(timeout_ms, force_reuse_cached, cursor_out, render_nv12);
  }
  if (!dup_) {
    if (check_desktop_transition_or_stale(true)) {
      return is_ready() ? 0 : -1;
    }
    bool mode_changed = false;
    if (!create_duplication(true, &mode_changed)) {
      if (mode_changed) {
        reinit_for_mode_change("output resolution or rotation changed");
        return is_ready() ? 0 : -1;
      }
      if (++dup_fail_streak_ >= 4) {
        dup_fail_streak_ = 0;
        reinit_for_mode_change("duplication still unavailable after desktop transition");
      }
      return -1;
    }
    dup_fail_streak_ = 0;
  }

  DXGI_OUTDUPL_FRAME_INFO info{};
  ComPtr<IDXGIResource> res;
  HRESULT hr = dup_->AcquireNextFrame(timeout_ms, &info, &res);
  if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_INVALID_CALL) {
    if (check_desktop_transition_or_stale(true)) {
      return is_ready() ? 0 : -1;
    }
    bool mode_changed = false;
    if (!create_duplication(true, &mode_changed)) {
      if (mode_changed) {
        reinit_for_mode_change("output resolution or rotation changed after access lost");
        return is_ready() ? 0 : -1;
      }
      if (++dup_fail_streak_ >= 4) {
        dup_fail_streak_ = 0;
        std::fprintf(stderr, "[dxgi] duplication lost persistently (hr=0x%08lX), reinitializing capturer\n",
                     static_cast<unsigned long>(hr));
        reinit_for_mode_change("duplication lost persistently");
      }
      return -1;
    }
    dup_fail_streak_ = 0;
    hr = dup_->AcquireNextFrame(timeout_ms, &info, &res);
  }

  if (hr == DXGI_ERROR_WAIT_TIMEOUT) {
    dup_fail_streak_ = 0;
    if (cursor_out) {
      poll_hcursor_fallback(*cursor_out);
    }
    if (render_nv12 && force_reuse_cached && has_cached_frame_) {
      if (use_cpu_pipeline_) {
        if (cpu_nv12_valid_ || convert_texture_to_cpu_nv12()) {
          has_pending_dirty_frame_ = false;
          return 1;
        }
        return -1;
      }
      if (render_last_bgra_to_nv12_vp()) {
        has_pending_dirty_frame_ = false;
        return 1;
      }
    }
    return 0;
  }

  if (FAILED(hr)) {
    release_duplication();
    return -1;
  }
  dup_fail_streak_ = 0;

  bool got_image = false;
  if (info.LastPresentTime.QuadPart != 0) {
    ComPtr<ID3D11Texture2D> acquired_tex;
    if (SUCCEEDED(res.As(&acquired_tex))) {
      D3D11_TEXTURE2D_DESC td{};
      acquired_tex->GetDesc(&td);
      if (td.Width != raw_w_ || td.Height != raw_h_) {
        if (!adapt_pre_rotated_texture_shape(td.Width, td.Height)) {
          dup_->ReleaseFrame();
          reinit_for_mode_change("acquired texture size changed");
          return is_ready() ? 0 : -1;
        }
      }
      ctx_->CopyResource(last_bgra_tex_.Get(), acquired_tex.Get());
      has_cached_frame_ = true;
      has_pending_dirty_frame_ = true;
      cpu_nv12_valid_ = false;
      got_image = true;
    }
  }

  if (cursor_out) {
    // Extract shape and active hotspot first so any PointerPosition update in the same
    // frame converts from top-left sprite coordinates using the new shape's HotSpot.
    bool got_dxgi_shape = false;
    if (info.PointerShapeBufferSize > 0) {
      got_dxgi_shape = extract_cursor_shape(info, *cursor_out);
      if (got_dxgi_shape) {
        dxgi_has_pointer_shape_ = true;
        hcursor_change_pending_ = false;
        CURSORINFO ci{};
        ci.cbSize = sizeof(ci);
        if (::GetCursorInfo(&ci)) {
          last_polled_hcursor_ = ci.hCursor;
          last_applied_hcursor_ = ci.hCursor;
        }
      }
    }
    if (!got_dxgi_shape) {
      cursor_out->hot_x = last_hot_x_;
      cursor_out->hot_y = last_hot_y_;
      cursor_out->shape_w = last_shape_w_;
      cursor_out->shape_h = last_shape_h_;
    }
    const bool was_dxgi_visible = dxgi_pointer_visible_;
    if (info.LastMouseUpdateTime.QuadPart != 0) {
      dxgi_has_pointer_pos_ = true;
      dxgi_pointer_visible_ = (info.PointerPosition.Visible != FALSE);
      cursor_out->position_changed = true;
      cursor_out->visible = dxgi_pointer_visible_;
      if (dxgi_pointer_visible_ ||
          info.PointerPosition.Position.x != 0 ||
          info.PointerPosition.Position.y != 0 ||
          last_cursor_x_ < 0 ||
          last_cursor_y_ < 0) {
        dxgi_position_to_hotspot_stream(
            info.PointerPosition.Position.x,
            info.PointerPosition.Position.y,
            last_hot_x_,
            last_hot_y_,
            capture_w_,
            capture_h_,
            stream_w_,
            stream_h_,
            cursor_out->x,
            cursor_out->y);
        last_cursor_x_ = cursor_out->x;
        last_cursor_y_ = cursor_out->y;
      } else {
        cursor_out->x = static_cast<uint16_t>(last_cursor_x_);
        cursor_out->y = static_cast<uint16_t>(last_cursor_y_);
      }
      last_cursor_visible_ = cursor_out->visible;
    } else if (cursor_out->shape_changed) {
      if (last_cursor_x_ >= 0 && last_cursor_y_ >= 0) {
        cursor_out->x = static_cast<uint16_t>(last_cursor_x_);
        cursor_out->y = static_cast<uint16_t>(last_cursor_y_);
        cursor_out->visible = last_cursor_visible_;
      } else {
        CURSORINFO ci{};
        ci.cbSize = sizeof(ci);
        if (::GetCursorInfo(&ci)) {
          cursor_out->visible = (ci.flags & CURSOR_SHOWING) != 0;
          uint16_t mapped_x = 0, mapped_y = 0;
          map_screen_cursor_to_stream(ci.ptScreenPos, mapped_x, mapped_y);
          cursor_out->x = mapped_x;
          cursor_out->y = mapped_y;
          last_cursor_x_ = mapped_x;
          last_cursor_y_ = mapped_y;
          last_cursor_visible_ = cursor_out->visible;
        }
      }
    }
    if (!got_dxgi_shape && !cursor_out->shape_changed) {
      const bool became_visible = !was_dxgi_visible && dxgi_pointer_visible_;
      poll_hcursor_fallback(*cursor_out, became_visible);
    }
  }

  dup_->ReleaseFrame();

  if (!render_nv12) {
    return got_image ? 1 : 0;
  }

  if (!got_image && !(force_reuse_cached && has_cached_frame_)) {
    return 0;
  }

  if (use_cpu_pipeline_) {
    if (!got_image && cpu_nv12_valid_) {
      has_pending_dirty_frame_ = false;
      return 1;
    }
    if (!convert_texture_to_cpu_nv12()) {
      return -1;
    }
    has_pending_dirty_frame_ = false;
    return 1;
  }

  if (!render_last_bgra_to_nv12_vp()) {
    return -1;
  }

  has_pending_dirty_frame_ = false;
  return 1;
}

namespace {
inline void fnv1a_u32(uint64_t& h, uint32_t v) {
  for (int i = 0; i < 4; ++i) {
    h ^= static_cast<uint8_t>((v >> (i * 8)) & 0xFFU);
    h *= 1099511628211ULL;
  }
}

inline void fnv1a_bytes(uint64_t& h, const uint8_t* data, size_t len) {
  for (size_t i = 0; i < len; ++i) {
    h ^= data[i];
    h *= 1099511628211ULL;
  }
}

uint64_t compute_cursor_shape_hash(
    uint32_t w,
    uint32_t h,
    uint16_t hot_x,
    uint16_t hot_y,
    uint32_t shape_type,
    const uint8_t* data,
    size_t pitch,
    size_t row_bytes,
    uint32_t row_count,
    size_t safe_len,
    bool& out_ok) {
  out_ok = false;
  if (!data || w == 0 || h == 0 || row_count == 0 || row_bytes == 0) {
    return 0;
  }
  uint64_t h64 = 14695981039346656037ULL;
  fnv1a_u32(h64, w);
  fnv1a_u32(h64, h);
  fnv1a_u32(h64, hot_x);
  fnv1a_u32(h64, hot_y);
  fnv1a_u32(h64, shape_type);
  for (uint32_t y = 0; y < row_count; ++y) {
    const size_t row_off = static_cast<size_t>(y) * pitch;
    if (row_off + row_bytes > safe_len) {
      return 0;
    }
    fnv1a_bytes(h64, data + row_off, row_bytes);
  }
  out_ok = true;
  return (h64 == 0) ? 1ULL : h64;
}

inline void write_monochrome_cursor_pixel(bool and_bit, bool xor_bit, uint8_t* dst) {
  if (!and_bit && !xor_bit) {
    dst[0] = 0; dst[1] = 0; dst[2] = 0; dst[3] = 255;
  } else if (!and_bit && xor_bit) {
    dst[0] = 255; dst[1] = 255; dst[2] = 255; dst[3] = 255;
  } else if (and_bit && xor_bit) {
    dst[0] = 255; dst[1] = 255; dst[2] = 255; dst[3] = 255;
  } else {
    dst[0] = 0; dst[1] = 0; dst[2] = 0; dst[3] = 0;
  }
}

inline void write_masked_color_cursor_pixel(uint8_t r, uint8_t g, uint8_t b, uint8_t mask_flag, uint8_t* dst) {
  // DXGI MASKED_COLOR uses the high byte as a XOR mask flag (0x00=opaque RGB, 0xFF=XOR with screen).
  // Therefore RGB=(0,0,0) with mask!=0 means screen^0 == screen (fully transparent), NOT opaque black.
  if (mask_flag == 0) {
    dst[0] = r; dst[1] = g; dst[2] = b; dst[3] = 255;
  } else if (r == 0 && g == 0 && b == 0) {
    dst[0] = 0; dst[1] = 0; dst[2] = 0; dst[3] = 0;
  } else {
    dst[0] = r; dst[1] = g; dst[2] = b; dst[3] = 255;
  }
}

bool read_hbitmap_topdown_bgra(
    HDC dc,
    HBITMAP bmp,
    uint32_t& out_w,
    uint32_t& out_h,
    std::vector<uint8_t>& out_bgra) {
  out_w = 0;
  out_h = 0;
  out_bgra.clear();
  if (!dc || !bmp) return false;
  BITMAP bm{};
  if (::GetObjectW(bmp, sizeof(bm), &bm) != sizeof(bm)) return false;
  const int w = bm.bmWidth;
  const int h = std::abs(bm.bmHeight);
  if (w <= 0 || h <= 0 || w > 256 || h > 512) return false;

  BITMAPINFO bmi{};
  bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
  bmi.bmiHeader.biWidth = w;
  bmi.bmiHeader.biHeight = -h;
  bmi.bmiHeader.biPlanes = 1;
  bmi.bmiHeader.biBitCount = 32;
  bmi.bmiHeader.biCompression = BI_RGB;

  out_bgra.resize(static_cast<size_t>(w) * static_cast<size_t>(h) * 4U);
  if (::GetDIBits(dc, bmp, 0, static_cast<UINT>(h), out_bgra.data(), &bmi, DIB_RGB_COLORS) <= 0) {
    out_bgra.clear();
    return false;
  }
  out_w = static_cast<uint32_t>(w);
  out_h = static_cast<uint32_t>(h);
  return true;
}

struct ScopedIconInfoGuard {
  ICONINFO ii{};
  ~ScopedIconInfoGuard() {
    if (ii.hbmColor) ::DeleteObject(ii.hbmColor);
    if (ii.hbmMask) ::DeleteObject(ii.hbmMask);
  }
};
}  // namespace

bool convert_dxgi_pointer_shape_to_rgba(
    UINT shape_type,
    uint32_t w,
    uint32_t h,
    uint32_t pitch,
    const uint8_t* src_bytes,
    size_t src_len,
    std::vector<uint8_t>& out_rgba) {
  if (!src_bytes || w == 0 || h == 0) return false;
  const bool is_mono = (shape_type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME);
  const size_t row_bytes = is_mono ? static_cast<size_t>((w + 7) / 8) : static_cast<size_t>(w) * 4;
  const uint32_t row_count = is_mono ? (h * 2) : h;
  if (row_count == 0) return false;
  const size_t needed = static_cast<size_t>(row_count - 1) * pitch + row_bytes;
  if (needed > src_len) return false;

  out_rgba.resize(static_cast<size_t>(w) * h * 4);
  if (is_mono) {
    for (uint32_t y = 0; y < h; ++y) {
      const uint8_t* and_row = src_bytes + y * pitch;
      const uint8_t* xor_row = src_bytes + (y + h) * pitch;
      for (uint32_t x = 0; x < w; ++x) {
        const uint8_t mask = static_cast<uint8_t>(0x80 >> (x & 7));
        const bool and_bit = (and_row[x >> 3] & mask) != 0;
        const bool xor_bit = (xor_row[x >> 3] & mask) != 0;
        write_monochrome_cursor_pixel(and_bit, xor_bit, &out_rgba[(static_cast<size_t>(y) * w + x) * 4]);
      }
    }
    return true;
  }

  const bool is_masked = (shape_type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR);
  for (uint32_t y = 0; y < h; ++y) {
    const uint8_t* src_row = src_bytes + y * pitch;
    for (uint32_t x = 0; x < w; ++x) {
      const uint8_t* s = src_row + x * 4;
      uint8_t* d = &out_rgba[(static_cast<size_t>(y) * w + x) * 4];
      const uint8_t r = s[2];
      const uint8_t g = s[1];
      const uint8_t b = s[0];
      if (is_masked) {
        write_masked_color_cursor_pixel(r, g, b, s[3], d);
      } else {
        if (s[3] == 0) {
          d[0] = 0; d[1] = 0; d[2] = 0; d[3] = 0;
        } else {
          d[0] = r; d[1] = g; d[2] = b; d[3] = s[3];
        }
      }
    }
  }
  return true;
}

bool extract_rgba_from_hcursor(
    HCURSOR hcursor,
    uint16_t& out_w,
    uint16_t& out_h,
    uint16_t& out_hot_x,
    uint16_t& out_hot_y,
    std::vector<uint8_t>& out_rgba) {
  out_w = 0;
  out_h = 0;
  out_hot_x = 0;
  out_hot_y = 0;
  out_rgba.clear();
  if (!hcursor) return false;

  ScopedIconInfoGuard icon_guard{};
  if (!::GetIconInfo(hcursor, &icon_guard.ii)) {
    return false;
  }

  HDC dc = ::GetDC(nullptr);
  if (!dc) return false;
  struct DcReleaser {
    HDC h;
    ~DcReleaser() {
      if (h) ::ReleaseDC(nullptr, h);
    }
  } dc_guard{dc};

  if (icon_guard.ii.hbmColor) {
    uint32_t w = 0, h = 0;
    std::vector<uint8_t> color_bgra;
    if (!read_hbitmap_topdown_bgra(dc, icon_guard.ii.hbmColor, w, h, color_bgra) || w > 256 || h > 256) {
      return false;
    }

    const size_t total = static_cast<size_t>(w) * h;
    bool has_alpha = false;
    for (size_t i = 0; i < total; ++i) {
      if (color_bgra[i * 4U + 3U] != 0) {
        has_alpha = true;
        break;
      }
    }

    out_rgba.resize(total * 4U);
    if (has_alpha) {
      for (size_t i = 0; i < total; ++i) {
        const uint8_t* s = &color_bgra[i * 4U];
        uint8_t* d = &out_rgba[i * 4U];
        if (s[3] == 0) {
          d[0] = 0; d[1] = 0; d[2] = 0; d[3] = 0;
        } else {
          d[0] = s[2];
          d[1] = s[1];
          d[2] = s[0];
          d[3] = s[3];
        }
      }
    } else {
      uint32_t mw = 0, mh = 0;
      std::vector<uint8_t> mask_bgra;
      const bool have_mask = icon_guard.ii.hbmMask &&
                             read_hbitmap_topdown_bgra(dc, icon_guard.ii.hbmMask, mw, mh, mask_bgra) &&
                             mw == w && mh == h;
      for (size_t i = 0; i < total; ++i) {
        const uint8_t* s = &color_bgra[i * 4U];
        uint8_t* d = &out_rgba[i * 4U];
        const uint8_t mask_flag = (have_mask && (mask_bgra[i * 4U] != 0 || mask_bgra[i * 4U + 1U] != 0 || mask_bgra[i * 4U + 2U] != 0))
                                      ? 0xFFU
                                      : 0x00U;
        write_masked_color_cursor_pixel(s[2], s[1], s[0], mask_flag, d);
      }
    }

    out_w = static_cast<uint16_t>(w);
    out_h = static_cast<uint16_t>(h);
    out_hot_x = static_cast<uint16_t>(std::min<DWORD>(icon_guard.ii.xHotspot, w - 1));
    out_hot_y = static_cast<uint16_t>(std::min<DWORD>(icon_guard.ii.yHotspot, h - 1));
    return true;
  }

  if (!icon_guard.ii.hbmMask) {
    return false;
  }

  uint32_t w = 0, full_h = 0;
  std::vector<uint8_t> mask_bgra;
  if (!read_hbitmap_topdown_bgra(dc, icon_guard.ii.hbmMask, w, full_h, mask_bgra)) {
    return false;
  }
  if (w == 0 || w > 256 || full_h < 2 || (full_h % 2) != 0 || (full_h / 2) > 256) {
    return false;
  }

  const uint32_t h = full_h / 2;
  out_rgba.resize(static_cast<size_t>(w) * h * 4U);
  for (uint32_t y = 0; y < h; ++y) {
    for (uint32_t x = 0; x < w; ++x) {
      const size_t and_off = (static_cast<size_t>(y) * w + x) * 4U;
      const size_t xor_off = (static_cast<size_t>(y + h) * w + x) * 4U;
      const bool and_bit = (mask_bgra[and_off] != 0 || mask_bgra[and_off + 1U] != 0 || mask_bgra[and_off + 2U] != 0);
      const bool xor_bit = (mask_bgra[xor_off] != 0 || mask_bgra[xor_off + 1U] != 0 || mask_bgra[xor_off + 2U] != 0);
      write_monochrome_cursor_pixel(and_bit, xor_bit, &out_rgba[(static_cast<size_t>(y) * w + x) * 4U]);
    }
  }

  out_w = static_cast<uint16_t>(w);
  out_h = static_cast<uint16_t>(h);
  out_hot_x = static_cast<uint16_t>(std::min<DWORD>(icon_guard.ii.xHotspot, w - 1));
  out_hot_y = static_cast<uint16_t>(std::min<DWORD>(icon_guard.ii.yHotspot, h - 1));
  return true;
}

uint16_t measure_rgba_visible_height(
    const uint8_t* rgba,
    uint16_t width,
    uint16_t height,
    uint8_t alpha_threshold) {
  if (!rgba || width == 0 || height == 0) {
    return height;
  }
  int min_y = height;
  int max_y = -1;
  int fb_min_y = height;
  int fb_max_y = -1;
  for (int y = 0; y < static_cast<int>(height); ++y) {
    for (int x = 0; x < static_cast<int>(width); ++x) {
      const uint8_t a = rgba[(static_cast<size_t>(y) * width + x) * 4U + 3U];
      if (a >= alpha_threshold) {
        min_y = std::min(min_y, y);
        max_y = std::max(max_y, y);
      } else if (a > 0) {
        fb_min_y = std::min(fb_min_y, y);
        fb_max_y = std::max(fb_max_y, y);
      }
    }
  }
  if (max_y >= min_y) {
    return static_cast<uint16_t>(max_y - min_y + 1);
  }
  if (fb_max_y >= fb_min_y) {
    return static_cast<uint16_t>(fb_max_y - fb_min_y + 1);
  }
  return height;
}

namespace {

struct HostCursorEnv {
  CursorRefMetrics metrics{};
  int sm_cursor = 32;
  int target_canvas_px = 32;
  std::wstring arrow_path;
};

struct CursorImpersonationGuard {
  HANDLE tok = nullptr;
  bool active = false;
  CursorImpersonationGuard() {
    const DWORD sid = ::WTSGetActiveConsoleSessionId();
    if (sid != 0xFFFFFFFF && ::WTSQueryUserToken(sid, &tok) && tok) {
      if (::ImpersonateLoggedOnUser(tok)) {
        active = true;
      }
    }
  }
  ~CursorImpersonationGuard() {
    if (active) ::RevertToSelf();
    if (tok) ::CloseHandle(tok);
  }
};

bool read_cursors_reg_string(HKEY cursors_key, LPCWSTR value_name, std::wstring& out_path) {
  out_path.clear();
  if (!cursors_key || !value_name) return false;
  wchar_t raw_path[MAX_PATH * 2]{};
  DWORD path_type = 0;
  DWORD path_bytes = sizeof(raw_path) - sizeof(wchar_t);
  if (::RegQueryValueExW(cursors_key, value_name, nullptr, &path_type,
                         reinterpret_cast<LPBYTE>(raw_path), &path_bytes) == ERROR_SUCCESS &&
      (path_type == REG_SZ || path_type == REG_EXPAND_SZ) && raw_path[0] != L'\0') {
    wchar_t expanded[MAX_PATH * 2]{};
    const DWORD n = ::ExpandEnvironmentStringsW(raw_path, expanded, static_cast<DWORD>(std::size(expanded)));
    if (n > 0 && n < std::size(expanded)) {
      out_path.assign(expanded);
    } else {
      out_path.assign(raw_path);
    }
    return !out_path.empty();
  }
  return false;
}

LPCWSTR standard_cursor_reg_value_name(HCURSOR hc) {
  if (!hc) return nullptr;
  struct Entry {
    WORD id;
    LPCWSTR reg_name;
  };
  static const Entry kTable[] = {
      {32512, L"Arrow"},        // IDC_ARROW
      {32513, L"IBeam"},        // IDC_IBEAM
      {32514, L"Wait"},         // IDC_WAIT
      {32515, L"Crosshair"},    // IDC_CROSS
      {32516, L"UpArrow"},      // IDC_UPARROW
      {32642, L"SizeNWSE"},     // IDC_SIZENWSE
      {32643, L"SizeNESW"},     // IDC_SIZENESW
      {32644, L"SizeWE"},       // IDC_SIZEWE
      {32645, L"SizeNS"},       // IDC_SIZENS
      {32646, L"SizeAll"},      // IDC_SIZEALL
      {32648, L"No"},           // IDC_NO
      {32649, L"Hand"},         // IDC_HAND
      {32650, L"AppStarting"},  // IDC_APPSTARTING
      {32651, L"Help"},         // IDC_HELP
  };
  for (const auto& entry : kTable) {
    if (hc == ::LoadCursorW(nullptr, MAKEINTRESOURCEW(entry.id))) {
      return entry.reg_name;
    }
  }
  return nullptr;
}

HostCursorEnv query_host_cursor_env(const DesktopRect& rect, LPCWSTR extra_reg_name = nullptr, std::wstring* out_extra_path = nullptr) {
  HostCursorEnv env{};
  UINT dpi = 96;
  RECT mr{rect.left, rect.top, rect.left + std::max(1, rect.width), rect.top + std::max(1, rect.height)};
  HMONITOR hmon = ::MonitorFromRect(&mr, MONITOR_DEFAULTTONEAREST);
  if (hmon) {
    if (HMODULE shcore = ::LoadLibraryW(L"shcore.dll")) {
      using GetDpiForMonitorFn = HRESULT(WINAPI*)(HMONITOR, int, UINT*, UINT*);
      auto fn = reinterpret_cast<GetDpiForMonitorFn>(::GetProcAddress(shcore, "GetDpiForMonitor"));
      if (fn) {
        UINT dx = 0, dy = 0;
        if (SUCCEEDED(fn(hmon, 0 /* MDT_EFFECTIVE_DPI */, &dx, &dy)) && dx >= 96) {
          dpi = dx;
        }
      }
      ::FreeLibrary(shcore);
    }
  }
  if (dpi == 96) {
    if (HMODULE u32 = ::GetModuleHandleW(L"user32.dll")) {
      using GetDpiForSystemFn = UINT(WINAPI*)();
      auto fn_sys = reinterpret_cast<GetDpiForSystemFn>(::GetProcAddress(u32, "GetDpiForSystem"));
      if (fn_sys && !hmon) {
        UINT sys_dpi = fn_sys();
        if (sys_dpi >= 96) dpi = sys_dpi;
      }
    }
  }
  env.metrics.dpi = dpi;
  env.metrics.scale_percent = static_cast<uint16_t>(
      std::clamp<long>(std::lround(static_cast<double>(dpi) * 100.0 / 96.0), 100L, 500L));

  int sm_cursor = 0;
  if (HMODULE u32 = ::GetModuleHandleW(L"user32.dll")) {
    using GetSmDpiFn = int(WINAPI*)(int, UINT);
    auto fn_sm = reinterpret_cast<GetSmDpiFn>(::GetProcAddress(u32, "GetSystemMetricsForDpi"));
    if (fn_sm) {
      sm_cursor = fn_sm(SM_CXCURSOR, dpi);
    }
  }
  if (sm_cursor <= 0) {
    sm_cursor = static_cast<int>(std::lround(32.0 * static_cast<double>(dpi) / 96.0));
  }
  env.sm_cursor = std::clamp(sm_cursor, 16, 256);

  uint32_t cursor_base = 32;
  {
    CursorImpersonationGuard imp_guard;
    HKEY hkcu_root = nullptr;
    bool close_root = false;
    if (::RegOpenCurrentUser(KEY_QUERY_VALUE, &hkcu_root) != ERROR_SUCCESS || !hkcu_root) {
      hkcu_root = HKEY_CURRENT_USER;
    } else {
      close_root = true;
    }

    HKEY cursors_key = nullptr;
    if (::RegOpenKeyExW(hkcu_root, L"Control Panel\\Cursors", 0, KEY_QUERY_VALUE, &cursors_key) == ERROR_SUCCESS &&
        cursors_key) {
      DWORD base_val = 32;
      DWORD base_type = 0;
      DWORD base_size = sizeof(base_val);
      if (::RegQueryValueExW(cursors_key, L"CursorBaseSize", nullptr, &base_type,
                             reinterpret_cast<LPBYTE>(&base_val), &base_size) == ERROR_SUCCESS &&
          base_type == REG_DWORD && base_size >= sizeof(DWORD) && base_val > 0) {
        cursor_base = std::clamp<uint32_t>(base_val, 16U, 256U);
      }
      read_cursors_reg_string(cursors_key, L"Arrow", env.arrow_path);
      if (extra_reg_name && out_extra_path) {
        read_cursors_reg_string(cursors_key, extra_reg_name, *out_extra_path);
      }
      ::RegCloseKey(cursors_key);
    }
    if (close_root) {
      ::RegCloseKey(hkcu_root);
    }
  }
  env.metrics.cursor_base_size = cursor_base;
  env.target_canvas_px = std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(env.sm_cursor) * static_cast<double>(cursor_base) / 32.0)),
      16,
      256);
  return env;
}

bool try_extract_standard_cursor_at_size(
    HCURSOR hc,
    const DesktopRect& rect,
    int target_canvas_px,
    uint16_t& out_w,
    uint16_t& out_h,
    uint16_t& out_hx,
    uint16_t& out_hy,
    std::vector<uint8_t>& out_rgba) {
  LPCWSTR reg_name = standard_cursor_reg_value_name(hc);
  if (!reg_name) return false;
  std::wstring cur_path;
  query_host_cursor_env(rect, reg_name, &cur_path);
  if (cur_path.empty()) return false;
  HCURSOR loaded = reinterpret_cast<HCURSOR>(::LoadImageW(
      nullptr, cur_path.c_str(), IMAGE_CURSOR, target_canvas_px, target_canvas_px, LR_LOADFROMFILE));
  if (!loaded) return false;
  const bool ok = extract_rgba_from_hcursor(loaded, out_w, out_h, out_hx, out_hy, out_rgba) && !out_rgba.empty();
  ::DestroyCursor(loaded);
  return ok;
}

}  // namespace

bool normalize_extracted_hcursor_rgba(
    uint16_t& io_w,
    uint16_t& io_h,
    uint16_t& io_hot_x,
    uint16_t& io_hot_y,
    std::vector<uint8_t>& io_rgba,
    int host_sm_cursor,
    uint32_t cursor_base_size) {
  if (io_w == 0 || io_h == 0 || io_rgba.size() < static_cast<size_t>(io_w) * io_h * 4U) {
    return false;
  }
  const int eff_sm = std::clamp(host_sm_cursor > 0 ? host_sm_cursor : 32, 16, 256);
  const uint32_t eff_base = std::clamp<uint32_t>(cursor_base_size > 0 ? cursor_base_size : 32U, 16U, 256U);
  const double base_scale = std::clamp(static_cast<double>(eff_base) / 32.0, 1.0, 8.0);
  const int target_canvas = std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(eff_sm) * base_scale)),
      16,
      256);

  uint16_t dst_w = io_w;
  uint16_t dst_h = io_h;
  if (io_w == io_h && static_cast<int>(io_w) == target_canvas) {
    return false;
  }
  if (io_w == io_h && (static_cast<int>(io_w) == eff_sm || io_w == 32)) {
    dst_w = static_cast<uint16_t>(target_canvas);
    dst_h = static_cast<uint16_t>(target_canvas);
  } else {
    double scale = base_scale;
    if (std::max(io_w, io_h) <= 32 && eff_sm > 32) {
      scale *= static_cast<double>(eff_sm) / 32.0;
    }
    if (std::abs(scale - 1.0) < 0.02) {
      return false;
    }
    const int max_dim = std::max(io_w, io_h);
    const double cap = (static_cast<double>(max_dim) * scale > 256.0)
                           ? (256.0 / static_cast<double>(max_dim))
                           : scale;
    dst_w = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(io_w * cap)), 1, 256));
    dst_h = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(io_h * cap)), 1, 256));
  }

  if (dst_w == io_w && dst_h == io_h) {
    return false;
  }

  const uint16_t src_w = io_w;
  const uint16_t src_h = io_h;
  std::vector<float> src_premul(static_cast<size_t>(src_w) * src_h * 4U, 0.0f);
  for (size_t i = 0; i < static_cast<size_t>(src_w) * src_h; ++i) {
    const float a = static_cast<float>(io_rgba[i * 4U + 3U]) / 255.0f;
    src_premul[i * 4U + 0U] = static_cast<float>(io_rgba[i * 4U + 0U]) * a;
    src_premul[i * 4U + 1U] = static_cast<float>(io_rgba[i * 4U + 1U]) * a;
    src_premul[i * 4U + 2U] = static_cast<float>(io_rgba[i * 4U + 2U]) * a;
    src_premul[i * 4U + 3U] = static_cast<float>(io_rgba[i * 4U + 3U]);
  }

  std::vector<uint8_t> scaled(static_cast<size_t>(dst_w) * dst_h * 4U, 0);
  auto clamp_u8 = [](float v) -> uint8_t {
    const int iv = static_cast<int>(std::lround(v));
    return static_cast<uint8_t>(std::clamp(iv, 0, 255));
  };
  for (uint16_t y = 0; y < dst_h; ++y) {
    const float sy = (static_cast<float>(y) + 0.5f) * static_cast<float>(src_h) / static_cast<float>(dst_h) - 0.5f;
    const int y0 = std::clamp(static_cast<int>(std::floor(sy)), 0, static_cast<int>(src_h) - 1);
    const int y1 = std::clamp(y0 + 1, 0, static_cast<int>(src_h) - 1);
    const float wy = std::clamp(sy - static_cast<float>(y0), 0.0f, 1.0f);
    for (uint16_t x = 0; x < dst_w; ++x) {
      const float sx = (static_cast<float>(x) + 0.5f) * static_cast<float>(src_w) / static_cast<float>(dst_w) - 0.5f;
      const int x0 = std::clamp(static_cast<int>(std::floor(sx)), 0, static_cast<int>(src_w) - 1);
      const int x1 = std::clamp(x0 + 1, 0, static_cast<int>(src_w) - 1);
      const float wx = std::clamp(sx - static_cast<float>(x0), 0.0f, 1.0f);

      const size_t i00 = (static_cast<size_t>(y0) * src_w + x0) * 4U;
      const size_t i10 = (static_cast<size_t>(y0) * src_w + x1) * 4U;
      const size_t i01 = (static_cast<size_t>(y1) * src_w + x0) * 4U;
      const size_t i11 = (static_cast<size_t>(y1) * src_w + x1) * 4U;

      const float w00 = (1.0f - wx) * (1.0f - wy);
      const float w10 = wx * (1.0f - wy);
      const float w01 = (1.0f - wx) * wy;
      const float w11 = wx * wy;

      const float pm_r = src_premul[i00 + 0] * w00 + src_premul[i10 + 0] * w10 + src_premul[i01 + 0] * w01 + src_premul[i11 + 0] * w11;
      const float pm_g = src_premul[i00 + 1] * w00 + src_premul[i10 + 1] * w10 + src_premul[i01 + 1] * w01 + src_premul[i11 + 1] * w11;
      const float pm_b = src_premul[i00 + 2] * w00 + src_premul[i10 + 2] * w10 + src_premul[i01 + 2] * w01 + src_premul[i11 + 2] * w11;
      const float a_f = src_premul[i00 + 3] * w00 + src_premul[i10 + 3] * w10 + src_premul[i01 + 3] * w01 + src_premul[i11 + 3] * w11;

      const uint8_t ab = clamp_u8(a_f);
      const size_t di = (static_cast<size_t>(y) * dst_w + x) * 4U;
      if (ab == 0) {
        scaled[di + 0] = 0;
        scaled[di + 1] = 0;
        scaled[di + 2] = 0;
        scaled[di + 3] = 0;
      } else {
        const float inv_a = 255.0f / static_cast<float>(ab);
        scaled[di + 0] = clamp_u8(pm_r * inv_a);
        scaled[di + 1] = clamp_u8(pm_g * inv_a);
        scaled[di + 2] = clamp_u8(pm_b * inv_a);
        scaled[di + 3] = ab;
      }
    }
  }

  io_hot_x = static_cast<uint16_t>(std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(io_hot_x) * dst_w / static_cast<double>(src_w))),
      0,
      dst_w - 1));
  io_hot_y = static_cast<uint16_t>(std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(io_hot_y) * dst_h / static_cast<double>(src_h))),
      0,
      dst_h - 1));
  io_w = dst_w;
  io_h = dst_h;
  io_rgba = std::move(scaled);
  return true;
}

CursorRefMetrics query_host_cursor_ref_metrics(const DesktopRect& rect) {
  const HostCursorEnv env = query_host_cursor_env(rect);
  CursorRefMetrics out = env.metrics;

  uint16_t measured_vis_h = 0;
  if (!env.arrow_path.empty()) {
    HCURSOR hc = reinterpret_cast<HCURSOR>(::LoadImageW(
        nullptr, env.arrow_path.c_str(), IMAGE_CURSOR, env.target_canvas_px, env.target_canvas_px, LR_LOADFROMFILE));
    if (hc) {
      uint16_t sw = 0, sh = 0, hx = 0, hy = 0;
      std::vector<uint8_t> rgba;
      if (extract_rgba_from_hcursor(hc, sw, sh, hx, hy, rgba) && !rgba.empty()) {
        measured_vis_h = measure_rgba_visible_height(rgba.data(), sw, sh, 32);
      }
      ::DestroyCursor(hc);
    }
  }
  if (measured_vis_h == 0) {
    measured_vis_h = static_cast<uint16_t>(
        std::clamp<long>(std::lround(18.5 * static_cast<double>(env.target_canvas_px) / 32.0), 8L, 256L));
  }
  out.arrow_vis_height_px = measured_vis_h;
  return out;
}

void DxgiCapturer::refresh_cursor_metrics_cache(bool force) {
  const auto now = std::chrono::steady_clock::now();
  if (!force && last_cursor_env_refresh_at_.time_since_epoch().count() != 0 &&
      (now - last_cursor_env_refresh_at_) < std::chrono::milliseconds(500)) {
    return;
  }
  last_cursor_env_refresh_at_ = now;
  const HostCursorEnv env = query_host_cursor_env(desktop_rect_);
  cached_cursor_metrics_ = env.metrics;
  cached_cursor_sm_ = env.sm_cursor;
}

void DxgiCapturer::map_screen_cursor_to_stream(POINT pt, uint16_t& out_x, uint16_t& out_y) const {
  const int mapped_x = static_cast<int>(
      (static_cast<int64_t>(pt.x - desktop_rect_.left) * stream_w_) / std::max<uint32_t>(1, capture_w_));
  const int mapped_y = static_cast<int>(
      (static_cast<int64_t>(pt.y - desktop_rect_.top) * stream_h_) / std::max<uint32_t>(1, capture_h_));
  out_x = clamp_u16(mapped_x, static_cast<int>(stream_w_));
  out_y = clamp_u16(mapped_y, static_cast<int>(stream_h_));
}

void DxgiCapturer::resolve_effective_cursor_from_ci(
    const CURSORINFO& ci,
    HCURSOR& out_hc,
    bool& out_visible,
    bool& out_suppressed,
    bool touch_cursor_suppressed) {
  const bool showing = (ci.flags & CURSOR_SHOWING) != 0;
  out_suppressed = !showing && ((ci.flags & kCursorSuppressedFlag) != 0);
  if (showing) {
    out_hc = ci.hCursor;
    out_visible = true;
    return;
  }
  if (out_suppressed) {
    if (touch_cursor_suppressed) {
      // Windows intentionally suppresses the mouse cursor during native touch input.
      // Never probe via AttachThreadInput here: AttachThreadInput causes win32k to post
      // synthetic WM_MOUSEMOVE (extraInfo=0) at the parked mouse cursor, triggering hover
      // tooltips and dismissing Chromium/Edge touch selection handles & quick menus ~500ms
      // after WM_POINTERUP.
      out_hc = nullptr;
      out_visible = false;
      return;
    }
    if (ci.hCursor) {
      out_hc = ci.hCursor;
    } else {
      if (!suppressed_cursor_probe_) {
        suppressed_cursor_probe_ = std::make_unique<SuppressedCursorProbe>();
      }
      out_hc = suppressed_cursor_probe_->resolve(ci.ptScreenPos);
    }
    if (!logged_cursor_suppressed_ && out_hc) {
      logged_cursor_suppressed_ = true;
      std::fprintf(stderr,
                   "[cursor] CURSOR_SUPPRESSED active (flags=0x%lX, hCursor=0x%llX); resolved thread hcursor=0x%llX\n",
                   static_cast<unsigned long>(ci.flags),
                   static_cast<unsigned long long>(reinterpret_cast<uintptr_t>(ci.hCursor)),
                   static_cast<unsigned long long>(reinterpret_cast<uintptr_t>(out_hc)));
    }
    out_visible = (out_hc != nullptr);
    return;
  }
  out_hc = nullptr;
  out_visible = false;
}

void DxgiCapturer::poll_hcursor_fallback(CursorUpdate& out, bool force_immediate) {
  ++dxgi_poll_ticks_;
  CURSORINFO ci{};
  ci.cbSize = sizeof(ci);
  if (!::GetCursorInfo(&ci)) {
    return;
  }
  HCURSOR eff_hc = nullptr;
  bool visible = false;
  bool suppressed = false;
  resolve_effective_cursor_from_ci(ci, eff_hc, visible, suppressed, is_touch_cursor_suppressed());

  // When DXGI owns cursor visibility and reports PointerPosition.Visible == FALSE while Win32 still
  // reports CURSOR_SHOWING (e.g. DWM software-composited cursor during modal window SC_SIZE drag),
  // keep the remote overlay cursor hidden so viewers do not paint a duplicate cursor over the baked one.
  if (should_suppress_hcursor_fallback_visibility(dxgi_has_pointer_pos_, dxgi_pointer_visible_, suppressed)) {
    if (last_cursor_visible_ && !out.position_changed) {
      last_cursor_visible_ = false;
      out.position_changed = true;
      out.visible = false;
      if (last_cursor_x_ >= 0 && last_cursor_y_ >= 0) {
        out.x = static_cast<uint16_t>(last_cursor_x_);
        out.y = static_cast<uint16_t>(last_cursor_y_);
      }
    } else if (!dxgi_pointer_visible_) {
      out.visible = false;
      last_cursor_visible_ = false;
    }
    return;
  }

  if ((!dxgi_has_pointer_pos_ && dxgi_poll_ticks_ >= 4 && !out.position_changed) ||
      (suppressed && !out.position_changed)) {
    uint16_t sx = 0, sy = 0;
    map_screen_cursor_to_stream(ci.ptScreenPos, sx, sy);
    if (static_cast<int>(sx) != last_cursor_x_ ||
        static_cast<int>(sy) != last_cursor_y_ ||
        visible != last_cursor_visible_) {
      last_cursor_x_ = sx;
      last_cursor_y_ = sy;
      last_cursor_visible_ = visible;
      out.position_changed = true;
      out.visible = visible;
      out.x = sx;
      out.y = sy;
    }
  } else if (suppressed && out.position_changed && !out.visible && visible) {
    out.visible = true;
    last_cursor_visible_ = true;
  }

  CURSORINFO eff_ci = ci;
  eff_ci.hCursor = eff_hc;
  if (visible) {
    eff_ci.flags |= CURSOR_SHOWING;
  }
  poll_hcursor_shape_from_ci(eff_ci, out, force_immediate || !dxgi_has_pointer_shape_ || suppressed, true);
}

void DxgiCapturer::poll_hcursor_shape_from_ci(
    const CURSORINFO& ci,
    CursorUpdate& out,
    bool immediate,
    bool allow_pos_seed) {
  const bool visible = (ci.flags & CURSOR_SHOWING) != 0;
  if (!visible || !ci.hCursor) {
    return;
  }

  refresh_cursor_metrics_cache(immediate);
  const bool env_changed =
      (last_extracted_cursor_dpi_ != cached_cursor_metrics_.dpi) ||
      (last_extracted_cursor_base_ != cached_cursor_metrics_.cursor_base_size);

  const auto now = std::chrono::steady_clock::now();
  if (env_changed) {
    last_polled_hcursor_ = ci.hCursor;
    hcursor_change_at_ = now;
    hcursor_change_pending_ = true;
    immediate = true;
  } else if (ci.hCursor != last_polled_hcursor_) {
    last_polled_hcursor_ = ci.hCursor;
    hcursor_change_at_ = now;
    hcursor_change_pending_ = (ci.hCursor != last_applied_hcursor_) || (last_shape_hash_ == 0);
  } else if (!hcursor_change_pending_) {
    if (last_shape_hash_ == 0) {
      hcursor_change_at_ = now;
      hcursor_change_pending_ = true;
    } else {
      return;
    }
  }

  if (!immediate) {
    if ((now - hcursor_change_at_) < std::chrono::milliseconds(40)) {
      return;
    }
  }

  hcursor_change_pending_ = false;
  last_applied_hcursor_ = ci.hCursor;

  const int target_canvas_px = std::clamp<int>(
      static_cast<int>(std::lround(
          static_cast<double>(cached_cursor_sm_) *
          static_cast<double>(std::clamp<uint32_t>(cached_cursor_metrics_.cursor_base_size, 16U, 256U)) / 32.0)),
      16,
      256);

  uint16_t sw = 0, sh = 0, hx = 0, hy = 0;
  std::vector<uint8_t> rgba;
  const bool got_std = try_extract_standard_cursor_at_size(
      ci.hCursor, desktop_rect_, target_canvas_px, sw, sh, hx, hy, rgba);
  if (!got_std) {
    if (!extract_rgba_from_hcursor(ci.hCursor, sw, sh, hx, hy, rgba) || rgba.empty()) {
      return;
    }
    normalize_extracted_hcursor_rgba(
        sw, sh, hx, hy, rgba, cached_cursor_sm_, cached_cursor_metrics_.cursor_base_size);
  }
  last_extracted_cursor_dpi_ = cached_cursor_metrics_.dpi;
  last_extracted_cursor_base_ = cached_cursor_metrics_.cursor_base_size;

  bool hash_ok = false;
  const uint64_t h64 = compute_cursor_shape_hash(
      sw,
      sh,
      hx,
      hy,
      0x48435552U,  // 'HCUR' distinguishes HCURSOR RGBA payload hashes from raw DXGI hashes
      rgba.data(),
      static_cast<size_t>(sw) * 4U,
      static_cast<size_t>(sw) * 4U,
      sh,
      rgba.size(),
      hash_ok);
  if (!hash_ok) {
    return;
  }

  last_hot_x_ = hx;
  last_hot_y_ = hy;
  last_shape_w_ = sw;
  last_shape_h_ = sh;
  out.hot_x = hx;
  out.hot_y = hy;
  out.shape_w = sw;
  out.shape_h = sh;
  out.visible = visible;

  if (allow_pos_seed && !out.position_changed && last_cursor_x_ < 0) {
    uint16_t sx = 0, sy = 0;
    map_screen_cursor_to_stream(ci.ptScreenPos, sx, sy);
    last_cursor_x_ = sx;
    last_cursor_y_ = sy;
    last_cursor_visible_ = visible;
    out.position_changed = true;
    out.x = sx;
    out.y = sy;
  }

  if (h64 == last_shape_hash_) {
    return;
  }
  last_shape_hash_ = h64;
  out.shape_changed = true;
  out.shape_hash = h64;
  out.rgba = std::move(rgba);
}

bool DxgiCapturer::extract_cursor_shape(const DXGI_OUTDUPL_FRAME_INFO& info, CursorUpdate& out) {
  cursor_raw_buf_.resize(info.PointerShapeBufferSize);
  UINT req_size = 0;
  DXGI_OUTDUPL_POINTER_SHAPE_INFO shape_info{};
  HRESULT hr = dup_->GetFramePointerShape(
      static_cast<UINT>(cursor_raw_buf_.size()),
      cursor_raw_buf_.data(),
      &req_size,
      &shape_info);
  if (FAILED(hr) || shape_info.Width == 0 || shape_info.Height == 0) {
    return false;
  }

  const uint32_t w = shape_info.Width;
  uint32_t h = shape_info.Height;
  if (shape_info.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME) {
    h /= 2;
    if (h == 0) return false;
  }

  const uint16_t hot_x = static_cast<uint16_t>(std::min<UINT>(shape_info.HotSpot.x, w));
  const uint16_t hot_y = static_cast<uint16_t>(std::min<UINT>(shape_info.HotSpot.y, h));
  last_hot_x_ = hot_x;
  last_hot_y_ = hot_y;
  last_shape_w_ = static_cast<uint16_t>(w);
  last_shape_h_ = static_cast<uint16_t>(h);
  out.hot_x = hot_x;
  out.hot_y = hot_y;
  out.shape_w = last_shape_w_;
  out.shape_h = last_shape_h_;
  const size_t safe_len = std::min<size_t>(cursor_raw_buf_.size(), req_size > 0 ? req_size : cursor_raw_buf_.size());
  const bool is_mono = (shape_info.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME);
  const size_t row_bytes = is_mono ? static_cast<size_t>((w + 7) / 8) : static_cast<size_t>(w) * 4;
  const uint32_t row_count = is_mono ? (h * 2) : h;

  // Hash shape metadata and active pixels (excluding row stride padding) before BGRA->RGBA conversion
  // so redundant SetCursor() calls from browsers on identical icons are suppressed immediately.
  bool hash_ok = false;
  const uint64_t h64 = compute_cursor_shape_hash(
      w,
      h,
      hot_x,
      hot_y,
      shape_info.Type,
      cursor_raw_buf_.data(),
      shape_info.Pitch,
      row_bytes,
      row_count,
      safe_len,
      hash_ok);
  if (!hash_ok) {
    return false;
  }
  if (h64 == last_shape_hash_) {
    return true;
  }

  if (!convert_dxgi_pointer_shape_to_rgba(
          shape_info.Type, w, h, shape_info.Pitch, cursor_raw_buf_.data(), safe_len, out.rgba)) {
    return false;
  }
  last_shape_hash_ = h64;
  out.shape_changed = true;
  out.shape_w = static_cast<uint16_t>(w);
  out.shape_h = static_cast<uint16_t>(h);
  out.hot_x = hot_x;
  out.hot_y = hot_y;
  out.shape_hash = h64;
  return true;
}

int DxgiCapturer::run_cursor_conversion_self_test() {
  std::vector<uint8_t> rgba;
  // 1. IntelliJ / custom MASKED_COLOR 2x2: (0,0,0,0xFF) transparent XOR, (10,20,30,0x00) opaque RGB,
  //    (255,255,255,0xFF) inverted XOR highlight, (0,0,0,0xFF) transparent XOR.
  const uint8_t masked_bgra[16] = {
      0, 0, 0, 0xFF,
      30, 20, 10, 0x00,
      255, 255, 255, 0xFF,
      0, 0, 0, 0xFF,
  };
  if (!convert_dxgi_pointer_shape_to_rgba(
          DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR, 2, 2, 8, masked_bgra, sizeof(masked_bgra), rgba) ||
      rgba.size() != 16) {
    std::fprintf(stderr, "[cursor-test] FAILED masked conversion\n");
    return 1;
  }
  if (rgba[3] != 0 || rgba[15] != 0 ||
      rgba[4] != 10 || rgba[5] != 20 || rgba[6] != 30 || rgba[7] != 255 ||
      rgba[8] != 255 || rgba[9] != 255 || rgba[10] != 255 || rgba[11] != 255) {
    std::fprintf(stderr, "[cursor-test] FAILED masked pixels: a0=%u p1=(%u,%u,%u,%u) p2=(%u,%u,%u,%u) a3=%u\n",
                 rgba[3], rgba[4], rgba[5], rgba[6], rgba[7],
                 rgba[8], rgba[9], rgba[10], rgba[11], rgba[15]);
    return 1;
  }

  // 2. COLOR format clears stray RGB when alpha == 0.
  const uint8_t color_bgra[8] = {
      44, 55, 66, 0,
      10, 20, 30, 180,
  };
  if (!convert_dxgi_pointer_shape_to_rgba(
          DXGI_OUTDUPL_POINTER_SHAPE_TYPE_COLOR, 2, 1, 8, color_bgra, sizeof(color_bgra), rgba) ||
      rgba[0] != 0 || rgba[1] != 0 || rgba[2] != 0 || rgba[3] != 0 ||
      rgba[4] != 30 || rgba[5] != 20 || rgba[6] != 10 || rgba[7] != 180) {
    std::fprintf(stderr, "[cursor-test] FAILED color alpha conversion\n");
    return 1;
  }

  std::printf("[cursor-test] PASS MASKED_COLOR transparency, XOR highlight, and COLOR premultiply guard\n");

  // 3. DXGI top-left PointerPosition -> hotspot alignment across arrow/I-beam/negative-edge/scaled stream.
  uint16_t out_x = 0, out_y = 0;
  dxgi_position_to_hotspot_stream(1000, 500, 0, 0, 3088, 1440, 3088, 1440, out_x, out_y);
  if (out_x != 1000 || out_y != 500) {
    std::fprintf(stderr, "[cursor-test] FAILED arrow hotspot mapping: (%u,%u)\n", out_x, out_y);
    return 1;
  }
  dxgi_position_to_hotspot_stream(976, 476, 24, 24, 3088, 1440, 3088, 1440, out_x, out_y);
  if (out_x != 1000 || out_y != 500) {
    std::fprintf(stderr, "[cursor-test] FAILED i-beam hotspot mapping: (%u,%u)\n", out_x, out_y);
    return 1;
  }
  dxgi_position_to_hotspot_stream(-10, -15, 24, 24, 3088, 1440, 3088, 1440, out_x, out_y);
  if (out_x != 14 || out_y != 9) {
    std::fprintf(stderr, "[cursor-test] FAILED negative-edge hotspot mapping: (%u,%u)\n", out_x, out_y);
    return 1;
  }
  dxgi_position_to_hotspot_stream(1000, 500, 24, 24, 2560, 1440, 1280, 720, out_x, out_y);
  if (out_x != 512 || out_y != 262) {
    std::fprintf(stderr, "[cursor-test] FAILED scaled hotspot mapping: (%u,%u)\n", out_x, out_y);
    return 1;
  }
  std::printf("[cursor-test] PASS DXGI top-left -> hotspot conversion across shapes and scaling\n");

  // 4. HCURSOR extraction fallback for GDI capture and silent DXGI/MttVDD drivers.
  {
    const decltype(IDC_ARROW) sys_ids[] = {IDC_ARROW, IDC_IBEAM, IDC_SIZEWE, IDC_SIZENS};
    std::vector<uint64_t> hashes;
    for (auto id : sys_ids) {
      HCURSOR hc = ::LoadCursor(nullptr, id);
      if (!hc) {
        std::fprintf(stderr, "[cursor-test] FAILED LoadCursor\n");
        return 1;
      }
      uint16_t w = 0, h = 0, hx = 0, hy = 0;
      std::vector<uint8_t> cur_rgba;
      if (!extract_rgba_from_hcursor(hc, w, h, hx, hy, cur_rgba) ||
          w == 0 || h == 0 || cur_rgba.size() != static_cast<size_t>(w) * h * 4U) {
        std::fprintf(stderr, "[cursor-test] FAILED extract_rgba_from_hcursor system cursor\n");
        return 1;
      }
      bool has_visible_px = false;
      for (size_t i = 3; i < cur_rgba.size(); i += 4) {
        if (cur_rgba[i] > 0) {
          has_visible_px = true;
          break;
        }
      }
      if (!has_visible_px) {
        std::fprintf(stderr, "[cursor-test] FAILED system cursor extracted all-transparent pixels\n");
        return 1;
      }
      bool h_ok = false;
      uint64_t hash = compute_cursor_shape_hash(
          w, h, hx, hy, 0x48435552U, cur_rgba.data(),
          static_cast<size_t>(w) * 4U, static_cast<size_t>(w) * 4U, h, cur_rgba.size(), h_ok);
      if (!h_ok) {
        std::fprintf(stderr, "[cursor-test] FAILED hcursor shape hash\n");
        return 1;
      }
      hashes.push_back(hash);
    }
    for (size_t i = 0; i < hashes.size(); ++i) {
      for (size_t j = i + 1; j < hashes.size(); ++j) {
        if (hashes[i] == hashes[j]) {
          std::fprintf(stderr, "[cursor-test] FAILED distinct system cursors produced identical hash\n");
          return 1;
        }
      }
    }

    // Also verify synthetic 2x2 monochrome cursor (CreateBitmap + CreateIconIndirect).
    const uint8_t mono_and[2 * 4] = {0x40, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00};  // row0: 0,1 ; row1: 1,1
    const uint8_t mono_xor[2 * 4] = {0x40, 0x00, 0x00, 0x00, 0x80, 0x00, 0x00, 0x00};  // row0: 0,1 ; row1: 1,0
    uint8_t combined_mono[4 * 2]{};
    // 2x4 monochrome DDB uses WORD-aligned 2-byte rows.
    combined_mono[0] = mono_and[0];
    combined_mono[2] = mono_and[4];
    combined_mono[4] = mono_xor[0];
    combined_mono[6] = mono_xor[4];
    HBITMAP hbm_mono = ::CreateBitmap(2, 4, 1, 1, combined_mono);
    ICONINFO mii{};
    mii.fIcon = FALSE;
    mii.xHotspot = 1;
    mii.yHotspot = 1;
    mii.hbmMask = hbm_mono;
    HCURSOR mono_cur = hbm_mono ? ::CreateIconIndirect(&mii) : nullptr;
    if (hbm_mono) ::DeleteObject(hbm_mono);
    if (!mono_cur) {
      std::fprintf(stderr, "[cursor-test] FAILED CreateIconIndirect monochrome cursor\n");
      return 1;
    }
    uint16_t mw = 0, mh = 0, mhx = 0, mhy = 0;
    std::vector<uint8_t> mrgba;
    const bool mok = extract_rgba_from_hcursor(mono_cur, mw, mh, mhx, mhy, mrgba);
    ::DestroyIcon(mono_cur);
    if (!mok || mw != 2 || mh != 2 || mhx != 1 || mhy != 1 || mrgba.size() != 16 ||
        mrgba[0] != 0 || mrgba[3] != 255 ||     // (0,0): AND=0,XOR=0 -> opaque black
        mrgba[4] != 255 || mrgba[7] != 255 ||   // (1,0): AND=1,XOR=1 -> XOR white
        mrgba[8] != 255 || mrgba[11] != 255 ||  // (0,1): AND=1,XOR=1 -> XOR white
        mrgba[15] != 0) {                       // (1,1): AND=1,XOR=0 -> transparent
      std::fprintf(stderr, "[cursor-test] FAILED monochrome HCURSOR extraction (%ux%u hot=%u,%u)\n", mw, mh, mhx, mhy);
      return 1;
    }
  }
  std::printf("[cursor-test] PASS HCURSOR RGBA extraction (system Arrow/I-Beam/SizeWE/SizeNS + monochrome)\n");

  // 5. Verify CURSOR_SHOWING, hidden (0), and CURSOR_SUPPRESSED (0x2) resolution + probe RAII shutdown.
  {
    DxgiCapturer cap;
    HCURSOR arrow = ::LoadCursorW(nullptr, MAKEINTRESOURCEW(32512));
    CURSORINFO ci{};
    ci.cbSize = sizeof(ci);
    ci.flags = CURSOR_SHOWING;
    ci.hCursor = arrow;
    HCURSOR eff = nullptr;
    bool vis = false, sup = false;
    cap.resolve_effective_cursor_from_ci(ci, eff, vis, sup);
    if (!vis || sup || eff != arrow) {
      std::fprintf(stderr, "[cursor-test] FAILED CURSOR_SHOWING resolve\n");
      return 1;
    }

    ci.flags = 0;
    ci.hCursor = arrow;
    cap.resolve_effective_cursor_from_ci(ci, eff, vis, sup);
    if (vis || sup || eff != nullptr) {
      std::fprintf(stderr, "[cursor-test] FAILED hidden cursor resolve\n");
      return 1;
    }

    ci.flags = kCursorSuppressedFlag;
    ci.hCursor = nullptr;
    ci.ptScreenPos = POINT{100, 100};
    cap.resolve_effective_cursor_from_ci(ci, eff, vis, sup, /*touch_cursor_suppressed=*/true);
    if (vis || !sup || eff != nullptr || cap.suppressed_cursor_probe_ != nullptr) {
      std::fprintf(stderr, "[cursor-test] FAILED touch-suppressed CURSOR_SUPPRESSED guard\n");
      return 1;
    }

    ci.flags = kCursorSuppressedFlag;
    ci.hCursor = arrow;
    cap.resolve_effective_cursor_from_ci(ci, eff, vis, sup, /*touch_cursor_suppressed=*/true);
    if (vis || !sup || eff != nullptr) {
      std::fprintf(stderr, "[cursor-test] FAILED touch-suppressed CURSOR_SUPPRESSED arrow hide\n");
      return 1;
    }

    ci.flags = kCursorSuppressedFlag;
    ci.hCursor = nullptr;
    ci.ptScreenPos = POINT{100, 100};
    cap.resolve_effective_cursor_from_ci(ci, eff, vis, sup, /*touch_cursor_suppressed=*/false);
    if (!vis || !sup || !eff) {
      std::fprintf(stderr, "[cursor-test] FAILED CURSOR_SUPPRESSED thread cursor fallback\n");
      return 1;
    }

    // DWM-baked cursor during SC_SIZE: DXGI Visible=FALSE + Win32 CURSOR_SHOWING (!suppressed) must stay hidden.
    if (!DxgiCapturer::should_suppress_hcursor_fallback_visibility(true, false, false) ||
        DxgiCapturer::should_suppress_hcursor_fallback_visibility(true, false, true) ||
        DxgiCapturer::should_suppress_hcursor_fallback_visibility(true, true, false) ||
        DxgiCapturer::should_suppress_hcursor_fallback_visibility(false, false, false)) {
      std::fprintf(stderr, "[cursor-test] FAILED DXGI baked-cursor visibility suppression check\n");
      return 1;
    }

    // 6. Verify visible-height measurement & Windows host cursor reference metrics.
    const uint8_t box_rgba[4 * 4 * 4] = {
        0,0,0,0,    0,0,0,0,     0,0,0,0,     0,0,0,0,
        0,0,0,0,    255,255,255,255, 255,255,255,255, 0,0,0,0,
        0,0,0,0,    255,255,255,180, 255,255,255,10,  0,0,0,0,
        0,0,0,0,    0,0,0,10,    0,0,0,0,     0,0,0,0,
    };
    if (measure_rgba_visible_height(box_rgba, 4, 4, 32) != 2) {
      std::fprintf(stderr, "[cursor-test] FAILED measure_rgba_visible_height\n");
      return 1;
    }
    const CursorRefMetrics host_ref = query_host_cursor_ref_metrics(DesktopRect{0, 0, 1920, 1080});
    if (host_ref.arrow_vis_height_px < 10 || host_ref.scale_percent < 100 || host_ref.cursor_base_size < 16) {
      std::fprintf(stderr, "[cursor-test] FAILED query_host_cursor_ref_metrics (%u, %u%%, base=%u)\n",
                   host_ref.arrow_vis_height_px, host_ref.scale_percent, host_ref.cursor_base_size);
      return 1;
    }
    std::printf("[cursor-test] host ref arrow_vis=%upx scale=%u%% dpi=%u base=%u\n",
                host_ref.arrow_vis_height_px, host_ref.scale_percent, host_ref.dpi, host_ref.cursor_base_size);

    // 7. Verify CURSOR_SUPPRESSED AttachThreadInput double-click guard & idle anti-spam policy.
    if (should_run_suppressed_cursor_probe(true, true, true, 60, false, true) ||
        should_run_suppressed_cursor_probe(true, true, true, 650, false, true) ||
        should_run_suppressed_cursor_probe(true, true, true, 120, false, false) ||
        !should_run_suppressed_cursor_probe(true, true, true, 650, false, false) ||
        !should_run_suppressed_cursor_probe(true, false, true, 8, false, false) ||
        should_run_suppressed_cursor_probe(true, false, true, 8, true, false) ||
        should_run_suppressed_cursor_probe(false, false, false, 0, true, false)) {
      std::fprintf(stderr, "[cursor-test] FAILED suppressed cursor probe double-click / idle policy\n");
      return 1;
    }
    if (!should_defer_cursor_probe_for_mouse_activity(1150, 1000, POINT{754, 50}, POINT{754, 50}, 500, 4, 4) ||
        !should_defer_cursor_probe_for_mouse_activity(1150, 1000, POINT{754, 50}, POINT{756, 52}, 500, 4, 4) ||
        should_defer_cursor_probe_for_mouse_activity(1150, 1000, POINT{754, 50}, POINT{762, 50}, 500, 4, 4) ||
        should_defer_cursor_probe_for_mouse_activity(1650, 1000, POINT{754, 50}, POINT{754, 50}, 500, 4, 4)) {
      std::fprintf(stderr, "[cursor-test] FAILED mouse activity double-click defer check\n");
      return 1;
    }

    // 8. Verify HCURSOR CursorBaseSize + DPI normalization (e.g. 48x48@150% w/ base=48 -> 72x72, 32x32@100% -> 48x48).
    {
      std::vector<uint8_t> cur48(48 * 48 * 4, 0);
      for (int y = 0; y < 28; ++y) {
        for (int x = 0; x < 18; ++x) {
          const size_t idx = (static_cast<size_t>(y) * 48 + x) * 4U;
          cur48[idx + 0] = 255;
          cur48[idx + 1] = 255;
          cur48[idx + 2] = 255;
          cur48[idx + 3] = 255;
        }
      }
      uint16_t nw = 48, nh = 48, nhx = 2, nhy = 4;
      if (!normalize_extracted_hcursor_rgba(nw, nh, nhx, nhy, cur48, 48, 48) ||
          nw != 72 || nh != 72 || nhx != 3 || nhy != 6 || cur48.size() != 72 * 72 * 4) {
        std::fprintf(stderr, "[cursor-test] FAILED 48->72 HCURSOR CursorBaseSize normalization (%ux%u hot=%u,%u)\n",
                     nw, nh, nhx, nhy);
        return 1;
      }
      // Unscaled 32x32 from DPI-unaware thread on 150% DPI monitor w/ base=48 also scales to 72x72.
      std::vector<uint8_t> cur32(32 * 32 * 4, 255);
      uint16_t uw = 32, uh = 32, uhx = 4, uhy = 4;
      if (!normalize_extracted_hcursor_rgba(uw, uh, uhx, uhy, cur32, 48, 48) ||
          uw != 72 || uh != 72 || uhx != 9 || uhy != 9) {
        std::fprintf(stderr, "[cursor-test] FAILED 32->72 DPI-unaware HCURSOR normalization (%ux%u)\n", uw, uh);
        return 1;
      }
      // Already-target-canvas 72x72@150% w/ base=48 must stay 72x72 (never double-scale to 108x108).
      std::vector<uint8_t> cur72(72 * 72 * 4, 255);
      uint16_t tw = 72, th = 72, thx = 3, thy = 6;
      if (normalize_extracted_hcursor_rgba(tw, th, thx, thy, cur72, 48, 48) ||
          tw != 72 || th != 72 || thx != 3 || thy != 6) {
        std::fprintf(stderr, "[cursor-test] FAILED 72x72 no-double-scale guard (%ux%u hot=%u,%u)\n",
                     tw, th, thx, thy);
        return 1;
      }
    }
  }
  std::printf("[cursor-test] PASS CURSOR_SHOWING / hidden / CURSOR_SUPPRESSED resolution\n");
  return 0;
}

int DxgiCapturer::run_cpu_pipeline_self_test() {
  // 1. Verify exact BT.709 unscaled SSE2 conversion on black, white, red, green, blue blocks + remainder width.
  {
    const uint32_t w = 326, h = 240;  // 326 % 4 == 2 to exercise both SSE2 loop and scalar tail
    std::vector<uint8_t> src(static_cast<size_t>(w) * h * 4, 0);
    auto fill_rect = [&](uint32_t x0, uint32_t y0, uint32_t x1, uint32_t y1, uint8_t r, uint8_t g, uint8_t b) {
      for (uint32_t y = y0; y < y1; ++y) {
        for (uint32_t x = x0; x < x1; ++x) {
          uint8_t* p = &src[(static_cast<size_t>(y) * w + x) * 4];
          p[0] = b; p[1] = g; p[2] = r; p[3] = 0;
        }
      }
    };
    fill_rect(0, 0, w, 120, 255, 255, 255);    // top white
    fill_rect(0, 120, 160, 240, 255, 0, 0);    // bottom-left pure red
    fill_rect(160, 120, w, 240, 0, 0, 255);    // bottom-right pure blue (covers tail columns!)

    DxgiCapturer cap;
    cap.capture_w_ = w;
    cap.capture_h_ = h;
    if (!cap.create_cpu_pipeline(w, h, false)) {
      std::fprintf(stderr, "[cpu-test] FAILED: create_cpu_pipeline unscaled\n");
      return 1;
    }
    if (!cap.convert_bgra_to_cpu_nv12(src.data(), w * 4, true)) {
      std::fprintf(stderr, "[cpu-test] FAILED: initial unscaled convert returned unchanged\n");
      return 1;
    }
    std::vector<uint8_t> nv12;
    if (!cap.copy_nv12_to_cpu(nv12) || nv12.size() != static_cast<size_t>(w) * h * 3 / 2) {
      std::fprintf(stderr, "[cpu-test] FAILED: copy_nv12_to_cpu size mismatch\n");
      return 1;
    }

    auto y_at = [&](uint32_t x, uint32_t y) { return nv12[static_cast<size_t>(y) * w + x]; };
    auto uv_at = [&](uint32_t x, uint32_t y) -> std::pair<uint8_t, uint8_t> {
      const size_t off = static_cast<size_t>(w) * h + static_cast<size_t>(y / 2) * w + (x & ~1U);
      return {nv12[off], nv12[off + 1]};
    };

    auto [wu, wv] = uv_at(10, 10);
    auto [ru, rv] = uv_at(10, 130);
    auto [bu, bv] = uv_at(w - 2, 130);  // verifies scalar tail path too
    if (y_at(10, 10) != 235 || wu != 128 || wv != 128 ||
        y_at(10, 130) != 63 || ru != 102 || rv != 240 ||
        y_at(w - 1, 130) != 32 || bu != 240 || bv != 118) {
      std::fprintf(stderr,
                   "[cpu-test] FAILED BT.709 color: white=(%u,%u,%u) red=(%u,%u,%u) blue_tail=(%u,%u,%u)\n",
                   y_at(10, 10), wu, wv, y_at(10, 130), ru, rv, y_at(w - 1, 130), bu, bv);
      return 1;
    }

    // Identical frame must skip reconversion and return false (no dirty rows).
    if (cap.convert_bgra_to_cpu_nv12(src.data(), w * 4, true)) {
      std::fprintf(stderr, "[cpu-test] FAILED: static frame was not skipped\n");
      return 1;
    }

    // Dirty single band update on top white -> green (0,255,0): bottom blue stays untouched while top turns green.
    fill_rect(0, 0, w, 20, 0, 255, 0);
    if (!cap.convert_bgra_to_cpu_nv12(src.data(), w * 4, true) || !cap.copy_nv12_to_cpu(nv12)) {
      std::fprintf(stderr, "[cpu-test] FAILED: partial dirty band update\n");
      return 1;
    }
    auto [gu, gv] = uv_at(10, 4);
    auto [bu2, bv2] = uv_at(w - 2, 130);
    if (y_at(10, 4) != 173 || gu != 42 || gv != 26 || y_at(10, 60) != 235 || bu2 != 240 || bv2 != 118) {
      std::fprintf(stderr,
                   "[cpu-test] FAILED dirty band: green=(%u,%u,%u) untouched_white_y=%u blue=(%u,%u)\n",
                   y_at(10, 4), gu, gv, y_at(10, 60), bu2, bv2);
      return 1;
    }
  }

  // 2. Verify scaled bilinear pipeline (1280x720 -> 640x360) and partial update.
  {
    const uint32_t sw = 1280, sh = 720, dw = 640, dh = 360;
    std::vector<uint8_t> src(static_cast<size_t>(sw) * sh * 4, 255);
    DxgiCapturer cap;
    cap.capture_w_ = sw;
    cap.capture_h_ = sh;
    if (!cap.create_cpu_pipeline(dw, dh, false) || !cap.is_ready()) {
      std::fprintf(stderr, "[cpu-test] FAILED: create_cpu_pipeline scaled\n");
      return 1;
    }
    if (!cap.convert_bgra_to_cpu_nv12(src.data(), sw * 4, true)) {
      std::fprintf(stderr, "[cpu-test] FAILED: scaled initial convert\n");
      return 1;
    }
    std::vector<uint8_t> nv12;
    if (!cap.copy_nv12_to_cpu(nv12) || nv12.size() != static_cast<size_t>(dw) * dh * 3 / 2 || nv12[0] != 235) {
      std::fprintf(stderr, "[cpu-test] FAILED: scaled white Y=%u\n", nv12.empty() ? 0 : nv12[0]);
      return 1;
    }
    if (cap.convert_bgra_to_cpu_nv12(src.data(), sw * 4, true)) {
      std::fprintf(stderr, "[cpu-test] FAILED: scaled static frame was not skipped\n");
      return 1;
    }
  }

  // 3. Verify desktop-transition detection & RGB-divergence helpers used for headless WARP logon recovery.
  {
    if (!should_reinit_for_desktop_change(L"Winlogon", L"Default", false, false) ||
        !should_reinit_for_desktop_change(L"Default", L"Winlogon", false, false) ||
        !should_reinit_for_desktop_change(L"Winlogon", L"Default", true, false) ||
        !should_reinit_for_desktop_change(L"", L"Default", false, false) ||
        should_reinit_for_desktop_change(L"Winlogon", L"Default", true, true) ||
        !should_reinit_for_desktop_change(L"Default", L"Winlogon", true, true, true) ||
        !should_reinit_for_desktop_change(L"Winlogon", L"Default", false, false, true) ||
        should_reinit_for_desktop_change(L"Default", L"default", false, false) ||
        should_reinit_for_desktop_change(L"Winlogon", L"", false, false)) {
      std::fprintf(stderr, "[cpu-test] FAILED: desktop transition predicate\n");
      return 1;
    }

    if (resolve_capture_pipeline_mode("", "", true, "nvidia", true) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("cpu", "", true, "nvidia", false) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("gpu:intel", "", true, "nvidia", true) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("", "gdi", true, "nvidia", true) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("cpu", "gdi", true, "nvidia", false) != CapturePipelineMode::kGdiCpu ||
        resolve_capture_pipeline_mode("cpu", "gdi", true, "", false, false) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("cpu", "gdi", false, "nvidia", false) != CapturePipelineMode::kDxgiSecureDesktop ||
        resolve_capture_pipeline_mode("gpu:nvidia", "gdi", true, "nvidia", true) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("gpu:nvidia", "gdi", true, "intel", true) != CapturePipelineMode::kDxgi ||
        resolve_capture_pipeline_mode("gpu:intel", "gdi", true, "nvidia", true) != CapturePipelineMode::kGdiTargetGpu ||
        resolve_capture_pipeline_mode("gpu:intel", "gdi", false, "nvidia", true) != CapturePipelineMode::kDxgiSecureDesktop ||
        resolve_capture_pipeline_mode("gpu:amd", "gdi", true, "nvidia", false) != CapturePipelineMode::kGdiCpu) {
      std::fprintf(stderr, "[cpu-test] FAILED: resolve_capture_pipeline_mode\n");
      return 1;
    }

    const uint32_t tw = 128, th = 128;
    std::vector<uint8_t> buf_a(static_cast<size_t>(tw) * th * 4, 0);
    std::vector<uint8_t> buf_b(static_cast<size_t>(tw) * th * 4, 0);
    for (size_t i = 0; i < buf_a.size(); i += 4) {
      buf_a[i + 0] = 40; buf_a[i + 1] = 80; buf_a[i + 2] = 160; buf_a[i + 3] = 0x00;
      buf_b[i + 0] = 40; buf_b[i + 1] = 80; buf_b[i + 2] = 160; buf_b[i + 3] = 0xFF;
    }
    std::vector<uint8_t> buf_a_copy = buf_a;
    if (bgra_buffers_differ_fast(buf_a.data(), buf_a_copy.data(), buf_a.size())) {
      std::fprintf(stderr, "[cpu-test] FAILED: identical buffers reported as differing\n");
      return 1;
    }
    buf_a_copy[buf_a_copy.size() - 3] ^= 0x01;
    if (!bgra_buffers_differ_fast(buf_a.data(), buf_a_copy.data(), buf_a.size())) {
      std::fprintf(stderr, "[cpu-test] FAILED: tail byte diff not detected by bgra_buffers_differ_fast\n");
      return 1;
    }

    if (compute_bgra_rgb_divergence_pct(buf_a.data(), tw * 4, buf_b.data(), tw * 4, tw, th, 8) != 0.0) {
      std::fprintf(stderr, "[cpu-test] FAILED: identical RGB with differing alpha must yield 0%% divergence\n");
      return 1;
    }
    // Single localized pixel patch (1/256 sampled pixels < 5%) must stay under stale threshold.
    buf_b[0] = 200;
    const double minor_diff = compute_bgra_rgb_divergence_pct(buf_a.data(), tw * 4, buf_b.data(), tw * 4, tw, th, 8);
    if (minor_diff <= 0.0 || minor_diff >= 5.0) {
      std::fprintf(stderr, "[cpu-test] FAILED: localized change divergence out of range (%.2f%%)\n", minor_diff);
      return 1;
    }
    // Whole-screen mismatch (e.g. Winlogon Welcome vs live Default desktop) must clearly exceed 5%.
    std::fill(buf_b.begin(), buf_b.end(), 220);
    const double full_diff = compute_bgra_rgb_divergence_pct(buf_a.data(), tw * 4, buf_b.data(), tw * 4, tw, th, 8);
    if (full_diff <= 90.0) {
      std::fprintf(stderr, "[cpu-test] FAILED: full-screen divergence expected > 90%%, got %.2f%%\n", full_diff);
      return 1;
    }
  }

  // 4. Verify BGRA rotation helpers (90/180/270 + inverse round-trip + strided input) for rotated displays.
  {
    const uint32_t sw = 4, sh = 2;
    const uint32_t pitch = 24;  // padded stride > sw * 4
    std::vector<uint8_t> src(static_cast<size_t>(sh) * pitch, 0);
    auto set_px = [&](uint32_t x, uint32_t y, uint8_t b, uint8_t g, uint8_t r, uint8_t a) {
      uint8_t* p = src.data() + static_cast<size_t>(y) * pitch + x * 4U;
      p[0] = b; p[1] = g; p[2] = r; p[3] = a;
    };
    for (uint32_t y = 0; y < sh; ++y) {
      for (uint32_t x = 0; x < sw; ++x) {
        set_px(x, y, static_cast<uint8_t>(10 + x), static_cast<uint8_t>(20 + y), static_cast<uint8_t>(30 + x + y), 255);
      }
    }
    auto px32 = [](const std::vector<uint8_t>& buf, uint32_t w, uint32_t x, uint32_t y) -> uint32_t {
      uint32_t v = 0;
      std::memcpy(&v, &buf[(static_cast<size_t>(y) * w + x) * 4U], 4);
      return v;
    };
    const DXGI_MODE_ROTATION rots[] = {
        DXGI_MODE_ROTATION_ROTATE90,
        DXGI_MODE_ROTATION_ROTATE180,
        DXGI_MODE_ROTATION_ROTATE270,
    };
    std::vector<uint8_t> flat_ref;
    uint32_t fw = 0, fh = 0;
    if (!rotate_bgra_buffer(src.data(), pitch, sw, sh, DXGI_MODE_ROTATION_IDENTITY, flat_ref, fw, fh) ||
        fw != sw || fh != sh) {
      std::fprintf(stderr, "[cpu-test] FAILED: identity rotation flatten\n");
      return 1;
    }
    for (DXGI_MODE_ROTATION rot : rots) {
      std::vector<uint8_t> mid, back;
      uint32_t mw = 0, mh = 0, bw = 0, bh = 0;
      if (!rotate_bgra_buffer(src.data(), pitch, sw, sh, rot, mid, mw, mh) ||
          !rotate_bgra_buffer(mid.data(), mw * 4U, mw, mh, inverse_dxgi_rotation(rot), back, bw, bh) ||
          bw != sw || bh != sh || back != flat_ref) {
        std::fprintf(stderr, "[cpu-test] FAILED: rotation round-trip rot=%d\n", static_cast<int>(rot));
        return 1;
      }
      if (rot == DXGI_MODE_ROTATION_ROTATE90) {
        // Old top-left (0,0) -> top-right (mw-1, 0); old bottom-left (0,1) -> top-left (0,0)
        if (mw != sh || mh != sw ||
            px32(mid, mw, mw - 1, 0) != px32(flat_ref, sw, 0, 0) ||
            px32(mid, mw, 0, 0) != px32(flat_ref, sw, 0, 1)) {
          std::fprintf(stderr, "[cpu-test] FAILED: ROTATE90 corner mapping\n");
          return 1;
        }
      }
    }
  }

  std::printf("[cpu-test] PASS SSE2 BT.709 unscaled, bilinear scaled, dirty-band update, static-frame skip, BGRA rotation, and desktop-transition guards\n");
  return 0;
}

bool DxgiCapturer::copy_nv12_to_cpu(std::vector<uint8_t>& out_buf) {
  if (use_cpu_pipeline_) {
    const size_t expected = static_cast<size_t>(stream_w_) * stream_h_ * 3 / 2;
    if (!cpu_nv12_valid_ || cpu_nv12_buf_.size() != expected) {
      return false;
    }
    out_buf.resize(expected);
    std::memcpy(out_buf.data(), cpu_nv12_buf_.data(), expected);
    return true;
  }
  if (!nv12_tex_ || !nv12_staging_) return false;
  ctx_->CopyResource(nv12_staging_.Get(), nv12_tex_.Get());

  D3D11_MAPPED_SUBRESOURCE mapped{};
  if (FAILED(ctx_->Map(nv12_staging_.Get(), 0, D3D11_MAP_READ, 0, &mapped))) {
    return false;
  }

  const uint32_t y_bytes = stream_w_ * stream_h_;
  const uint32_t uv_h = stream_h_ / 2;
  out_buf.resize(y_bytes + stream_w_ * uv_h);

  const uint8_t* src = static_cast<const uint8_t*>(mapped.pData);
  for (uint32_t row = 0; row < stream_h_; ++row) {
    std::memcpy(out_buf.data() + static_cast<size_t>(row) * stream_w_,
                src + static_cast<size_t>(row) * mapped.RowPitch,
                stream_w_);
  }
  const uint8_t* uv_src = src + static_cast<size_t>(stream_h_) * mapped.RowPitch;
  uint8_t* uv_dst = out_buf.data() + y_bytes;
  for (uint32_t row = 0; row < uv_h; ++row) {
    std::memcpy(uv_dst + static_cast<size_t>(row) * stream_w_,
                uv_src + static_cast<size_t>(row) * mapped.RowPitch,
                stream_w_);
  }

  ctx_->Unmap(nv12_staging_.Get(), 0);
  return true;
}

bool DxgiCapturer::copy_nv12_to_mapped_surface(uint8_t* dst_y, uint8_t* dst_uv, uint32_t dst_pitch) {
  if (!dst_y || !dst_uv || dst_pitch < stream_w_ || stream_w_ == 0 || stream_h_ == 0) {
    return false;
  }
  const uint32_t uv_h = stream_h_ / 2;
  if (use_cpu_pipeline_) {
    const size_t expected = static_cast<size_t>(stream_w_) * stream_h_ * 3 / 2;
    if (!cpu_nv12_valid_ || cpu_nv12_buf_.size() != expected) {
      return false;
    }
    const uint8_t* src_y = cpu_nv12_buf_.data();
    for (uint32_t row = 0; row < stream_h_; ++row) {
      std::memcpy(dst_y + static_cast<size_t>(row) * dst_pitch,
                  src_y + static_cast<size_t>(row) * stream_w_,
                  stream_w_);
    }
    const uint8_t* src_uv = src_y + static_cast<size_t>(stream_w_) * stream_h_;
    for (uint32_t row = 0; row < uv_h; ++row) {
      std::memcpy(dst_uv + static_cast<size_t>(row) * dst_pitch,
                  src_uv + static_cast<size_t>(row) * stream_w_,
                  stream_w_);
    }
    return true;
  }
  if (!nv12_tex_ || !nv12_staging_ || !ctx_) return false;
  ctx_->CopyResource(nv12_staging_.Get(), nv12_tex_.Get());

  D3D11_MAPPED_SUBRESOURCE mapped{};
  if (FAILED(ctx_->Map(nv12_staging_.Get(), 0, D3D11_MAP_READ, 0, &mapped)) || !mapped.pData) {
    return false;
  }
  const uint8_t* src = static_cast<const uint8_t*>(mapped.pData);
  for (uint32_t row = 0; row < stream_h_; ++row) {
    std::memcpy(dst_y + static_cast<size_t>(row) * dst_pitch,
                src + static_cast<size_t>(row) * mapped.RowPitch,
                stream_w_);
  }
  const uint8_t* uv_src = src + static_cast<size_t>(stream_h_) * mapped.RowPitch;
  for (uint32_t row = 0; row < uv_h; ++row) {
    std::memcpy(dst_uv + static_cast<size_t>(row) * dst_pitch,
                uv_src + static_cast<size_t>(row) * mapped.RowPitch,
                stream_w_);
  }
  ctx_->Unmap(nv12_staging_.Get(), 0);
  return true;
}

}  // namespace ldq
