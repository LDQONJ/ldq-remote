package com.ldq.rdp.ui.session

import android.view.HapticFeedbackConstants
import android.view.KeyEvent
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.changedToDown
import androidx.compose.ui.input.pointer.changedToUpIgnoreConsumed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.ldq.rdp.input.PcKeyActionKind
import com.ldq.rdp.input.PcKeyTarget
import com.ldq.rdp.input.PcKeyboardTiming
import com.ldq.rdp.input.PcKeyboardVisualState
import com.ldq.rdp.input.PcModifierLatchState
import com.ldq.rdp.input.VirtualPcKeyboardController
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.input.toScancodeId
import com.ldq.rdp.ui.components.mouseHorizontalScroll
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppThemeMode
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

internal const val PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP = 560f
internal const val PC_KEYBOARD_WIDE_TABLET_MIN_WIDTH_DP = 880f

internal enum class PcKeyboardPortraitTab(val label: String) {
  MAIN("主键盘"),
  SYMBOLS("标点"),
  FUNCTION("功能"),
  NUMPAD("小键盘"),
}

internal enum class PcKeyboardExpandedTab(val label: String) {
  MAIN("主键盘"),
  NAV_NUMPAD("导航·小键盘"),
}

internal enum class PcKeyboardLayoutVariant {
  PORTRAIT_COMPACT_PAGED,
  FULL_SINGLE_BLOCK,
  FULL_WIDE_WITH_SIDE_NUMPAD,
}

internal fun resolvePcKeyboardLayoutVariant(
  availableWidthDp: Float,
  portraitExpanded: Boolean,
): PcKeyboardLayoutVariant = when {
  availableWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP ->
    if (portraitExpanded) PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK else PcKeyboardLayoutVariant.PORTRAIT_COMPACT_PAGED
  availableWidthDp >= PC_KEYBOARD_WIDE_TABLET_MIN_WIDTH_DP ->
    PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD
  else -> PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK
}

private enum class PcKeyRole {
  NORMAL,
  UTILITY,
  MODIFIER,
  LOCK,
  PRIMARY_ACTION,
  DANGER,
  SPACER,
}

private data class PcKeyCapSpec(
  val primaryLabel: String,
  val shiftLabel: String? = null,
  val weight: Float = 1f,
  val target: PcKeyTarget? = null,
  val role: PcKeyRole = PcKeyRole.NORMAL,
  val isLetter: Boolean = false,
  val flipWithNumLock: Boolean = false,
  val lockMaskKind: LockLedKind = LockLedKind.NONE,
  val denseFont: Boolean = false,
)

private enum class LockLedKind {
  NONE,
  CAPS,
  NUM,
  SCROLL,
}

private fun hwTarget(keyCode: Int): PcKeyTarget {
  val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode)
    ?: error("Missing scancode for keyCode=$keyCode")
  return PcKeyTarget.hardware(sc)
}

private fun spacerSpec(weight: Float): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = "",
  weight = weight,
  target = null,
  role = PcKeyRole.SPACER,
)

private fun letterSpec(label: String, keyCode: Int, weight: Float = 1f): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = label.lowercase(),
  shiftLabel = label.uppercase(),
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.NORMAL,
  isLetter = true,
)

private fun dualSpec(
  normal: String,
  shifted: String,
  keyCode: Int,
  weight: Float = 1f,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = normal,
  shiftLabel = shifted,
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.NORMAL,
)

private fun numNavSpec(
  digitLabel: String,
  navLabel: String,
  keyCode: Int,
  weight: Float = 1f,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = digitLabel,
  shiftLabel = navLabel,
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.NORMAL,
  flipWithNumLock = true,
)

private fun utilitySpec(
  label: String,
  keyCode: Int,
  weight: Float = 1f,
  role: PcKeyRole = PcKeyRole.UTILITY,
  denseFont: Boolean = false,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = label,
  weight = weight,
  target = hwTarget(keyCode),
  role = role,
  denseFont = denseFont,
)

private fun modifierSpec(
  label: String,
  keyCode: Int,
  weight: Float = 1f,
  denseFont: Boolean = false,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = label,
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.MODIFIER,
  denseFont = denseFont,
)

private fun lockSpec(
  label: String,
  keyCode: Int,
  lockKind: LockLedKind,
  weight: Float = 1f,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = label,
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.LOCK,
  lockMaskKind = lockKind,
  denseFont = true,
)

@Composable
internal fun VirtualPcKeyboard(
  modifier: Modifier = Modifier,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
  isMacOsHost: Boolean,
  portraitExpanded: Boolean,
  onTogglePortraitExpanded: (Boolean) -> Unit,
  canPanUp: Boolean,
  canPanDown: Boolean,
  onManualPanUp: () -> Unit,
  onManualPanDown: () -> Unit,
  onSwitchToSystemKeyboard: () -> Unit,
  onDismissKeyboard: () -> Unit,
) {
  DisposableEffect(controller) {
    onDispose {
      controller.releaseAll()
    }
  }

  val screenHeightDp = LocalConfiguration.current.screenHeightDp
  var portraitTab by rememberSaveable { mutableStateOf(PcKeyboardPortraitTab.MAIN) }
  var expandedTab by rememberSaveable { mutableStateOf(PcKeyboardExpandedTab.MAIN) }
  var showTabletSideNumpad by rememberSaveable { mutableStateOf(true) }

  // Follow the OS dark/light mode so the docked PC keyboard aligns cleanly with the rest of the session chrome.
  LdqRemoteTheme(themeMode = AppThemeMode.SYSTEM) {
    val palette = LocalLdqPalette.current
    val boardSurfaceColor = if (palette.isLight) Color(0xF7F1F3F6) else Color(0xF5111116)

    Surface(
      modifier = modifier
        .fillMaxWidth()
        .pointerInput(Unit) {
          awaitPointerEventScope {
            while (true) {
              val ev = awaitPointerEvent(PointerEventPass.Main)
              ev.changes.forEach { change ->
                if (change.changedToDown() && !change.isConsumed) {
                  change.consume()
                }
              }
            }
          }
        },
      color = boardSurfaceColor,
      border = BorderStroke(1.dp, HairlineBorder),
    ) {
      val screenWidthDp = LocalConfiguration.current.screenWidthDp
      BoxWithConstraints(
        modifier = Modifier
          .fillMaxWidth()
          .windowInsetsPadding(
            WindowInsets.navigationBars.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal),
          )
          .padding(
            horizontal = if (screenWidthDp < 560) 4.dp else 6.dp,
            vertical = if (screenHeightDp <= 460) 3.dp else 5.dp,
          ),
      ) {
        val availWidthDp = maxWidth.value
        val layoutVariant = resolvePcKeyboardLayoutVariant(
          availableWidthDp = availWidthDp,
          portraitExpanded = portraitExpanded,
        )
        val isShortLandscape = availWidthDp >= PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP && screenHeightDp <= 460
        val showPortraitToggle = availWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP

        Column(
          modifier = Modifier.fillMaxWidth(),
          verticalArrangement = Arrangement.spacedBy(if (isShortLandscape) 3.dp else 5.dp),
        ) {
          PcKeyboardTopBar(
            layoutVariant = layoutVariant,
            portraitTab = portraitTab,
            onSelectPortraitTab = { portraitTab = it },
            expandedTab = expandedTab,
            onSelectExpandedTab = { expandedTab = it },
            showTabletSideNumpad = showTabletSideNumpad,
            onToggleTabletSideNumpad = { showTabletSideNumpad = !showTabletSideNumpad },
            showPortraitToggle = showPortraitToggle,
            portraitExpanded = portraitExpanded,
            onTogglePortraitExpanded = { onTogglePortraitExpanded(!portraitExpanded) },
            canPanUp = canPanUp,
            canPanDown = canPanDown,
            onManualPanUp = onManualPanUp,
            onManualPanDown = onManualPanDown,
            compactHeight = isShortLandscape,
            onSwitchToSystemKeyboard = onSwitchToSystemKeyboard,
            onDismissKeyboard = onDismissKeyboard,
          )

          when (layoutVariant) {
            PcKeyboardLayoutVariant.PORTRAIT_COMPACT_PAGED -> {
              PortraitPagedPcKeyboardBody(
                tab = portraitTab,
                isMacOsHost = isMacOsHost,
                controller = controller,
                visualState = visualState,
              )
            }

            PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK -> {
              val isNarrowPortraitExpanded = availWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP
              if (expandedTab == PcKeyboardExpandedTab.MAIN) {
                FullAnsiMainKeyboardBlock(
                  isMacOsHost = isMacOsHost,
                  compactHorizontal = isNarrowPortraitExpanded,
                  shortVertical = isShortLandscape,
                  includeTopUtilityStrip = isNarrowPortraitExpanded || availWidthDp < 720f,
                  controller = controller,
                  visualState = visualState,
                )
              } else {
                ExpandedNavAndNumpadBlock(
                  isMacOsHost = isMacOsHost,
                  shortVertical = isShortLandscape,
                  controller = controller,
                  visualState = visualState,
                )
              }
            }

            PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD -> {
              val shortTablet = screenHeightDp <= 520
              if (showTabletSideNumpad) {
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.spacedBy(8.dp),
                  verticalAlignment = Alignment.Bottom,
                ) {
                  Box(modifier = Modifier.weight(15f)) {
                    FullAnsiMainKeyboardBlock(
                      isMacOsHost = isMacOsHost,
                      compactHorizontal = false,
                      shortVertical = shortTablet,
                      includeTopUtilityStrip = false,
                      controller = controller,
                      visualState = visualState,
                    )
                  }
                  Box(modifier = Modifier.weight(5.2f)) {
                    TabletSideNavAndNumpadColumn(
                      isMacOsHost = isMacOsHost,
                      shortVertical = shortTablet,
                      controller = controller,
                      visualState = visualState,
                    )
                  }
                }
              } else {
                FullAnsiMainKeyboardBlock(
                  isMacOsHost = isMacOsHost,
                  compactHorizontal = false,
                  shortVertical = shortTablet,
                  includeTopUtilityStrip = false,
                  controller = controller,
                  visualState = visualState,
                )
              }
            }
          }
        }
      }
    }
  }
}

