package com.ldq.rdp.model

import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/**
 * Shared Android controlled-device resolution tiers and pure aspect-preserving calculations.
 *
 * All controllers (Android, Windows/Desktop, macOS) and Android Host share these 5 tiers:
 * - [ANDROID_RES_MODE_AUTO]: Auto-fit to controller viewport / host policy
 * - [ANDROID_RES_MODE_1280]: Short edge scaled proportionally with long edge = 1280
 * - [ANDROID_RES_MODE_1920]: Short edge scaled proportionally with long edge = 1920
 * - [ANDROID_RES_MODE_2560]: Short edge scaled proportionally with long edge = 2560
 * - [ANDROID_RES_MODE_NATIVE]: Exact physical screen resolution of the Android device
 */
object AndroidResolutionPolicy {
  const val MODE_AUTO = "auto"
  const val MODE_1280 = "1280"
  const val MODE_1920 = "1920"
  const val MODE_2560 = "2560"
  const val MODE_NATIVE = "native"

  const val WIRE_NONE = 0
  const val WIRE_AUTO = 1
  const val WIRE_1280 = 2
  const val WIRE_1920 = 3
  const val WIRE_2560 = 4
  const val WIRE_NATIVE = 5

  private const val MIN_AUTO_LONG_EDGE = 960
  private const val MAX_AUTO_LONG_EDGE = 2560
  private const val DEFAULT_FALLBACK_AUTO_LONG_EDGE = 1920

  data class ResolutionOption(
    val mode: String,
    val label: String,
    val detailLabel: String,
    val width: Int,
    val height: Int,
  )

  fun normalizeMode(raw: String?): String = when (raw?.trim()?.lowercase()) {
    MODE_1280, "720", "720p" -> MODE_1280
    MODE_1920, "1080", "1080p" -> MODE_1920
    MODE_2560, "2k", "1440p" -> MODE_2560
    MODE_NATIVE -> MODE_NATIVE
    else -> MODE_AUTO
  }

  /**
   * Normalizes an Android host output-ceiling setting. Host ceilings do not expose an "auto" chip;
   * legacy stored "auto" or blank values migrate cleanly to unrestricted [MODE_NATIVE].
   */
  fun normalizeHostCeilingMode(raw: String?): String = when (normalizeMode(raw)) {
    MODE_1280 -> MODE_1280
    MODE_1920 -> MODE_1920
    MODE_2560 -> MODE_2560
    else -> MODE_NATIVE
  }

  fun wireCodeForMode(mode: String): Int = when (normalizeMode(mode)) {
    MODE_1280 -> WIRE_1280
    MODE_1920 -> WIRE_1920
    MODE_2560 -> WIRE_2560
    MODE_NATIVE -> WIRE_NATIVE
    else -> WIRE_AUTO
  }

  fun modeFromWireCode(code: Int): String = when (code) {
    WIRE_1280 -> MODE_1280
    WIRE_1920 -> MODE_1920
    WIRE_2560 -> MODE_2560
    WIRE_NATIVE -> MODE_NATIVE
    WIRE_AUTO -> MODE_AUTO
    else -> ""
  }

  fun longEdgeCapForMode(mode: String): Int = when (normalizeMode(mode)) {
    MODE_1280 -> 1280
    MODE_1920 -> 1920
    MODE_2560 -> 2560
    MODE_NATIVE -> Int.MAX_VALUE
    else -> 0
  }

  fun align16(value: Int): Int {
    val safe = value.coerceAtLeast(240)
    return (((safe + 8) / 16) * 16).coerceAtLeast(256)
  }

  fun alignEven(value: Int): Int {
    val safe = value.coerceAtLeast(256)
    return (safe and 1.inv()).coerceAtLeast(256)
  }

  fun roundToEven(value: Double): Int =
    ((value / 2.0).roundToInt() * 2).coerceAtLeast(256)

