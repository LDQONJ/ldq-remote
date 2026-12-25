#pragma once

#include <cairo.h>
#include <gdk/gdk.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <list>
#include <unordered_map>
#include <vector>

namespace ldq_viewer {

struct NormalizedCursorLayout {
  uint16_t width = 1;
  uint16_t height = 1;
  uint16_t hotX = 0;
  uint16_t hotY = 0;
};

struct AlignedCursorSurfaceSpec {
  int intScale = 1;
  int surfaceWidth = 1;
  int surfaceHeight = 1;
  int padLeft = 0;
  int padTop = 0;
  int hotXLog = 0;
  int hotYLog = 0;
};

// Aligns a normalized cursor layout to GTK3 Wayland/X11 HiDPI surface invariants:
// 1. GTK3 Wayland (_gdk_wayland_display_get_cursor_for_surface) requires surface pixel
//    dimensions to be exact integer multiples of device_scale. When an odd dimension (e.g.
//    63x63 at scale=2) is passed, GTK drops buffer_scale from N to 1 while still multiplying
//    hotspot by the original device_scale=N and downscaling the glyph into the top-left 1/N
//    quadrant, causing non-(0,0) hotspot cursors (like I-beam) to teleport up-left.
// 2. Both GTK3 Wayland and X11 truncate double hotspot coordinates to integer logical pixels
//    before multiplying by scale. Padding top/left by [0..scale-1] transparent pixels aligns
//    (hotX + padLeft, hotY + padTop) to exact multiples of scale with zero truncation drift.
inline AlignedCursorSurfaceSpec computeAlignedCursorSurfaceSpec(
    uint16_t layoutW,
    uint16_t layoutH,
    uint16_t layoutHotX,
    uint16_t layoutHotY,
    double localScaleFactor) {
  AlignedCursorSurfaceSpec spec{};
  const int scale = std::clamp(static_cast<int>(std::lround(localScaleFactor)), 1, 4);
  const int w = std::max<int>(1, layoutW);
  const int h = std::max<int>(1, layoutH);
  const int hx = std::clamp<int>(layoutHotX, 0, w - 1);
  const int hy = std::clamp<int>(layoutHotY, 0, h - 1);

  int padLeft = (scale - (hx % scale)) % scale;
  int padTop = (scale - (hy % scale)) % scale;
  if (w + padLeft > 256) padLeft = 0;
  if (h + padTop > 256) padTop = 0;

  int surfW = ((w + padLeft + scale - 1) / scale) * scale;
  int surfH = ((h + padTop + scale - 1) / scale) * scale;
  if (surfW > 256) surfW = (256 / scale) * scale;
  if (surfH > 256) surfH = (256 / scale) * scale;
  surfW = std::max(scale, surfW);
  surfH = std::max(scale, surfH);

  const int maxHotLogX = std::max(0, surfW / scale - 1);
  const int maxHotLogY = std::max(0, surfH / scale - 1);
  spec.intScale = scale;
  spec.padLeft = padLeft;
  spec.padTop = padTop;
  spec.surfaceWidth = surfW;
  spec.surfaceHeight = surfH;
  spec.hotXLog = std::clamp(
      static_cast<int>(std::lround(static_cast<double>(hx + padLeft) / static_cast<double>(scale))),
      0,
      maxHotLogX);
  spec.hotYLog = std::clamp(
      static_cast<int>(std::lround(static_cast<double>(hy + padTop) / static_cast<double>(scale))),
      0,
      maxHotLogY);
  return spec;
}

struct CursorVisibleBounds {
  uint16_t width = 1;
  uint16_t height = 1;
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

inline CursorVisibleBounds measureCursorVisibleBounds(
    const uint8_t* rgba,
    uint16_t srcW,
    uint16_t srcH,
    uint8_t alphaThreshold = 32) {
  const uint16_t w = std::max<uint16_t>(1, srcW);
  const uint16_t h = std::max<uint16_t>(1, srcH);
  if (!rgba || srcW == 0 || srcH == 0) return {w, h};
  int minX = w, maxX = -1, minY = h, maxY = -1;
  int fbMinX = w, fbMaxX = -1, fbMinY = h, fbMaxY = -1;
  for (int y = 0; y < static_cast<int>(srcH); ++y) {
    for (int x = 0; x < static_cast<int>(srcW); ++x) {
      const size_t idx = (static_cast<size_t>(y) * srcW + x) * 4U;
      const uint8_t a = rgba[idx + 3U];
      if (a >= alphaThreshold) {
        minX = std::min(minX, x);
        maxX = std::max(maxX, x);
        minY = std::min(minY, y);
        maxY = std::max(maxY, y);
      } else if (a > 0) {
        fbMinX = std::min(fbMinX, x);
        fbMaxX = std::max(fbMaxX, x);
        fbMinY = std::min(fbMinY, y);
        fbMaxY = std::max(fbMaxY, y);
      }
    }
  }
  if (maxX >= minX && maxY >= minY) {
    return {static_cast<uint16_t>(maxX - minX + 1), static_cast<uint16_t>(maxY - minY + 1)};
  }
  if (fbMaxX >= fbMinX && fbMaxY >= fbMinY) {
    return {static_cast<uint16_t>(fbMaxX - fbMinX + 1), static_cast<uint16_t>(fbMaxY - fbMinY + 1)};
  }
  return {w, h};
}

inline NormalizedCursorLayout computeNormalizedCursorLayout(
    uint16_t srcW,
    uint16_t srcH,
    uint16_t srcHotX,
    uint16_t srcHotY,
    uint32_t remoteScalePercent,
    double localScaleFactor,
    uint16_t visW = 0,
    uint16_t visH = 0,
    uint16_t remoteRefArrowHeightPx = 0,
    uint16_t localRefArrowHeightPx = 0) {
  NormalizedCursorLayout out{};
  const uint16_t w = std::max<uint16_t>(1, srcW);
  const uint16_t h = std::max<uint16_t>(1, srcH);
  const uint16_t hx = std::min<uint16_t>(srcHotX, static_cast<uint16_t>(w - 1));
  const uint16_t hy = std::min<uint16_t>(srcHotY, static_cast<uint16_t>(h - 1));
  const uint16_t effVisW = (visW > 0) ? std::min<uint16_t>(visW, w) : w;
  const uint16_t effVisH = (visH > 0) ? std::min<uint16_t>(visH, h) : h;

  const double localScale = std::clamp(localScaleFactor, 1.0, 4.0);
  const int targetCanvasPx = std::clamp(static_cast<int>(std::lround(32.0 * localScale)), 16, 256);

  double dstW = static_cast<double>(w);
  double dstH = static_cast<double>(h);
  if (remoteRefArrowHeightPx > 0) {
    const double effLocalArrowVis = (localRefArrowHeightPx > 0)
                                        ? static_cast<double>(localRefArrowHeightPx)
                                        : (18.5 * localScale);
    double ratio = effLocalArrowVis / static_cast<double>(remoteRefArrowHeightPx);
    if (std::abs(ratio - 1.0) < 0.06) ratio = 1.0;
    ratio = std::clamp(ratio, 0.2, 6.0);
    dstW *= ratio;
    dstH *= ratio;
  } else {
    const double remoteScale = (remoteScalePercent >= 100 && remoteScalePercent <= 300)
                                   ? (static_cast<double>(remoteScalePercent) / 100.0)
                                   : 1.0;
    double ratio = (remoteScalePercent > 0) ? (localScale / remoteScale) : localScale;
    if (std::abs(ratio - 1.0) < 0.08) ratio = 1.0;
    ratio = std::clamp(ratio, 0.5, 4.0);
    dstW *= ratio;
    dstH *= ratio;
    const double maxScaledVis = std::max(static_cast<double>(effVisW) * ratio, static_cast<double>(effVisH) * ratio);
    const int maxDim = std::clamp(targetCanvasPx, 32, 256);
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
      static_cast<int>(std::lround(static_cast<double>(hx) * finalW / static_cast<double>(w))), 0, finalW - 1));
  out.hotY = static_cast<uint16_t>(std::clamp<int>(
      static_cast<int>(std::lround(static_cast<double>(hy) * finalH / static_cast<double>(h))), 0, finalH - 1));
  return out;
}

// Straight RGBA8 -> premultiplied BGRA8 (Cairo ARGB32 on little-endian) with premultiplied bilinear resample.
inline void convertOrScaleRgbaToCairoArgb32(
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

inline uint16_t measureLocalDefaultArrowHeightPx(GdkDisplay* display, double widgetScale) {
  const double safeScale = std::clamp(widgetScale, 1.0, 4.0);
  if (display) {
    GdkCursor* defCur = gdk_cursor_new_from_name(display, "default");
    if (defCur) {
      gdouble hx = 0, hy = 0;
      cairo_surface_t* surf = gdk_cursor_get_surface(defCur, &hx, &hy);
      g_object_unref(defCur);
      if (surf) {
        if (cairo_surface_get_type(surf) == CAIRO_SURFACE_TYPE_IMAGE &&
            cairo_image_surface_get_format(surf) == CAIRO_FORMAT_ARGB32) {
          cairo_surface_flush(surf);
          const int w = cairo_image_surface_get_width(surf);
          const int h = cairo_image_surface_get_height(surf);
          const int stride = cairo_image_surface_get_stride(surf);
          const uint8_t* data = cairo_image_surface_get_data(surf);
          if (data && w > 0 && h > 0 && w <= 256 && h <= 256) {
            int minY = h, maxY = -1;
            for (int y = 0; y < h; ++y) {
              const uint8_t* row = data + static_cast<size_t>(y) * static_cast<size_t>(stride);
              for (int x = 0; x < w; ++x) {
                if (row[x * 4 + 3] >= 32) {
                  minY = std::min(minY, y);
                  maxY = std::max(maxY, y);
                }
              }
            }
            if (maxY >= minY) {
              double devX = 1.0, devY = 1.0;
              cairo_surface_get_device_scale(surf, &devX, &devY);
              if (devY <= 0.0) devY = 1.0;
              const double logicalVis = static_cast<double>(maxY - minY + 1) / devY;
              cairo_surface_destroy(surf);
              return static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(logicalVis * safeScale)), 8, 256));
            }
          }
        }
        cairo_surface_destroy(surf);
      }
    }
  }
  return static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(18.5 * safeScale)), 8, 256));
}

