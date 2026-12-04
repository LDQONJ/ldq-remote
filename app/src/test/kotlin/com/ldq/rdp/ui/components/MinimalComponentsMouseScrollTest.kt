package com.ldq.rdp.ui.components

import org.junit.Assert.assertEquals
import org.junit.Test

class MinimalComponentsMouseScrollTest {
  @Test
  fun wheelVerticalDeltaMapsToHorizontalDeltaOnlyWhenVerticalDominates() {
    assertEquals(
      192f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 0f,
        scrollDeltaY = 1f,
        verticalStepPx = 192f,
      ),
      0.001f,
    )
    assertEquals(
      -192f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 0f,
        scrollDeltaY = -1f,
        verticalStepPx = 192f,
      ),
      0.001f,
    )
    assertEquals(
      100f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 0.25f,
        scrollDeltaY = 1f,
        verticalStepPx = 100f,
      ),
      0.001f,
    )
    assertEquals(
      0f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 1f,
        scrollDeltaY = 0f,
        verticalStepPx = 192f,
      ),
      0.001f,
    )
    assertEquals(
      0f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 1f,
        scrollDeltaY = 1f,
        verticalStepPx = 192f,
      ),
      0.001f,
    )
    assertEquals(
      0f,
      resolveMouseWheelHorizontalScrollDeltaPx(
        scrollDeltaX = 0f,
        scrollDeltaY = 1f,
        verticalStepPx = 0f,
      ),
      0.001f,
    )
  }

  @Test
  fun mouseDragStartDecisionSeparatesPendingHorizontalAndVertical() {
    assertEquals(
      MouseDragStartDecision.PENDING,
      resolveMouseHorizontalDragStart(totalDx = 6f, totalDy = 4f, touchSlop = 8f),
    )
    assertEquals(
      MouseDragStartDecision.START,
      resolveMouseHorizontalDragStart(totalDx = -12f, totalDy = 5f, touchSlop = 8f),
    )
    assertEquals(
      MouseDragStartDecision.START,
      resolveMouseHorizontalDragStart(totalDx = 10f, totalDy = 10f, touchSlop = 8f),
    )
    assertEquals(
      MouseDragStartDecision.IGNORE_VERTICAL,
      resolveMouseHorizontalDragStart(totalDx = 4f, totalDy = 12f, touchSlop = 8f),
    )
  }

  @Test
  fun initialSlopSubtractionPreservesDirectionWithoutJump() {
    assertEquals(-12f, consumeInitialMouseDragSlopDelta(totalDx = -20f, touchSlop = 8f), 0.001f)
    assertEquals(12f, consumeInitialMouseDragSlopDelta(totalDx = 20f, touchSlop = 8f), 0.001f)
    assertEquals(0f, consumeInitialMouseDragSlopDelta(totalDx = 8f, touchSlop = 8f), 0.001f)
  }
}