  private fun alignNearestMultiple(value: Double, step: Int): Int {
    val s = step.coerceAtLeast(2)
    return (((value / s.toDouble()).roundToInt()) * s).coerceAtLeast(256)
  }

  private fun bestAspectAlignedShortLong(
    physShort: Int,
    physLong: Int,
    targetLong: Int,
    minLong: Int,
    maxLong: Int,
    alignment: Int,
    searchSpan: Int,
  ): Pair<Int, Int> {
    val step = alignment.coerceAtLeast(2)
    val loBound = ((minLong.coerceAtLeast(256) + step - 1) / step) * step
    val hiBound = ((maxLong.coerceAtLeast(256)) / step) * step
    if (loBound > hiBound) {
      val clampedL = alignNearestMultiple(targetLong.coerceIn(256, maxLong.coerceAtLeast(256)).toDouble(), step)
      val candS = alignNearestMultiple(physShort.toDouble() * clampedL.toDouble() / physLong.toDouble(), step)
      return candS to clampedL
    }
    val baseL = alignNearestMultiple(targetLong.toDouble(), step).coerceIn(loBound, hiBound)
    val scanLo = (baseL - searchSpan).coerceAtLeast(loBound)
    val scanHi = (baseL + searchSpan).coerceAtMost(hiBound)

    var bestShort = alignNearestMultiple(physShort.toDouble() * baseL.toDouble() / physLong.toDouble(), step)
    var bestLong = baseL
    var bestMetric = Double.MAX_VALUE
    var bestDist = Int.MAX_VALUE

    var candL = scanLo
    while (candL <= scanHi) {
      val exactS = physShort.toDouble() * candL.toDouble() / physLong.toDouble()
      val floorS = (((exactS / step.toDouble()).toInt()) * step).coerceAtLeast(256)
      val ceilS = (floorS + step).coerceAtLeast(256)
      for (candS in arrayOf(floorS, ceilS)) {
        val ratioDiff = kotlin.math.abs(candS.toLong() * physLong.toLong() - candL.toLong() * physShort.toLong()).toDouble() /
          candL.toDouble()
        val dist = kotlin.math.abs(candL - targetLong)
        if (ratioDiff + 1e-6 < bestMetric ||
          (kotlin.math.abs(ratioDiff - bestMetric) <= 1e-6 && dist < bestDist)
        ) {
          bestMetric = ratioDiff
          bestDist = dist
          bestShort = candS
          bestLong = candL
        }
      }
      candL += step
    }
    return bestShort to bestLong
  }

  fun computeAspectAlignedFallback(
    displayWidth: Int,
    displayHeight: Int,
    curStreamWidth: Int,
    curStreamHeight: Int,
    alignment: Int,
  ): Pair<Int, Int> {
    val rawW = displayWidth.coerceAtLeast(240)
    val rawH = displayHeight.coerceAtLeast(240)
    val physShort = min(rawW, rawH)
    val physLong = max(rawW, rawH)
    val curLong = max(curStreamWidth, curStreamHeight).coerceAtLeast(256)
    val portrait = rawH >= rawW
    val (bestS, bestL) = bestAspectAlignedShortLong(
      physShort = physShort,
      physLong = physLong,
      targetLong = curLong,
      minLong = 256,
      maxLong = physLong.coerceAtLeast(curLong + alignment),
      alignment = alignment,
      searchSpan = alignment,
    )
    return if (portrait) bestS to bestL else bestL to bestS
  }

