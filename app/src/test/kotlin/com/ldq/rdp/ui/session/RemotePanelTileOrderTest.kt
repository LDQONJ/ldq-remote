package com.ldq.rdp.ui.session

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class RemotePanelTileOrderTest {
  @Test
  fun parseAndFormatRoundTripDeduplicatesAndSkipsUnknown() {
    val parsed = parseRemotePanelTileOrder(" ROTATE , UNKNOWN , AUDIO , ROTATE , , DISCONNECT ")
    assertEquals(
      listOf(
        RemotePanelTileKind.ROTATE,
        RemotePanelTileKind.AUDIO,
        RemotePanelTileKind.DISCONNECT,
      ),
      parsed,
    )
    assertEquals("ROTATE,AUDIO,DISCONNECT", formatRemotePanelTileOrder(parsed))
    assertTrue(parseRemotePanelTileOrder(null).isEmpty())
    assertTrue(parseRemotePanelTileOrder("  ").isEmpty())
  }

  @Test
  fun mergeAndVisibleFilterPreserveOrderAndAppendDefaults() {
    val merged = mergeRemotePanelTileOrder(
      listOf(RemotePanelTileKind.KEYBOARD, RemotePanelTileKind.ROTATE),
    )
    assertEquals(RemotePanelTileKind.KEYBOARD, merged[0])
    assertEquals(RemotePanelTileKind.ROTATE, merged[1])
    assertEquals(DEFAULT_REMOTE_PANEL_TILE_ORDER.size, merged.size)

    val floatingVisible = visibleRemotePanelTiles(merged, isFloatingPopupMode = true)
    assertEquals(DEFAULT_REMOTE_PANEL_TILE_ORDER.size - 1, floatingVisible.size)
    assertTrue(RemotePanelTileKind.ROTATE !in floatingVisible)
  }

  @Test
  fun reorderInFloatingModePreservesHiddenRotatePosition() {
    val initial = listOf(
      RemotePanelTileKind.DISCONNECT,
      RemotePanelTileKind.AUDIO,
      RemotePanelTileKind.VIEW_ONLY,
      RemotePanelTileKind.KEYBOARD,
      RemotePanelTileKind.FLOATING,
      RemotePanelTileKind.ROTATE,
    )
    val swapped = reorderRemotePanelFullOrderByVisibleSwap(
      fullOrder = initial,
      movingKind = RemotePanelTileKind.FLOATING,
      targetKind = RemotePanelTileKind.AUDIO,
    )
    assertEquals(
      listOf(
        RemotePanelTileKind.DISCONNECT,
        RemotePanelTileKind.FLOATING,
        RemotePanelTileKind.AUDIO,
        RemotePanelTileKind.VIEW_ONLY,
        RemotePanelTileKind.KEYBOARD,
        RemotePanelTileKind.ROTATE,
      ),
      swapped,
    )
  }
}
