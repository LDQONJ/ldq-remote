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

struct CursorVisibleBounds {
  uint16_t width = 1;
  uint16_t height = 1;
};

inline CursorVisibleBounds measureCursorVisibleBounds(
    const uint8_t* rgba,
    uint16_t srcW,
    uint16_t srcH,
    uint8_t alphaThreshold = 32) {
  const uint16_t w = std::max<uint16_t>(1, srcW);
  const uint16_t h = std::max<uint16_t>(1, srcH);
  if (!rgba || srcW == 0 || srcH == 0) {
    return {w, h};
  }
  int minX = w;
  int maxX = -1;
  int minY = h;
  int maxY = -1;
  int fallbackMinX = w;
  int fallbackMaxX = -1;
  int fallbackMinY = h;
  int fallbackMaxY = -1;
  for (int y = 0; y < static_cast<int>(srcH); ++y) {
    for (int x = 0; x < static_cast<int>(srcW); ++x) {
      const size_t idx = (static_cast<size_t>(y) * srcW + x) * 4U;
      const uint8_t a = rgba[idx + 3U];
      if (a >= alphaThreshold) {
        minX = (std::min)(minX, x);
        maxX = (std::max)(maxX, x);
        minY = (std::min)(minY, y);
        maxY = (std::max)(maxY, y);
      } else if (a > 0) {
        fallbackMinX = (std::min)(fallbackMinX, x);
        fallbackMaxX = (std::max)(fallbackMaxX, x);
        fallbackMinY = (std::min)(fallbackMinY, y);
        fallbackMaxY = (std::max)(fallbackMaxY, y);
      }
    }
  }
  if (maxX >= minX && maxY >= minY) {
    return {static_cast<uint16_t>(maxX - minX + 1), static_cast<uint16_t>(maxY - minY + 1)};
  }
  if (fallbackMaxX >= fallbackMinX && fallbackMaxY >= fallbackMinY) {
    return {static_cast<uint16_t>(fallbackMaxX - fallbackMinX + 1),
            static_cast<uint16_t>(fallbackMaxY - fallbackMinY + 1)};
  }
  return {w, h};
}

inline std::pair<uint32_t, std::wstring> queryLocalCursorSettings() {
  uint32_t baseSize = 32;
  std::wstring arrowPath;
  HMODULE adv = ::LoadLibraryW(L"advapi32.dll");
  if (!adv) return {baseSize, arrowPath};
  using RegOpenKeyExWFn = LONG(WINAPI*)(HKEY, LPCWSTR, DWORD, REGSAM, PHKEY);
  using RegQueryValueExWFn = LONG(WINAPI*)(HKEY, LPCWSTR, LPDWORD, LPDWORD, LPBYTE, LPDWORD);
  using RegCloseKeyFn = LONG(WINAPI*)(HKEY);
  auto openFn = reinterpret_cast<RegOpenKeyExWFn>(::GetProcAddress(adv, "RegOpenKeyExW"));
  auto queryFn = reinterpret_cast<RegQueryValueExWFn>(::GetProcAddress(adv, "RegQueryValueExW"));
  auto closeFn = reinterpret_cast<RegCloseKeyFn>(::GetProcAddress(adv, "RegCloseKey"));
  if (openFn && queryFn && closeFn) {
    HKEY key = nullptr;
    if (openFn(HKEY_CURRENT_USER, L"Control Panel\\Cursors", 0, KEY_QUERY_VALUE, &key) == ERROR_SUCCESS && key) {
      DWORD val = 32;
      DWORD type = 0;
      DWORD size = sizeof(val);
      if (queryFn(key, L"CursorBaseSize", nullptr, &type, reinterpret_cast<LPBYTE>(&val), &size) == ERROR_SUCCESS &&
          type == REG_DWORD && size >= sizeof(DWORD) && val > 0) {
        baseSize = std::clamp<uint32_t>(val, 16U, 256U);
      }

      wchar_t rawPath[MAX_PATH * 2]{};
      DWORD pathType = 0;
      DWORD pathBytes = sizeof(rawPath) - sizeof(wchar_t);
      if (queryFn(key, L"Arrow", nullptr, &pathType, reinterpret_cast<LPBYTE>(rawPath), &pathBytes) == ERROR_SUCCESS &&
          (pathType == REG_SZ || pathType == REG_EXPAND_SZ) && rawPath[0] != L'\0') {
        wchar_t expanded[MAX_PATH * 2]{};
        const DWORD n = ::ExpandEnvironmentStringsW(rawPath, expanded, static_cast<DWORD>(std::size(expanded)));
        arrowPath.assign((n > 0 && n < std::size(expanded)) ? expanded : rawPath);
      }
      closeFn(key);
    }
  }
  ::FreeLibrary(adv);
  return {baseSize, arrowPath};
}