  fun computeTierDimensions(
    screenWidth: Int,
    screenHeight: Int,
    mode: String,
  ): Pair<Int, Int> {
    val norm = normalizeMode(mode)
    if (norm == MODE_AUTO) return 0 to 0

    if (screenWidth <= 0 || screenHeight <= 0) {
      return when (norm) {
        MODE_1280 -> 1280 to 720
        MODE_1920 -> 1920 to 1080
        MODE_2560 -> 2560 to 1440
        MODE_NATIVE -> 3840 to 2160
        else -> 0 to 0
      }
    }

    val rawW = screenWidth.coerceAtLeast(240)
    val rawH = screenHeight.coerceAtLeast(240)
    val portrait = rawH >= rawW
    val physShort = min(rawW, rawH)
    val physLong = max(rawW, rawH)

    if (norm == MODE_NATIVE) {
      return alignEven(rawW) to alignEven(rawH)
    }

    val tierLong = longEdgeCapForMode(norm)
    if (physLong <= tierLong) {
      return alignEven(rawW) to alignEven(rawH)
    }
    val effectiveLong = min(physLong, tierLong).coerceAtLeast(min(480, physLong))
    val scaledLong = roundToEven(effectiveLong.toDouble())
    val scaledShort = roundToEven(physShort.toDouble() * scaledLong.toDouble() / physLong.toDouble())
    return if (portrait) {
      scaledShort to scaledLong
    } else {
      scaledLong to scaledShort
    }
  }

  fun resolveEffectiveOptionMode(
    storedMode: String,
    hostScreenWidth: Int,
    hostScreenHeight: Int,
    forHostDevice: Boolean = false,
  ): String {
    val norm = if (forHostDevice) {
      normalizeHostCeilingMode(storedMode)
    } else {
      normalizeMode(storedMode)
    }
    if (norm != MODE_1280 && norm != MODE_1920 && norm != MODE_2560) {
      return norm
    }
    if (hostScreenWidth <= 0 || hostScreenHeight <= 0) {
      return norm
    }
    val physLong = max(hostScreenWidth, hostScreenHeight)
    val tierLong = longEdgeCapForMode(norm)
    return if (physLong <= tierLong) MODE_NATIVE else norm
  }

  fun buildOptions(
    hostScreenWidth: Int,
    hostScreenHeight: Int,
    forHostDevice: Boolean = false,
  ): List<ResolutionOption> {
    val hasKnownScreen = hostScreenWidth > 0 && hostScreenHeight > 0
    val physLong = if (hasKnownScreen) max(hostScreenWidth, hostScreenHeight) else 0
    val out = ArrayList<ResolutionOption>(5)

    if (!forHostDevice) {
      out.add(
        ResolutionOption(
          mode = MODE_AUTO,
          label = "自动",
          detailLabel = "自动 (自适应显示)",
          width = 0,
          height = 0,
        ),
      )
    }

    val fixedTiers = listOf(
      MODE_1280 to 1280,
      MODE_1920 to 1920,
      MODE_2560 to 2560,
    )
    for ((modeKey, tierLong) in fixedTiers) {
      if (hasKnownScreen && physLong <= tierLong) {
        continue
      }
      val (w, h) = computeTierDimensions(hostScreenWidth, hostScreenHeight, modeKey)
      val chipText = if (hasKnownScreen) "${w}×${h}" else "短边×${tierLong}"
      val fullText = if (hasKnownScreen) "${w}×${h}" else "短边×${tierLong}"
      out.add(
        ResolutionOption(
          mode = modeKey,
          label = chipText,
          detailLabel = fullText,
          width = w,
          height = h,
        ),
      )
    }

    val (nw, nh) = computeTierDimensions(hostScreenWidth, hostScreenHeight, MODE_NATIVE)
    val nativeLabel = if (hasKnownScreen) "${nw}×${nh} 原生" else "手机原生"
    val nativeDetail = if (hasKnownScreen) "${nw}×${nh} (原生)" else "手机原生分辨率"
    out.add(
      ResolutionOption(
        mode = MODE_NATIVE,
        label = nativeLabel,
        detailLabel = nativeDetail,
        width = if (hasKnownScreen) nw else 0,
        height = if (hasKnownScreen) nh else 0,
      ),
    )

    return out
  }

