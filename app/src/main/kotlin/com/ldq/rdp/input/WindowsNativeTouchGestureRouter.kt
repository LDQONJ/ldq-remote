package com.ldq.rdp.input

import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Pure Kotlin gesture router for Windows Native Touch mode.
 *
 * Uses a brief lead-in buffer (`60ms` for 1 finger, `160ms` hold / immediate motion split for 2 fingers)
 * so overlapping Windows touch & desktop gestures never fight each other:
 *
 * - **1 finger**: Passes through to Windows `InjectTouchInput` (`PT_TOUCH`) with a small `5.5dp`
 *   stationary deadzone so finger micro-tremor during long-press (taskbar context menu, browser
 *   text selection) never breaks Windows hold recognition.
 * - **2 fingers spread/pinch**: Flushes both contacts to Windows `InjectTouchInput` for native
 *   DirectManipulation smooth pinch-to-zoom and rotation.
 * - **2 fingers parallel slide**: Emits high-precision inertial mouse wheel scrolling at the two-finger
 *   centroid without sending `WM_POINTERDOWN`, enabling smooth scrolling without accidental text
 *   selection in apps that lack Windows touch-scroll support (JetBrains IDEA, TUI terminals, legacy Win32).
 * - **2-finger tap**: Instant right-click at the two-finger centroid.
 * - **3 fingers** (buffered before any 1-2 finger contact reaches Windows, preventing spurious browser
 *   two-finger right-click menus):
 *   - Tap: Windows Search (`Win + S`)
 *   - Swipe up / down: Task View (`Win + Tab`) / Show Desktop (`Win + D`)
 *   - Swipe left / right: Interactive live App Switcher (`Alt` held + stepped `Tab` / `Shift+Tab`)
 * - **4 fingers**:
 *   - Tap: Notification Center (`Win + N`)
 *   - Swipe up / down: Task View / Show Desktop
 *   - Swipe left / right: Switch Virtual Desktop (`Ctrl + Win + Right / Left`)
 */