inline uint32_t queryLocalCursorBaseSize() {
  return queryLocalCursorSettings().first;
}

inline uint16_t measureHcursorVisibleHeight(HCURSOR hc, uint8_t alphaThreshold = 32) {
  if (!hc) return 0;
  ICONINFO ii{};
  if (!::GetIconInfo(hc, &ii)) return 0;
  struct Guard {
    ICONINFO* p;
    ~Guard() {
      if (p->hbmColor) ::DeleteObject(p->hbmColor);
      if (p->hbmMask) ::DeleteObject(p->hbmMask);
    }
  } guard{&ii};

  HDC dc = ::GetDC(nullptr);
  if (!dc) return 0;
  struct DcGuard {
    HDC h;
    ~DcGuard() { if (h) ::ReleaseDC(nullptr, h); }
  } dcGuard{dc};

  BITMAP bm{};
  if (ii.hbmColor && ::GetObject(ii.hbmColor, sizeof(bm), &bm) > 0 && bm.bmWidth > 0 && bm.bmHeight > 0 &&
      bm.bmWidth <= 256 && bm.bmHeight <= 256) {
    const int w = bm.bmWidth;
    const int h = bm.bmHeight;
    BITMAPINFO bi{};
    bi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bi.bmiHeader.biWidth = w;
    bi.bmiHeader.biHeight = -h;
    bi.bmiHeader.biPlanes = 1;
    bi.bmiHeader.biBitCount = 32;
    bi.bmiHeader.biCompression = BI_RGB;
    std::vector<uint8_t> buf(static_cast<size_t>(w) * h * 4U);
    if (::GetDIBits(dc, ii.hbmColor, 0, static_cast<UINT>(h), buf.data(), &bi, DIB_RGB_COLORS) > 0) {
      bool hasAlpha = false;
      for (size_t i = 3; i < buf.size(); i += 4U) {
        if (buf[i] != 0) {
          hasAlpha = true;
          break;
        }
      }
      if (hasAlpha) {
        return measureCursorVisibleBounds(buf.data(), static_cast<uint16_t>(w), static_cast<uint16_t>(h), alphaThreshold).height;
      }
      // 32bpp color bitmap with 0 alpha relies on 1bpp hbmMask transparency (mask pixel == 0 is visible).
      if (ii.hbmMask) {
        std::vector<uint8_t> maskBuf(static_cast<size_t>(w) * h * 4U);
        if (::GetDIBits(dc, ii.hbmMask, 0, static_cast<UINT>(h), maskBuf.data(), &bi, DIB_RGB_COLORS) > 0) {
          int minY = h, maxY = -1;
          for (int y = 0; y < h; ++y) {
            for (int x = 0; x < w; ++x) {
              const size_t off = (static_cast<size_t>(y) * w + x) * 4U;
              if (maskBuf[off] == 0 && maskBuf[off + 1] == 0 && maskBuf[off + 2] == 0) {
                minY = (std::min)(minY, y);
                maxY = (std::max)(maxY, y);
              }
            }
          }
          if (maxY >= minY) return static_cast<uint16_t>(maxY - minY + 1);
        }
      }
    }
  }

  if (ii.hbmMask && ::GetObject(ii.hbmMask, sizeof(bm), &bm) > 0 && bm.bmWidth > 0 && bm.bmWidth <= 256 &&
      bm.bmHeight >= 2 && (bm.bmHeight % 2) == 0 && (bm.bmHeight / 2) <= 256) {
    const int w = bm.bmWidth;
    const int h = bm.bmHeight / 2;
    BITMAPINFO bi{};
    bi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bi.bmiHeader.biWidth = w;
    bi.bmiHeader.biHeight = -bm.bmHeight;
    bi.bmiHeader.biPlanes = 1;
    bi.bmiHeader.biBitCount = 32;
    bi.bmiHeader.biCompression = BI_RGB;
    std::vector<uint8_t> maskBuf(static_cast<size_t>(w) * bm.bmHeight * 4U);
    if (::GetDIBits(dc, ii.hbmMask, 0, static_cast<UINT>(bm.bmHeight), maskBuf.data(), &bi, DIB_RGB_COLORS) > 0) {
      int minY = h, maxY = -1;
      for (int y = 0; y < h; ++y) {
        for (int x = 0; x < w; ++x) {
          const size_t andOff = (static_cast<size_t>(y) * w + x) * 4U;
          const size_t xorOff = (static_cast<size_t>(y + h) * w + x) * 4U;
          const bool andBit = (maskBuf[andOff] != 0 || maskBuf[andOff + 1] != 0 || maskBuf[andOff + 2] != 0);
          const bool xorBit = (maskBuf[xorOff] != 0 || maskBuf[xorOff + 1] != 0 || maskBuf[xorOff + 2] != 0);
          if (!andBit || xorBit) {
            minY = (std::min)(minY, y);
            maxY = (std::max)(maxY, y);
          }
        }
      }
      if (maxY >= minY) return static_cast<uint16_t>(maxY - minY + 1);
    }
  }
  return 0;
}

