package com.ldq.rdp.ui.session

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.zIndex
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.input.rime.RimeSchemaCatalog
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.filterValidRelayPoolIds
import com.ldq.rdp.rdp.StatsCalculator
import com.ldq.rdp.rdp.formatRouteAddrForDisplay
import com.ldq.rdp.rdp.formatRouteNodeDisplay
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalSlider
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.PanelNavRow
import com.ldq.rdp.ui.components.PanelQuickTile
import com.ldq.rdp.ui.components.SegmentedControl
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.components.computePanelQuickTileWidthDp
import com.ldq.rdp.ui.components.mouseHorizontalScroll
import com.ldq.rdp.ui.components.shouldShowAccessibilityRestrictedSettingsGuide
import com.ldq.rdp.ui.home.RelayPoolChipSelector
import com.ldq.rdp.ui.home.computeDeviceTileAutoScrollDeltaPx
import com.ldq.rdp.ui.home.computeDeviceTileSwapTargetIndex
import com.ldq.rdp.ui.home.hitTestDeviceTileIndex
import java.util.Locale
import com.ldq.rdp.ui.theme.AccentCool
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import com.ldq.rdp.ui.theme.BorderStrong
import kotlin.math.abs
import kotlin.math.roundToInt

internal fun sanitizeTerminalFontSizePt(raw: Float): Float {
  val clamped = if (raw.isFinite()) raw.coerceIn(5.0f, 24.0f) else 10.0f
  return (clamped * 2f).roundToInt() * 0.5f
}

internal fun fontSizePtToDp(pt: Float): Float =
  sanitizeTerminalFontSizePt(pt) * (4f / 3f)

internal fun formatTerminalFontSizePt(pt: Float): String {
  val halves = (sanitizeTerminalFontSizePt(pt) * 2f).roundToInt()
  val whole = halves / 2
  return if ((halves % 2) == 0) "${whole}pt" else "${whole}.5pt"
}

internal fun sanitizeTerminalLineHeight(raw: Float): Float {
  if (!raw.isFinite() || raw <= 0.01f) return 0f
  val clamped = raw.coerceIn(0.90f, 2.20f)
  return (clamped * 20f).roundToInt() / 20f
}

internal fun sanitizeTerminalCellWidth(raw: Float): Float {
  if (!raw.isFinite() || raw <= 0.01f) return 0f
  val clamped = raw.coerceIn(0.46f, 0.90f)
  return (clamped * 50f).roundToInt() / 50f
}

internal fun formatTerminalCellWidth(cw: Float): String {
  val v = sanitizeTerminalCellWidth(cw)
  if (v <= 0f) return "自动"
  val hundredths = (v * 100f).roundToInt()
  val whole = hundredths / 100
  val frac = kotlin.math.abs(hundredths % 100)
  return "$whole.${frac.toString().padStart(2, '0')}"
}

internal fun formatTerminalLineHeight(lh: Float): String {
  val v = sanitizeTerminalLineHeight(lh)
  if (v <= 0f) return "自动"
  val hundredths = (v * 100f).roundToInt()
  val whole = hundredths / 100
  val frac = hundredths % 100
  return when {
    frac == 0 -> "$whole.0"
    frac % 10 == 0 -> "$whole.${frac / 10}"
    else -> "$whole.${frac.toString().padStart(2, '0')}"
  }
}

internal data class TerminalUiSettings(
  val touchInputMode: TouchInputMode = TouchInputMode.DIRECT_TOUCH,
  val naturalScroll: Boolean = true,
  val tuiWheelLines: Int = 3,
  val threeFingerDrag: Boolean = false,
  val pointerAcceleration: Boolean = false,
  val showTouchpadMouseButtons: Boolean = false,
  val mouseSensitivity: Float = 1.0f,
  val usePointerCapture: Boolean = true,
  val physicalMouseSensitivity: Float = 1.0f,
  val interceptSystemKeys: Boolean = true,
  val cursorScalePercent: Int = 150,
  val tapOpensKeyboard: Boolean = false,
  val autoCopySelection: Boolean = false,
  val inlineSuggestEnabled: Boolean = true,
  val notifyEnabled: Boolean = true,
  val notifyAttention: Boolean = true,
  val notifyDesktop: Boolean = true,
  val notifyTabBadge: Boolean = true,
  val notifySound: Boolean = false,
  val notifyOnBell: Boolean = true,
  val fontSizePt: Float = 10.0f,
  val lineHeight: Float = 0f,
  val cellWidth: Float = 0f,
  val termFontLatin: String = "",
  val termFontCjk: String = "",
  val cursorStyle: String = "bar",
  val themeOverride: String = "follow",
  val colorSchemeId: String = TerminalColorSchemes.ID_AUTO,
  val contrastBoost: String = "balanced",
  val builtinChineseImeEnabled: Boolean = true,
  val rimeSchemaId: String = RimeSchemaCatalog.DEFAULT_SCHEMA_ID,
  val rimeAsciiPunct: Boolean = false,
)

internal object TerminalUiSettingsPrefs {
  private const val KEY_TOUCH_MODE = "terminal_touch_input_mode"
  private const val KEY_NATURAL_SCROLL = "terminal_natural_scroll"
  private const val KEY_TUI_WHEEL_LINES = "terminal_tui_wheel_lines"
  private const val KEY_THREE_FINGER_DRAG = "terminal_three_finger_drag"
  private const val KEY_POINTER_ACCEL = "terminal_pointer_acceleration"
  private const val KEY_SHOW_MOUSE_BUTTONS = "terminal_show_mouse_buttons"
  private const val KEY_MOUSE_SENSITIVITY = "terminal_mouse_sensitivity"
  private const val KEY_USE_POINTER_CAPTURE = "terminal_use_pointer_capture_v3"
  private const val KEY_PHYSICAL_MOUSE_SENSITIVITY = "terminal_physical_mouse_sensitivity"
  private const val KEY_INTERCEPT_SYSTEM_KEYS = "terminal_intercept_system_keys"
  private const val KEY_CURSOR_SCALE_PERCENT = "terminal_cursor_scale_percent"
  private const val KEY_TAP_OPENS_KEYBOARD = "terminal_tap_opens_keyboard_v2"
  private const val KEY_AUTO_COPY_SELECTION = "terminal_auto_copy_selection"
  private const val KEY_INLINE_SUGGEST_ENABLED = "terminal_inline_suggest_enabled"
  private const val KEY_NOTIFY_ENABLED = "terminal_notify_enabled"
  private const val KEY_NOTIFY_ATTENTION = "terminal_notify_attention"
  private const val KEY_NOTIFY_DESKTOP = "terminal_notify_desktop"
  private const val KEY_NOTIFY_TAB_BADGE = "terminal_notify_tab_badge"
  private const val KEY_NOTIFY_SOUND = "terminal_notify_sound"
  private const val KEY_NOTIFY_ON_BELL = "terminal_notify_on_bell"
  private const val KEY_FONT_SIZE = "terminal_font_size_px"
  private const val KEY_FONT_SIZE_PT = "terminal_font_size_pt"
  private const val KEY_LINE_HEIGHT = "terminal_line_height"
  private const val KEY_CELL_WIDTH = "terminal_cell_width"
  private const val KEY_FONT_LATIN = "terminal_font_latin"
  private const val KEY_FONT_CJK = "terminal_font_cjk"
  private const val KEY_CURSOR_STYLE = "terminal_cursor_style"
  private const val KEY_THEME_OVERRIDE = "terminal_theme_override"
  private const val KEY_COLOR_SCHEME_ID = "terminal_color_scheme_id"
  private const val KEY_CONTRAST_BOOST = "terminal_contrast_boost"
  private const val KEY_BUILTIN_CHINESE_IME = "terminal_builtin_chinese_ime_v1"
  private const val KEY_RIME_SCHEMA_ID = "terminal_rime_schema_id_v1"
  private const val KEY_RIME_ASCII_PUNCT = "terminal_rime_ascii_punct_v1"

  fun load(prefs: SharedPreferences): TerminalUiSettings {
    val rawMode = prefs.getString(KEY_TOUCH_MODE, null)
    val mode = TouchInputMode.entries.firstOrNull { it.name == rawMode } ?: TouchInputMode.DIRECT_TOUCH
    val cursor = prefs.getString(KEY_CURSOR_STYLE, "bar")?.takeIf {
      it == "bar" || it == "block" || it == "underline"
    } ?: "bar"
    val theme = prefs.getString(KEY_THEME_OVERRIDE, "follow")?.takeIf {
      it == "follow" || it == "dark" || it == "light"
    } ?: "follow"
    val colorScheme = prefs.getString(KEY_COLOR_SCHEME_ID, TerminalColorSchemes.ID_AUTO)
      ?.takeIf { TerminalColorSchemes.isValidIdOrAuto(it) }
      ?: TerminalColorSchemes.ID_AUTO
    val contrast = prefs.getString(KEY_CONTRAST_BOOST, "balanced")?.takeIf {
      it == "off" || it == "balanced" || it == "high"
    } ?: "balanced"
    val rimeSchema = RimeSchemaCatalog.findOrDefault(prefs.getString(KEY_RIME_SCHEMA_ID, null)).id
    return TerminalUiSettings(
      touchInputMode = mode,
      naturalScroll = prefs.getBoolean(KEY_NATURAL_SCROLL, true),
      tuiWheelLines = prefs.getInt(KEY_TUI_WHEEL_LINES, 3).coerceIn(1, 5),
      threeFingerDrag = prefs.getBoolean(KEY_THREE_FINGER_DRAG, false),
      pointerAcceleration = prefs.getBoolean(KEY_POINTER_ACCEL, false),
      showTouchpadMouseButtons = prefs.getBoolean(KEY_SHOW_MOUSE_BUTTONS, false),
      mouseSensitivity = prefs.getFloat(KEY_MOUSE_SENSITIVITY, 1.0f).coerceIn(0.2f, 2.5f),
      usePointerCapture = prefs.getBoolean(KEY_USE_POINTER_CAPTURE, true),
      physicalMouseSensitivity = prefs.getFloat(KEY_PHYSICAL_MOUSE_SENSITIVITY, 1.0f).coerceIn(0.2f, 2.5f),
      interceptSystemKeys = prefs.getBoolean(KEY_INTERCEPT_SYSTEM_KEYS, true),
      cursorScalePercent = prefs.getInt(KEY_CURSOR_SCALE_PERCENT, 150).coerceIn(100, 300),
      tapOpensKeyboard = prefs.getBoolean(KEY_TAP_OPENS_KEYBOARD, false),
      autoCopySelection = prefs.getBoolean(KEY_AUTO_COPY_SELECTION, false),
      inlineSuggestEnabled = prefs.getBoolean(KEY_INLINE_SUGGEST_ENABLED, true),
      notifyEnabled = prefs.getBoolean(KEY_NOTIFY_ENABLED, true),
      notifyAttention = prefs.getBoolean(KEY_NOTIFY_ATTENTION, true),
      notifyDesktop = prefs.getBoolean(KEY_NOTIFY_DESKTOP, true),
      notifyTabBadge = prefs.getBoolean(KEY_NOTIFY_TAB_BADGE, true),
      notifySound = prefs.getBoolean(KEY_NOTIFY_SOUND, false),
      notifyOnBell = prefs.getBoolean(KEY_NOTIFY_ON_BELL, true),
      fontSizePt = if (prefs.contains(KEY_FONT_SIZE_PT)) {
        sanitizeTerminalFontSizePt(prefs.getFloat(KEY_FONT_SIZE_PT, 10.0f))
      } else {
        // Migrate legacy integer dp setting to nearest 0.5pt (1dp = 0.75pt, matching Windows 96/72 ratio).
        sanitizeTerminalFontSizePt(prefs.getInt(KEY_FONT_SIZE, 13).toFloat() * 0.75f)
      },
      lineHeight = sanitizeTerminalLineHeight(prefs.getFloat(KEY_LINE_HEIGHT, 0f)),
      cellWidth = sanitizeTerminalCellWidth(prefs.getFloat(KEY_CELL_WIDTH, 0f)),
      termFontLatin = prefs.getString(KEY_FONT_LATIN, "").orEmpty(),
      termFontCjk = prefs.getString(KEY_FONT_CJK, "").orEmpty(),
      cursorStyle = cursor,
      themeOverride = theme,
      colorSchemeId = colorScheme,
      contrastBoost = contrast,
      builtinChineseImeEnabled = prefs.getBoolean(KEY_BUILTIN_CHINESE_IME, true),
      rimeSchemaId = rimeSchema,
      rimeAsciiPunct = prefs.getBoolean(KEY_RIME_ASCII_PUNCT, false),
    )
  }

