package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SynthesizedTouchPinchSessionTest {

  @Test
  fun synthesizesSymmetricContactsCenteredAtCursorAndScalesSmoothly() {
    val session = SynthesizedTouchPinchSession()
    val down = session.begin(cursorX = 960, cursorY = 540, desktopWidth = 1920, desktopHeight = 1080)
    assertTrue(session.isActive)
    assertEquals(2, down.size)
    assertTrue(down.all { it.phase == DirectStreamProtocol.TOUCH_PHASE_DOWN })
    assertEquals(540, down[0].y)
    assertEquals(540, down[1].y)
    val initialSpan = down[1].x - down[0].x
    assertTrue(initialSpan > 0)

    val spread = session.update(scaleFactor = 1.6f)
    assertEquals(2, spread.size)
    assertTrue(spread.all { it.phase == DirectStreamProtocol.TOUCH_PHASE_MOVE })
    val spreadSpan = spread[1].x - spread[0].x
    assertTrue(spreadSpan > initialSpan)

    val pinch = session.update(scaleFactor = 0.5f)
    assertEquals(2, pinch.size)
    val pinchSpan = pinch[1].x - pinch[0].x
    assertTrue(pinchSpan < initialSpan)

    val up = session.end(cancel = false)
    assertFalse(session.isActive)
    assertEquals(2, up.size)
    assertTrue(up.all { it.phase == DirectStreamProtocol.TOUCH_PHASE_UP })
  }

  @Test
  fun clampsContactsInsideDesktopBoundsEvenWhenCursorIsAtCorner() {
    val session = SynthesizedTouchPinchSession()
    val down = session.begin(cursorX = 0, cursorY = 0, desktopWidth = 1920, desktopHeight = 1080)
    assertEquals(2, down.size)
    down.forEach { c ->
      assertTrue(c.x in 0 until 1920)
      assertTrue(c.y in 0 until 1080)
    }

    val extremeSpread = session.update(scaleFactor = 4.0f)
    extremeSpread.forEach { c ->
      assertTrue(c.x in 0 until 1920)
      assertTrue(c.y in 0 until 1080)
    }

    val cancel = session.end(cancel = true)
    assertEquals(2, cancel.size)
    assertTrue(cancel.all { it.phase == DirectStreamProtocol.TOUCH_PHASE_CANCEL })
  }
}