struct CachedCursorShape {
  uint16_t width = 0;
  uint16_t height = 0;
  uint16_t hotX = 0;
  uint16_t hotY = 0;
  std::vector<uint8_t> rgba;
};

class GtkRemoteCursorCache {
 public:
  ~GtkRemoteCursorCache() { clear(); }

  void clear() {
    for (auto& kv : cursors_) {
      if (kv.second) g_object_unref(kv.second);
    }
    cursors_.clear();
    lru_.clear();
  }

  void clearShapeStore() {
    shapes_.clear();
    shapeLru_.clear();
    latestSeq_ = -1;
  }

  void resetSeq() { latestSeq_ = -1; }
  int latestSeq() const { return latestSeq_; }
  void setLatestSeq(int seq) { latestSeq_ = seq; }

  void storeShape(uint32_t hash, uint16_t w, uint16_t h, uint16_t hotX, uint16_t hotY, const uint8_t* rgba, size_t len) {
    if (!rgba || len == 0 || w == 0 || h == 0) return;
    CachedCursorShape s{};
    s.width = w;
    s.height = h;
    s.hotX = hotX;
    s.hotY = hotY;
    s.rgba.assign(rgba, rgba + len);
    if (shapes_.find(hash) != shapes_.end()) {
      shapeLru_.remove(hash);
    } else if (shapes_.size() >= kMaxEntries && !shapeLru_.empty()) {
      uint32_t victim = shapeLru_.back();
      shapeLru_.pop_back();
      shapes_.erase(victim);
    }
    shapeLru_.push_front(hash);
    shapes_[hash] = std::move(s);
  }

