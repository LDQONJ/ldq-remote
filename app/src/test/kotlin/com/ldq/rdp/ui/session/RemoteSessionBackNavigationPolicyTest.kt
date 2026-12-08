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
}
