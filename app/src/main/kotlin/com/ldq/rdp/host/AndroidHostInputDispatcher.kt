package com.ldq.rdp.host

import android.accessibilityservice.GestureDescription
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.KeyEvent
import com.ldq.rdp.input.ContinuedTouchStrokeSpec
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.hypot
import kotlin.math.roundToLong

enum class HostEditorKey {
  DPAD_LEFT,
  DPAD_RIGHT,
  DPAD_UP,
  DPAD_DOWN,
  FORWARD_DEL,
  MOVE_HOME,
  MOVE_END,
  TAB,
}

enum class HostEditorAction {
  SELECT_ALL,
  COPY,
  PASTE,
  CUT,
  UNDO,
  REDO,
}

fun interface HostDelayScheduler {
  fun schedule(delayMs: Long, task: Runnable): () -> Unit
}

/**
 * Abstraction for executing translated Android host input or guided overlay feedback.
 * Split from [HostInputTranslator] so the entire input translation pipeline can be unit tested
 * on the JVM without requiring Android framework services.
 */
interface HostInputActions {
  fun isControlInjectionReady(): Boolean
  fun isScreenInteractive(): Boolean = true
  fun wakeScreen(): Boolean = false
  fun showGuidePointer(x: Float, y: Float)
  fun showGuideRipple(x: Float, y: Float, label: String?, secondary: Boolean)

  fun performTap(x: Float, y: Float, durationMs: Long): Boolean
  fun performStroke(points: List<Pair<Float, Float>>, durationMs: Long): Boolean
  fun performMultiTouch(strokes: List<Pair<List<Pair<Float, Float>>, Long>>): Boolean
  fun performNavAction(action: Int): Boolean
  fun openInputMethodPicker(): Boolean = false
  fun injectText(text: String): Boolean
  fun performBackspace(): Boolean
  fun performImeEnter(): Boolean
  fun performEditorKey(key: HostEditorKey, shifted: Boolean = false): Boolean = false
  fun performEditorContextAction(action: HostEditorAction): Boolean = false