class WindowsNativeTouchGestureRouter(
  private val sink: GestureSink,
  gesturesEnabled: Boolean = true,
  naturalScroll: Boolean = true,
  density: Float = 2.0f,
) {

  data class PointerSample(
    val id: Int,
    val xPx: Float,
    val yPx: Float,
  )

  enum class Action {
    DOWN,
    POINTER_DOWN,
    MOVE,
    POINTER_UP,
    UP,
    CANCEL,
  }

  enum class SystemGesture {
    SEARCH,
    TASK_VIEW,
    SHOW_DESKTOP,
    NOTIFICATION_CENTER,
    VIRTUAL_DESKTOP_NEXT,
    VIRTUAL_DESKTOP_PREV,
  }

  interface GestureSink {
    fun emitNativeTouchFrame(action: Action, actionIndex: Int, pointers: List<PointerSample>)
    fun cancelActiveNativeContacts()
    fun triggerRightClickAt(viewXPx: Float, viewYPx: Float)
    fun emitWheelScrollAt(viewXPx: Float, viewYPx: Float, deltaX: Float, deltaY: Float)
    fun onSystemGesture(gesture: SystemGesture)
    fun onAppSwitcherBegin(forward: Boolean)
    fun onAppSwitcherStep(forward: Boolean)
    fun onAppSwitcherEnd(cancel: Boolean)
    fun onHaptic()
    fun scheduleTick(delayMs: Long)
    fun cancelTick()
  }

  private enum class State {
    IDLE,
    BUFFER_ONE_FINGER,
    BUFFER_TWO_FINGER,
    NATIVE_SINGLE_ACTIVE,
    NATIVE_MULTI_LOCKED,
    TWO_FINGER_WHEEL_SCROLL,
    THREE_FINGER_MAYBE,
    THREE_FINGER_APP_SWITCH,
    FOUR_FINGER_MAYBE,
    COOLDOWN,
  }

  private enum class ScrollAxisLock {
    NONE,
    VERTICAL,
    HORIZONTAL,
    FREE,
  }

  var gesturesEnabled: Boolean = gesturesEnabled
    private set

  var naturalScroll: Boolean = naturalScroll
    private set

  var density: Float = density.coerceAtLeast(0.75f)

  private var state: State = State.IDLE
  private var gestureStartTimeMs: Long = 0L

  // Single-finger buffer & hold stabilizer
  private var bufferedDown0: PointerSample? = null
  private var singleStabilized: Boolean = false
  private var singleAnchor: PointerSample? = null

  // Two-finger buffer & wheel scroll state
  private var twoStartP0: PointerSample? = null
  private var twoStartP1: PointerSample? = null
  private var twoStartTimeMs: Long = 0L
  private var twoStartCentroidXPx: Float = 0f
  private var twoStartCentroidYPx: Float = 0f
  private var twoLastCentroidXPx: Float = 0f
  private var twoLastCentroidYPx: Float = 0f
  private var twoStartSpanPx: Float = 0f
  private var twoFingerCanTap: Boolean = false

  private var scrollAxisLock: ScrollAxisLock = ScrollAxisLock.NONE
  private var scrollTravelDp: Float = 0f
  private var scrollAccumX: Float = 0f
  private var scrollAccumY: Float = 0f
  private var scrollLastTimeMs: Long = 0L
  private var scrollVelXNotchPerSec: Float = 0f
  private var scrollVelYNotchPerSec: Float = 0f
  private var scrollOriginXPx: Float = 0f
  private var scrollOriginYPx: Float = 0f
  private var flingActive: Boolean = false
  private var lastTickTimeMs: Long = 0L

  // 3/4-finger gesture tracking
  private var multiStartTimeMs: Long = 0L
  private val multiStartPoints = HashMap<Int, PointerSample>()
  private var multiStartCentroidXPx: Float = 0f
  private var multiStartCentroidYPx: Float = 0f
  private var multiLastCentroidXPx: Float = 0f
  private var multiLastCentroidYPx: Float = 0f
  private var appSwitchLastCentroidXPx: Float = 0f
  private var threeFingerCanTap: Boolean = false
  private var fourFingerCanTap: Boolean = false
  private var appSwitcherActive: Boolean = false

  val isAppSwitcherActive: Boolean
    get() = appSwitcherActive

  fun updateConfig(
    gesturesEnabled: Boolean,
    density: Float,
    naturalScroll: Boolean = this.naturalScroll,
  ) {
    val changed = this.gesturesEnabled != gesturesEnabled
    this.gesturesEnabled = gesturesEnabled
    this.naturalScroll = naturalScroll
    this.density = density.coerceAtLeast(0.75f)
    if (changed) {
      reset(cancelAppSwitcher = true, cancelNative = true)
    }
  }

  fun reset(cancelAppSwitcher: Boolean = true, cancelNative: Boolean = false) {
    sink.cancelTick()
    stopFling()
    if (appSwitcherActive) {
      appSwitcherActive = false
      sink.onAppSwitcherEnd(cancel = cancelAppSwitcher)
    }
    if (cancelNative && (state == State.NATIVE_SINGLE_ACTIVE || state == State.NATIVE_MULTI_LOCKED)) {
      sink.cancelActiveNativeContacts()
    }
    state = State.IDLE
    gestureStartTimeMs = 0L
    bufferedDown0 = null
    singleStabilized = false
    singleAnchor = null
    twoStartP0 = null
    twoStartP1 = null
    twoStartTimeMs = 0L
    twoFingerCanTap = false
    multiStartTimeMs = 0L
    multiStartPoints.clear()
    threeFingerCanTap = false
    fourFingerCanTap = false
    scrollAxisLock = ScrollAxisLock.NONE
    scrollTravelDp = 0f
    scrollAccumX = 0f
    scrollAccumY = 0f
    lastTickTimeMs = 0L
  }

  fun onTick(nowMs: Long) {
    if (!gesturesEnabled) return
    when (state) {
      State.BUFFER_ONE_FINGER -> {
        val elapsed = nowMs - gestureStartTimeMs
        if (elapsed >= SINGLE_BUFFER_MS) {
          flushBufferedSingleToNative(stabilize = true)
        } else {
          sink.scheduleTick((SINGLE_BUFFER_MS - elapsed).coerceAtLeast(8L))
        }
      }

      State.BUFFER_TWO_FINGER -> {
        val elapsed = nowMs - twoStartTimeMs
        if (elapsed >= TWO_FINGER_HOLD_FLUSH_MS) {
          flushBufferedTwoToNative(currentPointers = null)
        } else {
          sink.scheduleTick((TWO_FINGER_HOLD_FLUSH_MS - elapsed).coerceAtLeast(8L))
        }
      }

      State.IDLE -> {
        if (flingActive) {
          stepScrollFling(nowMs)
        }
      }

      else -> Unit
    }
  }

  fun onTouch(
    action: Action,
    actionIndex: Int,
    eventTimeMs: Long,
    pointers: List<PointerSample>,
  ) {
    if (!gesturesEnabled) {
      if (state != State.IDLE || appSwitcherActive) {
        reset(cancelAppSwitcher = true, cancelNative = false)
      }
      if (pointers.isNotEmpty()) {
        sink.emitNativeTouchFrame(action, actionIndex, pointers)
      }
      return
    }

    if (action == Action.CANCEL) {
      val hadNative = state == State.NATIVE_SINGLE_ACTIVE || state == State.NATIVE_MULTI_LOCKED
      reset(cancelAppSwitcher = true, cancelNative = false)
      if (hadNative) {
        if (pointers.isNotEmpty()) {
          sink.emitNativeTouchFrame(Action.CANCEL, actionIndex, pointers)
        } else {
          sink.cancelActiveNativeContacts()
        }
      }
      return
    }

    if (pointers.isEmpty()) {
      reset(cancelAppSwitcher = false, cancelNative = true)
      return
    }

    when (action) {
      Action.DOWN -> handleDown(eventTimeMs, pointers)
      Action.POINTER_DOWN -> handlePointerDown(actionIndex, eventTimeMs, pointers)
      Action.MOVE -> handleMove(actionIndex, eventTimeMs, pointers)
      Action.POINTER_UP -> handlePointerUp(actionIndex, eventTimeMs, pointers)
      Action.UP -> handleUp(actionIndex, eventTimeMs, pointers)
      Action.CANCEL -> Unit
    }
  }

  private fun handleDown(eventTimeMs: Long, pointers: List<PointerSample>) {
    stopFling()
    sink.cancelTick()
    if (appSwitcherActive) {
      appSwitcherActive = false
      sink.onAppSwitcherEnd(cancel = true)
    }
    val p0 = pointers.first()
    bufferedDown0 = p0
    singleAnchor = p0
    singleStabilized = true
    gestureStartTimeMs = eventTimeMs
    twoStartP0 = null
    twoStartP1 = null
    twoFingerCanTap = false
    multiStartPoints.clear()
    threeFingerCanTap = false
    fourFingerCanTap = false
    state = State.BUFFER_ONE_FINGER
    sink.scheduleTick(SINGLE_BUFFER_MS)
  }

  private fun handlePointerDown(
    actionIndex: Int,
    eventTimeMs: Long,
    pointers: List<PointerSample>,
  ) {
    val count = pointers.size
    when (state) {
      State.IDLE -> handleDown(eventTimeMs, pointers)

      State.BUFFER_ONE_FINGER -> {
        sink.cancelTick()
        if (count >= 4) {
          beginFourFinger(eventTimeMs, pointers.take(4))
        } else if (count == 3) {
          beginThreeFinger(eventTimeMs, pointers.take(3))
        } else if (count == 2) {
          beginTwoFingerBuffer(eventTimeMs, pointers[0], pointers[1])
        }
      }

      State.BUFFER_TWO_FINGER -> {
        if (count >= 4) {
          sink.cancelTick()
          beginFourFinger(eventTimeMs, pointers.take(4))
        } else if (count == 3) {
          sink.cancelTick()
          beginThreeFinger(eventTimeMs, pointers.take(3))
        }
      }

      State.NATIVE_SINGLE_ACTIVE -> {
        if (count >= 3 &&
          (eventTimeMs - gestureStartTimeMs) <= LATE_THREE_PROMOTE_WINDOW_MS &&
          singleStabilized
        ) {
          sink.cancelActiveNativeContacts()
          if (count >= 4) {
            beginFourFinger(eventTimeMs, pointers.take(4))
          } else {
            beginThreeFinger(eventTimeMs, pointers.take(3))
          }
          return
        }
        singleStabilized = false
        state = State.NATIVE_MULTI_LOCKED
        sink.emitNativeTouchFrame(Action.POINTER_DOWN, actionIndex, pointers)
      }

      State.NATIVE_MULTI_LOCKED -> {
        sink.emitNativeTouchFrame(Action.POINTER_DOWN, actionIndex, pointers)
      }

      State.TWO_FINGER_WHEEL_SCROLL -> {
        if (count >= 3 &&
          (eventTimeMs - twoStartTimeMs) <= LATE_THREE_PROMOTE_WINDOW_MS &&
          scrollTravelDp < THREE_PROMOTE_MAX_SCROLL_DP
        ) {
          if (count >= 4) {
            beginFourFinger(eventTimeMs, pointers.take(4))
          } else {
            beginThreeFinger(eventTimeMs, pointers.take(3))
          }
        }
      }

      State.THREE_FINGER_MAYBE -> {
        if (count >= 4 &&
          (eventTimeMs - multiStartTimeMs) <= FOUR_FINGER_PROMOTE_WINDOW_MS &&
          maxDisplacementDp(pointers.take(3), multiStartPoints) < FOUR_FINGER_PROMOTE_SLOP_DP
        ) {
          beginFourFinger(eventTimeMs, pointers.take(4))
        }
      }

      State.THREE_FINGER_APP_SWITCH,
      State.FOUR_FINGER_MAYBE,
      State.COOLDOWN -> Unit
    }
  }

  private fun handleMove(
    actionIndex: Int,
    eventTimeMs: Long,
    pointers: List<PointerSample>,
  ) {
    when (state) {
      State.IDLE -> return

      State.BUFFER_ONE_FINGER -> {
        val anchor = bufferedDown0 ?: pointers.first()
        val cur = pointers.firstOrNull { it.id == anchor.id } ?: pointers.first()
        val dispDp = hypot(cur.xPx - anchor.xPx, cur.yPx - anchor.yPx) / density
        if (dispDp >= SINGLE_BUFFER_FLUSH_MOVE_DP) {
          sink.cancelTick()
          flushBufferedSingleToNative(stabilize = false)
          sink.emitNativeTouchFrame(Action.MOVE, actionIndex, pointers)
        } else if ((eventTimeMs - gestureStartTimeMs) >= SINGLE_BUFFER_MS) {
          sink.cancelTick()
          flushBufferedSingleToNative(stabilize = true)
        }
      }

      State.NATIVE_SINGLE_ACTIVE -> {
        val anchor = singleAnchor
        if (singleStabilized && anchor != null && pointers.size == 1) {
          val cur = pointers[0]
          val dispDp = hypot(cur.xPx - anchor.xPx, cur.yPx - anchor.yPx) / density
          if (dispDp < SINGLE_STABILIZE_SLOP_DP) {
            // Suppress micro-tremor jitter during hold so Windows reliably triggers long-press right-click
            // and text selection; Windows-side 30ms keepalive keeps the anchored contact alive.
            return
          }
          singleStabilized = false
        }
        sink.emitNativeTouchFrame(Action.MOVE, actionIndex, pointers)
      }

      State.NATIVE_MULTI_LOCKED -> {
        sink.emitNativeTouchFrame(Action.MOVE, actionIndex, pointers)
      }

      State.BUFFER_TWO_FINGER -> {
        if (pointers.size < 2) {
          val rem = pointers.first()
          val start = if (twoStartP0?.id == rem.id) twoStartP0 else twoStartP1
          if (start != null && hypot(rem.xPx - start.xPx, rem.yPx - start.yPx) / density >= TWO_FINGER_TAP_SLOP_DP) {
            twoFingerCanTap = false
            sink.cancelTick()
            state = State.COOLDOWN
          }
          return
        }
        val s0 = twoStartP0 ?: pointers[0]
        val s1 = twoStartP1 ?: pointers[1]
        val p0 = pointers.firstOrNull { it.id == s0.id } ?: pointers[0]
        val p1 = pointers.firstOrNull { it.id == s1.id } ?: pointers[1]

        val d0x = p0.xPx - s0.xPx
        val d0y = p0.yPx - s0.yPx
        val d1x = p1.xPx - s1.xPx
        val d1y = p1.yPx - s1.yPx
        val maxDispDp = maxOf(hypot(d0x, d0y), hypot(d1x, d1y)) / density
        val cx = (p0.xPx + p1.xPx) * 0.5f
        val cy = (p0.yPx + p1.yPx) * 0.5f
        val centroidDispDp = hypot(cx - twoStartCentroidXPx, cy - twoStartCentroidYPx) / density

        val curSpan = hypot(p1.xPx - p0.xPx, p1.yPx - p0.yPx)
        val spanDeltaDp = abs(curSpan - twoStartSpanPx) / density
        val spanRatio = if (twoStartSpanPx > 1f) curSpan / twoStartSpanPx else 1f
        val dot = (d0x * d1x) + (d0y * d1y)

        if (maxDispDp >= TWO_FINGER_TAP_SLOP_DP) {
          twoFingerCanTap = false
        }

        val isPinchOrSpread =
          (spanDeltaDp >= TWO_FINGER_PINCH_DELTA_DP &&
            (spanRatio >= TWO_FINGER_PINCH_RATIO_MAX || spanRatio <= TWO_FINGER_PINCH_RATIO_MIN)) ||
            (maxDispDp >= TWO_FINGER_PINCH_DELTA_DP && dot < 0f)

        if (isPinchOrSpread) {
          sink.cancelTick()
          flushBufferedTwoToNative(currentPointers = pointers)
          return
        }

        val isParallelScroll =
          centroidDispDp >= TWO_FINGER_SCROLL_START_DP &&
            dot >= 0f &&
            spanRatio in TWO_FINGER_PINCH_RATIO_MIN..TWO_FINGER_PINCH_RATIO_MAX

        if (isParallelScroll) {
          sink.cancelTick()
          twoFingerCanTap = false
          scrollAxisLock = ScrollAxisLock.NONE
          scrollTravelDp = 0f
          scrollAccumX = 0f
          scrollAccumY = 0f
          scrollVelXNotchPerSec = 0f
          scrollVelYNotchPerSec = 0f
          scrollLastTimeMs = eventTimeMs
          scrollOriginXPx = twoStartCentroidXPx
          scrollOriginYPx = twoStartCentroidYPx
          twoLastCentroidXPx = twoStartCentroidXPx
          twoLastCentroidYPx = twoStartCentroidYPx
          state = State.TWO_FINGER_WHEEL_SCROLL
          processTwoFingerWheelMove(eventTimeMs, cx, cy)
          twoLastCentroidXPx = cx
          twoLastCentroidYPx = cy
          return
        }

        if ((eventTimeMs - twoStartTimeMs) >= TWO_FINGER_HOLD_FLUSH_MS && !twoFingerCanTap) {
          sink.cancelTick()
          flushBufferedTwoToNative(currentPointers = pointers)
        }
      }

      State.TWO_FINGER_WHEEL_SCROLL -> {
        if (pointers.size < 2) {
          maybeStartScrollFling(eventTimeMs)
          state = State.COOLDOWN
          return
        }
        val s0 = twoStartP0
        val s1 = twoStartP1
        val p0 = (s0?.let { s -> pointers.firstOrNull { it.id == s.id } }) ?: pointers[0]
        val p1 = (s1?.let { s -> pointers.firstOrNull { it.id == s.id } }) ?: pointers[1]
        val cx = (p0.xPx + p1.xPx) * 0.5f
        val cy = (p0.yPx + p1.yPx) * 0.5f
        processTwoFingerWheelMove(eventTimeMs, cx, cy)
        twoLastCentroidXPx = cx
        twoLastCentroidYPx = cy
      }

      State.THREE_FINGER_MAYBE -> {
        if (maxDisplacementDp(pointers.take(3), multiStartPoints) >= THREE_FINGER_TAP_SLOP_DP) {
          threeFingerCanTap = false
        }
        if (pointers.size < 3) {
          if (!threeFingerCanTap) {
            tryFinishThreeFingerQuickSwipe()
            state = State.COOLDOWN
          }
          return
        }
        val (cx, cy) = centroid(pointers.take(3))
        multiLastCentroidXPx = cx
        multiLastCentroidYPx = cy
        val cdxDp = (cx - multiStartCentroidXPx) / density
        val cdyDp = (cy - multiStartCentroidYPx) / density
        val distDp = hypot(cdxDp, cdyDp)
        if (abs(cdxDp) >= abs(cdyDp) && abs(cdxDp) >= THREE_FINGER_SWITCH_START_DP) {
          threeFingerCanTap = false
          appSwitcherActive = true
          appSwitchLastCentroidXPx = cx
          sink.onHaptic()
          sink.onAppSwitcherBegin(forward = cdxDp > 0f)
          state = State.THREE_FINGER_APP_SWITCH
        } else if (abs(cdyDp) > abs(cdxDp) && distDp >= THREE_FINGER_SWIPE_DP) {
          threeFingerCanTap = false
          val gesture = if (cdyDp < 0f) SystemGesture.TASK_VIEW else SystemGesture.SHOW_DESKTOP
          sink.onHaptic()
          sink.onSystemGesture(gesture)
          state = State.COOLDOWN
        }
      }

      State.THREE_FINGER_APP_SWITCH -> {
        if (pointers.size < 3) {
          commitAppSwitcherAndCooldown()
          return
        }
        val (cx, _) = centroid(pointers.take(3))
        val deltaDp = (cx - appSwitchLastCentroidXPx) / density
        if (abs(deltaDp) >= APP_SWITCH_STEP_DP) {
          val steps = (abs(deltaDp) / APP_SWITCH_STEP_DP).toInt().coerceAtLeast(1)
          val forward = deltaDp > 0f
          repeat(steps) {
            sink.onHaptic()
            sink.onAppSwitcherStep(forward = forward)
          }
          val consumedPx = steps * APP_SWITCH_STEP_DP * density
          appSwitchLastCentroidXPx += if (forward) consumedPx else -consumedPx
        }
      }

      State.FOUR_FINGER_MAYBE -> {
        if (maxDisplacementDp(pointers.take(4), multiStartPoints) >= FOUR_FINGER_TAP_SLOP_DP) {
          fourFingerCanTap = false
        }
        if (pointers.size < 4) {
          if (!fourFingerCanTap) {
            tryFinishFourFingerQuickSwipe()
            state = State.COOLDOWN
          }
          return
        }
        val (cx, cy) = centroid(pointers.take(4))
        multiLastCentroidXPx = cx
        multiLastCentroidYPx = cy
        val cdxDp = (cx - multiStartCentroidXPx) / density
        val cdyDp = (cy - multiStartCentroidYPx) / density
        if (abs(cdyDp) >= abs(cdxDp) && abs(cdyDp) >= FOUR_FINGER_SWIPE_DP) {
          fourFingerCanTap = false
          val gesture = if (cdyDp < 0f) SystemGesture.TASK_VIEW else SystemGesture.SHOW_DESKTOP
          sink.onHaptic()
          sink.onSystemGesture(gesture)
          state = State.COOLDOWN
        } else if (abs(cdxDp) > abs(cdyDp) && abs(cdxDp) >= FOUR_FINGER_SWIPE_DP) {
          fourFingerCanTap = false
          val gesture = if (cdxDp < 0f) {
            SystemGesture.VIRTUAL_DESKTOP_NEXT
          } else {
            SystemGesture.VIRTUAL_DESKTOP_PREV
          }
          sink.onHaptic()
          sink.onSystemGesture(gesture)
          state = State.COOLDOWN
        }
      }

      State.COOLDOWN -> Unit
    }
  }

  private fun handlePointerUp(
    actionIndex: Int,
    eventTimeMs: Long,
    pointers: List<PointerSample>,
  ) {
    val remainingAfterUp = (pointers.size - 1).coerceAtLeast(0)
    when (state) {
      State.IDLE -> return

      State.BUFFER_ONE_FINGER -> {
        sink.cancelTick()
        flushBufferedSingleToNative(stabilize = false)
        sink.emitNativeTouchFrame(Action.POINTER_UP, actionIndex, pointers)
      }

      State.BUFFER_TWO_FINGER -> {
        if ((eventTimeMs - twoStartTimeMs) > TWO_FINGER_TAP_MAX_MS) {
          twoFingerCanTap = false
          sink.cancelTick()
          state = State.COOLDOWN
        }
      }

      State.NATIVE_SINGLE_ACTIVE,
      State.NATIVE_MULTI_LOCKED -> {
        sink.emitNativeTouchFrame(Action.POINTER_UP, actionIndex, pointers)
      }

      State.TWO_FINGER_WHEEL_SCROLL -> {
        if (remainingAfterUp < 2) {
          maybeStartScrollFling(eventTimeMs)
          state = State.COOLDOWN
        }
      }

      State.THREE_FINGER_MAYBE -> {
        if (!threeFingerCanTap) {
          tryFinishThreeFingerQuickSwipe()
          state = State.COOLDOWN
        } else if ((eventTimeMs - multiStartTimeMs) > THREE_FINGER_TAP_MAX_MS) {
          threeFingerCanTap = false
          state = State.COOLDOWN
        }
      }

      State.THREE_FINGER_APP_SWITCH -> {
        if (remainingAfterUp < 3) {
          commitAppSwitcherAndCooldown()
        }
      }

      State.FOUR_FINGER_MAYBE -> {
        if (!fourFingerCanTap) {
          tryFinishFourFingerQuickSwipe()
          state = State.COOLDOWN
        } else if ((eventTimeMs - multiStartTimeMs) > FOUR_FINGER_TAP_MAX_MS) {
          fourFingerCanTap = false
          state = State.COOLDOWN
        }
      }

      State.COOLDOWN -> Unit
    }
  }

  private fun handleUp(
    actionIndex: Int,
    eventTimeMs: Long,
    pointers: List<PointerSample>,
  ) {
    val shouldContinueFling = when (state) {
      State.BUFFER_ONE_FINGER -> {
        sink.cancelTick()
        val downPt = bufferedDown0 ?: pointers.first()
        sink.emitNativeTouchFrame(Action.DOWN, 0, listOf(downPt))
        sink.emitNativeTouchFrame(Action.UP, 0, listOf(downPt))
        false
      }

      State.BUFFER_TWO_FINGER -> {
        sink.cancelTick()
        if (twoFingerCanTap && (eventTimeMs - twoStartTimeMs) <= TWO_FINGER_TAP_MAX_MS) {
          sink.onHaptic()
          sink.triggerRightClickAt(twoStartCentroidXPx, twoStartCentroidYPx)
        }
        false
      }

      State.NATIVE_SINGLE_ACTIVE,
      State.NATIVE_MULTI_LOCKED -> {
        val anchor = singleAnchor
        if (state == State.NATIVE_SINGLE_ACTIVE && singleStabilized && anchor != null && pointers.size == 1) {
          sink.emitNativeTouchFrame(Action.UP, 0, listOf(anchor))
        } else {
          sink.emitNativeTouchFrame(Action.UP, actionIndex, pointers)
        }
        false
      }

      State.TWO_FINGER_WHEEL_SCROLL -> {
        maybeStartScrollFling(eventTimeMs)
        flingActive
      }

      State.THREE_FINGER_MAYBE -> {
        if (threeFingerCanTap && (eventTimeMs - multiStartTimeMs) <= THREE_FINGER_TAP_MAX_MS) {
          sink.onHaptic()
          sink.onSystemGesture(SystemGesture.SEARCH)
        } else {
          tryFinishThreeFingerQuickSwipe()
        }
        false
      }

      State.THREE_FINGER_APP_SWITCH -> {
        if (appSwitcherActive) {
          appSwitcherActive = false
          sink.onAppSwitcherEnd(cancel = false)
        }
        false
      }

      State.FOUR_FINGER_MAYBE -> {
        if (fourFingerCanTap && (eventTimeMs - multiStartTimeMs) <= FOUR_FINGER_TAP_MAX_MS) {
          sink.onHaptic()
          sink.onSystemGesture(SystemGesture.NOTIFICATION_CENTER)
        } else {
          tryFinishFourFingerQuickSwipe()
        }
        false
      }

      State.COOLDOWN -> flingActive
      State.IDLE -> false
    }

    state = State.IDLE
    bufferedDown0 = null
    singleStabilized = false
    singleAnchor = null
    twoStartP0 = null
    twoStartP1 = null
    twoFingerCanTap = false
    multiStartPoints.clear()
    threeFingerCanTap = false
    fourFingerCanTap = false

    if (shouldContinueFling && flingActive) {
      lastTickTimeMs = eventTimeMs
      sink.scheduleTick(FRAME_TICK_MS)
    } else {
      stopFling()
    }
  }

  private fun flushBufferedSingleToNative(stabilize: Boolean) {
    val downPt = bufferedDown0 ?: return
    bufferedDown0 = null
    singleAnchor = downPt
    singleStabilized = stabilize
    state = State.NATIVE_SINGLE_ACTIVE
    sink.emitNativeTouchFrame(Action.DOWN, 0, listOf(downPt))
  }

  private fun flushBufferedTwoToNative(currentPointers: List<PointerSample>?) {
    val p0 = twoStartP0
    val p1 = twoStartP1
    twoStartP0 = null
    twoStartP1 = null
    twoFingerCanTap = false
    state = State.NATIVE_MULTI_LOCKED
    if (p0 != null) {
      sink.emitNativeTouchFrame(Action.DOWN, 0, listOf(p0))
      if (p1 != null) {
        sink.emitNativeTouchFrame(Action.POINTER_DOWN, 1, listOf(p0, p1))
      }
    }
    if (currentPointers != null && currentPointers.isNotEmpty()) {
      sink.emitNativeTouchFrame(Action.MOVE, 0, currentPointers)
    }
  }

  private fun beginTwoFingerBuffer(eventTimeMs: Long, p0: PointerSample, p1: PointerSample) {
    val first = bufferedDown0?.let { if (it.id == p0.id) it else null } ?: p0
    val second = if (first.id == p0.id) p1 else p0
    bufferedDown0 = null
    twoStartP0 = first
    twoStartP1 = second
    twoStartTimeMs = eventTimeMs
    twoStartCentroidXPx = (first.xPx + second.xPx) * 0.5f
    twoStartCentroidYPx = (first.yPx + second.yPx) * 0.5f
    twoLastCentroidXPx = twoStartCentroidXPx
    twoLastCentroidYPx = twoStartCentroidYPx
    twoStartSpanPx = hypot(second.xPx - first.xPx, second.yPx - first.yPx)
    twoFingerCanTap = true
    state = State.BUFFER_TWO_FINGER
    sink.scheduleTick(TWO_FINGER_HOLD_FLUSH_MS)
  }

  private fun beginThreeFinger(eventTimeMs: Long, tracked: List<PointerSample>) {
    bufferedDown0 = null
    twoStartP0 = null
    twoStartP1 = null
    twoFingerCanTap = false
    multiStartTimeMs = eventTimeMs
    multiStartPoints.clear()
    tracked.forEach { multiStartPoints[it.id] = it }
    val (cx, cy) = centroid(tracked)
    multiStartCentroidXPx = cx
    multiStartCentroidYPx = cy
    multiLastCentroidXPx = cx
    multiLastCentroidYPx = cy
    threeFingerCanTap = true
    fourFingerCanTap = false
    state = State.THREE_FINGER_MAYBE
  }

  private fun beginFourFinger(eventTimeMs: Long, tracked: List<PointerSample>) {
    bufferedDown0 = null
    twoStartP0 = null
    twoStartP1 = null
    twoFingerCanTap = false
    multiStartTimeMs = eventTimeMs
    multiStartPoints.clear()
    tracked.forEach { multiStartPoints[it.id] = it }
    val (cx, cy) = centroid(tracked)
    multiStartCentroidXPx = cx
    multiStartCentroidYPx = cy
    multiLastCentroidXPx = cx
    multiLastCentroidYPx = cy
    threeFingerCanTap = false
    fourFingerCanTap = true
    state = State.FOUR_FINGER_MAYBE
  }

  private fun tryFinishThreeFingerQuickSwipe() {
    val cdxDp = (multiLastCentroidXPx - multiStartCentroidXPx) / density
    val cdyDp = (multiLastCentroidYPx - multiStartCentroidYPx) / density
    if (abs(cdyDp) >= abs(cdxDp) && abs(cdyDp) >= THREE_FINGER_QUICK_SWIPE_DP) {
      val gesture = if (cdyDp < 0f) SystemGesture.TASK_VIEW else SystemGesture.SHOW_DESKTOP
      sink.onHaptic()
      sink.onSystemGesture(gesture)
    } else if (abs(cdxDp) > abs(cdyDp) && abs(cdxDp) >= THREE_FINGER_QUICK_SWIPE_DP) {
      sink.onHaptic()
      sink.onAppSwitcherBegin(forward = cdxDp > 0f)
      sink.onAppSwitcherEnd(cancel = false)
    }
  }

  private fun tryFinishFourFingerQuickSwipe() {
    val cdxDp = (multiLastCentroidXPx - multiStartCentroidXPx) / density
    val cdyDp = (multiLastCentroidYPx - multiStartCentroidYPx) / density
    if (abs(cdyDp) >= abs(cdxDp) && abs(cdyDp) >= FOUR_FINGER_QUICK_SWIPE_DP) {
      val gesture = if (cdyDp < 0f) SystemGesture.TASK_VIEW else SystemGesture.SHOW_DESKTOP
      sink.onHaptic()
      sink.onSystemGesture(gesture)
    } else if (abs(cdxDp) > abs(cdyDp) && abs(cdxDp) >= FOUR_FINGER_QUICK_SWIPE_DP) {
      val gesture = if (cdxDp < 0f) SystemGesture.VIRTUAL_DESKTOP_NEXT else SystemGesture.VIRTUAL_DESKTOP_PREV
      sink.onHaptic()
      sink.onSystemGesture(gesture)
    }
  }

  private fun commitAppSwitcherAndCooldown() {
    if (appSwitcherActive) {
      appSwitcherActive = false
      sink.onAppSwitcherEnd(cancel = false)
    }
    state = State.COOLDOWN
  }

  private fun processTwoFingerWheelMove(eventTimeMs: Long, centroidXPx: Float, centroidYPx: Float) {
    val dxDp = (centroidXPx - twoLastCentroidXPx) / density
    val dyDp = (centroidYPx - twoLastCentroidYPx) / density
    if (abs(dxDp) < 0.001f && abs(dyDp) < 0.001f) return

    scrollTravelDp += hypot(dxDp, dyDp)
    if (scrollAxisLock == ScrollAxisLock.NONE && scrollTravelDp >= SCROLL_AXIS_LOCK_TRAVEL_DP) {
      val totalDx = abs(centroidXPx - twoStartCentroidXPx)
      val totalDy = abs(centroidYPx - twoStartCentroidYPx)
      scrollAxisLock = when {
        totalDy >= totalDx * SCROLL_AXIS_LOCK_RATIO -> ScrollAxisLock.VERTICAL
        totalDx >= totalDy * SCROLL_AXIS_LOCK_RATIO -> ScrollAxisLock.HORIZONTAL
        else -> ScrollAxisLock.FREE
      }
    }

    val gatedDxDp = if (scrollAxisLock == ScrollAxisLock.VERTICAL) 0f else dxDp
    val gatedDyDp = if (scrollAxisLock == ScrollAxisLock.HORIZONTAL) 0f else dyDp

    val stepY = if (naturalScroll) gatedDyDp / SCROLL_DP_PER_NOTCH else -gatedDyDp / SCROLL_DP_PER_NOTCH
    val stepX = if (naturalScroll) -gatedDxDp / SCROLL_DP_PER_NOTCH else gatedDxDp / SCROLL_DP_PER_NOTCH

    val dtSec = ((eventTimeMs - scrollLastTimeMs).coerceIn(4L, 50L)) / 1000f
    scrollLastTimeMs = eventTimeMs
    scrollVelXNotchPerSec = scrollVelXNotchPerSec * 0.45f + (stepX / dtSec) * 0.55f
    scrollVelYNotchPerSec = scrollVelYNotchPerSec * 0.45f + (stepY / dtSec) * 0.55f

    accumulateAndDispatchScroll(stepX, stepY)
  }

  private fun accumulateAndDispatchScroll(stepX: Float, stepY: Float) {
    scrollAccumX += stepX
    scrollAccumY += stepY
    val emitX = if (abs(scrollAccumX) >= MIN_SCROLL_DISPATCH_NOTCH) quantizeWheelSteps(scrollAccumX) else 0f
    val emitY = if (abs(scrollAccumY) >= MIN_SCROLL_DISPATCH_NOTCH) quantizeWheelSteps(scrollAccumY) else 0f
    if (emitX != 0f || emitY != 0f) {
      scrollAccumX -= emitX
      scrollAccumY -= emitY
      sink.emitWheelScrollAt(scrollOriginXPx, scrollOriginYPx, emitX, emitY)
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
    val dtMs = ((nowMs - lastTickTimeMs).takeIf { lastTickTimeMs > 0L } ?: FRAME_TICK_MS).coerceIn(8L, 48L)
    lastTickTimeMs = nowMs
    val dtSec = dtMs / 1000f
    accumulateAndDispatchScroll(scrollVelXNotchPerSec * dtSec, scrollVelYNotchPerSec * dtSec)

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

  private fun centroid(points: List<PointerSample>): Pair<Float, Float> {
    if (points.isEmpty()) return 0f to 0f
    var sx = 0f
    var sy = 0f
    points.forEach {
      sx += it.xPx
      sy += it.yPx
    }
    return (sx / points.size) to (sy / points.size)
  }

  private fun maxDisplacementDp(
    pointers: List<PointerSample>,
    anchors: Map<Int, PointerSample>,
  ): Float {
    var maxDp = 0f
    pointers.forEach { pt ->
      val anchor = anchors[pt.id] ?: return@forEach
      val dp = hypot(pt.xPx - anchor.xPx, pt.yPx - anchor.yPx) / density
      if (dp > maxDp) maxDp = dp
    }
    return maxDp
  }

  companion object {
    internal const val SINGLE_BUFFER_MS = 60L
    internal const val SINGLE_BUFFER_FLUSH_MOVE_DP = 7.5f
    internal const val SINGLE_STABILIZE_SLOP_DP = 5.5f

    internal const val TWO_FINGER_HOLD_FLUSH_MS = 160L
    internal const val TWO_FINGER_TAP_MAX_MS = 280L
    internal const val TWO_FINGER_TAP_SLOP_DP = 16f
    internal const val TWO_FINGER_SCROLL_START_DP = 10f
    internal const val TWO_FINGER_PINCH_DELTA_DP = 13f
    internal const val TWO_FINGER_PINCH_RATIO_MAX = 1.11f
    internal const val TWO_FINGER_PINCH_RATIO_MIN = 0.90f

    internal const val LATE_THREE_PROMOTE_WINDOW_MS = 220L
    internal const val THREE_PROMOTE_MAX_SCROLL_DP = 18f
    internal const val FOUR_FINGER_PROMOTE_WINDOW_MS = 240L
    internal const val FOUR_FINGER_PROMOTE_SLOP_DP = 22f

    internal const val THREE_FINGER_TAP_MAX_MS = 360L
    internal const val THREE_FINGER_TAP_SLOP_DP = 18f
    internal const val THREE_FINGER_SWIPE_DP = 26f
    internal const val THREE_FINGER_QUICK_SWIPE_DP = 20f
    internal const val THREE_FINGER_SWITCH_START_DP = 24f
    internal const val APP_SWITCH_STEP_DP = 36f

    internal const val FOUR_FINGER_TAP_MAX_MS = 380L
    internal const val FOUR_FINGER_TAP_SLOP_DP = 22f
    internal const val FOUR_FINGER_SWIPE_DP = 28f
    internal const val FOUR_FINGER_QUICK_SWIPE_DP = 22f

    internal const val SCROLL_DP_PER_NOTCH = 34f
    internal const val SCROLL_AXIS_LOCK_TRAVEL_DP = 14f
    internal const val SCROLL_AXIS_LOCK_RATIO = 2.0f
    internal const val MIN_SCROLL_DISPATCH_NOTCH = 0.10f
    internal const val FLING_MIN_SPEED_DP_SEC = 220f
    internal const val FLING_STOP_SPEED_DP_SEC = 45f
    internal const val FLING_FRICTION_PER_16MS = 0.89f
    internal const val FRAME_TICK_MS = 16L

    private fun quantizeWheelSteps(steps: Float): Float {
      val wheelUnits = (steps * 120f).roundToInt()
      return if (wheelUnits == 0) 0f else (wheelUnits / 120f)
    }
  }
}
