package com.ldq.rdp.input

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.rdp.DirectStreamProtocol
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.PI

class WindowsNativeStylusControllerTest {

  @Test
  fun protocolEncodeParseRoundTripPreservesSignedTiltAndFlags() {
    val input = DirectStreamProtocol.PenInputEvent(
      phase = DirectStreamProtocol.PEN_PHASE_MOVE,
      flags = DirectStreamProtocol.PEN_FLAG_BARREL or
        DirectStreamProtocol.PEN_FLAG_HAS_PRESSURE or
        DirectStreamProtocol.PEN_FLAG_HAS_TILT,
      x = 1234,
      y = 987,
      pressure = 768,
      tiltX = -42,
      tiltY = 37,
      rotation = 275,
      eventTimeMs = 0x12345678L,
    )
    val bytes = DirectStreamProtocol.encodePenInput(input)
    assertEquals(16, bytes.size)
    val decoded = DirectStreamProtocol.parsePenInput(bytes)
    assertEquals(input, decoded)

    // Legacy 12-byte payload without timestamp still decodes cleanly with eventTimeMs = 0.
    val legacyDecoded = DirectStreamProtocol.parsePenInput(bytes.copyOf(12))
    assertEquals(input.copy(eventTimeMs = 0L), legacyDecoded)
  }

  @Test
  fun tiltMathMapsAndroidSphericalAxesToWin32PlanarDegrees() {
    assertEquals(0 to 0, WindowsNativeStylusController.convertTiltToWin32Degrees(0f, 0f))

    val tilt45 = (PI / 4.0).toFloat()
    // Tip pointing up (orientation = 0) -> top of pen leans toward user (+Y).
    val (txUp, tyUp) = WindowsNativeStylusController.convertTiltToWin32Degrees(tilt45, 0f)
    assertEquals(0, txUp)
    assertEquals(45, tyUp)

    // Tip pointing left (orientation = -PI/2) -> top of pen leans right (+X).
    val (txLeft, tyLeft) = WindowsNativeStylusController.convertTiltToWin32Degrees(tilt45, (-PI / 2.0).toFloat())
    assertEquals(45, txLeft)
    assertEquals(0, tyLeft)

    // Tip pointing right (orientation = +PI/2) -> top of pen leans left (-X).
    val (txRight, tyRight) = WindowsNativeStylusController.convertTiltToWin32Degrees(tilt45, (PI / 2.0).toFloat())
    assertEquals(-45, txRight)
    assertEquals(0, tyRight)

    // Tip pointing down (orientation = PI) -> top of pen leans toward screen top (-Y).
    val (txDown, tyDown) = WindowsNativeStylusController.convertTiltToWin32Degrees(tilt45, PI.toFloat())
    assertEquals(0, txDown)
    assertEquals(-45, tyDown)
  }

  @Test
  fun pressureConversionClampsContactMinimumToOne() {
    assertEquals(0, WindowsNativeStylusController.convertPressureToWin32(0.8f, inContact = false))
    assertEquals(1, WindowsNativeStylusController.convertPressureToWin32(0f, inContact = true))
    assertEquals(512, WindowsNativeStylusController.convertPressureToWin32(0.5f, inContact = true))
    assertEquals(1024, WindowsNativeStylusController.convertPressureToWin32(1.4f, inContact = true))
    assertEquals(512, WindowsNativeStylusController.convertPressureToWin32(Float.NaN, inContact = true))
  }

