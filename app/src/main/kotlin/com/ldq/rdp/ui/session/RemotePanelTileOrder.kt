package com.ldq.rdp.ui.session

import android.content.Context

internal const val REMOTE_PANEL_TILE_ORDER_PREF_KEY = "remote_panel_hero_tile_order"

internal enum class RemotePanelTileKind {
  DISCONNECT,
  AUDIO,
  VIEW_ONLY,
  KEYBOARD,
  FLOATING,
  ROTATE,
}

internal val DEFAULT_REMOTE_PANEL_TILE_ORDER: List<RemotePanelTileKind> = listOf(
  RemotePanelTileKind.DISCONNECT,
  RemotePanelTileKind.AUDIO,
  RemotePanelTileKind.VIEW_ONLY,
  RemotePanelTileKind.KEYBOARD,
  RemotePanelTileKind.FLOATING,
  RemotePanelTileKind.ROTATE,
)

internal fun parseRemotePanelTileOrder(raw: String?): List<RemotePanelTileKind> {
  if (raw.isNullOrBlank()) return emptyList()
  val validByName = RemotePanelTileKind.entries.associateBy { it.name }
  return raw
    .split(',')
    .mapNotNull { token -> validByName[token.trim()] }
    .distinct()
}

internal fun formatRemotePanelTileOrder(order: List<RemotePanelTileKind>): String =
  order.distinct().joinToString(",") { it.name }

internal fun mergeRemotePanelTileOrder(
  savedOrder: List<RemotePanelTileKind>,
  defaultOrder: List<RemotePanelTileKind> = DEFAULT_REMOTE_PANEL_TILE_ORDER,
): List<RemotePanelTileKind> {
  val allowed = defaultOrder.toSet()
  val merged = ArrayList<RemotePanelTileKind>(defaultOrder.size)
  val seen = HashSet<RemotePanelTileKind>()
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

internal fun reorderRemotePanelFullOrderByVisibleSwap(
  fullOrder: List<RemotePanelTileKind>,
  movingKind: RemotePanelTileKind,
  targetKind: RemotePanelTileKind,
): List<RemotePanelTileKind> {
  if (movingKind == targetKind) return fullOrder
  val movingIdx = fullOrder.indexOf(movingKind)
  val targetIdx = fullOrder.indexOf(targetKind)
  if (movingIdx < 0 || targetIdx < 0) return fullOrder
  val next = fullOrder.toMutableList()
  next.removeAt(movingIdx)
  next.add(targetIdx, movingKind)
  return next
}

internal fun visibleRemotePanelTiles(
  fullOrder: List<RemotePanelTileKind>,
  isFloatingPopupMode: Boolean,
): List<RemotePanelTileKind> = fullOrder.filterNot { kind ->
  isFloatingPopupMode && kind == RemotePanelTileKind.ROTATE
}

internal fun loadRemotePanelTileOrder(context: Context): List<RemotePanelTileKind> = runCatching {
  val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  parseRemotePanelTileOrder(prefs.getString(REMOTE_PANEL_TILE_ORDER_PREF_KEY, null))
}.getOrDefault(emptyList())

internal fun saveRemotePanelTileOrder(context: Context, order: List<RemotePanelTileKind>) {
  runCatching {
    val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
    prefs.edit().putString(REMOTE_PANEL_TILE_ORDER_PREF_KEY, formatRemotePanelTileOrder(order)).apply()
  }
}
