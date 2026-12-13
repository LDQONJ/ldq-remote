package com.ldq.rdp.input

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WindowsNativeTouchGestureRouterTest {

  private data class EmittedTouchFrame(
    val action: WindowsNativeTouchGestureRouter.Action,
    val actionIndex: Int,
    val pointers: List<WindowsNativeTouchGestureRouter.PointerSample>,
  )

  private class RecordingSink : WindowsNativeTouchGestureRouter.GestureSink {
    val nativeFrames = mutableListOf<EmittedTouchFrame>()
    var cancelNativeCount = 0
    val rightClicks = mutableListOf<Pair<Float, Float>>()
    val wheelScrolls = mutableListOf<Pair<Float, Float>>()
    val gestures = mutableListOf<WindowsNativeTouchGestureRouter.SystemGesture>()
    val switcherEvents = mutableListOf<String>()
    var hapticCount = 0
    var scheduledDelayMs: Long? = null

    override fun emitNativeTouchFrame(
      action: WindowsNativeTouchGestureRouter.Action,
      actionIndex: Int,
      pointers: List<WindowsNativeTouchGestureRouter.PointerSample>,
    ) {
      nativeFrames.add(EmittedTouchFrame(action, actionIndex, pointers))
    }

    override fun cancelActiveNativeContacts() {
      cancelNativeCount += 1
    }

    override fun triggerRightClickAt(viewXPx: Float, viewYPx: Float) {
      rightClicks.add(viewXPx to viewYPx)
    }

    override fun emitWheelScrollAt(viewXPx: Float, viewYPx: Float, deltaX: Float, deltaY: Float) {
      wheelScrolls.add(deltaX to deltaY)
    }

    override fun onSystemGesture(gesture: WindowsNativeTouchGestureRouter.SystemGesture) {
      gestures.add(gesture)
    }

    override fun onAppSwitcherBegin(forward: Boolean) {
      switcherEvents.add(if (forward) "begin:next" else "begin:prev")
    }

    override fun onAppSwitcherStep(forward: Boolean) {
      switcherEvents.add(if (forward) "step:next" else "step:prev")
    }

    override fun onAppSwitcherEnd(cancel: Boolean) {
      switcherEvents.add(if (cancel) "end:cancel" else "end:commit")
    }

    override fun onHaptic() {
      hapticCount += 1
    }

    override fun scheduleTick(delayMs: Long) {
      scheduledDelayMs = delayMs
    }

    override fun cancelTick() {
      scheduledDelayMs = null
    }
  }

  private fun p(id: Int, x: Float, y: Float) = WindowsNativeTouchGestureRouter.PointerSample(id, x, y)

  @Test
  fun quickSingleTapFlushesDownAndUpImmediately() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 100L, listOf(p(0, 300f, 400f)))
    // Buffered during 60ms lead-in window
    assertTrue(sink.nativeFrames.isEmpty())

    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 140L, listOf(p(0, 302f, 401f)))
    assertEquals(2, sink.nativeFrames.size)
    assertEquals(WindowsNativeTouchGestureRouter.Action.DOWN, sink.nativeFrames[0].action)
    assertEquals(WindowsNativeTouchGestureRouter.Action.UP, sink.nativeFrames[1].action)
    assertEquals(300f, sink.nativeFrames[1].pointers[0].xPx, 0.01f)
  }

  @Test
  fun singleFingerHoldSuppressesMicroTremorUntilRealDragBegins() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 0L, listOf(p(0, 500f, 1700f)))
    assertTrue(sink.nativeFrames.isEmpty())

    // Lead-in timer expires at 60ms -> flushes stationary DOWN
    router.onTick(60L)
    assertEquals(1, sink.nativeFrames.size)
    assertEquals(WindowsNativeTouchGestureRouter.Action.DOWN, sink.nativeFrames[0].action)

    // Small 3dp finger wobble (6px at density=2.0) during long-press must NOT break Windows hold
    router.onTouch(WindowsNativeTouchGestureRouter.Action.MOVE, 0, 200L, listOf(p(0, 506f, 1702f)))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.MOVE, 0, 450L, listOf(p(0, 496f, 1698f)))
    assertEquals(1, sink.nativeFrames.size)

    // Lifting while still stabilized sends UP at the exact anchor coordinates
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 700L, listOf(p(0, 503f, 1701f)))
    assertEquals(2, sink.nativeFrames.size)
    assertEquals(WindowsNativeTouchGestureRouter.Action.UP, sink.nativeFrames[1].action)
    assertEquals(500f, sink.nativeFrames[1].pointers[0].xPx, 0.01f)
    assertEquals(1700f, sink.nativeFrames[1].pointers[0].yPx, 0.01f)
  }

  @Test
  fun twoFingerParallelSlideEmitsWheelScrollWithZeroNativeTouchLeaksForIdeaAndTui() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, naturalScroll = true, density = 2.0f)

    val p0 = p(0, 500f, 700f)
    val p1 = p(1, 620f, 700f)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 0L, listOf(p0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 20L, listOf(p0, p1))
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      45L,
      listOf(p(0, 502f, 620f), p(1, 622f, 620f)),
    )
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      65L,
      listOf(p(0, 504f, 520f), p(1, 624f, 520f)),
    )
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.POINTER_UP,
      1,
      85L,
      listOf(p(0, 504f, 520f), p(1, 624f, 520f)),
    )
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 100L, listOf(p(0, 504f, 520f)))

    // Crucial: zero native PT_TOUCH contacts emitted, so IDEA cannot accidentally select text!
    assertTrue(sink.nativeFrames.isEmpty())
    assertTrue(sink.wheelScrolls.isNotEmpty())
    assertTrue(sink.wheelScrolls.all { it.second < 0f && it.first == 0f })

    // Inertial fling ticks smoothly after release
    val beforeFling = sink.wheelScrolls.size
    router.onTick(116L)
    assertTrue(sink.wheelScrolls.size > beforeFling)
  }

  @Test
  fun twoFingerSpreadFlushesNativeMultiTouchPinchWithoutWheelScroll() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    val p0 = p(0, 400f, 500f)
    val p1 = p(1, 560f, 500f)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 0L, listOf(p0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 15L, listOf(p0, p1))
    // Spread apart by +120px (+60dp)
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      45L,
      listOf(p(0, 340f, 500f), p(1, 620f, 500f)),
    )
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.POINTER_UP,
      1,
      80L,
      listOf(p(0, 340f, 500f), p(1, 620f, 500f)),
    )
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 95L, listOf(p(0, 340f, 500f)))

    assertTrue(sink.wheelScrolls.isEmpty())
    assertEquals(
      listOf(
        WindowsNativeTouchGestureRouter.Action.DOWN,
        WindowsNativeTouchGestureRouter.Action.POINTER_DOWN,
        WindowsNativeTouchGestureRouter.Action.MOVE,
        WindowsNativeTouchGestureRouter.Action.POINTER_UP,
        WindowsNativeTouchGestureRouter.Action.UP,
      ),
      sink.nativeFrames.map { it.action },
    )
  }

  @Test
  fun twoFingerTapTriggersInstantRightClickAtCentroidWithZeroNativeTouch() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    val p0 = p(0, 400f, 600f)
    val p1 = p(1, 520f, 620f)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 100L, listOf(p0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 120L, listOf(p0, p1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 1, 190L, listOf(p0, p1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 210L, listOf(p0))

    assertTrue(sink.nativeFrames.isEmpty())
    assertEquals(1, sink.rightClicks.size)
    assertEquals(460f, sink.rightClicks[0].first, 0.01f)
    assertEquals(610f, sink.rightClicks[0].second, 0.01f)
  }

  @Test
  fun threeFingerTapEmitsZeroNativeTouchesAndNoSpuriousBrowserRightClick() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    val f0 = p(0, 400f, 500f)
    val f1 = p(1, 500f, 500f)
    val f2 = p(2, 600f, 500f)

    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 100L, listOf(f0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 120L, listOf(f0, f1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 145L, listOf(f0, f1, f2))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 2, 210L, listOf(f0, f1, f2))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 1, 225L, listOf(f0, f1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 240L, listOf(f0))

    assertTrue("No PT_TOUCH frame may leak to browser before 3rd finger lands", sink.nativeFrames.isEmpty())
    assertTrue(sink.rightClicks.isEmpty())
    assertEquals(listOf(WindowsNativeTouchGestureRouter.SystemGesture.SEARCH), sink.gestures)
  }

  @Test
  fun threeFingerHorizontalSwipeDrivesLiveAppSwitcherAndQuickSwipeUpOpensTaskView() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    val f0 = p(0, 400f, 500f)
    val f1 = p(1, 500f, 500f)
    val f2 = p(2, 600f, 500f)

    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 500L, listOf(f0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 515L, listOf(f0, f1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 530L, listOf(f0, f1, f2))
    // Move right 26dp (52px) -> begin switcher forward
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      565L,
      listOf(p(0, 452f, 500f), p(1, 552f, 500f), p(2, 652f, 500f)),
    )
    assertTrue(router.isAppSwitcherActive)
    // Continue right +40dp (+80px) -> step forward
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      605L,
      listOf(p(0, 532f, 500f), p(1, 632f, 500f), p(2, 732f, 500f)),
    )
    // Reverse left -40dp (-80px) -> step backward
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      645L,
      listOf(p(0, 452f, 500f), p(1, 552f, 500f), p(2, 652f, 500f)),
    )
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.POINTER_UP,
      2,
      670L,
      listOf(p(0, 452f, 500f), p(1, 552f, 500f), p(2, 652f, 500f)),
    )
    assertFalse(router.isAppSwitcherActive)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 690L, listOf(p(0, 452f, 500f)))
    assertEquals(listOf("begin:next", "step:next", "step:prev", "end:commit"), sink.switcherEvents)

    // Quick 3-finger upward flick (22dp before finger lifts) still triggers TASK_VIEW
    sink.gestures.clear()
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 900L, listOf(f0))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 910L, listOf(f0, f1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 920L, listOf(f0, f1, f2))
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      950L,
      listOf(p(0, 400f, 456f), p(1, 500f, 456f), p(2, 600f, 456f)),
    )
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.POINTER_UP,
      2,
      965L,
      listOf(p(0, 400f, 456f), p(1, 500f, 456f), p(2, 600f, 456f)),
    )
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 980L, listOf(p(0, 400f, 456f)))
    assertEquals(listOf(WindowsNativeTouchGestureRouter.SystemGesture.TASK_VIEW), sink.gestures)
  }

  @Test
  fun fourFingerGesturesSwitchVirtualDesktopsAndOpenNotificationCenter() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = true, density = 2.0f)

    val pts = listOf(p(0, 400f, 500f), p(1, 480f, 500f), p(2, 560f, 500f), p(3, 640f, 500f))

    // 4-finger swipe left -> VIRTUAL_DESKTOP_NEXT
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 0L, pts.take(1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 15L, pts.take(2))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 30L, pts.take(3))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 3, 50L, pts)
    router.onTouch(
      WindowsNativeTouchGestureRouter.Action.MOVE,
      0,
      90L,
      pts.map { it.copy(xPx = it.xPx - 70f) },
    )
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 120L, listOf(pts[0].copy(xPx = 330f)))
    assertTrue(sink.nativeFrames.isEmpty())
    assertEquals(listOf(WindowsNativeTouchGestureRouter.SystemGesture.VIRTUAL_DESKTOP_NEXT), sink.gestures)

    // 4-finger tap -> NOTIFICATION_CENTER
    sink.gestures.clear()
    router.onTouch(WindowsNativeTouchGestureRouter.Action.DOWN, 0, 400L, pts.take(1))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 1, 415L, pts.take(2))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 430L, pts.take(3))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 3, 445L, pts)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 3, 500L, pts)
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 2, 515L, pts.take(3))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_UP, 1, 530L, pts.take(2))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.UP, 0, 545L, pts.take(1))
    assertEquals(listOf(WindowsNativeTouchGestureRouter.SystemGesture.NOTIFICATION_CENTER), sink.gestures)
  }

  @Test
  fun disabledGesturesPassAllMultiFingerContactsDirectlyThrough() {
    val sink = RecordingSink()
    val router = WindowsNativeTouchGestureRouter(sink, gesturesEnabled = false, density = 2.0f)

    val pts = listOf(p(0, 300f, 300f), p(1, 400f, 300f), p(2, 500f, 300f))
    router.onTouch(WindowsNativeTouchGestureRouter.Action.POINTER_DOWN, 2, 20L, pts)
    assertEquals(1, sink.nativeFrames.size)
    assertTrue(sink.gestures.isEmpty())
  }
}
