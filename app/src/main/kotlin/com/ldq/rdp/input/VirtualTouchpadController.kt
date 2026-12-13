package com.ldq.rdp.input

import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Pure Kotlin state machine mapping Android multi-touch gestures to Windows precision touchpad
 * mouse actions and multitasking shortcuts.
 *
 * Supported gestures in [TouchInputMode.FULLSCREEN_TOUCHPAD]:
 * - Single-finger move: uniform constant-speed DPI-normalized relative pointer movement (shares [PointerCaptureController])
 * - Single-finger tap: immediate left click on release
 * - Single-finger double-tap: rapid two clicks -> native Windows double click
 * - Single-finger long press (>= 380ms stationary): haptic lock + left-button drag (with edge auto-pan)
 * - Two-finger tap: right click
 * - Two-finger pan: vertical/horizontal scroll with axis lock, sub-pixel accumulator, and inertial fling
 * - Two-finger pinch/spread: zoom via Ctrl + MouseWheel steps
 * - Three-finger tap: middle click
 * - Three-finger swipe: Up=Win+Tab, Down=Win+D, Right=Alt+Tab, Left=Alt+Shift+Tab
 */
class VirtualTouchpadController(
  private val pointerController: PointerCaptureController,
  private val sink: ActionSink,
  touchInputMode: TouchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
  naturalScroll: Boolean = true,
  density: Float = 2.0f,
) {

  data class TouchPoint(
    val id: Int,
    val xPx: Float,
    val yPx: Float,
  )

  enum class TouchAction {
    DOWN,
    POINTER_DOWN,
    MOVE,
    POINTER_UP,
    UP,
    CANCEL,
  }

  enum class HapticCue {
    TAP_CLICK,
    DRAG_LOCK,
    MULTI_GESTURE,
  }

  enum class RemoteShortcut {
    TASK_VIEW,
    SHOW_DESKTOP,
    ALT_TAB_NEXT,
    ALT_TAB_PREV,
    ZOOM_STEP_IN,
    ZOOM_STEP_OUT,
  }

  interface ActionSink {
    fun moveCursor(x: Int, y: Int)
    fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int)
    fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int)
    fun triggerShortcut(shortcut: RemoteShortcut)
    fun haptic(cue: HapticCue)
    fun scheduleTick(delayMs: Long)
    fun cancelTick()
  }

  private enum class ModeState {
    IDLE,
    WAIT_MULTI_OR_MOVE,
    ONE_FINGER_MOVE,
    LONG_PRESS_DRAG,
    TWO_FINGER_MAYBE,
    TWO_FINGER_SCROLL,
    TWO_FINGER_PINCH,
    THREE_FINGER_MAYBE,
    THREE_FINGER_SWIPE_DONE,
    MULTI_COOLDOWN,
    DIRECT_TOUCH_DRAG,
  }

  private enum class ScrollAxisLock {
    NONE,
    VERTICAL,
    HORIZONTAL,
    FREE,
  }

  var touchInputMode: TouchInputMode = touchInputMode
    private set

  var naturalScroll: Boolean = naturalScroll
    private set

  var density: Float = density.coerceAtLeast(0.75f)
  var viewWidthPx: Int = 0
  var viewHeightPx: Int = 0
  var externalPrimaryButtonHeld: Boolean = false

  private var mode: ModeState = ModeState.IDLE

  // Primary finger tracking
  private var primaryId: Int = -1
  private var primaryDownXPx: Float = 0f
  private var primaryDownYPx: Float = 0f
  private var primaryLastXPx: Float = 0f
  private var primaryLastYPx: Float = 0f
  private var downTimeMs: Long = 0L
  private var movedBeyondSlop: Boolean = false
  private var leftButtonDown: Boolean = false

  // Multi-finger tracking
  private var multiStartTimeMs: Long = 0L
  private val multiStartPoints = mutableMapOf<Int, TouchPoint>()
  private val multiLastPoints = mutableMapOf<Int, TouchPoint>()
  private var twoFingerStartCentroidXPx: Float = 0f
  private var twoFingerStartCentroidYPx: Float = 0f
  private var twoFingerLastCentroidXPx: Float = 0f
  private var twoFingerLastCentroidYPx: Float = 0f
  private var twoFingerStartSpanPx: Float = 0f
  private var twoFingerLastSpanPx: Float = 0f
  private var twoFingerCanTap: Boolean = false
  private var threeFingerCanTap: Boolean = false
  private var threeStartCentroidXPx: Float = 0f
  private var threeStartCentroidYPx: Float = 0f

  // Scroll & pinch state
  private var scrollAxisLock: ScrollAxisLock = ScrollAxisLock.NONE
  private var scrollTravelDp: Float = 0f
  private var scrollAccumX: Float = 0f
  private var scrollAccumY: Float = 0f
  private var scrollLastTimeMs: Long = 0L
  private var scrollVelXNotchPerSec: Float = 0f
  private var scrollVelYNotchPerSec: Float = 0f
  private var pinchAccumDp: Float = 0f

  // Timers / animation
  private var flingActive: Boolean = false
  private var lastTickTimeMs: Long = 0L

  val isDraggingWithLeftButton: Boolean
    get() = leftButtonDown

  fun updateConfig(mode: TouchInputMode, naturalScroll: Boolean, density: Float) {
    val modeChanged = this.touchInputMode != mode
    this.touchInputMode = mode
    this.naturalScroll = naturalScroll
    this.density = density.coerceAtLeast(0.75f)
    if (modeChanged) {
      reset()
    }
  }

  fun updateViewportSize(widthPx: Int, heightPx: Int) {
    viewWidthPx = widthPx.coerceAtLeast(0)
    viewHeightPx = heightPx.coerceAtLeast(0)
  }

  fun onTouch(
    action: TouchAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<TouchPoint>,
  ) {
    if (action == TouchAction.CANCEL) {
      reset()
      return
    }

    if (touchInputMode == TouchInputMode.DIRECT_TOUCH) {
      handleDirectTouch(action, changedPointerId, pointers)
      return
    }

    when (action) {
      TouchAction.DOWN -> handleDown(eventTimeMs, pointers.firstOrNull() ?: return)
      TouchAction.POINTER_DOWN -> handlePointerDown(eventTimeMs, changedPointerId, pointers)
      TouchAction.MOVE -> handleMove(eventTimeMs, pointers)
      TouchAction.POINTER_UP -> handlePointerUp(eventTimeMs, changedPointerId, pointers)
      TouchAction.UP -> handleUp(eventTimeMs, changedPointerId, pointers)
      TouchAction.CANCEL -> reset()
    }
  }

  fun onTick(nowMs: Long) {
    if (touchInputMode != TouchInputMode.FULLSCREEN_TOUCHPAD) return

    when (mode) {
      ModeState.WAIT_MULTI_OR_MOVE -> {
        val elapsed = nowMs - downTimeMs
        if (elapsed >= MULTI_PROMOTE_WINDOW_MS) {
          mode = ModeState.ONE_FINGER_MOVE
          if (!movedBeyondSlop) {
            val remaining = (LONG_PRESS_DRAG_MS - elapsed).coerceAtLeast(16L)
            sink.scheduleTick(remaining)
          }
        } else {
          sink.scheduleTick((MULTI_PROMOTE_WINDOW_MS - elapsed).coerceAtLeast(16L))
        }
      }

      ModeState.ONE_FINGER_MOVE -> {
        if (!movedBeyondSlop) {
          if (externalPrimaryButtonHeld) {
            return
          }
          val elapsed = nowMs - downTimeMs
          if (elapsed >= LONG_PRESS_DRAG_MS) {
            enterLongPressDrag(nowMs)
          } else {
            sink.scheduleTick((LONG_PRESS_DRAG_MS - elapsed).coerceAtLeast(16L))
          }
        }
      }

      ModeState.LONG_PRESS_DRAG -> {
        val dtMs = ((nowMs - lastTickTimeMs).takeIf { lastTickTimeMs > 0L } ?: FRAME_TICK_MS)
          .coerceIn(8L, 48L)
        lastTickTimeMs = nowMs
        if (applyEdgeAutoPan(dtMs)) {
          sink.scheduleTick(FRAME_TICK_MS)
        }
      }

      ModeState.IDLE -> {
        if (flingActive) {
          stepScrollFling(nowMs)
        }
      }

      else -> Unit
    }
  }

  fun reset() {
    sink.cancelTick()
    flingActive = false
    scrollVelXNotchPerSec = 0f
    scrollVelYNotchPerSec = 0f
    lastTickTimeMs = 0L

    if (leftButtonDown) {
      leftButtonDown = false
      sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = pointerController.cursorX, y = pointerController.cursorY)
    }

    mode = ModeState.IDLE
    primaryId = -1
    movedBeyondSlop = false
    multiStartPoints.clear()
    multiLastPoints.clear()
    twoFingerCanTap = false
    threeFingerCanTap = false
    scrollAxisLock = ScrollAxisLock.NONE
    scrollTravelDp = 0f
    scrollAccumX = 0f
    scrollAccumY = 0f
    pinchAccumDp = 0f
  }

  private fun handleDirectTouch(
    action: TouchAction,
    changedPointerId: Int,
    pointers: List<TouchPoint>,
  ) {
    val active = pointers.firstOrNull { it.id == primaryId } ?: pointers.firstOrNull() ?: return
    val vw = viewWidthPx
    val vh = viewHeightPx
    when (action) {
      TouchAction.DOWN -> {
        reset()
        primaryId = active.id
        mode = ModeState.DIRECT_TOUCH_DRAG
        val (rx, ry) = pointerController.moveAbsolute(active.xPx, active.yPx, vw, vh)
        sink.moveCursor(rx, ry)
        leftButtonDown = true
        sink.mouseButton(RdpMouseButton.LEFT, isDown = true, x = rx, y = ry)
      }
      TouchAction.MOVE -> {
        if (mode == ModeState.DIRECT_TOUCH_DRAG) {
          val (rx, ry) = pointerController.moveAbsolute(active.xPx, active.yPx, vw, vh)
          sink.moveCursor(rx, ry)
        }
      }
      TouchAction.POINTER_UP -> {
        if (mode == ModeState.DIRECT_TOUCH_DRAG && changedPointerId == primaryId && pointers.size <= 1) {
          val (rx, ry) = pointerController.moveAbsolute(active.xPx, active.yPx, vw, vh)
          leftButtonDown = false
          sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = rx, y = ry)
          mode = ModeState.IDLE
        }
      }
      TouchAction.UP -> {
        if (mode == ModeState.DIRECT_TOUCH_DRAG) {
          val (rx, ry) = pointerController.moveAbsolute(active.xPx, active.yPx, vw, vh)
          leftButtonDown = false
          sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = rx, y = ry)
        }
        mode = ModeState.IDLE
        primaryId = -1
      }
      else -> Unit
    }
  }

  private fun handleDown(eventTimeMs: Long, first: TouchPoint) {
    val wasButtonHeld = leftButtonDown
    if (wasButtonHeld) {
      leftButtonDown = false
      sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = pointerController.cursorX, y = pointerController.cursorY)
    }
    stopFling()
    sink.cancelTick()

    primaryId = first.id
    primaryDownXPx = first.xPx
    primaryDownYPx = first.yPx
    primaryLastXPx = first.xPx
    primaryLastYPx = first.yPx
    downTimeMs = eventTimeMs
    movedBeyondSlop = false

    multiStartPoints.clear()
    multiLastPoints.clear()
    multiStartPoints[first.id] = first
    multiLastPoints[first.id] = first
    twoFingerCanTap = false
    threeFingerCanTap = false

    mode = ModeState.WAIT_MULTI_OR_MOVE
    sink.scheduleTick(MULTI_PROMOTE_WINDOW_MS)
  }

  private fun handlePointerDown(
    eventTimeMs: Long,
    @Suppress("UNUSED_PARAMETER") changedPointerId: Int,
    pointers: List<TouchPoint>,
  ) {
    if (mode == ModeState.LONG_PRESS_DRAG) {
      // Ignore accidental palm or secondary touches while actively dragging a window/selection.
      return
    }

    val totalCount = pointers.size
    if (totalCount == 2) {
      val canPromoteFromOne =
        mode == ModeState.WAIT_MULTI_OR_MOVE ||
          (mode == ModeState.ONE_FINGER_MOVE &&
            !movedBeyondSlop &&
            (eventTimeMs - downTimeMs) <= LATE_MULTI_PROMOTE_WINDOW_MS)
      if (!canPromoteFromOne) {
        return
      }
      sink.cancelTick()
      val p0 = pointers[0]
      val p1 = pointers[1]
      multiStartTimeMs = eventTimeMs
      multiStartPoints.clear()
      multiLastPoints.clear()
      multiStartPoints[p0.id] = p0
      multiStartPoints[p1.id] = p1
      multiLastPoints[p0.id] = p0
      multiLastPoints[p1.id] = p1

      twoFingerStartCentroidXPx = (p0.xPx + p1.xPx) * 0.5f
      twoFingerStartCentroidYPx = (p0.yPx + p1.yPx) * 0.5f
      twoFingerLastCentroidXPx = twoFingerStartCentroidXPx
      twoFingerLastCentroidYPx = twoFingerStartCentroidYPx
      twoFingerStartSpanPx = hypot(p1.xPx - p0.xPx, p1.yPx - p0.yPx)
      twoFingerLastSpanPx = twoFingerStartSpanPx
      twoFingerCanTap = true
      threeFingerCanTap = false
      mode = ModeState.TWO_FINGER_MAYBE
      return
    }

    if (totalCount == 3) {
      val canPromoteFromTwo =
        mode == ModeState.TWO_FINGER_MAYBE &&
          (eventTimeMs - multiStartTimeMs) <= LATE_MULTI_PROMOTE_WINDOW_MS &&
          maxDisplacementDp(pointers.take(2)) < THREE_FINGER_TAP_SLOP_DP
      if (!canPromoteFromTwo) {
        if (mode == ModeState.TWO_FINGER_SCROLL || mode == ModeState.TWO_FINGER_PINCH) {
          return
        }
      }
      sink.cancelTick()
      multiStartTimeMs = eventTimeMs
      multiStartPoints.clear()
      multiLastPoints.clear()
      var sx = 0f
      var sy = 0f
      pointers.take(3).forEach { pt ->
        multiStartPoints[pt.id] = pt
        multiLastPoints[pt.id] = pt
        sx += pt.xPx
        sy += pt.yPx
      }
      threeStartCentroidXPx = sx / 3f
      threeStartCentroidYPx = sy / 3f
      twoFingerCanTap = false
      threeFingerCanTap = true
      mode = ModeState.THREE_FINGER_MAYBE
    }
  }

  private fun handleMove(eventTimeMs: Long, pointers: List<TouchPoint>) {
    when (mode) {
      ModeState.WAIT_MULTI_OR_MOVE,
      ModeState.ONE_FINGER_MOVE -> {
        val p = pointers.firstOrNull { it.id == primaryId } ?: pointers.firstOrNull() ?: return
        val distFromDownDp = hypot(p.xPx - primaryDownXPx, p.yPx - primaryDownYPx) / density
        if (!movedBeyondSlop && distFromDownDp >= TOUCH_SLOP_DP) {
          movedBeyondSlop = true
          mode = ModeState.ONE_FINGER_MOVE
          sink.cancelTick()
        } else if (mode == ModeState.WAIT_MULTI_OR_MOVE && (eventTimeMs - downTimeMs) >= MULTI_PROMOTE_WINDOW_MS) {
          mode = ModeState.ONE_FINGER_MOVE
          val remaining = (LONG_PRESS_DRAG_MS - (eventTimeMs - downTimeMs)).coerceAtLeast(16L)
          sink.scheduleTick(remaining)
        }

        if (movedBeyondSlop) {
          moveTouchpadCursorByPixels(p.xPx - primaryLastXPx, p.yPx - primaryLastYPx)
        }
        primaryLastXPx = p.xPx
        primaryLastYPx = p.yPx
      }

      ModeState.LONG_PRESS_DRAG -> {
        val p = pointers.firstOrNull { it.id == primaryId } ?: return
        moveTouchpadCursorByPixels(p.xPx - primaryLastXPx, p.yPx - primaryLastYPx)
        primaryLastXPx = p.xPx
        primaryLastYPx = p.yPx
        lastTickTimeMs = eventTimeMs
        if (isNearEdge(p)) {
          sink.scheduleTick(FRAME_TICK_MS)
        } else {
          sink.cancelTick()
        }
      }

      ModeState.TWO_FINGER_MAYBE -> {
        if (pointers.size < 2) {
          val rem = pointers.firstOrNull() ?: return
          val start = multiStartPoints[rem.id]
          if (start != null && hypot(rem.xPx - start.xPx, rem.yPx - start.yPx) / density >= TWO_FINGER_TAP_SLOP_DP) {
            twoFingerCanTap = false
            mode = ModeState.MULTI_COOLDOWN
          }
          return
        }
        val activeIds = multiStartPoints.keys.toList()
        val p0 = pointers.firstOrNull { it.id == activeIds.getOrNull(0) } ?: pointers[0]
        val p1 = pointers.firstOrNull { it.id == activeIds.getOrNull(1) } ?: pointers[1]
        val s0 = multiStartPoints[p0.id] ?: p0
        val s1 = multiStartPoints[p1.id] ?: p1

        val d0x = p0.xPx - s0.xPx
        val d0y = p0.yPx - s0.yPx
        val d1x = p1.xPx - s1.xPx
        val d1y = p1.yPx - s1.yPx
        val maxDispDp = maxOf(hypot(d0x, d0y), hypot(d1x, d1y)) / density
        val centroidX = (p0.xPx + p1.xPx) * 0.5f
        val centroidY = (p0.yPx + p1.yPx) * 0.5f
        val centroidDispDp = hypot(centroidX - twoFingerStartCentroidXPx, centroidY - twoFingerStartCentroidYPx) / density

        val curSpan = hypot(p1.xPx - p0.xPx, p1.yPx - p0.yPx)
        val spanDeltaDp = abs(curSpan - twoFingerStartSpanPx) / density
        val spanRatio = if (twoFingerStartSpanPx > 1f) curSpan / twoFingerStartSpanPx else 1f
        val dot = (d0x * d1x) + (d0y * d1y)

        if (maxDispDp >= TWO_FINGER_TAP_SLOP_DP) {
          twoFingerCanTap = false
        }

        if (spanDeltaDp >= PINCH_START_SPAN_DELTA_DP &&
          (spanRatio >= PINCH_START_RATIO_MAX || spanRatio <= PINCH_START_RATIO_MIN) &&
          dot < 0f
        ) {
          twoFingerCanTap = false
          val rawDeltaDp = (curSpan - twoFingerStartSpanPx) / density
          val deadzoneOffset = (PINCH_START_SPAN_DELTA_DP - PINCH_STEP_SPAN_DP).coerceAtLeast(0f)
          pinchAccumDp = if (rawDeltaDp > 0f) rawDeltaDp - deadzoneOffset else rawDeltaDp + deadzoneOffset
          mode = ModeState.TWO_FINGER_PINCH
          emitPendingPinchSteps()
        } else if (centroidDispDp >= TWO_FINGER_SCROLL_START_DP || (maxDispDp >= TWO_FINGER_SCROLL_START_DP && dot >= 0f)) {
          twoFingerCanTap = false
          scrollAxisLock = ScrollAxisLock.NONE
          scrollTravelDp = 0f
          scrollAccumX = 0f
          scrollAccumY = 0f
          scrollVelXNotchPerSec = 0f
          scrollVelYNotchPerSec = 0f
          scrollLastTimeMs = eventTimeMs
          mode = ModeState.TWO_FINGER_SCROLL
          processTwoFingerScrollMove(eventTimeMs, centroidX, centroidY)
        }

        multiLastPoints[p0.id] = p0
        multiLastPoints[p1.id] = p1
        twoFingerLastCentroidXPx = centroidX
        twoFingerLastCentroidYPx = centroidY
        twoFingerLastSpanPx = curSpan
      }

      ModeState.TWO_FINGER_SCROLL -> {
        if (pointers.size < 2) {
          mode = ModeState.MULTI_COOLDOWN
          return
        }
        val activeIds = multiStartPoints.keys.toList()
        val p0 = pointers.firstOrNull { it.id == activeIds.getOrNull(0) } ?: pointers[0]
        val p1 = pointers.firstOrNull { it.id == activeIds.getOrNull(1) } ?: pointers[1]
        val centroidX = (p0.xPx + p1.xPx) * 0.5f
        val centroidY = (p0.yPx + p1.yPx) * 0.5f
        processTwoFingerScrollMove(eventTimeMs, centroidX, centroidY)
        twoFingerLastCentroidXPx = centroidX
        twoFingerLastCentroidYPx = centroidY
        multiLastPoints[p0.id] = p0
        multiLastPoints[p1.id] = p1
      }

      ModeState.TWO_FINGER_PINCH -> {
        if (pointers.size < 2) {
          mode = ModeState.MULTI_COOLDOWN
          return
        }
        val activeIds = multiStartPoints.keys.toList()
        val p0 = pointers.firstOrNull { it.id == activeIds.getOrNull(0) } ?: pointers[0]
        val p1 = pointers.firstOrNull { it.id == activeIds.getOrNull(1) } ?: pointers[1]
        val curSpan = hypot(p1.xPx - p0.xPx, p1.yPx - p0.yPx)
        pinchAccumDp += (curSpan - twoFingerLastSpanPx) / density
        twoFingerLastSpanPx = curSpan
        emitPendingPinchSteps()
      }

      ModeState.THREE_FINGER_MAYBE -> {
        if (maxDisplacementDp(pointers.take(3)) >= THREE_FINGER_TAP_SLOP_DP) {
          threeFingerCanTap = false
        }
        if (pointers.size < 3) {
          if (!threeFingerCanTap) {
            mode = ModeState.MULTI_COOLDOWN
          }
          return
        }
        val tracked = pointers.take(3)
        var sx = 0f
        var sy = 0f
        tracked.forEach {
          sx += it.xPx
          sy += it.yPx
        }
        val cdxDp = ((sx / 3f) - threeStartCentroidXPx) / density
        val cdyDp = ((sy / 3f) - threeStartCentroidYPx) / density
        if (hypot(cdxDp, cdyDp) >= THREE_FINGER_SWIPE_DP) {
          threeFingerCanTap = false
          val shortcut = if (abs(cdyDp) >= abs(cdxDp)) {
            if (cdyDp < 0f) RemoteShortcut.TASK_VIEW else RemoteShortcut.SHOW_DESKTOP
          } else {
            if (cdxDp > 0f) RemoteShortcut.ALT_TAB_NEXT else RemoteShortcut.ALT_TAB_PREV
          }
          sink.haptic(HapticCue.MULTI_GESTURE)
          sink.triggerShortcut(shortcut)
          mode = ModeState.THREE_FINGER_SWIPE_DONE
        }
      }

      ModeState.IDLE,
      ModeState.THREE_FINGER_SWIPE_DONE,
      ModeState.MULTI_COOLDOWN,
      ModeState.DIRECT_TOUCH_DRAG -> Unit
    }
  }

  private fun handlePointerUp(eventTimeMs: Long, changedPointerId: Int, pointers: List<TouchPoint>) {
    when (mode) {
      ModeState.LONG_PRESS_DRAG -> {
        if (changedPointerId == primaryId) {
          if (leftButtonDown) {
            leftButtonDown = false
            sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = pointerController.cursorX, y = pointerController.cursorY)
          }
          sink.cancelTick()
          mode = ModeState.MULTI_COOLDOWN
        }
      }

      ModeState.WAIT_MULTI_OR_MOVE,
      ModeState.ONE_FINGER_MOVE -> {
        if (changedPointerId == primaryId) {
          sink.cancelTick()
          mode = ModeState.MULTI_COOLDOWN
        }
      }

      ModeState.TWO_FINGER_MAYBE -> {
        if ((eventTimeMs - multiStartTimeMs) > MULTI_TAP_MAX_MS) {
          twoFingerCanTap = false
          mode = ModeState.MULTI_COOLDOWN
        }
      }

      ModeState.TWO_FINGER_SCROLL -> {
        if (pointers.size <= 2) {
          maybeStartScrollFling(eventTimeMs)
          mode = ModeState.MULTI_COOLDOWN
        }
      }

      ModeState.THREE_FINGER_MAYBE -> {
        if ((eventTimeMs - multiStartTimeMs) > MULTI_TAP_MAX_MS) {
          threeFingerCanTap = false
          mode = ModeState.MULTI_COOLDOWN
        }
      }

      ModeState.TWO_FINGER_PINCH,
      ModeState.THREE_FINGER_SWIPE_DONE -> {
        mode = ModeState.MULTI_COOLDOWN
      }

      ModeState.IDLE,
      ModeState.MULTI_COOLDOWN,
      ModeState.DIRECT_TOUCH_DRAG -> Unit
    }
  }

  private fun handleUp(eventTimeMs: Long, @Suppress("UNUSED_PARAMETER") changedPointerId: Int, @Suppress("UNUSED_PARAMETER") pointers: List<TouchPoint>) {
    when (mode) {
      ModeState.WAIT_MULTI_OR_MOVE,
      ModeState.ONE_FINGER_MOVE -> {
        sink.cancelTick()
        if (!movedBeyondSlop && (eventTimeMs - downTimeMs) <= SINGLE_TAP_MAX_MS) {
          val x = pointerController.cursorX
          val y = pointerController.cursorY
          sink.haptic(HapticCue.TAP_CLICK)
          sink.mouseButton(RdpMouseButton.LEFT, isDown = true, x = x, y = y)
          sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = x, y = y)
        }
      }

      ModeState.LONG_PRESS_DRAG -> {
        sink.cancelTick()
        if (leftButtonDown) {
          leftButtonDown = false
          sink.mouseButton(RdpMouseButton.LEFT, isDown = false, x = pointerController.cursorX, y = pointerController.cursorY)
        }
      }

      ModeState.TWO_FINGER_MAYBE -> {
        if (twoFingerCanTap && (eventTimeMs - multiStartTimeMs) <= MULTI_TAP_MAX_MS) {
          val x = pointerController.cursorX
          val y = pointerController.cursorY
          sink.haptic(HapticCue.MULTI_GESTURE)
          sink.mouseButton(RdpMouseButton.RIGHT, isDown = true, x = x, y = y)
          sink.mouseButton(RdpMouseButton.RIGHT, isDown = false, x = x, y = y)
        }
      }

      ModeState.THREE_FINGER_MAYBE -> {
        if (threeFingerCanTap && (eventTimeMs - multiStartTimeMs) <= MULTI_TAP_MAX_MS) {
          val x = pointerController.cursorX
          val y = pointerController.cursorY
          sink.haptic(HapticCue.MULTI_GESTURE)
          sink.mouseButton(RdpMouseButton.MIDDLE, isDown = true, x = x, y = y)
          sink.mouseButton(RdpMouseButton.MIDDLE, isDown = false, x = x, y = y)
        }
      }

      ModeState.TWO_FINGER_SCROLL -> maybeStartScrollFling(eventTimeMs)
      else -> Unit
    }

    mode = ModeState.IDLE
    primaryId = -1
    movedBeyondSlop = false
    multiStartPoints.clear()
    multiLastPoints.clear()
    twoFingerCanTap = false
    threeFingerCanTap = false
    if (flingActive) {
      lastTickTimeMs = eventTimeMs
      sink.scheduleTick(FRAME_TICK_MS)
    }
  }

  private fun enterLongPressDrag(nowMs: Long) {
    if (leftButtonDown || externalPrimaryButtonHeld) return
    mode = ModeState.LONG_PRESS_DRAG
    lastTickTimeMs = nowMs
    leftButtonDown = true
    sink.haptic(HapticCue.DRAG_LOCK)
    sink.mouseButton(RdpMouseButton.LEFT, isDown = true, x = pointerController.cursorX, y = pointerController.cursorY)
  }

  private fun moveTouchpadCursorByPixels(dxPx: Float, dyPx: Float) {
    val dxDp = dxPx / density
    val dyDp = dyPx / density
    if (hypot(dxDp, dyDp) < 0.001f) return

    val baseDesktopPxPerDp = pointerController.desktopWidth.coerceAtLeast(1280) / REFERENCE_TRACKPAD_WIDTH_DP
    val scale = baseDesktopPxPerDp * computePointerGain()
    val (x, y) = pointerController.moveTouchpadRelative(dxDp * scale, dyDp * scale)
    sink.moveCursor(x, y)
  }

  private fun processTwoFingerScrollMove(eventTimeMs: Long, centroidXPx: Float, centroidYPx: Float) {
    val dxDp = (centroidXPx - twoFingerLastCentroidXPx) / density
    val dyDp = (centroidYPx - twoFingerLastCentroidYPx) / density
    if (abs(dxDp) < 0.001f && abs(dyDp) < 0.001f) return

    scrollTravelDp += hypot(dxDp, dyDp)
    if (scrollAxisLock == ScrollAxisLock.NONE && scrollTravelDp >= SCROLL_AXIS_LOCK_TRAVEL_DP) {
      val totalDx = abs(centroidXPx - twoFingerStartCentroidXPx)
      val totalDy = abs(centroidYPx - twoFingerStartCentroidYPx)
      scrollAxisLock = when {
        totalDy >= totalDx * SCROLL_AXIS_LOCK_RATIO -> ScrollAxisLock.VERTICAL
        totalDx >= totalDy * SCROLL_AXIS_LOCK_RATIO -> ScrollAxisLock.HORIZONTAL
        else -> ScrollAxisLock.FREE
      }
    }

    val gatedDxDp = if (scrollAxisLock == ScrollAxisLock.VERTICAL) 0f else dxDp
    val gatedDyDp = if (scrollAxisLock == ScrollAxisLock.HORIZONTAL) 0f else dyDp

    // Windows MOUSEEVENTF_WHEEL (+ = scroll UP, - = scroll DOWN).
    // Natural scroll matches physical content dragging: finger UP (dyDp < 0) sends negative wheel.
    val stepY = if (naturalScroll) gatedDyDp / SCROLL_DP_PER_NOTCH else -gatedDyDp / SCROLL_DP_PER_NOTCH
    val stepX = if (naturalScroll) -gatedDxDp / SCROLL_DP_PER_NOTCH else gatedDxDp / SCROLL_DP_PER_NOTCH

    val dtSec = ((eventTimeMs - scrollLastTimeMs).coerceIn(4L, 50L)) / 1000f
    scrollLastTimeMs = eventTimeMs
    val instVx = stepX / dtSec
    val instVy = stepY / dtSec
    scrollVelXNotchPerSec = scrollVelXNotchPerSec * 0.45f + instVx * 0.55f
    scrollVelYNotchPerSec = scrollVelYNotchPerSec * 0.45f + instVy * 0.55f

    accumulateAndDispatchScroll(stepX, stepY)
  }

  private fun emitPendingPinchSteps() {
    while (abs(pinchAccumDp) >= PINCH_STEP_SPAN_DP) {
      if (pinchAccumDp > 0f) {
        pinchAccumDp -= PINCH_STEP_SPAN_DP
        sink.triggerShortcut(RemoteShortcut.ZOOM_STEP_IN)
      } else {
        pinchAccumDp += PINCH_STEP_SPAN_DP
        sink.triggerShortcut(RemoteShortcut.ZOOM_STEP_OUT)
      }
    }
  }

  private fun accumulateAndDispatchScroll(stepX: Float, stepY: Float) {
    scrollAccumX += stepX
    scrollAccumY += stepY

    val emitX = if (abs(scrollAccumX) >= MIN_SCROLL_DISPATCH_NOTCH) quantizeWheelSteps(scrollAccumX) else 0f
    val emitY = if (abs(scrollAccumY) >= MIN_SCROLL_DISPATCH_NOTCH) quantizeWheelSteps(scrollAccumY) else 0f

    if (emitX != 0f || emitY != 0f) {
      scrollAccumX -= emitX
      scrollAccumY -= emitY
      sink.scroll(emitX, emitY, pointerController.cursorX, pointerController.cursorY)
    }
  }

  private fun maybeStartScrollFling(eventTimeMs: Long) {
    val recent = (eventTimeMs - scrollLastTimeMs) <= 80L
    val speedDp = hypot(scrollVelXNotchPerSec, scrollVelYNotchPerSec) * SCROLL_DP_PER_NOTCH
    if (recent && speedDp >= FLING_MIN_SPEED_DP_SEC) {
      flingActive = true
    } else {
      stopFling()
    }
  }

  private fun stepScrollFling(nowMs: Long) {
    val dtMs = ((nowMs - lastTickTimeMs).takeIf { lastTickTimeMs > 0L } ?: FRAME_TICK_MS)
      .coerceIn(8L, 48L)
    lastTickTimeMs = nowMs

    val dtSec = dtMs / 1000f
    val stepX = scrollVelXNotchPerSec * dtSec
    val stepY = scrollVelYNotchPerSec * dtSec
    accumulateAndDispatchScroll(stepX, stepY)

    val damping = exp(kotlin.math.ln(FLING_FRICTION_PER_16MS.toDouble()) * (dtMs / 16.0)).toFloat()
    scrollVelXNotchPerSec *= damping
    scrollVelYNotchPerSec *= damping

    val remainingDpPerSec = hypot(scrollVelXNotchPerSec, scrollVelYNotchPerSec) * SCROLL_DP_PER_NOTCH
    if (remainingDpPerSec < FLING_STOP_SPEED_DP_SEC) {
      stopFling()
    } else {
      sink.scheduleTick(FRAME_TICK_MS)
    }
  }

  private fun stopFling() {
    flingActive = false
    scrollVelXNotchPerSec = 0f
    scrollVelYNotchPerSec = 0f
  }

  private fun isNearEdge(p: TouchPoint): Boolean {
    if (viewWidthPx <= 0 || viewHeightPx <= 0) return false
    val marginPx = EDGE_PAN_ZONE_DP * density
    return p.xPx < marginPx || p.xPx > viewWidthPx - marginPx ||
      p.yPx < marginPx || p.yPx > viewHeightPx - marginPx
  }

  private fun applyEdgeAutoPan(dtMs: Long): Boolean {
    if (viewWidthPx <= 0 || viewHeightPx <= 0) return false
    val marginPx = EDGE_PAN_ZONE_DP * density
    var ex = 0f
    var ey = 0f
    if (primaryLastXPx < marginPx) {
      ex = -((marginPx - primaryLastXPx) / marginPx).coerceIn(0f, 1f)
    } else if (primaryLastXPx > viewWidthPx - marginPx) {
      ex = ((primaryLastXPx - (viewWidthPx - marginPx)) / marginPx).coerceIn(0f, 1f)
    }
    if (primaryLastYPx < marginPx) {
      ey = -((marginPx - primaryLastYPx) / marginPx).coerceIn(0f, 1f)
    } else if (primaryLastYPx > viewHeightPx - marginPx) {
      ey = ((primaryLastYPx - (viewHeightPx - marginPx)) / marginPx).coerceIn(0f, 1f)
    }
    if (ex == 0f && ey == 0f) return false

    val factor = (dtMs / 16f) * EDGE_PAN_MAX_DP_PER_TICK
    val baseDesktopPxPerDp = pointerController.desktopWidth.coerceAtLeast(1280) / REFERENCE_TRACKPAD_WIDTH_DP
    val (x, y) = pointerController.moveTouchpadRelative(ex * factor * baseDesktopPxPerDp, ey * factor * baseDesktopPxPerDp)
    sink.moveCursor(x, y)
    return true
  }

  private fun maxDisplacementDp(pointers: List<TouchPoint>): Float {
    var maxDp = 0f
    pointers.forEach { p ->
      val s = multiStartPoints[p.id] ?: return@forEach
      val dp = hypot(p.xPx - s.xPx, p.yPx - s.yPx) / density
      if (dp > maxDp) maxDp = dp
    }
    return maxDp
  }

  companion object {
    internal const val TOUCH_SLOP_DP = 8f
    internal const val MULTI_PROMOTE_WINDOW_MS = 80L
    internal const val LATE_MULTI_PROMOTE_WINDOW_MS = 120L
    internal const val LONG_PRESS_DRAG_MS = 380L
    internal const val SINGLE_TAP_MAX_MS = 260L
    internal const val MULTI_TAP_MAX_MS = 280L

    internal const val TWO_FINGER_TAP_SLOP_DP = 10f
    internal const val TWO_FINGER_SCROLL_START_DP = 11f
    internal const val THREE_FINGER_TAP_SLOP_DP = 12f
    internal const val THREE_FINGER_SWIPE_DP = 36f

    internal const val PINCH_START_SPAN_DELTA_DP = 24f
    internal const val PINCH_START_RATIO_MAX = 1.18f
    internal const val PINCH_START_RATIO_MIN = 0.85f
    internal const val PINCH_STEP_SPAN_DP = 18f

    internal const val SCROLL_DP_PER_NOTCH = 36f
    internal const val SCROLL_AXIS_LOCK_TRAVEL_DP = 16f
    internal const val SCROLL_AXIS_LOCK_RATIO = 2.0f
    internal const val MIN_SCROLL_DISPATCH_NOTCH = 0.10f

    internal const val FLING_MIN_SPEED_DP_SEC = 240f
    internal const val FLING_STOP_SPEED_DP_SEC = 45f
    internal const val FLING_FRICTION_PER_16MS = 0.89f
    internal const val FRAME_TICK_MS = 16L

    internal const val EDGE_PAN_ZONE_DP = 18f
    internal const val EDGE_PAN_MAX_DP_PER_TICK = 5.0f
    internal const val REFERENCE_TRACKPAD_WIDTH_DP = 1400f
    internal const val UNIFORM_POINTER_GAIN = 1.0f

    /**
     * Constant 1:1 linear gain so full-screen trackpad pointer movement stays strictly
     * proportional to finger displacement regardless of swipe velocity.
     */
    internal fun computePointerGain(@Suppress("UNUSED_PARAMETER") speedDpPerSec: Float = 0f): Float =
      UNIFORM_POINTER_GAIN

    private fun quantizeWheelSteps(steps: Float): Float {
      val wheelUnits = (steps * 120f).roundToInt()
      return if (wheelUnits == 0) 0f else (wheelUnits / 120f)
    }
  }
}