@Composable
private fun PcKeyboardTopBar(
  layoutVariant: PcKeyboardLayoutVariant,
  portraitTab: PcKeyboardPortraitTab,
  onSelectPortraitTab: (PcKeyboardPortraitTab) -> Unit,
  expandedTab: PcKeyboardExpandedTab,
  onSelectExpandedTab: (PcKeyboardExpandedTab) -> Unit,
  showTabletSideNumpad: Boolean,
  onToggleTabletSideNumpad: () -> Unit,
  showPortraitToggle: Boolean,
  portraitExpanded: Boolean,
  onTogglePortraitExpanded: () -> Unit,
  canPanUp: Boolean,
  canPanDown: Boolean,
  onManualPanUp: () -> Unit,
  onManualPanDown: () -> Unit,
  compactHeight: Boolean,
  onSwitchToSystemKeyboard: () -> Unit,
  onDismissKeyboard: () -> Unit,
) {
  val chipHeight = if (compactHeight) 24.dp else 30.dp
  val scrollState = rememberScrollState()
  val palette = LocalLdqPalette.current
  val tabScrollHintColor = palette.controlledAccent

  Row(
    modifier = Modifier.fillMaxWidth(),
    verticalAlignment = Alignment.CenterVertically,
    horizontalArrangement = Arrangement.spacedBy(4.dp),
  ) {
    Row(
      modifier = Modifier
        .weight(1f)
        .mouseHorizontalScroll(scrollState)
        .horizontalScroll(scrollState),
      horizontalArrangement = Arrangement.spacedBy(4.dp),
      verticalAlignment = Alignment.CenterVertically,
    ) {
      when (layoutVariant) {
        PcKeyboardLayoutVariant.PORTRAIT_COMPACT_PAGED -> {
          PcKeyboardPortraitTab.entries.forEach { tab ->
            val selected = tab == portraitTab
            PcToolbarChip(
              label = tab.label,
              selected = selected,
              selectedTextColor = tabScrollHintColor,
              selectedBorderColor = tabScrollHintColor.copy(alpha = 0.72f),
              selectedBgColor = tabScrollHintColor.copy(alpha = 0.16f),
              height = chipHeight,
              onClick = { onSelectPortraitTab(tab) },
            )
          }
        }

        PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK -> {
          PcKeyboardExpandedTab.entries.forEach { tab ->
            val selected = tab == expandedTab
            PcToolbarChip(
              label = tab.label,
              selected = selected,
              selectedTextColor = tabScrollHintColor,
              selectedBorderColor = tabScrollHintColor.copy(alpha = 0.72f),
              selectedBgColor = tabScrollHintColor.copy(alpha = 0.16f),
              height = chipHeight,
              onClick = { onSelectExpandedTab(tab) },
            )
          }
        }

        PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD -> {
          PcToolbarChip(
            label = if (showTabletSideNumpad) "隐藏小键盘" else "显示小键盘",
            selected = showTabletSideNumpad,
            selectedTextColor = tabScrollHintColor,
            selectedBorderColor = tabScrollHintColor.copy(alpha = 0.72f),
            selectedBgColor = tabScrollHintColor.copy(alpha = 0.16f),
            height = chipHeight,
            onClick = onToggleTabletSideNumpad,
          )
        }
      }
    }

    if (showPortraitToggle) {
      PcToolbarChip(
        label = if (portraitExpanded) "紧凑" else "全展开",
        selected = portraitExpanded,
        selectedTextColor = StatusSuccess,
        selectedBorderColor = StatusSuccess.copy(alpha = 0.65f),
        selectedBgColor = StatusSuccess.copy(alpha = 0.15f),
        height = chipHeight,
        onClick = onTogglePortraitExpanded,
      )
    }

    if (canPanUp || canPanDown) {
      PcToolbarChip(
        label = "▲",
        enabled = canPanUp,
        textColor = if (canPanUp) TextPrimary else TextMuted,
        borderColor = if (canPanUp) BorderStrong else HairlineBorder,
        height = chipHeight,
        onClick = onManualPanUp,
      )
      PcToolbarChip(
        label = "▼",
        enabled = canPanDown,
        textColor = if (canPanDown) TextPrimary else TextMuted,
        borderColor = if (canPanDown) BorderStrong else HairlineBorder,
        height = chipHeight,
        onClick = onManualPanDown,
      )
    }

    PcToolbarChip(
      label = "系统",
      textColor = TextSecondary,
      height = chipHeight,
      onClick = onSwitchToSystemKeyboard,
    )

    PcToolbarChip(
      label = "收起",
      textColor = StatusWarning,
      borderColor = StatusWarning.copy(alpha = 0.55f),
      height = chipHeight,
      onClick = onDismissKeyboard,
    )
  }
}

