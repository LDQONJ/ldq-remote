package com.ldq.rdp.ui.session

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Rect
import android.view.View
import com.ldq.rdp.rdp.CursorVisualState
import kotlin.math.roundToInt

/**
 * Lightweight hardware-accelerated overlay that renders only the remote Windows mouse pointer.
 * Keeping cursor rendering separate from the desktop [android.view.SurfaceView] prevents every
 * Bluetooth mouse move from re-uploading the entire 2800x1752 desktop bitmap.
 */
class CursorOverlayView(context: Context) : View(context) {
  @Volatile
  private var state = CursorVisualState(visible = false)
  @Volatile
  private var suppressedByDirectTouch: Boolean = false
  private var remoteScalePercent: Int = 0
  private var lastMeasuredBitmap: Bitmap? = null
  private var measuredArrowHeightCapPx: Float? = null
  private var pixelScratch: IntArray = IntArray(0)

  private val cursorPaint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
  private val defaultFillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
    color = Color.rgb(0xFF, 0xFF, 0xFE)
    style = Paint.Style.FILL
  }
  private val defaultStrokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
    color = Color.rgb(0x00, 0x00, 0x01)
    style = Paint.Style.STROKE
    strokeJoin = Paint.Join.MITER
    strokeMiter = WindowsArrowCursorGeometry.SVG_STROKE_MITER
  }
  private val arrowPath = Path()
  private val dstRect = Rect()

  init {
    isClickable = false
    isFocusable = false
  }

  fun setSuppressedByDirectTouch(suppressed: Boolean) {
    if (suppressedByDirectTouch != suppressed) {
      suppressedByDirectTouch = suppressed
      postInvalidateOnAnimation()
    }
  }

  fun setRemoteScalePercent(scalePercent: Int) {
    val normalized = if (scalePercent <= 0) 0 else scalePercent.coerceIn(100, 500)
    if (remoteScalePercent != normalized) {
      remoteScalePercent = normalized
      measuredArrowHeightCapPx = null
      lastMeasuredBitmap = null
      postInvalidateOnAnimation()
    }
  }

  fun updateCursor(newState: CursorVisualState) {
    val bmp = newState.bitmap
    if (bmp != null && !bmp.isRecycled && bmp !== lastMeasuredBitmap) {
      lastMeasuredBitmap = bmp
      val w = bmp.width
      val h = bmp.height
      if (w in 8..256 && h in 8..256) {
        val needed = w * h
        if (pixelScratch.size < needed) {
          pixelScratch = IntArray(needed)
        }
        bmp.getPixels(pixelScratch, 0, w, 0, 0, w, h)
        WindowsArrowCursorGeometry.measureTopLeftArrowHeightPx(
          pixels = pixelScratch,
          width = w,
          height = h,
          hotX = newState.hotX,
          hotY = newState.hotY,
        )?.let { measuredH ->
          measuredArrowHeightCapPx = measuredH
        }
      }
    }
    state = newState
    postInvalidateOnAnimation()
  }

  override fun onDraw(canvas: Canvas) {
    super.onDraw(canvas)
    val s = state
    if (suppressedByDirectTouch || !s.visible || width <= 0 || height <= 0) return

    val scaleX = width.toFloat() / s.desktopWidth.coerceAtLeast(1)
    val scaleY = height.toFloat() / s.desktopHeight.coerceAtLeast(1)
    val drawX = s.x * scaleX
    val drawY = s.y * scaleY

    val bmp = s.bitmap
    if (bmp != null && !bmp.isRecycled) {
      val bmpScaleX = width.toFloat() / s.captureWidth.coerceAtLeast(1)
      val bmpScaleY = height.toFloat() / s.captureHeight.coerceAtLeast(1)
      dstRect.set(
        (drawX - s.hotX * bmpScaleX).roundToInt(),
        (drawY - s.hotY * bmpScaleY).roundToInt(),
        (drawX + (bmp.width - s.hotX) * bmpScaleX).roundToInt(),
        (drawY + (bmp.height - s.hotY) * bmpScaleY).roundToInt(),
      )
      canvas.drawBitmap(bmp, null, dstRect, cursorPaint)
    } else {
      val (polyScale, strokePx) = WindowsArrowCursorGeometry.computeMetrics(
        viewWidth = width,
        viewHeight = height,
        state = s,
        remoteScalePercent = remoteScalePercent,
        measuredHostArrowHeightCapPx = measuredArrowHeightCapPx,
      )
      WindowsArrowCursorGeometry.fillPath(
        originX = drawX,
        originY = drawY,
        polyScale = polyScale,
        strokePx = strokePx,
        path = arrowPath,
      )
      defaultStrokePaint.strokeWidth = strokePx
      canvas.drawPath(arrowPath, defaultFillPaint)
      canvas.drawPath(arrowPath, defaultStrokePaint)
    }
  }
}

