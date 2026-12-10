package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import kotlin.math.abs

/**
 * Pure stateful edge-gesture detector for direct-touch Android host sessions.
 *
 * Touches starting within the outer [EDGE_ZONE_FRACTION] margins are buffered briefly so inward
 * swipes trigger system navigation ([DirectStreamProtocol.SPECIAL_ANDROID_BACK],
 * [DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS], [DirectStreamProtocol.SPECIAL_ANDROID_HOME]),
 * while taps, long presses, outward/parallel drags, and multi-touch gestures flush the initial down
 * event cleanly to the remote stream without dropped input.
 */
class AndroidEdgeGestureDetector {
  enum class EdgeZone {
    NONE,
    LEFT,
    RIGHT,
    TOP,
    BOTTOM,
  }

  sealed interface EdgeGestureResult {
    data object PassThrough : EdgeGestureResult
    data object ConsumedBuffer : EdgeGestureResult
    data class TriggerNav(val specialAction: Int) : EdgeGestureResult
    data class FlushBufferedAndPass(
      val downPointerId: Int,
      val downXPx: Float,
      val downYPx: Float,
    ) : EdgeGestureResult
  }

  private enum class State {
    IDLE,
    BUFFERING,
    PASSTHROUGH,
    SWALLOWED_UNTIL_UP,
  }

  private var state: State = State.IDLE
  private var bufferedZone: EdgeZone = EdgeZone.NONE
  private var bufferedPointerId: Int = -1
  private var downX: Float = 0f
  private var downY: Float = 0f
  private var downTimeMs: Long = 0L

  fun reset() {
    state = State.IDLE
    bufferedZone = EdgeZone.NONE
    bufferedPointerId = -1
    downX = 0f
    downY = 0f
    downTimeMs = 0L
  }

  fun onTouchFrame(
    actionMasked: Int,
    pointerId: Int,
    pointerCount: Int,
    xPx: Float,
    yPx: Float,
    viewW: Int,
    viewH: Int,
    density: Float,
    eventTimeMs: Long,
  ): EdgeGestureResult {
    when (state) {
      State.IDLE -> {
        if (actionMasked == ACTION_DOWN && pointerCount == 1) {
          val zone = classifyEdgeZone(xPx, yPx, viewW, viewH)
          if (zone != EdgeZone.NONE) {
            state = State.BUFFERING
            bufferedZone = zone
            bufferedPointerId = pointerId
            downX = xPx
            downY = yPx
            downTimeMs = eventTimeMs
            return EdgeGestureResult.ConsumedBuffer
          }
        }
        state = if (actionMasked == ACTION_UP || actionMasked == ACTION_CANCEL) State.IDLE else State.PASSTHROUGH
        return EdgeGestureResult.PassThrough
      }

      State.PASSTHROUGH -> {
        if (pointerCount <= 1 && (actionMasked == ACTION_UP || actionMasked == ACTION_CANCEL)) {
          reset()
        }
        return EdgeGestureResult.PassThrough
      }

      State.SWALLOWED_UNTIL_UP -> {
        if (pointerCount <= 1 && (actionMasked == ACTION_UP || actionMasked == ACTION_CANCEL)) {
          reset()
        }
        return EdgeGestureResult.ConsumedBuffer
      }

      State.BUFFERING -> {
        if (actionMasked == ACTION_CANCEL) {
          reset()
          return EdgeGestureResult.PassThrough
        }

        if (pointerCount > 1 || actionMasked == ACTION_POINTER_DOWN || pointerId != bufferedPointerId) {
          return flushToPassthrough()
        }

        if ((eventTimeMs - downTimeMs) > MAX_BUFFER_MS) {
          return flushToPassthrough()
        }

        val dx = xPx - downX
        val dy = yPx - downY
        val (primary, cross, navAction) = when (bufferedZone) {
          EdgeZone.LEFT -> Triple(dx, abs(dy), DirectStreamProtocol.SPECIAL_ANDROID_BACK)
          EdgeZone.RIGHT -> Triple(-dx, abs(dy), DirectStreamProtocol.SPECIAL_ANDROID_BACK)
          EdgeZone.TOP -> Triple(dy, abs(dx), DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS)
          EdgeZone.BOTTOM -> Triple(-dy, abs(dx), DirectStreamProtocol.SPECIAL_ANDROID_HOME)
          EdgeZone.NONE -> return flushToPassthrough()
        }

        val safeDensity = density.coerceAtLeast(1f)
        val triggerPx = TRIGGER_DISTANCE_DP * safeDensity
        val escapePx = (triggerPx * 0.45f).coerceAtLeast(8f * safeDensity)

        if (primary >= triggerPx && primary >= cross * DIRECTION_RATIO) {
          reset()
          state = if (actionMasked == ACTION_UP) State.IDLE else State.SWALLOWED_UNTIL_UP
          return EdgeGestureResult.TriggerNav(navAction)
        }

        if (actionMasked == ACTION_UP) {
          val flush = EdgeGestureResult.FlushBufferedAndPass(
            downPointerId = bufferedPointerId,
            downXPx = downX,
            downYPx = downY,
          )
          reset()
          return flush
        }

        if (primary <= -escapePx || (cross >= escapePx && cross > abs(primary) * DIRECTION_RATIO)) {
          return flushToPassthrough()
        }

        return EdgeGestureResult.ConsumedBuffer
      }
    }
  }