@Composable
private fun PcToolbarChip(
  label: String,
  selected: Boolean = false,
  enabled: Boolean = true,
  textColor: Color = TextPrimary,
  borderColor: Color = BorderStrong,
  selectedTextColor: Color = StatusSuccess,
  selectedBorderColor: Color = StatusSuccess.copy(alpha = 0.7f),
  selectedBgColor: Color = StatusSuccess.copy(alpha = 0.18f),
  height: Dp = 28.dp,
  onClick: () -> Unit,
) {
  Surface(
    modifier = Modifier
      .height(height)
      .clickable(enabled = enabled, onClick = onClick),
    shape = RoundedCornerShape(7.dp),
    color = if (selected) selectedBgColor else SurfaceElevated,
    border = BorderStroke(1.dp, if (selected) selectedBorderColor else borderColor),
  ) {
    Box(
      modifier = Modifier.padding(horizontal = 8.dp),
      contentAlignment = Alignment.Center,
    ) {
      Text(
        text = label,
        style = MaterialTheme.typography.labelSmall,
        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
        color = if (selected) selectedTextColor else textColor,
        maxLines = 1,
        softWrap = false,
      )
    }
  }
}

@Composable
private fun PortraitPagedPcKeyboardBody(
  tab: PcKeyboardPortraitTab,
  isMacOsHost: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val ctrlLabel = if (isMacOsHost) "⌃Ctrl" else "Ctrl"
  val altLabel = if (isMacOsHost) "⌥Opt" else "Alt"
  val winLabel = if (isMacOsHost) "⌘Cmd" else "Win"
  val rCtrlLabel = if (isMacOsHost) "R⌃" else "RCtrl"
  val rAltLabel = if (isMacOsHost) "R⌥" else "RAlt"
  val rWinLabel = if (isMacOsHost) "R⌘" else "RWin"
  val enterLabel = if (isMacOsHost) "↩" else "↵"

  fun bottomModifierCluster(): List<PcKeyCapSpec> = if (isMacOsHost) {
    listOf(
      modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.15f, denseFont = true),
      modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = true),
      modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = true),
    )
  } else {
    listOf(
      modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.15f, denseFont = true),
      modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = true),
      modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = true),
    )
  }

  val rows: List<Pair<Dp, List<PcKeyCapSpec>>> = remember(tab, isMacOsHost) {
    when (tab) {
      PcKeyboardPortraitTab.MAIN -> listOf(
        38.dp to listOf(
          dualSpec("1", "!", KeyEvent.KEYCODE_1),
          dualSpec("2", "@", KeyEvent.KEYCODE_2),
          dualSpec("3", "#", KeyEvent.KEYCODE_3),
          dualSpec("4", "$", KeyEvent.KEYCODE_4),
          dualSpec("5", "%", KeyEvent.KEYCODE_5),
          dualSpec("6", "^", KeyEvent.KEYCODE_6),
          dualSpec("7", "&", KeyEvent.KEYCODE_7),
          dualSpec("8", "*", KeyEvent.KEYCODE_8),
          dualSpec("9", "(", KeyEvent.KEYCODE_9),
          dualSpec("0", ")", KeyEvent.KEYCODE_0),
        ),
        44.dp to listOf(
          letterSpec("q", KeyEvent.KEYCODE_Q),
          letterSpec("w", KeyEvent.KEYCODE_W),
          letterSpec("e", KeyEvent.KEYCODE_E),
          letterSpec("r", KeyEvent.KEYCODE_R),
          letterSpec("t", KeyEvent.KEYCODE_T),
          letterSpec("y", KeyEvent.KEYCODE_Y),
          letterSpec("u", KeyEvent.KEYCODE_U),
          letterSpec("i", KeyEvent.KEYCODE_I),
          letterSpec("o", KeyEvent.KEYCODE_O),
          letterSpec("p", KeyEvent.KEYCODE_P),
        ),
        44.dp to listOf(
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, denseFont = true),
          letterSpec("a", KeyEvent.KEYCODE_A),
          letterSpec("s", KeyEvent.KEYCODE_S),
          letterSpec("d", KeyEvent.KEYCODE_D),
          letterSpec("f", KeyEvent.KEYCODE_F),
          letterSpec("g", KeyEvent.KEYCODE_G),
          letterSpec("h", KeyEvent.KEYCODE_H),
          letterSpec("j", KeyEvent.KEYCODE_J),
          letterSpec("k", KeyEvent.KEYCODE_K),
          letterSpec("l", KeyEvent.KEYCODE_L),
        ),
        44.dp to listOf(
          modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.5f),
          letterSpec("z", KeyEvent.KEYCODE_Z),
          letterSpec("x", KeyEvent.KEYCODE_X),
          letterSpec("c", KeyEvent.KEYCODE_C),
          letterSpec("v", KeyEvent.KEYCODE_V),
          letterSpec("b", KeyEvent.KEYCODE_B),
          letterSpec("n", KeyEvent.KEYCODE_N),
          letterSpec("m", KeyEvent.KEYCODE_M),
          utilitySpec("⌫", KeyEvent.KEYCODE_DEL, weight = 1.5f),
        ),
        44.dp to buildList {
          add(utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, weight = 1.05f, denseFont = true))
          addAll(bottomModifierCluster())
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 2.65f, role = PcKeyRole.NORMAL, denseFont = true))
          add(utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT, weight = 0.85f))
          add(utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT, weight = 0.85f))
          add(utilitySpec(enterLabel, KeyEvent.KEYCODE_ENTER, weight = 1.35f, role = PcKeyRole.PRIMARY_ACTION))
        },
      )

      PcKeyboardPortraitTab.SYMBOLS -> listOf(
        42.dp to listOf(
          dualSpec("`", "~", KeyEvent.KEYCODE_GRAVE),
          dualSpec("-", "_", KeyEvent.KEYCODE_MINUS),
          dualSpec("=", "+", KeyEvent.KEYCODE_EQUALS),
          dualSpec("[", "{", KeyEvent.KEYCODE_LEFT_BRACKET),
          dualSpec("]", "}", KeyEvent.KEYCODE_RIGHT_BRACKET),
          dualSpec("\\", "|", KeyEvent.KEYCODE_BACKSLASH),
        ),
        44.dp to listOf(
          dualSpec(";", ":", KeyEvent.KEYCODE_SEMICOLON),
          dualSpec("'", "\"", KeyEvent.KEYCODE_APOSTROPHE),
          dualSpec(",", "<", KeyEvent.KEYCODE_COMMA),
          dualSpec(".", ">", KeyEvent.KEYCODE_PERIOD),
          dualSpec("/", "?", KeyEvent.KEYCODE_SLASH),
        ),
        44.dp to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, denseFont = true),
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, denseFont = true),
          lockSpec("Caps", KeyEvent.KEYCODE_CAPS_LOCK, LockLedKind.CAPS),
          utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, denseFont = true),
          utilitySpec("⌫", KeyEvent.KEYCODE_DEL),
          utilitySpec(enterLabel, KeyEvent.KEYCODE_ENTER, role = PcKeyRole.PRIMARY_ACTION),
        ),
        44.dp to listOf(
          modifierSpec("R⇧", KeyEvent.KEYCODE_SHIFT_RIGHT, denseFont = true),
          modifierSpec(rCtrlLabel, KeyEvent.KEYCODE_CTRL_RIGHT, denseFont = true),
          modifierSpec(rAltLabel, KeyEvent.KEYCODE_ALT_RIGHT, denseFont = true),
          modifierSpec(rWinLabel, KeyEvent.KEYCODE_META_RIGHT, denseFont = true),
          utilitySpec("Menu", KeyEvent.KEYCODE_MENU, denseFont = true),
          utilitySpec("Ins", KeyEvent.KEYCODE_INSERT, denseFont = true),
        ),
        44.dp to buildList {
          add(modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.3f))
          add(modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.05f, denseFont = true))
          if (isMacOsHost) {
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.0f, denseFont = true))
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.0f, denseFont = true))
          } else {
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.0f, denseFont = true))
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.0f, denseFont = true))
          }
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 2.45f, role = PcKeyRole.NORMAL, denseFont = true))
          add(utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT, weight = 0.85f))
          add(utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT, weight = 0.85f))
          add(utilitySpec(enterLabel, KeyEvent.KEYCODE_ENTER, weight = 1.5f, role = PcKeyRole.PRIMARY_ACTION))
        },
      )

      PcKeyboardPortraitTab.FUNCTION -> listOf(
        36.dp to listOf(
          utilitySpec("F1", KeyEvent.KEYCODE_F1, denseFont = true),
          utilitySpec("F2", KeyEvent.KEYCODE_F2, denseFont = true),
          utilitySpec("F3", KeyEvent.KEYCODE_F3, denseFont = true),
          utilitySpec("F4", KeyEvent.KEYCODE_F4, denseFont = true),
          utilitySpec("F5", KeyEvent.KEYCODE_F5, denseFont = true),
          utilitySpec("F6", KeyEvent.KEYCODE_F6, denseFont = true),
        ),
        36.dp to listOf(
          utilitySpec("F7", KeyEvent.KEYCODE_F7, denseFont = true),
          utilitySpec("F8", KeyEvent.KEYCODE_F8, denseFont = true),
          utilitySpec("F9", KeyEvent.KEYCODE_F9, denseFont = true),
          utilitySpec("F10", KeyEvent.KEYCODE_F10, denseFont = true),
          utilitySpec("F11", KeyEvent.KEYCODE_F11, denseFont = true),
          utilitySpec("F12", KeyEvent.KEYCODE_F12, denseFont = true),
        ),
        36.dp to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, denseFont = true),
          utilitySpec("PrtSc", KeyEvent.KEYCODE_SYSRQ, denseFont = true),
          lockSpec("ScrLk", KeyEvent.KEYCODE_SCROLL_LOCK, LockLedKind.SCROLL),
          PcKeyCapSpec(
            primaryLabel = "Pause",
            target = PcKeyTarget.pauseBreak(),
            role = PcKeyRole.UTILITY,
            denseFont = true,
          ),
          utilitySpec("Menu", KeyEvent.KEYCODE_MENU, denseFont = true),
          if (isMacOsHost) {
            lockSpec("Caps", KeyEvent.KEYCODE_CAPS_LOCK, LockLedKind.CAPS)
          } else {
            PcKeyCapSpec(
              primaryLabel = "C+A+Del",
              target = PcKeyTarget.ctrlAltDel(),
              role = PcKeyRole.DANGER,
              denseFont = true,
            )
          },
        ),
        40.dp to listOf(
          utilitySpec("Ins", KeyEvent.KEYCODE_INSERT, denseFont = true),
          utilitySpec("Home", KeyEvent.KEYCODE_MOVE_HOME, denseFont = true),
          utilitySpec("PgUp", KeyEvent.KEYCODE_PAGE_UP, denseFont = true),
          spacerSpec(0.18f),
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, denseFont = true),
          utilitySpec("↑", KeyEvent.KEYCODE_DPAD_UP),
          utilitySpec("⌫", KeyEvent.KEYCODE_DEL),
        ),
        40.dp to listOf(
          utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, denseFont = true),
          utilitySpec("End", KeyEvent.KEYCODE_MOVE_END, denseFont = true),
          utilitySpec("PgDn", KeyEvent.KEYCODE_PAGE_DOWN, denseFont = true),
          spacerSpec(0.18f),
          utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT),
          utilitySpec("↓", KeyEvent.KEYCODE_DPAD_DOWN),
          utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT),
        ),
        38.dp to buildList {
          add(modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.15f, denseFont = true))
          add(modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.15f))
          if (isMacOsHost) {
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = true))
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = true))
          } else {
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = true))
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = true))
          }
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 2.6f, role = PcKeyRole.NORMAL, denseFont = true))
          add(utilitySpec(enterLabel, KeyEvent.KEYCODE_ENTER, weight = 1.4f, role = PcKeyRole.PRIMARY_ACTION))
        },
      )

      PcKeyboardPortraitTab.NUMPAD -> listOf(
        42.dp to listOf(
          modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.1f, denseFont = true),
          lockSpec("Num", KeyEvent.KEYCODE_NUM_LOCK, LockLedKind.NUM),
          utilitySpec("/", KeyEvent.KEYCODE_NUMPAD_DIVIDE),
          utilitySpec("*", KeyEvent.KEYCODE_NUMPAD_MULTIPLY),
          utilitySpec("-", KeyEvent.KEYCODE_NUMPAD_SUBTRACT),
        ),
        42.dp to listOf(
          modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.1f),
          numNavSpec("7", "Home", KeyEvent.KEYCODE_NUMPAD_7),
          numNavSpec("8", "↑", KeyEvent.KEYCODE_NUMPAD_8),
          numNavSpec("9", "PgUp", KeyEvent.KEYCODE_NUMPAD_9),
          utilitySpec("+", KeyEvent.KEYCODE_NUMPAD_ADD),
        ),
        42.dp to listOf(
          modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.1f, denseFont = true),
          numNavSpec("4", "←", KeyEvent.KEYCODE_NUMPAD_4),
          numNavSpec("5", " ", KeyEvent.KEYCODE_NUMPAD_5),
          numNavSpec("6", "→", KeyEvent.KEYCODE_NUMPAD_6),
          utilitySpec("=", KeyEvent.KEYCODE_NUMPAD_EQUALS),
        ),
        42.dp to listOf(
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, weight = 1.1f, denseFont = true),
          numNavSpec("1", "End", KeyEvent.KEYCODE_NUMPAD_1),
          numNavSpec("2", "↓", KeyEvent.KEYCODE_NUMPAD_2),
          numNavSpec("3", "PgDn", KeyEvent.KEYCODE_NUMPAD_3),
          utilitySpec("⌫", KeyEvent.KEYCODE_DEL),
        ),
        42.dp to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, weight = 1.1f, denseFont = true),
          numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
          numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
          utilitySpec("Num↵", KeyEvent.KEYCODE_NUMPAD_ENTER, role = PcKeyRole.PRIMARY_ACTION, denseFont = true),
        ),
      )
    }
  }

  Column(
    modifier = Modifier.fillMaxWidth(),
    verticalArrangement = Arrangement.spacedBy(if (tab == PcKeyboardPortraitTab.FUNCTION) 3.dp else 4.dp),
  ) {
    rows.forEach { (rowHeight, rowSpecs) ->
      PcKeyRow(
        specs = rowSpecs,
        rowHeight = rowHeight,
        compactHorizontal = false,
        controller = controller,
        visualState = visualState,
      )
    }
  }
}

