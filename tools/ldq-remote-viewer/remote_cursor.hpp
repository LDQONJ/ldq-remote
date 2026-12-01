#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <windows.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <list>
#include <unordered_map>
#include <vector>

#ifndef CURSOR_CREATION_SCALING_NONE
#define CURSOR_CREATION_SCALING_NONE 1
#endif

namespace ldq_viewer {

struct NormalizedCursorLayout {
  uint16_t width = 1;
  uint16_t height = 1;
  uint16_t hotX = 0;
  uint16_t hotY = 0;
};

inline uint64_t computeCursorRgbaCacheKey(
    const std::vector<uint8_t>& rgba,
    uint16_t w,
    uint16_t h,
    uint16_t hotX,
    uint16_t hotY) {
  uint64_t h64 = 14695981039346656037ULL;
  auto mixU16 = [&](uint16_t v) {
    h64 ^= static_cast<uint8_t>(v & 0xFF);
    h64 *= 1099511628211ULL;
    h64 ^= static_cast<uint8_t>((v >> 8) & 0xFF);
    h64 *= 1099511628211ULL;
  };
  mixU16(w);
  mixU16(h);
  mixU16(hotX);
  mixU16(hotY);
  for (uint8_t b : rgba) {
    h64 ^= b;
    h64 *= 1099511628211ULL;
  }
  return (h64 == 0) ? 1ULL : h64;
}

inline UINT queryWindowDpiOrDefault(HWND hwnd) {
  HMODULE u32 = ::GetModuleHandleW(L"user32.dll");
  using GetDpiForWindowFn = UINT(WINAPI*)(HWND);
  if (u32 && hwnd) {
    auto pGetDpi = reinterpret_cast<GetDpiForWindowFn>(::GetProcAddress(u32, "GetDpiForWindow"));
    if (pGetDpi) {
      UINT dpi = pGetDpi(hwnd);
      if (dpi >= 96) return dpi;
    }
  }
  return 96;
}

inline int queryLocalCursorMetricForWindow(HWND hwnd) {
  HMODULE u32 = ::GetModuleHandleW(L"user32.dll");
  using GetSysMetricsForDpiFn = int(WINAPI*)(int, UINT);
  UINT dpi = queryWindowDpiOrDefault(hwnd);
  if (u32) {
    auto pSysForDpi = reinterpret_cast<GetSysMetricsForDpiFn>(::GetProcAddress(u32, "GetSystemMetricsForDpi"));
    if (pSysForDpi) {
      int cx = pSysForDpi(SM_CXCURSOR, dpi);
      if (cx > 0) return std::clamp(cx, 16, 256);
    }
  }
  return std::clamp(::GetSystemMetrics(SM_CXCURSOR), 16, 256);
}

inline NormalizedCursorLayout computeNormalizedCursorLayout(
    uint16_t srcW,
    uint16_t srcH,
    uint16_t srcHotX,
    uint16_t srcHotY,
    uint32_t remoteScalePercent,
    UINT localDpi,
    int localSmCursor) {
  NormalizedCursorLayout out{};
  const uint16_t w = std::max<uint16_t>(1, srcW);
  const uint16_t h = std::max<uint16_t>(1, srcH);
  const uint16_t hx = std::min<uint16_t>(srcHotX, static_cast<uint16_t>(w - 1));
  const uint16_t hy = std::min<uint16_t>(srcHotY, static_cast<uint16_t>(h - 1));

  const double localScale = static_cast<double>(std::max<UINT>(96, localDpi)) / 96.0;
  const double remoteScale = (remoteScalePercent >= 100 && remoteScalePercent <= 300)
                                 ? (static_cast<double>(remoteScalePercent) / 100.0)
                                 : 1.0;

  double ratio = (remoteScalePercent > 0) ? (localScale / remoteScale) : 1.0;
  if (std::abs(ratio - 1.0) < 0.08) {
    ratio = 1.0;
  }
  ratio = std::clamp(ratio, 0.5, 2.0);

  double dstW = static_cast<double>(w) * ratio;
  double dstH = static_cast<double>(h) * ratio;

  // Cap oversized host sprites (e.g. host Ease-of-Access 105x103 at 150%) to the client's
  // native DPI cursor metric so remote cursors match local OS / RDP cursor proportions.
  const int maxDim = std::clamp(localSmCursor, 32, 128);
  const double maxScaled = std::max(dstW, dstH);
  if (maxScaled > static_cast<double>(maxDim)) {
    const double capRatio = static_cast<double>(maxDim) / maxScaled;
    dstW *= capRatio;
    dstH *= capRatio;
  }

  const uint16_t finalW = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(dstW)), 1, 256));
  const uint16_t finalH = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(dstH)), 1, 256));

  out.width = finalW;
  out.height = finalH;
  out.hotX = static_cast<uint16_t>(std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(hx) * finalW / static_cast<double>(w))),
      0,
      finalW - 1));
  out.hotY = static_cast<uint16_t>(std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(hy) * finalH / static_cast<double>(h))),
      0,
      finalH - 1));
  return out;
}

