package com.ldq.rdp.input

import android.view.InputDevice
import android.view.MotionEvent
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Physical sensor range and resolution metadata for an Android `SOURCE_TOUCHPAD` device.
 *
 * Android's [InputDevice.MotionRange.getResolution] reports linear axis density in **units per mm**.
 * Normalizing raw sensor coordinates to isotropic `dp` (`160 / 25.4 ≈ 6.30 dp/mm`) lets
 * [VirtualTouchpadController] apply consistent physical-millimeter gesture thresholds across
 * different keyboard covers and trackpads even when X and Y sensor resolutions differ.
 */
data class PhysicalTouchpadGeometry(
  val minX: Float = 0f,
  val maxX: Float = 0f,
  val resXUnitsPerMm: Float = 0f,
  val minY: Float = 0f,
  val maxY: Float = 0f,
  val resYUnitsPerMm: Float = 0f,
) {
  val rangeX: Float
    get() = (maxX - minX).coerceAtLeast(0f)

  val rangeY: Float
    get() = (maxY - minY).coerceAtLeast(0f)

  fun resolvedUnitsPerMmX(): Float = resolveUnitsPerMm(
    range = rangeX,
    reportedRes = resXUnitsPerMm,
    defaultPhysicalMm = DEFAULT_TOUCHPAD_WIDTH_MM,
  )

  fun resolvedUnitsPerMmY(): Float = resolveUnitsPerMm(
    range = rangeY,
    reportedRes = resYUnitsPerMm,
    defaultPhysicalMm = DEFAULT_TOUCHPAD_HEIGHT_MM,
  )

  fun normalizeXToDp(rawX: Float): Float {
    val origin = if (rangeX > 0f) minX else 0f
    return ((rawX - origin) / resolvedUnitsPerMmX()) * DP_PER_MM
  }

  fun normalizeYToDp(rawY: Float): Float {
    val origin = if (rangeY > 0f) minY else 0f
    return ((rawY - origin) / resolvedUnitsPerMmY()) * DP_PER_MM
  }

  fun normalizedWidthDp(): Int {
    if (rangeX <= 0f) return 0
    return ((rangeX / resolvedUnitsPerMmX()) * DP_PER_MM).roundToInt().coerceAtLeast(0)
  }

  fun normalizedHeightDp(): Int {
    if (rangeY <= 0f) return 0
    return ((rangeY / resolvedUnitsPerMmY()) * DP_PER_MM).roundToInt().coerceAtLeast(0)
  }

  companion object {
    const val DP_PER_MM = 160f / 25.4f
    const val DEFAULT_TOUCHPAD_WIDTH_MM = 100f
    const val DEFAULT_TOUCHPAD_HEIGHT_MM = 60f
    private const val MIN_VALID_PHYSICAL_MM = 20f
    private const val MAX_VALID_PHYSICAL_MM = 350f
    private const val MIN_VALID_UNBOUNDED_RES = 1f
    private const val MAX_VALID_UNBOUNDED_RES = 500f
    private const val FALLBACK_UNITS_PER_MM = 10f

    internal fun resolveUnitsPerMm(
      range: Float,
      reportedRes: Float,
      defaultPhysicalMm: Float,
    ): Float {
      if (reportedRes.isFinite() && reportedRes > 0f) {
        if (range > 0f) {
          val impliedMm = range / reportedRes
          if (impliedMm in MIN_VALID_PHYSICAL_MM..MAX_VALID_PHYSICAL_MM) {
            return reportedRes
          }
        } else if (reportedRes in MIN_VALID_UNBOUNDED_RES..MAX_VALID_UNBOUNDED_RES) {
          return reportedRes
        }
      }
      if (range.isFinite() && range > 0f) {
        return (range / defaultPhysicalMm).coerceAtLeast(0.01f)
      }
      return FALLBACK_UNITS_PER_MM
    }
  }
}

