package com.ldq.rdp.ui.session

import com.ldq.rdp.input.TouchpadMouseButtonRouter
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.ui.components.computePanelQuickTileWidthDp
import com.ldq.rdp.ui.components.shouldShowAccessibilityRestrictedSettingsGuide
import kotlin.math.hypot
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class PointerCapturePromptPolicyTest {
  @Test
  fun releasedPromptOnlyShownWhenPhysicalMouseConnectedInNormalSession() {
    assertFalse(
      shouldShowReleasedPointerPrompt(
        isConnected = true,
        isExtendMode = false,
        hasPhysicalMouse = false,
        usePointerCapture = true,
        pointerCaptured = false,
        toolbarExpanded = false,
        softKeyboardActive = false,
      )
    )
    assertTrue(
      shouldShowReleasedPointerPrompt(
        isConnected = true,
        isExtendMode = false,
        hasPhysicalMouse = true,
        usePointerCapture = true,
        pointerCaptured = false,
        toolbarExpanded = false,
        softKeyboardActive = false,
      )
    )
    assertFalse(
      shouldShowReleasedPointerPrompt(
        isConnected = true,
        isExtendMode = true,
        hasPhysicalMouse = true,
        usePointerCapture = true,
        pointerCaptured = false,
        toolbarExpanded = false,
        softKeyboardActive = false,
      )
    )
    assertFalse(
      shouldShowReleasedPointerPrompt(
        isConnected = true,
        isExtendMode = false,
        hasPhysicalMouse = true,
        usePointerCapture = true,
        pointerCaptured = true,
        toolbarExpanded = false,
        softKeyboardActive = false,
      )
    )
  }

  @Test
  fun controlPanelSubtitleOmitsMouseCaptureHintWithoutPhysicalMouse() {
    assertEquals(
      "P2P 直连",
      resolveControlPanelStatusSubtitle(
        modeHint = "P2P 直连",
        hasPendingChanges = false,
        needReconnect = false,
        hasPhysicalMouse = false,
        usePointerCapture = true,
      ),
    )
    assertEquals(
      "P2P 直连 · 沉浸式鼠标",
      resolveControlPanelStatusSubtitle(
        modeHint = "P2P 直连",
        hasPendingChanges = false,
        needReconnect = false,
        hasPhysicalMouse = true,
        usePointerCapture = true,
      ),
    )
    assertEquals(
      "P2P 直连 · 标准鼠标",
      resolveControlPanelStatusSubtitle(
        modeHint = "P2P 直连",
        hasPendingChanges = false,
        needReconnect = false,
        hasPhysicalMouse = true,
        usePointerCapture = false,
      ),
    )
    assertEquals(
      "P2P 直连 · 仅观看模式",
      resolveControlPanelStatusSubtitle(
        modeHint = "P2P 直连",
        hasPendingChanges = false,
        needReconnect = false,
        hasPhysicalMouse = true,
        usePointerCapture = true,
        viewOnly = true,
      ),
    )
    assertFalse(
      shouldShowReleasedPointerPrompt(
        isConnected = true,
        isExtendMode = false,
        hasPhysicalMouse = true,
        usePointerCapture = true,
        pointerCaptured = false,
        toolbarExpanded = false,
        softKeyboardActive = false,
        viewOnly = true,
      )
    )
  }

  @Test
  fun panelQuickTileRowFillsAvailableWidthWhenFittingAndScrollsWhenMoreTilesAdded() {
    val fourTileWidth = computePanelQuickTileWidthDp(
      availableWidthDp = 332f,
      tileCount = 4,
      spacingDp = 6f,
      minTileWidthDp = 68f,
    )
    assertEquals(78.5f, fourTileWidth, 0.01f)

    val fiveTileWidth = computePanelQuickTileWidthDp(
      availableWidthDp = 332f,
      tileCount = 5,
      spacingDp = 6f,
      minTileWidthDp = 68f,
    )
    assertEquals(68f, fiveTileWidth, 0.01f)
    val totalRowWidth = fiveTileWidth * 5 + 6f * 4
    assertTrue("Expected 5 tiles to exceed 332dp so horizontal scroll activates", totalRowWidth > 332f)
  }

  @Test
  fun floatingControlAndKeyboardButtonsStayWithinBoundsAndNeverOverlapByDefault() {
    val containerW = 800f
    val containerH = 360f
    val buttonSize = 42f
    val margin = 10f

    val (ctrlX, ctrlY) = resolveFloatingIconOffsetPx(
      containerWidthPx = containerW,
      containerHeightPx = containerH,
      buttonSizePx = buttonSize,
      edgeMarginPx = margin,
      xFraction = 1f,
      yFraction = 0.38f,
    )
    val (kbX, kbY) = resolveFloatingIconOffsetPx(
      containerWidthPx = containerW,
      containerHeightPx = containerH,
      buttonSizePx = buttonSize,
      edgeMarginPx = margin,
      xFraction = 1f,
      yFraction = 0.58f,
    )
    val (clampedLeftX, clampedTopY) = resolveFloatingIconOffsetPx(
      containerWidthPx = containerW,
      containerHeightPx = containerH,
      buttonSizePx = buttonSize,
      edgeMarginPx = margin,
      xFraction = -0.5f,
      yFraction = 1.5f,
    )

    assertEquals(ctrlX, kbX, 0.01f)
    assertTrue(ctrlX in (containerW - buttonSize - margin - 0.1f)..(containerW - buttonSize))
    assertTrue(kbY - ctrlY >= buttonSize)
    assertTrue(clampedLeftX >= 0f && clampedLeftX < ctrlX)
    assertTrue(clampedTopY <= containerH - buttonSize && clampedTopY > kbY)
  }

  @Test
  fun draggingKeyboardOrControlIntoEachOtherAutoDodgesInOpenSpaceEdgesAndCorners() {
    val w = 800f
    val h = 360f
    val size = 42f
    val margin = 8f
    val minGap = 8f
    val minSep = size + minGap

    fun distance(a: Pair<Float, Float>, b: Pair<Float, Float>): Float =
      hypot((b.first - a.first).toDouble(), (b.second - a.second).toDouble()).toFloat()

    // 1. Dragging KEYBOARD onto CONTROL in open center pushes CONTROL aside while KEYBOARD stays anchored.
    val centerDrag = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 0.50f,
      controlYFraction = 0.50f,
      keyboardXFraction = 0.51f,
      keyboardYFraction = 0.50f,
      keyboardVisible = true,
      anchorButton = FloatingSessionButton.KEYBOARD,
    )
    val expectedKbCenter = centerDrag.bounds.fractionToPx(0.51f, 0.50f)
    assertEquals(expectedKbCenter.first, centerDrag.keyboardPx.first, 0.01f)
    assertEquals(expectedKbCenter.second, centerDrag.keyboardPx.second, 0.01f)
    assertTrue(distance(centerDrag.controlPx, centerDrag.keyboardPx) >= minSep - 0.05f)
    assertTrue(centerDrag.controlPx.first in centerDrag.bounds.minX..centerDrag.bounds.maxX)
    assertTrue(centerDrag.controlPx.second in centerDrag.bounds.minY..centerDrag.bounds.maxY)

    // 2. Pushing CONTROL straight right into KEYBOARD parked at right edge slides KEYBOARD along the edge.
    val rightEdgePush = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 0.97f,
      controlYFraction = 0.50f,
      keyboardXFraction = 1.0f,
      keyboardYFraction = 0.49f,
      keyboardVisible = true,
      anchorButton = FloatingSessionButton.CONTROL,
    )
    assertTrue(distance(rightEdgePush.controlPx, rightEdgePush.keyboardPx) >= minSep - 0.05f)
    assertEquals(rightEdgePush.bounds.maxX, rightEdgePush.keyboardPx.first, 0.5f)
    assertTrue(rightEdgePush.keyboardPx.second in rightEdgePush.bounds.minY..rightEdgePush.bounds.maxY)

    // 3. Pushing KEYBOARD all the way into the top-right corner yields CONTROL along adjacent edge cleanly.
    val cornerPush = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 1.0f,
      controlYFraction = 0.0f,
      keyboardXFraction = 0.99f,
      keyboardYFraction = 0.01f,
      keyboardVisible = true,
      anchorButton = FloatingSessionButton.KEYBOARD,
    )
    assertTrue(distance(cornerPush.controlPx, cornerPush.keyboardPx) >= minSep - 0.05f)
    assertTrue(cornerPush.controlPx.first in cornerPush.bounds.minX..cornerPush.bounds.maxX)
    assertTrue(cornerPush.controlPx.second in cornerPush.bounds.minY..cornerPush.bounds.maxY)

    // 4. Identical saved coordinates or IME-compressed height still separate cleanly, and view-only leaves CONTROL intact.
    val identical = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = 150f,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 1.0f,
      controlYFraction = 0.50f,
      keyboardXFraction = 1.0f,
      keyboardYFraction = 0.50f,
      keyboardVisible = true,
      anchorButton = FloatingSessionButton.CONTROL,
    )
    assertTrue(distance(identical.controlPx, identical.keyboardPx) >= minSep - 0.05f)

    val viewOnlyUntouched = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 0.50f,
      controlYFraction = 0.50f,
      keyboardXFraction = 0.50f,
      keyboardYFraction = 0.50f,
      keyboardVisible = false,
      anchorButton = FloatingSessionButton.KEYBOARD,
    )
    val expectedUntouchedCtrl = viewOnlyUntouched.bounds.fractionToPx(0.50f, 0.50f)
    assertEquals(expectedUntouchedCtrl.first, viewOnlyUntouched.controlPx.first, 0.01f)
    assertEquals(expectedUntouchedCtrl.second, viewOnlyUntouched.controlPx.second, 0.01f)
  }

  @Test
  fun threeFloatingButtonsChainPushCleanlyInAllSixEdgePermutations() {
    val w = 1200f
    val h = 800f
    val size = 42f
    val margin = 8f
    val minGap = 8f
    val minSep = size + minGap
    val bounds = computeFloatingButtonBoundsPx(w, h, size, margin)

    fun distance(a: Pair<Float, Float>, b: Pair<Float, Float>): Float =
      hypot((b.first - a.first).toDouble(), (b.second - a.second).toDouble()).toFloat()

    val permutations = listOf(
      listOf(FloatingSessionButton.MICROPHONE, FloatingSessionButton.CONTROL, FloatingSessionButton.KEYBOARD),
      listOf(FloatingSessionButton.MICROPHONE, FloatingSessionButton.KEYBOARD, FloatingSessionButton.CONTROL),
      listOf(FloatingSessionButton.CONTROL, FloatingSessionButton.KEYBOARD, FloatingSessionButton.MICROPHONE),
      listOf(FloatingSessionButton.CONTROL, FloatingSessionButton.MICROPHONE, FloatingSessionButton.KEYBOARD),
      listOf(FloatingSessionButton.KEYBOARD, FloatingSessionButton.CONTROL, FloatingSessionButton.MICROPHONE),
      listOf(FloatingSessionButton.KEYBOARD, FloatingSessionButton.MICROPHONE, FloatingSessionButton.CONTROL),
    )

    // 1. Right-edge downward & upward continuous chain pushes across all 6 permutations.
    for (perm in permutations) {
      for (directionDown in listOf(true, false)) {
        val fracs = mutableMapOf<FloatingSessionButton, Pair<Float, Float>>()
        val startY = if (directionDown) 160f else 560f
        val stepSign = if (directionDown) 1f else -1f
        fracs[perm[0]] = bounds.pxToFraction(bounds.maxX, startY)
        fracs[perm[1]] = bounds.pxToFraction(bounds.maxX, startY + stepSign * minSep)
        fracs[perm[2]] = bounds.pxToFraction(bounds.maxX, startY + stepSign * minSep * 2f)

        val anchor = perm[0]
        for (step in 1..40) {
          val targetY = startY + stepSign * step * 4f
          val targetFrac = bounds.pxToFraction(bounds.maxX, targetY)
          fracs[anchor] = targetFrac
          val layout = resolveFloatingSessionLayoutPx(
            containerWidthPx = w,
            containerHeightPx = h,
            buttonSizePx = size,
            edgeMarginPx = margin,
            minGapPx = minGap,
            controlXFraction = fracs.getValue(FloatingSessionButton.CONTROL).first,
            controlYFraction = fracs.getValue(FloatingSessionButton.CONTROL).second,
            keyboardXFraction = fracs.getValue(FloatingSessionButton.KEYBOARD).first,
            keyboardYFraction = fracs.getValue(FloatingSessionButton.KEYBOARD).second,
            keyboardVisible = true,
            anchorButton = anchor,
            micXFraction = fracs.getValue(FloatingSessionButton.MICROPHONE).first,
            micYFraction = fracs.getValue(FloatingSessionButton.MICROPHONE).second,
            micVisible = true,
          )
          val pts = mapOf(
            FloatingSessionButton.CONTROL to layout.controlPx,
            FloatingSessionButton.KEYBOARD to layout.keyboardPx,
            FloatingSessionButton.MICROPHONE to layout.micPx,
          )
          val p0 = pts.getValue(perm[0])
          val p1 = pts.getValue(perm[1])
          val p2 = pts.getValue(perm[2])

          // Never overlap, stay flush on right edge, and strictly preserve push order (no popping behind).
          assertTrue("perm=$perm down=$directionDown step=$step p0-p1", distance(p0, p1) >= minSep - 0.05f)
          assertTrue("perm=$perm down=$directionDown step=$step p1-p2", distance(p1, p2) >= minSep - 0.05f)
          assertTrue("perm=$perm down=$directionDown step=$step p0-p2", distance(p0, p2) >= minSep - 0.05f)
          assertEquals(bounds.maxX, p0.first, 0.5f)
          assertEquals(bounds.maxX, p1.first, 0.5f)
          assertEquals(bounds.maxX, p2.first, 0.5f)
          if (directionDown) {
            assertTrue("perm=$perm step=$step order y0<y1<y2", p0.second < p1.second && p1.second < p2.second)
          } else {
            assertTrue("perm=$perm step=$step order y0>y1>y2", p0.second > p1.second && p1.second > p2.second)
          }

          pts.forEach { (btn, px) ->
            fracs[btn] = layout.bounds.pxToFraction(px.first, px.second)
          }
        }
      }
    }

    // 2. Pushing all 3 buttons into the bottom-right corner wraps smoothly without overlap for all 6 permutations.
    for (perm in permutations) {
      val fracs = mutableMapOf<FloatingSessionButton, Pair<Float, Float>>()
      val startY = bounds.maxY - minSep * 2f
      fracs[perm[0]] = bounds.pxToFraction(bounds.maxX, startY)
      fracs[perm[1]] = bounds.pxToFraction(bounds.maxX, bounds.maxY - minSep)
      fracs[perm[2]] = bounds.pxToFraction(bounds.maxX, bounds.maxY)

      val anchor = perm[0]
      for (step in 1..25) {
        val targetY = (startY + step * 4f).coerceAtMost(bounds.maxY)
        fracs[anchor] = bounds.pxToFraction(bounds.maxX, targetY)
        val layout = resolveFloatingSessionLayoutPx(
          containerWidthPx = w,
          containerHeightPx = h,
          buttonSizePx = size,
          edgeMarginPx = margin,
          minGapPx = minGap,
          controlXFraction = fracs.getValue(FloatingSessionButton.CONTROL).first,
          controlYFraction = fracs.getValue(FloatingSessionButton.CONTROL).second,
          keyboardXFraction = fracs.getValue(FloatingSessionButton.KEYBOARD).first,
          keyboardYFraction = fracs.getValue(FloatingSessionButton.KEYBOARD).second,
          keyboardVisible = true,
          anchorButton = anchor,
          micXFraction = fracs.getValue(FloatingSessionButton.MICROPHONE).first,
          micYFraction = fracs.getValue(FloatingSessionButton.MICROPHONE).second,
          micVisible = true,
        )
        val pts = mapOf(
          FloatingSessionButton.CONTROL to layout.controlPx,
          FloatingSessionButton.KEYBOARD to layout.keyboardPx,
          FloatingSessionButton.MICROPHONE to layout.micPx,
        )
        val p0 = pts.getValue(perm[0])
        val p1 = pts.getValue(perm[1])
        val p2 = pts.getValue(perm[2])
        assertTrue("corner perm=$perm step=$step p0-p1", distance(p0, p1) >= minSep - 0.05f)
        assertTrue("corner perm=$perm step=$step p1-p2", distance(p1, p2) >= minSep - 0.05f)
        assertTrue("corner perm=$perm step=$step p0-p2", distance(p0, p2) >= minSep - 0.05f)
        pts.forEach { (btn, px) ->
          assertTrue(px.first in bounds.minX..bounds.maxX && px.second in bounds.minY..bounds.maxY)
          fracs[btn] = layout.bounds.pxToFraction(px.first, px.second)
        }
      }
    }

    // 3. All 3 buttons starting on identical coordinates (including compressed IME height) separate cleanly.
    val identicalThree = resolveFloatingSessionLayoutPx(
      containerWidthPx = w,
      containerHeightPx = 150f,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      controlXFraction = 1.0f,
      controlYFraction = 0.50f,
      keyboardXFraction = 1.0f,
      keyboardYFraction = 0.50f,
      keyboardVisible = true,
      anchorButton = FloatingSessionButton.CONTROL,
      micXFraction = 1.0f,
      micYFraction = 0.50f,
      micVisible = true,
    )
    assertTrue(distance(identicalThree.controlPx, identicalThree.keyboardPx) >= minSep - 0.05f)
    assertTrue(distance(identicalThree.controlPx, identicalThree.micPx) >= minSep - 0.05f)
    assertTrue(distance(identicalThree.keyboardPx, identicalThree.micPx) >= minSep - 0.05f)
  }

  @Test
  fun controlPanelAnchorsNearDraggedControlButtonPosition() {
    val w = 1200
    val h = 800
    val panW = 356
    val panH = 440
    val margin = 10

    assertEquals(
      (w - panW - margin) to margin,
      resolveAnchoredControlPanelOffsetPx(w, h, panW, panH, margin, 1.0f, 0.0f),
    )
    assertEquals(
      (w - panW - margin) to (h - panH - margin),
      resolveAnchoredControlPanelOffsetPx(w, h, panW, panH, margin, 1.0f, 1.0f),
    )
    assertEquals(
      margin to (h - panH - margin),
      resolveAnchoredControlPanelOffsetPx(w, h, panW, panH, margin, 0.0f, 1.0f),
    )
    val mid = resolveAnchoredControlPanelOffsetPx(w, h, panW, panH, margin, 1.0f, 0.75f)
    assertEquals(w - panW - margin, mid.first)
    assertTrue(mid.second in margin..(h - panH - margin))
    assertTrue(mid.second > margin + (h - panH - margin * 2) / 2)

    assertEquals(
      margin to margin,
      resolveAnchoredControlPanelOffsetPx(300, 320, 356, 440, margin, 1.0f, 1.0f),
    )

    val openZero = resolveControlPanelDockTransform(0f, closing = false)
    val openOvershoot = resolveControlPanelDockTransform(1.03f, closing = false)
    val openSettled = resolveControlPanelDockTransform(1.0f, closing = false)
    assertTrue(openZero.scaleX < 0.25f && openZero.scaleY < 0.20f)
    assertTrue(openOvershoot.scaleX > 1.0f && openOvershoot.scaleY > 1.0f && openOvershoot.alpha == 1.0f)
    assertEquals(1.0f, openSettled.scaleX, 0.001f)
    assertEquals(1.0f, openSettled.scaleY, 0.001f)
    assertEquals(1.0f, openSettled.alpha, 0.001f)

    val closeMid = resolveControlPanelDockTransform(0.5f, closing = true)
    val closeEnd = resolveControlPanelDockTransform(0f, closing = true)
    assertTrue(closeMid.scaleX < 1.0f && closeMid.alpha in 0.4f..0.8f)
    assertTrue(closeEnd.scaleX <= 0.2f && closeEnd.alpha == 0f)
  }

  @Test
  fun restrictedSettingsGuideShownOnlyWhenDisabledOnAndroid13Plus() {
    assertFalse(shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false, sdkInt = 32))
    assertFalse(shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = true, sdkInt = 33))
    assertFalse(shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = true, sdkInt = 35))
    assertTrue(shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false, sdkInt = 33))
    assertTrue(shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false, sdkInt = 36))
  }

  @Test
  fun touchpadMouseButtonsDefaultToBottomCenterAndSeparateOnCollision() {
    val w = 1080f
    val h = 2160f
    val size = 104f
    val margin = 16f
    val minGap = 20f
    val defaultGap = 28f
    val bottomOffset = 36f

    val defaultLayout = resolveTouchpadMouseButtonsLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      defaultGapPx = defaultGap,
      bottomOffsetPx = bottomOffset,
      leftXFraction = -1f,
      leftYFraction = -1f,
      rightXFraction = -1f,
      rightYFraction = -1f,
    )
    val expectedLeftX = (w - (size * 2f + defaultGap)) * 0.5f
    val expectedRightX = expectedLeftX + size + defaultGap
    val expectedTopY = defaultLayout.bounds.maxY - bottomOffset
    assertEquals(expectedLeftX, defaultLayout.leftPx.first, 0.05f)
    assertEquals(expectedRightX, defaultLayout.rightPx.first, 0.05f)
    assertEquals(expectedTopY, defaultLayout.leftPx.second, 0.05f)
    assertEquals(expectedTopY, defaultLayout.rightPx.second, 0.05f)

    // Dragging LEFT directly onto RIGHT keeps LEFT anchored and pushes RIGHT clear.
    val overlap = resolveTouchpadMouseButtonsLayoutPx(
      containerWidthPx = w,
      containerHeightPx = h,
      buttonSizePx = size,
      edgeMarginPx = margin,
      minGapPx = minGap,
      defaultGapPx = defaultGap,
      bottomOffsetPx = bottomOffset,
      leftXFraction = 0.50f,
      leftYFraction = 0.50f,
      rightXFraction = 0.50f,
      rightYFraction = 0.50f,
      anchorButton = TouchpadMouseButtonRouter.ButtonId.LEFT,
    )
    val sep = hypot(
      (overlap.rightPx.first - overlap.leftPx.first).toDouble(),
      (overlap.rightPx.second - overlap.leftPx.second).toDouble(),
    ).toFloat()
    assertTrue(sep >= size + minGap - 0.05f)
  }

  @Test
  fun touchpadGestureGuideCoversSingleTwoThreeAndFourFingerGroupsAndNativeTouchMode() {
    val groups = touchpadGestureGuideGroups(supportsWindowsNativePinch = true)
    assertEquals(listOf("单指操作", "双指操作", "三指操作", "四指操作"), groups.map { it.title })
    assertTrue(groups.all { group -> group.items.isNotEmpty() && group.items.all { it.action.isNotBlank() && it.detail.isNotBlank() } })
    assertEquals(3, groups[0].items.size)
    assertEquals(3, groups[1].items.size)
    assertTrue(groups[1].items.any { it.detail.contains("无极缩放") })
    assertEquals(4, groups[2].items.size)
    assertEquals(3, groups[3].items.size)
    assertTrue(groups[3].items.any { it.detail.contains("切换桌面") })

    val threeDragGroups = touchpadGestureGuideGroups(threeFingerDragEnabled = true)
    assertEquals(2, threeDragGroups[2].items.size)
    assertTrue(threeDragGroups[2].items.any { it.detail.contains("按住左键拖拽") })

    val macGroups = touchpadGestureGuideGroups(isMacOsHost = true)
    assertEquals(listOf("单指操作", "双指操作", "三指操作", "四指操作"), macGroups.map { it.title })
    assertEquals(4, macGroups[2].items.size)
    assertTrue(macGroups[2].items.none { it.detail.contains("Win", ignoreCase = true) })
    assertTrue(macGroups[3].items.none { it.detail.contains("Win", ignoreCase = true) })
    assertTrue(macGroups[2].items.any { it.detail.contains("Cmd + Tab") })

    val winNativeTouchGroups = touchpadGestureGuideGroups(
      isWindowsNativeTouchMode = true,
      windowsNativeTouchGesturesEnabled = true,
    )
    assertEquals(
      listOf(
        "单指操作",
        "双指操作",
        "三指系统手势",
        "四指系统手势",
      ),
      winNativeTouchGroups.map { it.title },
    )
    assertTrue(winNativeTouchGroups[1].items.any { it.detail.contains("IDEA") })
    assertTrue(winNativeTouchGroups[2].items.any { it.detail.contains("Alt + Tab") })
    assertTrue(winNativeTouchGroups[3].items.any { it.detail.contains("虚拟桌面") })

    val winNativeRawGroups = touchpadGestureGuideGroups(
      isWindowsNativeTouchMode = true,
      windowsNativeTouchGesturesEnabled = false,
    )
    assertEquals(3, winNativeRawGroups.size)
    assertEquals("多指原样透传", winNativeRawGroups[2].title)
  }

  @Test
  fun floatingBottomInsetClearsBothImeAndAccessoryBar() {
    assertEquals(48, resolveFloatingBottomInsetPx(baseBottomInsetPx = 48, imeBottomPx = 0, accessoryBarHeightPx = 0))
    // Before IME starts rising (reveal fraction == 0f), buttons must NOT jump upward by accessory bar height.
    val preImeReveal = resolveFloatingAccessoryBarRevealFraction(
      imeVisible = false,
      imeProgress = 0f,
      isImeOpening = false,
      isImeClosing = false,
      standaloneAccessoryFallbackVisible = false,
    )
    assertEquals(0f, preImeReveal, 0.001f)
    assertEquals(
      48,
      resolveFloatingBottomInsetPx(
        baseBottomInsetPx = 48,
        imeBottomPx = 0,
        accessoryBarHeightPx = 120,
        accessoryRevealFraction = preImeReveal,
      ),
    )
    // Mid-animation at 50% IME slide smoothly lifts buttons with ime + 50% accessory bar height.
    val midImeReveal = resolveFloatingAccessoryBarRevealFraction(
      imeVisible = true,
      imeProgress = 0.5f,
      isImeOpening = true,
      isImeClosing = false,
      standaloneAccessoryFallbackVisible = false,
    )
    assertEquals(460, resolveFloatingBottomInsetPx(baseBottomInsetPx = 48, imeBottomPx = 400, accessoryBarHeightPx = 120, accessoryRevealFraction = midImeReveal))
    assertEquals(920, resolveFloatingBottomInsetPx(baseBottomInsetPx = 48, imeBottomPx = 800, accessoryBarHeightPx = 120, accessoryRevealFraction = 1f))
    // Hardware/DeX standalone fallback still clears full accessory bar height cleanly.
    val fallbackReveal = resolveFloatingAccessoryBarRevealFraction(
      imeVisible = false,
      imeProgress = 0f,
      isImeOpening = false,
      isImeClosing = false,
      standaloneAccessoryFallbackVisible = true,
    )
    assertEquals(120, resolveFloatingBottomInsetPx(baseBottomInsetPx = 48, imeBottomPx = 0, accessoryBarHeightPx = 120, accessoryRevealFraction = fallbackReveal))
    assertEquals(
      820,
      resolveFloatingBottomInsetPx(
        baseBottomInsetPx = 48,
        imeBottomPx = 0,
        accessoryBarHeightPx = 0,
        accessoryRevealFraction = 0f,
        pcKeyboardBottomPx = 820,
      ),
    )
    assertEquals(0, resolveFloatingBottomInsetPx(baseBottomInsetPx = -10, imeBottomPx = -5, accessoryBarHeightPx = -20))
  }

  @Test
  fun floatingButtonOffsetSnapsDuringBoundsResizeAndSpringsOnCollision() {
    val idleBounds = computeFloatingButtonBoundsPx(
      containerWidthPx = 1080f,
      containerHeightPx = 2200f,
      buttonSizePx = 126f,
      edgeMarginPx = 24f,
    )
    val imeShrunkBounds = computeFloatingButtonBoundsPx(
      containerWidthPx = 1080f,
      containerHeightPx = 1320f,
      buttonSizePx = 126f,
      edgeMarginPx = 24f,
    )
    assertTrue(
      shouldSnapFloatingButtonOffset(
        isAnyButtonDragging = true,
        lastBounds = idleBounds,
        currentBounds = idleBounds,
      ),
    )
    assertTrue(
      shouldSnapFloatingButtonOffset(
        isAnyButtonDragging = false,
        lastBounds = idleBounds,
        currentBounds = imeShrunkBounds,
      ),
    )
    assertFalse(
      shouldSnapFloatingButtonOffset(
        isAnyButtonDragging = false,
        lastBounds = imeShrunkBounds,
        currentBounds = imeShrunkBounds,
      ),
    )
  }

  @Test
  fun liveStreamResolutionMismatchDetectsDriftedStreamEvenWhenProfileTargetsUnchanged() {
    val driftedSession = RdpSessionState.Connected(width = 1920, height = 1200, label = "串流 HEVC")
    assertTrue(hasLiveStreamResolutionMismatch(driftedSession, targetWidth = 2560, targetHeight = 1600))
    assertFalse(hasLiveStreamResolutionMismatch(driftedSession, targetWidth = 1920, targetHeight = 1200))
    assertFalse(hasLiveStreamResolutionMismatch(RdpSessionState.Idle, targetWidth = 2560, targetHeight = 1600))
    assertFalse(hasLiveStreamResolutionMismatch(RdpSessionState.Disconnected(), targetWidth = 2560, targetHeight = 1600))
    assertFalse(hasLiveStreamResolutionMismatch(RdpSessionState.Connecting(hostLabel = "test"), targetWidth = 2560, targetHeight = 1600))
    assertFalse(
      hasLiveStreamResolutionMismatch(
        RdpSessionState.Connected(width = 0, height = 0, label = "串流"),
        targetWidth = 2560,
        targetHeight = 1600,
      ),
    )
  }
}