  fun resolveWireRequest(
    mode: String,
    hostScreenWidth: Int,
    hostScreenHeight: Int,
    viewportWidth: Int,
    viewportHeight: Int,
  ): Triple<Int, Int, Int> {
    val norm = normalizeMode(mode)
    val wireCode = wireCodeForMode(norm)
    if (norm == MODE_AUTO) {
      val vw = viewportWidth.takeIf { it > 0 }?.coerceIn(256, 3840) ?: 0
      val vh = viewportHeight.takeIf { it > 0 }?.coerceIn(256, 3840) ?: 0
      return Triple(alignEvenOrZero(vw), alignEvenOrZero(vh), wireCode)
    }
    val (tw, th) = computeTierDimensions(hostScreenWidth, hostScreenHeight, norm)
    return Triple(tw.coerceIn(256, 3840), th.coerceIn(256, 3840), wireCode)
  }

  fun formatSummaryLabel(
    mode: String,
    hostScreenWidth: Int,
    hostScreenHeight: Int,
    liveStreamWidth: Int = 0,
    liveStreamHeight: Int = 0,
  ): String {
    val effective = resolveEffectiveOptionMode(mode, hostScreenWidth, hostScreenHeight)
    return when (effective) {
      MODE_AUTO -> {
        if (liveStreamWidth > 0 && liveStreamHeight > 0) {
          "${liveStreamWidth}×${liveStreamHeight} (自动)"
        } else {
          "自动"
        }
      }
      MODE_NATIVE -> {
        if (hostScreenWidth > 0 && hostScreenHeight > 0) {
          val (nw, nh) = computeTierDimensions(hostScreenWidth, hostScreenHeight, MODE_NATIVE)
          "${nw}×${nh} (原生)"
        } else {
          "手机原生分辨率"
        }
      }
      else -> {
        if (hostScreenWidth > 0 && hostScreenHeight > 0) {
          val (w, h) = computeTierDimensions(hostScreenWidth, hostScreenHeight, effective)
          "${w}×${h}"
        } else {
          "短边×${longEdgeCapForMode(effective)}"
        }
      }
    }
  }

  /**
   * Computes final Android host stream dimensions preserving physical aspect ratio and orientation.
   *
   * Precedence:
   * 1. Host's [hostResolutionMode] acts strictly as a ceiling: "1280"/"1920"/"2560" caps long edge,
   *    while "native" lifts the auto viewport ceiling from 2560 up to physical native resolution.
   * 2. When controller explicitly selects 1280/1920/2560/native, honor controller's tier up to host cap.
   * 3. When controller selects AUTO ([WIRE_AUTO]), always fit the controller's viewport dimensions
   *    (preserving host orientation without upscaling, clamped within [960..2560] or up to native
   *    when host ceiling is "native") or fall back to 1920 when viewport is unknown.
   * 4. Legacy callers ([WIRE_NONE]) cap clientLong with hostSoftMaxLongEdge (default 1920).
   */
  private fun resolveAutoCeilingLongEdge(
    physLong: Int,
    normHostMode: String,
    hostHardCapLong: Int,
  ): Int = if (normHostMode == MODE_NATIVE) {
    physLong
  } else {
    min(physLong, min(MAX_AUTO_LONG_EDGE, hostHardCapLong))
  }

