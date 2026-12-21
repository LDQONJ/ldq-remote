package com.ldq.rdp.ui.session

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.input.rime.RimeSchemaCatalog
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalSlider
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.PanelNavRow
import com.ldq.rdp.ui.components.PanelQuickTile
import com.ldq.rdp.ui.components.PanelQuickTileRow
import com.ldq.rdp.ui.components.SegmentedControl
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.components.shouldShowAccessibilityRestrictedSettingsGuide
import com.ldq.rdp.ui.theme.AccentCool
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import com.ldq.rdp.ui.theme.BorderStrong
import kotlin.math.roundToInt

internal data class TerminalUiSettings(
  val touchInputMode: TouchInputMode = TouchInputMode.DIRECT_TOUCH,
  val naturalScroll: Boolean = true,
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
  val fontSizePx: Int = 13,
  val cursorStyle: String = "bar",
  val themeOverride: String = "follow",
  val colorSchemeId: String = TerminalColorSchemes.ID_AUTO,
  val builtinChineseImeEnabled: Boolean = true,
  val rimeSchemaId: String = RimeSchemaCatalog.DEFAULT_SCHEMA_ID,
  val rimeAsciiPunct: Boolean = false,
)

internal object TerminalUiSettingsPrefs {
  private const val KEY_TOUCH_MODE = "terminal_touch_input_mode"
  private const val KEY_NATURAL_SCROLL = "terminal_natural_scroll"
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
  private const val KEY_FONT_SIZE = "terminal_font_size_px"
  private const val KEY_CURSOR_STYLE = "terminal_cursor_style"
  private const val KEY_THEME_OVERRIDE = "terminal_theme_override"
  private const val KEY_COLOR_SCHEME_ID = "terminal_color_scheme_id"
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
    val rimeSchema = RimeSchemaCatalog.findOrDefault(prefs.getString(KEY_RIME_SCHEMA_ID, null)).id
    return TerminalUiSettings(
      touchInputMode = mode,
      naturalScroll = prefs.getBoolean(KEY_NATURAL_SCROLL, true),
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
      fontSizePx = prefs.getInt(KEY_FONT_SIZE, 13).coerceIn(9, 24),
      cursorStyle = cursor,
      themeOverride = theme,
      colorSchemeId = colorScheme,
      builtinChineseImeEnabled = prefs.getBoolean(KEY_BUILTIN_CHINESE_IME, true),
      rimeSchemaId = rimeSchema,
      rimeAsciiPunct = prefs.getBoolean(KEY_RIME_ASCII_PUNCT, false),
    )
  }

  fun save(prefs: SharedPreferences, s: TerminalUiSettings) {
    prefs.edit()
      .putString(KEY_TOUCH_MODE, s.touchInputMode.name)
      .putBoolean(KEY_NATURAL_SCROLL, s.naturalScroll)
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
      .putInt(KEY_FONT_SIZE, s.fontSizePx.coerceIn(9, 24))
      .putString(KEY_CURSOR_STYLE, s.cursorStyle)
      .putString(KEY_THEME_OVERRIDE, s.themeOverride)
      .putString(KEY_COLOR_SCHEME_ID, s.colorSchemeId)
      .putBoolean(KEY_BUILTIN_CHINESE_IME, s.builtinChineseImeEnabled)
      .putString(KEY_RIME_SCHEMA_ID, s.rimeSchemaId)
      .putBoolean(KEY_RIME_ASCII_PUNCT, s.rimeAsciiPunct)
      .apply()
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
  INPUT,
  SESSION,
}