  const CachedCursorShape* lookupShape(uint32_t hash) {
    auto it = shapes_.find(hash);
    if (it == shapes_.end()) return nullptr;
    shapeLru_.remove(hash);
    shapeLru_.push_front(hash);
    return &it->second;
  }

  GdkCursor* getOrCreateGdkCursor(
      GdkDisplay* display,
      const std::vector<uint8_t>& rgba,
      uint16_t srcW,
      uint16_t srcH,
      uint16_t srcHotX,
      uint16_t srcHotY,
      uint32_t remoteScalePercent,
      double localScaleFactor,
      uint16_t remoteRefArrowHeightPx,
      uint16_t localRefArrowHeightPx) {
    if (!display || rgba.empty() || srcW == 0 || srcH == 0) return nullptr;
    const double safeScale = std::clamp(localScaleFactor, 1.0, 4.0);
    const CursorVisibleBounds vis = measureCursorVisibleBounds(rgba.data(), srcW, srcH);
    const NormalizedCursorLayout layout = computeNormalizedCursorLayout(
        srcW, srcH, srcHotX, srcHotY,
        remoteScalePercent, safeScale,
        vis.width, vis.height,
        remoteRefArrowHeightPx, localRefArrowHeightPx);

    const uint64_t shapeKey = computeCursorRgbaCacheKey(rgba, srcW, srcH, srcHotX, srcHotY);
    const uint64_t fullKey = combineKey(shapeKey, layout.width, layout.height, layout.hotX, layout.hotY,
                                        static_cast<uint16_t>(std::lround(safeScale * 100.0)));
    auto it = cursors_.find(fullKey);
    if (it != cursors_.end()) {
      lru_.remove(fullKey);
      lru_.push_front(fullKey);
      return it->second;
    }

    std::vector<uint8_t> argb;
    convertOrScaleRgbaToCairoArgb32(rgba.data(), srcW, srcH, layout.width, layout.height, argb);
    if (argb.empty()) return nullptr;

    const AlignedCursorSurfaceSpec spec = computeAlignedCursorSurfaceSpec(
        layout.width, layout.height, layout.hotX, layout.hotY, safeScale);

    cairo_surface_t* surf = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, spec.surfaceWidth, spec.surfaceHeight);
    if (cairo_surface_status(surf) != CAIRO_STATUS_SUCCESS) {
      cairo_surface_destroy(surf);
      return nullptr;
    }
    const int stride = cairo_image_surface_get_stride(surf);
    uint8_t* dst = cairo_image_surface_get_data(surf);
    std::memset(dst, 0, static_cast<size_t>(stride) * static_cast<size_t>(spec.surfaceHeight));
    const int copyW = std::min<int>(layout.width, std::max(0, spec.surfaceWidth - spec.padLeft));
    const int copyH = std::min<int>(layout.height, std::max(0, spec.surfaceHeight - spec.padTop));
    const size_t srcRowBytes = static_cast<size_t>(layout.width) * 4U;
    const size_t copyRowBytes = static_cast<size_t>(copyW) * 4U;
    for (int y = 0; y < copyH; ++y) {
      std::memcpy(
          dst + static_cast<size_t>(y + spec.padTop) * static_cast<size_t>(stride) +
              static_cast<size_t>(spec.padLeft) * 4U,
          argb.data() + static_cast<size_t>(y) * srcRowBytes,
          copyRowBytes);
    }
    cairo_surface_mark_dirty(surf);
    cairo_surface_set_device_scale(surf, static_cast<double>(spec.intScale), static_cast<double>(spec.intScale));

