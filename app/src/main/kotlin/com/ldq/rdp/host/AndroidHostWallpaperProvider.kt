package com.ldq.rdp.host

import android.app.WallpaperManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Rect
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.Drawable
import android.os.Build
import android.os.ParcelFileDescriptor
import android.system.Os
import android.system.OsConstants
import android.util.DisplayMetrics
import android.util.Log
import android.view.WindowManager
import java.io.ByteArrayOutputStream
import java.io.File
import java.security.MessageDigest
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/**
 * Extracts and compresses the Android host's active wallpaper into
 * `host_wallpaper.jpg` inside `hostStateDir` for the Go tunnel host.
 *
 * Phone hosts preserve a natural portrait crop (`width < height`), while
 * tablet hosts (`smallestScreenWidthDp >= 600`) produce a standard 16:9
 * landscape thumbnail matching Windows and macOS hosts.
 */
object AndroidHostWallpaperProvider {
  private const val TAG = "AndroidHostWallpaper"

  const val HOST_WALLPAPER_FILE_NAME = "host_wallpaper.jpg"
  const val MAX_TARGET_JPEG_BYTES = 170 * 1024
  const val TABLET_SMALLEST_WIDTH_DP = 600

  private const val MAX_DECODE_SIDE_PX = 1920

  data class WallpaperCropRect(
    val x: Int,
    val y: Int,
    val width: Int,
    val height: Int,
  )

  data class WallpaperSize(
    val width: Int,
    val height: Int,
  )

  enum class CaptureOutcome {
    UPDATED,
    UNCHANGED,
    PERMISSION_DENIED,
    UNAVAILABLE,
  }

  private data class LoadedSourceBitmap(
    val bitmap: Bitmap,
    val ownsBitmap: Boolean,
  )

  fun isTabletSmallestWidthDp(smallestScreenWidthDp: Int): Boolean =
    smallestScreenWidthDp >= TABLET_SMALLEST_WIDTH_DP

  fun computeWallpaperCropRect(
    srcW: Int,
    srcH: Int,
    isTablet: Boolean,
    displayW: Int,
    displayH: Int,
  ): WallpaperCropRect {
    if (srcW <= 0 || srcH <= 0) {
      return WallpaperCropRect(0, 0, max(1, srcW), max(1, srcH))
    }

    if (isTablet) {
      val targetRatio = 16f / 9f
      val srcRatio = srcW.toFloat() / srcH.toFloat()
      return if (srcRatio > targetRatio) {
        val cropW = (srcH * targetRatio).roundToInt().coerceIn(1, srcW)
        WallpaperCropRect(x = (srcW - cropW) / 2, y = 0, width = cropW, height = srcH)
      } else if (srcRatio < targetRatio) {
        val cropH = (srcW / targetRatio).roundToInt().coerceIn(1, srcH)
        WallpaperCropRect(x = 0, y = (srcH - cropH) / 2, width = srcW, height = cropH)
      } else {
        WallpaperCropRect(0, 0, srcW, srcH)
      }
    }

    val srcRatio = srcW.toFloat() / srcH.toFloat()
    if (srcH > srcW && srcRatio <= 0.85f) {
      return WallpaperCropRect(0, 0, srcW, srcH)
    }

    val targetRatio = if (displayW > 0 && displayH > 0) {
      val shortSide = min(displayW, displayH)
      val longSide = max(displayW, displayH)
      (shortSide.toFloat() / longSide.toFloat()).coerceIn(0.42f, 0.75f)
    } else {
      9f / 19.5f
    }

    return if (srcRatio > targetRatio) {
      val cropW = (srcH * targetRatio).roundToInt().coerceIn(1, srcW)
      WallpaperCropRect(x = (srcW - cropW) / 2, y = 0, width = cropW, height = srcH)
    } else if (srcRatio < targetRatio) {
      val cropH = (srcW / targetRatio).roundToInt().coerceIn(1, srcH)
      WallpaperCropRect(x = 0, y = (srcH - cropH) / 2, width = srcW, height = cropH)
    } else {
      WallpaperCropRect(0, 0, srcW, srcH)
    }
  }

