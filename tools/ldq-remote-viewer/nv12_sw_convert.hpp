#pragma once

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <vector>

#include "stream_protocol.hpp"

#if defined(__ARM_NEON) || defined(__aarch64__) || defined(_M_ARM64)
#define LDQ_HAS_ARM_NEON 1
#include <arm_neon.h>
#elif defined(__SSE2__) || defined(_M_X64) || (defined(_M_IX86_FP) && _M_IX86_FP >= 2)
#define LDQ_HAS_X86_SSE2 1
#include <emmintrin.h>
#endif

namespace ldq_viewer::stream {

struct Nv12SwScaleScratch {
  uint32_t cachedSrcW = 0;
  uint32_t cachedDstW = 0;
  uint32_t cachedCropX = 0;
  std::vector<uint32_t> srcX;
  std::vector<uint32_t> srcUvX;
};

inline void computeSoftwareBackBufferSize(
    uint32_t clientW,
    uint32_t clientH,
    uint32_t visibleW,
    uint32_t visibleH,
    uint32_t streamW,
    uint32_t streamH,
    uint32_t& outW,
    uint32_t& outH,
    uint32_t bottomReservePx = 0) {
  const uint32_t cw = std::max<uint32_t>(1U, clientW);
  const uint32_t ch = std::max<uint32_t>(1U, clientH);
  outW = cw;
  outH = ch;
  if (visibleW == 0 || visibleH == 0) {
    return;
  }
  const uint32_t reserve = (ch > bottomReservePx + 1U) ? bottomReservePx : 0U;
  const uint32_t availH = std::max<uint32_t>(1U, ch - reserve);
  const int sw = static_cast<int>(streamW > 0 ? streamW : visibleW);
  const int sh = static_cast<int>(streamH > 0 ? streamH : visibleH);
  const AspectFitRect fit = computeAspectFitRect(static_cast<int>(cw), static_cast<int>(availH), sw, sh);
  if (fit.w > static_cast<int>(visibleW) && fit.h > static_cast<int>(visibleH)) {
    const double scale = std::min(
        static_cast<double>(visibleW) / static_cast<double>(fit.w),
        static_cast<double>(visibleH) / static_cast<double>(fit.h));
    const uint32_t rawW = static_cast<uint32_t>(std::max<long>(1L, std::lround(static_cast<double>(cw) * scale)));
    const uint32_t rawH = static_cast<uint32_t>(std::max<long>(1L, std::lround(static_cast<double>(ch) * scale)));
    const uint32_t loW = std::min<uint32_t>(visibleW, cw);
    const uint32_t loH = std::min<uint32_t>(visibleH, ch);
    outW = std::clamp<uint32_t>(rawW, loW, cw);
    outH = std::clamp<uint32_t>(rawH, loH, ch);
  }
}

inline uint8_t clampU8FromI32(int32_t v) {
  if (v <= 0) return 0;
  if (v >= 255) return 255;
  return static_cast<uint8_t>(v);
}

inline void bt709YuvPixelToBgra(uint8_t yRaw, uint8_t uRaw, uint8_t vRaw, uint8_t* dstBgra) {
  const int32_t yTerm = (static_cast<int32_t>(yRaw) - 16) * 75;
  const int32_t u = static_cast<int32_t>(uRaw) - 128;
  const int32_t v = static_cast<int32_t>(vRaw) - 128;
  const int32_t rUv = v * 115;
  const int32_t gUv = u * (-14) + v * (-34);
  const int32_t bUv = u * 135;
  dstBgra[0] = clampU8FromI32((yTerm + bUv + 32) >> 6);
  dstBgra[1] = clampU8FromI32((yTerm + gUv + 32) >> 6);
  dstBgra[2] = clampU8FromI32((yTerm + rUv + 32) >> 6);
  dstBgra[3] = 255;
}

inline void convertNv12ToBgraScalar(
    const uint8_t* yPlane,
    uint32_t yStride,
    const uint8_t* uvPlane,
    uint32_t uvStride,
    uint32_t cropX,
    uint32_t cropY,
    uint32_t srcW,
    uint32_t srcH,
    uint8_t* dstBgra,
    uint32_t dstStride,
    uint32_t dstW,
    uint32_t dstH,
    Nv12SwScaleScratch* scratch = nullptr) {
  if (!yPlane || !uvPlane || !dstBgra || srcW == 0 || srcH == 0 || dstW == 0 || dstH == 0) {
    return;
  }

  if (dstW == srcW && dstH == srcH) {
    for (uint32_t y = 0; y < dstH; ++y) {
      const uint32_t sy = cropY + y;
      const uint8_t* yRow = yPlane + static_cast<size_t>(sy) * yStride + cropX;
      const uint8_t* uvRow = uvPlane + static_cast<size_t>(sy >> 1) * uvStride;
      uint8_t* dRow = dstBgra + static_cast<size_t>(y) * dstStride;
      for (uint32_t x = 0; x < dstW; ++x) {
        const uint32_t uvOff = (cropX + x) & ~1U;
        bt709YuvPixelToBgra(yRow[x], uvRow[uvOff], uvRow[uvOff + 1], dRow + static_cast<size_t>(x) * 4);
      }
    }
    return;
  }

  thread_local Nv12SwScaleScratch tlsScratch;
  Nv12SwScaleScratch& sc = scratch ? *scratch : tlsScratch;
  if (sc.cachedSrcW != srcW || sc.cachedDstW != dstW || sc.cachedCropX != cropX ||
      sc.srcX.size() != dstW || sc.srcUvX.size() != dstW) {
    sc.srcX.resize(dstW);
    sc.srcUvX.resize(dstW);
    if (dstW == 1 || srcW == 1) {
      for (uint32_t dx = 0; dx < dstW; ++dx) {
        sc.srcX[dx] = cropX;
        sc.srcUvX[dx] = cropX & ~1U;
      }
    } else {
      const uint64_t stepX = (static_cast<uint64_t>(srcW) << 16) / dstW;
      uint64_t accX = stepX >> 1;
      for (uint32_t dx = 0; dx < dstW; ++dx) {
        uint32_t sx = static_cast<uint32_t>(accX >> 16);
        if (sx >= srcW) sx = srcW - 1;
        const uint32_t absX = cropX + sx;
        sc.srcX[dx] = absX;
        sc.srcUvX[dx] = absX & ~1U;
        accX += stepX;
      }
    }
    sc.cachedSrcW = srcW;
    sc.cachedDstW = dstW;
    sc.cachedCropX = cropX;
  }

  const uint64_t stepY = (dstH == 1 || srcH == 1) ? 0ULL : ((static_cast<uint64_t>(srcH) << 16) / dstH);
  uint64_t accY = stepY >> 1;
  for (uint32_t dy = 0; dy < dstH; ++dy) {
    uint32_t sy = static_cast<uint32_t>(accY >> 16);
    if (sy >= srcH) sy = srcH - 1;
    const uint32_t absY = cropY + sy;
    const uint8_t* yRow = yPlane + static_cast<size_t>(absY) * yStride;
    const uint8_t* uvRow = uvPlane + static_cast<size_t>(absY >> 1) * uvStride;
    uint8_t* dRow = dstBgra + static_cast<size_t>(dy) * dstStride;
    for (uint32_t dx = 0; dx < dstW; ++dx) {
      const uint32_t sx = sc.srcX[dx];
      const uint32_t uvOff = sc.srcUvX[dx];
      bt709YuvPixelToBgra(yRow[sx], uvRow[uvOff], uvRow[uvOff + 1], dRow + static_cast<size_t>(dx) * 4);
    }
    accY += stepY;
  }
}

#if defined(LDQ_HAS_ARM_NEON)
inline void convertNv12RowPairNeon16(
    const uint8_t* yRow0,
    const uint8_t* yRow1,
    const uint8_t* uvRow,
    uint8_t* dstRow0,
    uint8_t* dstRow1,
    uint32_t width) {
  const uint8x16_t kBiasY = vdupq_n_u8(16);
  const int16x8_t kBiasUV = vdupq_n_s16(128);
  const int16x8_t kCoeffY = vdupq_n_s16(75);
  const int16x8_t kCoeffRV = vdupq_n_s16(115);
  const int16x8_t kCoeffGU = vdupq_n_s16(-14);
  const int16x8_t kCoeffGV = vdupq_n_s16(-34);
  const int16x8_t kCoeffBU = vdupq_n_s16(135);
  const uint8x16_t kAlpha = vdupq_n_u8(255);

  auto emit16 = [&](const uint8_t* yPtr,
                    uint8_t* dPtr,
                    int16x8_t bUvLo, int16x8_t bUvHi,
                    int16x8_t gUvLo, int16x8_t gUvHi,
                    int16x8_t rUvLo, int16x8_t rUvHi) {
    const uint8x16_t yU8 = vld1q_u8(yPtr);
    const int16x8_t ySubLo = vreinterpretq_s16_u16(vsubl_u8(vget_low_u8(yU8), vget_low_u8(kBiasY)));
    const int16x8_t ySubHi = vreinterpretq_s16_u16(vsubl_u8(vget_high_u8(yU8), vget_high_u8(kBiasY)));
    const int16x8_t yLo = vmulq_s16(ySubLo, kCoeffY);
    const int16x8_t yHi = vmulq_s16(ySubHi, kCoeffY);

    uint8x16x4_t bgra{};
    bgra.val[0] = vcombine_u8(vqrshrun_n_s16(vqaddq_s16(yLo, bUvLo), 6),
                              vqrshrun_n_s16(vqaddq_s16(yHi, bUvHi), 6));
    bgra.val[1] = vcombine_u8(vqrshrun_n_s16(vqaddq_s16(yLo, gUvLo), 6),
                              vqrshrun_n_s16(vqaddq_s16(yHi, gUvHi), 6));
    bgra.val[2] = vcombine_u8(vqrshrun_n_s16(vqaddq_s16(yLo, rUvLo), 6),
                              vqrshrun_n_s16(vqaddq_s16(yHi, rUvHi), 6));
    bgra.val[3] = kAlpha;
    vst4q_u8(dPtr, bgra);
  };

  uint32_t x = 0;
  for (; x + 16 <= width; x += 16) {
    const uint8x8x2_t uv = vld2_u8(uvRow + x);
    const int16x8_t u = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(uv.val[0])), kBiasUV);
    const int16x8_t v = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(uv.val[1])), kBiasUV);

    const int16x8_t rUv8 = vmulq_s16(v, kCoeffRV);
    const int16x8_t gUv8 = vmlaq_s16(vmulq_s16(u, kCoeffGU), v, kCoeffGV);
    const int16x8_t bUv8 = vmulq_s16(u, kCoeffBU);

    const int16x8_t bUvLo = vzip1q_s16(bUv8, bUv8);
    const int16x8_t bUvHi = vzip2q_s16(bUv8, bUv8);
    const int16x8_t gUvLo = vzip1q_s16(gUv8, gUv8);
    const int16x8_t gUvHi = vzip2q_s16(gUv8, gUv8);
    const int16x8_t rUvLo = vzip1q_s16(rUv8, rUv8);
    const int16x8_t rUvHi = vzip2q_s16(rUv8, rUv8);

    emit16(yRow0 + x, dstRow0 + static_cast<size_t>(x) * 4, bUvLo, bUvHi, gUvLo, gUvHi, rUvLo, rUvHi);
    emit16(yRow1 + x, dstRow1 + static_cast<size_t>(x) * 4, bUvLo, bUvHi, gUvLo, gUvHi, rUvLo, rUvHi);
  }
  for (; x < width; ++x) {
    const uint32_t uvOff = x & ~1U;
    const uint8_t u = uvRow[uvOff];
    const uint8_t v = uvRow[uvOff + 1];
    bt709YuvPixelToBgra(yRow0[x], u, v, dstRow0 + static_cast<size_t>(x) * 4);
    bt709YuvPixelToBgra(yRow1[x], u, v, dstRow1 + static_cast<size_t>(x) * 4);
  }
}
#elif defined(LDQ_HAS_X86_SSE2)
inline void convertNv12RowPairSse2_8(
    const uint8_t* yRow0,
    const uint8_t* yRow1,
    const uint8_t* uvRow,
    uint8_t* dstRow0,
    uint8_t* dstRow1,
    uint32_t width) {
  const __m128i zero = _mm_setzero_si128();
  const __m128i kBiasY = _mm_set1_epi16(16);
  const __m128i kBiasUV = _mm_set1_epi16(128);
  const __m128i kCoeffY = _mm_set1_epi16(75);
  const __m128i kCoeffRV = _mm_set1_epi16(115);
  const __m128i kCoeffGU = _mm_set1_epi16(-14);
  const __m128i kCoeffGV = _mm_set1_epi16(-34);
  const __m128i kCoeffBU = _mm_set1_epi16(135);
  const __m128i kRound32 = _mm_set1_epi16(32);
  const __m128i kAlpha8 = _mm_set1_epi8(static_cast<char>(0xFF));

  auto emit8 = [&](const uint8_t* yPtr, uint8_t* dPtr, __m128i bUv, __m128i gUv, __m128i rUv) {
    const __m128i y8 = _mm_loadl_epi64(reinterpret_cast<const __m128i*>(yPtr));
    const __m128i y16 = _mm_mullo_epi16(_mm_sub_epi16(_mm_unpacklo_epi8(y8, zero), kBiasY), kCoeffY);

    const __m128i b16 = _mm_srai_epi16(_mm_adds_epi16(_mm_adds_epi16(y16, bUv), kRound32), 6);
    const __m128i g16 = _mm_srai_epi16(_mm_adds_epi16(_mm_adds_epi16(y16, gUv), kRound32), 6);
    const __m128i r16 = _mm_srai_epi16(_mm_adds_epi16(_mm_adds_epi16(y16, rUv), kRound32), 6);

    const __m128i b8 = _mm_packus_epi16(b16, zero);
    const __m128i g8 = _mm_packus_epi16(g16, zero);
    const __m128i r8 = _mm_packus_epi16(r16, zero);

    const __m128i bg = _mm_unpacklo_epi8(b8, g8);
    const __m128i ra = _mm_unpacklo_epi8(r8, kAlpha8);
    _mm_storeu_si128(reinterpret_cast<__m128i*>(dPtr), _mm_unpacklo_epi16(bg, ra));
    _mm_storeu_si128(reinterpret_cast<__m128i*>(dPtr + 16), _mm_unpackhi_epi16(bg, ra));
  };

  uint32_t x = 0;
  for (; x + 8 <= width; x += 8) {
    const __m128i uv8 = _mm_loadl_epi64(reinterpret_cast<const __m128i*>(uvRow + x));
    const __m128i uv16 = _mm_unpacklo_epi8(uv8, zero);  // [u0,v0, u1,v1, u2,v2, u3,v3]
    __m128i u = _mm_shufflelo_epi16(uv16, _MM_SHUFFLE(2, 2, 0, 0));
    u = _mm_shufflehi_epi16(u, _MM_SHUFFLE(2, 2, 0, 0));
    u = _mm_sub_epi16(u, kBiasUV);

    __m128i v = _mm_shufflelo_epi16(uv16, _MM_SHUFFLE(3, 3, 1, 1));
    v = _mm_shufflehi_epi16(v, _MM_SHUFFLE(3, 3, 1, 1));
    v = _mm_sub_epi16(v, kBiasUV);

    const __m128i rUv = _mm_mullo_epi16(v, kCoeffRV);
    const __m128i gUv = _mm_add_epi16(_mm_mullo_epi16(u, kCoeffGU), _mm_mullo_epi16(v, kCoeffGV));
    const __m128i bUv = _mm_mullo_epi16(u, kCoeffBU);

    emit8(yRow0 + x, dstRow0 + static_cast<size_t>(x) * 4, bUv, gUv, rUv);
    emit8(yRow1 + x, dstRow1 + static_cast<size_t>(x) * 4, bUv, gUv, rUv);
  }
  for (; x < width; ++x) {
    const uint32_t uvOff = x & ~1U;
    const uint8_t u = uvRow[uvOff];
    const uint8_t v = uvRow[uvOff + 1];
    bt709YuvPixelToBgra(yRow0[x], u, v, dstRow0 + static_cast<size_t>(x) * 4);
    bt709YuvPixelToBgra(yRow1[x], u, v, dstRow1 + static_cast<size_t>(x) * 4);
  }
}
#endif

