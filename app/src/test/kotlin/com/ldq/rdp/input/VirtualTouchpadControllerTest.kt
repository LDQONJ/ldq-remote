package com.ldq.rdp.input

import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.RdpMouseButton
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VirtualTouchpadControllerTest {

  private class RecordingSink : VirtualTouchpadController.ActionSink {
    val moves = mutableListOf<Pair<Int, Int>>()
    val buttons = mutableListOf<Triple<RdpMouseButton, Boolean, Pair<Int, Int>>>()
    val scrolls = mutableListOf<Pair<Float, Float>>()
    val shortcuts = mutableListOf<VirtualTouchpadController.RemoteShortcut>()
    val haptics = mutableListOf<VirtualTouchpadController.HapticCue>()
    var scheduledDelayMs: Long? = null
    var cancelCount: Int = 0

    override fun moveCursor(x: Int, y: Int) {
      moves.add(x to y)
    }

    override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
      buttons.add(Triple(button, isDown, x to y))
    }

    override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
      scrolls.add(deltaX to deltaY)
    }

    override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
      shortcuts.add(shortcut)
    }

    override fun haptic(cue: VirtualTouchpadController.HapticCue) {
      haptics.add(cue)
    }

    override fun scheduleTick(delayMs: Long) {
      scheduledDelayMs = delayMs
    }

    override fun cancelTick() {
      cancelCount += 1
      scheduledDelayMs = null
    }
  }

  private fun createController(
    sink: RecordingSink = RecordingSink(),
    mode: TouchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
    naturalScroll: Boolean = true,
  ): Pair<VirtualTouchpadController, PointerCaptureController> {
    val pc = PointerCaptureController(desktopWidth = 2800, desktopHeight = 1752, sensitivity = 1.0f)
    val ctrl = VirtualTouchpadController(
      pointerController = pc,
      sink = sink,
      touchInputMode = mode,
      naturalScroll = naturalScroll,
      density = 2.0f,
    ).apply {
      updateViewportSize(2000, 1200)
    }
    return ctrl to pc
  }

  @Test
  fun singleFingerTapTriggersImmediateLeftClickAndDoubleTapWorks() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val startX = pc.cursorX
    val startY = pc.cursorY

    val p0 = listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, p0)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 160L, p0)

    assertTrue(sink.moves.isEmpty())
    assertEquals(
      listOf(
        Triple(RdpMouseButton.LEFT, true, startX to startY),
        Triple(RdpMouseButton.LEFT, false, startX to startY),
      ),
      sink.buttons,
    )

    // Quick second tap yields a clean second click for native Windows double-click.
    sink.buttons.clear()
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 220L, p0)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 270L, p0)
    assertEquals(2, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons[0].first to sink.buttons[0].second)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons[1].first to sink.buttons[1].second)
  }

  @Test
  fun singleFingerMoveSlidesRelativeCursorWithoutClickingOrTriggeringLongPress() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val startX = pc.cursorX
    val startY = pc.cursorY

    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    // Beyond 8dp slop (8dp * 2.0 density = 16px)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 32L, listOf(VirtualTouchpadController.TouchPoint(0, 520f, 440f)))
    // Even if paused after moving > slop, long-press drag must NOT fire.
    ctrl.onTick(500L)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 520L, listOf(VirtualTouchpadController.TouchPoint(0, 520f, 440f)))

    assertFalse(ctrl.isDraggingWithLeftButton)
    assertTrue(sink.buttons.isEmpty())
    assertTrue(sink.moves.isNotEmpty())
    assertTrue(pc.cursorX > startX)
    assertTrue(pc.cursorY > startY)
  }

  @Test
  fun singleFingerLongPressLocksLeftDragWithEdgePanAndReleasesCleanly() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val p0 = listOf(VirtualTouchpadController.TouchPoint(0, 600f, 500f))

    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, p0)
    ctrl.onTick(80L)
    assertFalse(ctrl.isDraggingWithLeftButton)
    ctrl.onTick(380L)

    assertTrue(ctrl.isDraggingWithLeftButton)
    assertEquals(listOf(VirtualTouchpadController.HapticCue.DRAG_LOCK), sink.haptics)
    assertEquals(1, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT, sink.buttons[0].first)
    assertTrue(sink.buttons[0].second)

    val beforeDragX = pc.cursorX
    ctrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 420L, listOf(VirtualTouchpadController.TouchPoint(0, 820f, 520f)))
    assertTrue(pc.cursorX > beforeDragX)
    assertTrue(sink.moves.isNotEmpty())

    // Move near right edge (width=2000, margin=18dp*2=36px) to engage edge auto-pan.
    val edgeXBeforePan = pc.cursorX
    ctrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 460L, listOf(VirtualTouchpadController.TouchPoint(0, 1995f, 520f)))
    val xAtEdge = pc.cursorX
    assertTrue(xAtEdge >= edgeXBeforePan)
    ctrl.onTick(476L)
    assertTrue(pc.cursorX > xAtEdge || pc.cursorX == pc.desktopWidth - 1)

    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 520L, listOf(VirtualTouchpadController.TouchPoint(0, 1995f, 520f)))
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertEquals(RdpMouseButton.LEFT, sink.buttons.last().first)
    assertFalse(sink.buttons.last().second)
  }

  @Test
  fun twoFingerTapTriggersRightClickWithoutLeakingLeftClickOrCursorDrift() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val x0 = pc.cursorX
    val y0 = pc.cursorY

    val p0 = VirtualTouchpadController.TouchPoint(0, 500f, 500f)
    val p1 = VirtualTouchpadController.TouchPoint(1, 620f, 510f)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(p0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 25L, listOf(p0, p1))
    // Staggered release: finger 1 lifts slightly earlier than finger 0
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 1, 120L, listOf(p0, p1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 150L, listOf(p0))

    assertTrue(sink.moves.isEmpty())
    assertEquals(
      listOf(
        Triple(RdpMouseButton.RIGHT, true, x0 to y0),
        Triple(RdpMouseButton.RIGHT, false, x0 to y0),
      ),
      sink.buttons,
    )
  }

  @Test
  fun twoFingerPanProducesNaturalScrollAndPreventsSpuriousLeftClickOnStaggeredRelease() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink, naturalScroll = true)

    val p0 = VirtualTouchpadController.TouchPoint(0, 600f, 700f)
    val p1 = VirtualTouchpadController.TouchPoint(1, 700f, 700f)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(p0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 20L, listOf(p0, p1))

    // Swipe upwards by 72px (36dp) slowly first, then fast
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      40L,
      listOf(
        VirtualTouchpadController.TouchPoint(0, 602f, 628f),
        VirtualTouchpadController.TouchPoint(1, 702f, 628f),
      ),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      60L,
      listOf(
        VirtualTouchpadController.TouchPoint(0, 604f, 500f),
        VirtualTouchpadController.TouchPoint(1, 704f, 500f),
      ),
    )
    assertTrue(sink.scrolls.isNotEmpty())
    // Natural scroll dragging finger UP (dy < 0) sends negative Windows wheel delta (scroll page DOWN).
    assertTrue(sink.scrolls.all { it.second < 0f && it.first == 0f })

    // Remaining single finger lingers briefly before lifting -> must NOT move cursor or click!
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_UP,
      1,
      80L,
      listOf(
        VirtualTouchpadController.TouchPoint(0, 604f, 500f),
        VirtualTouchpadController.TouchPoint(1, 704f, 500f),
      ),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      100L,
      listOf(VirtualTouchpadController.TouchPoint(0, 640f, 450f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.UP,
      0,
      115L,
      listOf(VirtualTouchpadController.TouchPoint(0, 640f, 450f)),
    )

    assertTrue(sink.moves.isEmpty())
    assertTrue(sink.buttons.isEmpty())

    // Inertial fling should step cleanly and stop immediately on next DOWN.
    val preFlingCount = sink.scrolls.size
    ctrl.onTick(131L)
    assertTrue(sink.scrolls.size > preFlingCount)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 140L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f)))
  }

  @Test
  fun twoFingerPinchZoomAndThreeFingerGesturesMapCleanly() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink)

    // Pinch spread (+120px span = +60dp) -> ZOOM_STEP_IN
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f)))
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_DOWN,
      1,
      15L,
      listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f), VirtualTouchpadController.TouchPoint(1, 640f, 500f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      50L,
      listOf(VirtualTouchpadController.TouchPoint(0, 440f, 500f), VirtualTouchpadController.TouchPoint(1, 700f, 500f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_UP,
      1,
      70L,
      listOf(VirtualTouchpadController.TouchPoint(0, 440f, 500f), VirtualTouchpadController.TouchPoint(1, 700f, 500f)),
    )
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 80L, listOf(VirtualTouchpadController.TouchPoint(0, 440f, 500f)))

    assertTrue(sink.shortcuts.contains(VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_IN))
    assertTrue(sink.scrolls.isEmpty())

    // Three-finger tap -> MIDDLE click
    sink.buttons.clear()
    val t0 = VirtualTouchpadController.TouchPoint(0, 400f, 400f)
    val t1 = VirtualTouchpadController.TouchPoint(1, 500f, 400f)
    val t2 = VirtualTouchpadController.TouchPoint(2, 600f, 400f)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 200L, listOf(t0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 215L, listOf(t0, t1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 230L, listOf(t0, t1, t2))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 2, 290L, listOf(t0, t1, t2))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 1, 300L, listOf(t0, t1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 310L, listOf(t0))

    assertEquals(2, sink.buttons.size)
    assertEquals(RdpMouseButton.MIDDLE to true, sink.buttons[0].first to sink.buttons[0].second)
    assertEquals(RdpMouseButton.MIDDLE to false, sink.buttons[1].first to sink.buttons[1].second)

    // Three-finger swipe up -> TASK_VIEW (Win+Tab)
    sink.shortcuts.clear()
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 500L, listOf(t0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 510L, listOf(t0, t1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 520L, listOf(t0, t1, t2))
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      560L,
      listOf(
        VirtualTouchpadController.TouchPoint(0, 400f, 280f),
        VirtualTouchpadController.TouchPoint(1, 500f, 280f),
        VirtualTouchpadController.TouchPoint(2, 600f, 280f),
      ),
    )
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 590L, listOf(t0))
    assertEquals(listOf(VirtualTouchpadController.RemoteShortcut.TASK_VIEW), sink.shortcuts)
  }

  @Test
  fun cancelAlwaysReleasesHeldLeftDragAndDirectTouchModeUsesAbsoluteCoordinates() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink, mode = TouchInputMode.FULLSCREEN_TOUCHPAD)

    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 300f, 300f)))
    ctrl.onTick(80L)
    ctrl.onTick(380L)
    assertTrue(ctrl.isDraggingWithLeftButton)

    ctrl.onTouch(VirtualTouchpadController.TouchAction.CANCEL, 0, 400L, emptyList())
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons.last().first to sink.buttons.last().second)

    // Direct touch mode routes directly to absolute canvas coordinates.
    sink.buttons.clear()
    sink.moves.clear()
    ctrl.updateConfig(TouchInputMode.DIRECT_TOUCH, naturalScroll = true, density = 2.0f)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 500L, listOf(VirtualTouchpadController.TouchPoint(0, 1000f, 600f)))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 540L, listOf(VirtualTouchpadController.TouchPoint(0, 1000f, 600f)))

    assertEquals(1400, pc.cursorX)
    assertEquals(876, pc.cursorY)
    assertEquals(2, sink.buttons.size)
  }

  @Test
  fun singleFingerMoveUsesUniformConstantGainRegardlessOfSpeed() {
    assertEquals(1.0f, VirtualTouchpadController.computePointerGain(50f), 0.0001f)
    assertEquals(1.0f, VirtualTouchpadController.computePointerGain(500f), 0.0001f)
    assertEquals(1.0f, VirtualTouchpadController.computePointerGain(2000f), 0.0001f)

    // Slow slide: 40dp (80px at density=2.0) over 400ms (100 dp/s) -> 40 * (2800/1400) = 80px.
    val slowSink = RecordingSink()
    val (slowCtrl, slowPc) = createController(slowSink)
    slowCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    slowCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 100L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val afterSlowSlopX = slowPc.cursorX
    for (step in 1..8) {
      slowCtrl.onTouch(
        VirtualTouchpadController.TouchAction.MOVE,
        0,
        100L + step * 50L,
        listOf(VirtualTouchpadController.TouchPoint(0, 420f + step * 10f, 400f)),
      )
    }
    val slowMovedPx = slowPc.cursorX - afterSlowSlopX
    assertEquals(80, slowMovedPx)

    // Fast flick: identical 40dp (80px) in 20ms (2000 dp/s) -> must move identical 80px.
    val fastSink = RecordingSink()
    val (fastCtrl, fastPc) = createController(fastSink)
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 16L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val afterFastSlopX = fastPc.cursorX
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 36L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 400f)))
    val fastMovedPx = fastPc.cursorX - afterFastSlopX
    assertEquals(slowMovedPx, fastMovedPx)
  }

  @Test
  fun externalPrimaryButtonHeldPreventsCanvasIdleLongPressFromHijackingOrReleasingLeftButton() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink, mode = TouchInputMode.FULLSCREEN_TOUCHPAD)
    ctrl.externalPrimaryButtonHeld = true

    val p0 = listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, p0)
    ctrl.onTick(180L)
    ctrl.onTick(520L)
    ctrl.onTick(800L)
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertTrue(sink.buttons.isEmpty())

    // Moving and releasing still moves cursor without emitting an extra LEFT down/up.
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      830L,
      listOf(VirtualTouchpadController.TouchPoint(0, 560f, 520f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.UP,
      0,
      860L,
      listOf(VirtualTouchpadController.TouchPoint(0, 560f, 520f)),
    )
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertTrue(sink.buttons.isEmpty())
    assertTrue(sink.moves.isNotEmpty())
  }

  @Test
  fun touchpadMoveUsesTouchpadSensitivityIndependentOfPhysicalMouseSensitivity() {
    val baseSink = RecordingSink()
    val (baseCtrl, basePc) = createController(baseSink)
    basePc.sensitivity = 0.3f
    basePc.touchpadSensitivity = 1.0f

    baseCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    baseCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 16L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val baseStartX = basePc.cursorX
    baseCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 36L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 400f)))
    val baseDelta = basePc.cursorX - baseStartX
    assertEquals(80, baseDelta)

    val boostedSink = RecordingSink()
    val (boostedCtrl, boostedPc) = createController(boostedSink)
    boostedPc.sensitivity = 0.2f
    boostedPc.touchpadSensitivity = 2.0f

    boostedCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    boostedCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 16L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val boostedStartX = boostedPc.cursorX
    boostedCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 36L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 400f)))
    val boostedDelta = boostedPc.cursorX - boostedStartX
    assertEquals(160, boostedDelta)
  }

  @Test
  fun doubleTapAndDragStartsLeftDragImmediatelyOnSecondTouchMove() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val p0 = VirtualTouchpadController.TouchPoint(0, 500f, 500f)

    // Quick first tap
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 100L, listOf(p0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 150L, listOf(p0))
    sink.buttons.clear()
    sink.haptics.clear()

    // Second touch down within 260ms, then slide beyond slop -> immediate drag without waiting 380ms
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 220L, listOf(p0))
    val xBefore = pc.cursorX
    ctrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 245L, listOf(VirtualTouchpadController.TouchPoint(0, 560f, 510f)))

    assertTrue(ctrl.isDraggingWithLeftButton)
    assertEquals(listOf(VirtualTouchpadController.HapticCue.DRAG_LOCK), sink.haptics)
    assertEquals(1, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons[0].first to sink.buttons[0].second)
    assertTrue(pc.cursorX > xBefore)

    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 300L, listOf(VirtualTouchpadController.TouchPoint(0, 600f, 510f)))
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons.last().first to sink.buttons.last().second)
  }

  @Test
  fun threeFingerHorizontalSwipeDrivesLiveInteractiveAppSwitcher() {
    val switcherEvents = mutableListOf<String>()
    val sink = object : VirtualTouchpadController.ActionSink {
      override fun moveCursor(x: Int, y: Int) = Unit
      override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) = Unit
      override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) = Unit
      override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) = Unit
      override fun haptic(cue: VirtualTouchpadController.HapticCue) = Unit
      override fun scheduleTick(delayMs: Long) = Unit
      override fun cancelTick() = Unit
      override fun appSwitcherBegin(forward: Boolean) {
        switcherEvents.add(if (forward) "begin:next" else "begin:prev")
      }
      override fun appSwitcherStep(forward: Boolean) {
        switcherEvents.add(if (forward) "step:next" else "step:prev")
      }
      override fun appSwitcherEnd(cancel: Boolean) {
        switcherEvents.add(if (cancel) "end:cancel" else "end:commit")
      }
    }
    val (ctrl, _) = createController(sink = RecordingSink())
    val pc = PointerCaptureController(2800, 1752)
    val liveCtrl = VirtualTouchpadController(pc, sink, density = 2.0f).apply { updateViewportSize(2000, 1200) }
    assertFalse(ctrl.isAppSwitcherActive)

    val t0 = VirtualTouchpadController.TouchPoint(0, 400f, 400f)
    val t1 = VirtualTouchpadController.TouchPoint(1, 500f, 400f)
    val t2 = VirtualTouchpadController.TouchPoint(2, 600f, 400f)
    liveCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(t0))
    liveCtrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 10L, listOf(t0, t1))
    liveCtrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 20L, listOf(t0, t1, t2))
    // Swipe right 35dp (70px) -> begin forward
    liveCtrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      50L,
      listOf(t0.copy(xPx = 470f), t1.copy(xPx = 570f), t2.copy(xPx = 670f)),
    )
    assertTrue(liveCtrl.isAppSwitcherActive)
    // Continue right 45dp (90px) -> step forward
    liveCtrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      90L,
      listOf(t0.copy(xPx = 560f), t1.copy(xPx = 660f), t2.copy(xPx = 760f)),
    )
    // Lift finger -> commit
    liveCtrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_UP,
      2,
      120L,
      listOf(t0.copy(xPx = 560f), t1.copy(xPx = 660f), t2.copy(xPx = 760f)),
    )
    assertFalse(liveCtrl.isAppSwitcherActive)
    assertEquals(listOf("begin:next", "step:next", "end:commit"), switcherEvents)
  }

  @Test
  fun threeFingerDragModeDragsWithLeftButtonAndFourFingerSwipesControlDesktops() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    ctrl.updateConfig(
      mode = TouchInputMode.FULLSCREEN_TOUCHPAD,
      naturalScroll = true,
      density = 2.0f,
      threeFingerDrag = true,
    )

    val t0 = VirtualTouchpadController.TouchPoint(0, 400f, 400f)
    val t1 = VirtualTouchpadController.TouchPoint(1, 500f, 400f)
    val t2 = VirtualTouchpadController.TouchPoint(2, 600f, 400f)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(t0))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 10L, listOf(t0, t1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 20L, listOf(t0, t1, t2))

    val startX = pc.cursorX
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      50L,
      listOf(t0.copy(xPx = 460f), t1.copy(xPx = 560f), t2.copy(xPx = 660f)),
    )
    assertTrue(ctrl.isDraggingWithLeftButton)
    assertTrue(pc.cursorX > startX)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons.first().first to sink.buttons.first().second)

    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_UP,
      2,
      90L,
      listOf(t0.copy(xPx = 460f), t1.copy(xPx = 560f), t2.copy(xPx = 660f)),
    )
    assertFalse(ctrl.isDraggingWithLeftButton)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons.last().first to sink.buttons.last().second)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 100L, listOf(t0.copy(xPx = 460f)))

    // Four-finger swipe left -> VIRTUAL_DESKTOP_NEXT, tap -> NOTIFICATION_CENTER
    val f3 = VirtualTouchpadController.TouchPoint(3, 700f, 400f)
    val four = listOf(t0, t1, t2, f3)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 300L, four.take(1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 310L, four.take(2))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 320L, four.take(3))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 3, 330L, four)
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      380L,
      four.map { it.copy(xPx = it.xPx - 100f) },
    )
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 410L, listOf(t0.copy(xPx = 300f)))
    assertEquals(listOf(VirtualTouchpadController.RemoteShortcut.VIRTUAL_DESKTOP_NEXT), sink.shortcuts)

    sink.shortcuts.clear()
    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 600L, four.take(1))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 1, 610L, four.take(2))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 2, 620L, four.take(3))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_DOWN, 3, 630L, four)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 3, 670L, four)
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 2, 680L, four.take(3))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.POINTER_UP, 1, 690L, four.take(2))
    ctrl.onTouch(VirtualTouchpadController.TouchAction.UP, 0, 700L, four.take(1))
    assertEquals(listOf(VirtualTouchpadController.RemoteShortcut.NOTIFICATION_CENTER), sink.shortcuts)
  }

  @Test
  fun nativePinchStreamHookReceivesContinuousScaleAndSkipsDiscreteCtrlWheel() {
    val pinchEvents = mutableListOf<String>()
    val discreteShortcuts = mutableListOf<VirtualTouchpadController.RemoteShortcut>()
    val sink = object : VirtualTouchpadController.ActionSink {
      override fun moveCursor(x: Int, y: Int) = Unit
      override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) = Unit
      override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) = Unit
      override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
        discreteShortcuts.add(shortcut)
      }
      override fun haptic(cue: VirtualTouchpadController.HapticCue) = Unit
      override fun scheduleTick(delayMs: Long) = Unit
      override fun cancelTick() = Unit
      override fun nativePinchBegin(centerX: Int, centerY: Int): Boolean {
        pinchEvents.add("begin")
        return true
      }
      override fun nativePinchUpdate(scaleFactor: Float) {
        pinchEvents.add("update:${(scaleFactor * 100).toInt()}")
      }
      override fun nativePinchEnd(cancel: Boolean) {
        pinchEvents.add(if (cancel) "end:cancel" else "end:ok")
      }
    }
    val pc = PointerCaptureController(1920, 1080)
    val ctrl = VirtualTouchpadController(pc, sink, density = 2.0f).apply { updateViewportSize(2000, 1200) }

    ctrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f)))
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_DOWN,
      1,
      15L,
      listOf(VirtualTouchpadController.TouchPoint(0, 500f, 500f), VirtualTouchpadController.TouchPoint(1, 640f, 500f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.MOVE,
      0,
      45L,
      listOf(VirtualTouchpadController.TouchPoint(0, 440f, 500f), VirtualTouchpadController.TouchPoint(1, 700f, 500f)),
    )
    ctrl.onTouch(
      VirtualTouchpadController.TouchAction.POINTER_UP,
      1,
      80L,
      listOf(VirtualTouchpadController.TouchPoint(0, 440f, 500f), VirtualTouchpadController.TouchPoint(1, 700f, 500f)),
    )

    assertTrue(discreteShortcuts.isEmpty())
    assertEquals("begin", pinchEvents.first())
    assertTrue(pinchEvents.any { it.startsWith("update:") })
    assertEquals("end:ok", pinchEvents.last())
  }

  @Test
  fun optionalPointerAccelerationDampensSlowPrecisionAndBoostsFastFlicks() {
    val slowGain = VirtualTouchpadController.computePointerGain(speedDpPerSec = 20f, accelerationEnabled = true)
    val fastGain = VirtualTouchpadController.computePointerGain(speedDpPerSec = 1000f, accelerationEnabled = true)
    assertTrue(slowGain < 1.0f)
    assertTrue(fastGain > 1.5f)

    // Slow slide vs fast flick of identical 40dp distance produces larger cursor travel when acceleration is enabled.
    val slowSink = RecordingSink()
    val (slowCtrl, slowPc) = createController(slowSink)
    slowCtrl.updateConfig(TouchInputMode.FULLSCREEN_TOUCHPAD, naturalScroll = true, density = 2.0f, pointerAcceleration = true)
    slowCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    slowCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 80L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val slowStartX = slowPc.cursorX
    for (step in 1..10) {
      slowCtrl.onTouch(
        VirtualTouchpadController.TouchAction.MOVE,
        0,
        80L + step * 80L,
        listOf(VirtualTouchpadController.TouchPoint(0, 420f + step * 8f, 400f)),
      )
    }
    val slowMoved = slowPc.cursorX - slowStartX

    val fastSink = RecordingSink()
    val (fastCtrl, fastPc) = createController(fastSink)
    fastCtrl.updateConfig(TouchInputMode.FULLSCREEN_TOUCHPAD, naturalScroll = true, density = 2.0f, pointerAcceleration = true)
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.DOWN, 0, 0L, listOf(VirtualTouchpadController.TouchPoint(0, 400f, 400f)))
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 16L, listOf(VirtualTouchpadController.TouchPoint(0, 420f, 400f)))
    val fastStartX = fastPc.cursorX
    fastCtrl.onTouch(VirtualTouchpadController.TouchAction.MOVE, 0, 36L, listOf(VirtualTouchpadController.TouchPoint(0, 500f, 400f)))
    val fastMoved = fastPc.cursorX - fastStartX

    assertTrue("Expected fast flick ($fastMoved) > slow precision slide ($slowMoved)", fastMoved > slowMoved)
  }
}