@Composable
private fun FullAnsiMainKeyboardBlock(
  isMacOsHost: Boolean,
  compactHorizontal: Boolean,
  shortVertical: Boolean,
  includeTopUtilityStrip: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val enterLabel = if (isMacOsHost) "↩" else "↵"
  val ctrlLabel = if (isMacOsHost) "⌃" else "Ctrl"
  val altLabel = if (isMacOsHost) "⌥" else "Alt"
  val winLabel = if (isMacOsHost) "⌘" else "Win"

  val fRowHeight = when {
    shortVertical -> 24.dp
    compactHorizontal -> 32.dp
    else -> 32.dp
  }
  val mainRowHeight = when {
    shortVertical -> 27.dp
    compactHorizontal -> 36.dp
    else -> 38.dp
  }
  val rowGap = if (shortVertical || compactHorizontal) 2.5.dp else 3.5.dp

  val rows: List<Pair<Dp, List<PcKeyCapSpec>>> = remember(isMacOsHost, compactHorizontal, shortVertical, includeTopUtilityStrip) {
    buildList {
      if (includeTopUtilityStrip) {
        add(
          fRowHeight to listOf(
            utilitySpec("PrtSc", KeyEvent.KEYCODE_SYSRQ, denseFont = true),
            lockSpec("ScrLk", KeyEvent.KEYCODE_SCROLL_LOCK, LockLedKind.SCROLL),
            PcKeyCapSpec(
              primaryLabel = "Pause",
              target = PcKeyTarget.pauseBreak(),
              role = PcKeyRole.UTILITY,
              denseFont = true,
            ),
            utilitySpec("Home", KeyEvent.KEYCODE_MOVE_HOME, denseFont = true),
            utilitySpec("End", KeyEvent.KEYCODE_MOVE_END, denseFont = true),
            utilitySpec("PgUp", KeyEvent.KEYCODE_PAGE_UP, denseFont = true),
            utilitySpec("PgDn", KeyEvent.KEYCODE_PAGE_DOWN, denseFont = true),
            if (isMacOsHost) {
              modifierSpec(if (compactHorizontal) "R⌘" else "RCmd", KeyEvent.KEYCODE_META_RIGHT, denseFont = true)
            } else {
              PcKeyCapSpec(
                primaryLabel = "C+A+D",
                target = PcKeyTarget.ctrlAltDel(),
                role = PcKeyRole.DANGER,
                denseFont = true,
              )
            },
          ),
        )
      }

      add(
        fRowHeight to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, denseFont = true),
          utilitySpec("F1", KeyEvent.KEYCODE_F1, denseFont = true),
          utilitySpec("F2", KeyEvent.KEYCODE_F2, denseFont = true),
          utilitySpec("F3", KeyEvent.KEYCODE_F3, denseFont = true),
          utilitySpec("F4", KeyEvent.KEYCODE_F4, denseFont = true),
          utilitySpec("F5", KeyEvent.KEYCODE_F5, denseFont = true),
          utilitySpec("F6", KeyEvent.KEYCODE_F6, denseFont = true),
          utilitySpec("F7", KeyEvent.KEYCODE_F7, denseFont = true),
          utilitySpec("F8", KeyEvent.KEYCODE_F8, denseFont = true),
          utilitySpec("F9", KeyEvent.KEYCODE_F9, denseFont = true),
          utilitySpec("F10", KeyEvent.KEYCODE_F10, denseFont = true),
          utilitySpec("F11", KeyEvent.KEYCODE_F11, denseFont = true),
          utilitySpec("F12", KeyEvent.KEYCODE_F12, denseFont = true),
          utilitySpec("Ins", KeyEvent.KEYCODE_INSERT, denseFont = true),
          utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, denseFont = true),
        ),
      )
      add(
        mainRowHeight to listOf(
          dualSpec("`", "~", KeyEvent.KEYCODE_GRAVE),
          dualSpec("1", "!", KeyEvent.KEYCODE_1),
          dualSpec("2", "@", KeyEvent.KEYCODE_2),
          dualSpec("3", "#", KeyEvent.KEYCODE_3),
          dualSpec("4", "$", KeyEvent.KEYCODE_4),
          dualSpec("5", "%", KeyEvent.KEYCODE_5),
          dualSpec("6", "^", KeyEvent.KEYCODE_6),
          dualSpec("7", "&", KeyEvent.KEYCODE_7),
          dualSpec("8", "*", KeyEvent.KEYCODE_8),
          dualSpec("9", "(", KeyEvent.KEYCODE_9),
          dualSpec("0", ")", KeyEvent.KEYCODE_0),
          dualSpec("-", "_", KeyEvent.KEYCODE_MINUS),
          dualSpec("=", "+", KeyEvent.KEYCODE_EQUALS),
          utilitySpec("⌫", KeyEvent.KEYCODE_DEL, weight = 2.0f),
        ),
      )
      add(
        mainRowHeight to listOf(
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, weight = 1.5f, denseFont = true),
          letterSpec("q", KeyEvent.KEYCODE_Q),
          letterSpec("w", KeyEvent.KEYCODE_W),
          letterSpec("e", KeyEvent.KEYCODE_E),
          letterSpec("r", KeyEvent.KEYCODE_R),
          letterSpec("t", KeyEvent.KEYCODE_T),
          letterSpec("y", KeyEvent.KEYCODE_Y),
          letterSpec("u", KeyEvent.KEYCODE_U),
          letterSpec("i", KeyEvent.KEYCODE_I),
          letterSpec("o", KeyEvent.KEYCODE_O),
          letterSpec("p", KeyEvent.KEYCODE_P),
          dualSpec("[", "{", KeyEvent.KEYCODE_LEFT_BRACKET),
          dualSpec("]", "}", KeyEvent.KEYCODE_RIGHT_BRACKET),
          dualSpec("\\", "|", KeyEvent.KEYCODE_BACKSLASH, weight = 1.5f),
        ),
      )
      add(
        mainRowHeight to listOf(
          lockSpec("Caps", KeyEvent.KEYCODE_CAPS_LOCK, LockLedKind.CAPS, weight = 1.75f),
          letterSpec("a", KeyEvent.KEYCODE_A),
          letterSpec("s", KeyEvent.KEYCODE_S),
          letterSpec("d", KeyEvent.KEYCODE_D),
          letterSpec("f", KeyEvent.KEYCODE_F),
          letterSpec("g", KeyEvent.KEYCODE_G),
          letterSpec("h", KeyEvent.KEYCODE_H),
          letterSpec("j", KeyEvent.KEYCODE_J),
          letterSpec("k", KeyEvent.KEYCODE_K),
          letterSpec("l", KeyEvent.KEYCODE_L),
          dualSpec(";", ":", KeyEvent.KEYCODE_SEMICOLON),
          dualSpec("'", "\"", KeyEvent.KEYCODE_APOSTROPHE),
          utilitySpec(enterLabel, KeyEvent.KEYCODE_ENTER, weight = 2.25f, role = PcKeyRole.PRIMARY_ACTION),
        ),
      )
      add(
        mainRowHeight to listOf(
          modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 2.25f),
          letterSpec("z", KeyEvent.KEYCODE_Z),
          letterSpec("x", KeyEvent.KEYCODE_X),
          letterSpec("c", KeyEvent.KEYCODE_C),
          letterSpec("v", KeyEvent.KEYCODE_V),
          letterSpec("b", KeyEvent.KEYCODE_B),
          letterSpec("n", KeyEvent.KEYCODE_N),
          letterSpec("m", KeyEvent.KEYCODE_M),
          dualSpec(",", "<", KeyEvent.KEYCODE_COMMA),
          dualSpec(".", ">", KeyEvent.KEYCODE_PERIOD),
          dualSpec("/", "?", KeyEvent.KEYCODE_SLASH),
          modifierSpec("R⇧", KeyEvent.KEYCODE_SHIFT_RIGHT, weight = 1.75f, denseFont = true),
          utilitySpec("↑", KeyEvent.KEYCODE_DPAD_UP, weight = 1.0f),
        ),
      )
      add(
        mainRowHeight to if (isMacOsHost) {
          listOf(
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.25f, denseFont = true),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.1f, denseFont = true),
            modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.25f, denseFont = true),
            utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 4.95f, role = PcKeyRole.NORMAL, denseFont = true),
            modifierSpec("R$winLabel", KeyEvent.KEYCODE_META_RIGHT, weight = 1.1f, denseFont = true),
            modifierSpec("R$altLabel", KeyEvent.KEYCODE_ALT_RIGHT, weight = 1.05f, denseFont = true),
            modifierSpec("R$ctrlLabel", KeyEvent.KEYCODE_CTRL_RIGHT, weight = 1.0f, denseFont = true),
            utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.1f),
            utilitySpec("↓", KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.1f),
            utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.1f),
          )
        } else {
          listOf(
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.25f, denseFont = true),
            modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.1f, denseFont = true),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.1f, denseFont = true),
            utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 5.1f, role = PcKeyRole.NORMAL, denseFont = true),
            modifierSpec("RAlt", KeyEvent.KEYCODE_ALT_RIGHT, weight = 1.05f, denseFont = true),
            utilitySpec(if (compactHorizontal) "App" else "Menu", KeyEvent.KEYCODE_MENU, weight = 1.0f, denseFont = true),
            modifierSpec(if (compactHorizontal) "RCtl" else "RCtrl", KeyEvent.KEYCODE_CTRL_RIGHT, weight = 1.1f, denseFont = true),
            utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.1f),
            utilitySpec("↓", KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.1f),
            utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.1f),
          )
        },
      )
    }
  }

  Column(
    modifier = Modifier.fillMaxWidth(),
    verticalArrangement = Arrangement.spacedBy(rowGap),
  ) {
    rows.forEach { (rowHeight, rowSpecs) ->
      PcKeyRow(
        specs = rowSpecs,
        rowHeight = rowHeight,
        compactHorizontal = compactHorizontal,
        controller = controller,
        visualState = visualState,
      )
    }
  }
}

