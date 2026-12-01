package com.ldq.rdp.ui.session

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OverlayBoundsRegistryTest {
  @Test
  fun `blocks points within overlay box and configured margin`() {
    val registry = OverlayBoundsRegistry()
    registry.update("control_pill", 2700f, 800f, 2780f, 860f)

    assertTrue(registry.contains(2740f, 830f, marginPx = 8f))
    assertTrue(registry.contains(2695f, 800f, marginPx = 8f))
    assertFalse(registry.contains(2680f, 830f, marginPx = 8f))

    registry.remove("control_pill")
    assertFalse(registry.contains(2740f, 830f, marginPx = 8f))
  }

  @Test
  fun `switching pill to panel updates blocked region accurately`() {
    val registry = OverlayBoundsRegistry()
    registry.update("control_pill", 2700f, 800f, 2780f, 860f)
    assertFalse(registry.contains(2400f, 300f))

    registry.remove("control_pill")
    registry.update("control_panel", 2300f, 24f, 2788f, 1100f)

    assertTrue(registry.contains(2400f, 300f))
    assertFalse(registry.contains(1200f, 500f))
  }
}
