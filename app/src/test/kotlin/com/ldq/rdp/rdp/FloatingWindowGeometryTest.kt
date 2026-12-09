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

  @Test
  fun fourCornerResizePreservesAspectAndAnchoredOppositeCorner() {
    val chromePx = 48
    val start = FloatingWindowGeometry.WindowBounds(
      x = 1200,
      y = 320,
      width = 500,
      height = 1111 + chromePx,
    )
    // Top-left drag outward (-80, -80) keeps bottom-right fixed and grows cleanly.
    val tlGrown = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.TOP_LEFT,
      startBounds = start,
      deltaXPx = -80f,
      deltaYPx = -80f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = chromePx,
      marginPx = 24,
    )
    assertTrue(tlGrown.width > start.width)
    assertTrue(tlGrown.height > start.height)
    assertEquals(start.x + start.width, tlGrown.x + tlGrown.width)
    assertEquals(start.y + start.height, tlGrown.y + tlGrown.height)

    // Bottom-right drag inward (-100, -100) keeps top-left fixed and shrinks cleanly.
    val brShrunk = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.BOTTOM_RIGHT,
      startBounds = start,
      deltaXPx = -100f,
      deltaYPx = -100f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = chromePx,
      marginPx = 24,
    )
    assertTrue(brShrunk.width < start.width)
    assertEquals(start.x, brShrunk.x)
    assertEquals(start.y, brShrunk.y)

    // Top-right & bottom-left keep bottom-left / top-right anchored respectively.
    val tr = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.TOP_RIGHT,
      startBounds = start,
      deltaXPx = 60f,
      deltaYPx = -60f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = chromePx,
      marginPx = 24,
    )
    assertEquals(start.x, tr.x)
    assertEquals(start.y + start.height, tr.y + tr.height)

    val bl = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.BOTTOM_LEFT,
      startBounds = start,
      deltaXPx = -60f,
      deltaYPx = 60f,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = chromePx,
      marginPx = 24,
    )
    assertEquals(start.x + start.width, bl.x + bl.width)
    assertEquals(start.y, bl.y)
  }

  @Test
  fun edgeDockShrinksProportionallyAndTucksPeekEdgeIntoScreenBorder() {
    val chromePx = 32
    val expandedW = 540
    val expandedH = 1200 + chromePx
    val density = 2.0f
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density) // 56px

    // Dragging past right screen border (>= 26% overlap) triggers RIGHT dock with peek tuck.
    val snapRight = FloatingWindowGeometry.decideAndroidPopupReleaseTarget(
      currentX = 2800 - expandedW + 160,
      currentY = 300,
      velocityX = 0f,
      wasDocked = FloatingWindowGeometry.DockEdge.NONE,
      winWidth = expandedW,
      winHeight = expandedH,
      screenWidth = 2800,
      screenHeight = 1752,
      peekWidthPx = peekW,
      marginPx = 24,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = density,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.RIGHT, snapRight.dockEdge)

    val miniRight = FloatingWindowGeometry.computeDockedMiniatureBounds(
      edge = FloatingWindowGeometry.DockEdge.RIGHT,
      anchorCenterY = 820,
      expandedWidth = expandedW,
      expandedHeight = expandedH,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = density,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = 0,
      peekWidthPx = peekW,
    )
    assertEquals(2800 - peekW, miniRight.x)
    assertTrue("Miniature dock must stay shrunk yet substantially larger than a button: w=${miniRight.width}", miniRight.width in 168 until expandedW)
    assertTrue(miniRight.height <= (1752 * 0.30f).toInt())
    val miniAspect = miniRight.width.toFloat() / miniRight.height.toFloat()
    val expectedAspect = 1080f / 2400f
    assertTrue(kotlin.math.abs(miniAspect - expectedAspect) < 0.03f)

    // Control panel beside right-docked window opens to the LEFT; beside left-docked opens on the RIGHT.
    val panelForRightMini = FloatingWindowGeometry.computeControlPanelBounds(
      anchorWinBounds = miniRight,
      panelWidth = 424,
      panelHeight = 640,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      gapPx = 20,
      marginPx = 24,
    )
    assertEquals(miniRight.x - 20 - 424, panelForRightMini.x)

    val miniLeft = FloatingWindowGeometry.computeDockedMiniatureBounds(
      edge = FloatingWindowGeometry.DockEdge.LEFT,
      anchorCenterY = 820,
      expandedWidth = expandedW,
      expandedHeight = expandedH,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = density,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = 0,
      peekWidthPx = peekW,
    )
    assertEquals(-(miniLeft.width - peekW), miniLeft.x)
    val panelForLeftMini = FloatingWindowGeometry.computeControlPanelBounds(
      anchorWinBounds = miniLeft,
      panelWidth = 424,
      panelHeight = 640,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      gapPx = 20,
      marginPx = 24,
    )
    assertEquals(miniLeft.x + miniLeft.width + 20, panelForLeftMini.x)

    // Pulling inward from dock restores to NONE.
    val undockRight = FloatingWindowGeometry.decideAndroidPopupReleaseTarget(
      currentX = miniRight.x - 120,
      currentY = miniRight.y,
      velocityX = 0f,
      wasDocked = FloatingWindowGeometry.DockEdge.RIGHT,
      winWidth = miniRight.width,
      winHeight = miniRight.height,
      screenWidth = 2800,
      screenHeight = 1752,
      peekWidthPx = peekW,
      marginPx = 24,
      topInsetPx = 48,
      bottomInsetPx = 48,
      density = density,
    )
    assertEquals(FloatingWindowGeometry.DockEdge.NONE, undockRight.dockEdge)
  }

  @Test
  fun cornerResizeIsContinuousWithoutSuddenJumpAcrossDiagonalCrossing() {
    val startBounds = FloatingWindowGeometry.WindowBounds(
      x = 400,
      y = 200,
      width = 540,
      height = 1232,
    )
    // Sweep dx across the point where |deltaXPx| == |deltaYPx * aspect| while holding conflicting dy = -120f.
    var prev = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.BOTTOM_RIGHT,
      startBounds = startBounds,
      deltaXPx = 20f,
      deltaYPx = -120f,
      screenWidthPx = 1440,
      screenHeightPx = 3000,
      topInsetPx = 64,
      bottomInsetPx = 64,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = 32,
      marginPx = 24,
    )
    for (dx in 21..100) {
      val next = FloatingWindowGeometry.computeCornerResizedBounds(
        corner = FloatingWindowGeometry.ResizeCorner.BOTTOM_RIGHT,
        startBounds = startBounds,
        deltaXPx = dx.toFloat(),
        deltaYPx = -120f,
        screenWidthPx = 1440,
        screenHeightPx = 3000,
        topInsetPx = 64,
        bottomInsetPx = 64,
        density = 2.0f,
        remoteWidth = 1080,
        remoteHeight = 2400,
        chromeHeightPx = 32,
        marginPx = 24,
      )
      val dw = kotlin.math.abs(next.width - prev.width)
      val dh = kotlin.math.abs(next.height - prev.height)
      assertTrue("Sudden width jump at dx=$dx: prev=${prev.width}, next=${next.width}", dw <= 4)
      assertTrue("Sudden height jump at dx=$dx: prev=${prev.height}, next=${next.height}", dh <= 8)
      prev = next
    }

    // Starting from a smaller bounds (< default 200dp) must not jump upward on initial 1px drag.
    val compactStart = FloatingWindowGeometry.WindowBounds(
      x = 200,
      y = 300,
      width = 270,
      height = 632,
    )
    val nudged = FloatingWindowGeometry.computeCornerResizedBounds(
      corner = FloatingWindowGeometry.ResizeCorner.BOTTOM_RIGHT,
      startBounds = compactStart,
      deltaXPx = 2f,
      deltaYPx = 0f,
      screenWidthPx = 1440,
      screenHeightPx = 3000,
      topInsetPx = 64,
      bottomInsetPx = 64,
      density = 2.0f,
      remoteWidth = 1080,
      remoteHeight = 2400,
      chromeHeightPx = 32,
      marginPx = 24,
    )
    assertTrue("Compact resize jumped: ${compactStart.width} -> ${nudged.width}", kotlin.math.abs(nudged.width - compactStart.width) <= 4)
  }

  @Test
  fun handleAnchoredControlPanelOpensDirectlyBelowHandlePillAndNudgesNearScreenEdges() {
    val handleH = 32
    val gap = 8
    val margin = 24
    val screenW = 2800
    val screenH = 1752
    val topInset = 48
    val bottomInset = 48
    val panelW = 620
    val panelH = 840

    // 1. Centered small window: panel wider than window centers cleanly below top handle bar.
    val midWin = FloatingWindowGeometry.WindowBounds(x = 1200, y = 200, width = 380, height = 820)
    val midPanel = FloatingWindowGeometry.computeHandleAnchoredControlPanelBounds(
      anchorWinBounds = midWin,
      handleBarHeightPx = handleH,
      panelWidth = panelW,
      panelHeight = panelH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      gapPx = gap,
      marginPx = margin,
    )
    assertEquals(panelW, midPanel.width)
    assertEquals(1200 + 380 / 2 - panelW / 2, midPanel.x)
    assertEquals(200 + handleH + gap, midPanel.y)

    // 2. Small window near LEFT screen edge: panel nudges right to margin instead of clipping left.
    val leftWin = FloatingWindowGeometry.WindowBounds(x = 24, y = 240, width = 360, height = 780)
    val leftPanel = FloatingWindowGeometry.computeHandleAnchoredControlPanelBounds(
      anchorWinBounds = leftWin,
      handleBarHeightPx = handleH,
      panelWidth = panelW,
      panelHeight = panelH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      gapPx = gap,
      marginPx = margin,
    )
    assertEquals(margin, leftPanel.x)
    assertEquals(240 + handleH + gap, leftPanel.y)

    // 3. Small window near RIGHT screen edge: panel nudges left to stay inside right margin.
    val rightWin = FloatingWindowGeometry.WindowBounds(x = 2410, y = 240, width = 360, height = 780)
    val rightPanel = FloatingWindowGeometry.computeHandleAnchoredControlPanelBounds(
      anchorWinBounds = rightWin,
      handleBarHeightPx = handleH,
      panelWidth = panelW,
      panelHeight = panelH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      gapPx = gap,
      marginPx = margin,
    )
    assertEquals(screenW - margin - panelW, rightPanel.x)
    assertEquals(240 + handleH + gap, rightPanel.y)

    // 4. Window near BOTTOM of screen: panel shifts upward cleanly above bottom inset.
    val lowWin = FloatingWindowGeometry.WindowBounds(x = 1200, y = 1200, width = 380, height = 460)
    val lowPanel = FloatingWindowGeometry.computeHandleAnchoredControlPanelBounds(
      anchorWinBounds = lowWin,
      handleBarHeightPx = handleH,
      panelWidth = panelW,
      panelHeight = panelH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      gapPx = gap,
      marginPx = margin,
    )
    assertTrue(lowPanel.y + lowPanel.height <= screenH - bottomInset)
    assertTrue(lowPanel.y >= topInset)
  }

  @Test
  fun initialRemoteSizeResolvesAndroidAutoToPortraitDimensionsInsteadOfSquare() {
    val autoPhoneWithScreen = com.ldq.rdp.model.ConnectionProfile(
      id = "and-auto",
      name = "S25 Ultra",
      host = "",
      hostOs = "android",
      hostScreenWidth = 1440,
      hostScreenHeight = 3088,
      androidResolutionMode = "auto",
      width = 0,
      height = 0,
    )
    assertEquals(1440 to 3088, FloatingWindowGeometry.resolveInitialRemoteSize(autoPhoneWithScreen))

    val fixedPhone = autoPhoneWithScreen.copy(
      androidResolutionMode = "1920",
      width = 896,
      height = 1920,
    )
    assertEquals(896 to 1920, FloatingWindowGeometry.resolveInitialRemoteSize(fixedPhone))

    val unprobedAndroid = autoPhoneWithScreen.copy(
      hostScreenWidth = 0,
      hostScreenHeight = 0,
    )
    assertEquals(1080 to 2400, FloatingWindowGeometry.resolveInitialRemoteSize(unprobedAndroid))

    val desktopAuto = com.ldq.rdp.model.ConnectionProfile(
      id = "win-auto",
      name = "Workstation",
      host = "",
      hostOs = "windows",
      width = 0,
      height = 0,
    )
    assertEquals(1920 to 1080, FloatingWindowGeometry.resolveInitialRemoteSize(desktopAuto))
    assertEquals(1600 to 900, FloatingWindowGeometry.resolveInitialRemoteSize(desktopAuto, overrideWidth = 1600, overrideHeight = 900))
  }
}
