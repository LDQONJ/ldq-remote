package com.ldq.rdp.host

import android.content.Context
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.RectF
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.util.Log
import android.view.Gravity
import android.view.View
import android.view.WindowManager
import kotlin.math.min

/**
 * Non-touchable transparent system overlay used in Scheme 3 ("仅共享/指点") or when
 * Accessibility is disabled, rendering remote pointer position and animated tap/guide ripples
 * directly over any app without intercepting local user touch events.
 */
class AndroidHostGuideOverlay(context: Context) {
  private val appContext = context.applicationContext
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private var overlayView: GuideOverlayView? = null
  private var attached = false

  fun showPointer(x: Float, y: Float) {
    mainHandler.post {
      val view = ensureAttached() ?: return@post
      view.updatePointer(x, y)
    }
  }

  fun showRipple(x: Float, y: Float, label: String? = null, secondary: Boolean = false) {
    mainHandler.post {
      val view = ensureAttached() ?: return@post
      view.addRipple(x, y, label, secondary)
    }
  }

  fun clear() {
    mainHandler.post {
      overlayView?.clearAll()
    }
  }

  fun release() {
    mainHandler.post {
      detachLocked()
    }
  }

  private fun ensureAttached(): GuideOverlayView? {
    if (!Settings.canDrawOverlays(appContext)) {
      detachLocked()
      return null
    }
    overlayView?.let { if (attached) return it }

    val view = GuideOverlayView(appContext)
    val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
    } else {
      @Suppress("DEPRECATION")
      WindowManager.LayoutParams.TYPE_SYSTEM_OVERLAY
    }
    val params = WindowManager.LayoutParams(
      WindowManager.LayoutParams.MATCH_PARENT,
      WindowManager.LayoutParams.MATCH_PARENT,
      type,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
        layoutInDisplayCutoutMode =
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
      }
    }

    return runCatching {
      windowManager.addView(view, params)
      overlayView = view
      attached = true
      view
    }.onFailure { err ->
      Log.w(TAG, "Failed to attach guide overlay: ${err.message}")
      overlayView = null
      attached = false
    }.getOrNull()
  }

  private fun detachLocked() {
    val view = overlayView
    overlayView = null
    if (view != null && attached) {
      attached = false
      runCatching { windowManager.removeViewImmediate(view) }
    } else {
      attached = false
    }
  }

  private class GuideOverlayView(context: Context) : View(context) {
    private data class GuideRipple(
      val x: Float,
      val y: Float,
      val label: String?,
      val secondary: Boolean,
      val createdAtMs: Long,
    )

    private var pointerX: Float = -1f
    private var pointerY: Float = -1f
    private var pointerUpdatedMs: Long = 0L
    private val ripples = ArrayList<GuideRipple>(8)

    private val density = resources.displayMetrics.density
    private val pointerFillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.argb(225, 59, 130, 246)
    }
    private val pointerBorderPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.STROKE
      strokeWidth = 2.2f * density
      color = Color.WHITE
    }
    private val ringPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.STROKE
    }
    private val badgeBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.argb(210, 15, 23, 42)
    }
    private val badgeBorderPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.STROKE
      strokeWidth = 1.2f * density
    }
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      color = Color.WHITE
      textSize = 12f * density
      textAlign = Paint.Align.CENTER
      isFakeBoldText = true
    }
    private val arrowPath = Path()
    private val badgeRect = RectF()

    fun updatePointer(x: Float, y: Float) {
      pointerX = x
      pointerY = y
      pointerUpdatedMs = SystemClock.uptimeMillis()
      postInvalidateOnAnimation()
    }

    fun addRipple(x: Float, y: Float, label: String?, secondary: Boolean) {
      val now = SystemClock.uptimeMillis()
      pointerX = x
      pointerY = y
      pointerUpdatedMs = now
      ripples.add(
        GuideRipple(
          x = x,
          y = y,
          label = label?.takeIf { it.isNotBlank() },
          secondary = secondary,
          createdAtMs = now,
        )
      )
      if (ripples.size > 10) {
        ripples.removeAt(0)
      }
      postInvalidateOnAnimation()
    }

    fun clearAll() {
      pointerUpdatedMs = 0L
      ripples.clear()
      invalidate()
    }

    override fun onDraw(canvas: Canvas) {
      super.onDraw(canvas)
      val now = SystemClock.uptimeMillis()
      var keepAnimating = false

      // Prune expired ripples.
      val it = ripples.iterator()
      while (it.hasNext()) {
        val r = it.next()
        val age = now - r.createdAtMs
        if (age >= RIPPLE_DURATION_MS) {
          it.remove()
          continue
        }
        keepAnimating = true
        val t = (age.toFloat() / RIPPLE_DURATION_MS.toFloat()).coerceIn(0f, 1f)
        val alpha = ((1f - t) * 230f).toInt().coerceIn(0, 255)
        val baseColor = if (r.secondary) Color.rgb(245, 158, 11) else Color.rgb(34, 197, 94)

        val outerRadius = (12f + t * 34f) * density
        ringPaint.color = Color.argb(alpha, Color.red(baseColor), Color.green(baseColor), Color.blue(baseColor))
        ringPaint.strokeWidth = (3.0f - 1.6f * t) * density
        canvas.drawCircle(r.x, r.y, outerRadius, ringPaint)

        val innerT = min(1f, t * 1.4f)
        val innerAlpha = ((1f - innerT) * 240f).toInt().coerceIn(0, 255)
        ringPaint.color = Color.argb(innerAlpha, 255, 255, 255)
        ringPaint.strokeWidth = 1.8f * density
        canvas.drawCircle(r.x, r.y, (6f + innerT * 18f) * density, ringPaint)

        if (!r.label.isNullOrBlank()) {
          val labelAlpha = ((1f - (t * t)) * 255f).toInt().coerceIn(0, 255)
          badgeBgPaint.alpha = (labelAlpha * 0.85f).toInt()
          badgeBorderPaint.color = baseColor
          badgeBorderPaint.alpha = labelAlpha
          textPaint.alpha = labelAlpha

          val txtW = textPaint.measureText(r.label)
          val padH = 10f * density
          val pillW = txtW + padH * 2f
          val pillH = 26f * density
          val clampedX = r.x.coerceIn(pillW / 2f + 12f * density, width - pillW / 2f - 12f * density)
          val aboveY = r.y - 38f * density
          val topY = if (aboveY - pillH > 24f * density) aboveY - pillH else r.y + 30f * density

          badgeRect.set(clampedX - pillW / 2f, topY, clampedX + pillW / 2f, topY + pillH)
          canvas.drawRoundRect(badgeRect, 8f * density, 8f * density, badgeBgPaint)
          canvas.drawRoundRect(badgeRect, 8f * density, 8f * density, badgeBorderPaint)
          val textY = badgeRect.centerY() - (textPaint.descent() + textPaint.ascent()) / 2f
          canvas.drawText(r.label, clampedX, textY, textPaint)
        }
      }

      if (pointerUpdatedMs > 0L) {
        val pointerAge = now - pointerUpdatedMs
        if (pointerAge < POINTER_TTL_MS && pointerX >= 0f && pointerY >= 0f) {
          keepAnimating = true
          val fade = if (pointerAge > POINTER_FADE_START_MS) {
            1f - (pointerAge - POINTER_FADE_START_MS).toFloat() / (POINTER_TTL_MS - POINTER_FADE_START_MS).toFloat()
          } else {
            1f
          }
          val a = (fade * 240f).toInt().coerceIn(0, 255)
          pointerFillPaint.alpha = a
          pointerBorderPaint.alpha = a

          canvas.drawCircle(pointerX, pointerY, 8f * density, pointerFillPaint)
          canvas.drawCircle(pointerX, pointerY, 8f * density, pointerBorderPaint)

          // Draw subtle directional arrow tail below-right of the dot.
          arrowPath.reset()
          val s = 10f * density
          arrowPath.moveTo(pointerX + 2f * density, pointerY + 2f * density)
          arrowPath.lineTo(pointerX + 2f * density, pointerY + 2f * density + s * 1.15f)
          arrowPath.lineTo(pointerX + 2f * density + s * 0.42f, pointerY + 2f * density + s * 0.85f)
          arrowPath.lineTo(pointerX + 2f * density + s * 0.95f, pointerY + 2f * density + s * 0.85f)
          arrowPath.close()
          canvas.drawPath(arrowPath, pointerFillPaint)
          canvas.drawPath(arrowPath, pointerBorderPaint)
        } else if (pointerAge >= POINTER_TTL_MS) {
          pointerUpdatedMs = 0L
        }
      }

      if (keepAnimating) {
        postInvalidateOnAnimation()
      }
    }

    companion object {
      private const val RIPPLE_DURATION_MS = 1600L
      private const val POINTER_FADE_START_MS = 1800L
      private const val POINTER_TTL_MS = 2400L
    }
  }

  companion object {
    private const val TAG = "AndroidHostGuideOverlay"
  }
}
