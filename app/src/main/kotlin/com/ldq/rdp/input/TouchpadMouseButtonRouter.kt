package com.ldq.rdp.input

import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.hypot

/**
 * Coordinates multi-touch input between floating touchpad Left/Right mouse buttons and the
 * underlying full-screen [VirtualTouchpadController]:
 *
 * - Quick tap on a button emits a click (`down` + `up`).
 * - Pressing/holding a button while another finger touches or slides on the canvas immediately locks
 *   that button as held (`MOUSE_DOWN`) and routes only canvas pointers cleanly to the touchpad so
 *   "one hand holds left/right button while the other hand drags on touchpad" never triggers
 *   multi-finger scroll or position dragging.
 * - Holding a single finger stationary on a button for [REPOSITION_LONG_PRESS_MS] (with no other
 *   finger active) enters reposition mode without emitting a remote mouse click; moving past touch
 *   slop drags the button visually. If a second finger touches the canvas while still in
 *   [ButtonVisualState.REPOSITION_READY] (before moving past slop), it cleanly aborts repositioning
 *   and switches into real mouse hold (`MOUSE_DOWN`) so multi-touch dragging still succeeds.
 */
class TouchpadMouseButtonRouter(
  density: Float,
  touchSlopPx: Float,
  private val sink: Sink,
) {

  enum class ButtonId {
    LEFT,
    RIGHT,
  }

  enum class ButtonVisualState {
    IDLE,
    PRESSED,
    REPOSITION_READY,
    DRAGGING,
  }

  data class RawPointer(
    val id: Int,
    val xPx: Float,
    val yPx: Float,
  )

  interface Sink {
    fun hitTestButton(windowXPx: Float, windowYPx: Float): ButtonId?
    fun sendMouseButton(button: RdpMouseButton, isDown: Boolean)
    fun setExternalPrimaryButtonHeld(held: Boolean)
    fun sendCanvasTouch(
      action: VirtualTouchpadController.TouchAction,
      changedPointerId: Int,
      eventTimeMs: Long,
      pointers: List<VirtualTouchpadController.TouchPoint>,
    )
    fun onVisualStateChanged(leftState: ButtonVisualState, rightState: ButtonVisualState)
    fun onRepositionReady(button: ButtonId)
    fun onDragStart(button: ButtonId)
    fun onDragDelta(button: ButtonId, dxPx: Float, dyPx: Float)
    fun onDragEnd(button: ButtonId)
    fun scheduleLongPressCheck(delayMs: Long)
    fun cancelLongPressCheck()
  }

  private enum class SlotPhase {
    IDLE,
    PENDING_DECISION,
    HELD_DOWN,
    REPOSITION_READY,
    DRAGGING,
    CANCELLED_MOVED_EARLY,
  }

  private data class ButtonSlot(
    var phase: SlotPhase = SlotPhase.IDLE,
    var pointerId: Int = -1,
    var downX: Float = 0f,
    var downY: Float = 0f,
    var lastX: Float = 0f,
    var lastY: Float = 0f,
    var triggerAtMs: Long = 0L,
  ) {
    fun reset() {
      phase = SlotPhase.IDLE
      pointerId = -1
      downX = 0f
      downY = 0f
      lastX = 0f
      lastY = 0f
      triggerAtMs = 0L
    }

    fun toVisualState(): ButtonVisualState = when (phase) {
      SlotPhase.IDLE -> ButtonVisualState.IDLE
      SlotPhase.PENDING_DECISION,
      SlotPhase.HELD_DOWN,
      SlotPhase.CANCELLED_MOVED_EARLY -> ButtonVisualState.PRESSED
      SlotPhase.REPOSITION_READY -> ButtonVisualState.REPOSITION_READY
      SlotPhase.DRAGGING -> ButtonVisualState.DRAGGING
    }
  }

  private val densitySafe = density.coerceAtLeast(0.75f)
  private val touchSlopSafe = touchSlopPx.coerceAtLeast(4f * densitySafe)
  private val stationarySlopPx = maxOf(touchSlopSafe, REPOSITION_STATIONARY_SLOP_DP * densitySafe)

  private val slots = mapOf(
    ButtonId.LEFT to ButtonSlot(),
    ButtonId.RIGHT to ButtonSlot(),
  )
  private val canvasPoints = LinkedHashMap<Int, VirtualTouchpadController.TouchPoint>()
  private var lastLeftVisual = ButtonVisualState.IDLE
  private var lastRightVisual = ButtonVisualState.IDLE

  fun onTouchFrame(
    action: VirtualTouchpadController.TouchAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<RawPointer>,
  ) {
    when (action) {
      VirtualTouchpadController.TouchAction.CANCEL -> {
        reset()
        return
      }
      VirtualTouchpadController.TouchAction.DOWN,
      VirtualTouchpadController.TouchAction.POINTER_DOWN -> {
        handlePointerDown(changedPointerId, eventTimeMs, pointers)
      }
      VirtualTouchpadController.TouchAction.MOVE -> {
        handleMove(eventTimeMs, pointers)
      }
      VirtualTouchpadController.TouchAction.POINTER_UP,
      VirtualTouchpadController.TouchAction.UP -> {
        handlePointerUp(changedPointerId, eventTimeMs, pointers)
      }
    }
  }

  fun onLongPressTimeout(nowMs: Long) {
    var nextTriggerAt: Long? = null
    for ((btnId, slot) in slots) {
      if (slot.phase != SlotPhase.PENDING_DECISION) continue
      if (nowMs >= slot.triggerAtMs) {
        if (canvasPoints.isNotEmpty() || otherSlotActive(btnId)) {
          promoteSlotToHeldDown(btnId, slot)
        } else {
          slot.phase = SlotPhase.REPOSITION_READY
          sink.onRepositionReady(btnId)
        }
      } else {
        val rem = slot.triggerAtMs - nowMs
        if (nextTriggerAt == null || rem < nextTriggerAt) {
          nextTriggerAt = rem
        }
      }
    }
    if (nextTriggerAt != null) {
      sink.scheduleLongPressCheck(nextTriggerAt.coerceAtLeast(16L))
    } else if (!anyPendingDecision()) {
      sink.cancelLongPressCheck()
    }
    notifyVisuals()
  }

  fun reset() {
    sink.cancelLongPressCheck()
    for ((btnId, slot) in slots) {
      when (slot.phase) {
        SlotPhase.HELD_DOWN -> {
          if (btnId == ButtonId.LEFT) {
            sink.setExternalPrimaryButtonHeld(false)
          }
          sink.sendMouseButton(btnId.toRdpMouseButton(), isDown = false)
        }
        SlotPhase.DRAGGING -> sink.onDragEnd(btnId)
        else -> Unit
      }
      slot.reset()
    }
    if (canvasPoints.isNotEmpty()) {
      canvasPoints.clear()
      sink.sendCanvasTouch(
        action = VirtualTouchpadController.TouchAction.CANCEL,
        changedPointerId = -1,
        eventTimeMs = 0L,
        pointers = emptyList(),
      )
    }
    notifyVisuals()
  }

  private fun handlePointerDown(
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<RawPointer>,
  ) {
    val pt = pointers.firstOrNull { it.id == changedPointerId } ?: pointers.firstOrNull() ?: return
    val hit = sink.hitTestButton(pt.xPx, pt.yPx)
    if (hit != null) {
      val slot = slots.getValue(hit)
      if (slot.phase != SlotPhase.IDLE) {
        // Ignore a second finger landing on an already-active same mouse button.
        return
      }
      val otherActive = canvasPoints.isNotEmpty() || otherSlotActive(hit)
      slot.pointerId = pt.id
      slot.downX = pt.xPx
      slot.downY = pt.yPx
      slot.lastX = pt.xPx
      slot.lastY = pt.yPx

      if (otherActive) {
        promoteAnyPendingOrReadySlotsToHeldDown(exclude = hit)
        promoteSlotToHeldDown(hit, slot)
      } else {
        slot.phase = SlotPhase.PENDING_DECISION
        slot.triggerAtMs = eventTimeMs + REPOSITION_LONG_PRESS_MS
        sink.scheduleLongPressCheck(REPOSITION_LONG_PRESS_MS)
      }
      notifyVisuals()
      return
    }

    // Canvas touch: lock any pending or ready-to-reposition button as an active mouse hold immediately.
    promoteAnyPendingOrReadySlotsToHeldDown(exclude = null)

    val wasEmpty = canvasPoints.isEmpty()
    canvasPoints[pt.id] = VirtualTouchpadController.TouchPoint(pt.id, pt.xPx, pt.yPx)
    syncKnownCanvasPositions(pointers)
    val translatedAction = if (wasEmpty) {
      VirtualTouchpadController.TouchAction.DOWN
    } else {
      VirtualTouchpadController.TouchAction.POINTER_DOWN
    }
    sink.sendCanvasTouch(
      action = translatedAction,
      changedPointerId = pt.id,
      eventTimeMs = eventTimeMs,
      pointers = canvasPoints.values.toList(),
    )
    notifyVisuals()
  }

  private fun handleMove(eventTimeMs: Long, pointers: List<RawPointer>) {
    var shouldScheduleNext = false
    for ((btnId, slot) in slots) {
      if (slot.phase == SlotPhase.IDLE) continue
      val pt = pointers.firstOrNull { it.id == slot.pointerId } ?: continue
      val dxFromDown = pt.xPx - slot.downX
      val dyFromDown = pt.yPx - slot.downY
      val distFromDown = hypot(dxFromDown.toDouble(), dyFromDown.toDouble()).toFloat()

      when (slot.phase) {
        SlotPhase.PENDING_DECISION -> {
          if (distFromDown > stationarySlopPx) {
            slot.phase = SlotPhase.CANCELLED_MOVED_EARLY
          } else {
            shouldScheduleNext = true
          }
        }
        SlotPhase.REPOSITION_READY -> {
          if (distFromDown > touchSlopSafe) {
            slot.phase = SlotPhase.DRAGGING
            sink.onDragStart(btnId)
            sink.onDragDelta(btnId, pt.xPx - slot.lastX, pt.yPx - slot.lastY)
          }
        }
        SlotPhase.DRAGGING -> {
          val dx = pt.xPx - slot.lastX
          val dy = pt.yPx - slot.lastY
          if (dx != 0f || dy != 0f) {
            sink.onDragDelta(btnId, dx, dy)
          }
        }
        SlotPhase.HELD_DOWN,
        SlotPhase.CANCELLED_MOVED_EARLY,
        SlotPhase.IDLE -> Unit
      }
      slot.lastX = pt.xPx
      slot.lastY = pt.yPx
    }
    if (!shouldScheduleNext && !anyPendingDecision()) {
      sink.cancelLongPressCheck()
    }

    if (canvasPoints.isNotEmpty()) {
      syncKnownCanvasPositions(pointers)
      sink.sendCanvasTouch(
        action = VirtualTouchpadController.TouchAction.MOVE,
        changedPointerId = -1,
        eventTimeMs = eventTimeMs,
        pointers = canvasPoints.values.toList(),
      )
    }
    notifyVisuals()
  }

  private fun handlePointerUp(
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<RawPointer>,
  ) {
    val liftedSlotEntry = slots.entries.firstOrNull { it.value.phase != SlotPhase.IDLE && it.value.pointerId == changedPointerId }
    if (liftedSlotEntry != null) {
      val (btnId, slot) = liftedSlotEntry
      val pt = pointers.firstOrNull { it.id == changedPointerId }
      val upX = pt?.xPx ?: slot.lastX
      val upY = pt?.yPx ?: slot.lastY
      when (slot.phase) {
        SlotPhase.PENDING_DECISION -> {
          val rdpBtn = btnId.toRdpMouseButton()
          sink.sendMouseButton(rdpBtn, isDown = true)
          sink.sendMouseButton(rdpBtn, isDown = false)
        }
        SlotPhase.CANCELLED_MOVED_EARLY -> {
          if (sink.hitTestButton(upX, upY) == btnId) {
            val rdpBtn = btnId.toRdpMouseButton()
            sink.sendMouseButton(rdpBtn, isDown = true)
            sink.sendMouseButton(rdpBtn, isDown = false)
          }
        }
        SlotPhase.HELD_DOWN -> {
          if (btnId == ButtonId.LEFT) {
            sink.setExternalPrimaryButtonHeld(false)
          }
          sink.sendMouseButton(btnId.toRdpMouseButton(), isDown = false)
        }
        SlotPhase.DRAGGING -> {
          sink.onDragEnd(btnId)
        }
        SlotPhase.REPOSITION_READY,
        SlotPhase.IDLE -> Unit
      }
      slot.reset()
      if (!anyPendingDecision()) {
        sink.cancelLongPressCheck()
      }
      notifyVisuals()
      return
    }

    if (canvasPoints.containsKey(changedPointerId)) {
      syncKnownCanvasPositions(pointers)
      val snapshotBeforeRemoval = canvasPoints.values.toList()
      val translatedAction = if (snapshotBeforeRemoval.size <= 1) {
        VirtualTouchpadController.TouchAction.UP
      } else {
        VirtualTouchpadController.TouchAction.POINTER_UP
      }
      sink.sendCanvasTouch(
        action = translatedAction,
        changedPointerId = changedPointerId,
        eventTimeMs = eventTimeMs,
        pointers = snapshotBeforeRemoval,
      )
      canvasPoints.remove(changedPointerId)
      notifyVisuals()
    }
  }

  private fun promoteAnyPendingOrReadySlotsToHeldDown(exclude: ButtonId?) {
    for ((btnId, slot) in slots) {
      if (btnId == exclude) continue
      if (slot.phase == SlotPhase.PENDING_DECISION || slot.phase == SlotPhase.REPOSITION_READY) {
        promoteSlotToHeldDown(btnId, slot)
      }
    }
    if (!anyPendingDecision()) {
      sink.cancelLongPressCheck()
    }
  }

  private fun promoteSlotToHeldDown(btnId: ButtonId, slot: ButtonSlot) {
    slot.phase = SlotPhase.HELD_DOWN
    if (btnId == ButtonId.LEFT) {
      sink.setExternalPrimaryButtonHeld(true)
    }
    sink.sendMouseButton(btnId.toRdpMouseButton(), isDown = true)
  }

  private fun otherSlotActive(current: ButtonId): Boolean {
    val other = if (current == ButtonId.LEFT) ButtonId.RIGHT else ButtonId.LEFT
    val phase = slots.getValue(other).phase
    return phase != SlotPhase.IDLE && phase != SlotPhase.DRAGGING
  }

  private fun anyPendingDecision(): Boolean =
    slots.values.any { it.phase == SlotPhase.PENDING_DECISION }

  private fun syncKnownCanvasPositions(pointers: List<RawPointer>) {
    for (p in pointers) {
      if (canvasPoints.containsKey(p.id)) {
        canvasPoints[p.id] = VirtualTouchpadController.TouchPoint(p.id, p.xPx, p.yPx)
      }
    }
  }

  private fun notifyVisuals() {
    val left = slots.getValue(ButtonId.LEFT).toVisualState()
    val right = slots.getValue(ButtonId.RIGHT).toVisualState()
    if (left != lastLeftVisual || right != lastRightVisual) {
      lastLeftVisual = left
      lastRightVisual = right
      sink.onVisualStateChanged(left, right)
    }
  }

  private fun ButtonId.toRdpMouseButton(): RdpMouseButton = when (this) {
    ButtonId.LEFT -> RdpMouseButton.LEFT
    ButtonId.RIGHT -> RdpMouseButton.RIGHT
  }

  companion object {
    internal const val REPOSITION_LONG_PRESS_MS = 520L
    internal const val REPOSITION_STATIONARY_SLOP_DP = 12f
  }
}