// Converts straight RGBA8 to premultiplied BGRA8 (CreateIconIndirect DIB layout),
// resampling in premultiplied color space when dimensions differ to avoid dark edge halos.
inline void convertOrScaleRgbaToPremultipliedBgra(
    const uint8_t* srcRgba,
    uint16_t srcW,
    uint16_t srcH,
    uint16_t dstW,
    uint16_t dstH,
    std::vector<uint8_t>& outBgraPremul) {
  if (!srcRgba || srcW == 0 || srcH == 0 || dstW == 0 || dstH == 0) {
    outBgraPremul.clear();
    return;
  }
  outBgraPremul.resize(static_cast<size_t>(dstW) * dstH * 4);

  auto premulByte = [](uint8_t c, uint8_t a) -> uint8_t {
    return static_cast<uint8_t>((static_cast<uint32_t>(c) * a + 127U) / 255U);
  };

  if (srcW == dstW && srcH == dstH) {
    const size_t total = static_cast<size_t>(srcW) * srcH;
    for (size_t i = 0; i < total; ++i) {
      const uint8_t r = srcRgba[i * 4 + 0];
      const uint8_t g = srcRgba[i * 4 + 1];
      const uint8_t b = srcRgba[i * 4 + 2];
      const uint8_t a = srcRgba[i * 4 + 3];
      outBgraPremul[i * 4 + 0] = premulByte(b, a);
      outBgraPremul[i * 4 + 1] = premulByte(g, a);
      outBgraPremul[i * 4 + 2] = premulByte(r, a);
      outBgraPremul[i * 4 + 3] = a;
    }
    return;
  }

  std::vector<float> srcPremul(static_cast<size_t>(srcW) * srcH * 4);
  for (size_t i = 0; i < static_cast<size_t>(srcW) * srcH; ++i) {
    const float a = static_cast<float>(srcRgba[i * 4 + 3]) / 255.0f;
    srcPremul[i * 4 + 0] = static_cast<float>(srcRgba[i * 4 + 0]) * a;
    srcPremul[i * 4 + 1] = static_cast<float>(srcRgba[i * 4 + 1]) * a;
    srcPremul[i * 4 + 2] = static_cast<float>(srcRgba[i * 4 + 2]) * a;
    srcPremul[i * 4 + 3] = static_cast<float>(srcRgba[i * 4 + 3]);
  }

  auto clampByte = [](float v) -> uint8_t {
    return static_cast<uint8_t>(std::clamp<int>(static_cast<int>(std::lround(v)), 0, 255));
  };

  for (uint16_t y = 0; y < dstH; ++y) {
    const float sy = (static_cast<float>(y) + 0.5f) * static_cast<float>(srcH) / static_cast<float>(dstH) - 0.5f;
    const int y0 = std::clamp(static_cast<int>(std::floor(sy)), 0, static_cast<int>(srcH) - 1);
    const int y1 = std::clamp(y0 + 1, 0, static_cast<int>(srcH) - 1);
    const float wy = std::clamp(sy - static_cast<float>(y0), 0.0f, 1.0f);

    for (uint16_t x = 0; x < dstW; ++x) {
      const float sx = (static_cast<float>(x) + 0.5f) * static_cast<float>(srcW) / static_cast<float>(dstW) - 0.5f;
      const int x0 = std::clamp(static_cast<int>(std::floor(sx)), 0, static_cast<int>(srcW) - 1);
      const int x1 = std::clamp(x0 + 1, 0, static_cast<int>(srcW) - 1);
      const float wx = std::clamp(sx - static_cast<float>(x0), 0.0f, 1.0f);

      const size_t i00 = (static_cast<size_t>(y0) * srcW + x0) * 4;
      const size_t i10 = (static_cast<size_t>(y0) * srcW + x1) * 4;
      const size_t i01 = (static_cast<size_t>(y1) * srcW + x0) * 4;
      const size_t i11 = (static_cast<size_t>(y1) * srcW + x1) * 4;

      const float w00 = (1.0f - wx) * (1.0f - wy);
      const float w10 = wx * (1.0f - wy);
      const float w01 = (1.0f - wx) * wy;
      const float w11 = wx * wy;

      const float r = srcPremul[i00 + 0] * w00 + srcPremul[i10 + 0] * w10 + srcPremul[i01 + 0] * w01 + srcPremul[i11 + 0] * w11;
      const float g = srcPremul[i00 + 1] * w00 + srcPremul[i10 + 1] * w10 + srcPremul[i01 + 1] * w01 + srcPremul[i11 + 1] * w11;
      const float b = srcPremul[i00 + 2] * w00 + srcPremul[i10 + 2] * w10 + srcPremul[i01 + 2] * w01 + srcPremul[i11 + 2] * w11;
      const float a = srcPremul[i00 + 3] * w00 + srcPremul[i10 + 3] * w10 + srcPremul[i01 + 3] * w01 + srcPremul[i11 + 3] * w11;

      const uint8_t ab = clampByte(a);
      const size_t di = (static_cast<size_t>(y) * dstW + x) * 4;
      outBgraPremul[di + 0] = std::min(ab, clampByte(b));
      outBgraPremul[di + 1] = std::min(ab, clampByte(g));
      outBgraPremul[di + 2] = std::min(ab, clampByte(r));
      outBgraPremul[di + 3] = ab;
    }
  }
}

