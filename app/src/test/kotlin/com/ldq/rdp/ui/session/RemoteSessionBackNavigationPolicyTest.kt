package com.ldq.rdp.ui.session

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RemoteSessionBackNavigationPolicyTest {
  @Test
  fun firstBackShowsHintWhileSecondBackWithinWindowEntersFloatingHome() {
    val first = resolveRemoteSessionBackDecision(
      toolbarExpanded = false,
      keyboardOrImeVisible = false,
      nowElapsedMs = 10_000L,
      lastBackPressElapsedMs = 0L,
      hasConfirmWindowOpen = false,
      isSessionEndedOrError = false,
    )
    assertEquals(RemoteSessionBackDecision.SHOW_BACK_TO_HOME_HINT, first)

    val second = resolveRemoteSessionBackDecision(
      toolbarExpanded = false,
      keyboardOrImeVisible = false,
      nowElapsedMs = 11_500L,
      lastBackPressElapsedMs = 10_000L,
      hasConfirmWindowOpen = true,
      isSessionEndedOrError = false,
    )
    assertEquals(RemoteSessionBackDecision.ENTER_FLOATING_AND_GO_HOME, second)
  }

  @Test
  fun expiredWindowResetsBackToHintInsteadOfJumpingHome() {
    val decision = resolveRemoteSessionBackDecision(
      toolbarExpanded = false,
      keyboardOrImeVisible = false,
      nowElapsedMs = 15_000L,
      lastBackPressElapsedMs = 10_000L,
      hasConfirmWindowOpen = true,
      isSessionEndedOrError = false,
    )
    assertEquals(RemoteSessionBackDecision.SHOW_BACK_TO_HOME_HINT, decision)
  }

  @Test
  fun endedOrErroredSessionDisconnectsAndReturnsHomeOnSecondBack() {
    val decision = resolveRemoteSessionBackDecision(
      toolbarExpanded = false,
      keyboardOrImeVisible = false,
      nowElapsedMs = 10_900L,
      lastBackPressElapsedMs = 10_000L,
      hasConfirmWindowOpen = true,
      isSessionEndedOrError = true,
    )
    assertEquals(RemoteSessionBackDecision.DISCONNECT_ENDED_SESSION_AND_GO_HOME, decision)
  }

  @Test
  fun openToolbarOrKeyboardTakesPrecedenceOverBackHint() {
    assertEquals(
      RemoteSessionBackDecision.CLOSE_TOOLBAR,
      resolveRemoteSessionBackDecision(
        toolbarExpanded = true,
        keyboardOrImeVisible = true,
        nowElapsedMs = 11_000L,
        lastBackPressElapsedMs = 10_000L,
        hasConfirmWindowOpen = true,
        isSessionEndedOrError = false,
      ),
    )
    assertEquals(
      RemoteSessionBackDecision.HIDE_KEYBOARD,
      resolveRemoteSessionBackDecision(
        toolbarExpanded = false,
        keyboardOrImeVisible = true,
        nowElapsedMs = 11_000L,
        lastBackPressElapsedMs = 10_000L,
        hasConfirmWindowOpen = true,
        isSessionEndedOrError = false,
      ),
    )
  }

  @Test
  fun onNewIntentRestoresExistingSessionWithoutRecreateAndSwitchesNewTarget() {
    assertFalse(
      shouldRecreateSessionOnNewIntent(
        resumeActive = true,
        extendRequested = false,
        currentIsExtend = false,
        requestedProfileId = null,
        currentProfileId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
    assertFalse(
      shouldRecreateSessionOnNewIntent(
        resumeActive = true,
        extendRequested = false,
        currentIsExtend = true,
        requestedProfileId = null,
        currentProfileId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
    assertTrue(
      shouldRecreateSessionOnNewIntent(
        resumeActive = false,
        extendRequested = false,
        currentIsExtend = false,
        requestedProfileId = "pc-2",
        currentProfileId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
    assertTrue(
      shouldRecreateSessionOnNewIntent(
        resumeActive = false,
        extendRequested = false,
        currentIsExtend = false,
        requestedProfileId = "pc-1",
        currentProfileId = "pc-1",
        sessionEndedOrError = true,
      ),
    )
    assertTrue(
      shouldRecreateSessionOnNewIntent(
        resumeActive = false,
        extendRequested = true,
        currentIsExtend = false,
        requestedProfileId = "pc-1",
        currentProfileId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
    assertTrue(
      shouldRecreateSessionOnNewIntent(
        resumeActive = true,
        extendRequested = false,
        currentIsExtend = false,
        requestedProfileId = null,
        currentProfileId = "pc-1",
        requestedSessionId = "pc-2",
        currentSessionId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
    assertFalse(
      shouldRecreateSessionOnNewIntent(
        resumeActive = true,
        extendRequested = false,
        currentIsExtend = false,
        requestedProfileId = null,
        currentProfileId = "pc-1",
        requestedSessionId = "pc-1",
        currentSessionId = "pc-1",
        sessionEndedOrError = false,
      ),
    )
  }

  @Test
  fun canSwitchSessionInPlaceAllowsNormalSessionSwapsAndDefersExtendModeTransitions() {
    assertTrue(canSwitchSessionInPlaceOnNewIntent(extendRequested = false, currentIsExtend = false))
    assertFalse(canSwitchSessionInPlaceOnNewIntent(extendRequested = true, currentIsExtend = false))
    assertFalse(canSwitchSessionInPlaceOnNewIntent(extendRequested = false, currentIsExtend = true))
    assertFalse(canSwitchSessionInPlaceOnNewIntent(extendRequested = true, currentIsExtend = true))
  }

  @Test
  fun compactTransitionSnapshotPreservesAspectAndClampsLongEdge() {
    assertEquals(1600 to 1001, computeCompactTransitionSnapshotSize(2800, 1752, maxEdgePx = 1600))
    assertEquals(1280 to 720, computeCompactTransitionSnapshotSize(1920, 1080, maxEdgePx = 1280))
    assertEquals(1280 to 576, computeCompactTransitionSnapshotSize(2400, 1080, maxEdgePx = 1280))
    assertEquals(480 to 270, computeCompactTransitionSnapshotSize(1920, 1080, maxEdgePx = 480))
    assertEquals(270 to 480, computeCompactTransitionSnapshotSize(1080, 1920, maxEdgePx = 480))
    assertEquals(320 to 180, computeCompactTransitionSnapshotSize(320, 180, maxEdgePx = 480))
    assertEquals(1 to 1, computeCompactTransitionSnapshotSize(0, -10, maxEdgePx = 10))
  }

  @Test
  fun textureSnapshotCropRectStripsDecoderPaddingAndRejectsRotatedMatrices() {
    val identityFlipped = FloatArray(16).apply {
      this[0] = 1f
      this[5] = -1f
      this[10] = 1f
      this[13] = 1f
      this[15] = 1f
    }
    assertNull(computeTextureSnapshotActiveCropRect(1600, 1001, identityFlipped))

    val qualcommPadded = FloatArray(16).apply {
      this[0] = 2800f / 2816f
      this[5] = -1752f / 1760f
      this[10] = 1f
      this[12] = 0f
      this[13] = 1752f / 1760f
      this[15] = 1f
    }
    assertArrayEquals(
      intArrayOf(0, 0, 1591, 996),
      computeTextureSnapshotActiveCropRect(1600, 1001, qualcommPadded),
    )

    val centeredInsetCrop = FloatArray(16).apply {
      this[0] = 0.90f
      this[5] = -0.90f
      this[10] = 1f
      this[12] = 0.05f
      this[13] = 0.95f
      this[15] = 1f
    }
    assertArrayEquals(
      intArrayOf(50, 50, 900, 900),
      computeTextureSnapshotActiveCropRect(1000, 1000, centeredInsetCrop),
    )

    val rotated = FloatArray(16).apply {
      this[1] = 1f
      this[4] = -1f
      this[10] = 1f
      this[15] = 1f
    }
    assertNull(computeTextureSnapshotActiveCropRect(1600, 1001, rotated))
  }

  @Test
  fun fittedViewportSizeMatchesComposeAspectConstraint() {
    assertEquals(2301 to 1440, computeFittedViewportSizePx(2304, 1440, 2800, 1752))
    assertEquals(2304 to 1296, computeFittedViewportSizePx(2304, 1440, 1920, 1080))
  }

  @Test
  fun blackPaddingEdgeDetectorTrimsCodecBorderAndProtectsPureBlackFrames() {
    assertEquals(
      1591 to 996,
      detectRightBottomBlackPaddingCropSize(1600, 1001) { x, y ->
        if (x < 1591 && y < 996) 14 else 0
      },
    )
    assertNull(
      detectRightBottomBlackPaddingCropSize(1600, 1001) { _, _ -> 14 },
    )
    assertNull(
      detectRightBottomBlackPaddingCropSize(1600, 1001) { _, _ -> 0 },
    )
    assertEquals(
      1920 to 1080,
      detectRightBottomBlackPaddingCropSize(1920, 1088) { _, y ->
        if (y < 1080) 20 else 0
      },
    )
  }

  @Test
  fun decoderPaddingDetectorAcceptsBlackConstantAndEdgeReplicatedBandsAndRejectsLiveContent() {
    fun rgb(r: Int, g: Int, b: Int): Int =
      (0xFF shl 24) or ((r and 0xFF) shl 16) or ((g and 0xFF) shl 8) or (b and 0xFF)

    // 1. Pure black and limited-range BT.709 black padding (NVENC / x264).
    assertTrue(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1600, 996) { x, y ->
        if (y < 996) rgb((x * 3) % 255, (y * 5) % 255, 180) else rgb(16, 16, 16)
      },
    )

    // 2. Constant non-black fill (e.g. uninitialized YUV 0,0,0 -> green).
    assertTrue(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1600, 996) { x, y ->
        if (y < 996) rgb((x * 7) % 255, 120, 200) else rgb(0, 135, 0)
      },
    )

    // 3. Edge-replicated HEVC CTU padding (macOS VideoToolbox 2800x1752 -> 2800x1760)
    // with bright varying wallpaper across X and tiny lossy compression jitter along Y.
    assertTrue(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1600, 996) { x, y ->
        if (y < 996) {
          rgb((x / 8) % 255, (y * 3) % 255, 140)
        } else {
          val baseR = 24 + (x * 130) / 1600
          val baseG = 72 + (x * 90) / 1600
          val baseB = 95 + (x * 60) / 1600
          val jitter = (y - 996)
          rgb(baseR + jitter, baseG - jitter, baseB)
        }
      },
    )

    // 4. Both right and bottom edge-replicated padding (e.g. 2800x1752 in 2816x1760).
    assertTrue(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1591, 996) { x, y ->
        val sx = x.coerceAtMost(1590)
        val sy = y.coerceAtMost(995)
        rgb((sx * 5) % 240, (sy * 7) % 240, 120)
      },
    )

    // 5. Already-cropped live desktop (e.g. macOS Dock glass edge + dark shadow + wallpaper
    // varying sharply across rows 996..1000) must be rejected to prevent double-cropping.
    assertFalse(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1600, 996) { x, y ->
        when (y) {
          996 -> rgb(140, 180, 175)
          997 -> rgb(160, 190, 185)
          998 -> rgb(35, 55, 60)
          999 -> rgb(50, 95, 110)
          1000 -> rgb(22, 70, 92)
          else -> rgb((x * 3) % 255, 120, 200)
        }
      },
    )

    // 6. No excluded band returns false.
    assertFalse(
      isOuterExcludedBandDecoderPadding(1600, 1001, 0, 0, 1600, 1001) { _, _ -> rgb(0, 0, 0) },
    )
  }
}