  @Test
  fun hoverStrokeAndPalmRejectionLifecycle() {
    val ctrl = WindowsNativeStylusController(enabled = true, sideButtonAsEraser = false, palmRejectionCooldownMs = 300L)

    // Initially finger touch is allowed.
    assertFalse(ctrl.shouldRejectFingerTouch(1000L))

    // Hover enter emits PEN_PHASE_HOVER and activates palm rejection.
    val h1 = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.HOVER_ENTER,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 500f,
        yPx = 250f,
        tiltRad = (PI / 6.0).toFloat(),
        orientationRad = 0f,
        barrelPressed = true,
        eventTimeMs = 1000L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNotNull(h1)
    assertEquals(DirectStreamProtocol.PEN_PHASE_HOVER, h1!!.phase)
    assertEquals(1000, h1.x)
    assertEquals(500, h1.y)
    assertEquals(0, h1.pressure)
    assertTrue((h1.flags and DirectStreamProtocol.PEN_FLAG_BARREL) != 0)
    assertTrue((h1.flags and DirectStreamProtocol.PEN_FLAG_HAS_TILT) != 0)
    assertEquals(30, h1.tiltY)
    assertTrue(ctrl.shouldRejectFingerTouch(1010L))

    // Identical hover frame is deduplicated.
    val dup = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.HOVER_MOVE,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 500f,
        yPx = 250f,
        tiltRad = (PI / 6.0).toFloat(),
        orientationRad = 0f,
        barrelPressed = true,
        eventTimeMs = 1016L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNull(dup)

    // Pen down starts contact with pressure.
    val down = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.DOWN,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 500f,
        yPx = 250f,
        pressure = 0.25f,
        eventTimeMs = 1030L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNotNull(down)
    assertEquals(DirectStreamProtocol.PEN_PHASE_DOWN, down!!.phase)
    assertEquals(256, down.pressure)
    assertTrue((down.flags and DirectStreamProtocol.PEN_FLAG_HAS_PRESSURE) != 0)
    assertTrue(ctrl.isInContact())

    // Hover exit while in contact must be ignored so interleaved Android ACTION_HOVER_EXIT
    // cannot abort an active stroke or swallow subsequent MOVE/UP samples.
    val spuriousHoverExit = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.HOVER_EXIT,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 500f,
        yPx = 250f,
        eventTimeMs = 1035L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNull(spuriousHoverExit)
    assertTrue(ctrl.isInContact())

    // Pen move updates position and pressure.
    val mv = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.MOVE,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 600f,
        yPx = 300f,
        pressure = 0.75f,
        eventTimeMs = 1046L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNotNull(mv)
    assertEquals(DirectStreamProtocol.PEN_PHASE_MOVE, mv!!.phase)
    assertEquals(1200, mv.x)
    assertEquals(600, mv.y)
    assertEquals(768, mv.pressure)

    // Pen up returns to hover and preserves last contact coordinates.
    val up = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.UP,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 650f,
        yPx = 350f,
        eventTimeMs = 1060L,
      ),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNotNull(up)
    assertEquals(DirectStreamProtocol.PEN_PHASE_UP, up!!.phase)
    assertEquals(1200, up.x)
    assertEquals(600, up.y)
    assertFalse(ctrl.isInContact())
    assertTrue(ctrl.isStylusActive())
    assertTrue(ctrl.shouldRejectFingerTouch(1100L))