  fun computeHostTargetDimensions(
    displayWidth: Int,
    displayHeight: Int,
    hostResolutionMode: String = MODE_AUTO,
    hostLegacyMaxLongEdge: Int = 0,
    clientRequestedWidth: Int = 0,
    clientRequestedHeight: Int = 0,
    clientWireMode: Int = WIRE_NONE,
  ): Pair<Int, Int> {
    val rawW = displayWidth.coerceAtLeast(240)
    val rawH = displayHeight.coerceAtLeast(240)
    val physLong = max(rawW, rawH)
    val physShort = min(rawW, rawH)
    val portrait = rawH >= rawW

    val normHostMode = normalizeMode(hostResolutionMode)
    val hostHardCapLong = when {
      normHostMode == MODE_1280 -> 1280
      normHostMode == MODE_1920 -> 1920
      normHostMode == MODE_2560 -> 2560
      normHostMode == MODE_NATIVE -> physLong
      hostLegacyMaxLongEdge > 0 -> hostLegacyMaxLongEdge.coerceIn(720, 3840)
      else -> physLong
    }

    var exactNative = false
    val desiredLong = when (clientWireMode) {
      WIRE_NATIVE -> {
        exactNative = (hostHardCapLong >= physLong)
        min(physLong, hostHardCapLong)
      }
      WIRE_1280 -> min(min(physLong, hostHardCapLong), 1280)
      WIRE_1920 -> min(min(physLong, hostHardCapLong), 1920)
      WIRE_2560 -> min(min(physLong, hostHardCapLong), 2560)
      WIRE_AUTO -> {
        if (clientRequestedWidth > 0 && clientRequestedHeight > 0) {
          val fitScale = min(
            clientRequestedWidth.toDouble() / rawW.toDouble(),
            clientRequestedHeight.toDouble() / rawH.toDouble(),
          )
          val fittedLong = (physLong.toDouble() * fitScale).roundToInt()
          val minAuto = min(physLong, min(MIN_AUTO_LONG_EDGE, hostHardCapLong))
          val maxAuto = resolveAutoCeilingLongEdge(physLong, normHostMode, hostHardCapLong)
            .coerceAtLeast(minAuto)
          fittedLong.coerceIn(minAuto, maxAuto)
        } else {
          min(physLong, min(DEFAULT_FALLBACK_AUTO_LONG_EDGE, hostHardCapLong))
        }
      }
      else -> {
        // Legacy controller without trailing androidResolutionMode byte.
        val clientLong = max(clientRequestedWidth, clientRequestedHeight)
        val fallbackCap = if (normHostMode == MODE_NATIVE) {
          physLong
        } else if (hostLegacyMaxLongEdge > 0) {
          hostLegacyMaxLongEdge.coerceIn(480, 3840)
        } else {
          DEFAULT_FALLBACK_AUTO_LONG_EDGE
        }
        if (clientLong >= 480) {
          min(physLong, min(hostHardCapLong.coerceAtLeast(480), clientLong))
        } else {
          min(physLong, fallbackCap)
        }
      }
    }

    if (exactNative) {
      return alignEven(rawW) to alignEven(rawH)
    }

    val effectiveLong = min(physLong, desiredLong).coerceAtLeast(min(480, physLong))
    if (effectiveLong >= physLong) {
      return alignEven(rawW) to alignEven(rawH)
    }
    val (scaledShort, scaledLong) = if (clientWireMode == WIRE_AUTO) {
      val minAuto = min(physLong, min(MIN_AUTO_LONG_EDGE, hostHardCapLong))
      val maxAuto = resolveAutoCeilingLongEdge(physLong, normHostMode, hostHardCapLong)
        .coerceAtLeast(minAuto)
      val cappedTargetLong = min(maxAuto, alignEven(effectiveLong).coerceAtLeast(minAuto))
      bestAspectAlignedShortLong(
        physShort = physShort,
        physLong = physLong,
        targetLong = effectiveLong,
        minLong = minAuto,
        maxLong = cappedTargetLong,
        alignment = 2,
        searchSpan = 6,
      )
    } else {
      val sl = roundToEven(effectiveLong.toDouble())
      val ss = roundToEven(physShort.toDouble() * sl.toDouble() / physLong.toDouble())
      ss to sl
    }
    return if (portrait) {
      scaledShort to scaledLong
    } else {
      scaledLong to scaledShort
    }
  }

  private fun alignEvenOrZero(value: Int): Int =
    if (value <= 0) 0 else alignEven(value)
}
