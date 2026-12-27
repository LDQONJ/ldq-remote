package com.ldq.rdp.ui.home

import android.content.Context
import kotlin.math.roundToInt

internal const val DEVICE_DETAIL_TILE_ORDER_PREF_KEY = "device_detail_tile_order"

internal fun parseDeviceDetailTileOrder(raw: String?): List<DeviceDetailTileKind> {
  if (raw.isNullOrBlank()) return emptyList()
  val validByName = DeviceDetailTileKind.entries.associateBy { it.name }
  return raw
    .split(',')
    .mapNotNull { token -> validByName[token.trim()] }
    .distinct()
}

internal fun formatDeviceDetailTileOrder(order: List<DeviceDetailTileKind>): String =
  order.distinct().joinToString(",") { it.name }

internal fun mergeDeviceDetailTileOrder(
  savedOrder: List<DeviceDetailTileKind>,
  defaultOrder: List<DeviceDetailTileKind>,
): List<DeviceDetailTileKind> {
  val allowed = defaultOrder.toSet()
  val merged = ArrayList<DeviceDetailTileKind>(defaultOrder.size)
  val seen = HashSet<DeviceDetailTileKind>()
  for (kind in savedOrder) {
    if (kind in allowed && seen.add(kind)) {
      merged.add(kind)
    }
  }
  for (kind in defaultOrder) {
    if (seen.add(kind)) {
      merged.add(kind)
    }
  }
  return merged
}

internal fun applyDeviceDetailTileOrder(
  specs: List<DeviceDetailTileSpec>,
  savedOrder: List<DeviceDetailTileKind>,
): List<DeviceDetailTileSpec> {
  if (specs.isEmpty()) return emptyList()
  val byKind = specs.associateBy { it.kind }
  val mergedOrder = mergeDeviceDetailTileOrder(savedOrder, specs.map { it.kind })
  return mergedOrder.mapNotNull { byKind[it] }
}

internal fun reorderFullTileOrderByVisibleSwap(
  fullOrder: List<DeviceDetailTileKind>,
  movingKind: DeviceDetailTileKind,
  targetKind: DeviceDetailTileKind,
): List<DeviceDetailTileKind> {
  if (movingKind == targetKind) return fullOrder
  val movingIdx = fullOrder.indexOf(movingKind)
  val targetIdx = fullOrder.indexOf(targetKind)
  if (movingIdx < 0 || targetIdx < 0) return fullOrder
  val next = fullOrder.toMutableList()
  next.removeAt(movingIdx)
  next.add(targetIdx, movingKind)
  return next
}

internal fun hitTestDeviceTileIndex(
  xInContentPx: Float,
  itemWidthPx: Float,
  itemSpacingPx: Float,
  itemCount: Int,
): Int {
  if (itemCount <= 0 || itemWidthPx <= 0f || !xInContentPx.isFinite() || xInContentPx < 0f) return -1
  val stepPx = itemWidthPx + itemSpacingPx
  if (stepPx <= 0f) return -1
  val idx = (xInContentPx / stepPx).toInt()
  if (idx !in 0 until itemCount) return -1
  val offsetInSlot = xInContentPx - idx * stepPx
  return if (offsetInSlot <= itemWidthPx) idx else -1
}

internal fun computeDeviceTileSwapTargetIndex(
  currentIndex: Int,
  itemWidthPx: Float,
  itemSpacingPx: Float,
  dragOffsetX: Float,
  itemCount: Int,
): Int {
  if (itemCount <= 1 || currentIndex !in 0 until itemCount || !dragOffsetX.isFinite()) return currentIndex
  val stepPx = itemWidthPx + itemSpacingPx
  if (stepPx <= 0f) return currentIndex
  val deltaSteps = (dragOffsetX / stepPx).roundToInt()
  return (currentIndex + deltaSteps).coerceIn(0, itemCount - 1)
}