@Composable
private fun ExpandedNavAndNumpadBlock(
  isMacOsHost: Boolean,
  shortVertical: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val rowHeight = if (shortVertical) 30.dp else 40.dp
  val rowGap = if (shortVertical) 2.5.dp else 3.5.dp

  val rows: List<List<PcKeyCapSpec>> = remember(isMacOsHost) {
    listOf(
      listOf(
        utilitySpec("PrtSc", KeyEvent.KEYCODE_SYSRQ, denseFont = true),
        lockSpec("ScrLk", KeyEvent.KEYCODE_SCROLL_LOCK, LockLedKind.SCROLL),
        PcKeyCapSpec(primaryLabel = "Pause", target = PcKeyTarget.pauseBreak(), role = PcKeyRole.UTILITY, denseFont = true),
        if (isMacOsHost) {
          modifierSpec("R⌘", KeyEvent.KEYCODE_META_RIGHT, denseFont = true)
        } else {
          PcKeyCapSpec(primaryLabel = "C+A+D", target = PcKeyTarget.ctrlAltDel(), role = PcKeyRole.DANGER, denseFont = true)
        },
        spacerSpec(0.3f),
        lockSpec("Num", KeyEvent.KEYCODE_NUM_LOCK, LockLedKind.NUM),
        utilitySpec("/", KeyEvent.KEYCODE_NUMPAD_DIVIDE),
        utilitySpec("*", KeyEvent.KEYCODE_NUMPAD_MULTIPLY),
        utilitySpec("-", KeyEvent.KEYCODE_NUMPAD_SUBTRACT),
      ),
      listOf(
        utilitySpec("Ins", KeyEvent.KEYCODE_INSERT, denseFont = true),
        utilitySpec("Home", KeyEvent.KEYCODE_MOVE_HOME, denseFont = true),
        utilitySpec("PgUp", KeyEvent.KEYCODE_PAGE_UP, denseFont = true),
        if (isMacOsHost) utilitySpec("Menu", KeyEvent.KEYCODE_MENU, denseFont = true)
        else modifierSpec("RWin", KeyEvent.KEYCODE_META_RIGHT, denseFont = true),
        spacerSpec(0.3f),
        numNavSpec("7", "Home", KeyEvent.KEYCODE_NUMPAD_7),
        numNavSpec("8", "↑", KeyEvent.KEYCODE_NUMPAD_8),
        numNavSpec("9", "PgUp", KeyEvent.KEYCODE_NUMPAD_9),
        utilitySpec("+", KeyEvent.KEYCODE_NUMPAD_ADD),
      ),
      listOf(
        utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, denseFont = true),
        utilitySpec("End", KeyEvent.KEYCODE_MOVE_END, denseFont = true),
        utilitySpec("PgDn", KeyEvent.KEYCODE_PAGE_DOWN, denseFont = true),
        utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, denseFont = true),
        spacerSpec(0.3f),
        numNavSpec("4", "←", KeyEvent.KEYCODE_NUMPAD_4),
        numNavSpec("5", " ", KeyEvent.KEYCODE_NUMPAD_5),
        numNavSpec("6", "→", KeyEvent.KEYCODE_NUMPAD_6),
        utilitySpec("=", KeyEvent.KEYCODE_NUMPAD_EQUALS),
      ),
      listOf(
        modifierSpec(if (isMacOsHost) "⌃" else "Ctrl", KeyEvent.KEYCODE_CTRL_LEFT, denseFont = true),
        utilitySpec("↑", KeyEvent.KEYCODE_DPAD_UP),
        modifierSpec("⇧", KeyEvent.KEYCODE_SHIFT_LEFT),
        utilitySpec("⌫", KeyEvent.KEYCODE_DEL),
        spacerSpec(0.3f),
        numNavSpec("1", "End", KeyEvent.KEYCODE_NUMPAD_1),
        numNavSpec("2", "↓", KeyEvent.KEYCODE_NUMPAD_2),
        numNavSpec("3", "PgDn", KeyEvent.KEYCODE_NUMPAD_3),
        utilitySpec("Num↵", KeyEvent.KEYCODE_NUMPAD_ENTER, role = PcKeyRole.PRIMARY_ACTION, denseFont = true),
      ),
      listOf(
        utilitySpec("←", KeyEvent.KEYCODE_DPAD_LEFT),
        utilitySpec("↓", KeyEvent.KEYCODE_DPAD_DOWN),
        utilitySpec("→", KeyEvent.KEYCODE_DPAD_RIGHT),
        modifierSpec(if (isMacOsHost) "⌥" else "Alt", KeyEvent.KEYCODE_ALT_LEFT, denseFont = true),
        spacerSpec(0.3f),
        numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
        numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
        utilitySpec("↵", KeyEvent.KEYCODE_ENTER, role = PcKeyRole.PRIMARY_ACTION),
      ),
    )
  }

  Column(
    modifier = Modifier.fillMaxWidth(),
    verticalArrangement = Arrangement.spacedBy(rowGap),
  ) {
    rows.forEach { rowSpecs ->
      PcKeyRow(
        specs = rowSpecs,
        rowHeight = rowHeight,
        compactHorizontal = false,
        controller = controller,
        visualState = visualState,
      )
    }
  }
}

