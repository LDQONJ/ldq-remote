package com.ldq.rdp.ui.session

import android.content.Context

internal const val TERMINAL_PANEL_TILE_ORDER_PREF_KEY = "terminal_panel_tile_order"

internal enum class TerminalPanelTileKind {
  EXIT,
  KEYBOARD,
  TOUCH_MODE,
  SYNC,
}

internal val DEFAULT_TERMINAL_PANEL_TILE_ORDER: List<TerminalPanelTileKind> = listOf(
  TerminalPanelTileKind.EXIT,
  TerminalPanelTileKind.KEYBOARD,
  TerminalPanelTileKind.TOUCH_MODE,
  TerminalPanelTileKind.SYNC,
)

internal fun parseTerminalPanelTileOrder(raw: String?): List<TerminalPanelTileKind> {
  if (raw.isNullOrBlank()) return emptyList()
  val validByName = TerminalPanelTileKind.entries.associateBy { it.name }
  return raw
    .split(',')
    .mapNotNull { token -> validByName[token.trim()] }
    .distinct()
}

internal fun formatTerminalPanelTileOrder(order: List<TerminalPanelTileKind>): String =
  order.distinct().joinToString(",") { it.name }

internal fun mergeTerminalPanelTileOrder(
  savedOrder: List<TerminalPanelTileKind>,
  defaultOrder: List<TerminalPanelTileKind> = DEFAULT_TERMINAL_PANEL_TILE_ORDER,
): List<TerminalPanelTileKind> {
  val allowed = defaultOrder.toSet()
  val merged = ArrayList<TerminalPanelTileKind>(defaultOrder.size)
  val seen = HashSet<TerminalPanelTileKind>()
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

internal fun reorderTerminalPanelTileOrder(
  order: List<TerminalPanelTileKind>,
  movingKind: TerminalPanelTileKind,
  targetKind: TerminalPanelTileKind,
): List<TerminalPanelTileKind> {
  if (movingKind == targetKind) return order
  val movingIdx = order.indexOf(movingKind)
  val targetIdx = order.indexOf(targetKind)
  if (movingIdx < 0 || targetIdx < 0) return order
  val next = order.toMutableList()
  next.removeAt(movingIdx)
  next.add(targetIdx, movingKind)
  return next
}

internal fun loadTerminalPanelTileOrder(context: Context): List<TerminalPanelTileKind> = runCatching {
  val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  parseTerminalPanelTileOrder(prefs.getString(TERMINAL_PANEL_TILE_ORDER_PREF_KEY, null))
}.getOrDefault(emptyList())

internal fun saveTerminalPanelTileOrder(context: Context, order: List<TerminalPanelTileKind>) {
  runCatching {
    val prefs = context.applicationContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
    prefs.edit().putString(TERMINAL_PANEL_TILE_ORDER_PREF_KEY, formatTerminalPanelTileOrder(order)).apply()
  }
}
