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

  @Test
  fun `containsExcluding ignores specified keys while blocking remaining overlays`() {
    val registry = OverlayBoundsRegistry()
    registry.update("control_button", 960f, 400f, 1044f, 484f)
    registry.update("mouse_left_button", 400f, 1800f, 504f, 1904f)
    registry.update("mouse_right_button", 532f, 1800f, 636f, 1904f)

    val excluded = setOf("mouse_left_button", "mouse_right_button")
    assertTrue(registry.containsExcluding(1000f, 440f, marginPx = 4f, excludedKeys = excluded))
    assertFalse(registry.containsExcluding(450f, 1850f, marginPx = 4f, excludedKeys = excluded))
    assertFalse(registry.containsExcluding(580f, 1850f, marginPx = 4f, excludedKeys = excluded))
  }
}