    GdkCursor* cur = gdk_cursor_new_from_surface(
        display, surf, static_cast<gdouble>(spec.hotXLog), static_cast<gdouble>(spec.hotYLog));
    cairo_surface_destroy(surf);
    if (!cur) return nullptr;

    if (cursors_.size() >= kMaxEntries && !lru_.empty()) {
      uint64_t victim = lru_.back();
      lru_.pop_back();
      auto vit = cursors_.find(victim);
      if (vit != cursors_.end()) {
        if (vit->second) g_object_unref(vit->second);
        cursors_.erase(vit);
      }
    }
    lru_.push_front(fullKey);
    cursors_[fullKey] = cur;
    return cur;
  }

 private:
  static constexpr size_t kMaxEntries = 32;

  static uint64_t combineKey(uint64_t shapeKey, uint16_t w, uint16_t h, uint16_t hx, uint16_t hy, uint16_t sc100) {
    uint64_t x = shapeKey ^ (static_cast<uint64_t>(w) << 48) ^ (static_cast<uint64_t>(h) << 32) ^
                 (static_cast<uint64_t>(hx) << 16) ^ static_cast<uint64_t>(hy) ^ (static_cast<uint64_t>(sc100) << 5);
    x ^= x >> 33;
    x *= 0xff51afd7ed558ccdULL;
    x ^= x >> 33;
    return x;
  }

  std::unordered_map<uint64_t, GdkCursor*> cursors_;
  std::list<uint64_t> lru_;
  std::unordered_map<uint32_t, CachedCursorShape> shapes_;
  std::list<uint32_t> shapeLru_;
  int latestSeq_ = -1;
};

}  // namespace ldq_viewer
