package com.ldq.rdp.ui.home

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DeviceDetailTileOrderTest {
  @Test
  fun parseAndFormatRoundTripIgnoresUnknownAndDuplicateEntries() {
    val raw = " TERMINAL , UNKNOWN_TILE , SETTING_SECURITY , TERMINAL , , SETTING_MORE "
    val parsed = parseDeviceDetailTileOrder(raw)
    assertEquals(
      listOf(
        DeviceDetailTileKind.TERMINAL,
        DeviceDetailTileKind.SETTING_SECURITY,
        DeviceDetailTileKind.SETTING_MORE,
      ),
      parsed,
    )
    assertEquals(
      "TERMINAL,SETTING_SECURITY,SETTING_MORE",
      formatDeviceDetailTileOrder(parsed),
    )
    assertTrue(parseDeviceDetailTileOrder(null).isEmpty())
    assertTrue(parseDeviceDetailTileOrder("   ").isEmpty())
  }

  @Test
  fun mergeOrderKeepsSavedRelativeOrderAndAppendsNewTiles() {
    val defaults = buildDeviceDetailTileSpecs().map { it.kind }
    val merged = mergeDeviceDetailTileOrder(
      savedOrder = listOf(
        DeviceDetailTileKind.TERMINAL,
        DeviceDetailTileKind.FILE_TRANSFER,
        DeviceDetailTileKind.TERMINAL,
      ),
      defaultOrder = defaults,
    )
    assertEquals(DeviceDetailTileKind.TERMINAL, merged[0])
    assertEquals(DeviceDetailTileKind.FILE_TRANSFER, merged[1])
    assertEquals(defaults.size, merged.size)
    assertEquals(defaults.toSet(), merged.toSet())
  }

  @Test
  fun applyDeviceDetailTileOrderReordersSpecsWithoutDroppingEntries() {
    val specs = buildDeviceDetailTileSpecs()
    val ordered = applyDeviceDetailTileOrder(
      specs,
      listOf(DeviceDetailTileKind.PORT_FORWARD, DeviceDetailTileKind.SETTING_DISPLAY),
    )
    assertEquals(DeviceDetailTileKind.PORT_FORWARD, ordered[0].kind)
    assertEquals(DeviceDetailTileKind.SETTING_DISPLAY, ordered[1].kind)
    assertEquals(specs.size, ordered.size)
  }

  @Test
  fun reorderFullTileOrderByVisibleSwapPreservesHiddenLeadingTiles() {
    val initial = listOf(
      DeviceDetailTileKind.SETTING_DISPLAY,
      DeviceDetailTileKind.SETTING_INPUT,
      DeviceDetailTileKind.SETTING_SECURITY,
      DeviceDetailTileKind.SETTING_NETWORK,
      DeviceDetailTileKind.TERMINAL,
    )
    val next = reorderFullTileOrderByVisibleSwap(
      fullOrder = initial,
      movingKind = DeviceDetailTileKind.TERMINAL,
      targetKind = DeviceDetailTileKind.SETTING_SECURITY,
    )
    assertEquals(
      listOf(
        DeviceDetailTileKind.SETTING_DISPLAY,
        DeviceDetailTileKind.SETTING_INPUT,
        DeviceDetailTileKind.TERMINAL,
        DeviceDetailTileKind.SETTING_SECURITY,
        DeviceDetailTileKind.SETTING_NETWORK,
      ),
      next,
    )
  }

  @Test
  fun hitTestDeviceTileIndexRespectsSlotsAndGaps() {
    assertEquals(0, hitTestDeviceTileIndex(xInContentPx = 10f, itemWidthPx = 72f, itemSpacingPx = 8f, itemCount = 5))
    assertEquals(-1, hitTestDeviceTileIndex(xInContentPx = 75f, itemWidthPx = 72f, itemSpacingPx = 8f, itemCount = 5))
    assertEquals(1, hitTestDeviceTileIndex(xInContentPx = 85f, itemWidthPx = 72f, itemSpacingPx = 8f, itemCount = 5))
    assertEquals(-1, hitTestDeviceTileIndex(xInContentPx = 500f, itemWidthPx = 72f, itemSpacingPx = 8f, itemCount = 5))
    assertEquals(-1, hitTestDeviceTileIndex(xInContentPx = -4f, itemWidthPx = 72f, itemSpacingPx = 8f, itemCount = 5))
  }

  @Test
  fun computeDeviceTileSwapTargetIndexHandlesHysteresisAndBounds() {
    assertEquals(1, computeDeviceTileSwapTargetIndex(currentIndex = 1, itemWidthPx = 72f, itemSpacingPx = 8f, dragOffsetX = 35f, itemCount = 5))
    assertEquals(2, computeDeviceTileSwapTargetIndex(currentIndex = 1, itemWidthPx = 72f, itemSpacingPx = 8f, dragOffsetX = 45f, itemCount = 5))
    assertEquals(0, computeDeviceTileSwapTargetIndex(currentIndex = 1, itemWidthPx = 72f, itemSpacingPx = 8f, dragOffsetX = -50f, itemCount = 5))
    assertEquals(4, computeDeviceTileSwapTargetIndex(currentIndex = 2, itemWidthPx = 72f, itemSpacingPx = 8f, dragOffsetX = 500f, itemCount = 5))
    assertEquals(0, computeDeviceTileSwapTargetIndex(currentIndex = 2, itemWidthPx = 72f, itemSpacingPx = 8f, dragOffsetX = -500f, itemCount = 5))
  }

  @Test
  fun computeDeviceTileAutoScrollDeltaPxTriggersOnlyNearEdges() {
    assertEquals(0f, computeDeviceTileAutoScrollDeltaPx(pointerXInRow = 150f, rowWidthPx = 300f, edgePx = 40f, maxStepPx = 10f), 0.001f)
    assertTrue(computeDeviceTileAutoScrollDeltaPx(pointerXInRow = 10f, rowWidthPx = 300f, edgePx = 40f, maxStepPx = 10f) < 0f)
    assertTrue(computeDeviceTileAutoScrollDeltaPx(pointerXInRow = 290f, rowWidthPx = 300f, edgePx = 40f, maxStepPx = 10f) > 0f)
  }

  @Test
  fun computeDeviceTilePageScrollTargetPagesCleanlyOnNarrowPhones() {
    // 9 tiles * 72 + 8 gaps * 8 = 712px total; narrow viewport = 260px -> maxScroll = 452px.
    val p1 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = 0f,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = 1,
    )
    assertEquals(124f, p1, 0.001f)

    val p2 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = p1,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = 1,
    )
    assertEquals(284f, p2, 0.001f)

    // Near end snaps cleanly to maxScroll instead of leaving an awkward 8px tail click.
    val p3 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = p2,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = 1,
    )
    assertEquals(452f, p3, 0.001f)

    // Going backwards visits the middle pages symmetrically and snaps to 0 near start.
    val b1 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = 452f,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = -1,
    )
    assertEquals(328f, b1, 0.001f)

    val b2 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = b1,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = -1,
    )
    assertEquals(168f, b2, 0.001f)

    val b3 = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = b2,
      maxScrollPx = 452f,
      viewportWidthPx = 260f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = -1,
    )
    assertEquals(0f, b3, 0.001f)
  }

  @Test
  fun computeDeviceTilePageScrollTargetAdvancesOnUltraNarrowScreensAndClampsDuration() {
    val next = computeDeviceTilePageScrollTargetPx(
      currentScrollPx = 0f,
      maxScrollPx = 512f,
      viewportWidthPx = 200f,
      arrowWidthPx = 36f,
      tileWidthPx = 72f,
      tileSpacingPx = 8f,
      itemCount = 9,
      direction = 1,
    )
    assertEquals(124f, next, 0.001f)

    assertEquals(220, computeDeviceTilePageDurationMs(40f))
    assertEquals(360, computeDeviceTilePageDurationMs(800f))
  }
}
