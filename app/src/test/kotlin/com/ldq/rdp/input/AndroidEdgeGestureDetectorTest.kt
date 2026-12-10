package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import org.junit.Assert.assertEquals
import org.junit.Test

class AndroidEdgeGestureDetectorTest {

  private val viewW = 1000
  private val viewH = 2000
  private val density = 2f // 32dp trigger = 64px

  @Test
  fun centerTouchesPassThroughWithZeroBuffering() {
    val detector = AndroidEdgeGestureDetector()
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.PassThrough,
      detector.onTouchFrame(
        actionMasked = AndroidEdgeGestureDetector.ACTION_DOWN,
        pointerId = 0,
        pointerCount = 1,
        xPx = 500f,
        yPx = 1000f,
        viewW = viewW,
        viewH = viewH,
        density = density,
        eventTimeMs = 100L,
      ),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.PassThrough,
      detector.onTouchFrame(
        actionMasked = AndroidEdgeGestureDetector.ACTION_UP,
        pointerId = 0,
        pointerCount = 1,
        xPx = 500f,
        yPx = 1000f,
        viewW = viewW,
        viewH = viewH,
        density = density,
        eventTimeMs = 130L,
      ),
    )
  }

  @Test
  fun leftAndRightInwardSwipesTriggerBack() {
    val detector = AndroidEdgeGestureDetector()

    // Left edge inward swipe -> BACK
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 10f, 900f, viewW, viewH, density, 100L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav(DirectStreamProtocol.SPECIAL_ANDROID_BACK),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, 80f, 905f, viewW, viewH, density, 140L),
    )

    // Subsequent MOVE/UP after triggering stays swallowed cleanly without leaking touch packets.
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_UP, 0, 1, 80f, 905f, viewW, viewH, density, 160L),
    )

    // Right edge inward swipe -> BACK
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 990f, 900f, viewW, viewH, density, 200L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav(DirectStreamProtocol.SPECIAL_ANDROID_BACK),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, 910f, 905f, viewW, viewH, density, 240L),
    )
  }

  @Test
  fun topAndBottomEdgeSwipesTriggerNotificationsAndHome() {
    val detector = AndroidEdgeGestureDetector()

    // Top edge downward swipe -> Notifications
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 500f, 20f, viewW, viewH, density, 100L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav(DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, 505f, 95f, viewW, viewH, density, 150L),
    )
    detector.reset()

    // Bottom edge upward swipe -> Home
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 500f, 1985f, viewW, viewH, density, 300L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav(DirectStreamProtocol.SPECIAL_ANDROID_HOME),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, 500f, 1910f, viewW, viewH, density, 340L),
    )
  }

  @Test
  fun quickTapHoldTimeoutAndSecondFingerFlushBufferedDownWithoutDroppingInput() {
    val detector = AndroidEdgeGestureDetector()

    // 1. Edge tap flushes buffered down on UP.
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 15f, 400f, viewW, viewH, density, 100L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass(0, 15f, 400f),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_UP, 0, 1, 16f, 402f, viewW, viewH, density, 130L),
    )

    // 2. Stationary hold > 180ms flushes down for edge long-press.
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 1, 1, 15f, 400f, viewW, viewH, density, 200L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass(1, 15f, 400f),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 1, 1, 15f, 400f, viewW, viewH, density, 400L),
    )
    detector.reset()

    // 3. Second finger joining near edge flushes buffered down cleanly for multi-touch.
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, 12f, 500f, viewW, viewH, density, 500L),
    )
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass(0, 12f, 500f),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_POINTER_DOWN, 1, 2, 300f, 500f, viewW, viewH, density, 530L),
    )
  }

  @Test
  fun bottomNavUpwardSwipeHandoffTriggersEdgeHomeInDetectorAndDirectDragOnHold() {
    val detector = AndroidEdgeGestureDetector()
    val barWidthPx = viewW.toFloat()

    assertEquals(0, AndroidBottomNavSwipeHelper.resolveTabIndex(120f, barWidthPx))
    assertEquals(1, AndroidBottomNavSwipeHelper.resolveTabIndex(500f, barWidthPx))
    assertEquals(2, AndroidBottomNavSwipeHelper.resolveTabIndex(920f, barWidthPx))
    assertEquals(DirectStreamProtocol.SPECIAL_ANDROID_RECENTS, AndroidBottomNavSwipeHelper.actionForTabIndex(0))
    assertEquals(DirectStreamProtocol.SPECIAL_ANDROID_HOME, AndroidBottomNavSwipeHelper.actionForTabIndex(1))
    assertEquals(DirectStreamProtocol.SPECIAL_ANDROID_BACK, AndroidBottomNavSwipeHelper.actionForTabIndex(2))

    // Start on bottom nav bar (yInBar = 56px) and flick upward past bar top (yInBar = -20px => 76px upward >= 64px)
    val (startX, startY) = AndroidBottomNavSwipeHelper.computeCanvasStartPoint(500f, viewW, viewH)
    assertEquals(500f, startX, 0.01f)
    assertEquals((viewH - 1).toFloat(), startY, 0.01f)
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, startX, startY, viewW, viewH, density, 100L),
    )

    val (dragX, dragY) = AndroidBottomNavSwipeHelper.computeCanvasDragPoint(56f, 505f, -20f, viewW, viewH)
    assertEquals(505f, dragX, 0.01f)
    assertEquals((viewH - 1 - 76).toFloat(), dragY, 0.01f)
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav(DirectStreamProtocol.SPECIAL_ANDROID_HOME),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, dragX, dragY, viewW, viewH, density, 180L),
    )

    // Slow drag (>180ms) from nav bar flushes buffered touch down to remote canvas for native gesture bar control.
    detector.reset()
    val (sX2, sY2) = AndroidBottomNavSwipeHelper.computeCanvasStartPoint(480f, viewW, viewH)
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer,
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_DOWN, 0, 1, sX2, sY2, viewW, viewH, density, 500L),
    )
    val (dX2, dY2) = AndroidBottomNavSwipeHelper.computeCanvasDragPoint(56f, 480f, -10f, viewW, viewH)
    assertEquals(
      AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass(0, sX2, sY2),
      detector.onTouchFrame(AndroidEdgeGestureDetector.ACTION_MOVE, 0, 1, dX2, dY2, viewW, viewH, density, 740L),
    )

    // Verify DirectTouchBoundsFilter feeds raw DOWN -> MOVE -> UP directly when edge detector is bypassed.
    val boundsFilter = DirectTouchBoundsFilter()
    val downContacts = boundsFilter.filterFrame(
      actionMasked = AndroidEdgeGestureDetector.ACTION_DOWN,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, startX, startY)),
      viewW = viewW,
      viewH = viewH,
      desktopW = viewW,
      desktopH = viewH,
    )
    assertEquals(1, downContacts.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, downContacts[0].phase)
    assertEquals(viewH - 1, downContacts[0].y)

    val moveContacts = boundsFilter.filterFrame(
      actionMasked = AndroidEdgeGestureDetector.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, dragX, dragY)),
      viewW = viewW,
      viewH = viewH,
      desktopW = viewW,
      desktopH = viewH,
    )
    assertEquals(1, moveContacts.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, moveContacts[0].phase)
    assertEquals(viewH - 1 - 76, moveContacts[0].y)
  }
}