class ScopedCursorCreationNoScale {
 public:
  ScopedCursorCreationNoScale() {
    HMODULE u32 = ::GetModuleHandleW(L"user32.dll");
    if (!u32) return;
    pfn_ = reinterpret_cast<SetScalingFn>(::GetProcAddress(u32, "SetThreadCursorCreationScaling"));
    if (pfn_) {
      prev_ = pfn_(CURSOR_CREATION_SCALING_NONE);
    }
  }
  ~ScopedCursorCreationNoScale() {
    if (pfn_ && prev_ != 0) {
      pfn_(prev_);
    }
  }
  ScopedCursorCreationNoScale(const ScopedCursorCreationNoScale&) = delete;
  ScopedCursorCreationNoScale& operator=(const ScopedCursorCreationNoScale&) = delete;

 private:
  using SetScalingFn = UINT(WINAPI*)(UINT);
  SetScalingFn pfn_ = nullptr;
  UINT prev_ = 0;
};

inline HCURSOR createAlphaHcursorFromBgraPremul(
    const uint8_t* bgraPremul,
    uint16_t width,
    uint16_t height,
    uint16_t hotX,
    uint16_t hotY,
    bool forceFullAndMask = false) {
  if (!bgraPremul || width == 0 || height == 0 || width > 256 || height > 256) {
    return nullptr;
  }

  // Prevent Windows 11 DWM from multiplying an already DPI-scaled bitmap by display DPI again.
  ScopedCursorCreationNoScale noScaleGuard;

  BITMAPV5HEADER bi{};
  bi.bV5Size = sizeof(BITMAPV5HEADER);
  bi.bV5Width = static_cast<LONG>(width);
  bi.bV5Height = -static_cast<LONG>(height);
  bi.bV5Planes = 1;
  bi.bV5BitCount = 32;
  bi.bV5Compression = BI_BITFIELDS;
  bi.bV5RedMask = 0x00FF0000;
  bi.bV5GreenMask = 0x0000FF00;
  bi.bV5BlueMask = 0x000000FF;
  bi.bV5AlphaMask = 0xFF000000;

  void* bits = nullptr;
  HDC hdc = ::GetDC(nullptr);
  HBITMAP hbmColor = ::CreateDIBSection(
      hdc,
      reinterpret_cast<const BITMAPINFO*>(&bi),
      DIB_RGB_COLORS,
      &bits,
      nullptr,
      0);
  if (hdc) {
    ::ReleaseDC(nullptr, hdc);
  }
  if (!hbmColor || !bits) {
    if (hbmColor) ::DeleteObject(hbmColor);
    return nullptr;
  }

  std::memcpy(bits, bgraPremul, static_cast<size_t>(width) * height * 4);

  const size_t maskStride = ((static_cast<size_t>(width) + 15) / 16) * 2;
  std::vector<uint8_t> maskBits(maskStride * height, forceFullAndMask ? 0xFF : 0x00);
  HBITMAP hbmMask = ::CreateBitmap(width, height, 1, 1, maskBits.data());
  if (!hbmMask) {
    ::DeleteObject(hbmColor);
    return nullptr;
  }

  ICONINFO ii{};
  ii.fIcon = FALSE;
  ii.xHotspot = std::min<DWORD>(hotX, width - 1);
  ii.yHotspot = std::min<DWORD>(hotY, height - 1);
  ii.hbmMask = hbmMask;
  ii.hbmColor = hbmColor;

  HCURSOR hc = ::CreateIconIndirect(&ii);
  ::DeleteObject(hbmColor);
  ::DeleteObject(hbmMask);
  return hc;
}