  private fun flushToPassthrough(): EdgeGestureResult.FlushBufferedAndPass {
    val result = EdgeGestureResult.FlushBufferedAndPass(
      downPointerId = bufferedPointerId,
      downXPx = downX,
      downYPx = downY,
    )
    state = State.PASSTHROUGH
    bufferedZone = EdgeZone.NONE
    bufferedPointerId = -1
    return result
  }

  internal fun classifyEdgeZone(xPx: Float, yPx: Float, viewW: Int, viewH: Int): EdgeZone {
    if (viewW <= 0 || viewH <= 0) return EdgeZone.NONE
    val marginX = (viewW * EDGE_ZONE_FRACTION).coerceAtLeast(1f)
    val marginY = (viewH * EDGE_ZONE_FRACTION).coerceAtLeast(1f)

    var bestZone = EdgeZone.NONE
    var bestRatio = Float.MAX_VALUE
    if (xPx <= marginX) {
      val r = (xPx.coerceAtLeast(0f)) / marginX
      if (r < bestRatio) {
        bestRatio = r
        bestZone = EdgeZone.LEFT
      }
    }
    if (xPx >= viewW - marginX) {
      val r = ((viewW - xPx).coerceAtLeast(0f)) / marginX
      if (r < bestRatio) {
        bestRatio = r
        bestZone = EdgeZone.RIGHT
      }
    }
    if (yPx <= marginY) {
      val r = (yPx.coerceAtLeast(0f)) / marginY
      if (r < bestRatio) {
        bestRatio = r
        bestZone = EdgeZone.TOP
      }
    }
    if (yPx >= viewH - marginY) {
      val r = ((viewH - yPx).coerceAtLeast(0f)) / marginY
      if (r < bestRatio) {
        bestZone = EdgeZone.BOTTOM
      }
    }
    return bestZone
  }

  companion object {
    const val ACTION_DOWN = 0
    const val ACTION_UP = 1
    const val ACTION_MOVE = 2
    const val ACTION_CANCEL = 3
    const val ACTION_POINTER_DOWN = 5

    const val EDGE_ZONE_FRACTION = 0.032f
    const val TRIGGER_DISTANCE_DP = 32f
    const val MAX_BUFFER_MS = 180L
    const val DIRECTION_RATIO = 1.5f
  }
}

object AndroidBottomNavSwipeHelper {
  fun resolveTabIndex(xPx: Float, barWidthPx: Float): Int {
    val safeW = barWidthPx.coerceAtLeast(1f)
    val frac = (xPx / safeW).coerceIn(0f, 0.9999f)
    return when {
      frac < 1f / 3f -> 0
      frac < 2f / 3f -> 1
      else -> 2
    }
  }

  fun actionForTabIndex(tabIndex: Int): Int = when (tabIndex) {
    0 -> DirectStreamProtocol.SPECIAL_ANDROID_RECENTS
    1 -> DirectStreamProtocol.SPECIAL_ANDROID_HOME
    else -> DirectStreamProtocol.SPECIAL_ANDROID_BACK
  }

  fun computeCanvasStartPoint(
    downXPx: Float,
    canvasWidthPx: Int,
    canvasHeightPx: Int,
  ): Pair<Float, Float> {
    val maxX = (canvasWidthPx - 1).coerceAtLeast(0).toFloat()
    val maxY = (canvasHeightPx - 1).coerceAtLeast(0).toFloat()
    return downXPx.coerceIn(0f, maxX) to maxY
  }

  fun computeCanvasDragPoint(
    downYPx: Float,
    currentXPx: Float,
    currentYPx: Float,
    canvasWidthPx: Int,
    canvasHeightPx: Int,
  ): Pair<Float, Float> {
    val maxX = (canvasWidthPx - 1).coerceAtLeast(0).toFloat()
    val maxY = (canvasHeightPx - 1).coerceAtLeast(0).toFloat()
    val upwardTravelPx = (downYPx - currentYPx).coerceAtLeast(0f)
    return currentXPx.coerceIn(0f, maxX) to (maxY - upwardTravelPx).coerceIn(0f, maxY)
  }
}
