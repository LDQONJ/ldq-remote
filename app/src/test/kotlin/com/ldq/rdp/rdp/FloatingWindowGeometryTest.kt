package com.ldq.rdp.rdp

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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

  @Test
  fun shouldDefaultOpenAndroidInPopupChecksHostTabletAndPermission() {
    assertTrue(
      FloatingWindowGeometry.shouldDefaultOpenAndroidInPopup(
        isAndroidHost = true,
        smallestScreenWidthDp = 600,
        hasOverlayPermission = true,
      ),
    )
    assertFalse(
      FloatingWindowGeometry.shouldDefaultOpenAndroidInPopup(
        isAndroidHost = false,
        smallestScreenWidthDp = 800,
        hasOverlayPermission = true,
      ),
    )
    assertFalse(
      FloatingWindowGeometry.shouldDefaultOpenAndroidInPopup(
        isAndroidHost = true,
        smallestScreenWidthDp = 411,
        hasOverlayPermission = true,
      ),
    )
    assertFalse(
      FloatingWindowGeometry.shouldDefaultOpenAndroidInPopup(
        isAndroidHost = true,
        smallestScreenWidthDp = 768,
        hasOverlayPermission = false,
      ),
    )
  }

  @Test
  fun androidPopupSizePreservesPortraitAndLandscapePhoneAspectWithinTabletBounds() {
    val portraitPopup = FloatingWindowGeometry.computeAndroidPopupSize(
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = 136,
    )
    assertEquals(portraitPopup.videoHeight + 136, portraitPopup.windowHeight)
    assertTrue(portraitPopup.windowHeight <= 1752)
    assertTrue(portraitPopup.windowWidth <= (2800 * 0.86f).toInt())
    val portraitAspect = portraitPopup.videoWidth.toFloat() / portraitPopup.videoHeight.toFloat()
    val expectedPortraitAspect = 1080f / 2400f
    assertTrue(
      "Portrait aspect mismatch: $portraitAspect vs $expectedPortraitAspect",
      kotlin.math.abs(portraitAspect - expectedPortraitAspect) < 0.03f,
    )

    val landscapePopup = FloatingWindowGeometry.computeAndroidPopupSize(
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 2400,
      remoteHeight = 1080,
      chromeHeightPx = 136,
    )
    assertEquals(landscapePopup.videoHeight + 136, landscapePopup.windowHeight)
    assertTrue(landscapePopup.windowHeight <= 1752)
    assertTrue(landscapePopup.windowWidth <= (2800 * 0.86f).toInt())
    val landscapeAspect = landscapePopup.videoWidth.toFloat() / landscapePopup.videoHeight.toFloat()
    val expectedLandscapeAspect = 2400f / 1080f
    assertTrue(
      "Landscape aspect mismatch: $landscapeAspect vs $expectedLandscapeAspect",
      kotlin.math.abs(landscapeAspect - expectedLandscapeAspect) < 0.03f,
    )
  }

  @Test
  fun androidPopupResizePreservesAspectAndClampsBounds() {
    val base = FloatingWindowGeometry.computeAndroidPopupSize(
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2340,
      chromeHeightPx = 136,
    )

    val grown = FloatingWindowGeometry.computeResizedPopupSize(
      startVideoWidthPx = base.videoWidth,
      deltaXPx = 120f,
      deltaYPx = 0f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2340,
      chromeHeightPx = 136,
    )
    assertTrue("Expected grown width (${grown.videoWidth}) > base (${base.videoWidth})", grown.videoWidth > base.videoWidth)
    assertEquals(grown.videoHeight + 136, grown.windowHeight)
    val grownAspect = grown.videoWidth.toFloat() / grown.videoHeight.toFloat()
    val expectedAspect = 1080f / 2340f
    assertTrue(
      "Grown aspect mismatch: $grownAspect vs $expectedAspect",
      kotlin.math.abs(grownAspect - expectedAspect) < 0.03f,
    )

    val clampedMin = FloatingWindowGeometry.computeResizedPopupSize(
      startVideoWidthPx = base.videoWidth,
      deltaXPx = -2000f,
      deltaYPx = -2000f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2340,
      chromeHeightPx = 136,
    )
    assertTrue(clampedMin.videoWidth >= 400)
    assertTrue(clampedMin.videoHeight >= 320)

    val clampedMax = FloatingWindowGeometry.computeResizedPopupSize(
      startVideoWidthPx = base.videoWidth,
      deltaXPx = 3000f,
      deltaYPx = 3000f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2340,
      chromeHeightPx = 136,
    )
    assertTrue(clampedMax.windowHeight < 1752)
    assertTrue(clampedMax.windowWidth <= (2800 * 0.86f).toInt())
  }

  @Test
  fun compactDockBoundsShrinksAndRestoresOriginalPopupSize() {
    val expandedW = 540
    val expandedH = 1300
    val rightPill = FloatingWindowGeometry.computeCompactDockBounds(
      edge = FloatingWindowGeometry.DockEdge.RIGHT,
      anchorCenterY = 820,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(68, rightPill.width)
    assertEquals(184, rightPill.height)
    assertEquals(2800 - 68, rightPill.x)
    assertTrue(rightPill.width < expandedW && rightPill.height < expandedH)

    val leftPill = FloatingWindowGeometry.computeCompactDockBounds(
      edge = FloatingWindowGeometry.DockEdge.LEFT,
      anchorCenterY = 10,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 60,
      bottomInsetPx = 48,
      density = 2.0f,
    )
    assertEquals(0, leftPill.x)
    assertEquals(60, leftPill.y)

    val pillCenterY = rightPill.y + rightPill.height / 2
    val restored = FloatingWindowGeometry.computeRestoredBoundsFromDock(
      edge = FloatingWindowGeometry.DockEdge.RIGHT,
      pillCenterY = pillCenterY,
      expandedWidth = expandedW,
      expandedHeight = expandedH,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
    )
    assertEquals(expandedW, restored.width)
    assertEquals(expandedH, restored.height)
    assertEquals(2800 - expandedW - 24, restored.x)
    assertTrue(restored.y in 48..(1752 - expandedH - 48))
  }
}
