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
}
