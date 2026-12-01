package com.ldq.rdp.ui.session

import android.content.Context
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

  private val cursorPaint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
  private val defaultFill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
    color = Color.WHITE
    style = Paint.Style.FILL
  }
  private val defaultStroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
    color = Color.rgb(15, 23, 42)
    style = Paint.Style.STROKE
    strokeWidth = 3f
  }
  private val arrowPath = Path()
  private val dstRect = Rect()

  init {
    isClickable = false
    isFocusable = false
  }

  fun updateCursor(newState: CursorVisualState) {
    state = newState
    postInvalidateOnAnimation()
  }

  override fun onDraw(canvas: Canvas) {
    super.onDraw(canvas)
    val s = state
    if (!s.visible || width <= 0 || height <= 0) return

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
      val sFactor = ((scaleX + scaleY) * 0.5f).coerceIn(0.45f, 1.0f)
      arrowPath.reset()
      arrowPath.moveTo(drawX, drawY)
      arrowPath.lineTo(drawX, drawY + 34f * sFactor)
      arrowPath.lineTo(drawX + 10f * sFactor, drawY + 25f * sFactor)
      arrowPath.lineTo(drawX + 20f * sFactor, drawY + 39f * sFactor)
      arrowPath.lineTo(drawX + 25f * sFactor, drawY + 36f * sFactor)
      arrowPath.lineTo(drawX + 15f * sFactor, drawY + 22f * sFactor)
      arrowPath.lineTo(drawX + 27f * sFactor, drawY + 22f * sFactor)
      arrowPath.close()
      defaultStroke.strokeWidth = (3f * sFactor).coerceAtLeast(1.5f)
      canvas.drawPath(arrowPath, defaultFill)
      canvas.drawPath(arrowPath, defaultStroke)
    }
  }
}
