package com.ldq.rdp.ui.session

import com.ldq.rdp.rdp.CursorVisualState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class CursorOverlayViewGeometryTest {
  @Test
  fun svgCenterlineMatchesWindowsArrowSvgVertices() {
    assertEquals(7, WindowsArrowCursorGeometry.SVG_CENTERLINE_X.size)
    assertEquals(7, WindowsArrowCursorGeometry.SVG_CENTERLINE_Y.size)
    // Tip is at (0, 0) and left vertical edge matches arrow.svg length (30.57485 - 14.78295).
    assertEquals(0f, WindowsArrowCursorGeometry.SVG_CENTERLINE_X[0], 1e-4f)
    assertEquals(0f, WindowsArrowCursorGeometry.SVG_CENTERLINE_Y[0], 1e-4f)
    assertEquals(0f, WindowsArrowCursorGeometry.SVG_CENTERLINE_X[1], 1e-4f)
    assertEquals(15.79190f, WindowsArrowCursorGeometry.SVG_CENTERLINE_Y[1], 1e-4f)
    // Right wing bottom edge is strictly horizontal matching arrow.svg y=19.04075.
    assertEquals(WindowsArrowCursorGeometry.SVG_CENTERLINE_Y[5], WindowsArrowCursorGeometry.SVG_CENTERLINE_Y[6], 1e-4f)
  }

  @Test
  fun computeMetricsAdaptsToRemoteScaleAndMeasuredHostArrowHeight() {
    val state1080 = CursorVisualState(desktopWidth = 1920, desktopHeight = 1080, captureWidth = 1920, captureHeight = 1080)

    val m100 = WindowsArrowCursorGeometry.computeMetrics(1920, 1080, state1080, remoteScalePercent = 100)
    assertEquals(1f, m100.strokePx, 1e-3f)
    assertEquals(1f, m100.polyScale, 1e-3f)
    assertEquals(WindowsArrowCursorGeometry.SVG_VISUAL_HEIGHT_AT_1X, m100.visualHeightPx, 1e-3f)

    val m150 = WindowsArrowCursorGeometry.computeMetrics(1920, 1080, state1080, remoteScalePercent = 150)
    assertEquals(1.5f, m150.strokePx, 1e-3f)
    assertEquals(1.5f, m150.polyScale, 1e-3f)

    val mMeasured = WindowsArrowCursorGeometry.computeMetrics(
      1920,
      1080,
      state1080,
      remoteScalePercent = 150,
      measuredHostArrowHeightCapPx = 40f,
    )
    assertEquals(40f, mMeasured.visualHeightPx, 1e-4f)

    val mHalfView = WindowsArrowCursorGeometry.computeMetrics(
      960,
      540,
      state1080,
      remoteScalePercent = 150,
      measuredHostArrowHeightCapPx = 40f,
    )
    assertEquals(20f, mHalfView.visualHeightPx, 1e-4f)

    val mTiny = WindowsArrowCursorGeometry.computeMetrics(320, 180, state1080, remoteScalePercent = 100)
    assertEquals(WindowsArrowCursorGeometry.MIN_HEIGHT_PX, mTiny.visualHeightPx, 1e-4f)
  }

  @Test
  fun measureTopLeftArrowHeightFiltersNonArrowHotspotsAndReadsOpaqueBbox() {
    val w = 64
    val h = 64
    val rgba = IntArray(w * h)
    for (y in 0 until 40) {
      for (x in 0 until 26) {
        rgba[y * w + x] = (0xFF shl 24) or 0x00FFFFFF
      }
    }
    assertEquals(
      40f,
      WindowsArrowCursorGeometry.measureTopLeftArrowHeightPx(rgba, w, h, hotX = 0, hotY = 0) ?: -1f,
      1e-4f,
    )
    assertNull(WindowsArrowCursorGeometry.measureTopLeftArrowHeightPx(rgba, w, h, hotX = 16, hotY = 20))
  }
}