  fun save(prefs: SharedPreferences, s: TerminalUiSettings) {
    prefs.edit()
      .putString(KEY_TOUCH_MODE, s.touchInputMode.name)
      .putBoolean(KEY_NATURAL_SCROLL, s.naturalScroll)
      .putInt(KEY_TUI_WHEEL_LINES, s.tuiWheelLines.coerceIn(1, 5))
      .putBoolean(KEY_THREE_FINGER_DRAG, s.threeFingerDrag)
      .putBoolean(KEY_POINTER_ACCEL, s.pointerAcceleration)
      .putBoolean(KEY_SHOW_MOUSE_BUTTONS, s.showTouchpadMouseButtons)
      .putFloat(KEY_MOUSE_SENSITIVITY, s.mouseSensitivity.coerceIn(0.2f, 2.5f))
      .putBoolean(KEY_USE_POINTER_CAPTURE, s.usePointerCapture)
      .putFloat(KEY_PHYSICAL_MOUSE_SENSITIVITY, s.physicalMouseSensitivity.coerceIn(0.2f, 2.5f))
      .putBoolean(KEY_INTERCEPT_SYSTEM_KEYS, s.interceptSystemKeys)
      .putInt(KEY_CURSOR_SCALE_PERCENT, s.cursorScalePercent.coerceIn(100, 300))
      .putBoolean(KEY_TAP_OPENS_KEYBOARD, s.tapOpensKeyboard)
      .putBoolean(KEY_AUTO_COPY_SELECTION, s.autoCopySelection)
      .putBoolean(KEY_INLINE_SUGGEST_ENABLED, s.inlineSuggestEnabled)
      .putBoolean(KEY_NOTIFY_ENABLED, s.notifyEnabled)
      .putBoolean(KEY_NOTIFY_ATTENTION, s.notifyAttention)
      .putBoolean(KEY_NOTIFY_DESKTOP, s.notifyDesktop)
      .putBoolean(KEY_NOTIFY_TAB_BADGE, s.notifyTabBadge)
      .putBoolean(KEY_NOTIFY_SOUND, s.notifySound)
      .putBoolean(KEY_NOTIFY_ON_BELL, s.notifyOnBell)
      .putFloat(KEY_FONT_SIZE_PT, sanitizeTerminalFontSizePt(s.fontSizePt))
      .putInt(KEY_FONT_SIZE, fontSizePtToDp(s.fontSizePt).roundToInt().coerceIn(9, 24))
      .putFloat(KEY_LINE_HEIGHT, sanitizeTerminalLineHeight(s.lineHeight))
      .putFloat(KEY_CELL_WIDTH, sanitizeTerminalCellWidth(s.cellWidth))
      .putString(KEY_FONT_LATIN, s.termFontLatin)
      .putString(KEY_FONT_CJK, s.termFontCjk)
      .putString(KEY_CURSOR_STYLE, s.cursorStyle)
      .putString(KEY_THEME_OVERRIDE, s.themeOverride)
      .putString(KEY_COLOR_SCHEME_ID, s.colorSchemeId)
      .putString(KEY_CONTRAST_BOOST, s.contrastBoost.takeIf { it == "off" || it == "balanced" || it == "high" } ?: "balanced")
      .putBoolean(KEY_BUILTIN_CHINESE_IME, s.builtinChineseImeEnabled)
      .putString(KEY_RIME_SCHEMA_ID, s.rimeSchemaId)
      .putBoolean(KEY_RIME_ASCII_PUNCT, s.rimeAsciiPunct)
      .apply()
  }
}

@Composable
private fun TuiWheelLinesRow(
  value: Int,
  onSelect: (Int) -> Unit,
) {
  Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.SpaceBetween,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Text(
        text = "TUI 滚轮步进",
        style = MaterialTheme.typography.bodySmall,
        color = TextPrimary,
      )
      Text(
        text = "${value.coerceIn(1, 5)} 行/次",
        style = MaterialTheme.typography.labelMedium,
        fontFamily = FontFamily.Monospace,
        color = TextPrimary,
      )
    }
    Text(
      text = "部分 TUI 程序滚轮一格滚动多行，此设置可设置手指滑动多行触发一次滚轮",
      style = MaterialTheme.typography.labelSmall,
      color = TextMuted,
    )
    SegmentedControl(
      options = listOf("1", "2", "3", "4", "5"),
      selectedIndex = value.coerceIn(1, 5) - 1,
      onSelect = { idx -> onSelect(idx + 1) },
    )
  }
}

internal fun terminalTouchGestureGuideGroups(
  isNativeTouchMode: Boolean,
  threeFingerDragEnabled: Boolean,
): List<TouchpadGestureGuideGroup> {
  if (isNativeTouchMode) {
    return listOf(
      TouchpadGestureGuideGroup(
        title = "单指操作",
        items = listOf(
          TouchpadGestureGuideItem("轻点屏幕", "鼠标左键单击"),
          TouchpadGestureGuideItem("上下滑动", "滚动历史命令或翻页"),
          TouchpadGestureGuideItem("长按后滑动", "选中文本"),
          TouchpadGestureGuideItem("双击单词", "快速选词"),
        ),
      ),
      TouchpadGestureGuideGroup(
        title = "双指手势",
        items = listOf(
          TouchpadGestureGuideItem("双指轻点", "复制或粘贴"),
          TouchpadGestureGuideItem("双指捏合 / 张开", "实时调节终端字号"),
        ),
      ),
      TouchpadGestureGuideGroup(
        title = "三指手势",
        items = listOf(
          TouchpadGestureGuideItem("三指左 / 右滑", "快速切换到下一个 / 上一个标签页"),
          TouchpadGestureGuideItem("三指上滑 / 下滑", "快速呼出 / 收起屏幕键盘"),
        ),
      ),
    )
  }

  return listOf(
    TouchpadGestureGuideGroup(
      title = "单指操作",
      items = listOf(
        TouchpadGestureGuideItem("单指滑动", "移动鼠标光标"),
        TouchpadGestureGuideItem("单指轻点", "鼠标左键点击"),
        TouchpadGestureGuideItem("长按后滑动", "按下左键并拖动选中文本"),
      ),
    ),
    TouchpadGestureGuideGroup(
      title = "双指手势",
      items = listOf(
        TouchpadGestureGuideItem("双指轻点", "复制或粘贴"),
        TouchpadGestureGuideItem("双指上下滑动", "滚动历史命令"),
        TouchpadGestureGuideItem("双指捏合 / 张开", "实时放大或缩小字号"),
      ),
    ),
    TouchpadGestureGuideGroup(
      title = "三指与鼠标按键",
      items = listOf(
        if (threeFingerDragEnabled) {
          TouchpadGestureGuideItem("三指滑动", "按住左键拖动选中文本")
        } else {
          TouchpadGestureGuideItem("三指左 / 右滑", "切换下一个 / 上一个标签页")
        },
        TouchpadGestureGuideItem("悬浮鼠标按键", "在屏幕底部显示悬浮鼠标按键"),
      ),
    ),
  )
}