internal fun computeDeviceTileAutoScrollDeltaPx(
  pointerXInRow: Float,
  rowWidthPx: Float,
  edgePx: Float,
  maxStepPx: Float,
): Float {
  if (!pointerXInRow.isFinite() || rowWidthPx <= 0f || edgePx <= 0f || maxStepPx <= 0f) return 0f
  return when {
    pointerXInRow < edgePx -> {
      val ratio = ((edgePx - pointerXInRow) / edgePx).coerceIn(0f, 1f)
      -maxOf(2f, ratio * maxStepPx)
    }
    pointerXInRow > rowWidthPx - edgePx -> {
      val ratio = ((pointerXInRow - (rowWidthPx - edgePx)) / edgePx).coerceIn(0f, 1f)
      maxOf(2f, ratio * maxStepPx)
    }
    else -> 0f
  }
}

internal fun computeDeviceTilePageDurationMs(distancePx: Float): Int {
  val dist = kotlin.math.abs(if (distancePx.isFinite()) distancePx else 0f)
  return (dist * 0.9f).roundToInt().coerceIn(220, 360)
}

internal fun computeDeviceTilePageScrollTargetPx(
  currentScrollPx: Float,
  maxScrollPx: Float,
  viewportWidthPx: Float,
  arrowWidthPx: Float,
  tileWidthPx: Float,
  tileSpacingPx: Float,
  itemCount: Int,
  direction: Int,
): Float {
  if (maxScrollPx <= 1f || itemCount <= 0 || viewportWidthPx <= 0f || direction == 0) {
    return currentScrollPx.coerceIn(0f, maxScrollPx.coerceAtLeast(0f))
  }
  val cur = currentScrollPx.coerceIn(0f, maxScrollPx)
  val stepPx = tileWidthPx + tileSpacingPx
  if (tileWidthPx <= 0f || stepPx <= 0f) return cur
  val usableLeft = arrowWidthPx.coerceIn(0f, viewportWidthPx * 0.4f)
  val usableRight = (viewportWidthPx - usableLeft).coerceAtLeast(usableLeft + tileWidthPx.coerceAtMost(viewportWidthPx))

  return if (direction > 0) {
    // Advance so the first tile clipped behind the right arrow moves cleanly past the left arrow.
    var firstClipped = -1
    for (i in 0 until itemCount) {
      val rightInViewport = i * stepPx + tileWidthPx - cur
      if (rightInViewport > usableRight + 1f) {
        firstClipped = i
        break
      }
    }
    if (firstClipped < 0) return maxScrollPx
    var target = (firstClipped * stepPx - usableLeft).coerceIn(0f, maxScrollPx)
    if (target <= cur + 1f) {
      val nextIdx = (firstClipped + 1).coerceAtMost(itemCount - 1)
      target = ((nextIdx * stepPx - usableLeft).coerceAtLeast(cur + stepPx)).coerceIn(0f, maxScrollPx)
    }
    if (maxScrollPx - target <= usableLeft) maxScrollPx else target
  } else {
    // Step back so the first tile clipped behind the left arrow aligns cleanly before the right arrow.
    var firstFull = itemCount
    for (i in 0 until itemCount) {
      val leftInViewport = i * stepPx - cur
      if (leftInViewport >= usableLeft - 1f) {
        firstFull = i
        break
      }
    }
    val lastHiddenIdx = (firstFull - 1).coerceAtLeast(0)
    var target = ((lastHiddenIdx * stepPx + tileWidthPx) - usableRight).coerceIn(0f, maxScrollPx)
    if (target >= cur - 1f) {
      val prevIdx = (lastHiddenIdx - 1).coerceAtLeast(0)
      target = (((prevIdx * stepPx + tileWidthPx) - usableRight).coerceAtMost(cur - stepPx)).coerceIn(0f, maxScrollPx)
    }
    if (target <= usableLeft) 0f else target
  }
}

internal fun loadDeviceDetailTileOrder(context: Context): List<DeviceDetailTileKind> = runCatching {
  val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  parseDeviceDetailTileOrder(prefs.getString(DEVICE_DETAIL_TILE_ORDER_PREF_KEY, null))
}.getOrDefault(emptyList())

internal fun saveDeviceDetailTileOrder(context: Context, order: List<DeviceDetailTileKind>) {
  runCatching {
    val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
    prefs.edit().putString(DEVICE_DETAIL_TILE_ORDER_PREF_KEY, formatDeviceDetailTileOrder(order)).apply()
  }
}
