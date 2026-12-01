package com.ldq.rdp.input

import com.ldq.rdp.rdp.RdpMouseButton
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TouchpadMouseButtonRouterTest {

  private data class ButtonRect(val left: Float, val top: Float, val right: Float, val bottom: Float) {
    fun contains(x: Float, y: Float): Boolean = x in left..right && y in top..bottom
  }

  private class RecordingSink(
    private val leftRect: ButtonRect = ButtonRect(400f, 1800f, 504f, 1904f),
    private val rightRect: ButtonRect = ButtonRect(532f, 1800f, 636f, 1904f),
  ) : TouchpadMouseButtonRouter.Sink {
    val buttonEvents = mutableListOf<Pair<RdpMouseButton, Boolean>>()
    val primaryHeldStates = mutableListOf<Boolean>()
    val canvasEvents = mutableListOf<Triple<VirtualTouchpadController.TouchAction, Int, List<VirtualTouchpadController.TouchPoint>>>()
    val visualChanges = mutableListOf<Pair<TouchpadMouseButtonRouter.ButtonVisualState, TouchpadMouseButtonRouter.ButtonVisualState>>()
    val repositionReadyButtons = mutableListOf<TouchpadMouseButtonRouter.ButtonId>()
    val dragStarts = mutableListOf<TouchpadMouseButtonRouter.ButtonId>()
    val dragDeltas = mutableListOf<Triple<TouchpadMouseButtonRouter.ButtonId, Float, Float>>()
    val dragEnds = mutableListOf<TouchpadMouseButtonRouter.ButtonId>()
    var scheduledDelayMs: Long? = null
    var cancelScheduleCount: Int = 0

    override fun hitTestButton(windowXPx: Float, windowYPx: Float): TouchpadMouseButtonRouter.ButtonId? = when {
      leftRect.contains(windowXPx, windowYPx) -> TouchpadMouseButtonRouter.ButtonId.LEFT
      rightRect.contains(windowXPx, windowYPx) -> TouchpadMouseButtonRouter.ButtonId.RIGHT
      else -> null
    }

    override fun sendMouseButton(button: RdpMouseButton, isDown: Boolean) {
      buttonEvents.add(button to isDown)
    }

    override fun setExternalPrimaryButtonHeld(held: Boolean) {
      primaryHeldStates.add(held)
    }

    override fun sendCanvasTouch(
      action: VirtualTouchpadController.TouchAction,
      changedPointerId: Int,
      eventTimeMs: Long,
      pointers: List<VirtualTouchpadController.TouchPoint>,
    ) {
      canvasEvents.add(Triple(action, changedPointerId, pointers))
    }

    override fun onVisualStateChanged(
      leftState: TouchpadMouseButtonRouter.ButtonVisualState,
      rightState: TouchpadMouseButtonRouter.ButtonVisualState,
    ) {
      visualChanges.add(leftState to rightState)
    }

    override fun onRepositionReady(button: TouchpadMouseButtonRouter.ButtonId) {
      repositionReadyButtons.add(button)
    }

    override fun onDragStart(button: TouchpadMouseButtonRouter.ButtonId) {
      dragStarts.add(button)
    }

    override fun onDragDelta(button: TouchpadMouseButtonRouter.ButtonId, dxPx: Float, dyPx: Float) {
      dragDeltas.add(Triple(button, dxPx, dyPx))
    }

    override fun onDragEnd(button: TouchpadMouseButtonRouter.ButtonId) {
      dragEnds.add(button)
    }

    override fun scheduleLongPressCheck(delayMs: Long) {
      scheduledDelayMs = delayMs
    }

    override fun cancelLongPressCheck() {
      cancelScheduleCount += 1
      scheduledDelayMs = null
    }
  }

  private fun createRouter(sink: RecordingSink = RecordingSink()): Pair<TouchpadMouseButtonRouter, RecordingSink> {
    val router = TouchpadMouseButtonRouter(density = 2.0f, touchSlopPx = 16f, sink = sink)
    return router to sink
  }

  @Test
  fun quickTapLeftAndRightEmitsClicksWithoutDrag() {
    val (router, sink) = createRouter()

    val leftPt = TouchpadMouseButtonRouter.RawPointer(0, 450f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(leftPt))
    assertEquals(TouchpadMouseButtonRouter.REPOSITION_LONG_PRESS_MS, sink.scheduledDelayMs)
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.PRESSED to TouchpadMouseButtonRouter.ButtonVisualState.IDLE,
      sink.visualChanges.last(),
    )

    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 180L, listOf(leftPt))
    assertEquals(listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false), sink.buttonEvents)
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.IDLE to TouchpadMouseButtonRouter.ButtonVisualState.IDLE,
      sink.visualChanges.last(),
    )
    assertTrue(sink.dragStarts.isEmpty())

    sink.buttonEvents.clear()
    val rightPt = TouchpadMouseButtonRouter.RawPointer(1, 580f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 1, 300L, listOf(rightPt))
    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 1, 360L, listOf(rightPt))
    assertEquals(listOf(RdpMouseButton.RIGHT to true, RdpMouseButton.RIGHT to false), sink.buttonEvents)
    assertTrue(sink.dragStarts.isEmpty())
    assertTrue(sink.canvasEvents.isEmpty())
  }

  @Test
  fun holdLeftWhileSlidingAndClutchingCanvasWorksWithoutRepositionConflict() {
    val (router, sink) = createRouter()

    val leftPt = TouchpadMouseButtonRouter.RawPointer(0, 450f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(leftPt))

    // Second finger touches touchpad canvas while Left is held -> promotes Left to HELD_DOWN & routes single canvas finger.
    val canvas1a = TouchpadMouseButtonRouter.RawPointer(1, 600f, 900f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 200L, listOf(leftPt, canvas1a))
    assertEquals(listOf(true), sink.primaryHeldStates)
    assertEquals(listOf(RdpMouseButton.LEFT to true), sink.buttonEvents)
    assertEquals(VirtualTouchpadController.TouchAction.DOWN, sink.canvasEvents[0].first)
    assertEquals(1, sink.canvasEvents[0].third.size)

    // Sliding second finger emits single-finger MOVE (not 2-finger scroll).
    val canvas1b = TouchpadMouseButtonRouter.RawPointer(1, 740f, 960f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.MOVE, -1, 220L, listOf(leftPt, canvas1b))
    assertEquals(VirtualTouchpadController.TouchAction.MOVE, sink.canvasEvents.last().first)
    assertEquals(1, sink.canvasEvents.last().third.size)

    // Lifting canvas finger emits UP on canvas while Left remains held.
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_UP, 1, 260L, listOf(leftPt, canvas1b))
    assertEquals(VirtualTouchpadController.TouchAction.UP, sink.canvasEvents.last().first)
    assertEquals(listOf(RdpMouseButton.LEFT to true), sink.buttonEvents)

    // Putting another canvas finger down continues drag cleanly without entering reposition.
    val canvas2 = TouchpadMouseButtonRouter.RawPointer(2, 500f, 1000f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 320L, listOf(leftPt, canvas2))
    assertEquals(VirtualTouchpadController.TouchAction.DOWN, sink.canvasEvents.last().first)

    router.onLongPressTimeout(1000L)
    assertTrue(sink.repositionReadyButtons.isEmpty())
    assertTrue(sink.dragStarts.isEmpty())

    // Release canvas finger then release Left button.
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_UP, 2, 360L, listOf(leftPt, canvas2))
    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 420L, listOf(leftPt))
    assertEquals(listOf(true, false), sink.primaryHeldStates)
    assertEquals(listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false), sink.buttonEvents)
  }

  @Test
  fun slideCanvasFirstThenPressLeftLocksHoldCleanly() {
    val (router, sink) = createRouter()

    val canvas0 = TouchpadMouseButtonRouter.RawPointer(0, 500f, 800f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(canvas0))
    val leftPt = TouchpadMouseButtonRouter.RawPointer(1, 450f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 180L, listOf(canvas0, leftPt))

    assertEquals(listOf(true), sink.primaryHeldStates)
    assertEquals(listOf(RdpMouseButton.LEFT to true), sink.buttonEvents)
    // Canvas must never see pointer 1.
    assertEquals(1, sink.canvasEvents.size)
  }

  @Test
  fun stationaryLongPressRepositionDragsWithoutEmittingMouseClick() {
    val (router, sink) = createRouter()

    val downPt = TouchpadMouseButtonRouter.RawPointer(0, 580f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 1000L, listOf(downPt))
    router.onLongPressTimeout(1000L + TouchpadMouseButtonRouter.REPOSITION_LONG_PRESS_MS)

    assertEquals(listOf(TouchpadMouseButtonRouter.ButtonId.RIGHT), sink.repositionReadyButtons)
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.IDLE to TouchpadMouseButtonRouter.ButtonVisualState.REPOSITION_READY,
      sink.visualChanges.last(),
    )

    val drag1 = TouchpadMouseButtonRouter.RawPointer(0, 620f, 1810f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.MOVE, -1, 1560L, listOf(drag1))
    assertEquals(listOf(TouchpadMouseButtonRouter.ButtonId.RIGHT), sink.dragStarts)
    assertEquals(listOf(Triple(TouchpadMouseButtonRouter.ButtonId.RIGHT, 40f, -40f)), sink.dragDeltas)
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.IDLE to TouchpadMouseButtonRouter.ButtonVisualState.DRAGGING,
      sink.visualChanges.last(),
    )

    val drag2 = TouchpadMouseButtonRouter.RawPointer(0, 650f, 1790f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.MOVE, -1, 1580L, listOf(drag2))
    assertEquals(Triple(TouchpadMouseButtonRouter.ButtonId.RIGHT, 30f, -20f), sink.dragDeltas.last())

    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 1620L, listOf(drag2))
    assertEquals(listOf(TouchpadMouseButtonRouter.ButtonId.RIGHT), sink.dragEnds)
    assertTrue(sink.buttonEvents.isEmpty())
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.IDLE to TouchpadMouseButtonRouter.ButtonVisualState.IDLE,
      sink.visualChanges.last(),
    )
  }

  @Test
  fun releaseAfterRepositionReadyWithoutMovingEmitsNeitherClickNorDrag() {
    val (router, sink) = createRouter()
    val downPt = TouchpadMouseButtonRouter.RawPointer(0, 450f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 500L, listOf(downPt))
    router.onLongPressTimeout(500L + TouchpadMouseButtonRouter.REPOSITION_LONG_PRESS_MS)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 1100L, listOf(downPt))

    assertEquals(listOf(TouchpadMouseButtonRouter.ButtonId.LEFT), sink.repositionReadyButtons)
    assertTrue(sink.dragStarts.isEmpty())
    assertTrue(sink.buttonEvents.isEmpty())
  }

  @Test
  fun touchingCanvasAfterRepositionReadyAbortsRepositionAndPromotesHold() {
    val (router, sink) = createRouter()
    val leftPt = TouchpadMouseButtonRouter.RawPointer(0, 450f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(leftPt))
    router.onLongPressTimeout(100L + TouchpadMouseButtonRouter.REPOSITION_LONG_PRESS_MS)
    assertEquals(1, sink.repositionReadyButtons.size)

    val canvasPt = TouchpadMouseButtonRouter.RawPointer(1, 500f, 900f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 700L, listOf(leftPt, canvasPt))

    assertEquals(listOf(true), sink.primaryHeldStates)
    assertEquals(listOf(RdpMouseButton.LEFT to true), sink.buttonEvents)
    assertEquals(
      TouchpadMouseButtonRouter.ButtonVisualState.PRESSED to TouchpadMouseButtonRouter.ButtonVisualState.IDLE,
      sink.visualChanges.last(),
    )
    assertTrue(sink.dragStarts.isEmpty())

    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_UP, 1, 780L, listOf(leftPt, canvasPt))
    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 820L, listOf(leftPt))
    assertEquals(listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false), sink.buttonEvents)
  }

  @Test
  fun movingPastStationarySlopBeforeTimeoutCancelsReposition() {
    val (router, sink) = createRouter()
    val pt0 = TouchpadMouseButtonRouter.RawPointer(0, 580f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(pt0))

    // Move > 12dp (= 24px at density=2.0f) outside button before timeout.
    val movedOutside = TouchpadMouseButtonRouter.RawPointer(0, 680f, 1850f)
    router.onTouchFrame(VirtualTouchpadController.TouchAction.MOVE, -1, 200L, listOf(movedOutside))
    router.onLongPressTimeout(700L)
    assertTrue(sink.repositionReadyButtons.isEmpty())
    assertTrue(sink.dragStarts.isEmpty())

    // Releasing outside button suppresses click.
    router.onTouchFrame(VirtualTouchpadController.TouchAction.UP, 0, 750L, listOf(movedOutside))
    assertTrue(sink.buttonEvents.isEmpty())
  }

  @Test
  fun resetAlwaysReleasesHeldButtonsAndActiveCanvasPointers() {
    val (router, sink) = createRouter()
    val leftPt = TouchpadMouseButtonRouter.RawPointer(0, 450f, 1850f)
    val canvasPt = TouchpadMouseButtonRouter.RawPointer(1, 500f, 900f)

    router.onTouchFrame(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(leftPt))
    router.onTouchFrame(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 150L, listOf(leftPt, canvasPt))
    router.reset()

    assertEquals(listOf(true, false), sink.primaryHeldStates)
    assertEquals(listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false), sink.buttonEvents)
    assertEquals(VirtualTouchpadController.TouchAction.CANCEL, sink.canvasEvents.last().first)
    assertFalse(sink.primaryHeldStates.last())
  }
}