  fun computeWallpaperTargetSizes(
    cropW: Int,
    cropH: Int,
    isTablet: Boolean,
  ): List<WallpaperSize> {
    if (isTablet) {
      return listOf(WallpaperSize(1280, 720), WallpaperSize(960, 540))
    }
    val safeW = cropW.coerceAtLeast(1)
    val safeH = cropH.coerceAtLeast(2)
    val ratio = (safeW.toFloat() / safeH.toFloat()).coerceIn(0.35f, 0.85f)
    fun forHeight(maxH: Int): WallpaperSize {
      val h = maxH.coerceAtMost(safeH.coerceAtLeast(320)).coerceAtLeast(320)
      val w = (h * ratio).roundToInt().coerceIn(180, h - 1)
      return WallpaperSize(w, h)
    }
    return listOf(forHeight(960), forHeight(720)).distinct()
  }

  fun computeInSampleSize(
    rawW: Int,
    rawH: Int,
    reqMaxSide: Int = MAX_DECODE_SIDE_PX,
  ): Int {
    if (rawW <= 0 || rawH <= 0 || reqMaxSide <= 0) return 1
    var sample = 1
    val threshold = (reqMaxSide * 1.5f).roundToInt()
    while (max(rawW / sample, rawH / sample) > threshold) {
      sample *= 2
    }
    return sample.coerceAtLeast(1)
  }

  fun computeWallpaperHashHex(bytes: ByteArray): String {
    if (bytes.isEmpty()) return ""
    val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
    val sb = StringBuilder(16)
    for (i in 0 until 8) {
      val b = digest[i].toInt() and 0xFF
      if (b < 0x10) sb.append('0')
      sb.append(b.toString(16))
    }
    return sb.toString()
  }

  fun captureAndPersist(
    context: Context,
    hostStateDir: File,
  ): CaptureOutcome {
    val outFile = File(hostStateDir, HOST_WALLPAPER_FILE_NAME)
    val wm = runCatching { WallpaperManager.getInstance(context.applicationContext) }.getOrNull()
      ?: return CaptureOutcome.UNAVAILABLE

    var permissionDenied = false
    val loaded = loadSourceBitmap(context.applicationContext, wm) { permissionDenied = true }
    if (loaded == null) {
      if (permissionDenied) {
        if (outFile.exists()) {
          runCatching { outFile.delete() }
        }
        return CaptureOutcome.PERMISSION_DENIED
      }
      return CaptureOutcome.UNAVAILABLE
    }

    val jpegBytes = try {
      val isTablet = isTabletSmallestWidthDp(context.resources.configuration.smallestScreenWidthDp)
      val (displayW, displayH) = resolvePhysicalDisplaySize(context)
      val crop = computeWallpaperCropRect(
        srcW = loaded.bitmap.width,
        srcH = loaded.bitmap.height,
        isTablet = isTablet,
        displayW = displayW,
        displayH = displayH,
      )
      val tiers = computeWallpaperTargetSizes(crop.width, crop.height, isTablet)
      encodeBoundedJpeg(loaded.bitmap, crop, tiers)
    } finally {
      if (loaded.ownsBitmap && !loaded.bitmap.isRecycled) {
        loaded.bitmap.recycle()
      }
    }

    if (jpegBytes == null || jpegBytes.isEmpty()) {
      return CaptureOutcome.UNAVAILABLE
    }

    val newHash = computeWallpaperHashHex(jpegBytes)
    if (outFile.isFile && outFile.length() == jpegBytes.size.toLong()) {
      val existingHash = runCatching { computeWallpaperHashHex(outFile.readBytes()) }.getOrNull()
      if (existingHash == newHash) {
        return CaptureOutcome.UNCHANGED
      }
    }

    return try {
      if (!hostStateDir.exists()) {
        hostStateDir.mkdirs()
      }
      val tmpFile = File(hostStateDir, "$HOST_WALLPAPER_FILE_NAME.tmp")
      tmpFile.writeBytes(jpegBytes)
      if (!tmpFile.renameTo(outFile)) {
        if (outFile.exists()) {
          outFile.delete()
        }
        if (!tmpFile.renameTo(outFile)) {
          outFile.writeBytes(jpegBytes)
          tmpFile.delete()
        }
      }
      CaptureOutcome.UPDATED
    } catch (t: Throwable) {
      Log.w(TAG, "Failed writing host wallpaper cache: ${t.message}", t)
      CaptureOutcome.UNAVAILABLE
    }
  }