  fun startContinuedDrag(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean

  fun continueDrag(
    prevHandle: Any,
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    willContinue: Boolean,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean

  fun dispatchContinuedTouchStep(
    strokes: List<ContinuedTouchStrokeSpec>,
    durationMs: Long,
    onDone: (completed: Boolean, handles: Map<Int, Any>) -> Unit,
  ): Boolean = false
}

/**
 * Stateful translator mapping DirectStream wire packets (`MSG_MOUSE_*`, `MSG_TOUCH_INPUT`,
 * `MSG_KEY_EVENT`, `MSG_TEXT_INPUT`, `MSG_SPECIAL_ACTION`) into Android gestures or Scheme 3
 * visual guidance cues.
 */
class HostInputTranslator(
  private val actions: HostInputActions,
  private val delayScheduler: HostDelayScheduler? = null,
  private val nowMsProvider: () -> Long = { System.currentTimeMillis() },
) {
  constructor(
    actions: HostInputActions,
    nowMsProvider: () -> Long,
  ) : this(actions = actions, delayScheduler = null, nowMsProvider = nowMsProvider)
  @Volatile private var streamWidth: Int = 1080
  @Volatile private var streamHeight: Int = 2400
  @Volatile private var displayWidth: Int = 1080
  @Volatile private var displayHeight: Int = 2400
  @Volatile private var mode: AndroidHostMode = AndroidHostMode.REMOTE_CONTROL

  // Left-button drag/long-press state machine.
  private data class DragSample(
    val x: Float,
    val y: Float,
    val atMs: Long,
  )

  private data class ContinuedSegmentArgs(
    val handle: Any,
    val fromX: Float,
    val fromY: Float,
    val toX: Float,
    val toY: Float,
    val durationMs: Long,
    val willContinue: Boolean,
  )

  private val mouseLock = Any()
  private var leftDown: Boolean = false
  private val suppressedMouseButtons = HashSet<Int>()
  private var downX: Float = 0f
  private var downY: Float = 0f
  private var lastMouseX: Float = 540f
  private var lastMouseY: Float = 1200f
  private var currentDragX: Float = 0f
  private var currentDragY: Float = 0f
  private var lastDispatchedDragX: Float = 0f
  private var lastDispatchedDragY: Float = 0f
  private var downAtMs: Long = 0L
  private var movedDuringDown: Boolean = false
  private var dragPath: MutableList<Pair<Float, Float>> = mutableListOf()
  private val recentDragSamples: ArrayDeque<DragSample> = ArrayDeque()
  private var continuedHandle: Any? = null
  private var continuedInFlight: Boolean = false
  private var continuedStrokeStarted: Boolean = false
  private var pendingDragRelease: Boolean = false
  private var mousePressGeneration: Long = 0L
  private var cancelPendingMouseHold: (() -> Unit)? = null

  // Real-time multi-touch path tracking for MSG_TOUCH_INPUT.
  private data class ActiveTouchFinger(
    val pointerId: Int,
    var currentX: Float,
    var currentY: Float,
    var lastDispatchedX: Float,
    var lastDispatchedY: Float,
    var handle: Any? = null,
    var pendingRelease: Boolean = false,
    var cancelled: Boolean = false,
    val recentSamples: ArrayDeque<DragSample> = ArrayDeque(),
  )

  private data class TouchStepDispatch(
    val specs: List<ContinuedTouchStrokeSpec>,
    val durationMs: Long,
    val releaseOnFail: Boolean = false,
  )

  private val touchLock = Any()
  private val activeFingers = LinkedHashMap<Int, ActiveTouchFinger>()
  private val lastTouchCoords = HashMap<Int, Pair<Float, Float>>()
  private val wakeConsumedTouchIds = HashSet<Int>()
  private var touchInFlight: Boolean = false

  // Keyboard modifier tracking for MSG_KEY_EVENT.
  private var leftShiftDown: Boolean = false
  private var rightShiftDown: Boolean = false
  private var leftCtrlDown: Boolean = false
  private var rightCtrlDown: Boolean = false
  private var leftAltDown: Boolean = false
  private var rightAltDown: Boolean = false
  private var capsLockOn: Boolean = false

  fun updateGeometry(streamW: Int, streamH: Int, dispW: Int, dispH: Int) {
    if (streamW > 0) streamWidth = streamW
    if (streamH > 0) streamHeight = streamH
    if (dispW > 0) displayWidth = dispW
    if (dispH > 0) displayHeight = dispH
  }

  fun setMode(newMode: AndroidHostMode) {
    if (mode != newMode) {
      resetTransientState()
    }
    mode = newMode
  }

  fun effectiveMode(): AndroidHostMode =
    if (mode == AndroidHostMode.REMOTE_CONTROL && actions.isControlInjectionReady()) {
      AndroidHostMode.REMOTE_CONTROL
    } else {
      AndroidHostMode.VIEW_AND_GUIDE
    }

  fun resetTransientState() {
    var cancelMouseHold: (() -> Unit)?
    var mouseReleaseArgs: ContinuedSegmentArgs? = null
    synchronized(mouseLock) {
      val heldHandle = continuedHandle
      if (heldHandle != null && !continuedInFlight) {
        mouseReleaseArgs = ContinuedSegmentArgs(
          handle = heldHandle,
          fromX = lastDispatchedDragX,
          fromY = lastDispatchedDragY,
          toX = currentDragX,
          toY = currentDragY,
          durationMs = 10L,
          willContinue = false,
        )
      }
      suppressedMouseButtons.clear()
      cancelMouseHold = clearLeftDragTrackingLocked()
    }
    cancelMouseHold?.invoke()
    mouseReleaseArgs?.let { dispatchContinuedDragSegment(it) }

    var touchReleaseSpecs: List<ContinuedTouchStrokeSpec>? = null
    synchronized(touchLock) {
      if (!touchInFlight) {
        val held = activeFingers.values.mapNotNull { f ->
          f.handle?.let { h ->
            ContinuedTouchStrokeSpec(
              pointerId = f.pointerId,
              prevHandle = h,
              fromX = f.lastDispatchedX,
              fromY = f.lastDispatchedY,
              toX = f.lastDispatchedX,
              toY = f.lastDispatchedY,
              willContinue = false,
            )
          }
        }
        if (held.isNotEmpty()) {
          touchReleaseSpecs = held
        }
      }
      activeFingers.clear()
      lastTouchCoords.clear()
      wakeConsumedTouchIds.clear()
      touchInFlight = false
    }
    touchReleaseSpecs?.let { specs ->
      actions.dispatchContinuedTouchStep(specs, 10L) { _, _ -> }
    }

    leftShiftDown = false
    rightShiftDown = false
    leftCtrlDown = false
    rightCtrlDown = false
    leftAltDown = false
    rightAltDown = false
    capsLockOn = false
  }

  internal fun mapStreamToScreen(streamX: Int, streamY: Int): Pair<Float, Float> {
    val sw = streamWidth.coerceAtLeast(1).toFloat()
    val sh = streamHeight.coerceAtLeast(1).toFloat()
    val dw = displayWidth.coerceAtLeast(1).toFloat()
    val dh = displayHeight.coerceAtLeast(1).toFloat()
    val sx = ((streamX.toFloat() / sw) * dw).coerceIn(0f, dw - 1f)
    val sy = ((streamY.toFloat() / sh) * dh).coerceIn(0f, dh - 1f)
    return sx to sy
  }

  fun handleMouseMove(payload: ByteArray) {
    if (payload.size < 4) return
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val rawX = bb.short.toInt() and 0xFFFF
    val rawY = bb.short.toInt() and 0xFFFF
    val (sx, sy) = mapStreamToScreen(rawX, rawY)

    var shouldGuidePointer = false
    var cancelMouseHold: (() -> Unit)? = null
    var dragStartSegment: Pair<Pair<Float, Float>, Pair<Float, Float>>? = null
    var resumeSegmentArgs: ContinuedSegmentArgs? = null
    synchronized(mouseLock) {
      lastMouseX = sx
      lastMouseY = sy
      if (effectiveMode() == AndroidHostMode.VIEW_AND_GUIDE) {
        shouldGuidePointer = true
      } else if (leftDown) {
        val nowMs = nowMsProvider()
        recordDragSampleLocked(sx, sy, nowMs)
        if (!movedDuringDown && hypot((sx - downX).toDouble(), (sy - downY).toDouble()) >= DRAG_START_PX) {
          movedDuringDown = true
        }
        val prev = dragPath.lastOrNull()
        if (prev == null || hypot((sx - prev.first).toDouble(), (sy - prev.second).toDouble()) >= 4.0) {
          if (dragPath.size < 120) {
            dragPath.add(sx to sy)
          } else {
            dragPath[dragPath.lastIndex] = sx to sy
          }
        }
        currentDragX = sx
        currentDragY = sy
        if (movedDuringDown && !continuedStrokeStarted && !continuedInFlight) {
          mousePressGeneration++
          cancelMouseHold = cancelPendingMouseHold
          cancelPendingMouseHold = null
          continuedStrokeStarted = true
          continuedInFlight = true
          lastDispatchedDragX = sx
          lastDispatchedDragY = sy
          dragStartSegment = (downX to downY) to (sx to sy)
        } else if (continuedStrokeStarted && !continuedInFlight) {
          val handle = continuedHandle
          val fromX = lastDispatchedDragX
          val fromY = lastDispatchedDragY
          val dist = hypot((sx - fromX).toDouble(), (sy - fromY).toDouble())
          if (handle != null && dist >= 1.0) {
            continuedHandle = null
            continuedInFlight = true
            lastDispatchedDragX = sx
            lastDispatchedDragY = sy
            resumeSegmentArgs = ContinuedSegmentArgs(
              handle = handle,
              fromX = fromX,
              fromY = fromY,
              toX = sx,
              toY = sy,
              durationMs = if (dist >= 80.0) 16L else 20L,
              willContinue = true,
            )
          }
        }
      }
    }
    cancelMouseHold?.invoke()
    when {
      shouldGuidePointer -> actions.showPointerSafe(sx, sy)
      dragStartSegment != null -> {
        val (fromPt, toPt) = dragStartSegment!!
        dispatchContinuedDragStart(fromPt.first, fromPt.second, toPt.first, toPt.second)
      }
      resumeSegmentArgs != null -> dispatchContinuedDragSegment(resumeSegmentArgs!!)
    }
  }

  fun handleMouseButton(payload: ByteArray) {
    if (payload.size < 6) return
    val button = payload[0].toInt() and 0xFF
    val isDown = (payload[1].toInt() and 0xFF) != 0
    val bb = ByteBuffer.wrap(payload, 2, 4).order(ByteOrder.BIG_ENDIAN)
    val rawX = bb.short.toInt() and 0xFFFF
    val rawY = bb.short.toInt() and 0xFFFF
    val (sx, sy) = mapStreamToScreen(rawX, rawY)

    if (effectiveMode() == AndroidHostMode.VIEW_AND_GUIDE) {
      if (isDown) {
        val (label, secondary) = when (button) {
          MOUSE_BTN_RIGHT -> "返回" to true
          MOUSE_BTN_MIDDLE -> "主页" to true
          else -> "点这里" to false
        }
        actions.showGuideRipple(sx, sy, label, secondary)
      }
      return
    }

    val screenInteractive = actions.isScreenInteractive()
    var wakeOnSleep = false
    var consumedWakeRelease = false
    var sleepCancelHold: (() -> Unit)? = null
    synchronized(mouseLock) {
      if (isDown) {
        if (!screenInteractive) {
          suppressedMouseButtons.add(button)
          if (button == MOUSE_BTN_LEFT) {
            sleepCancelHold = clearLeftDragTrackingLocked()
          }
          wakeOnSleep = true
        } else {
          suppressedMouseButtons.remove(button)
        }
      } else if (suppressedMouseButtons.remove(button)) {
        consumedWakeRelease = true
      } else if (!screenInteractive) {
        if (button == MOUSE_BTN_LEFT) {
          sleepCancelHold = clearLeftDragTrackingLocked()
        }
        wakeOnSleep = true
      }
    }
    sleepCancelHold?.invoke()
    if (wakeOnSleep) {
      actions.wakeScreen()
      return
    }
    if (consumedWakeRelease) {
      return
    }

    if (button == MOUSE_BTN_RIGHT) {
      if (!isDown) {
        actions.performNavAction(DirectStreamProtocol.SPECIAL_ANDROID_BACK)
      }
      return
    }
    if (button == MOUSE_BTN_MIDDLE) {
      if (!isDown) {
        actions.performNavAction(DirectStreamProtocol.SPECIAL_ANDROID_HOME)
      }
      return
    }
    if (button != MOUSE_BTN_LEFT) return

    var tapPos: Pair<Float, Float>? = null
    var tapDurationMs = 50L
    var strokePts: List<Pair<Float, Float>>? = null
    var strokeDurMs = 80L
    var endContinueArgs: ContinuedSegmentArgs? = null
    var cancelMouseHold: (() -> Unit)? = null
    var scheduledGeneration: Long? = null

    synchronized(mouseLock) {
      lastMouseX = sx
      lastMouseY = sy
      if (isDown) {
        val nowMs = nowMsProvider()
        mousePressGeneration++
        scheduledGeneration = mousePressGeneration
        cancelMouseHold = cancelPendingMouseHold
        cancelPendingMouseHold = null
        leftDown = true
        downX = sx
        downY = sy
        currentDragX = sx
        currentDragY = sy
        lastDispatchedDragX = sx
        lastDispatchedDragY = sy
        downAtMs = nowMs
        movedDuringDown = false
        continuedHandle = null
        continuedInFlight = false
        continuedStrokeStarted = false
        pendingDragRelease = false
        dragPath.clear()
        dragPath.add(sx to sy)
        recentDragSamples.clear()
        recordDragSampleLocked(sx, sy, nowMs)
      } else if (leftDown) {
        val nowMs = nowMsProvider()
        mousePressGeneration++
        cancelMouseHold = cancelPendingMouseHold
        cancelPendingMouseHold = null
        leftDown = false
        currentDragX = sx
        currentDragY = sy
        val lastSample = recentDragSamples.lastOrNull()
        if (lastSample == null || hypot((sx - lastSample.x).toDouble(), (sy - lastSample.y).toDouble()) >= 1.0) {
          recordDragSampleLocked(sx, sy, nowMs)
        }
        val dist = hypot((sx - downX).toDouble(), (sy - downY).toDouble())
        val elapsed = (nowMs - downAtMs).coerceIn(45L, 1200L)
        val swipeElapsed = (nowMs - downAtMs).coerceIn(20L, 800L)
        if (continuedStrokeStarted) {
          if (continuedInFlight) {
            pendingDragRelease = true
          } else {
            val h = continuedHandle
            if (h != null) {
              val fromX = lastDispatchedDragX
              val fromY = lastDispatchedDragY
              val (endPt, relDurMs) = computeReleaseSegmentLocked(fromX, fromY, sx, sy, nowMs)
              lastDispatchedDragX = endPt.first
              lastDispatchedDragY = endPt.second
              continuedHandle = null
              continuedStrokeStarted = false
              endContinueArgs = ContinuedSegmentArgs(
                handle = h,
                fromX = fromX,
                fromY = fromY,
                toX = endPt.first,
                toY = endPt.second,
                durationMs = relDurMs,
                willContinue = false,
              )
            }
          }
        } else if (!movedDuringDown && dist < DRAG_START_PX) {
          tapPos = downX to downY
          tapDurationMs = elapsed
        } else {
          if (dragPath.lastOrNull() != (sx to sy)) {
            dragPath.add(sx to sy)
          }
          strokePts = dragPath.toList()
          strokeDurMs = swipeElapsed
          dragPath.clear()
        }
      }
    }

    cancelMouseHold?.invoke()
    val genToSchedule = scheduledGeneration
    if (genToSchedule != null && delayScheduler != null) {
      val cancelToken = delayScheduler.schedule(MOUSE_LONG_PRESS_HOLD_MS) {
        onMouseHoldTimeout(genToSchedule)
      }
      var keepToken = false
      synchronized(mouseLock) {
        if (leftDown && mousePressGeneration == genToSchedule && !continuedStrokeStarted) {
          cancelPendingMouseHold = cancelToken
          keepToken = true
        }
      }
      if (!keepToken) {
        cancelToken()
      }
    }
    when {
      endContinueArgs != null -> {
        val args = endContinueArgs!!
        actions.continueDrag(
          prevHandle = args.handle,
          fromX = args.fromX,
          fromY = args.fromY,
          toX = args.toX,
          toY = args.toY,
          durationMs = args.durationMs,
          willContinue = false,
        ) { _, _ -> }
      }
      tapPos != null -> actions.performTap(tapPos!!.first, tapPos!!.second, tapDurationMs)
      strokePts != null -> actions.performStroke(strokePts!!, strokeDurMs)
    }
  }

  private fun onMouseHoldTimeout(expectedGen: Long) {
    var holdStartPt: Pair<Float, Float>? = null
    synchronized(mouseLock) {
      if (
        leftDown &&
        mousePressGeneration == expectedGen &&
        !continuedStrokeStarted &&
        !continuedInFlight &&
        effectiveMode() == AndroidHostMode.REMOTE_CONTROL
      ) {
        cancelPendingMouseHold = null
        continuedStrokeStarted = true
        continuedInFlight = true
        lastDispatchedDragX = downX
        lastDispatchedDragY = downY
        holdStartPt = downX to downY
      }
    }
    holdStartPt?.let { (hx, hy) ->
      dispatchContinuedDragStart(hx, hy, hx, hy)
    }
  }

  private fun recordSampleToDeque(
    samples: ArrayDeque<DragSample>,
    x: Float,
    y: Float,
    nowMs: Long,
  ) {
    val last = samples.lastOrNull()
    if (last != null && last.atMs == nowMs && last.x == x && last.y == y) return
    if (last != null && hypot((x - last.x).toDouble(), (y - last.y).toDouble()) < 1.0 && (nowMs - last.atMs) < 12L) {
      return
    }
    while (samples.isNotEmpty() && (nowMs - samples.first().atMs) > 80L) {
      samples.removeFirst()
    }
    while (samples.size >= 8) {
      samples.removeFirst()
    }
    samples.addLast(DragSample(x, y, nowMs))
  }

  private fun recordDragSampleLocked(x: Float, y: Float, nowMs: Long) {
    recordSampleToDeque(recentDragSamples, x, y, nowMs)
  }

  private fun computeRecentVelocityPxPerMs(
    samples: ArrayDeque<DragSample>,
    nowMs: Long,
  ): Pair<Float, Float>? {
    val latest = samples.lastOrNull() ?: return null
    if ((nowMs - latest.atMs) > 60L) {
      return null
    }
    var anchor: DragSample? = null
    for (i in samples.indices.reversed()) {
      val candidate = samples[i]
      val spanMs = latest.atMs - candidate.atMs
      if (spanMs in 10L..80L) {
        anchor = candidate
        if (spanMs >= 16L) {
          break
        }
      }
    }
    val chosen = anchor ?: return null
    val spanMs = (latest.atMs - chosen.atMs).toFloat()
    if (spanMs <= 0f) return null
    val vx = (latest.x - chosen.x) / spanMs
    val vy = (latest.y - chosen.y) / spanMs
    return vx to vy
  }

  private fun computeReleaseSegmentFromSamples(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    samples: ArrayDeque<DragSample>,
    nowMs: Long,
  ): Pair<Pair<Float, Float>, Long> {
    val directDist = hypot((toX - fromX).toDouble(), (toY - fromY).toDouble())
    val vel = computeRecentVelocityPxPerMs(samples, nowMs)
    val recentSpeed = if (vel != null) hypot(vel.first.toDouble(), vel.second.toDouble()) else 0.0
    if (directDist >= 6.0) {
      val durMs = if (recentSpeed >= 0.45 && directDist < recentSpeed * 16.0) {
        (directDist / recentSpeed).roundToLong().coerceIn(2L, 16L)
      } else {
        16L
      }
      return (toX to toY) to durMs
    }
    if (vel == null || recentSpeed < 0.45) {
      return (toX to toY) to 10L
    }
    val (vx, vy) = vel
    val maxX = (displayWidth - 1).coerceAtLeast(1).toFloat()
    val maxY = (displayHeight - 1).coerceAtLeast(1).toFloat()
    val stepX = (vx * 16f).coerceIn(-120f, 120f)
    val stepY = (vy * 16f).coerceIn(-120f, 120f)
    val projX = (fromX + stepX).coerceIn(0f, maxX)
    val projY = (fromY + stepY).coerceIn(0f, maxY)
    val unclippedDist = hypot(stepX.toDouble(), stepY.toDouble())
    val clippedDist = hypot((projX - fromX).toDouble(), (projY - fromY).toDouble())
    val durMs = if (clippedDist + 1.0 < unclippedDist) {
      if (clippedDist < 1.0) {
        1L
      } else {
        (clippedDist / recentSpeed).roundToLong().coerceIn(2L, 16L)
      }
    } else {
      16L
    }
    return (projX to projY) to durMs
  }

  private fun computeReleaseSegmentLocked(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    nowMs: Long,
  ): Pair<Pair<Float, Float>, Long> =
    computeReleaseSegmentFromSamples(fromX, fromY, toX, toY, recentDragSamples, nowMs)

  private fun dispatchContinuedDragStart(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
  ) {
    val started = actions.startContinuedDrag(fromX, fromY, toX, toY, 16L) { completed, handle ->
      onContinuedSegmentFinished(completed, handle)
    }
    if (!started) {
      synchronized(mouseLock) {
        continuedInFlight = false
        continuedStrokeStarted = false
        continuedHandle = null
        pendingDragRelease = false
      }
    }
  }

  private fun dispatchContinuedDragSegment(args: ContinuedSegmentArgs) {
    val ok = actions.continueDrag(
      prevHandle = args.handle,
      fromX = args.fromX,
      fromY = args.fromY,
      toX = args.toX,
      toY = args.toY,
      durationMs = args.durationMs,
      willContinue = args.willContinue,
    ) { c2, h2 ->
      if (args.willContinue) {
        onContinuedSegmentFinished(c2, h2)
      }
    }
    if (args.willContinue && !ok) {
      synchronized(mouseLock) {
        continuedInFlight = false
        continuedHandle = null
        continuedStrokeStarted = false
        pendingDragRelease = false
      }
    }
  }

  private fun onContinuedSegmentFinished(completed: Boolean, handle: Any) {
    val nextArgs = synchronized<ContinuedSegmentArgs?>(mouseLock) {
      continuedInFlight = false
      if (!completed) {
        continuedHandle = null
        continuedStrokeStarted = false
        pendingDragRelease = false
        return@synchronized null
      }
      val fromX = lastDispatchedDragX
      val fromY = lastDispatchedDragY
      if (!leftDown || pendingDragRelease) {
        val nowMs = nowMsProvider()
        val (endPt, relDurMs) = computeReleaseSegmentLocked(fromX, fromY, currentDragX, currentDragY, nowMs)
        lastDispatchedDragX = endPt.first
        lastDispatchedDragY = endPt.second
        pendingDragRelease = false
        continuedStrokeStarted = false
        continuedHandle = null
        ContinuedSegmentArgs(
          handle = handle,
          fromX = fromX,
          fromY = fromY,
          toX = endPt.first,
          toY = endPt.second,
          durationMs = relDurMs,
          willContinue = false,
        )
      } else {
        val toX = currentDragX
        val toY = currentDragY
        val dist = hypot((toX - fromX).toDouble(), (toY - fromY).toDouble())
        if (dist < 1.0) {
          continuedHandle = handle
          return@synchronized null
        }
        continuedHandle = null
        continuedInFlight = true
        lastDispatchedDragX = toX
        lastDispatchedDragY = toY
        ContinuedSegmentArgs(
          handle = handle,
          fromX = fromX,
          fromY = fromY,
          toX = toX,
          toY = toY,
          durationMs = if (dist >= 80.0) 16L else 20L,
          willContinue = true,
        )
      }
    } ?: return

    dispatchContinuedDragSegment(nextArgs)
  }

  fun handleMouseScroll(payload: ByteArray) {
    if (payload.size < 4) return
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val dx = bb.short.toInt()
    val dy = bb.short.toInt()
    if (dx == 0 && dy == 0) return

    val anchorX: Float
    val anchorY: Float
    synchronized(mouseLock) {
      anchorX = lastMouseX.coerceIn(displayWidth * 0.15f, displayWidth * 0.85f)
      anchorY = lastMouseY.coerceIn(displayHeight * 0.15f, displayHeight * 0.85f)
    }

    if (effectiveMode() == AndroidHostMode.VIEW_AND_GUIDE) {
      val label = when {
        dy > 0 -> "向上滑动"
        dy < 0 -> "向下滑动"
        dx > 0 -> "向右滑动"
        else -> "向左滑动"
      }
      actions.showGuideRipple(anchorX, anchorY, label, secondary = true)
      return
    }

    val scrollDistY = (displayHeight * 0.22f).coerceIn(120f, 520f)
    val scrollDistX = (displayWidth * 0.22f).coerceIn(100f, 420f)
    // Wheel dy > 0 scrolls up -> drag finger down (+Y) so top content reveals.
    val stepY = (dy / 120f).coerceIn(-3f, 3f) * scrollDistY
    val stepX = (dx / 120f).coerceIn(-3f, 3f) * (-scrollDistX)

    val endX = (anchorX + stepX).coerceIn(10f, (displayWidth - 10).coerceAtLeast(10).toFloat())
    val endY = (anchorY + stepY).coerceIn(10f, (displayHeight - 10).coerceAtLeast(10).toFloat())
    actions.performStroke(listOf(anchorX to anchorY, endX to endY), 180L)
  }

  fun handleTouchInput(payload: ByteArray) {
    if (payload.isEmpty()) return
    val count = (payload[0].toInt() and 0xFF).coerceAtMost(DirectStreamProtocol.MAX_TOUCH_CONTACTS)
    if (count == 0 || payload.size < 1 + count * 6) return

    val contacts = ArrayList<DirectStreamProtocol.TouchContact>(count)
    val bb = ByteBuffer.wrap(payload, 1, count * 6).order(ByteOrder.BIG_ENDIAN)
    for (i in 0 until count) {
      val id = bb.get().toInt() and 0xFF
      val phase = bb.get().toInt() and 0xFF
      val x = bb.short.toInt() and 0xFFFF
      val y = bb.short.toInt() and 0xFFFF
      contacts.add(DirectStreamProtocol.TouchContact(id = id, phase = phase, x = x, y = y))
    }

    if (effectiveMode() == AndroidHostMode.VIEW_AND_GUIDE) {
      contacts.forEach { c ->
        val (sx, sy) = mapStreamToScreen(c.x, c.y)
        when (c.phase) {
          DirectStreamProtocol.TOUCH_PHASE_DOWN -> actions.showGuideRipple(sx, sy, "点这里", secondary = false)
          DirectStreamProtocol.TOUCH_PHASE_MOVE -> actions.showGuidePointer(sx, sy)
        }
      }
      return
    }

    val screenInteractive = actions.isScreenInteractive()
    var needWake = false
    val nextStep = synchronized(touchLock) {
      val now = nowMsProvider()
      for (c in contacts) {
        val (sx, sy) = mapStreamToScreen(c.x, c.y)
        when (c.phase) {
          DirectStreamProtocol.TOUCH_PHASE_DOWN -> {
            if (!screenInteractive) {
              wakeConsumedTouchIds.add(c.id)
              needWake = true
            } else {
              wakeConsumedTouchIds.remove(c.id)
              val finger = ActiveTouchFinger(
                pointerId = c.id,
                currentX = sx,
                currentY = sy,
                lastDispatchedX = sx,
                lastDispatchedY = sy,
              )
              recordSampleToDeque(finger.recentSamples, sx, sy, now)
              activeFingers[c.id] = finger
            }
          }
          DirectStreamProtocol.TOUCH_PHASE_MOVE -> {
            if (c.id in wakeConsumedTouchIds || !screenInteractive) {
              continue
            }
            val existing = activeFingers[c.id]
            if (existing != null) {
              existing.currentX = sx
              existing.currentY = sy
              recordSampleToDeque(existing.recentSamples, sx, sy, now)
            } else {
              val finger = ActiveTouchFinger(
                pointerId = c.id,
                currentX = sx,
                currentY = sy,
                lastDispatchedX = sx,
                lastDispatchedY = sy,
              )
              recordSampleToDeque(finger.recentSamples, sx, sy, now)
              activeFingers[c.id] = finger
            }
          }
          DirectStreamProtocol.TOUCH_PHASE_UP,
          DirectStreamProtocol.TOUCH_PHASE_CANCEL -> {
            if (wakeConsumedTouchIds.remove(c.id)) {
              continue
            }
            if (!screenInteractive) {
              activeFingers.remove(c.id)
              lastTouchCoords.remove(c.id)
              if (c.phase == DirectStreamProtocol.TOUCH_PHASE_UP) {
                needWake = true
              }
              continue
            }
            val existing = activeFingers[c.id]
            if (existing != null) {
              existing.currentX = sx
              existing.currentY = sy
              existing.pendingRelease = true
              existing.cancelled = (c.phase == DirectStreamProtocol.TOUCH_PHASE_CANCEL)
            }
          }
        }
      }
      if (!touchInFlight) prepareNextTouchStepLocked(now) else null
    }
    if (needWake) {
      actions.wakeScreen()
    }
    nextStep?.let { dispatchTouchStep(it) }
  }

  private fun prepareNextTouchStepLocked(nowMs: Long): TouchStepDispatch? {
    if (activeFingers.isEmpty()) return null
    val hasNew = activeFingers.values.any { it.handle == null }
    val hasReleasing = activeFingers.values.any { it.pendingRelease }
    val hasMoved = activeFingers.values.any {
      hypot((it.currentX - it.lastDispatchedX).toDouble(), (it.currentY - it.lastDispatchedY).toDouble()) >= 1.0
    }
    if (!hasNew && !hasReleasing && !hasMoved) return null

    val isSingleFingerRelease = activeFingers.size == 1 && hasReleasing
    var maxDist = 0.0
    var singleRelDurMs = 10L
    val specs = ArrayList<ContinuedTouchStrokeSpec>(activeFingers.size)
    val removedIds = ArrayList<Int>()

    for (finger in activeFingers.values) {
      val prevHandle = finger.handle
      val fromX = finger.lastDispatchedX
      val fromY = finger.lastDispatchedY
      val willContinue = !finger.pendingRelease
      val toPt: Pair<Float, Float> = if (finger.pendingRelease && prevHandle != null && isSingleFingerRelease && !finger.cancelled) {
        val (endPt, relDur) = computeReleaseSegmentFromSamples(
          fromX = fromX,
          fromY = fromY,
          toX = finger.currentX,
          toY = finger.currentY,
          samples = finger.recentSamples,
          nowMs = nowMs,
        )
        singleRelDurMs = relDur
        endPt
      } else {
        finger.currentX to finger.currentY
      }
      val dist = hypot((toPt.first - fromX).toDouble(), (toPt.second - fromY).toDouble())
      if (dist > maxDist) {
        maxDist = dist
      }
      specs.add(
        ContinuedTouchStrokeSpec(
          pointerId = finger.pointerId,
          prevHandle = prevHandle,
          fromX = fromX,
          fromY = fromY,
          toX = toPt.first,
          toY = toPt.second,
          willContinue = willContinue,
        ),
      )
      if (willContinue) {
        finger.lastDispatchedX = toPt.first
        finger.lastDispatchedY = toPt.second
        finger.handle = null
        lastTouchCoords[finger.pointerId] = toPt
      } else {
        lastTouchCoords.remove(finger.pointerId)
        removedIds.add(finger.pointerId)
      }
    }

    for (id in removedIds) {
      activeFingers.remove(id)
    }

    val durationMs = when {
      isSingleFingerRelease -> singleRelDurMs
      !hasMoved && maxDist < 1.0 -> 10L
      maxDist >= 80.0 -> 16L
      else -> 20L
    }
    touchInFlight = true
    return TouchStepDispatch(specs = specs, durationMs = durationMs)
  }

  private fun dispatchTouchStep(step: TouchStepDispatch) {
    val ok = actions.dispatchContinuedTouchStep(step.specs, step.durationMs) { completed, nextHandles ->
      onTouchStepCompleted(completed, nextHandles)
    }
    if (!ok) {
      synchronized(touchLock) {
        touchInFlight = false
        for (finger in activeFingers.values) {
          finger.handle = null
        }
      }
    }
  }

  private fun onTouchStepCompleted(completed: Boolean, nextHandles: Map<Int, Any>) {
    val nextStep = synchronized(touchLock) {
      touchInFlight = false
      if (!completed) {
        val iter = activeFingers.values.iterator()
        while (iter.hasNext()) {
          val finger = iter.next()
          if (finger.pendingRelease) {
            iter.remove()
          } else {
            finger.handle = null
          }
        }
        return@synchronized null
      }
      if (activeFingers.isEmpty() && nextHandles.isNotEmpty()) {
        val orphanLift = nextHandles.entries.map { (id, handle) ->
          val (ox, oy) = lastTouchCoords.remove(id) ?: (0f to 0f)
          ContinuedTouchStrokeSpec(
            pointerId = id,
            prevHandle = handle,
            fromX = ox,
            fromY = oy,
            toX = ox,
            toY = oy,
            willContinue = false,
          )
        }
        lastTouchCoords.clear()
        touchInFlight = true
        return@synchronized TouchStepDispatch(specs = orphanLift, durationMs = 10L, releaseOnFail = true)
      }
      for ((id, handle) in nextHandles) {
        activeFingers[id]?.handle = handle
      }
      prepareNextTouchStepLocked(nowMsProvider())
    } ?: return

    if (nextStep.releaseOnFail) {
      val ok = actions.dispatchContinuedTouchStep(nextStep.specs, nextStep.durationMs) { _, _ ->
        synchronized(touchLock) {
          touchInFlight = false
        }
      }
      if (!ok) {
        synchronized(touchLock) {
          touchInFlight = false
        }
      }
      return
    }
    dispatchTouchStep(nextStep)
  }

  fun handleSpecialAction(payload: ByteArray) {
    if (payload.isEmpty()) return
    val action = payload[0].toInt() and 0xFF
    if (effectiveMode() == AndroidHostMode.VIEW_AND_GUIDE) {
      val label = when (action) {
        DirectStreamProtocol.SPECIAL_ANDROID_BACK -> "建议：返回上一页"
        DirectStreamProtocol.SPECIAL_ANDROID_HOME,
        DirectStreamProtocol.SPECIAL_WIN_TAP -> "建议：回到桌面"
        DirectStreamProtocol.SPECIAL_ANDROID_RECENTS -> "建议：查看多任务"
        DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN -> "建议：锁屏"
        DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS -> "建议：打开通知栏"
        DirectStreamProtocol.SPECIAL_ANDROID_SWITCH_IME -> "建议：切换输入法"
        else -> null
      }
      if (label != null) {
        actions.showGuideRipple(displayWidth / 2f, displayHeight * 0.78f, label, secondary = true)
      }
      return
    }
    if (action != DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN && wakeIfScreenSleeping()) {
      return
    }
    if (action == DirectStreamProtocol.SPECIAL_ANDROID_SWITCH_IME) {
      actions.openInputMethodPicker()
      return
    }
    actions.performNavAction(action)
  }

  fun handleTextInput(payload: ByteArray) {
    if (payload.isEmpty()) return
    if (effectiveMode() != AndroidHostMode.REMOTE_CONTROL) return
    if (wakeIfScreenSleeping()) return
    val text = payload.toString(Charsets.UTF_8)
    if (text.isNotEmpty()) {
      actions.injectText(text)
    }
  }

  fun handleKeyEvent(payload: ByteArray) {
    if (payload.size < 3) return
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val scancode = bb.short.toInt() and 0xFFFF
    val flags = bb.get().toInt() and 0xFF
    val isDown = (flags and 0x01) != 0
    val isExtended = (flags and 0x02) != 0
    val hasNumLock = (flags and 0x04) != 0
    val numLockOn = (flags and 0x08) != 0

    when (scancode) {
      0x2A -> { leftShiftDown = isDown; return }
      0x36 -> { rightShiftDown = isDown; return }
      0x1D -> {
        if (isExtended) rightCtrlDown = isDown else leftCtrlDown = isDown
        return
      }
      0x38 -> {
        if (isExtended) rightAltDown = isDown else leftAltDown = isDown
        return
      }
      0x3A -> {
        if (isDown) capsLockOn = !capsLockOn
        return
      }
    }

    if (!isDown) return
    if (effectiveMode() != AndroidHostMode.REMOTE_CONTROL) return
    if (wakeIfScreenSleeping()) return

    // Global navigation shortcuts even on desktop physical keyboards.
    if ((scancode == 0x5B || scancode == 0x5C) && isExtended) { // Left/Right Win key -> Home
      actions.performNavAction(DirectStreamProtocol.SPECIAL_ANDROID_HOME)
      return
    }
    if (scancode == 0x01) { // Esc -> Back
      actions.performNavAction(DirectStreamProtocol.SPECIAL_ANDROID_BACK)
      return
    }

    val shiftDown = leftShiftDown || rightShiftDown
    val ctrlDown = leftCtrlDown || rightCtrlDown
    val altDown = leftAltDown || rightAltDown

    if (ctrlDown && !altDown) {
      val editorAction = when (scancode) {
        0x1E -> HostEditorAction.SELECT_ALL // Ctrl+A
        0x2E -> HostEditorAction.COPY // Ctrl+C
        0x2F -> HostEditorAction.PASTE // Ctrl+V
        0x2D -> HostEditorAction.CUT // Ctrl+X
        0x2C -> HostEditorAction.UNDO // Ctrl+Z
        0x15 -> HostEditorAction.REDO // Ctrl+Y
        else -> null
      }
      if (editorAction != null) {
        actions.performEditorContextAction(editorAction)
      }
      return
    }
    if (ctrlDown || altDown) return

    if (scancode == 0x0E) { // Backspace
      actions.performBackspace()
      return
    }
    if (scancode == 0x1C) { // Enter (main or numpad)
      if (!actions.performImeEnter()) {
        actions.injectText("\n")
      }
      return
    }
    if (scancode == 0x0F && !isExtended) { // Tab
      actions.performEditorKey(HostEditorKey.TAB, shiftDown)
      return
    }

    if (isExtended) {
      val extKey = when (scancode) {
        0x4B -> HostEditorKey.DPAD_LEFT
        0x4D -> HostEditorKey.DPAD_RIGHT
        0x48 -> HostEditorKey.DPAD_UP
        0x50 -> HostEditorKey.DPAD_DOWN
        0x53 -> HostEditorKey.FORWARD_DEL
        0x47 -> HostEditorKey.MOVE_HOME
        0x4F -> HostEditorKey.MOVE_END
        else -> null
      }
      if (extKey != null) {
        actions.performEditorKey(extKey, shiftDown)
        return
      }
      if (scancode == 0x35) { // Numpad '/'
        actions.injectText("/")
        return
      }
      return
    }

    when (scancode) {
      0x37 -> { actions.injectText("*"); return }
      0x4A -> { actions.injectText("-"); return }
      0x4E -> { actions.injectText("+"); return }
      in 0x47..0x53 -> {
        if (!hasNumLock || numLockOn) {
          val numCh = when (scancode) {
            0x47 -> '7'
            0x48 -> '8'
            0x49 -> '9'
            0x4B -> '4'
            0x4C -> '5'
            0x4D -> '6'
            0x4F -> '1'
            0x50 -> '2'
            0x51 -> '3'
            0x52 -> '0'
            0x53 -> '.'
            else -> null
          }
          if (numCh != null) {
            actions.injectText(numCh.toString())
          }
        } else {
          val navKey = when (scancode) {
            0x47 -> HostEditorKey.MOVE_HOME
            0x48 -> HostEditorKey.DPAD_UP
            0x4B -> HostEditorKey.DPAD_LEFT
            0x4D -> HostEditorKey.DPAD_RIGHT
            0x4F -> HostEditorKey.MOVE_END
            0x50 -> HostEditorKey.DPAD_DOWN
            0x53 -> HostEditorKey.FORWARD_DEL
            else -> null
          }
          if (navKey != null) {
            actions.performEditorKey(navKey, shiftDown)
          }
        }
        return
      }
    }

    val ch = mapUsScancodeToChar(scancode, shifted = shiftDown, capsLock = capsLockOn)
    if (ch != null) {
      actions.injectText(ch.toString())
    }
  }

  private fun wakeIfScreenSleeping(): Boolean {
    if (actions.isScreenInteractive()) {
      return false
    }
    actions.wakeScreen()
    return true
  }

  private fun clearLeftDragTrackingLocked(): (() -> Unit)? {
    mousePressGeneration++
    val cancelHold = cancelPendingMouseHold
    cancelPendingMouseHold = null
    leftDown = false
    continuedHandle = null
    continuedInFlight = false
    continuedStrokeStarted = false
    pendingDragRelease = false
    dragPath.clear()
    recentDragSamples.clear()
    return cancelHold
  }

  companion object {
    const val MOUSE_BTN_LEFT = 1
    const val MOUSE_BTN_RIGHT = 2
    const val MOUSE_BTN_MIDDLE = 3
    private const val DRAG_START_PX = 14.0
    const val MOUSE_LONG_PRESS_HOLD_MS = 220L

    fun mapUsScancodeToChar(scancode: Int, shifted: Boolean, capsLock: Boolean = false): Char? {
      val letterUpper = shifted xor capsLock
      return when (scancode) {
        0x02 -> if (shifted) '!' else '1'
        0x03 -> if (shifted) '@' else '2'
        0x04 -> if (shifted) '#' else '3'
        0x05 -> if (shifted) '$' else '4'
        0x06 -> if (shifted) '%' else '5'
        0x07 -> if (shifted) '^' else '6'
        0x08 -> if (shifted) '&' else '7'
        0x09 -> if (shifted) '*' else '8'
        0x0A -> if (shifted) '(' else '9'
        0x0B -> if (shifted) ')' else '0'
        0x0C -> if (shifted) '_' else '-'
        0x0D -> if (shifted) '+' else '='
        0x10 -> if (letterUpper) 'Q' else 'q'
        0x11 -> if (letterUpper) 'W' else 'w'
        0x12 -> if (letterUpper) 'E' else 'e'
        0x13 -> if (letterUpper) 'R' else 'r'
        0x14 -> if (letterUpper) 'T' else 't'
        0x15 -> if (letterUpper) 'Y' else 'y'
        0x16 -> if (letterUpper) 'U' else 'u'
        0x17 -> if (letterUpper) 'I' else 'i'
        0x18 -> if (letterUpper) 'O' else 'o'
        0x19 -> if (letterUpper) 'P' else 'p'
        0x1A -> if (shifted) '{' else '['
        0x1B -> if (shifted) '}' else ']'
        0x1E -> if (letterUpper) 'A' else 'a'
        0x1F -> if (letterUpper) 'S' else 's'
        0x20 -> if (letterUpper) 'D' else 'd'
        0x21 -> if (letterUpper) 'F' else 'f'
        0x22 -> if (letterUpper) 'G' else 'g'
        0x23 -> if (letterUpper) 'H' else 'h'
        0x24 -> if (letterUpper) 'J' else 'j'
        0x25 -> if (letterUpper) 'K' else 'k'
        0x26 -> if (letterUpper) 'L' else 'l'
        0x27 -> if (shifted) ':' else ';'
        0x28 -> if (shifted) '"' else '\''
        0x29 -> if (shifted) '~' else '`'
        0x2B -> if (shifted) '|' else '\\'
        0x2C -> if (letterUpper) 'Z' else 'z'
        0x2D -> if (letterUpper) 'X' else 'x'
        0x2E -> if (letterUpper) 'C' else 'c'
        0x2F -> if (letterUpper) 'V' else 'v'
        0x30 -> if (letterUpper) 'B' else 'b'
        0x31 -> if (letterUpper) 'N' else 'n'
        0x32 -> if (letterUpper) 'M' else 'm'
        0x33 -> if (shifted) '<' else ','
        0x34 -> if (shifted) '>' else '.'
        0x35 -> if (shifted) '?' else '/'
        0x39 -> ' '
        else -> null
      }
    }
  }
}

private fun HostInputActions.showPointerSafe(x: Float, y: Float) {
  showGuidePointer(x, y)
}

/**
 * Concrete Android implementation binding [HostInputActions] to [RdpAccessibilityService],
 * [AndroidHostGuideOverlay], and clipboard fallback suppression.
 */
class AndroidHostInputExecutor(
  private val guideOverlay: AndroidHostGuideOverlay,
  private val screenDimmer: AndroidHostScreenDimmer? = null,
  private val onClipboardFallbackWrite: ((String) -> Unit)? = null,
  private val onOpenInputMethodPicker: (() -> Boolean)? = null,
) : HostInputActions {
  override fun isControlInjectionReady(): Boolean = RdpAccessibilityService.isGestureControlReady()

  override fun isScreenInteractive(): Boolean = screenDimmer?.isScreenInteractive() ?: true

  override fun wakeScreen(): Boolean = screenDimmer?.wakeScreen() ?: false

  override fun showGuidePointer(x: Float, y: Float) {
    guideOverlay.showPointer(x, y)
  }

  override fun showGuideRipple(x: Float, y: Float, label: String?, secondary: Boolean) {
    guideOverlay.showRipple(x, y, label, secondary)
  }

  override fun performTap(x: Float, y: Float, durationMs: Long): Boolean =
    RdpAccessibilityService.performTap(x, y, durationMs)

  override fun performStroke(points: List<Pair<Float, Float>>, durationMs: Long): Boolean =
    RdpAccessibilityService.performStroke(points, durationMs)

  override fun performMultiTouch(strokes: List<Pair<List<Pair<Float, Float>>, Long>>): Boolean =
    RdpAccessibilityService.performMultiTouchGesture(strokes)

  override fun performNavAction(action: Int): Boolean =
    RdpAccessibilityService.performAndroidNavAction(action)

  override fun openInputMethodPicker(): Boolean =
    onOpenInputMethodPicker?.invoke() ?: false

  override fun injectText(text: String): Boolean =
    AndroidHostImeService.commitText(text) ||
      RdpAccessibilityService.injectText(text, onClipboardFallbackWrite)

  override fun performBackspace(): Boolean =
    AndroidHostImeService.performBackspace() || RdpAccessibilityService.performBackspace()

  override fun performImeEnter(): Boolean =
    AndroidHostImeService.performImeEnter() || RdpAccessibilityService.performImeEnter()

  override fun performEditorKey(key: HostEditorKey, shifted: Boolean): Boolean {
    val keyCode = when (key) {
      HostEditorKey.DPAD_LEFT -> KeyEvent.KEYCODE_DPAD_LEFT
      HostEditorKey.DPAD_RIGHT -> KeyEvent.KEYCODE_DPAD_RIGHT
      HostEditorKey.DPAD_UP -> KeyEvent.KEYCODE_DPAD_UP
      HostEditorKey.DPAD_DOWN -> KeyEvent.KEYCODE_DPAD_DOWN
      HostEditorKey.FORWARD_DEL -> KeyEvent.KEYCODE_FORWARD_DEL
      HostEditorKey.MOVE_HOME -> KeyEvent.KEYCODE_MOVE_HOME
      HostEditorKey.MOVE_END -> KeyEvent.KEYCODE_MOVE_END
      HostEditorKey.TAB -> KeyEvent.KEYCODE_TAB
    }
    val metaState = if (shifted) KeyEvent.META_SHIFT_ON else 0
    return AndroidHostImeService.performKeyCode(keyCode, metaState)
  }

  override fun performEditorContextAction(action: HostEditorAction): Boolean {
    val actionId = when (action) {
      HostEditorAction.SELECT_ALL -> android.R.id.selectAll
      HostEditorAction.COPY -> android.R.id.copy
      HostEditorAction.PASTE -> android.R.id.paste
      HostEditorAction.CUT -> android.R.id.cut
      HostEditorAction.UNDO -> android.R.id.undo
      HostEditorAction.REDO -> android.R.id.redo
    }
    return AndroidHostImeService.performContextMenuAction(actionId)
  }

  override fun startContinuedDrag(
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean = RdpAccessibilityService.startContinuedStroke(fromX, fromY, toX, toY, durationMs) { ok, stroke ->
    onDone(ok, stroke)
  }

  override fun continueDrag(
    prevHandle: Any,
    fromX: Float,
    fromY: Float,
    toX: Float,
    toY: Float,
    durationMs: Long,
    willContinue: Boolean,
    onDone: (completed: Boolean, handle: Any) -> Unit,
  ): Boolean {
    val stroke = prevHandle as? GestureDescription.StrokeDescription ?: return false
    return RdpAccessibilityService.continueContinuedStroke(
      prevStroke = stroke,
      fromX = fromX,
      fromY = fromY,
      toX = toX,
      toY = toY,
      durationMs = durationMs,
      willContinue = willContinue,
    ) { ok, next ->
      onDone(ok, next)
    }
  }

  override fun dispatchContinuedTouchStep(
    strokes: List<ContinuedTouchStrokeSpec>,
    durationMs: Long,
    onDone: (completed: Boolean, handles: Map<Int, Any>) -> Unit,
  ): Boolean = RdpAccessibilityService.dispatchContinuedTouchStep(strokes, durationMs, onDone)
}

/**
 * Bidirectional Android clipboard bridge with echo suppression for [AndroidHostStreamerServer].
 */
class AndroidHostClipboardBridge(
  context: Context,
  private val onLocalClipboardChanged: (String) -> Unit,
) {
  private val clipboardManager =
    context.applicationContext.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private val lock = Any()
  private var lastRemoteText: String = ""
  private var lastRemoteWriteAtMs: Long = 0L
  private var lastSentText: String = ""
  private var registered = false

  private val listener = ClipboardManager.OnPrimaryClipChangedListener {
    val text = readCurrentText() ?: return@OnPrimaryClipChangedListener
    synchronized(lock) {
      val now = System.currentTimeMillis()
      if (text == lastRemoteText && now - lastRemoteWriteAtMs < 1500L) {
        return@OnPrimaryClipChangedListener
      }
      if (text == lastSentText) {
        return@OnPrimaryClipChangedListener
      }
      lastSentText = text
    }
    onLocalClipboardChanged(text)
  }

  fun start() {
    val cm = clipboardManager ?: return
    mainHandler.post {
      if (!registered) {
        runCatching {
          cm.addPrimaryClipChangedListener(listener)
          registered = true
        }
      }
    }
  }

  fun stop() {
    val cm = clipboardManager ?: return
    mainHandler.post {
      if (registered) {
        runCatching { cm.removePrimaryClipChangedListener(listener) }
        registered = false
      }
    }
  }

  fun applyRemoteClipboard(text: String) {
    val cm = clipboardManager ?: return
    if (text.isEmpty()) return
    markSuppressNextEcho(text)
    mainHandler.post {
      runCatching {
        cm.setPrimaryClip(ClipData.newPlainText("ldq-remote", text))
      }.onFailure { err ->
        Log.w(TAG, "applyRemoteClipboard failed: ${err.message}")
      }
    }
  }

  fun markSuppressNextEcho(text: String) {
    synchronized(lock) {
      lastRemoteText = text
      lastSentText = text
      lastRemoteWriteAtMs = System.currentTimeMillis()
    }
  }

  private fun readCurrentText(): String? {
    val cm = clipboardManager ?: return null
    return runCatching {
      val clip = cm.primaryClip ?: return@runCatching null
      if (clip.itemCount <= 0) return@runCatching null
      val seq = clip.getItemAt(0).text ?: return@runCatching null
      seq.toString().takeIf { it.isNotEmpty() && it.toByteArray(Charsets.UTF_8).size <= DirectStreamProtocol.MAX_CLIPBOARD_UTF8_BYTES }
    }.getOrNull()
  }

  companion object {
    private const val TAG = "AndroidHostClipboard"
  }
}
