package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DirectTouchBoundsFilterTest {

  @Test
  fun rightEdgeExitImmediatelyEmitsUpAndDropsSubsequentClampedMovesAndUp() {
    val filter = DirectTouchBoundsFilter()

    val down = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_DOWN,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 520f, 700f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(1, down.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, down[0].phase)

    val insideMove = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 660f, 710f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(1, insideMove.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, insideMove[0].phase)

    // Crosses right edge halfway between (660, 710) and (740, 730) -> clipped to (700, 720).
    val exitMove = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 740f, 730f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(1, exitMove.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, exitMove[0].phase)
    assertEquals(1079, exitMove[0].x)
    assertEquals(1111, exitMove[0].y)

    // Subsequent moves and final finger lift outside the popup must be dropped cleanly.
    val stalledMove = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 810f, 750f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertTrue(stalledMove.isEmpty())

    val lateUp = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_UP,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 830f, 755f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertTrue(lateUp.isEmpty())

    // Next gesture starts normally.
    val nextDown = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_DOWN,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 500f, 700f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(1, nextDown.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, nextDown[0].phase)
  }

  @Test
  fun leftTopAndBottomEdgeExitsClipCleanlyToBoundary() {
    val filter = DirectTouchBoundsFilter()

    // Left edge
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_DOWN,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 40f, 500f)),
      700,
      1400,
      1080,
      2160,
    )
    val leftExit = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_MOVE,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, -20f, 500f)),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, leftExit.single().phase)
    assertEquals(0, leftExit.single().x)

    // Top edge
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_DOWN,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 30f)),
      700,
      1400,
      1080,
      2160,
    )
    val topExit = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_MOVE,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, -15f)),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, topExit.single().phase)
    assertEquals(0, topExit.single().y)

    // Bottom edge
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_DOWN,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 1370f)),
      700,
      1400,
      1080,
      2160,
    )
    val bottomExit = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_MOVE,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 1430f)),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, bottomExit.single().phase)
    assertEquals(2159, bottomExit.single().y)
  }

  @Test
  fun multiTouchExitingOnePointerKeepsOtherPointerStreaming() {
    val filter = DirectTouchBoundsFilter()

    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_DOWN,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 200f, 500f)),
      700,
      1400,
      1080,
      2160,
    )
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_POINTER_DOWN,
      1,
      listOf(
        DirectTouchBoundsFilter.RawPointer(0, 200f, 500f),
        DirectTouchBoundsFilter.RawPointer(1, 650f, 500f),
      ),
      700,
      1400,
      1080,
      2160,
    )

    // Finger 1 moves past right edge while finger 0 stays inside.
    val frame1 = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_MOVE,
      0,
      listOf(
        DirectTouchBoundsFilter.RawPointer(0, 240f, 500f),
        DirectTouchBoundsFilter.RawPointer(1, 730f, 500f),
      ),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(2, frame1.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, frame1[0].phase)
    assertEquals(0, frame1[0].id)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, frame1[1].phase)
    assertEquals(1, frame1[1].id)
    assertEquals(1079, frame1[1].x)

    // Subsequent move drops finger 1 while finger 0 keeps moving.
    val frame2 = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_MOVE,
      0,
      listOf(
        DirectTouchBoundsFilter.RawPointer(0, 280f, 500f),
        DirectTouchBoundsFilter.RawPointer(1, 790f, 500f),
      ),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(1, frame2.size)
    assertEquals(0, frame2[0].id)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, frame2[0].phase)

    // ACTION_POINTER_UP for exited finger 1 ignores duplicate lift, preserves finger 0.
    val frame3 = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_POINTER_UP,
      1,
      listOf(
        DirectTouchBoundsFilter.RawPointer(0, 300f, 500f),
        DirectTouchBoundsFilter.RawPointer(1, 790f, 500f),
      ),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(1, frame3.size)
    assertEquals(0, frame3[0].id)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, frame3[0].phase)

    // Final finger 0 lift emits UP.
    val frame4 = filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_UP,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 320f, 500f)),
      700,
      1400,
      1080,
      2160,
    )
    assertEquals(1, frame4.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, frame4[0].phase)
  }

  @Test
  fun synthesizedDownFollowedByImmediateRightEdgeExitEmitsClippedUp() {
    val filter = DirectTouchBoundsFilter()
    filter.registerSynthesizedDown(pointerId = 0, xPx = 685f, yPx = 700f, viewW = 700, viewH = 1400)

    val exitFrame = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 715f, 720f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(1, exitFrame.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, exitFrame[0].phase)
    assertEquals(1079, exitFrame[0].x)
    assertEquals(1095, exitFrame[0].y)
  }

  @Test
  fun outsideEntryEmitsBoundaryDownAndMovesDirectlyIntoScreen() {
    val filter = DirectTouchBoundsFilter()

    // Touch down outside left bezel (-20, 700) does not leak a phantom tap yet.
    val downOutside = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_DOWN,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, -20f, 700f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertTrue(downOutside.isEmpty())

    // Moving while still outside (-10, 705) waits silently.
    val moveStillOutside = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, -10f, 705f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertTrue(moveStillOutside.isEmpty())

    // Crossing the left edge to (20, 720) emits DOWN right on edge (x=0) + MOVE inward.
    val crossLeft = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_MOVE,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 20f, 720f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(2, crossLeft.size)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, crossLeft[0].phase)
    assertEquals(0, crossLeft[0].x)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_MOVE, crossLeft[1].phase)
    assertTrue(crossLeft[1].x > 0)

    // Subsequent moves & lift stream cleanly.
    val lift = filter.filterFrame(
      actionMasked = DirectTouchBoundsFilter.ACTION_UP,
      actionIndex = 0,
      pointers = listOf(DirectTouchBoundsFilter.RawPointer(0, 60f, 730f)),
      viewW = 700,
      viewH = 1400,
      desktopW = 1080,
      desktopH = 2160,
    )
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_UP, lift.single().phase)

    // Outside tap without crossing into viewport produces zero events.
    assertTrue(
      filter.filterFrame(
        DirectTouchBoundsFilter.ACTION_DOWN,
        0,
        listOf(DirectTouchBoundsFilter.RawPointer(0, -12f, 500f)),
        700,
        1400,
        1080,
        2160,
      ).isEmpty(),
    )
    assertTrue(
      filter.filterFrame(
        DirectTouchBoundsFilter.ACTION_UP,
        0,
        listOf(DirectTouchBoundsFilter.RawPointer(0, -10f, 502f)),
        700,
        1400,
        1080,
        2160,
      ).isEmpty(),
    )

    // Top, right, and bottom outside entries map to exact borders (y=0, x=1079, y=2159).
    filter.filterFrame(DirectTouchBoundsFilter.ACTION_DOWN, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, -15f)), 700, 1400, 1080, 2160)
    val crossTop = filter.filterFrame(DirectTouchBoundsFilter.ACTION_MOVE, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 40f)), 700, 1400, 1080, 2160)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, crossTop[0].phase)
    assertEquals(0, crossTop[0].y)

    filter.filterFrame(DirectTouchBoundsFilter.ACTION_DOWN, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 720f, 600f)), 700, 1400, 1080, 2160)
    val crossRight = filter.filterFrame(DirectTouchBoundsFilter.ACTION_MOVE, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 670f, 600f)), 700, 1400, 1080, 2160)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, crossRight[0].phase)
    assertEquals(1079, crossRight[0].x)

    filter.filterFrame(DirectTouchBoundsFilter.ACTION_DOWN, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 1420f)), 700, 1400, 1080, 2160)
    val crossBottom = filter.filterFrame(DirectTouchBoundsFilter.ACTION_MOVE, 0, listOf(DirectTouchBoundsFilter.RawPointer(0, 350f, 1360f)), 700, 1400, 1080, 2160)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, crossBottom[0].phase)
    assertEquals(2159, crossBottom[0].y)
  }

  @Test
  fun cancelAllActiveContactsEmitsCancelForEachActivePointerAndClearsState() {
    val filter = DirectTouchBoundsFilter()
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_DOWN,
      0,
      listOf(DirectTouchBoundsFilter.RawPointer(0, 200f, 300f)),
      700,
      1400,
      1080,
      2160,
    )
    filter.filterFrame(
      DirectTouchBoundsFilter.ACTION_POINTER_DOWN,
      1,
      listOf(
        DirectTouchBoundsFilter.RawPointer(0, 200f, 300f),
        DirectTouchBoundsFilter.RawPointer(1, 500f, 600f),
      ),
      700,
      1400,
      1080,
      2160,
    )

    val cancelled = filter.cancelAllActiveContacts(700, 1400, 1080, 2160)
    assertEquals(2, cancelled.size)
    assertTrue(cancelled.all { it.phase == DirectStreamProtocol.TOUCH_PHASE_CANCEL })
    assertEquals(setOf(0, 1), cancelled.map { it.id }.toSet())

    // Second call returns empty because state was cleared.
    assertTrue(filter.cancelAllActiveContacts(700, 1400, 1080, 2160).isEmpty())
  }
}