@Composable
internal fun TerminalControlPanelCard(
  hostDisplayName: String,
  routeBadge: String,
  isConnected: Boolean,
  tabCount: Int,
  activeTitle: String,
  activeColsRows: Pair<Int, Int>,
  profile: ConnectionProfile,
  isDarwinHost: Boolean = false,
  settings: TerminalUiSettings,
  activeColorScheme: TerminalColorSchemePreset,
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
  onSendCtrlC: () -> Unit,
  onCopySelection: () -> Unit,
  onPasteClipboard: () -> Unit,
  onSelectAll: () -> Unit,
  onSyncRemoteSessions: () -> Unit,
  onOpenCredentialManager: () -> Unit,
  onOpenForceLogonDialog: () -> Unit,
  onOpenGestureGuide: () -> Unit,
  onOpenShortcutEditor: () -> Unit,
  onOpenAccessibilityGuide: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
) {
  var panelPage by remember { mutableStateOf(TerminalControlPanelPage.HOME) }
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
              text = "$touchLabel$mouseHint · $tabCount 个标签 · ${activeColsRows.first}×${activeColsRows.second}",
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
            TerminalControlPanelPage.INPUT -> "键鼠与触控"
            TerminalControlPanelPage.SESSION -> "账户与后台会话"
          }
          Row(
            modifier = Modifier
              .weight(1f)
              .clip(RoundedCornerShape(8.dp))
              .clickable { panelPage = TerminalControlPanelPage.HOME }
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
              PanelQuickTileRow(tileCount = 4) { tileModifier ->
                PanelQuickTile(
                  label = "后台退出",
                  glyph = MinimalGlyph.POWER,
                  danger = true,
                  onClick = {
                    onDismissPanel()
                    onDetachAndExit()
                  },
                  modifier = tileModifier,
                )
                PanelQuickTile(
                  label = if (keyboardActive) "收起键盘" else "屏幕键盘",
                  glyph = MinimalGlyph.KEYBOARD,
                  active = keyboardActive,
                  onClick = {
                    onDismissPanel()
                    onToggleKeyboard()
                  },
                  modifier = tileModifier,
                )
                val isTouchpad = settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD
                PanelQuickTile(
                  label = if (isTouchpad) "触控板" else "原生触控",
                  glyph = MinimalGlyph.NAV_INPUT,
                  active = isTouchpad,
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
                PanelQuickTile(
                  label = "同步会话",
                  glyph = MinimalGlyph.REFRESH,
                  enabled = isConnected,
                  onClick = {
                    onDismissPanel()
                    onSyncRemoteSessions()
                  },
                  modifier = tileModifier,
                )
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
                    value = "${settings.fontSizePx}px · ${activeColorScheme.name}",
                    leadingGlyph = MinimalGlyph.NAV_DISPLAY,
                    onClick = { panelPage = TerminalControlPanelPage.DISPLAY },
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
                    title = "账户与后台会话",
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
                      enabled = settings.fontSizePx > 9,
                      onClick = {
                        onUpdateSettings(settings.copy(fontSizePx = (settings.fontSizePx - 1).coerceIn(9, 24)))
                      },
                    )
                    Text(
                      text = "${settings.fontSizePx}px",
                      style = MaterialTheme.typography.labelMedium,
                      fontFamily = FontFamily.Monospace,
                      color = TextPrimary,
                    )
                    MinimalChip(
                      label = "A+",
                      selected = false,
                      enabled = settings.fontSizePx < 24,
                      onClick = {
                        onUpdateSettings(settings.copy(fontSizePx = (settings.fontSizePx + 1).coerceIn(9, 24)))
                      },
                    )
                  }
                }
                MinimalSlider(
                  value = settings.fontSizePx.toFloat(),
                  onValueChange = { raw ->
                    val next = raw.roundToInt().coerceIn(9, 24)
                    if (next != settings.fontSizePx) {
                      onUpdateSettings(settings.copy(fontSizePx = next))
                    }
                  },
                  valueRange = 9f..24f,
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
                Text(
                  text = "自动对比度增强，可在「原生触控」模式下双指捏合实时缩放字号",
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
              }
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
                    text = "针对安卓触屏优化：单指惯性滚动、长按拖动划词、双指缩放字号、三指左右划切换标签",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  PanelNavRow(
                    title = "操作指南",
                    value = "查看安卓原生触控手势",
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
                  MinimalSwitchRow(
                    title = "选中文本时复制",
                    subtitle = "长按拖动选中后松手直接写入剪贴板；关闭时显示操作浮条",
                    checked = settings.autoCopySelection,
                    onCheckedChange = { onUpdateSettings(settings.copy(autoCopySelection = it)) },
                  )
                } else {
                  PanelNavRow(
                    title = "操作指南",
                    value = "查看单/双/三指触控板手势",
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
                  MinimalSwitchRow(
                    title = "三指拖移",
                    subtitle = "三指滑动直接按住左键拖拽框选文本（关闭时三指左右划切换标签）",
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
                  subtitle = "开启后，轻点终端或双击标签页标题时自动弹出首选键盘；关闭时仅使用悬浮键盘按钮或物理键盘",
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

            TerminalControlPanelPage.SESSION -> {
              val hostOsName = if (isDarwinHost) "macOS" else "Windows"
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