inline HCURSOR createTransparentBlankCursor() {
  static constexpr uint16_t kBlankSize = 16;
  std::vector<uint8_t> zeros(static_cast<size_t>(kBlankSize) * kBlankSize * 4, 0);
  return createAlphaHcursorFromBgraPremul(zeros.data(), kBlankSize, kBlankSize, 0, 0, true);
}

class UiRemoteCursorCache {
 public:
  ~UiRemoteCursorCache() { clear(); }

  void clear() {
    for (auto& kv : map_) {
      if (kv.second) {
        ::DestroyIcon(kv.second);
      }
    }
    map_.clear();
    lru_.clear();
  }

  HCURSOR getOrCreate(
      uint64_t shapeKey,
      const uint8_t* rgba,
      uint16_t srcW,
      uint16_t srcH,
      uint16_t srcHotX,
      uint16_t srcHotY,
      uint32_t remoteScalePercent,
      UINT localDpi,
      int localSmCursor) {
    if (!rgba || srcW == 0 || srcH == 0) return nullptr;

    NormalizedCursorLayout layout = computeNormalizedCursorLayout(
        srcW, srcH, srcHotX, srcHotY, remoteScalePercent, localDpi, localSmCursor);

    const uint64_t fullKey = combineKey(shapeKey, layout.width, layout.height, layout.hotX, layout.hotY);
    auto it = map_.find(fullKey);
    if (it != map_.end()) {
      lru_.remove(fullKey);
      lru_.push_front(fullKey);
      return it->second;
    }

    std::vector<uint8_t> premulBgra;
    convertOrScaleRgbaToPremultipliedBgra(rgba, srcW, srcH, layout.width, layout.height, premulBgra);
    HCURSOR hc = createAlphaHcursorFromBgraPremul(
        premulBgra.data(), layout.width, layout.height, layout.hotX, layout.hotY, false);
    if (!hc) return nullptr;

    if (map_.size() >= kMaxEntries && !lru_.empty()) {
      uint64_t victim = lru_.back();
      lru_.pop_back();
      auto vit = map_.find(victim);
      if (vit != map_.end()) {
        if (vit->second) ::DestroyIcon(vit->second);
        map_.erase(vit);
      }
    }
    lru_.push_front(fullKey);
    map_[fullKey] = hc;
    return hc;
  }

 private:
  static constexpr size_t kMaxEntries = 32;

  static uint64_t combineKey(uint64_t shapeKey, uint16_t w, uint16_t h, uint16_t hx, uint16_t hy) {
    uint64_t x = shapeKey ^ (static_cast<uint64_t>(w) << 48) ^ (static_cast<uint64_t>(h) << 32) ^
                 (static_cast<uint64_t>(hx) << 16) ^ static_cast<uint64_t>(hy);
    x ^= x >> 33;
    x *= 0xff51afd7ed558ccdULL;
    x ^= x >> 33;
    return x;
  }

  std::unordered_map<uint64_t, HCURSOR> map_;
  std::list<uint64_t> lru_;
};

}  // namespace ldq_viewer
