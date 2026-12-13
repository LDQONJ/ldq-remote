package com.ldq.rdp.input

import android.view.MotionEvent
import com.ldq.rdp.rdp.RdpMouseButton
import org.junit.Assert.assertEquals
import org.junit.Test

class PointerCaptureControllerTest {
  @Test
  fun clampsRelativeCursorMovementWithinDesktopBounds() {
    val controller = PointerCaptureController(desktopWidth = 2800, desktopHeight = 1752)

    controller.moveRelative(-5000f, -5000f)
    assertEquals(0, controller.cursorX)
    assertEquals(0, controller.cursorY)

    controller.moveRelative(9000f, 9000f)
    assertEquals(2799, controller.cursorX)
    assertEquals(1751, controller.cursorY)
  }

  @Test
  fun diffsMouseButtonTransitionsWithoutDuplicates() {
    val controller = PointerCaptureController(desktopWidth = 1920, desktopHeight = 1080)

    val pressLeft = controller.diffButtonChanges(MotionEvent.BUTTON_PRIMARY)
    assertEquals(listOf(RdpMouseButton.LEFT to true), pressLeft)

    // Repeated state mask yields empty diff
    assertEquals(emptyList<Pair<RdpMouseButton, Boolean>>(), controller.diffButtonChanges(MotionEvent.BUTTON_PRIMARY))

    val pressRightToo = controller.diffButtonChanges(MotionEvent.BUTTON_PRIMARY or MotionEvent.BUTTON_SECONDARY)
    assertEquals(listOf(RdpMouseButton.RIGHT to true), pressRightToo)

    val releaseBoth = controller.diffButtonChanges(0)
    assertEquals(
      listOf(RdpMouseButton.LEFT to false, RdpMouseButton.RIGHT to false),
      releaseBoth,
    )
  }

  @Test
  fun proportionallyPreservesCenteredCursorAcrossPortraitAndLandscapeResizes() {
    val controller = PointerCaptureController(desktopWidth = 2800, desktopHeight = 1752)
    assertEquals(1400, controller.cursorX)
    assertEquals(876, controller.cursorY)

    // Shrinking to portrait 986x1752 must keep pointer centered (~493) instead of pinning to right bezel 985.
    controller.updateDesktopSize(986, 1752)
    assertEquals(493, controller.cursorX)
    assertEquals(876, controller.cursorY)

    // Expanding back to 2800x1752 restores centered pointer cleanly.
    controller.updateDesktopSize(2800, 1752)
    assertEquals(1400, controller.cursorX)
    assertEquals(876, controller.cursorY)
  }

  @Test
  fun recaptureClickResetsCursorOriginInsteadOfSnappingBackToPreReleasePosition() {
    val controller = PointerCaptureController(desktopWidth = 1920, desktopHeight = 1080)
    // Prior captured movement moved cursor far from target area
    controller.moveRelative(-600f, -300f)
    val preReleaseX = controller.cursorX
    val preReleaseY = controller.cursorY

    // User presses Ctrl+Alt, moves Android cursor, then clicks at 75% x 75% on canvas to recapture
    val (recaptureX, recaptureY) = controller.moveAbsolute(1500f, 750f, viewWidth = 2000, viewHeight = 1000)
    assertEquals((1500f / 2000f * 1919).toInt().let { kotlin.math.round((1500f / 2000f * 1919).toDouble()).toInt() }, recaptureX)
    assertEquals(kotlin.math.round((750f / 1000f * 1079).toDouble()).toInt(), recaptureY)

    // Subsequent relative motion continues from the newly clicked point, never snapping back to pre-release coords
    val (nextX, nextY) = controller.moveRelative(12f, -8f)
    assertEquals(recaptureX + 12, nextX)
    assertEquals(recaptureY - 8, nextY)
    org.junit.Assert.assertNotEquals(preReleaseX, nextX)
    org.junit.Assert.assertNotEquals(preReleaseY, nextY)
  }

  @Test
  fun separatesPhysicalMouseSensitivityFromTouchpadSensitivity() {
    val controller = PointerCaptureController(
      desktopWidth = 1920,
      desktopHeight = 1080,
      sensitivity = 0.5f,
      touchpadSensitivity = 2.0f,
    )
    val startX = controller.cursorX
    val startY = controller.cursorY

    val (afterPhysicalX, afterPhysicalY) = controller.moveRelative(20f, 10f)
    assertEquals(startX + 10, afterPhysicalX)
    assertEquals(startY + 5, afterPhysicalY)

    val (afterTouchpadX, afterTouchpadY) = controller.moveTouchpadRelative(20f, 10f)
    assertEquals(afterPhysicalX + 40, afterTouchpadX)
    assertEquals(afterPhysicalY + 20, afterTouchpadY)
  }
}