internal object WindowsArrowCursorGeometry {
  // Exact centerline polygon from Windows C:\Windows\Cursors\arrow.svg (32x32 viewBox, stroke=1, miter=10),
  // flipped to screen Y-down coordinates with tip vertex 0 at (0, 0).
  val SVG_CENTERLINE_X = floatArrayOf(0.00000f, 0.00000f, 3.35907f, 5.61947f, 8.56419f, 6.53765f, 11.47212f)
  val SVG_CENTERLINE_Y = floatArrayOf(0.00000f, 15.79190f, 12.51613f, 17.14970f, 15.65657f, 11.53410f, 11.53410f)

  const val SVG_CENTERLINE_HEIGHT = 17.14970f
  const val SVG_STROKE_MITER = 10f
  const val TIP_MITER_SHIFT_X_PER_STROKE = 0.5000f
  const val TIP_MITER_SHIFT_Y_PER_STROKE = 1.2117f
  const val TOTAL_STROKE_HEIGHT_PAD_PER_STROKE = 1.7617f
  const val SVG_VISUAL_HEIGHT_AT_1X = SVG_CENTERLINE_HEIGHT + TOTAL_STROKE_HEIGHT_PAD_PER_STROKE

  const val DEFAULT_FALLBACK_SCALE_PCT = 125
  const val MIN_HEIGHT_PX = 16f
  const val MAX_HEIGHT_PX = 120f
  const val MIN_STROKE_PX = 0.95f
  const val MAX_STROKE_PX = 6.4f

  data class Metrics(
    val polyScale: Float,
    val strokePx: Float,
    val visualHeightPx: Float,
  )

  fun measureTopLeftArrowHeightPx(
    pixels: IntArray,
    width: Int,
    height: Int,
    hotX: Int,
    hotY: Int,
  ): Float? {
    if (width <= 0 || height <= 0 || pixels.size < width * height) return null
    val maxHotX = (width / 10).coerceAtLeast(2)
    val maxHotY = (height / 10).coerceAtLeast(2)
    if (hotX < 0 || hotY < 0 || hotX > maxHotX || hotY > maxHotY) return null

    var minX = Int.MAX_VALUE
    var maxX = -1
    var minY = Int.MAX_VALUE
    var maxY = -1
    for (y in 0 until height) {
      val rowOff = y * width
      for (x in 0 until width) {
        val alpha = (pixels[rowOff + x] ushr 24) and 0xFF
        if (alpha >= 64) {
          if (x < minX) minX = x
          if (x > maxX) maxX = x
          if (y < minY) minY = y
          if (y > maxY) maxY = y
        }
      }
    }
    if (maxX < minX || maxY < minY) return null
    val visW = maxX - minX + 1
    val visH = maxY - minY + 1
    if (visH < 12 || visW < 8 || visH.toFloat() < visW * 1.1f) return null
    return visH.toFloat()
  }

  fun computeMetrics(
    viewWidth: Int,
    viewHeight: Int,
    state: CursorVisualState,
    remoteScalePercent: Int = 0,
    measuredHostArrowHeightCapPx: Float? = null,
  ): Metrics {
    val capW = state.captureWidth.coerceAtLeast(1)
    val capH = state.captureHeight.coerceAtLeast(1)
    val captureScale = ((viewWidth.toFloat() / capW) + (viewHeight.toFloat() / capH)) * 0.5f
    val baseCaptureH = if (measuredHostArrowHeightCapPx != null && measuredHostArrowHeightCapPx > 0f) {
      measuredHostArrowHeightCapPx
    } else {
      val effectivePct = if (remoteScalePercent > 0) {
        remoteScalePercent.coerceIn(100, 500)
      } else {
        DEFAULT_FALLBACK_SCALE_PCT
      }
      SVG_VISUAL_HEIGHT_AT_1X * (effectivePct / 100f)
    }
    val visualH = (baseCaptureH * captureScale).coerceIn(MIN_HEIGHT_PX, MAX_HEIGHT_PX)
    val strokePx = (visualH / SVG_VISUAL_HEIGHT_AT_1X).coerceIn(MIN_STROKE_PX, MAX_STROKE_PX)
    val polyScale = ((visualH - TOTAL_STROKE_HEIGHT_PAD_PER_STROKE * strokePx) / SVG_CENTERLINE_HEIGHT)
      .coerceAtLeast(0.5f)
    return Metrics(polyScale = polyScale, strokePx = strokePx, visualHeightPx = visualH)
  }

  fun fillPath(
    originX: Float,
    originY: Float,
    polyScale: Float,
    strokePx: Float,
    path: Path,
  ) {
    val shiftX = originX + TIP_MITER_SHIFT_X_PER_STROKE * strokePx
    val shiftY = originY + TIP_MITER_SHIFT_Y_PER_STROKE * strokePx
    path.reset()
    for (i in SVG_CENTERLINE_X.indices) {
      val px = shiftX + SVG_CENTERLINE_X[i] * polyScale
      val py = shiftY + SVG_CENTERLINE_Y[i] * polyScale
      if (i == 0) {
        path.moveTo(px, py)
      } else {
        path.lineTo(px, py)
      }
    }
    path.close()
  }
}
