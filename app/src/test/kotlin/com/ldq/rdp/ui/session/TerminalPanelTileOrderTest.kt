package com.ldq.rdp.ui.session

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class TerminalPanelTileOrderTest {
  @Test
  fun parseFormatAndMergeRoundTrip() {
    val parsed = parseTerminalPanelTileOrder(" SYNC , UNKNOWN , EXIT , SYNC , ")
    assertEquals(listOf(TerminalPanelTileKind.SYNC, TerminalPanelTileKind.EXIT), parsed)
    assertEquals("SYNC,EXIT", formatTerminalPanelTileOrder(parsed))
    assertTrue(parseTerminalPanelTileOrder(null).isEmpty())

    val merged = mergeTerminalPanelTileOrder(parsed)
    assertEquals(
      listOf(
        TerminalPanelTileKind.SYNC,
        TerminalPanelTileKind.EXIT,
        TerminalPanelTileKind.KEYBOARD,
        TerminalPanelTileKind.TOUCH_MODE,
      ),
      merged,
    )
  }

  @Test
  fun reorderMovesTileToTargetIndex() {
    val swapped = reorderTerminalPanelTileOrder(
      DEFAULT_TERMINAL_PANEL_TILE_ORDER,
      movingKind = TerminalPanelTileKind.SYNC,
      targetKind = TerminalPanelTileKind.KEYBOARD,
    )
    assertEquals(
      listOf(
        TerminalPanelTileKind.EXIT,
        TerminalPanelTileKind.SYNC,
        TerminalPanelTileKind.KEYBOARD,
        TerminalPanelTileKind.TOUCH_MODE,
      ),
      swapped,
    )
  }
}