@Composable
private fun TabletSideNavAndNumpadColumn(
  isMacOsHost: Boolean,
  shortVertical: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val topRowH = if (shortVertical) 24.dp else 32.dp
  val numRowH = if (shortVertical) 27.dp else 38.dp
  val rowGap = if (shortVertical) 2.5.dp else 3.5.dp

  val rows: List<Pair<Dp, List<PcKeyCapSpec>>> = remember(isMacOsHost, topRowH, numRowH) {
    listOf(
      topRowH to listOf(
        utilitySpec("Prt", KeyEvent.KEYCODE_SYSRQ, denseFont = true),
        lockSpec("Scr", KeyEvent.KEYCODE_SCROLL_LOCK, LockLedKind.SCROLL),
        PcKeyCapSpec(primaryLabel = "Pau", target = PcKeyTarget.pauseBreak(), role = PcKeyRole.UTILITY, denseFont = true),
        if (isMacOsHost) {
          utilitySpec("Menu", KeyEvent.KEYCODE_MENU, denseFont = true)
        } else {
          PcKeyCapSpec(primaryLabel = "C+A+D", target = PcKeyTarget.ctrlAltDel(), role = PcKeyRole.DANGER, denseFont = true)
        },
        if (isMacOsHost) {
          modifierSpec("R⌘", KeyEvent.KEYCODE_META_RIGHT, denseFont = true)
        } else {
          modifierSpec("RWin", KeyEvent.KEYCODE_META_RIGHT, denseFont = true)
        },
      ),
      numRowH to listOf(
        utilitySpec("Home", KeyEvent.KEYCODE_MOVE_HOME, denseFont = true),
        lockSpec("Num", KeyEvent.KEYCODE_NUM_LOCK, LockLedKind.NUM),
        utilitySpec("/", KeyEvent.KEYCODE_NUMPAD_DIVIDE),
        utilitySpec("*", KeyEvent.KEYCODE_NUMPAD_MULTIPLY),
        utilitySpec("-", KeyEvent.KEYCODE_NUMPAD_SUBTRACT),
      ),
      numRowH to listOf(
        utilitySpec("PgUp", KeyEvent.KEYCODE_PAGE_UP, denseFont = true),
        numNavSpec("7", "Home", KeyEvent.KEYCODE_NUMPAD_7),
        numNavSpec("8", "↑", KeyEvent.KEYCODE_NUMPAD_8),
        numNavSpec("9", "PgUp", KeyEvent.KEYCODE_NUMPAD_9),
        utilitySpec("+", KeyEvent.KEYCODE_NUMPAD_ADD),
      ),
      numRowH to listOf(
        utilitySpec("End", KeyEvent.KEYCODE_MOVE_END, denseFont = true),
        numNavSpec("4", "←", KeyEvent.KEYCODE_NUMPAD_4),
        numNavSpec("5", " ", KeyEvent.KEYCODE_NUMPAD_5),
        numNavSpec("6", "→", KeyEvent.KEYCODE_NUMPAD_6),
        utilitySpec("=", KeyEvent.KEYCODE_NUMPAD_EQUALS),
      ),
      numRowH to listOf(
        utilitySpec("PgDn", KeyEvent.KEYCODE_PAGE_DOWN, denseFont = true),
        numNavSpec("1", "End", KeyEvent.KEYCODE_NUMPAD_1),
        numNavSpec("2", "↓", KeyEvent.KEYCODE_NUMPAD_2),
        numNavSpec("3", "PgDn", KeyEvent.KEYCODE_NUMPAD_3),
        utilitySpec("⌫", KeyEvent.KEYCODE_DEL),
      ),
      numRowH to listOf(
        utilitySpec(if (isMacOsHost) "Ins" else "Apps", if (isMacOsHost) KeyEvent.KEYCODE_INSERT else KeyEvent.KEYCODE_MENU, denseFont = true),
        numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
        numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
        utilitySpec("N↵", KeyEvent.KEYCODE_NUMPAD_ENTER, role = PcKeyRole.PRIMARY_ACTION, denseFont = true),
      ),
    )
  }

  Column(
    modifier = Modifier.fillMaxWidth(),
    verticalArrangement = Arrangement.spacedBy(rowGap),
  ) {
    rows.forEach { (h, specs) ->
      PcKeyRow(
        specs = specs,
        rowHeight = h,
        compactHorizontal = false,
        controller = controller,
        visualState = visualState,
      )
    }
  }
}