  private fun loadSourceBitmap(
    context: Context,
    wm: WallpaperManager,
    onPermissionDenied: () -> Unit,
  ): LoadedSourceBitmap? {
    // 1. Live wallpaper thumbnail (if an interactive live wallpaper is active).
    val wpInfo = runCatching { wm.wallpaperInfo }.getOrNull()
    if (wpInfo != null) {
      val liveDrawable = try {
        wpInfo.loadThumbnail(context.packageManager)
      } catch (se: SecurityException) {
        onPermissionDenied()
        null
      } catch (_: Throwable) {
        null
      }
      if (liveDrawable != null) {
        drawableToLoadedBitmap(liveDrawable)?.let { return it }
      }
    }

    // 2. Static system wallpaper file descriptor (most accurate pre-crop source).
    var fdPermissionDenied = false
    val firstPfd = try {
      wm.getWallpaperFile(WallpaperManager.FLAG_SYSTEM)
    } catch (_: SecurityException) {
      fdPermissionDenied = true
      null
    } catch (_: Throwable) {
      null
    }
    if (firstPfd != null) {
      decodeWallpaperPfd(firstPfd, wm)?.let { return it }
    } else if (fdPermissionDenied) {
      onPermissionDenied()
    }

    // 3. Fallback to WallpaperManager drawable (skip if file access was already denied).
    if (!fdPermissionDenied) {
      val drawable = try {
        wm.drawable
      } catch (_: SecurityException) {
        onPermissionDenied()
        null
      } catch (_: Throwable) {
        null
      }
      if (drawable != null) {
        drawableToLoadedBitmap(drawable)?.let { return it }
      }
    }

    return null
  }

  private fun decodeWallpaperPfd(
    initialPfd: ParcelFileDescriptor,
    wm: WallpaperManager,
  ): LoadedSourceBitmap? {
    var activePfd: ParcelFileDescriptor? = initialPfd
    try {
      val boundsOpts = BitmapFactory.Options().apply { inJustDecodeBounds = true }
      BitmapFactory.decodeFileDescriptor(initialPfd.fileDescriptor, null, boundsOpts)
      if (boundsOpts.outWidth <= 0 || boundsOpts.outHeight <= 0) {
        return null
      }

      val rewound = try {
        Os.lseek(initialPfd.fileDescriptor, 0L, OsConstants.SEEK_SET)
        true
      } catch (_: Throwable) {
        false
      }
      val targetPfd = if (rewound) {
        initialPfd
      } else {
        runCatching { initialPfd.close() }
        activePfd = null
        val reopened = try {
          wm.getWallpaperFile(WallpaperManager.FLAG_SYSTEM)
        } catch (_: Throwable) {
          null
        } ?: return null
        activePfd = reopened
        reopened
      }

      val decodeOpts = BitmapFactory.Options().apply {
        inSampleSize = computeInSampleSize(boundsOpts.outWidth, boundsOpts.outHeight)
        inPreferredConfig = Bitmap.Config.ARGB_8888
        inMutable = false
      }
      val bmp = BitmapFactory.decodeFileDescriptor(targetPfd.fileDescriptor, null, decodeOpts)
        ?: return null
      return LoadedSourceBitmap(bitmap = bmp, ownsBitmap = true)
    } catch (t: Throwable) {
      Log.w(TAG, "decodeWallpaperPfd failed: ${t.message}")
      return null
    } finally {
      runCatching { activePfd?.close() }
    }
  }