    // Hover exit departs cleanly; palm rejection remains active during cooldown then releases.
    val exit = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.HOVER_EXIT,
      sample = WindowsNativeStylusController.StylusSample(xPx = 650f, yPx = 350f, eventTimeMs = 1200L),
      viewW = 1000,
      viewH = 500,
      desktopW = 2000,
      desktopH = 1000,
    )
    assertNotNull(exit)
    assertEquals(DirectStreamProtocol.PEN_PHASE_HOVER_EXIT, exit!!.phase)
    assertFalse(ctrl.isStylusActive())
    assertTrue(ctrl.shouldRejectFingerTouch(1499L))
    assertFalse(ctrl.shouldRejectFingerTouch(1500L))
  }

  @Test
  fun moveSuppressesDuplicatesAndThinsSlowHistoricalMicroSteps() {
    val ctrl = WindowsNativeStylusController(enabled = true)
    val down = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.DOWN,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 200f,
        yPx = 200f,
        pressure = 0.4f,
        eventTimeMs = 1000L,
      ),
      viewW = 1000,
      viewH = 1000,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(down)
    assertEquals(1000L, down!!.eventTimeMs)

    // Identical coordinate duplicate immediately after DOWN is dropped even if pressure changed.
    assertNull(
      ctrl.onStylusEvent(
        action = WindowsNativeStylusController.StylusAction.MOVE,
        sample = WindowsNativeStylusController.StylusSample(
          xPx = 200f,
          yPx = 200f,
          pressure = 0.70f,
          eventTimeMs = 1008L,
        ),
        viewW = 1000,
        viewH = 1000,
        desktopW = 1000,
        desktopH = 1000,
      ),
    )

    // Sub-3px non-historical step faster than 16ms is held to avoid integer stair-step wobble.
    assertNull(
      ctrl.onStylusEvent(
        action = WindowsNativeStylusController.StylusAction.MOVE,
        sample = WindowsNativeStylusController.StylusSample(
          xPx = 202f,
          yPx = 200f,
          pressure = 0.41f,
          eventTimeMs = 1008L,
          isHistorical = false,
        ),
        viewW = 1000,
        viewH = 1000,
        desktopW = 1000,
        desktopH = 1000,
      ),
    )

    // Moderate historical sub-sample (< 20px) is skipped to avoid 0ms burst jitter.
    assertNull(
      ctrl.onStylusEvent(
        action = WindowsNativeStylusController.StylusAction.MOVE,
        sample = WindowsNativeStylusController.StylusSample(
          xPx = 210f,
          yPx = 204f,
          pressure = 0.45f,
          eventTimeMs = 1008L,
          isHistorical = true,
        ),
        viewW = 1000,
        viewH = 1000,
        desktopW = 1000,
        desktopH = 1000,
      ),
    )

    // Very fast historical flick (>= 20px and >= 6ms) is preserved so rapid loops remain round.
    val fastHist = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.MOVE,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 222f,
        yPx = 204f,
        pressure = 0.45f,
        eventTimeMs = 1008L,
        isHistorical = true,
      ),
      viewW = 1000,
      viewH = 1000,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(fastHist)
    assertEquals(222, fastHist!!.x)
    assertEquals(1008L, fastHist.eventTimeMs)

    // Current frame sample at 8ms interval with >= 3px movement emits immediately at 120Hz.
    val cur = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.MOVE,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 226f,
        yPx = 208f,
        pressure = 0.46f,
        eventTimeMs = 1016L,
        isHistorical = false,
      ),
      viewW = 1000,
      viewH = 1000,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(cur)
    assertEquals(226, cur!!.x)
    assertEquals(1016L, cur.eventTimeMs)

    // Slow 1px detailed movement still emits cleanly once >= 16ms (60Hz) has elapsed.
    val slowDetail = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.MOVE,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 227f,
        yPx = 208f,
        pressure = 0.46f,
        eventTimeMs = 1032L,
        isHistorical = false,
      ),
      viewW = 1000,
      viewH = 1000,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(slowDetail)
    assertEquals(227, slowDetail!!.x)
  }

  @Test
  fun sideButtonAsEraserModeAndConfigDisableCancel() {
    val ctrl = WindowsNativeStylusController(enabled = true, sideButtonAsEraser = true)

    val down = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.DOWN,
      sample = WindowsNativeStylusController.StylusSample(
        xPx = 100f,
        yPx = 100f,
        pressure = 0.5f,
        barrelPressed = true,
        eventTimeMs = 500L,
      ),
      viewW = 1000,
      viewH = 1000,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(down)
    assertEquals(0, down!!.flags and DirectStreamProtocol.PEN_FLAG_BARREL)
    assertTrue((down.flags and DirectStreamProtocol.PEN_FLAG_INVERTED) != 0)
    assertTrue((down.flags and DirectStreamProtocol.PEN_FLAG_ERASER) != 0)

    // Disabling stylus mid-stroke emits a clean CANCEL event.
    val cancel = ctrl.updateConfig(enabled = false, sideButtonAsEraser = true)
    assertNotNull(cancel)
    assertEquals(DirectStreamProtocol.PEN_PHASE_CANCEL, cancel!!.phase)
    assertFalse(ctrl.shouldRejectFingerTouch(505L))
  }

  @Test
  fun outOfBoundsHoverExitsAndOutOfBoundsDownIgnored() {
    val ctrl = WindowsNativeStylusController(enabled = true)
    assertNotNull(
      ctrl.onStylusEvent(
        action = WindowsNativeStylusController.StylusAction.HOVER_ENTER,
        sample = WindowsNativeStylusController.StylusSample(xPx = 100f, yPx = 100f, eventTimeMs = 100L),
        viewW = 500,
        viewH = 500,
        desktopW = 1000,
        desktopH = 1000,
      ),
    )
    val exit = ctrl.onStylusEvent(
      action = WindowsNativeStylusController.StylusAction.HOVER_MOVE,
      sample = WindowsNativeStylusController.StylusSample(xPx = -5f, yPx = 100f, eventTimeMs = 120L),
      viewW = 500,
      viewH = 500,
      desktopW = 1000,
      desktopH = 1000,
    )
    assertNotNull(exit)
    assertEquals(DirectStreamProtocol.PEN_PHASE_HOVER_EXIT, exit!!.phase)

    assertNull(
      ctrl.onStylusEvent(
        action = WindowsNativeStylusController.StylusAction.DOWN,
        sample = WindowsNativeStylusController.StylusSample(xPx = 520f, yPx = 100f, eventTimeMs = 140L),
        viewW = 500,
        viewH = 500,
        desktopW = 1000,
        desktopH = 1000,
      ),
    )
  }

  @Test
  fun profileDefaultsEnableWindowsNativeStylusOnlyForWindowsDirectStream() {
    val winStream = ConnectionProfile(
      name = "Win",
      host = "1.2.3.4",
      hostOs = "windows",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
    )
    assertTrue(winStream.windowsNativeStylus)
    assertFalse(winStream.stylusSideButtonAsEraser)
    assertTrue(winStream.supportsWindowsNativeStylus)

    val winRdp = winStream.copy(sessionProtocol = SessionProtocol.RDP)
    assertFalse(winRdp.supportsWindowsNativeStylus)

    val androidHost = winStream.copy(hostOs = "android")
    assertFalse(androidHost.supportsWindowsNativeStylus)

    val macHost = winStream.copy(hostOs = "darwin")
    assertFalse(macHost.supportsWindowsNativeStylus)
  }
}