/**
 * Pure Kotlin controller bridging captured Android physical touchpads (`SOURCE_TOUCHPAD`) to
 * LDQ Remote's full-screen precision touchpad gesture engine ([VirtualTouchpadController]), while
 * natively handling Clickpad mechanical button presses (`buttonState`), thumb-press + finger-drag,
 * multi-finger clickpad clicks, and physical-millimeter coordinate normalization.
 */
class PhysicalTouchpadController(
  private val pointerController: PointerCaptureController,
  private val sink: VirtualTouchpadController.ActionSink,
  naturalScroll: Boolean = true,
  threeFingerDrag: Boolean = false,
  pointerAcceleration: Boolean = false,
) {
  enum class FrameAction {
    DOWN,
    POINTER_DOWN,
    MOVE,
    POINTER_UP,
    UP,
    CANCEL,
    BUTTON_PRESS,
    BUTTON_RELEASE,
    HOVER_MOVE,
    OTHER,
  }

  private val virtualTouchpad = VirtualTouchpadController(
    pointerController = pointerController,
    sink = sink,
    touchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
    naturalScroll = naturalScroll,
    density = 1.0f,
    threeFingerDrag = threeFingerDrag,
    pointerAcceleration = pointerAcceleration,
    enableLongPressDrag = false,
    referenceTrackpadWidthDp = PHYSICAL_REFERENCE_TRACKPAD_WIDTH_DP,
    usePhysicalPointerSensitivity = true,
  )

  private val pressedButtons = LinkedHashMap<Int, RdpMouseButton>()
  private var lastButtonMask: Int = 0
  private var touchActive: Boolean = false
  private var hadPhysicalButtonInSequence: Boolean = false
  private val dragLastPoints = LinkedHashMap<Int, VirtualTouchpadController.TouchPoint>()
  private var lastHoverPointerId: Int = -1
  private var lastHoverPoint: VirtualTouchpadController.TouchPoint? = null

  val isPhysicalButtonHeld: Boolean
    get() = pressedButtons.isNotEmpty()

  val isAppSwitcherActive: Boolean
    get() = virtualTouchpad.isAppSwitcherActive

  fun updateConfig(
    naturalScroll: Boolean,
    threeFingerDrag: Boolean,
    pointerAcceleration: Boolean,
  ) {
    virtualTouchpad.updateConfig(
      mode = TouchInputMode.FULLSCREEN_TOUCHPAD,
      naturalScroll = naturalScroll,
      density = 1.0f,
      threeFingerDrag = threeFingerDrag,
      pointerAcceleration = pointerAcceleration,
    )
  }

  fun onTick(nowMs: Long) {
    virtualTouchpad.onTick(nowMs)
  }

  fun onScroll(hScroll: Float, vScroll: Float) {
    if (hScroll != 0f || vScroll != 0f) {
      sink.scroll(hScroll, vScroll, pointerController.cursorX, pointerController.cursorY)
    }
  }

  fun reset() {
    virtualTouchpad.externalPrimaryButtonHeld = false
    virtualTouchpad.reset()
    releaseAllPhysicalButtons()
    lastButtonMask = 0
    touchActive = false
    hadPhysicalButtonInSequence = false
    dragLastPoints.clear()
    lastHoverPointerId = -1
    lastHoverPoint = null
  }

  fun onEvent(
    action: FrameAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    buttonState: Int,
    rawPointers: List<VirtualTouchpadController.TouchPoint>,
    geometry: PhysicalTouchpadGeometry,
  ) {
    if (action == FrameAction.CANCEL) {
      reset()
      return
    }

    virtualTouchpad.updateViewportSize(
      widthPx = geometry.normalizedWidthDp(),
      heightPx = geometry.normalizedHeightDp(),
    )

    val pointers = ArrayList<VirtualTouchpadController.TouchPoint>(rawPointers.size)
    for (p in rawPointers) {
      pointers.add(
        VirtualTouchpadController.TouchPoint(
          id = p.id,
          xPx = geometry.normalizeXToDp(p.xPx),
          yPx = geometry.normalizeYToDp(p.yPx),
        ),
      )
    }

    if (action == FrameAction.HOVER_MOVE) {
      reconcileButtonState(
        action = action,
        changedPointerId = changedPointerId,
        eventTimeMs = eventTimeMs,
        buttonState = buttonState,
        pointers = pointers,
      )
      val first = pointers.firstOrNull()
      if (first != null) {
        val prev = lastHoverPoint
        if (lastHoverPointerId == first.id && prev != null) {
          val dxDp = first.xPx - prev.xPx
          val dyDp = first.yPx - prev.yPx
          if (hypot(dxDp, dyDp) >= MIN_DRAG_DELTA_DP) {
            virtualTouchpad.moveCursorByDp(dxDp, dyDp, eventTimeMs)
          }
        }
        lastHoverPointerId = first.id
        lastHoverPoint = first
      }
      return
    }

    lastHoverPointerId = -1
    lastHoverPoint = null

    val wasPhysicalButtonHeld = pressedButtons.isNotEmpty()
    val transitionedToReleased = reconcileButtonState(
      action = action,
      changedPointerId = changedPointerId,
      eventTimeMs = eventTimeMs,
      buttonState = buttonState,
      pointers = pointers,
    )

    if (action == FrameAction.DOWN) {
      touchActive = true
      if (pressedButtons.isEmpty()) {
        hadPhysicalButtonInSequence = false
      }
    }

    if (pressedButtons.isNotEmpty()) {
      handlePhysicalButtonHeldFrame(
        action = action,
        changedPointerId = changedPointerId,
        eventTimeMs = eventTimeMs,
        pointers = pointers,
      )
      return
    }

    if (transitionedToReleased) {
      if (action == FrameAction.UP) {
        touchActive = false
        hadPhysicalButtonInSequence = false
        dragLastPoints.clear()
        return
      }
      val remaining = remainingPointers(action, changedPointerId, pointers)
      if (remaining.size == 1) {
        touchActive = true
        virtualTouchpad.beginSyntheticTouchWithoutTap(eventTimeMs, remaining[0])
      } else if (remaining.isEmpty()) {
        touchActive = false
        hadPhysicalButtonInSequence = false
      }
      return
    }

    if (action == FrameAction.BUTTON_PRESS || action == FrameAction.BUTTON_RELEASE || action == FrameAction.OTHER) {
      return
    }

    if (hadPhysicalButtonInSequence && virtualTouchpad.isIdle) {
      if (action == FrameAction.UP) {
        touchActive = false
        hadPhysicalButtonInSequence = false
      }
      return
    }

    if (!touchActive && pointers.isNotEmpty()) {
      when (action) {
        FrameAction.MOVE -> {
          // Finger was already resting on the pad when pointer capture activated.
          touchActive = true
          if (pointers.size == 1) {
            virtualTouchpad.beginSyntheticTouchWithoutTap(eventTimeMs, pointers[0])
          } else {
            virtualTouchpad.onTouch(
              VirtualTouchpadController.TouchAction.DOWN,
              pointers[0].id,
              eventTimeMs,
              listOf(pointers[0]),
            )
            virtualTouchpad.suppressTapForCurrentGesture()
            virtualTouchpad.onTouch(
              VirtualTouchpadController.TouchAction.POINTER_DOWN,
              pointers[1].id,
              eventTimeMs,
              pointers,
            )
          }
          return
        }
        FrameAction.POINTER_DOWN -> {
          touchActive = true
          virtualTouchpad.onTouch(
            VirtualTouchpadController.TouchAction.DOWN,
            pointers[0].id,
            eventTimeMs,
            listOf(pointers[0]),
          )
          virtualTouchpad.suppressTapForCurrentGesture()
          if (pointers.size > 1) {
            virtualTouchpad.onTouch(
              VirtualTouchpadController.TouchAction.POINTER_DOWN,
              changedPointerId,
              eventTimeMs,
              pointers,
            )
          }
          return
        }
        FrameAction.POINTER_UP,
        FrameAction.UP -> {
          touchActive = false
          hadPhysicalButtonInSequence = false
          return
        }
        else -> Unit
      }
    }

    val touchAction = when (action) {
      FrameAction.DOWN -> VirtualTouchpadController.TouchAction.DOWN
      FrameAction.POINTER_DOWN -> VirtualTouchpadController.TouchAction.POINTER_DOWN
      FrameAction.MOVE -> VirtualTouchpadController.TouchAction.MOVE
      FrameAction.POINTER_UP -> VirtualTouchpadController.TouchAction.POINTER_UP
      FrameAction.UP -> VirtualTouchpadController.TouchAction.UP
    }

    if (wasPhysicalButtonHeld && hadPhysicalButtonInSequence) {
      virtualTouchpad.suppressTapForCurrentGesture()
    }

    virtualTouchpad.onTouch(
      action = touchAction,
      changedPointerId = changedPointerId,
      eventTimeMs = eventTimeMs,
      pointers = pointers,
    )

    if (action == FrameAction.UP) {
      touchActive = false
      hadPhysicalButtonInSequence = false
    }
  }

  /**
   * Diffs Android's [buttonState] bitmask against previously pressed physical buttons and emits
   * exact press/release transitions. Returns `true` if all physical buttons transitioned from
   * held -> released on this event.
   */
  private fun reconcileButtonState(
    action: FrameAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    buttonState: Int,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ): Boolean {
    val sanitizedMask = buttonState and SUPPORTED_BUTTON_MASK
    val changed = lastButtonMask xor sanitizedMask
    if (changed == 0) return false
    val wasHeld = pressedButtons.isNotEmpty()
    lastButtonMask = sanitizedMask

    val newlyPressedMasks = ArrayList<Int>(2)
    val newlyReleasedMasks = ArrayList<Int>(2)
    for ((mask, _) in PHYSICAL_BUTTON_MAP) {
      if ((changed and mask) != 0) {
        if ((sanitizedMask and mask) != 0) {
          newlyPressedMasks.add(mask)
        } else {
          newlyReleasedMasks.add(mask)
        }
      }
    }

    if (newlyPressedMasks.isNotEmpty()) {
      val twoFingerClick = virtualTouchpad.isTwoFingerTapCandidate ||
        (!wasHeld && action == FrameAction.POINTER_DOWN && pointers.size == 2 && !virtualTouchpad.isDraggingWithLeftButton)
      val threeFingerClick = virtualTouchpad.isThreeFingerTapCandidate ||
        (!wasHeld && action == FrameAction.POINTER_DOWN && pointers.size == 3 && !virtualTouchpad.isDraggingWithLeftButton)

      if (!wasHeld) {
        virtualTouchpad.externalPrimaryButtonHeld = true
        virtualTouchpad.reset()
        dragLastPoints.clear()
        for (p in remainingPointers(action, changedPointerId, pointers)) {
          dragLastPoints[p.id] = p
        }
      }
      hadPhysicalButtonInSequence = true

      val x = pointerController.cursorX
      val y = pointerController.cursorY
      for (mask in newlyPressedMasks) {
        val mapped = resolvePhysicalButton(mask, twoFingerClick = twoFingerClick, threeFingerClick = threeFingerClick)
        pressedButtons[mask] = mapped
        sink.mouseButton(mapped, isDown = true, x = x, y = y)
      }
    }

    if (newlyReleasedMasks.isNotEmpty()) {
      val x = pointerController.cursorX
      val y = pointerController.cursorY
      for (mask in newlyReleasedMasks) {
        val mapped = pressedButtons.remove(mask) ?: continue
        sink.mouseButton(mapped, isDown = false, x = x, y = y)
      }
    }

    val isStillHeld = pressedButtons.isNotEmpty()
    virtualTouchpad.externalPrimaryButtonHeld = isStillHeld
    if (!isStillHeld) {
      dragLastPoints.clear()
    }
    return wasHeld && !isStillHeld
  }

  private fun handlePhysicalButtonHeldFrame(
    action: FrameAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ) {
    when (action) {
      FrameAction.DOWN -> {
        touchActive = true
        dragLastPoints.clear()
        for (p in pointers) {
          dragLastPoints[p.id] = p
        }
      }
      FrameAction.POINTER_DOWN -> {
        touchActive = true
        for (p in pointers) {
          if (!dragLastPoints.containsKey(p.id)) {
            dragLastPoints[p.id] = p
          }
        }
      }
      FrameAction.MOVE -> {
        touchActive = pointers.isNotEmpty()
        var bestDx = 0f
        var bestDy = 0f
        var bestDist = 0f
        val currentIds = HashSet<Int>(pointers.size)
        for (p in pointers) {
          currentIds.add(p.id)
          val prev = dragLastPoints[p.id]
          if (prev != null) {
            val dx = p.xPx - prev.xPx
            val dy = p.yPx - prev.yPx
            val dist = hypot(dx, dy)
            if (dist > bestDist) {
              bestDist = dist
              bestDx = dx
              bestDy = dy
            }
          }
          dragLastPoints[p.id] = p
        }
        dragLastPoints.keys.retainAll(currentIds)
        if (bestDist >= MIN_DRAG_DELTA_DP) {
          virtualTouchpad.moveCursorByDp(bestDx, bestDy, eventTimeMs)
        }
      }
      FrameAction.POINTER_UP -> {
        dragLastPoints.remove(changedPointerId)
        for (p in pointers) {
          if (p.id != changedPointerId) {
            dragLastPoints[p.id] = p
          }
        }
      }
      FrameAction.UP -> {
        touchActive = false
        dragLastPoints.clear()
      }
      FrameAction.BUTTON_PRESS,
      FrameAction.BUTTON_RELEASE,
      FrameAction.HOVER_MOVE,
      FrameAction.OTHER,
      FrameAction.CANCEL -> Unit
    }
  }

  private fun remainingPointers(
    action: FrameAction,
    changedPointerId: Int,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ): List<VirtualTouchpadController.TouchPoint> = when (action) {
    FrameAction.UP,
    FrameAction.CANCEL -> emptyList()
    FrameAction.POINTER_UP -> pointers.filter { it.id != changedPointerId }
    else -> pointers
  }

  private fun resolvePhysicalButton(
    androidButtonMask: Int,
    twoFingerClick: Boolean,
    threeFingerClick: Boolean,
  ): RdpMouseButton {
    if (androidButtonMask == MotionEvent.BUTTON_PRIMARY) {
      if (twoFingerClick) return RdpMouseButton.RIGHT
      if (threeFingerClick) return RdpMouseButton.MIDDLE
      return RdpMouseButton.LEFT
    }
    return PHYSICAL_BUTTON_MAP.firstOrNull { it.first == androidButtonMask }?.second ?: RdpMouseButton.LEFT
  }

  private fun releaseAllPhysicalButtons() {
    if (pressedButtons.isEmpty()) return
    val x = pointerController.cursorX
    val y = pointerController.cursorY
    val held = pressedButtons.values.toList()
    pressedButtons.clear()
    for (btn in held) {
      sink.mouseButton(btn, isDown = false, x = x, y = y)
    }
  }

  companion object {
    /**
     * Physical touchpad width in `dp` that maps to 100% of desktop width at `1.0x` sensitivity.
     * `560 dp ≈ 89 mm`, matching typical laptop/tablet keyboard trackpad travel while keeping
     * all multi-finger gesture thresholds in authentic physical millimeters (`6.30 dp/mm`).
     */
    internal const val PHYSICAL_REFERENCE_TRACKPAD_WIDTH_DP = 560f
    private const val MIN_DRAG_DELTA_DP = 0.05f

    private val PHYSICAL_BUTTON_MAP = listOf(
      MotionEvent.BUTTON_PRIMARY to RdpMouseButton.LEFT,
      MotionEvent.BUTTON_SECONDARY to RdpMouseButton.RIGHT,
      MotionEvent.BUTTON_TERTIARY to RdpMouseButton.MIDDLE,
      MotionEvent.BUTTON_BACK to RdpMouseButton.X1,
      MotionEvent.BUTTON_FORWARD to RdpMouseButton.X2,
    )

    private const val SUPPORTED_BUTTON_MASK =
      MotionEvent.BUTTON_PRIMARY or
        MotionEvent.BUTTON_SECONDARY or
        MotionEvent.BUTTON_TERTIARY or
        MotionEvent.BUTTON_BACK or
        MotionEvent.BUTTON_FORWARD

    /**
     * Returns `true` when a captured pointer event originates from a raw absolute physical
     * touchpad (`SOURCE_TOUCHPAD`) rather than a relative mouse (`SOURCE_MOUSE_RELATIVE`).
     */
    fun isCapturedPhysicalTouchpadSource(source: Int): Boolean {
      val hasTouchpad = (source and InputDevice.SOURCE_TOUCHPAD) == InputDevice.SOURCE_TOUCHPAD
      val hasMouseRelative = (source and InputDevice.SOURCE_MOUSE_RELATIVE) == InputDevice.SOURCE_MOUSE_RELATIVE
      return hasTouchpad && !hasMouseRelative
    }

    /**
     * Returns `true` when a non-captured event comes from an absolute-panel raw touchpad that
     * does NOT carry `SOURCE_MOUSE` screen coordinates.
     */
    fun isRawTouchpadWithoutMouseSource(source: Int): Boolean {
      val hasTouchpad = (source and InputDevice.SOURCE_TOUCHPAD) == InputDevice.SOURCE_TOUCHPAD
      val hasMouse = (source and InputDevice.SOURCE_MOUSE) == InputDevice.SOURCE_MOUSE
      return hasTouchpad && !hasMouse
    }

    /**
     * Returns `true` when an event source represents either a pointer mouse or a physical touchpad.
     */
    fun isPointerMouseOrTouchpadSource(source: Int): Boolean {
      val hasMouse = (source and InputDevice.SOURCE_MOUSE) == InputDevice.SOURCE_MOUSE
      val hasTouchpad = (source and InputDevice.SOURCE_TOUCHPAD) == InputDevice.SOURCE_TOUCHPAD
      return hasMouse || hasTouchpad
    }

    fun mapMotionAction(actionMasked: Int): FrameAction = when (actionMasked) {
      MotionEvent.ACTION_DOWN -> FrameAction.DOWN
      MotionEvent.ACTION_POINTER_DOWN -> FrameAction.POINTER_DOWN
      MotionEvent.ACTION_MOVE -> FrameAction.MOVE
      MotionEvent.ACTION_POINTER_UP -> FrameAction.POINTER_UP
      MotionEvent.ACTION_UP -> FrameAction.UP
      MotionEvent.ACTION_CANCEL -> FrameAction.CANCEL
      MotionEvent.ACTION_BUTTON_PRESS -> FrameAction.BUTTON_PRESS
      MotionEvent.ACTION_BUTTON_RELEASE -> FrameAction.BUTTON_RELEASE
      MotionEvent.ACTION_HOVER_MOVE -> FrameAction.HOVER_MOVE
      else -> FrameAction.OTHER
    }

    fun extractGeometry(device: InputDevice?, source: Int): PhysicalTouchpadGeometry {
      if (device == null) return PhysicalTouchpadGeometry()
      val xRange = device.getMotionRange(MotionEvent.AXIS_X, source)
        ?: device.getMotionRange(MotionEvent.AXIS_X, InputDevice.SOURCE_TOUCHPAD)
        ?: device.getMotionRange(MotionEvent.AXIS_X)
      val yRange = device.getMotionRange(MotionEvent.AXIS_Y, source)
        ?: device.getMotionRange(MotionEvent.AXIS_Y, InputDevice.SOURCE_TOUCHPAD)
        ?: device.getMotionRange(MotionEvent.AXIS_Y)
      return PhysicalTouchpadGeometry(
        minX = xRange?.min ?: 0f,
        maxX = xRange?.max ?: 0f,
        resXUnitsPerMm = xRange?.resolution ?: 0f,
        minY = yRange?.min ?: 0f,
        maxY = yRange?.max ?: 0f,
        resYUnitsPerMm = yRange?.resolution ?: 0f,
      )
    }
  }
}