  private fun drawableToLoadedBitmap(drawable: Drawable): LoadedSourceBitmap? {
    if (drawable is BitmapDrawable) {
      val bmp = drawable.bitmap
      if (bmp != null && !bmp.isRecycled && bmp.width > 0 && bmp.height > 0) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && bmp.config == Bitmap.Config.HARDWARE) {
          val copy = runCatching { bmp.copy(Bitmap.Config.ARGB_8888, false) }.getOrNull()
          if (copy != null) {
            return LoadedSourceBitmap(bitmap = copy, ownsBitmap = true)
          }
          return null
        }
        return LoadedSourceBitmap(bitmap = bmp, ownsBitmap = false)
      }
    }

    val rawW = drawable.intrinsicWidth.takeIf { it > 0 } ?: 1080
    val rawH = drawable.intrinsicHeight.takeIf { it > 0 } ?: 1080
    val scale = if (max(rawW, rawH) > MAX_DECODE_SIDE_PX) {
      MAX_DECODE_SIDE_PX.toFloat() / max(rawW, rawH).toFloat()
    } else {
      1f
    }
    val dstW = (rawW * scale).roundToInt().coerceAtLeast(1)
    val dstH = (rawH * scale).roundToInt().coerceAtLeast(1)
    val bitmap = Bitmap.createBitmap(dstW, dstH, Bitmap.Config.ARGB_8888)
    return try {
      val canvas = Canvas(bitmap)
      drawable.setBounds(0, 0, dstW, dstH)
      drawable.draw(canvas)
      LoadedSourceBitmap(bitmap = bitmap, ownsBitmap = true)
    } catch (_: Throwable) {
      if (!bitmap.isRecycled) bitmap.recycle()
      null
    }
  }

  private fun encodeBoundedJpeg(
    src: Bitmap,
    crop: WallpaperCropRect,
    tiers: List<WallpaperSize>,
  ): ByteArray? {
    val srcRect = Rect(
      crop.x.coerceIn(0, max(0, src.width - 1)),
      crop.y.coerceIn(0, max(0, src.height - 1)),
      (crop.x + crop.width).coerceIn(1, src.width),
      (crop.y + crop.height).coerceIn(1, src.height),
    )
    if (srcRect.width() <= 0 || srcRect.height() <= 0) return null

    val paint = Paint(Paint.FILTER_BITMAP_FLAG or Paint.DITHER_FLAG)
    var smallestBytes: ByteArray? = null

    for ((tierIdx, target) in tiers.withIndex()) {
      val scaled = Bitmap.createBitmap(target.width, target.height, Bitmap.Config.ARGB_8888)
      try {
        val canvas = Canvas(scaled)
        val dstRect = Rect(0, 0, target.width, target.height)
        canvas.drawBitmap(src, srcRect, dstRect, paint)

        val qualities = if (tierIdx == 0) {
          intArrayOf(86, 78, 70, 62)
        } else {
          intArrayOf(82, 74, 64, 54)
        }
        for (q in qualities) {
          val out = ByteArrayOutputStream(64 * 1024)
          if (!scaled.compress(Bitmap.CompressFormat.JPEG, q, out)) continue
          val candidate = out.toByteArray()
          if (smallestBytes == null || candidate.size < smallestBytes.size) {
            smallestBytes = candidate
          }
          if (candidate.size <= MAX_TARGET_JPEG_BYTES) {
            return candidate
          }
        }
      } finally {
        if (!scaled.isRecycled) {
          scaled.recycle()
        }
      }
    }
    return smallestBytes
  }

  private fun resolvePhysicalDisplaySize(context: Context): Pair<Int, Int> {
    val wm = context.getSystemService(Context.WINDOW_SERVICE) as? WindowManager
    if (wm != null) {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
        val bounds = runCatching { wm.maximumWindowMetrics.bounds }.getOrNull()
        if (bounds != null && bounds.width() > 0 && bounds.height() > 0) {
          return bounds.width() to bounds.height()
        }
      } else {
        @Suppress("DEPRECATION")
        val metrics = DisplayMetrics()
        @Suppress("DEPRECATION")
        runCatching { wm.defaultDisplay?.getRealMetrics(metrics) }
        if (metrics.widthPixels > 0 && metrics.heightPixels > 0) {
          return metrics.widthPixels to metrics.heightPixels
        }
      }
    }
    val dm = context.resources.displayMetrics
    return dm.widthPixels to dm.heightPixels
  }
}