inline uint16_t measureLocalArrowVisibleHeightPx(UINT localDpi, int localSmCursor, uint32_t localCursorBaseSize = 0) {
  const auto settings = queryLocalCursorSettings();
  const uint32_t clampedBase = std::clamp<uint32_t>(
      localCursorBaseSize == 0 ? settings.first : localCursorBaseSize, 16U, 256U);
  const int effSm = (localSmCursor > 0)
                        ? localSmCursor
                        : static_cast<int>(std::lround(32.0 * static_cast<double>(std::max<UINT>(96, localDpi)) / 96.0));
  const int targetCanvasPx = std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(effSm) * static_cast<double>(clampedBase) / 32.0)),
      16,
      256);
  if (!settings.second.empty()) {
    HCURSOR hc = reinterpret_cast<HCURSOR>(::LoadImageW(
        nullptr, settings.second.c_str(), IMAGE_CURSOR, targetCanvasPx, targetCanvasPx, LR_LOADFROMFILE));
    if (hc) {
      const uint16_t visH = measureHcursorVisibleHeight(hc, 32);
      ::DestroyCursor(hc);
      if (visH > 0) {
        return visH;
      }
    }
  }
  return static_cast<uint16_t>(
      std::clamp<long>(std::lround(18.5 * static_cast<double>(targetCanvasPx) / 32.0), 8L, 256L));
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
    int localSmCursor,
    uint16_t visW = 0,
    uint16_t visH = 0,
    uint32_t localCursorBaseSize = 32,
    uint16_t remoteRefArrowHeightPx = 0,
    uint16_t localRefArrowHeightPx = 0) {
  NormalizedCursorLayout out{};
  const uint16_t w = std::max<uint16_t>(1, srcW);
  const uint16_t h = std::max<uint16_t>(1, srcH);
  const uint16_t hx = std::min<uint16_t>(srcHotX, static_cast<uint16_t>(w - 1));
  const uint16_t hy = std::min<uint16_t>(srcHotY, static_cast<uint16_t>(h - 1));
  const uint16_t effVisW = (visW > 0) ? std::min<uint16_t>(visW, w) : w;
  const uint16_t effVisH = (visH > 0) ? std::min<uint16_t>(visH, h) : h;

  const double localDpiScale = static_cast<double>(std::max<UINT>(96, localDpi)) / 96.0;
  const uint32_t clampedBase = std::clamp<uint32_t>(localCursorBaseSize == 0 ? 32U : localCursorBaseSize, 16U, 256U);
  const int effSmCursor = (localSmCursor > 0)
                              ? localSmCursor
                              : static_cast<int>(std::lround(32.0 * localDpiScale));
  const int targetCanvasPx = std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(effSmCursor) * static_cast<double>(clampedBase) / 32.0)),
      16,
      256);
  const double userCursorScale = std::clamp(static_cast<double>(clampedBase) / 32.0, 1.0, 4.0);
  const double localScale = (static_cast<double>(effSmCursor) / 32.0) * userCursorScale;

  double dstW = static_cast<double>(w);
  double dstH = static_cast<double>(h);
  if (remoteRefArrowHeightPx > 0) {
    // Anchor all sprites to the client's real on-screen arrow glyph height so cross-DPI,
    // cross-pointer-size, and Win<->Mac transitions keep identical perceived physical cursor size.
    const double effLocalArrowVis = (localRefArrowHeightPx > 0)
                                        ? static_cast<double>(localRefArrowHeightPx)
                                        : (18.5 * static_cast<double>(targetCanvasPx) / 32.0);
    double ratio = effLocalArrowVis / static_cast<double>(remoteRefArrowHeightPx);
    if (std::abs(ratio - 1.0) < 0.06) {
      ratio = 1.0;
    }
    ratio = std::clamp(ratio, 0.2, 6.0);
    dstW *= ratio;
    dstH *= ratio;
  } else {
    const double remoteScale = (remoteScalePercent >= 100 && remoteScalePercent <= 300)
                                   ? (static_cast<double>(remoteScalePercent) / 100.0)
                                   : 1.0;
    double ratio = (remoteScalePercent > 0) ? (localScale / remoteScale) : localScale;
    if (std::abs(ratio - 1.0) < 0.08) {
      ratio = 1.0;
    }
    ratio = std::clamp(ratio, 0.5, 4.0);

    dstW *= ratio;
    dstH *= ratio;
    const double dstVisW = static_cast<double>(effVisW) * ratio;
    const double dstVisH = static_cast<double>(effVisH) * ratio;

    // Fallback cap when older streamer omits cursor reference height.
    const int effectiveMetric = std::max<int>(localSmCursor, targetCanvasPx);
    const int maxDim = std::clamp(effectiveMetric, 32, 256);
    const double maxScaledVis = std::max(dstVisW, dstVisH);
    if (maxScaledVis > static_cast<double>(maxDim)) {
      const double capRatio = static_cast<double>(maxDim) / maxScaledVis;
      dstW *= capRatio;
      dstH *= capRatio;
    }
  }
  const double maxCanvas = std::max(dstW, dstH);
  if (maxCanvas > 256.0) {
    const double canvasCap = 256.0 / maxCanvas;
    dstW *= canvasCap;
    dstH *= canvasCap;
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
      int localSmCursor,
      uint32_t localCursorBaseSize = 32,
      uint16_t remoteRefArrowHeightPx = 0,
      uint16_t localRefArrowHeightPx = 0) {
    if (!rgba || srcW == 0 || srcH == 0) return nullptr;

    const CursorVisibleBounds vis = measureCursorVisibleBounds(rgba, srcW, srcH);
    NormalizedCursorLayout layout = computeNormalizedCursorLayout(
        srcW,
        srcH,
        srcHotX,
        srcHotY,
        remoteScalePercent,
        localDpi,
        localSmCursor,
        vis.width,
        vis.height,
        localCursorBaseSize,
        remoteRefArrowHeightPx,
        localRefArrowHeightPx);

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
