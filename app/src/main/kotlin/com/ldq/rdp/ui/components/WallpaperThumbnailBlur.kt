package com.ldq.rdp.ui.components

import android.graphics.Bitmap
import android.os.Build
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.graphics.asImageBitmap
import kotlin.math.roundToInt

/** Returns true when a wallpaper bitmap has portrait orientation (`height > width`). */
internal fun isPortraitWallpaper(width: Int, height: Int): Boolean =
  width > 0 && height > 0 && height > width

/** Computes a bounded downscale size preserving aspect ratio for blurred backdrop generation. */
internal fun computeBlurredBackdropSize(
  srcWidth: Int,
  srcHeight: Int,
  maxSide: Int = 96,
): Pair<Int, Int> {
  val cap = maxSide.coerceAtLeast(2)
  if (srcWidth <= 0 || srcHeight <= 0) return cap to cap
  val longest = maxOf(srcWidth, srcHeight)
  val scale = if (longest > cap) cap.toFloat() / longest.toFloat() else 1f
  val dstW = (srcWidth * scale).roundToInt().coerceIn(2, cap)
  val dstH = (srcHeight * scale).roundToInt().coerceIn(2, cap)
  return dstW to dstH
}

/**
 * Applies a multi-pass separable box blur with clamped edge indexing in-place on packed ARGB ints.
 * Forces opaque alpha (`0xFF`) so blurred edges never bleed transparent black.
 */
internal fun boxBlurArgbPixels(
  pixels: IntArray,
  width: Int,
  height: Int,
  radius: Int,
  passes: Int = 2,
) {
  if (width <= 0 || height <= 0 || radius <= 0 || passes <= 0 || pixels.size < width * height) {
    return
  }
  val window = radius * 2 + 1
  val tmp = IntArray(width * height)

  repeat(passes) {
    for (y in 0 until height) {
      val rowOff = y * width
      var sumR = 0
      var sumG = 0
      var sumB = 0
      for (k in -radius..radius) {
        val sx = k.coerceIn(0, width - 1)
        val px = pixels[rowOff + sx]
        sumR += (px ushr 16) and 0xFF
        sumG += (px ushr 8) and 0xFF
        sumB += px and 0xFF
      }
      for (x in 0 until width) {
        tmp[rowOff + x] = (0xFF shl 24) or
          ((sumR / window) shl 16) or
          ((sumG / window) shl 8) or
          (sumB / window)
        val addPx = pixels[rowOff + (x + radius + 1).coerceAtMost(width - 1)]
        val subPx = pixels[rowOff + (x - radius).coerceAtLeast(0)]
        sumR += ((addPx ushr 16) and 0xFF) - ((subPx ushr 16) and 0xFF)
        sumG += ((addPx ushr 8) and 0xFF) - ((subPx ushr 8) and 0xFF)
        sumB += (addPx and 0xFF) - (subPx and 0xFF)
      }
    }

    for (x in 0 until width) {
      var sumR = 0
      var sumG = 0
      var sumB = 0
      for (k in -radius..radius) {
        val sy = k.coerceIn(0, height - 1)
        val px = tmp[sy * width + x]
        sumR += (px ushr 16) and 0xFF
        sumG += (px ushr 8) and 0xFF
        sumB += px and 0xFF
      }
      for (y in 0 until height) {
        pixels[y * width + x] = (0xFF shl 24) or
          ((sumR / window) shl 16) or
          ((sumG / window) shl 8) or
          (sumB / window)
        val addPx = tmp[(y + radius + 1).coerceAtMost(height - 1) * width + x]
        val subPx = tmp[(y - radius).coerceAtLeast(0) * width + x]
        sumR += ((addPx ushr 16) and 0xFF) - ((subPx ushr 16) and 0xFF)
        sumG += ((addPx ushr 8) and 0xFF) - ((subPx ushr 8) and 0xFF)
        sumB += (addPx and 0xFF) - (subPx and 0xFF)
      }
    }
  }
}

/**
 * Generates a small blurred [ImageBitmap] for portrait phone wallpaper backdrops.
 * Uses software box blur instead of `Modifier.blur` so API 26-30 devices render identically.
 */
internal fun createBlurredWallpaperImageBitmap(
  source: ImageBitmap,
  maxSide: Int = 160,
  radius: Int = 2,
): ImageBitmap? = runCatching {
  val rawSrc = source.asAndroidBitmap()
  if (rawSrc.isRecycled || rawSrc.width <= 0 || rawSrc.height <= 0) return null
  var tempSoftCopy: Bitmap? = null
  val softSrc = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && rawSrc.config == Bitmap.Config.HARDWARE) {
    rawSrc.copy(Bitmap.Config.ARGB_8888, false)?.also { tempSoftCopy = it } ?: return null
  } else {
    rawSrc
  }
  try {
    val (dstW, dstH) = computeBlurredBackdropSize(softSrc.width, softSrc.height, maxSide)
    val scaled = Bitmap.createScaledBitmap(softSrc, dstW, dstH, true)
    val working = if (scaled.isMutable && scaled.config == Bitmap.Config.ARGB_8888) {
      scaled
    } else {
      val copied = scaled.copy(Bitmap.Config.ARGB_8888, true)
      if (scaled !== softSrc && !scaled.isRecycled) {
        scaled.recycle()
      }
      copied ?: return null
    }
    val pixels = IntArray(dstW * dstH)
    working.getPixels(pixels, 0, dstW, 0, 0, dstW, dstH)
    boxBlurArgbPixels(pixels, dstW, dstH, radius = radius, passes = 2)
    working.setPixels(pixels, 0, dstW, 0, 0, dstW, dstH)
    working.asImageBitmap()
  } finally {
    tempSoftCopy?.let { if (!it.isRecycled) it.recycle() }
  }
}.getOrNull()
