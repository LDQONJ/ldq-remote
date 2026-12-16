package com.ldq.rdp.input

import android.view.InputDevice
import android.view.MotionEvent
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.roundToInt
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class PhysicalTouchpadControllerTest {

  private class RecordingSink : VirtualTouchpadController.ActionSink {
    val moves = mutableListOf<Pair<Int, Int>>()
    val buttons = mutableListOf<Triple<RdpMouseButton, Boolean, Pair<Int, Int>>>()
    val scrolls = mutableListOf<Pair<Float, Float>>()
    val shortcuts = mutableListOf<VirtualTouchpadController.RemoteShortcut>()
    val haptics = mutableListOf<VirtualTouchpadController.HapticCue>()
    val appSwitcherEvents = mutableListOf<String>()
    var scheduledDelayMs: Long? = null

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

    override fun appSwitcherBegin(forward: Boolean) {
      appSwitcherEvents.add(if (forward) "begin_fwd" else "begin_bwd")
    }

    override fun appSwitcherStep(forward: Boolean) {
      appSwitcherEvents.add(if (forward) "step_fwd" else "step_bwd")
    }

    override fun appSwitcherEnd(cancel: Boolean) {
      appSwitcherEvents.add(if (cancel) "end_cancel" else "end_commit")
    }

    override fun haptic(cue: VirtualTouchpadController.HapticCue) {
      haptics.add(cue)
    }

    override fun scheduleTick(delayMs: Long) {
      scheduledDelayMs = delayMs
    }

    override fun cancelTick() {
      scheduledDelayMs = null
    }
  }

  // Typical 100mm x 56.25mm precision keyboard touchpad (32 units/mm).
  private val precisionPad = PhysicalTouchpadGeometry(
    minX = 0f,
    maxX = 3200f,
    resXUnitsPerMm = 32f,
    minY = 0f,
    maxY = 1800f,
    resYUnitsPerMm = 32f,
  )

  private fun createController(
    sink: RecordingSink = RecordingSink(),
    physicalSensitivity: Float = 1.0f,
    touchpadSensitivity: Float = 1.0f,
    naturalScroll: Boolean = true,
    threeFingerDrag: Boolean = false,
  ): Pair<PhysicalTouchpadController, PointerCaptureController> {
    val pc = PointerCaptureController(
      desktopWidth = 2800,
      desktopHeight = 1752,
      sensitivity = physicalSensitivity,
      touchpadSensitivity = touchpadSensitivity,
    )
    val ctrl = PhysicalTouchpadController(
      pointerController = pc,
      sink = sink,
      naturalScroll = naturalScroll,
      threeFingerDrag = threeFingerDrag,
      pointerAcceleration = false,
    )
    return ctrl to pc
  }

  private fun pt(id: Int, x: Float, y: Float) = VirtualTouchpadController.TouchPoint(id, x, y)

  @Test
  fun sourceClassificationDistinguishesTouchpadAndRelativeMouse() {
    assertTrue(PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(InputDevice.SOURCE_TOUCHPAD))
    assertTrue(
      PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(
        InputDevice.SOURCE_TOUCHPAD or InputDevice.SOURCE_MOUSE,
      ),
    )
    assertFalse(PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(InputDevice.SOURCE_MOUSE_RELATIVE))
    assertFalse(PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(InputDevice.SOURCE_MOUSE))
    assertFalse(PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(InputDevice.SOURCE_TOUCHSCREEN))

    assertTrue(PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(InputDevice.SOURCE_TOUCHPAD))
    assertFalse(
      PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(
        InputDevice.SOURCE_TOUCHPAD or InputDevice.SOURCE_MOUSE,
      ),
    )
    assertTrue(PhysicalTouchpadController.isPointerMouseOrTouchpadSource(InputDevice.SOURCE_MOUSE))
    assertTrue(PhysicalTouchpadController.isPointerMouseOrTouchpadSource(InputDevice.SOURCE_TOUCHPAD))
    assertFalse(PhysicalTouchpadController.isPointerMouseOrTouchpadSource(InputDevice.SOURCE_TOUCHSCREEN))
  }

  @Test
  fun geometryNormalizesAnisotropicAndFallbackResolutions() {
    val anisotropic = PhysicalTouchpadGeometry(
      minX = 100f,
      maxX = 4100f,
      resXUnitsPerMm = 40f, // 100mm
      minY = 50f,
      maxY = 1550f,
      resYUnitsPerMm = 25f, // 60mm
    )
    // Moving 10mm on X (+400 raw units) and 10mm on Y (+250 raw units) yields identical dp.
    val dxDp = anisotropic.normalizeXToDp(500f) - anisotropic.normalizeXToDp(100f)
    val dyDp = anisotropic.normalizeYToDp(300f) - anisotropic.normalizeYToDp(50f)
    assertEquals(10f * PhysicalTouchpadGeometry.DP_PER_MM, dxDp, 0.05f)
    assertEquals(dxDp, dyDp, 0.05f)
    assertEquals((100f * PhysicalTouchpadGeometry.DP_PER_MM).roundToInt(), anisotropic.normalizedWidthDp())

    // Missing or bogus resolution falls back cleanly to default physical dimensions.
    val missingRes = PhysicalTouchpadGeometry(minX = 0f, maxX = 2000f, resXUnitsPerMm = 0f, minY = 0f, maxY = 1200f, resYUnitsPerMm = -5f)
    assertEquals(20f, missingRes.resolvedUnitsPerMmX(), 0.01f)
    assertEquals(20f, missingRes.resolvedUnitsPerMmY(), 0.01f)

    val bogusRes = PhysicalTouchpadGeometry(minX = 0f, maxX = 2000f, resXUnitsPerMm = 100000f, minY = 0f, maxY = 1200f, resYUnitsPerMm = 0.001f)
    assertEquals(20f, bogusRes.resolvedUnitsPerMmX(), 0.01f)
    assertEquals(20f, bogusRes.resolvedUnitsPerMmY(), 0.01f)
  }

  @Test
  fun singleFingerGlideMovesInAllDirectionsAndUsesPhysicalSensitivity() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink, physicalSensitivity = 1.5f, touchpadSensitivity = 0.2f)
    val startX = pc.cursorX
    val startY = pc.cursorY

    // Slide UP-LEFT on positive raw touchpad coordinates (1600,900 -> 1120,660 = -15mm X, -7.5mm Y).
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 116L, 0, listOf(pt(0, 1440f, 820f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 132L, 0, listOf(pt(0, 1120f, 660f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 150L, 0, listOf(pt(0, 1120f, 660f)), precisionPad)

    assertTrue("Cursor should move left when raw X decreases", pc.cursorX < startX - 300)
    assertTrue("Cursor should move up when raw Y decreases", pc.cursorY < startY - 150)
    assertTrue("Glide should not emit mouse clicks", sink.buttons.isEmpty())
  }

  @Test
  fun stationaryFingerHoldDoesNotTriggerLongPressDrag() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink)

    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onTick(190L)
    ctrl.onTick(600L)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 700L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)

    assertTrue("Resting finger on physical touchpad must not trigger long-press drag", sink.buttons.isEmpty())
  }

  @Test
  fun singleFingerTapAndDoubleTapDragWork() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)

    // Tap 1 -> left click.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 150L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    assertEquals(2, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons[0].first to sink.buttons[0].second)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons[1].first to sink.buttons[1].second)

    // Tap 2 + slide within double-tap-drag window -> left button held drag.
    sink.buttons.clear()
    val beforeDragX = pc.cursorX
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 230L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 260L, 0, listOf(pt(0, 1920f, 900f)), precisionPad)
    assertEquals(1, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons[0].first to sink.buttons[0].second)
    assertTrue(pc.cursorX > beforeDragX)

    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 300L, 0, listOf(pt(0, 1920f, 900f)), precisionPad)
    assertEquals(2, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons[1].first to sink.buttons[1].second)
  }

  @Test
  fun physicalClickpadPressDoesNotEmitDuplicateTapClickAndResumesSmoothGlide() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val startX = pc.cursorX

    // Finger touches pad -> mechanical click down -> release -> finger lifts shortly after.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_PRESS,
      0,
      120L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 1600f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_RELEASE,
      0,
      160L,
      0,
      listOf(pt(0, 1600f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 190L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)

    assertEquals(2, sink.buttons.size)
    assertEquals(RdpMouseButton.LEFT to true, sink.buttons[0].first to sink.buttons[0].second)
    assertEquals(RdpMouseButton.LEFT to false, sink.buttons[1].first to sink.buttons[1].second)

    // Clickpad release followed by immediate glide without lifting finger still moves cursor cleanly.
    sink.buttons.clear()
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 300L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_PRESS,
      0,
      320L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 1600f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_RELEASE,
      0,
      350L,
      0,
      listOf(pt(0, 1600f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 370L, 0, listOf(pt(0, 1920f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 390L, 0, listOf(pt(0, 1920f, 900f)), precisionPad)

    assertEquals(2, sink.buttons.size)
    assertTrue("Cursor should resume gliding after physical click release", pc.cursorX > startX + 100)
  }

  @Test
  fun thumbHoldPhysicalClickWithSecondFingerDragWorks() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val startX = pc.cursorX

    // Thumb (id=0) touches bottom-left and presses Clickpad down.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 400f, 1600f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_PRESS,
      0,
      120L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 400f, 1600f)),
      precisionPad,
    )
    assertEquals(listOf(RdpMouseButton.LEFT to true), sink.buttons.map { it.first to it.second })

    // Index finger (id=1) lands and drags right while thumb holds physical click stationary.
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      1,
      140L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 400f, 1600f), pt(1, 1600f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.MOVE,
      1,
      160L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 400f, 1600f), pt(1, 2080f, 900f)),
      precisionPad,
    )

    assertTrue("Second finger drag should move cursor while primary button stays held", pc.cursorX > startX + 200)
    assertTrue("Should not convert physical drag into two-finger scroll", sink.scrolls.isEmpty())
    assertEquals(1, sink.buttons.size)

    // Release button and lift fingers.
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_RELEASE,
      0,
      200L,
      0,
      listOf(pt(0, 400f, 1600f), pt(1, 2080f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_UP,
      1,
      210L,
      0,
      listOf(pt(0, 400f, 1600f), pt(1, 2080f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 220L, 0, listOf(pt(0, 400f, 1600f)), precisionPad)

    assertEquals(
      listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false),
      sink.buttons.map { it.first to it.second },
    )
  }

  @Test
  fun twoFingerClickpadPressEmitsRightClickAndReleasesSameButtonWhenOneFingerLiftsFirst() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink)

    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1400f, 900f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      1,
      115L,
      0,
      listOf(pt(0, 1400f, 900f), pt(1, 1800f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_PRESS,
      0,
      140L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 1400f, 900f), pt(1, 1800f, 900f)),
      precisionPad,
    )
    // Finger 1 lifts before mechanical switch releases.
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_UP,
      1,
      170L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 1400f, 900f), pt(1, 1800f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_RELEASE,
      0,
      190L,
      0,
      listOf(pt(0, 1400f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 210L, 0, listOf(pt(0, 1400f, 900f)), precisionPad)

    assertEquals(
      listOf(RdpMouseButton.RIGHT to true, RdpMouseButton.RIGHT to false),
      sink.buttons.map { it.first to it.second },
    )
  }

  @Test
  fun multiFingerTouchpadGesturesScrollRightClickAndShortcutsWork() {
    val sink = RecordingSink()
    val (ctrl, _) = createController(sink, naturalScroll = true)

    // Two-finger tap -> right click.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 100L, 0, listOf(pt(0, 1400f, 900f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      1,
      110L,
      0,
      listOf(pt(0, 1400f, 900f), pt(1, 1800f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_UP,
      1,
      140L,
      0,
      listOf(pt(0, 1400f, 900f), pt(1, 1800f, 900f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 150L, 0, listOf(pt(0, 1400f, 900f)), precisionPad)
    assertEquals(
      listOf(RdpMouseButton.RIGHT to true, RdpMouseButton.RIGHT to false),
      sink.buttons.map { it.first to it.second },
    )

    // Two-finger vertical scroll down (+20mm = +640 raw units -> natural scroll positive wheel).
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 300L, 0, listOf(pt(0, 1400f, 400f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      1,
      310L,
      0,
      listOf(pt(0, 1400f, 400f), pt(1, 1800f, 400f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.MOVE,
      0,
      330L,
      0,
      listOf(pt(0, 1400f, 720f), pt(1, 1800f, 720f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.MOVE,
      0,
      350L,
      0,
      listOf(pt(0, 1400f, 1040f), pt(1, 1800f, 1040f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_UP,
      1,
      370L,
      0,
      listOf(pt(0, 1400f, 1040f), pt(1, 1800f, 1040f)),
      precisionPad,
    )
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 380L, 0, listOf(pt(0, 1400f, 1040f)), precisionPad)
    assertTrue("Two-finger pan should emit scroll events", sink.scrolls.isNotEmpty())
    assertTrue("Natural scroll downward pan should emit positive vertical wheel", sink.scrolls.sumOf { it.second.toDouble() } > 0.0)

    // Three-finger swipe up (-15mm = -480 raw units) -> TASK_VIEW.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 600L, 0, listOf(pt(0, 1200f, 1200f)), precisionPad)
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      1,
      610L,
      0,
      listOf(pt(0, 1200f, 1200f), pt(1, 1600f, 1200f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.POINTER_DOWN,
      2,
      620L,
      0,
      listOf(pt(0, 1200f, 1200f), pt(1, 1600f, 1200f), pt(2, 2000f, 1200f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.MOVE,
      0,
      650L,
      0,
      listOf(pt(0, 1200f, 720f), pt(1, 1600f, 720f), pt(2, 2000f, 720f)),
      precisionPad,
    )
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.UP,
      0,
      680L,
      0,
      listOf(pt(0, 1200f, 720f)),
      precisionPad,
    )
    assertEquals(listOf(VirtualTouchpadController.RemoteShortcut.TASK_VIEW), sink.shortcuts)

    // Four-finger swipe left (-15mm = -480 raw units) -> VIRTUAL_DESKTOP_NEXT.
    sink.shortcuts.clear()
    val fourStart = listOf(pt(0, 1200f, 900f), pt(1, 1500f, 900f), pt(2, 1800f, 900f), pt(3, 2100f, 900f))
    val fourLeft = listOf(pt(0, 720f, 900f), pt(1, 1020f, 900f), pt(2, 1320f, 900f), pt(3, 1620f, 900f))
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.DOWN, 0, 900L, 0, listOf(fourStart[0]), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.POINTER_DOWN, 1, 905L, 0, fourStart.take(2), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.POINTER_DOWN, 2, 910L, 0, fourStart.take(3), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.POINTER_DOWN, 3, 915L, 0, fourStart, precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 945L, 0, fourLeft, precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 970L, 0, listOf(fourLeft[0]), precisionPad)
    assertEquals(listOf(VirtualTouchpadController.RemoteShortcut.VIRTUAL_DESKTOP_NEXT), sink.shortcuts)
  }

  @Test
  fun midTouchCaptureStartAndResetReleaseHeldButtonsCleanly() {
    val sink = RecordingSink()
    val (ctrl, pc) = createController(sink)
    val startX = pc.cursorX

    // Finger already resting when pointer capture begins -> first event is MOVE.
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 100L, 0, listOf(pt(0, 1600f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.MOVE, 0, 120L, 0, listOf(pt(0, 2080f, 900f)), precisionPad)
    ctrl.onEvent(PhysicalTouchpadController.FrameAction.UP, 0, 140L, 0, listOf(pt(0, 2080f, 900f)), precisionPad)
    assertTrue("Mid-touch capture start should move cursor smoothly", pc.cursorX > startX + 100)
    assertTrue("Mid-touch capture lift must not trigger accidental tap click", sink.buttons.isEmpty())

    // Reset during held physical button must cleanly release it.
    ctrl.onEvent(
      PhysicalTouchpadController.FrameAction.BUTTON_PRESS,
      0,
      200L,
      MotionEvent.BUTTON_PRIMARY,
      listOf(pt(0, 1600f, 900f)),
      precisionPad,
    )
    assertTrue(ctrl.isPhysicalButtonHeld)
    ctrl.reset()
    assertFalse(ctrl.isPhysicalButtonHeld)
    assertEquals(
      listOf(RdpMouseButton.LEFT to true, RdpMouseButton.LEFT to false),
      sink.buttons.map { it.first to it.second },
    )
  }
}