@Composable
private fun PcKeyRow(
  specs: List<PcKeyCapSpec>,
  rowHeight: Dp,
  compactHorizontal: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  Row(
    modifier = Modifier.fillMaxWidth(),
    verticalAlignment = Alignment.CenterVertically,
  ) {
    specs.forEach { spec ->
      if (spec.role == PcKeyRole.SPACER || spec.target == null) {
        Spacer(
          modifier = Modifier
            .height(rowHeight)
            .weight(spec.weight),
        )
      } else {
        PcKeyboardKeyCap(
          spec = spec,
          target = spec.target,
          controller = controller,
          visualState = visualState,
          compactHorizontal = compactHorizontal,
          modifier = Modifier
            .height(rowHeight)
            .weight(spec.weight),
        )
      }
    }
  }
}

@Composable
private fun PcKeyboardKeyCap(
  spec: PcKeyCapSpec,
  target: PcKeyTarget,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
  compactHorizontal: Boolean,
  modifier: Modifier = Modifier,
) {
  val view = LocalView.current
  val liveController by rememberUpdatedState(controller)
  val liveTarget by rememberUpdatedState(target)
  var activeToken by remember { mutableStateOf(-1L) }

  DisposableEffect(controller, target.kind, target.scancode?.code, target.scancode?.extended) {
    onDispose {
      val token = activeToken
      if (token > 0L) {
        activeToken = -1L
        controller.onKeyPointerUp(token, canceled = true)
      }
    }
  }

  val touchModifier = Modifier.pointerInput(
    controller,
    target.kind,
    target.scancode?.code,
    target.scancode?.extended,
  ) {
    coroutineScope {
      awaitPointerEventScope {
        while (true) {
          val firstEvent = awaitPointerEvent(PointerEventPass.Main)
          val downChange = firstEvent.changes.firstOrNull { it.changedToDown() && !it.isConsumed }
            ?: continue
          downChange.consume()
          val pointerId = downChange.id
          val token = liveController.onKeyPointerDown(liveTarget)
          view.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
          if (token <= 0L) {
            continue
          }
          activeToken = token

          val repeatJob = if (liveTarget.repeatable) {
            launch {
              delay(PcKeyboardTiming.REPEAT_INITIAL_DELAY_MS)
              while (isActive) {
                if (!liveController.onKeyRepeatTick(token)) break
                delay(PcKeyboardTiming.REPEAT_INTERVAL_MS)
              }
            }
          } else {
            null
          }

          var liftedCleanly = false
          try {
            while (true) {
              val event = awaitPointerEvent(PointerEventPass.Main)
              val change = event.changes.firstOrNull { it.id == pointerId } ?: break
              if (!change.pressed || change.changedToUpIgnoreConsumed()) {
                change.consume()
                liftedCleanly = true
                break
              }
              change.consume()
            }
          } finally {
            repeatJob?.cancel()
            activeToken = -1L
            liveController.onKeyPointerUp(token, canceled = !liftedCleanly)
          }
        }
      }
    }
  }

  val scId = target.scancode?.toScancodeId()
  val modLatchState = if (spec.role == PcKeyRole.MODIFIER && scId != null) {
    visualState.modifierState(scId.code, scId.extended)
  } else {
    PcModifierLatchState.IDLE
  }
  val isFingerDown = activeToken > 0L || (scId != null && scId in visualState.pressedKeys)
  val isLockedOn = when (spec.lockMaskKind) {
    LockLedKind.NONE -> false
    LockLedKind.CAPS -> visualState.capsLockOn
    LockLedKind.NUM -> visualState.numLockOn
    LockLedKind.SCROLL -> visualState.scrollLockOn
  }

  val palette = LocalLdqPalette.current
  val isLightTheme = palette.isLight
  val oneShotAccent = palette.controlledAccent
  val cornerRadius = if (compactHorizontal) 5.dp else 7.dp
  val shape = RoundedCornerShape(cornerRadius)
  val isDownVisual = isFingerDown || modLatchState != PcModifierLatchState.IDLE

  val skirtColor = when {
    modLatchState == PcModifierLatchState.LOCKED -> if (isLightTheme) Color(0xFFBBF7D0) else Color(0xFF144223)
    modLatchState == PcModifierLatchState.ONE_SHOT -> if (isLightTheme) Color(0xFFBAE6FD) else Color(0xFF0E344D)
    isFingerDown -> if (isLightTheme) Color(0xFFC5CCD7) else Color(0xFF151721)
    isLightTheme -> Color(0xFFD5DAE3)
    else -> Color(0xFF0A0A0E)
  }
  val skirtBorderColor = when {
    modLatchState == PcModifierLatchState.LOCKED -> StatusSuccess.copy(alpha = 0.8f)
    modLatchState == PcModifierLatchState.ONE_SHOT -> oneShotAccent.copy(alpha = 0.8f)
    isFingerDown -> oneShotAccent.copy(alpha = 0.55f)
    isLightTheme -> BorderStrong
    else -> Color(0xFF23242D)
  }

  val faceColor = when {
    spec.role == PcKeyRole.DANGER -> if (isLightTheme) StatusDanger.copy(alpha = 0.14f) else StatusDanger.copy(alpha = 0.22f)
    modLatchState == PcModifierLatchState.LOCKED -> StatusSuccess.copy(alpha = if (isLightTheme) 0.2f else 0.28f)
    modLatchState == PcModifierLatchState.ONE_SHOT -> oneShotAccent.copy(alpha = if (isLightTheme) 0.18f else 0.24f)
    isFingerDown -> if (isLightTheme) Color(0xFFE2E6EE) else Color(0xFF343746)
    spec.role == PcKeyRole.PRIMARY_ACTION -> if (isLightTheme) oneShotAccent.copy(alpha = 0.14f) else oneShotAccent.copy(alpha = 0.22f)
    spec.role == PcKeyRole.UTILITY || spec.role == PcKeyRole.MODIFIER || spec.role == PcKeyRole.LOCK ->
      if (isLightTheme) Color(0xFFEBEFF5) else Color(0xFF1D1F28)
    else -> if (isLightTheme) Color(0xFFFFFFFF) else Color(0xFF272935)
  }

  val faceBorderColor = when {
    spec.role == PcKeyRole.DANGER -> StatusDanger.copy(alpha = 0.65f)
    modLatchState == PcModifierLatchState.LOCKED -> StatusSuccess
    modLatchState == PcModifierLatchState.ONE_SHOT -> oneShotAccent
    isFingerDown -> oneShotAccent.copy(alpha = 0.85f)
    spec.role == PcKeyRole.PRIMARY_ACTION -> oneShotAccent.copy(alpha = 0.55f)
    isLockedOn -> StatusSuccess.copy(alpha = 0.6f)
    spec.role == PcKeyRole.MODIFIER -> if (isLightTheme) Color(0xFFBAC0CC) else Color(0xFF474A5A)
    else -> BorderStrong
  }

  val mainLabelColor = when {
    spec.role == PcKeyRole.DANGER -> StatusDanger
    modLatchState == PcModifierLatchState.LOCKED -> StatusSuccess
    modLatchState == PcModifierLatchState.ONE_SHOT -> oneShotAccent
    isFingerDown && !isLightTheme -> AccentWhite
    spec.role == PcKeyRole.PRIMARY_ACTION -> oneShotAccent
    else -> TextPrimary
  }

  val shiftActive = visualState.isShiftEffective
  val (resolvedMain, resolvedSub) = remember(spec, shiftActive, visualState.capsLockOn, visualState.numLockOn) {
    when {
      spec.isLetter -> {
        val showUpper = visualState.capsLockOn xor shiftActive
        (if (showUpper) (spec.shiftLabel ?: spec.primaryLabel.uppercase()) else spec.primaryLabel.lowercase()) to null
      }
      spec.flipWithNumLock && spec.shiftLabel != null -> {
        if (visualState.numLockOn) {
          spec.primaryLabel to spec.shiftLabel.takeIf { it.isNotBlank() }
        } else {
          spec.shiftLabel.ifBlank { spec.primaryLabel } to spec.primaryLabel
        }
      }
      spec.shiftLabel != null -> {
        if (shiftActive) {
          spec.shiftLabel to spec.primaryLabel
        } else {
          spec.primaryLabel to spec.shiftLabel
        }
      }
      else -> spec.primaryLabel to null
    }
  }

  val mainFontSize: TextUnit = when {
    compactHorizontal && spec.denseFont -> 9.sp
    compactHorizontal -> 11.5.sp
    spec.denseFont || resolvedMain.length >= 4 -> 10.sp
    else -> 13.sp
  }

  val outerPadH = if (compactHorizontal) 0.75.dp else 1.5.dp
  val outerPadV = if (compactHorizontal) 1.dp else 1.5.dp

  Box(
    modifier = modifier
      .then(touchModifier)
      .padding(horizontal = outerPadH, vertical = outerPadV)
      .background(skirtColor, shape)
      .border(1.dp, skirtBorderColor, shape)
      .padding(
        top = if (isDownVisual) 2.dp else 0.dp,
        bottom = if (isDownVisual) 0.5.dp else 2.5.dp,
      )
      .background(faceColor, shape)
      .border(1.dp, faceBorderColor, shape)
      .padding(horizontal = if (compactHorizontal) 1.5.dp else 3.dp),
  ) {
    if (resolvedSub != null) {
      Text(
        text = resolvedSub,
        fontSize = if (compactHorizontal) 7.5.sp else 8.5.sp,
        lineHeight = 9.sp,
        fontFamily = FontFamily.Monospace,
        color = TextMuted,
        maxLines = 1,
        softWrap = false,
        modifier = Modifier
          .align(Alignment.TopEnd)
          .padding(top = 1.dp, end = 1.dp),
      )
    }

    if (spec.lockMaskKind != LockLedKind.NONE) {
      Box(
        modifier = Modifier
          .align(Alignment.TopEnd)
          .padding(top = 3.dp, end = 3.dp)
          .size(4.5.dp)
          .background(
            color = if (isLockedOn) StatusSuccess else TextMuted.copy(alpha = 0.45f),
            shape = CircleShape,
          ),
      )
    } else if (modLatchState == PcModifierLatchState.LOCKED || modLatchState == PcModifierLatchState.ONE_SHOT) {
      Box(
        modifier = Modifier
          .align(Alignment.TopStart)
          .padding(top = 3.dp, start = 3.dp)
          .size(width = if (modLatchState == PcModifierLatchState.LOCKED) 10.dp else 5.dp, height = 3.dp)
          .background(
            color = if (modLatchState == PcModifierLatchState.LOCKED) StatusSuccess else oneShotAccent,
            shape = RoundedCornerShape(999.dp),
          ),
      )
    }

    Text(
      text = resolvedMain,
      fontSize = mainFontSize,
      lineHeight = (mainFontSize.value + 2f).sp,
      fontFamily = FontFamily.Monospace,
      fontWeight = if (isDownVisual || spec.role == PcKeyRole.PRIMARY_ACTION) FontWeight.SemiBold else FontWeight.Medium,
      color = mainLabelColor,
      maxLines = 1,
      softWrap = false,
      overflow = TextOverflow.Clip,
      modifier = Modifier
        .align(if (resolvedSub != null && !compactHorizontal) Alignment.BottomCenter else Alignment.Center)
        .padding(bottom = if (resolvedSub != null && !compactHorizontal) 2.5.dp else 0.dp),
    )
  }
}