inline void convertNv12ToBgra(
    const uint8_t* yPlane,
    uint32_t yStride,
    const uint8_t* uvPlane,
    uint32_t uvStride,
    uint32_t cropX,
    uint32_t cropY,
    uint32_t srcW,
    uint32_t srcH,
    uint8_t* dstBgra,
    uint32_t dstStride,
    uint32_t dstW,
    uint32_t dstH,
    Nv12SwScaleScratch* scratch = nullptr) {
  if (!yPlane || !uvPlane || !dstBgra || srcW == 0 || srcH == 0 || dstW == 0 || dstH == 0) {
    return;
  }

#if defined(LDQ_HAS_ARM_NEON) || defined(LDQ_HAS_X86_SSE2)
  if (dstW == srcW && dstH == srcH && (cropX & 1U) == 0 && (cropY & 1U) == 0) {
    uint32_t y = 0;
    for (; y + 1 < dstH; y += 2) {
      const uint32_t sy = cropY + y;
      const uint8_t* yRow0 = yPlane + static_cast<size_t>(sy) * yStride + cropX;
      const uint8_t* yRow1 = yRow0 + yStride;
      const uint8_t* uvRow = uvPlane + static_cast<size_t>(sy >> 1) * uvStride + cropX;
      uint8_t* dstRow0 = dstBgra + static_cast<size_t>(y) * dstStride;
      uint8_t* dstRow1 = dstRow0 + dstStride;
#if defined(LDQ_HAS_ARM_NEON)
      convertNv12RowPairNeon16(yRow0, yRow1, uvRow, dstRow0, dstRow1, dstW);
#else
      convertNv12RowPairSse2_8(yRow0, yRow1, uvRow, dstRow0, dstRow1, dstW);
#endif
    }
    if (y < dstH) {
      const uint32_t sy = cropY + y;
      const uint8_t* yRow = yPlane + static_cast<size_t>(sy) * yStride + cropX;
      const uint8_t* uvRow = uvPlane + static_cast<size_t>(sy >> 1) * uvStride + cropX;
      uint8_t* dstRow = dstBgra + static_cast<size_t>(y) * dstStride;
      for (uint32_t x = 0; x < dstW; ++x) {
        const uint32_t uvOff = x & ~1U;
        bt709YuvPixelToBgra(yRow[x], uvRow[uvOff], uvRow[uvOff + 1], dstRow + static_cast<size_t>(x) * 4);
      }
    }
    return;
  }
#endif

  convertNv12ToBgraScalar(
      yPlane, yStride, uvPlane, uvStride, cropX, cropY, srcW, srcH, dstBgra, dstStride, dstW, dstH, scratch);
}

}  // namespace ldq_viewer::stream
