package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import kotlin.math.roundToInt

/**
 * Pure Kotlin helper that synthesizes a pair of Windows `PT_TOUCH` contacts centered around the
 * remote cursor so two-finger touchpad pinch/spread gestures produce smooth, continuous native
 * DirectManipulation zoom in Windows apps (Edge/Chrome, Photos, PDF, Office, Maps, etc.).
 */
class SynthesizedTouchPinchSession {
  private var active: Boolean = false
  private var centerX: Float = 0f
  private var centerY: Float = 0f
  private var desktopW: Int = 0
  private var desktopH: Int = 0
  private var baseHalfSpanPx: Float = 0f
  private var lastLeftX: Int = 0
  private var lastRightX: Int = 0
  private var lastY: Int = 0

  val isActive: Boolean
    get() = active

  fun begin(
    cursorX: Int,
    cursorY: Int,
    desktopWidth: Int,
    desktopHeight: Int,
  ): List<DirectStreamProtocol.TouchContact> {
    if (desktopWidth < MIN_DESKTOP_DIM || desktopHeight < MIN_DESKTOP_DIM) {
      active = false
      return emptyList()
    }
    desktopW = desktopWidth
    desktopH = desktopHeight
    val minDim = minOf(desktopWidth, desktopHeight).toFloat()
    baseHalfSpanPx = (minDim * BASE_HALF_SPAN_RATIO).coerceIn(MIN_BASE_HALF_SPAN_PX, MAX_BASE_HALF_SPAN_PX)

    val safeMarginX = (baseHalfSpanPx + EDGE_PADDING_PX).coerceAtMost((desktopWidth - 1) * 0.45f)
    val safeMarginY = EDGE_PADDING_PX.coerceAtMost((desktopHeight - 1) * 0.45f)
    centerX = cursorX.toFloat().coerceIn(safeMarginX, (desktopWidth - 1) - safeMarginX)
    centerY = cursorY.toFloat().coerceIn(safeMarginY, (desktopHeight - 1) - safeMarginY)

    val (lx, rx, cy) = computeContactCoords(scaleFactor = 1.0f)
    lastLeftX = lx
    lastRightX = rx
    lastY = cy
    active = true
    return listOf(
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_LEFT,
        phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
        x = lx,
        y = cy,
      ),
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_RIGHT,
        phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
        x = rx,
        y = cy,
      ),
    )
  }

  fun update(scaleFactor: Float): List<DirectStreamProtocol.TouchContact> {
    if (!active) return emptyList()
    val (lx, rx, cy) = computeContactCoords(scaleFactor)
    if (lx == lastLeftX && rx == lastRightX && cy == lastY) {
      return emptyList()
    }
    lastLeftX = lx
    lastRightX = rx
    lastY = cy
    return listOf(
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_LEFT,
        phase = DirectStreamProtocol.TOUCH_PHASE_MOVE,
        x = lx,
        y = cy,
      ),
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_RIGHT,
        phase = DirectStreamProtocol.TOUCH_PHASE_MOVE,
        x = rx,
        y = cy,
      ),
    )
  }

  fun end(cancel: Boolean): List<DirectStreamProtocol.TouchContact> {
    if (!active) return emptyList()
    active = false
    val phase = if (cancel) DirectStreamProtocol.TOUCH_PHASE_CANCEL else DirectStreamProtocol.TOUCH_PHASE_UP
    return listOf(
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_LEFT,
        phase = phase,
        x = lastLeftX,
        y = lastY,
      ),
      DirectStreamProtocol.TouchContact(
        id = CONTACT_ID_RIGHT,
        phase = phase,
        x = lastRightX,
        y = lastY,
      ),
    )
  }

  private fun computeContactCoords(scaleFactor: Float): Triple<Int, Int, Int> {
    val maxReachX = minOf(centerX, (desktopW - 1) - centerX).coerceAtLeast(MIN_HALF_SPAN_PX)
    val clampedScale = scaleFactor.coerceIn(0.25f, 4.0f)
    val halfSpan = (baseHalfSpanPx * clampedScale).coerceIn(MIN_HALF_SPAN_PX, maxReachX)
    val lx = (centerX - halfSpan).roundToInt().coerceIn(0, desktopW - 1)
    val rx = (centerX + halfSpan).roundToInt().coerceIn(0, desktopW - 1)
    val cy = centerY.roundToInt().coerceIn(0, desktopH - 1)
    return Triple(lx, rx, cy)
  }

  companion object {
    internal const val CONTACT_ID_LEFT = 90
    internal const val CONTACT_ID_RIGHT = 91
    private const val MIN_DESKTOP_DIM = 120
    private const val BASE_HALF_SPAN_RATIO = 0.12f
    private const val MIN_BASE_HALF_SPAN_PX = 48f
    private const val MAX_BASE_HALF_SPAN_PX = 180f
    private const val MIN_HALF_SPAN_PX = 16f
    private const val EDGE_PADDING_PX = 24f
  }
}
