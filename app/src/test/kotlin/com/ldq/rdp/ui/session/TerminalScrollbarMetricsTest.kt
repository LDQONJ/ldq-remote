package com.ldq.rdp.ui.session

import com.termux.view.TerminalView
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TerminalScrollbarMetricsTest {

  @Test
  fun hiddenWhenNoHistoryOrInvalidTrack() {
    assertNull(TerminalView.computeScrollbarMetrics(30, 0, 0, 0f, 600f, 64f))
    assertNull(TerminalView.computeScrollbarMetrics(30, 100, 0, 100f, 100f, 64f))
  }

  @Test
  fun thumbPositionMapsTopAndBottomAccurately() {
    val atBottom = TerminalView.computeScrollbarMetrics(40, 160, 0, 10f, 510f, 32f)
    assertNotNull(atBottom)
    atBottom!!
    assertEquals(100f, atBottom.thumbBottom - atBottom.thumbTop, 0.01f)
    assertEquals(510f, atBottom.thumbBottom, 0.01f)
    assertEquals(0, TerminalView.topRowFromThumbTop(atBottom.thumbTop, atBottom))

    val atTop = TerminalView.computeScrollbarMetrics(40, 160, -160, 10f, 510f, 32f)
    assertNotNull(atTop)
    atTop!!
    assertEquals(10f, atTop.thumbTop, 0.01f)
    assertEquals(-160, TerminalView.topRowFromThumbTop(atTop.thumbTop, atTop))

    val atMid = TerminalView.computeScrollbarMetrics(40, 160, -80, 10f, 510f, 32f)
    assertNotNull(atMid)
    atMid!!
    assertEquals(210f, atMid.thumbTop, 0.01f)
    assertEquals(-80, TerminalView.topRowFromThumbTop(atMid.thumbTop, atMid))
  }

  @Test
  fun hugeHistoryEnforcesMinThumbHeightAndClampsDrag() {
    val metrics = TerminalView.computeScrollbarMetrics(20, 5000, -2500, 0f, 500f, 64f)
    assertNotNull(metrics)
    metrics!!
    assertEquals(64f, metrics.thumbBottom - metrics.thumbTop, 0.01f)
    assertTrue(metrics.scrollablePx > 435f)
    assertEquals(-5000, TerminalView.topRowFromThumbTop(-100f, metrics))
    assertEquals(0, TerminalView.topRowFromThumbTop(1000f, metrics))
  }
}