private enum class TerminalControlPanelPage {
  HOME,
  DISPLAY,
  NOTIFY,
  FONT_LATIN,
  FONT_CJK,
  INPUT,
  NETWORK,
  SESSION,
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun TerminalControlPanelCard(
  hostDisplayName: String,
  routeBadge: String,
  isConnected: Boolean,
  tabCount: Int,
  activeTitle: String,
  activeColsRows: Pair<Int, Int>,
  profile: ConnectionProfile,
  relayPool: List<RelayPoolEntry> = emptyList(),
  networkSnapshot: TunnelStatusSnapshot? = null,
  networkRxBps: Long = 0L,
  networkTxBps: Long = 0L,
  networkStartedAtMs: Long = 0L,
  networkNotice: String? = null,
  isDarwinHost: Boolean = false,
  isLinuxHost: Boolean = false,
  settings: TerminalUiSettings,
  activeColorScheme: TerminalColorSchemePreset,
  fontCatalogVersion: Int = 0,
  fontImporting: Boolean = false,
  a11yEnabled: Boolean,
  a11yBypassed: Boolean,
  multiControlEnabled: Boolean,
  keyboardActive: Boolean,
  preferredScreenKeyboard: PreferredScreenKeyboard,
  panelWidth: Dp,
  panelMaxHeight: Dp,
  isInteractive: Boolean,
  modifier: Modifier = Modifier,
  onDismissPanel: () -> Unit,
  onDetachAndExit: () -> Unit,
  onToggleKeyboard: () -> Unit,
  onSelectPreferredScreenKeyboard: (PreferredScreenKeyboard) -> Unit,
  onUpdateSettings: (TerminalUiSettings) -> Unit,
  onImportFont: (forLatin: Boolean) -> Unit = {},
  onDeleteImportedFont: (fileName: String) -> Unit = {},
  onSendCtrlC: () -> Unit,
  onCopySelection: () -> Unit,
  onPasteClipboard: () -> Unit,
  onSelectAll: () -> Unit,
  onSyncRemoteSessions: () -> Unit,
  onSwitchRoute: (kind: String, addr: String) -> Unit = { _, _ -> },
  onQuickSwitchTransport: (TransportMode) -> Boolean = { false },
  onReconnectTunnel: () -> Unit = {},
  onApplyNetworkConfig: (
    transportMode: TransportMode,
    autoSwitchRelay: Boolean,
    relayPoolIds: List<String>,
    reconnectNow: Boolean,
  ) -> Unit = { _, _, _, _ -> },
  onOpenCredentialManager: () -> Unit,
  onOpenForceLogonDialog: () -> Unit,
  onOpenGestureGuide: () -> Unit,
  onOpenShortcutEditor: () -> Unit,
  onOpenAccessibilityGuide: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
) {
  var panelPage by remember { mutableStateOf(TerminalControlPanelPage.HOME) }
  var expandProtocolConfig by remember { mutableStateOf(false) }
  val initialPoolIds = remember(profile.id, profile.relayPoolIds, relayPool) {
    filterValidRelayPoolIds(profile.relayPoolIds, relayPool)
  }
  var pendingTransportMode by remember(profile.id, profile.transportMode) {
    mutableStateOf(
      if (profile.transportMode == TransportMode.RELAY_ONLY) TransportMode.RELAY_ONLY else TransportMode.P2P_FIRST,
    )
  }
  var pendingAutoSwitchRelay by remember(profile.id, profile.autoSwitchRelay) {
    mutableStateOf(profile.autoSwitchRelay)
  }
  var pendingRelayPoolIds by remember(profile.id, initialPoolIds) {
    mutableStateOf(initialPoolIds)
  }
  val hasNetworkPendingChanges =
    pendingTransportMode != (if (profile.transportMode == TransportMode.RELAY_ONLY) TransportMode.RELAY_ONLY else TransportMode.P2P_FIRST) ||
      pendingRelayPoolIds != initialPoolIds
  val hasLegacyFallbackRelay = relayPool.isEmpty() && profile.tunnelServer.isNotBlank()
  val networkPendingBlocker: String? = when {
    pendingTransportMode == TransportMode.RELAY_ONLY && pendingRelayPoolIds.isEmpty() && !hasLegacyFallbackRelay ->
      "「中继模式」下至少选择一个中转节点"
    pendingRelayPoolIds.isEmpty() && !hasLegacyFallbackRelay && profile.tunnelToken.isBlank() ->
      "未配对主机需至少选择一个中转节点"
    else -> null
  }
  var fontSearchQuery by remember { mutableStateOf("") }
  var fontCatalog by remember { mutableStateOf<TerminalFontCatalog?>(null) }
  var fontCatalogLoading by remember { mutableStateOf(false) }
  val panelContext = LocalContext.current
  val latinFontLabel by produceState(
    initialValue = if (settings.termFontLatin.isBlank()) "自动 (JetBrains Mono)" else "自定义字体",
    settings.termFontLatin,
    fontCatalogVersion,
  ) {
    value = withContext(Dispatchers.IO) {
      TerminalFontManager.displayLabelForSpec(panelContext, settings.termFontLatin, isLatin = true)
    }
  }
  val cjkFontLabel by produceState(
    initialValue = if (settings.termFontCjk.isBlank()) "自动（默认）" else "自定义字体",
    settings.termFontCjk,
    fontCatalogVersion,
  ) {
    value = withContext(Dispatchers.IO) {
      TerminalFontManager.displayLabelForSpec(panelContext, settings.termFontCjk, isLatin = false)
    }
  }
  val isFontPickerPage = panelPage == TerminalControlPanelPage.FONT_LATIN || panelPage == TerminalControlPanelPage.FONT_CJK
  LaunchedEffect(isFontPickerPage, fontCatalogVersion) {
    if (!isFontPickerPage) return@LaunchedEffect
    fontCatalogLoading = true
    fontCatalog = withContext(Dispatchers.IO) {
      TerminalFontManager.loadCatalog(panelContext)
    }
    fontCatalogLoading = false
  }
  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  var pendingSensitivity by remember(settings.mouseSensitivity) {
    mutableFloatStateOf(settings.mouseSensitivity.coerceIn(0.2f, 2.5f))
  }
  var pendingPhysicalSensitivity by remember(settings.physicalMouseSensitivity) {
    mutableFloatStateOf(settings.physicalMouseSensitivity.coerceIn(0.2f, 2.5f))
  }
  val panelSurfaceColor = if (LocalLdqPalette.current.isLight) Color(0xF7FFFFFF) else Color(0xF5111116)

  Surface(
    modifier = modifier
      .width(panelWidth)
      .heightIn(max = panelMaxHeight)
      .pointerInput(isInteractive) {
        if (isInteractive) {
          detectTapGestures { /* absorb taps on panel card background */ }
        }
      },
    shape = RoundedCornerShape(18.dp),
    color = panelSurfaceColor,
    border = BorderStroke(1.dp, BorderStrong.copy(alpha = 0.88f)),
    shadowElevation = 0.dp,
  ) {
    Column(modifier = Modifier.fillMaxWidth()) {
      Row(
        modifier = Modifier
          .fillMaxWidth()
          .padding(start = 14.dp, end = 8.dp, top = 10.dp, bottom = 10.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        if (panelPage == TerminalControlPanelPage.HOME) {
          Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
          ) {
            Row(
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
              StatusDot(color = if (isConnected) StatusSuccess else StatusWarning)
              Text(
                text = hostDisplayName.ifBlank { "远程终端" },
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
              )
              if (routeBadge.isNotBlank()) {
                MinimalTag(text = routeBadge, textColor = TextSecondary)
              }
            }
            val touchLabel = if (settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) {
              "全屏触控板"
            } else {
              "原生触控"
            }
            val mouseHint = if (hasPhysicalMouse) {
              if (settings.usePointerCapture) " · 沉浸式鼠标" else " · 原生鼠标"
            } else {
              ""
            }
            Text(
              text = "$touchLabel$mouseHint · $tabCount 个标签页 · ${activeColsRows.first}×${activeColsRows.second}",
              style = MaterialTheme.typography.labelSmall,
              color = TextSecondary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
        } else {
          val pageTitle = when (panelPage) {
            TerminalControlPanelPage.HOME -> ""
            TerminalControlPanelPage.DISPLAY -> "显示与外观"
            TerminalControlPanelPage.NOTIFY -> "通知提醒"
            TerminalControlPanelPage.FONT_LATIN -> "英文字体"
            TerminalControlPanelPage.FONT_CJK -> "中文字体"
            TerminalControlPanelPage.INPUT -> "键鼠与触控"
            TerminalControlPanelPage.NETWORK -> "网络与线路"
            TerminalControlPanelPage.SESSION -> "账户与会话"
          }
          Row(
            modifier = Modifier
              .weight(1f)
              .clip(RoundedCornerShape(8.dp))
              .clickable {
                panelPage = if (isFontPickerPage) {
                  fontSearchQuery = ""
                  TerminalControlPanelPage.DISPLAY
                } else {
                  TerminalControlPanelPage.HOME
                }
              }
              .padding(vertical = 4.dp, horizontal = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
          ) {
            MinimalVectorIcon(
              glyph = MinimalGlyph.CHEVRON_LEFT,
              tint = TextPrimary,
              modifier = Modifier.size(16.dp),
            )
            Text(
              text = pageTitle,
              style = MaterialTheme.typography.titleSmall,
              fontWeight = FontWeight.SemiBold,
              color = TextPrimary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
        }
        TextButton(
          onClick = onDismissPanel,
          contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
        ) {
          Text("收起", color = TextSecondary, maxLines = 1, softWrap = false)
        }
      }

      HorizontalDivider(color = HairlineBorder)

      Box(modifier = Modifier.weight(1f, fill = false)) {
        if (isFontPickerPage) {
          val isLatin = panelPage == TerminalControlPanelPage.FONT_LATIN
          val selectedSpec = if (isLatin) settings.termFontLatin else settings.termFontCjk
          val importedList = if (isLatin) {
            fontCatalog?.importedLatinFonts.orEmpty()
          } else {
            fontCatalog?.importedCjkFonts.orEmpty()
          }
          val systemList = if (isLatin) {
            fontCatalog?.latinFonts.orEmpty()
          } else {
            fontCatalog?.cjkFonts.orEmpty()
          }
          TerminalFontPickerPage(
            isLatin = isLatin,
            selectedSpec = selectedSpec,
            searchQuery = fontSearchQuery,
            onSearchQueryChange = { fontSearchQuery = it },
            importedFonts = importedList,
            systemFonts = systemList,
            isLoading = fontCatalogLoading,
            isImporting = fontImporting,
            onImportClick = { onImportFont(isLatin) },
            onSelectSpec = { spec ->
              if (isLatin) {
                onUpdateSettings(settings.copy(termFontLatin = spec))
              } else {
                onUpdateSettings(settings.copy(termFontCjk = spec))
              }
            },
            onDeleteImported = onDeleteImportedFont,
          )
        } else {
          Column(
            modifier = Modifier
              .fillMaxWidth()
              .verticalScroll(rememberScrollState())
              .padding(horizontal = 12.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
          ) {
          Spacer(modifier = Modifier.height(2.dp))
          when (panelPage) {
            TerminalControlPanelPage.HOME -> {
              val tileContext = LocalContext.current
              val tileHaptic = LocalHapticFeedback.current
              val tileDensity = LocalDensity.current
              var tileOrder by remember {
                mutableStateOf(
                  mergeTerminalPanelTileOrder(loadTerminalPanelTileOrder(tileContext)),
                )
              }
              val tileSpacing = 6.dp
              val tileSpacingPx = with(tileDensity) { tileSpacing.toPx() }
              val autoScrollEdgePx = with(tileDensity) { 36.dp.toPx() }
              val autoScrollMaxStepPx = with(tileDensity) { 10.dp.toPx() }
              val tileScrollState = rememberScrollState()

              var rowViewportWidthPx by remember { mutableFloatStateOf(0f) }
              var draggingTileKind by remember { mutableStateOf<TerminalPanelTileKind?>(null) }
              var dragOffsetX by remember { mutableFloatStateOf(0f) }
              var dragPointerXInRow by remember { mutableFloatStateOf(0f) }
              var dragStartOrder by remember { mutableStateOf<List<TerminalPanelTileKind>?>(null) }

              val latestTileOrder by rememberUpdatedState(tileOrder)
              val latestIsConnected by rememberUpdatedState(isConnected)

              fun isTermTileEnabled(kind: TerminalPanelTileKind): Boolean = when (kind) {
                TerminalPanelTileKind.SYNC -> latestIsConnected
                else -> true
              }

              BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
                val tileWidth = computePanelQuickTileWidthDp(
                  availableWidthDp = maxWidth.value,
                  tileCount = tileOrder.size,
                  spacingDp = tileSpacing.value,
                  minTileWidthDp = 68f,
                ).dp
                val tileWidthPx = with(tileDensity) { tileWidth.toPx() }
                val tileStepPx = tileWidthPx + tileSpacingPx

                fun maybeSwapDraggedTermTile() {
                  val movingKind = draggingTileKind ?: return
                  val curOrder = latestTileOrder
                  val curIdx = curOrder.indexOf(movingKind)
                  if (curIdx < 0 || curOrder.size <= 1) return
                  val targetIdx = computeDeviceTileSwapTargetIndex(
                    currentIndex = curIdx,
                    itemWidthPx = tileWidthPx,
                    itemSpacingPx = tileSpacingPx,
                    dragOffsetX = dragOffsetX,
                    itemCount = curOrder.size,
                  )
                  if (targetIdx != curIdx) {
                    val targetKind = curOrder[targetIdx]
                    tileOrder = reorderTerminalPanelTileOrder(curOrder, movingKind, targetKind)
                    dragOffsetX -= (targetIdx - curIdx) * tileStepPx
                  }
                }

                LaunchedEffect(draggingTileKind, rowViewportWidthPx, tileStepPx) {
                  if (draggingTileKind == null) return@LaunchedEffect
                  while (draggingTileKind != null) {
                    withFrameNanos { }
                    if (tileScrollState.maxValue <= 0) continue
                    val delta = computeDeviceTileAutoScrollDeltaPx(
                      pointerXInRow = dragPointerXInRow,
                      rowWidthPx = rowViewportWidthPx,
                      edgePx = autoScrollEdgePx,
                      maxStepPx = autoScrollMaxStepPx,
                    )
                    if (delta != 0f) {
                      val consumed = tileScrollState.dispatchRawDelta(delta)
                      if (abs(consumed) > 0.01f) {
                        dragOffsetX += consumed
                        maybeSwapDraggedTermTile()
                      }
                    }
                  }
                }

                Box(
                  modifier = Modifier
                    .fillMaxWidth()
                    .onSizeChanged { rowViewportWidthPx = it.width.toFloat() }
                    .pointerInput(tileWidthPx, tileSpacingPx) {
                      detectDragGesturesAfterLongPress(
                        onDragStart = { startOffsetInBox ->
                          val curOrder = latestTileOrder
                          if (curOrder.size <= 1) return@detectDragGesturesAfterLongPress
                          val hitIdx = hitTestDeviceTileIndex(
                            xInContentPx = startOffsetInBox.x + tileScrollState.value,
                            itemWidthPx = tileWidthPx,
                            itemSpacingPx = tileSpacingPx,
                            itemCount = curOrder.size,
                          )
                          val hitKind = curOrder.getOrNull(hitIdx) ?: return@detectDragGesturesAfterLongPress
                          if (!isTermTileEnabled(hitKind)) return@detectDragGesturesAfterLongPress
                          tileHaptic.performHapticFeedback(HapticFeedbackType.LongPress)
                          draggingTileKind = hitKind
                          dragOffsetX = 0f
                          dragPointerXInRow = startOffsetInBox.x
                          dragStartOrder = curOrder
                        },
                        onDrag = { change, dragAmount ->
                          if (draggingTileKind == null) return@detectDragGesturesAfterLongPress
                          change.consume()
                          dragPointerXInRow = change.position.x
                          dragOffsetX += dragAmount.x
                          maybeSwapDraggedTermTile()
                        },
                        onDragEnd = {
                          val startOrder = dragStartOrder
                          val endOrder = latestTileOrder
                          draggingTileKind = null
                          dragOffsetX = 0f
                          dragStartOrder = null
                          if (startOrder != null && endOrder != startOrder) {
                            saveTerminalPanelTileOrder(tileContext, endOrder)
                          }
                        },
                        onDragCancel = {
                          val startOrder = dragStartOrder
                          draggingTileKind = null
                          dragOffsetX = 0f
                          dragStartOrder = null
                          if (startOrder != null) {
                            tileOrder = startOrder
                          }
                        },
                      )
                    },
                ) {
                  Row(
                    modifier = Modifier
                      .fillMaxWidth()
                      .mouseHorizontalScroll(tileScrollState, dragEnabled = draggingTileKind == null)
                      .horizontalScroll(tileScrollState, enabled = draggingTileKind == null),
                    horizontalArrangement = Arrangement.spacedBy(tileSpacing),
                  ) {
                    tileOrder.forEach { kind ->
                      key(kind) {
                        val isDraggingThis = draggingTileKind == kind
                        val tileModifier = Modifier
                          .width(tileWidth)
                          .zIndex(if (isDraggingThis) 10f else 0f)
                          .graphicsLayer {
                            if (isDraggingThis) {
                              translationX = dragOffsetX
                              scaleX = 1.04f
                              scaleY = 1.04f
                              shadowElevation = 14f
                              alpha = 0.94f
                            }
                          }
                        when (kind) {
                          TerminalPanelTileKind.EXIT -> PanelQuickTile(
                            label = "后台退出",
                            glyph = MinimalGlyph.POWER,
                            danger = true,
                            isDragging = isDraggingThis,
                            onClick = {
                              onDismissPanel()
                              onDetachAndExit()
                            },
                            modifier = tileModifier,
                          )
                          TerminalPanelTileKind.KEYBOARD -> PanelQuickTile(
                            label = if (keyboardActive) "收起键盘" else "屏幕键盘",
                            glyph = MinimalGlyph.KEYBOARD,
                            active = keyboardActive,
                            isDragging = isDraggingThis,
                            onClick = {
                              onDismissPanel()
                              onToggleKeyboard()
                            },
                            modifier = tileModifier,
                          )
                          TerminalPanelTileKind.TOUCH_MODE -> {
                            val isTouchpad = settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD
                            PanelQuickTile(
                              label = if (isTouchpad) "触控板" else "原生触控",
                              glyph = MinimalGlyph.NAV_INPUT,
                              active = isTouchpad,
                              isDragging = isDraggingThis,
                              onClick = {
                                val nextMode = if (isTouchpad) {
                                  TouchInputMode.DIRECT_TOUCH
                                } else {
                                  TouchInputMode.FULLSCREEN_TOUCHPAD
                                }
                                onUpdateSettings(settings.copy(touchInputMode = nextMode))
                              },
                              modifier = tileModifier,
                            )
                          }
                          TerminalPanelTileKind.SYNC -> PanelQuickTile(
                            label = "同步会话",
                            glyph = MinimalGlyph.REFRESH,
                            enabled = isConnected,
                            isDragging = isDraggingThis,
                            onClick = {
                              onDismissPanel()
                              onSyncRemoteSessions()
                            },
                            modifier = tileModifier,
                          )
                        }
                      }
                    }
                  }
                }
              }

              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
                color = SurfaceSubtle,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                Row(
                  modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 10.dp, vertical = 10.dp),
                  horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                  PanelActionChip(
                    label = "Ctrl+C",
                    enabled = isConnected,
                    onClick = {
                      onDismissPanel()
                      onSendCtrlC()
                    },
                    modifier = Modifier.weight(1f),
                  )
                  PanelActionChip(
                    label = "复制",
                    onClick = {
                      onDismissPanel()
                      onCopySelection()
                    },
                    modifier = Modifier.weight(1f),
                  )
                  PanelActionChip(
                    label = "粘贴",
                    enabled = isConnected,
                    onClick = {
                      onDismissPanel()
                      onPasteClipboard()
                    },
                    modifier = Modifier.weight(1f),
                  )
                  PanelActionChip(
                    label = "全选",
                    onClick = {
                      onDismissPanel()
                      onSelectAll()
                    },
                    modifier = Modifier.weight(1f),
                  )
                }
              }

              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
                color = SurfaceSubtle,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 2.dp)) {
                  PanelNavRow(
                    title = "显示与外观",
                    value = "${formatTerminalFontSizePt(settings.fontSizePt)} · ${activeColorScheme.name}",
                    leadingGlyph = MinimalGlyph.NAV_DISPLAY,
                    onClick = { panelPage = TerminalControlPanelPage.DISPLAY },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "通知提醒",
                    value = formatTerminalNotifySummary(settings),
                    leadingGlyph = MinimalGlyph.NAV_NOTIFY,
                    onClick = { panelPage = TerminalControlPanelPage.NOTIFY },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "键鼠与触控",
                    value = if (settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) "触控板" else "原生触控",
                    leadingGlyph = MinimalGlyph.NAV_INPUT,
                    onClick = { panelPage = TerminalControlPanelPage.INPUT },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "网络与线路",
                    value = routeBadge.ifBlank { if (isConnected) "已连接" else "未连接" },
                    leadingGlyph = MinimalGlyph.NAV_NETWORK,
                    onClick = { panelPage = TerminalControlPanelPage.NETWORK },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "账户与会话",
                    leadingGlyph = MinimalGlyph.NAV_SECURITY,
                    onClick = { panelPage = TerminalControlPanelPage.SESSION },
                  )
                }
              }
            }

            TerminalControlPanelPage.DISPLAY -> {
              PanelSectionCard(title = "字体与光标") {
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = "终端字号",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  Row(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    MinimalChip(
                      label = "A-",
                      selected = false,
                      enabled = settings.fontSizePt > 5.01f,
                      onClick = {
                        onUpdateSettings(settings.copy(fontSizePt = sanitizeTerminalFontSizePt(settings.fontSizePt - 0.5f)))
                      },
                    )
                    Text(
                      text = formatTerminalFontSizePt(settings.fontSizePt),
                      style = MaterialTheme.typography.labelMedium,
                      fontFamily = FontFamily.Monospace,
                      color = TextPrimary,
                    )
                    MinimalChip(
                      label = "A+",
                      selected = false,
                      enabled = settings.fontSizePt < 23.99f,
                      onClick = {
                        onUpdateSettings(settings.copy(fontSizePt = sanitizeTerminalFontSizePt(settings.fontSizePt + 0.5f)))
                      },
                    )
                  }
                }
                MinimalSlider(
                  value = settings.fontSizePt,
                  onValueChange = { raw ->
                    val next = sanitizeTerminalFontSizePt(raw)
                    if (kotlin.math.abs(next - settings.fontSizePt) >= 0.001f) {
                      onUpdateSettings(settings.copy(fontSizePt = next))
                    }
                  },
                  valueRange = 5.0f..24.0f,
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = "行高",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  Row(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    MinimalChip(
                      label = "−",
                      selected = false,
                      enabled = settings.lineHeight <= 0f || settings.lineHeight > 0.905f,
                      onClick = {
                        val base = if (settings.lineHeight > 0f) settings.lineHeight else 1.30f
                        val snapped = (base * 20f).roundToInt() / 20f
                        onUpdateSettings(
                          settings.copy(lineHeight = sanitizeTerminalLineHeight((snapped - 0.05f).coerceAtLeast(0.90f))),
                        )
                      },
                    )
                    Text(
                      text = formatTerminalLineHeight(settings.lineHeight),
                      style = MaterialTheme.typography.labelMedium,
                      fontFamily = if (settings.lineHeight > 0f) FontFamily.Monospace else FontFamily.Default,
                      color = TextPrimary,
                      modifier = Modifier
                        .clip(RoundedCornerShape(6.dp))
                        .clickable(enabled = settings.lineHeight > 0f) {
                          onUpdateSettings(settings.copy(lineHeight = 0f))
                        }
                        .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                    MinimalChip(
                      label = "+",
                      selected = false,
                      enabled = settings.lineHeight <= 0f || settings.lineHeight < 2.195f,
                      onClick = {
                        val base = if (settings.lineHeight > 0f) settings.lineHeight else 1.30f
                        val snapped = (base * 20f).roundToInt() / 20f
                        onUpdateSettings(
                          settings.copy(lineHeight = sanitizeTerminalLineHeight((snapped + 0.05f).coerceAtMost(2.20f))),
                        )
                      },
                    )
                  }
                }
                MinimalSlider(
                  value = if (settings.lineHeight > 0f) settings.lineHeight else 1.30f,
                  onValueChange = { raw ->
                    val next = sanitizeTerminalLineHeight(raw)
                    if (kotlin.math.abs(next - settings.lineHeight) >= 0.001f) {
                      onUpdateSettings(settings.copy(lineHeight = next))
                    }
                  },
                  valueRange = 0.90f..2.20f,
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = "单元格宽度",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  Row(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    MinimalChip(
                      label = "−",
                      selected = false,
                      enabled = settings.cellWidth <= 0f || settings.cellWidth > 0.465f,
                      onClick = {
                        val base = if (settings.cellWidth > 0f) settings.cellWidth else 0.60f
                        val snapped = (base * 50f).roundToInt() / 50f
                        onUpdateSettings(
                          settings.copy(cellWidth = sanitizeTerminalCellWidth((snapped - 0.02f).coerceAtLeast(0.46f))),
                        )
                      },
                    )
                    Text(
                      text = formatTerminalCellWidth(settings.cellWidth),
                      style = MaterialTheme.typography.labelMedium,
                      fontFamily = if (settings.cellWidth > 0f) FontFamily.Monospace else FontFamily.Default,
                      color = TextPrimary,
                      modifier = Modifier
                        .clip(RoundedCornerShape(6.dp))
                        .clickable(enabled = settings.cellWidth > 0f) {
                          onUpdateSettings(settings.copy(cellWidth = 0f))
                        }
                        .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                    MinimalChip(
                      label = "+",
                      selected = false,
                      enabled = settings.cellWidth <= 0f || settings.cellWidth < 0.895f,
                      onClick = {
                        val base = if (settings.cellWidth > 0f) settings.cellWidth else 0.60f
                        val snapped = (base * 50f).roundToInt() / 50f
                        onUpdateSettings(
                          settings.copy(cellWidth = sanitizeTerminalCellWidth((snapped + 0.02f).coerceAtMost(0.90f))),
                        )
                      },
                    )
                  }
                }
                MinimalSlider(
                  value = if (settings.cellWidth > 0f) settings.cellWidth else 0.60f,
                  onValueChange = { raw ->
                    val next = sanitizeTerminalCellWidth(raw)
                    if (kotlin.math.abs(next - settings.cellWidth) >= 0.001f) {
                      onUpdateSettings(settings.copy(cellWidth = next))
                    }
                  },
                  valueRange = 0.46f..0.90f,
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                PanelNavRow(
                  title = "英文字体",
                  value = latinFontLabel,
                  onClick = {
                    fontSearchQuery = ""
                    panelPage = TerminalControlPanelPage.FONT_LATIN
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                PanelNavRow(
                  title = "中文字体",
                  value = cjkFontLabel,
                  onClick = {
                    fontSearchQuery = ""
                    panelPage = TerminalControlPanelPage.FONT_CJK
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Text(
                  text = "光标样式",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextPrimary,
                )
                SegmentedControl(
                  options = listOf("竖线", "方块", "下划线"),
                  selectedIndex = when (settings.cursorStyle) {
                    "block" -> 1
                    "underline" -> 2
                    else -> 0
                  },
                  onSelect = { idx ->
                    val style = when (idx) {
                      1 -> "block"
                      2 -> "underline"
                      else -> "bar"
                    }
                    onUpdateSettings(settings.copy(cursorStyle = style))
                  },
                  modifier = Modifier.fillMaxWidth(),
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "命令历史预测",
                  subtitle = "Bash/Zsh/CMD 右侧灰字提示，→ 或点击灰字补全，Ctrl+→ 逐词",
                  checked = settings.inlineSuggestEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(inlineSuggestEnabled = it)) },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = "鼠标指针缩放",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  Text(
                    text = "${settings.cursorScalePercent}%",
                    style = MaterialTheme.typography.labelMedium,
                    fontFamily = FontFamily.Monospace,
                    color = TextSecondary,
                  )
                }
                MinimalSlider(
                  value = settings.cursorScalePercent.toFloat(),
                  onValueChange = { raw ->
                    val snapped = ((raw / 25f).roundToInt() * 25).coerceIn(100, 300)
                    if (snapped != settings.cursorScalePercent) {
                      onUpdateSettings(settings.copy(cursorScalePercent = snapped))
                    }
                  },
                  valueRange = 100f..300f,
                )
              }

              PanelSectionCard(title = "终端外观与配色") {
                SegmentedControl(
                  options = listOf("跟随应用", "深色", "浅色"),
                  selectedIndex = when (settings.themeOverride) {
                    "dark" -> 1
                    "light" -> 2
                    else -> 0
                  },
                  onSelect = { idx ->
                    val currentPreset = TerminalColorSchemes.findById(settings.colorSchemeId)
                    val nextSettings = when (idx) {
                      1 -> settings.copy(
                        themeOverride = "dark",
                        colorSchemeId = if (currentPreset != null && !currentPreset.isLight) currentPreset.id else TerminalColorSchemes.ID_AUTO,
                      )
                      2 -> settings.copy(
                        themeOverride = "light",
                        colorSchemeId = if (currentPreset != null && currentPreset.isLight) currentPreset.id else TerminalColorSchemes.ID_AUTO,
                      )
                      else -> settings.copy(
                        themeOverride = "follow",
                        colorSchemeId = TerminalColorSchemes.ID_AUTO,
                      )
                    }
                    onUpdateSettings(nextSettings)
                  },
                  modifier = Modifier.fillMaxWidth(),
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = "配色预设",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  Text(
                    text = activeColorScheme.name,
                    style = MaterialTheme.typography.labelSmall,
                    color = TextSecondary,
                  )
                }
                Text(
                  text = "深色主题",
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
                ColorSchemePresetGrid(
                  presets = TerminalColorSchemes.darkPresets,
                  selectedId = activeColorScheme.id,
                  accentColor = AccentCool,
                  onSelect = { preset ->
                    onUpdateSettings(
                      settings.copy(
                        colorSchemeId = preset.id,
                        themeOverride = "dark",
                      ),
                    )
                  },
                )
                Text(
                  text = "浅色主题",
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
                ColorSchemePresetGrid(
                  presets = TerminalColorSchemes.lightPresets,
                  selectedId = activeColorScheme.id,
                  accentColor = AccentCool,
                  onSelect = { preset ->
                    onUpdateSettings(
                      settings.copy(
                        colorSchemeId = preset.id,
                        themeOverride = "light",
                      ),
                    )
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                  Text(
                    text = "对比度增强",
                    style = MaterialTheme.typography.bodySmall,
                    color = TextPrimary,
                  )
                  SegmentedControl(
                    options = listOf("关闭", "适中", "强"),
                    selectedIndex = when (settings.contrastBoost) {
                      "off" -> 0
                      "high" -> 2
                      else -> 1
                    },
                    onSelect = { idx ->
                      val next = when (idx) {
                        0 -> "off"
                        2 -> "high"
                        else -> "balanced"
                      }
                      onUpdateSettings(settings.copy(contrastBoost = next))
                    },
                  )
                  Text(
                    text = "适中 3.0:1，强 4.5:1",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                }
              }
            }

            TerminalControlPanelPage.NOTIFY -> {
              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
                color = SurfaceSubtle,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                  MinimalSwitchRow(
                    title = "终端通知提醒",
                    subtitle = "接收终端程序发送的进度与完成提醒",
                    checked = settings.notifyEnabled,
                    onCheckedChange = { onUpdateSettings(settings.copy(notifyEnabled = it)) },
                  )
                }
              }

              PanelSectionCard(title = "提醒方式") {
                MinimalSwitchRow(
                  title = "震动提醒",
                  subtitle = "收到终端通知时触发轻量震动反馈",
                  checked = settings.notifyAttention,
                  enabled = settings.notifyEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(notifyAttention = it)) },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "后台系统通知",
                  subtitle = "应用切至后台时推送系统通知，点击直达标签",
                  checked = settings.notifyDesktop,
                  enabled = settings.notifyEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(notifyDesktop = it)) },
                )
                if (settings.notifyEnabled && settings.notifyDesktop &&
                  !areAndroidSystemNotificationsAvailable(panelContext)
                ) {
                  Row(
                    modifier = Modifier
                      .fillMaxWidth()
                      .clip(RoundedCornerShape(8.dp))
                      .background(StatusWarning.copy(alpha = 0.12f))
                      .border(1.dp, StatusWarning.copy(alpha = 0.35f), RoundedCornerShape(8.dp))
                      .padding(horizontal = 10.dp, vertical = 7.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    Text(
                      text = "未开启系统通知权限",
                      style = MaterialTheme.typography.labelSmall,
                      color = StatusWarning,
                      modifier = Modifier.weight(1f),
                    )
                    TextButton(
                      onClick = { openAppNotificationSettings(panelContext) },
                      contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                    ) {
                      Text("前往开启", style = MaterialTheme.typography.labelSmall, color = StatusWarning)
                    }
                  }
                }
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "标签页未读标记",
                  subtitle = "在非当前标签页显示未读提醒圆点",
                  checked = settings.notifyTabBadge,
                  enabled = settings.notifyEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(notifyTabBadge = it)) },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "通知提示音",
                  subtitle = "后台收到提醒时播放系统提示音",
                  checked = settings.notifySound,
                  enabled = settings.notifyEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(notifySound = it)) },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Text(
                  text = "触发来源",
                  style = MaterialTheme.typography.labelSmall,
                  color = TextSecondary,
                )
                MinimalSwitchRow(
                  title = "响应 BEL 响铃",
                  subtitle = "兼容传统 \\a 响铃提醒",
                  checked = settings.notifyOnBell,
                  enabled = settings.notifyEnabled,
                  onCheckedChange = { onUpdateSettings(settings.copy(notifyOnBell = it)) },
                )
              }

              Text(
                text = "支持 BEL、OSC 9、OSC 99、OSC 777 终端通知协议；重连回放历史输出不会误触提醒。",
                style = MaterialTheme.typography.labelSmall,
                color = TextMuted,
                modifier = Modifier.padding(horizontal = 2.dp),
              )
            }

            TerminalControlPanelPage.INPUT -> {
              PanelSectionCard(title = "触控") {
                SegmentedControl(
                  options = listOf("原生触控", "全屏触控板"),
                  selectedIndex = if (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH) 0 else 1,
                  onSelect = { idx ->
                    val nextMode = if (idx == 0) TouchInputMode.DIRECT_TOUCH else TouchInputMode.FULLSCREEN_TOUCHPAD
                    onUpdateSettings(settings.copy(touchInputMode = nextMode))
                  },
                  modifier = Modifier.fillMaxWidth(),
                )
                if (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH) {
                  Text(
                    text = "单指滚动、长按拖动划词、双指缩放字号、三指左右划切换标签页",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "操作指南",
                    value = "查看原生触控手势",
                    onClick = onOpenGestureGuide,
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "自然滚动",
                    subtitle = "滑动方向与终端内容滚动方向一致",
                    checked = settings.naturalScroll,
                    onCheckedChange = { onUpdateSettings(settings.copy(naturalScroll = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  TuiWheelLinesRow(
                    value = settings.tuiWheelLines,
                    onSelect = { onUpdateSettings(settings.copy(tuiWheelLines = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "选中文本时复制",
                    subtitle = "选中文本后直接写入剪贴板",
                    checked = settings.autoCopySelection,
                    onCheckedChange = { onUpdateSettings(settings.copy(autoCopySelection = it)) },
                  )
                } else {
                  PanelNavRow(
                    title = "操作指南",
                    value = "查看全屏触控板手势",
                    onClick = onOpenGestureGuide,
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "自然滚动",
                    subtitle = "双指滑动方向与终端输出滚动方向一致",
                    checked = settings.naturalScroll,
                    onCheckedChange = { onUpdateSettings(settings.copy(naturalScroll = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  TuiWheelLinesRow(
                    value = settings.tuiWheelLines,
                    onSelect = { onUpdateSettings(settings.copy(tuiWheelLines = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "三指拖移",
                    subtitle = "三指滑动直接按住左键拖拽框选文本",
                    checked = settings.threeFingerDrag,
                    onCheckedChange = { onUpdateSettings(settings.copy(threeFingerDrag = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "指针加速",
                    subtitle = "慢滑精准定位字符，快滑轻松跨屏",
                    checked = settings.pointerAcceleration,
                    onCheckedChange = { onUpdateSettings(settings.copy(pointerAcceleration = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  MinimalSwitchRow(
                    title = "显示鼠标按键",
                    subtitle = if (settings.showTouchpadMouseButtons) {
                      "底部显示左/右键 · 按住搭配触控板滑动划词 · 长按可拖动位置"
                    } else {
                      "开启后在屏幕底部显示悬浮鼠标左键与右键"
                    },
                    checked = settings.showTouchpadMouseButtons,
                    onCheckedChange = { onUpdateSettings(settings.copy(showTouchpadMouseButtons = it)) },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  val sensTenths = (pendingSensitivity * 10f).roundToInt().coerceIn(2, 25)
                  Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row(
                      modifier = Modifier.fillMaxWidth(),
                      horizontalArrangement = Arrangement.SpaceBetween,
                      verticalAlignment = Alignment.CenterVertically,
                    ) {
                      Text(
                        text = "触控板指针灵敏度",
                        style = MaterialTheme.typography.bodySmall,
                        color = TextPrimary,
                      )
                      Text(
                        text = "${sensTenths / 10}.${sensTenths % 10}x",
                        style = MaterialTheme.typography.labelMedium,
                        fontFamily = FontFamily.Monospace,
                        color = TextSecondary,
                      )
                    }
                    MinimalSlider(
                      value = pendingSensitivity,
                      onValueChange = { pendingSensitivity = ((it * 10f).roundToInt() / 10f).coerceIn(0.2f, 2.5f) },
                      onValueChangeFinished = {
                        if (pendingSensitivity != settings.mouseSensitivity) {
                          onUpdateSettings(settings.copy(mouseSensitivity = pendingSensitivity))
                        }
                      },
                      valueRange = 0.2f..2.5f,
                    )
                  }
                }
              }

              PanelSectionCard(title = "屏幕键盘") {
                SegmentedControl(
                  options = listOf("系统键盘", "电脑键盘"),
                  selectedIndex = if (preferredScreenKeyboard == PreferredScreenKeyboard.PC) 1 else 0,
                  onSelect = { idx ->
                    onSelectPreferredScreenKeyboard(
                      if (idx == 1) PreferredScreenKeyboard.PC else PreferredScreenKeyboard.SYSTEM,
                    )
                  },
                  modifier = Modifier.fillMaxWidth(),
                )
                Text(
                  text = if (preferredScreenKeyboard == PreferredScreenKeyboard.PC) {
                    "点击悬浮键盘按钮时弹出电脑键盘，支持完整物理键位与组合键"
                  } else {
                    "点击悬浮键盘按钮时弹出手机系统输入法与终端快捷工具栏"
                  },
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "自动弹出屏幕键盘",
                  subtitle = "轻点终端或双击标签页标题时自动弹出首选键盘",
                  checked = settings.tapOpensKeyboard,
                  onCheckedChange = { onUpdateSettings(settings.copy(tapOpensKeyboard = it)) },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                PanelNavRow(
                  title = "自定义快捷栏",
                  value = "定制常用符号与组合键",
                  onClick = onOpenShortcutEditor,
                )
              }

              PanelSectionCard(title = "外设") {
                PeripheralGroupHeader(
                  label = "键盘",
                  devices = connectedPeripherals.keyboards,
                  emptyText = "未检测到有线或蓝牙键盘",
                )
                MinimalSwitchRow(
                  title = "全键盘按键拦截",
                  subtitle = when {
                    !settings.interceptSystemKeys -> "仅发送普通按键，Win / Alt+Tab 交由本机系统处理"
                    !a11yEnabled -> "已开启，需启用无障碍服务以接管 Win / Alt+Tab 切换标签页"
                    a11yBypassed || multiControlEnabled -> "已开启，待无障碍服务恢复接管"
                    else -> "终端焦点下接管物理键盘输入（Alt+Tab 切换标签页、屏蔽 Win 误触）"
                  },
                  checked = settings.interceptSystemKeys,
                  onCheckedChange = { enabled ->
                    onUpdateSettings(settings.copy(interceptSystemKeys = enabled))
                    if (enabled && !a11yEnabled) {
                      if (shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false)) {
                        onOpenAccessibilityGuide()
                      } else {
                        onOpenAccessibilitySettings()
                      }
                    }
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                MinimalSwitchRow(
                  title = "内置中文输入法",
                  subtitle = "物理键盘直连雾凇拼音，光标旁悬浮候选框，单按 Shift / Ctrl+Space 切中英",
                  checked = settings.builtinChineseImeEnabled,
                  onCheckedChange = { enabled ->
                    onUpdateSettings(settings.copy(builtinChineseImeEnabled = enabled))
                  },
                )
                if (settings.builtinChineseImeEnabled) {
                  Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(
                      text = "输入方案",
                      style = MaterialTheme.typography.bodySmall,
                      color = TextSecondary,
                    )
                    Row(
                      modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState()),
                      horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      RimeSchemaCatalog.ALL.forEach { schema ->
                        MinimalChip(
                          label = schema.shortLabel,
                          selected = settings.rimeSchemaId == schema.id,
                          onClick = {
                            onUpdateSettings(settings.copy(rimeSchemaId = schema.id))
                          },
                        )
                      }
                    }
                    MinimalSwitchRow(
                      title = "中文标点",
                      subtitle = "关闭后中文模式下直接输出英文标点（快捷键 Ctrl+.）",
                      checked = !settings.rimeAsciiPunct,
                      onCheckedChange = { zhPunct ->
                        onUpdateSettings(settings.copy(rimeAsciiPunct = !zhPunct))
                      },
                    )
                    Text(
                      text = "Shift / Ctrl+Space 切中英 · -/= 或 PgUp/PgDn 翻页 · 1-9 选词 · Enter 上屏英文 · Esc 取消",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                  }
                }
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                PeripheralGroupHeader(
                  label = "鼠标 / 触控板",
                  devices = connectedPeripherals.mice,
                  emptyText = "未检测到有线或蓝牙鼠标 / 触控板",
                )
                MinimalSwitchRow(
                  title = "沉浸式鼠标",
                  subtitle = "锁定光标，隐藏系统指针，防止滑至屏幕边缘误触系统手势",
                  checked = settings.usePointerCapture,
                  onCheckedChange = { enabled ->
                    onUpdateSettings(settings.copy(usePointerCapture = enabled))
                  },
                )
                val physSensTenths = (pendingPhysicalSensitivity * 10f).roundToInt().coerceIn(2, 25)
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                  Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    Text(
                      text = "物理鼠标指针灵敏度",
                      style = MaterialTheme.typography.bodySmall,
                      color = if (settings.usePointerCapture) TextPrimary else TextMuted,
                    )
                    Text(
                      text = "${physSensTenths / 10}.${physSensTenths % 10}x",
                      style = MaterialTheme.typography.labelMedium,
                      fontFamily = FontFamily.Monospace,
                      color = if (settings.usePointerCapture) TextSecondary else TextMuted,
                    )
                  }
                  MinimalSlider(
                    value = pendingPhysicalSensitivity,
                    enabled = settings.usePointerCapture,
                    onValueChange = {
                      pendingPhysicalSensitivity = ((it * 10f).roundToInt() / 10f).coerceIn(0.2f, 2.5f)
                    },
                    onValueChangeFinished = {
                      if (pendingPhysicalSensitivity != settings.physicalMouseSensitivity) {
                        onUpdateSettings(settings.copy(physicalMouseSensitivity = pendingPhysicalSensitivity))
                      }
                    },
                    valueRange = 0.2f..2.5f,
                  )
                }
                if (!settings.usePointerCapture) {
                  Text(
                    text = "当前为标准鼠标绝对定位，开启「沉浸式鼠标」后可调节物理鼠标灵敏度",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                }
              }

              if (settings.interceptSystemKeys && (!a11yEnabled || a11yBypassed || multiControlEnabled)) {
                val canOpenSettings = !a11yEnabled
                Surface(
                  modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .let { base ->
                      if (canOpenSettings) {
                        base.clickable {
                          if (shouldShowAccessibilityRestrictedSettingsGuide(a11yEnabled)) {
                            onOpenAccessibilityGuide()
                          } else {
                            onOpenAccessibilitySettings()
                          }
                        }
                      } else {
                        base
                      }
                    },
                  shape = RoundedCornerShape(10.dp),
                  color = StatusWarning.copy(alpha = 0.12f),
                  border = BorderStroke(1.dp, StatusWarning.copy(alpha = 0.45f)),
                ) {
                  Text(
                    text = when {
                      !a11yEnabled -> if (shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false)) {
                        "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Win / Alt+Tab 切换标签页。"
                      } else {
                        "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Win / Alt+Tab 切换标签页。"
                      }
                      multiControlEnabled -> "检测到三星“多重控制”已开启，其输入过滤会抢占全局快捷键拦截。关闭“多重控制”后请重开全部无障碍服务或重启。"
                      else -> "检测到物理按键未经过无障碍服务，请在系统无障碍设置中将全部无障碍服务关闭再重开或重启恢复。"
                    },
                    style = MaterialTheme.typography.labelSmall,
                    color = StatusWarning,
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 9.dp),
                  )
                }
              }
            }

            TerminalControlPanelPage.FONT_LATIN,
            TerminalControlPanelPage.FONT_CJK -> Unit
            TerminalControlPanelPage.NETWORK -> {
              val snap = networkSnapshot
              val isRelayActive = snap?.let {
                it.mode.equals("relay", ignoreCase = true) || TunnelClientManager.isRelayRoute(it.activeRoute)
              } ?: (profile.transportMode == TransportMode.RELAY_ONLY)
              val quickTargetMode = if (isRelayActive) TransportMode.P2P_FIRST else TransportMode.RELAY_ONLY
              val quickLabel = when {
                isRelayActive && profile.transportMode == TransportMode.P2P_FIRST -> "切回 P2P"
                isRelayActive -> "切至 P2P"
                else -> "切至中继"
              }
              Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
              ) {
                PanelActionChip(
                  label = quickLabel,
                  onClick = {
                    if (onQuickSwitchTransport(quickTargetMode)) {
                      onDismissPanel()
                    }
                  },
                  modifier = Modifier.weight(1f),
                )
                PanelActionChip(
                  label = "重新连接",
                  onClick = {
                    onDismissPanel()
                    onReconnectTunnel()
                  },
                  modifier = Modifier.weight(1f),
                )
              }
              if (!networkNotice.isNullOrBlank()) {
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(8.dp),
                  color = StatusWarning.copy(alpha = 0.12f),
                  border = BorderStroke(1.dp, StatusWarning.copy(alpha = 0.45f)),
                ) {
                  Text(
                    text = networkNotice,
                    style = MaterialTheme.typography.labelSmall,
                    color = StatusWarning,
                    modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
                  )
                }
              }

              val rttVal = snap?.takeIf { it.rttMs >= 0.0 }?.let { String.format(Locale.US, "%.1f ms", it.rttMs) } ?: "--"
              val minRttVal = snap?.takeIf { it.minRttMs >= 0.0 }?.let { String.format(Locale.US, "最小 %.1f ms", it.minRttMs) } ?: "最小 --"
              val jitterStr = snap?.takeIf { it.jitterMs >= 0.0 }?.let { String.format(Locale.US, "±%.1f ms", it.jitterMs) } ?: "--"
              val lossStr = String.format(Locale.US, "%.2f%%", snap?.lossPercent ?: 0.0)
              val elapsedSec = if (networkStartedAtMs > 0L) {
                ((System.currentTimeMillis() - networkStartedAtMs) / 1000L).coerceAtLeast(0L)
              } else {
                0L
              }
              val modeDisp = snap?.modeLabel?.takeIf { it.isNotBlank() } ?: if (isConnected) "已连接" else "未连接"
              val rawPeerAddr = snap?.activeAddr?.ifBlank { snap.remoteAddr }.orEmpty()
              val activeCand = snap?.candidateStats?.firstOrNull { cand ->
                (snap.activeRoute.isBlank() || cand.kind.equals(snap.activeRoute, ignoreCase = true)) &&
                  (rawPeerAddr.isBlank() || cand.addr.equals(rawPeerAddr, ignoreCase = true))
              }
              val peerDetail = (activeCand?.let { formatRouteNodeDisplay(it) }
                ?: formatRouteAddrForDisplay(rawPeerAddr))
                .ifBlank { modeDisp }

              Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                  MetricTile(
                    label = "网络延迟",
                    value = rttVal,
                    detail = minRttVal,
                    valueColor = if ((snap?.rttMs ?: -1.0) > 150.0) StatusDanger else TextPrimary,
                    modifier = Modifier.weight(1f),
                  )
                  MetricTile(
                    label = "抖动丢包",
                    value = "$lossStr · $jitterStr",
                    detail = if (isRelayActive) "中继通道" else "直连通道",
                    valueColor = if ((snap?.lossPercent ?: 0.0) > 3.0) StatusDanger else TextPrimary,
                    modifier = Modifier.weight(1f),
                  )
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                  MetricTile(
                    label = "实时下载",
                    value = StatsCalculator.formatBitrateSpaced(networkRxBps),
                    detail = "累计 ${StatsCalculator.formatBytesTotal(snap?.bytesReceived ?: 0L)}",
                    modifier = Modifier.weight(1f),
                  )
                  MetricTile(
                    label = "实时上行",
                    value = StatsCalculator.formatBitrateSpaced(networkTxBps),
                    detail = "累计 ${StatsCalculator.formatBytesTotal(snap?.bytesSent ?: 0L)}",
                    modifier = Modifier.weight(1f),
                  )
                }
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                  MetricTile(
                    label = "终端参数",
                    value = "${activeColsRows.first}×${activeColsRows.second}",
                    detail = "$tabCount 个标签",
                    modifier = Modifier.weight(1f),
                  )
                  MetricTile(
                    label = "连接信息",
                    value = "${StatsCalculator.formatElapsedHms(elapsedSec)} · $modeDisp",
                    detail = peerDetail,
                    modifier = Modifier.weight(1f),
                  )
                }
                val candidates = snap?.candidateStats.orEmpty()
                if (candidates.isNotEmpty()) {
                  MultiPathProbeCard(
                    activeRoute = snap?.activeRoute.orEmpty(),
                    activeAddr = rawPeerAddr,
                    candidates = candidates,
                    fallbackSummary = modeDisp,
                    onSelectRoute = { cand ->
                      onSwitchRoute(cand.kind, cand.addr)
                    },
                  )
                }
              }

              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
                color = SurfaceSubtle,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp)) {
                  PanelNavRow(
                    title = "协议与通道参数",
                    value = "终端模式 · ${pendingTransportMode.shortLabel}",
                    expanded = expandProtocolConfig,
                    onClick = { expandProtocolConfig = !expandProtocolConfig },
                  )
                  if (expandProtocolConfig) {
                    Column(
                      modifier = Modifier.padding(top = 4.dp, bottom = 10.dp),
                      verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      val modeOpts = listOf(TransportMode.P2P_FIRST to "UDP P2P", TransportMode.RELAY_ONLY to "服务器中继")
                      FlowRow(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        modeOpts.forEach { (mode, label) ->
                          MinimalChip(
                            label = label,
                            selected = pendingTransportMode == mode,
                            onClick = { pendingTransportMode = mode },
                          )
                        }
                      }
                      if (pendingTransportMode == TransportMode.P2P_FIRST) {
                        MinimalSwitchRow(
                          title = "卡顿时自动切中继",
                          subtitle = "关闭后锁定 P2P 直连",
                          checked = pendingAutoSwitchRelay,
                          onCheckedChange = { enabled ->
                            pendingAutoSwitchRelay = enabled
                            onApplyNetworkConfig(pendingTransportMode, enabled, pendingRelayPoolIds, false)
                          },
                        )
                      }
                      RelayPoolChipSelector(
                        title = "中转节点",
                        subtitle = if (pendingTransportMode == TransportMode.P2P_FIRST) {
                          "可全不选以仅局域网直连（需已配对）"
                        } else {
                          "中继模式需至少选择一个节点"
                        },
                        pool = relayPool,
                        selectedIds = pendingRelayPoolIds,
                        onSelectionChange = { next -> pendingRelayPoolIds = next },
                        emptyHint = if (pendingTransportMode == TransportMode.P2P_FIRST && profile.tunnelToken.isNotBlank()) {
                          "暂未配置中转节点（已配对主机可保持仅局域网，或返回首页「设置」添加）"
                        } else {
                          "暂未配置中转节点，可返回首页「设置」中添加"
                        },
                      )
                      if (networkPendingBlocker != null) {
                        Text(
                          text = networkPendingBlocker,
                          style = MaterialTheme.typography.bodySmall,
                          color = LocalLdqPalette.current.bannerWarningText,
                        )
                      }
                    }
                  }
                }
              }
            }
            TerminalControlPanelPage.SESSION -> {
              val hostOsName = when {
                isDarwinHost -> "macOS"
                isLinuxHost || profile.isLinuxHost -> "Linux"
                else -> "Windows"
              }
              PanelSectionCard(title = "$hostOsName 登录凭证与账号") {
                PanelNavRow(
                  title = "管理加密登录凭证",
                  value = profile.terminalUsername.ifBlank { profile.username }.ifBlank { "未配置" },
                  onClick = {
                    onDismissPanel()
                    onOpenCredentialManager()
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                PanelNavRow(
                  title = "使用指定 $hostOsName 账号新建",
                  value = "新建标签",
                  onClick = {
                    onDismissPanel()
                    onOpenForceLogonDialog()
                  },
                )
              }

              PanelSectionCard(title = "终端会话管理") {
                PanelNavRow(
                  title = "同步并恢复后台终端会话",
                  value = "立即检查",
                  onClick = {
                    onDismissPanel()
                    onSyncRemoteSessions()
                  },
                )
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                Text(
                  text = "当前标签：${activeTitle.ifBlank { "-" }} (${activeColsRows.first}×${activeColsRows.second})\n返回首页或退出面板时，后台进程将继续运行；点击标签上的 × 才会结束会话。",
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
              }
            }
          }
          Spacer(modifier = Modifier.height(12.dp))
          }
        }
        if (panelPage == TerminalControlPanelPage.NETWORK && hasNetworkPendingChanges) {
          HorizontalDivider(color = HairlineBorder)
          networkPendingBlocker?.let { blocker ->
            Text(
              text = blocker,
              style = MaterialTheme.typography.bodySmall,
              color = LocalLdqPalette.current.bannerWarningText,
              modifier = Modifier.padding(start = 12.dp, end = 12.dp, top = 8.dp),
            )
          }
          Row(
            modifier = Modifier
              .fillMaxWidth()
              .padding(horizontal = 12.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
          ) {
            OutlinedButton(
              onClick = {
                pendingTransportMode = if (profile.transportMode == TransportMode.RELAY_ONLY) {
                  TransportMode.RELAY_ONLY
                } else {
                  TransportMode.P2P_FIRST
                }
                pendingAutoSwitchRelay = profile.autoSwitchRelay
                pendingRelayPoolIds = initialPoolIds
              },
              modifier = Modifier.weight(0.8f).height(36.dp),
              shape = RoundedCornerShape(10.dp),
              border = BorderStroke(1.dp, BorderStrong),
              contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
            ) {
              Text(
                text = "还原",
                style = MaterialTheme.typography.labelLarge,
                color = TextSecondary,
                maxLines = 1,
                softWrap = false,
              )
            }
            Button(
              onClick = {
                onApplyNetworkConfig(pendingTransportMode, pendingAutoSwitchRelay, pendingRelayPoolIds, true)
                onDismissPanel()
              },
              enabled = networkPendingBlocker == null,
              modifier = Modifier.weight(1.4f).height(36.dp),
              shape = RoundedCornerShape(10.dp),
              colors = androidx.compose.material3.ButtonDefaults.buttonColors(
                containerColor = com.ldq.rdp.ui.theme.AccentWhite,
                contentColor = com.ldq.rdp.ui.theme.AccentOnWhite,
              ),
              contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
            ) {
              Text(
                text = "应用并重连",
                style = MaterialTheme.typography.labelLarge,
                maxLines = 1,
                softWrap = false,
              )
            }
          }
        }
      }
    }
  }
}

@Composable
private fun TerminalFontPickerPage(
  isLatin: Boolean,
  selectedSpec: String,
  searchQuery: String,
  onSearchQueryChange: (String) -> Unit,
  importedFonts: List<TerminalFontEntry>,
  systemFonts: List<TerminalFontEntry>,
  isLoading: Boolean,
  isImporting: Boolean,
  onImportClick: () -> Unit,
  onSelectSpec: (String) -> Unit,
  onDeleteImported: (String) -> Unit,
) {
  val context = LocalContext.current
  var pendingDeleteEntry by remember { mutableStateOf<TerminalFontEntry?>(null) }
  val q = searchQuery.trim().lowercase()
  val autoLabel = remember(context, isLatin) {
    if (isLatin) TerminalFontManager.autoLatinLabel(context) else "自动（默认）"
  }
  val autoPreviewFamily = remember(context, isLatin) {
    if (isLatin) {
      TerminalFontManager.getBundledLatinFaces(context)?.regular?.let { FontFamily(it) } ?: FontFamily.Monospace
    } else {
      FontFamily.Default
    }
  }
  val autoVisible = q.isEmpty() ||
    autoLabel.lowercase().contains(q) ||
    "auto".contains(q) ||
    "default".contains(q) ||
    "默认".contains(q)
  val filteredImported = remember(importedFonts, q) {
    if (q.isEmpty()) importedFonts else importedFonts.filter { it.searchText.contains(q) }
  }
  val filteredSystem = remember(systemFonts, q, selectedSpec) {
    if (q.isEmpty()) {
      systemFonts.filter { !it.isSecondaryRegion || it.spec == selectedSpec }
    } else {
      systemFonts.filter { it.searchText.contains(q) }
    }
  }
  val hasAnyResult = autoVisible || filteredImported.isNotEmpty() || filteredSystem.isNotEmpty()
  val previewText = if (isLatin) "Abc 123" else "中文 Abc"

  Column(
    modifier = Modifier
      .fillMaxWidth()
      .padding(horizontal = 12.dp),
    verticalArrangement = Arrangement.spacedBy(8.dp),
  ) {
    Spacer(modifier = Modifier.height(2.dp))
    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.spacedBy(6.dp),
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Surface(
        modifier = Modifier
          .weight(1f)
          .height(34.dp),
        shape = RoundedCornerShape(9.dp),
        color = SurfaceSubtle,
        border = BorderStroke(1.dp, HairlineBorder),
      ) {
        Row(
          modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 10.dp),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          Box(modifier = Modifier.weight(1f)) {
            if (searchQuery.isEmpty()) {
              Text(
                text = "搜索字体名称...",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
              )
            }
            BasicTextField(
              value = searchQuery,
              onValueChange = onSearchQueryChange,
              singleLine = true,
              textStyle = TextStyle(
                color = TextPrimary,
                fontSize = 12.5.sp,
              ),
              cursorBrush = SolidColor(AccentCool),
              modifier = Modifier.fillMaxWidth(),
            )
          }
          if (searchQuery.isNotEmpty()) {
            Text(
              text = "×",
              style = MaterialTheme.typography.bodyMedium,
              color = TextSecondary,
              modifier = Modifier
                .clip(RoundedCornerShape(4.dp))
                .clickable { onSearchQueryChange("") }
                .padding(horizontal = 4.dp),
            )
          }
        }
      }
      OutlinedButton(
        onClick = onImportClick,
        enabled = !isImporting,
        shape = RoundedCornerShape(9.dp),
        border = BorderStroke(1.dp, HairlineBorder),
        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
        modifier = Modifier.height(34.dp),
      ) {
        Text(
          text = if (isImporting) "导入中…" else "导入字体",
          style = MaterialTheme.typography.labelSmall,
          color = TextPrimary,
          maxLines = 1,
          softWrap = false,
        )
      }
    }

    Text(
      text = "支持导入 .ttf / .otf / .ttc 字体文件",
      style = MaterialTheme.typography.labelSmall,
      color = TextMuted,
    )

    if (isLoading && systemFonts.isEmpty() && importedFonts.isEmpty()) {
      Row(
        modifier = Modifier
          .fillMaxWidth()
          .padding(vertical = 24.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        CircularProgressIndicator(
          modifier = Modifier.size(16.dp),
          strokeWidth = 2.dp,
          color = AccentCool,
        )
        Spacer(modifier = Modifier.width(8.dp))
        Text(
          text = "正在扫描系统字体…",
          style = MaterialTheme.typography.bodySmall,
          color = TextSecondary,
        )
      }
    } else if (!hasAnyResult) {
      Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = SurfaceSubtle,
        border = BorderStroke(1.dp, HairlineBorder),
      ) {
        Text(
          text = "未找到匹配的字体",
          style = MaterialTheme.typography.bodySmall,
          color = TextMuted,
          modifier = Modifier.padding(vertical = 22.dp, horizontal = 14.dp),
        )
      }
    } else {
      LazyColumn(
        modifier = Modifier
          .fillMaxWidth()
          .weight(1f, fill = false),
        verticalArrangement = Arrangement.spacedBy(6.dp),
        contentPadding = PaddingValues(bottom = 12.dp),
      ) {
        if (autoVisible) {
          item(key = "__auto__") {
            FontPickerRow(
              displayName = autoLabel,
              sublabel = if (isLatin) "经典代码字体" else "系统中文字体",
              previewText = previewText,
              previewFamily = autoPreviewFamily,
              badgeText = if (isLatin) "等宽" else "",
              selected = selectedSpec.isBlank(),
              deletable = false,
              onClick = { onSelectSpec("") },
              onDelete = {},
            )
          }
        }
        if (filteredImported.isNotEmpty()) {
          item(key = "__hdr_imported__") {
            Text(
              text = "已导入字体 (${filteredImported.size})",
              style = MaterialTheme.typography.labelSmall,
              color = TextMuted,
              modifier = Modifier.padding(start = 4.dp, top = 4.dp),
            )
          }
          items(filteredImported, key = { "imp:${it.spec}" }) { entry ->
            val previewFamily = remember(entry.spec) {
              TerminalFontManager.resolveTypeface(context, entry.spec)?.let { FontFamily(it) } ?: FontFamily.Default
            }
            FontPickerRow(
              displayName = entry.displayName,
              sublabel = entry.sublabel,
              previewText = previewText,
              previewFamily = previewFamily,
              badgeText = if (isLatin && entry.isMono) "等宽" else "",
              selected = entry.spec == selectedSpec,
              deletable = true,
              onClick = { onSelectSpec(entry.spec) },
              onDelete = { pendingDeleteEntry = entry },
            )
          }
        }
        if (filteredSystem.isNotEmpty()) {
          item(key = "__hdr_system__") {
            Text(
              text = "系统字体 (${filteredSystem.size})",
              style = MaterialTheme.typography.labelSmall,
              color = TextMuted,
              modifier = Modifier.padding(start = 4.dp, top = 4.dp),
            )
          }
          items(filteredSystem, key = { "sys:${it.spec}" }) { entry ->
            val previewFamily = remember(entry.spec) {
              TerminalFontManager.resolveTypeface(context, entry.spec)?.let { FontFamily(it) } ?: FontFamily.Default
            }
            FontPickerRow(
              displayName = entry.displayName,
              sublabel = entry.sublabel,
              previewText = previewText,
              previewFamily = previewFamily,
              badgeText = if (isLatin && entry.isMono) "等宽" else "",
              selected = entry.spec == selectedSpec,
              deletable = false,
              onClick = { onSelectSpec(entry.spec) },
              onDelete = {},
            )
          }
        }
      }
    }
  }

  pendingDeleteEntry?.let { entry ->
    AlertDialog(
      onDismissRequest = { pendingDeleteEntry = null },
      containerColor = SurfaceSubtle,
      title = {
        Text(
          text = "删除已导入字体",
          color = TextPrimary,
          style = MaterialTheme.typography.titleMedium,
          fontWeight = FontWeight.SemiBold,
        )
      },
      text = {
        Text(
          text = "确定删除「${entry.displayName}」（${entry.fileName}）吗？删除后无法恢复；若当前正在使用则自动恢复为默认字体。",
          color = TextSecondary,
          style = MaterialTheme.typography.bodySmall,
        )
      },
      dismissButton = {
        TextButton(onClick = { pendingDeleteEntry = null }) {
          Text(text = "取消", color = TextSecondary)
        }
      },
      confirmButton = {
        Button(
          onClick = {
            pendingDeleteEntry = null
            onDeleteImported(entry.fileName)
          },
          shape = RoundedCornerShape(999.dp),
          colors = ButtonDefaults.buttonColors(
            containerColor = StatusDanger,
            contentColor = Color.White,
          ),
        ) {
          Text(text = "删除")
        }
      },
    )
  }
}

@Composable
private fun FontPickerRow(
  displayName: String,
  sublabel: String,
  previewText: String,
  previewFamily: FontFamily,
  badgeText: String,
  selected: Boolean,
  deletable: Boolean,
  onClick: () -> Unit,
  onDelete: () -> Unit,
) {
  val palette = LocalLdqPalette.current
  val bgColor = if (selected) palette.accentWhite else SurfaceSubtle
  val fgColor = if (selected) palette.accentOnWhite else TextPrimary
  val subColor = if (selected) palette.accentOnWhite.copy(alpha = 0.78f) else TextMuted
  val borderColor = if (selected) palette.accentWhite else HairlineBorder

  Surface(
    modifier = Modifier
      .fillMaxWidth()
      .clip(RoundedCornerShape(10.dp))
      .clickable(onClick = onClick),
    shape = RoundedCornerShape(10.dp),
    color = bgColor,
    border = BorderStroke(1.dp, borderColor),
  ) {
    Row(
      modifier = Modifier
        .fillMaxWidth()
        .padding(start = 10.dp, end = if (deletable) 6.dp else 10.dp, top = 8.dp, bottom = 8.dp),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
      Column(
        modifier = Modifier.weight(1f),
        verticalArrangement = Arrangement.spacedBy(1.dp),
      ) {
        Row(
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          Text(
            text = displayName,
            style = MaterialTheme.typography.bodySmall,
            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            color = fgColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
          )
          if (badgeText.isNotEmpty()) {
            MinimalTag(
              text = badgeText,
              textColor = if (selected) palette.accentOnWhite else TextSecondary,
              tinted = selected,
            )
          }
        }
        Row(
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
          Text(
            text = previewText,
            style = MaterialTheme.typography.labelSmall,
            fontFamily = previewFamily,
            color = subColor,
            maxLines = 1,
          )
          if (sublabel.isNotBlank()) {
            Text(
              text = sublabel,
              style = MaterialTheme.typography.labelSmall,
              color = subColor,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
              modifier = Modifier.weight(1f, fill = false),
            )
          }
        }
      }
      if (selected) {
        Text(
          text = "✓",
          style = MaterialTheme.typography.bodySmall,
          fontWeight = FontWeight.Bold,
          color = fgColor,
        )
      }
      if (deletable) {
        Text(
          text = "删除",
          style = MaterialTheme.typography.labelSmall,
          color = if (selected) palette.accentOnWhite else TextSecondary,
          modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .clickable(onClick = onDelete)
            .padding(horizontal = 6.dp, vertical = 4.dp),
        )
      }
    }
  }
}

@Composable
private fun ColorSchemePresetGrid(
  presets: List<TerminalColorSchemePreset>,
  selectedId: String,
  accentColor: Color,
  onSelect: (TerminalColorSchemePreset) -> Unit,
) {
  Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
    presets.chunked(2).forEach { rowPresets ->
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
      ) {
        rowPresets.forEach { preset ->
          ColorSchemePresetChip(
            preset = preset,
            selected = preset.id == selectedId,
            accentColor = accentColor,
            onClick = { onSelect(preset) },
            modifier = Modifier.weight(1f),
          )
        }
        if (rowPresets.size == 1) {
          Spacer(modifier = Modifier.weight(1f))
        }
      }
    }
  }
}

@Composable
private fun ColorSchemePresetChip(
  preset: TerminalColorSchemePreset,
  selected: Boolean,
  accentColor: Color,
  onClick: () -> Unit,
  modifier: Modifier = Modifier,
) {
  Surface(
    modifier = modifier
      .clip(RoundedCornerShape(10.dp))
      .clickable(onClick = onClick),
    shape = RoundedCornerShape(10.dp),
    color = if (selected) accentColor.copy(alpha = 0.14f) else SurfaceSubtle,
    border = BorderStroke(
      width = if (selected) 1.5.dp else 1.dp,
      color = if (selected) accentColor else HairlineBorder,
    ),
  ) {
    Row(
      modifier = Modifier.padding(horizontal = 8.dp, vertical = 7.dp),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
      // Mini swatch preview showing terminal background + 3 key palette tones
      Row(
        modifier = Modifier
          .clip(RoundedCornerShape(5.dp))
          .background(preset.bgCompose)
          .border(1.dp, BorderStrong.copy(alpha = 0.45f), RoundedCornerShape(5.dp))
          .padding(horizontal = 4.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Box(modifier = Modifier.size(5.dp).clip(CircleShape).background(preset.fgCompose))
        Box(modifier = Modifier.size(5.dp).clip(CircleShape).background(preset.accentCompose))
        Box(modifier = Modifier.size(5.dp).clip(CircleShape).background(preset.greenCompose))
      }
      Text(
        text = preset.name,
        style = MaterialTheme.typography.labelSmall,
        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
        color = if (selected) accentColor else TextPrimary,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
        modifier = Modifier.weight(1f),
      )
    }
  }
}
