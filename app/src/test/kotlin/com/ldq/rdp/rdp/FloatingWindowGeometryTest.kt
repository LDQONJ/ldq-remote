package com.ldq.rdp.rdp

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class FloatingWindowGeometryTest {

  @Test
  fun landscapeDoubleTapTogglesBetweenCompactAndLargeWhilePreservingAspect() {
    val (smallW, smallH) = FloatingWindowGeometry.computeWindowSize(
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 2800,
      remoteHeight = 1752,
      large = false,
    )
    val (largeW, largeH) = FloatingWindowGeometry.computeWindowSize(
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 2800,
      remoteHeight = 1752,
      large = true,
    )

    assertTrue("Expected largeW ($largeW) > smallW ($smallW)", largeW > smallW)
    assertTrue("Expected largeH ($largeH) > smallH ($smallH)", largeH > smallH)

    val expectedAspect = 2800f / 1752f
    val smallAspect = smallW.toFloat() / smallH.toFloat()
    val largeAspect = largeW.toFloat() / largeH.toFloat()
    assertTrue("Small aspect mismatch: $smallAspect vs $expectedAspect", kotlin.math.abs(smallAspect - expectedAspect) < 0.03f)
    assertTrue("Large aspect mismatch: $largeAspect vs $expectedAspect", kotlin.math.abs(largeAspect - expectedAspect) < 0.03f)
  }

  @Test
  fun clampPositionKeepsResizedOverlayInsideScreenBounds() {
    val (x, y) = FloatingWindowGeometry.clampPosition(
      x = 2600,
      y = 1600,
      winWidth = 900,
      winHeight = 560,
      screenWidth = 2800,
      screenHeight = 1752,
      marginPx = 8,
    )
    assertEquals(2800 - 900 - 8, x)
    assertEquals(1752 - 560 - 8, y)

    val (xMin, yMin) = FloatingWindowGeometry.clampPosition(
      x = -40,
      y = -20,
      winWidth = 900,
      winHeight = 560,
      screenWidth = 2800,
      screenHeight = 1752,
      marginPx = 8,
    )
    assertEquals(8, xMin)
    assertEquals(8, yMin)
  }

  @Test
  fun draggingPastEdgeSnapsToPeekDockAndPullingInwardPopsBackOut() {
    val screenW = 2800
    val screenH = 1752
    val winW = 840
    val winH = 526
    val peekW = 56
    val margin = 24

    // 1. Dragging >26% past right edge docks cleanly on the right with peekW exposed.
    val dockRight = FloatingWindowGeometry.decideReleaseTarget(
      currentX = screenW - winW + 250,
      currentY = 400,
      velocityX = 0f,
      wasDocked = FloatingWindowGeometry.DockEdge.NONE,
      winWidth = winW,
      winHeight = winH,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.RIGHT, dockRight.dockEdge)
    assertEquals(screenW - peekW, dockRight.targetX)
    assertEquals(400, dockRight.targetY)

    // 2. Dragging vertically along the docked edge keeps it tucked on RIGHT with updated Y.
    val verticalSlide = FloatingWindowGeometry.decideReleaseTarget(
      currentX = screenW - peekW - 10,
      currentY = 920,
      velocityX = 0f,
      wasDocked = FloatingWindowGeometry.DockEdge.RIGHT,
      winWidth = winW,
      winHeight = winH,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.RIGHT, verticalSlide.dockEdge)
    assertEquals(screenW - peekW, verticalSlide.targetX)
    assertEquals(920, verticalSlide.targetY)

    // 3. Pulling inward toward center pops full floating window back into view.
    val popOut = FloatingWindowGeometry.decideReleaseTarget(
      currentX = screenW - peekW - 140,
      currentY = 920,
      velocityX = 0f,
      wasDocked = FloatingWindowGeometry.DockEdge.RIGHT,
      winWidth = winW,
      winHeight = winH,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.NONE, popOut.dockEdge)
    assertEquals(screenW - winW - margin, popOut.targetX)

    // 4. Flicking left near left edge docks on LEFT.
    val flickLeft = FloatingWindowGeometry.decideReleaseTarget(
      currentX = 120,
      currentY = 300,
      velocityX = -1800f,
      wasDocked = FloatingWindowGeometry.DockEdge.NONE,
      winWidth = winW,
      winHeight = winH,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.LEFT, flickLeft.dockEdge)
    assertEquals(-(winW - peekW), flickLeft.targetX)
  }
}
