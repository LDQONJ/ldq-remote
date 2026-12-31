package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MultiSessionCoordinatorTest {

  @Test
  fun computePreferredAnchorPositionReusesPreviousMiniWindowSlotAndClamps() {
    // Exact same-size swap keeps pixel-identical coordinates instead of jumping across screen.
    val prevTopRight = FloatingWindowGeometry.WindowBounds(1900, 96, 876, 548)
    val (sameX, sameY) = FloatingWindowGeometry.computePreferredAnchorPosition(
      preferredBounds = prevTopRight,
      fallbackDefaultX = 1900,
      fallbackDefaultY = 96,
      winWidth = 876,
      winHeight = 548,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
    )
    assertEquals(1900, sameX)
    assertEquals(96, sameY)

    // Different-size swap centers on previous window and clamps safely inside insets/margins.
    val prevLarge = FloatingWindowGeometry.WindowBounds(1800, 60, 976, 610)
    val (clampedX, clampedY) = FloatingWindowGeometry.computePreferredAnchorPosition(
      preferredBounds = prevLarge,
      fallbackDefaultX = 1900,
      fallbackDefaultY = 96,
      winWidth = 1100,
      winHeight = 680,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
    )
    assertTrue(clampedX >= 24 && clampedX + 1100 <= 2800 - 24)
    assertTrue(clampedY >= 48 && clampedY + 680 <= 1752 - 48)

    // Null anchor falls back to clamped default position.
    val (fallbackX, fallbackY) = FloatingWindowGeometry.computePreferredAnchorPosition(
      preferredBounds = null,
      fallbackDefaultX = 1900,
      fallbackDefaultY = 96,
      winWidth = 876,
      winHeight = 548,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
    )
    assertEquals(1900, fallbackX)
    assertEquals(96, fallbackY)
  }

  @Test
  fun computeStaggeredFloatingPositionKeepsDefaultWhenUnoccupied() {
    val occupied = emptyList<FloatingWindowGeometry.WindowBounds>()
    val (x, y) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = 1800,
      defaultY = 200,
      winWidth = 600,
      winHeight = 900,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
      density = 2.0f,
      occupiedBounds = occupied,
    )
    assertEquals(1800, x)
    assertEquals(200, y)
  }

  @Test
  fun computeStaggeredFloatingPositionAvoidsOverlapAcrossMultipleWindows() {
    val first = FloatingWindowGeometry.WindowBounds(1800, 200, 600, 900)
    val (secondX, secondY) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = 1800,
      defaultY = 200,
      winWidth = 600,
      winHeight = 900,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
      density = 2.0f,
      occupiedBounds = listOf(first),
    )
    assertTrue(secondX != 1800 || secondY != 200)
    val second = FloatingWindowGeometry.WindowBounds(secondX, secondY, 600, 900)
    val overlap12 = overlapFraction(first, second)
    assertTrue("Expected low overlap for 2nd window, was $overlap12", overlap12 <= 0.35f)

    val (thirdX, thirdY) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = 1800,
      defaultY = 200,
      winWidth = 600,
      winHeight = 900,
      screenWidthPx = 2800,
      screenHeightPx = 1752,
      topInsetPx = 48,
      bottomInsetPx = 48,
      marginPx = 24,
      density = 2.0f,
      occupiedBounds = listOf(first, second),
    )
    assertNotEquals(first.x to first.y, thirdX to thirdY)
    assertNotEquals(second.x to second.y, thirdX to thirdY)
    assertTrue(thirdX >= 24 && thirdX + 600 <= 2800 - 24)
    assertTrue(thirdY >= 72 && thirdY + 900 <= 1752 - 72)
  }

  @Test
  fun computeStaggeredFloatingPositionClampsWithinCompactDisplayBounds() {
    val first = FloatingWindowGeometry.WindowBounds(20, 60, 500, 600)
    val (x, y) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = 20,
      defaultY = 60,
      winWidth = 500,
      winHeight = 600,
      screenWidthPx = 800,
      screenHeightPx = 900,
      topInsetPx = 40,
      bottomInsetPx = 40,
      marginPx = 20,
      density = 2.0f,
      occupiedBounds = listOf(first),
    )
    assertTrue("Expected x=$x in [20, 280]", x >= 20 && x + 500 <= 780)
    assertTrue("Expected y=$y in [40, 260]", y >= 40 && y + 600 <= 860)
  }

  @Test
  fun resolveEffectiveSessionMuteEnforcesForcedPlaybackForRdpAndFocusMuteForDirectStream() {
    // RDP must never mute (locked to forced playback even when manualMuted or unfocused).
    assertFalse(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.RDP,
        manualMuted = true,
        muteWhenUnfocused = true,
        isFocused = false,
      ),
    )
    assertFalse(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.RDP,
        manualMuted = false,
        muteWhenUnfocused = true,
        isFocused = false,
      ),
    )

    // DirectStream respects manual mute regardless of focus.
    assertTrue(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.DIRECT_STREAM,
        manualMuted = true,
        muteWhenUnfocused = false,
        isFocused = true,
      ),
    )
    // DirectStream mutes when unfocused and muteWhenUnfocused=true.
    assertTrue(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.DIRECT_STREAM,
        manualMuted = false,
        muteWhenUnfocused = true,
        isFocused = false,
      ),
    )
    // DirectStream plays when unfocused if muteWhenUnfocused=false and not manually muted.
    assertFalse(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.DIRECT_STREAM,
        manualMuted = false,
        muteWhenUnfocused = false,
        isFocused = false,
      ),
    )
    // Focused DirectStream plays unless manually muted.
    assertFalse(
      FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = SessionProtocol.DIRECT_STREAM,
        manualMuted = false,
        muteWhenUnfocused = true,
        isFocused = true,
      ),
    )
  }

  @Test
  fun requiresOverlayPermissionOnlyWhenConcurrentSessionExistsAndPermissionMissing() {
    assertFalse(FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(0, false))
    assertFalse(FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(0, true))
    assertTrue(FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(1, false))
    assertFalse(FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(1, true))
    assertTrue(FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(2, false))
  }

  @Test
  fun connectionProfileSupportsPerWindowMuteMatchesProtocolAndDefaultsMuteWhenUnfocused() {
    val streamProfile = ConnectionProfile(
      name = "Stream Host",
      host = "10.0.0.1",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
    )
    val rdpProfile = ConnectionProfile(
      name = "RDP Host",
      host = "10.0.0.2",
      sessionProtocol = SessionProtocol.RDP,
    )
    assertTrue(streamProfile.muteWhenUnfocused)
    assertTrue(streamProfile.supportsPerWindowMute)
    assertFalse(rdpProfile.supportsPerWindowMute)
  }

  private fun overlapFraction(
    a: FloatingWindowGeometry.WindowBounds,
    b: FloatingWindowGeometry.WindowBounds,
  ): Float {
    val iw = (minOf(a.x + a.width, b.x + b.width) - maxOf(a.x, b.x)).coerceAtLeast(0)
    val ih = (minOf(a.y + a.height, b.y + b.height) - maxOf(a.y, b.y)).coerceAtLeast(0)
    val inter = iw.toLong() * ih.toLong()
    val minArea = minOf(a.width.toLong() * a.height.toLong(), b.width.toLong() * b.height.toLong())
    if (minArea <= 0L) return 0f
    return inter.toFloat() / minArea.toFloat()
  }
}
