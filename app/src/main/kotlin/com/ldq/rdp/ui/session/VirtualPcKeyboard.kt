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
import androidx.compose.ui.draw.clip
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
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalVectorIcon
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
  SYMBOLS("符号"),
  FUNCTION("功能"),
  NUMPAD("数字"),
}

internal enum class CompactPortraitLeadAction {
  EXPAND_FULL,
  COLLAPSE_COMPACT,
  RETURN_MAIN,
}

internal data class CompactPortraitLeadSpec(
  val label: String,
  val action: CompactPortraitLeadAction,
)

internal fun resolveCompactPortraitLeadSpec(
  portraitTab: PcKeyboardPortraitTab,
): CompactPortraitLeadSpec =
  if (portraitTab == PcKeyboardPortraitTab.MAIN) {
    CompactPortraitLeadSpec(label = "全键盘", action = CompactPortraitLeadAction.EXPAND_FULL)
  } else {
    CompactPortraitLeadSpec(label = "主键盘", action = CompactPortraitLeadAction.RETURN_MAIN)
  }

internal fun resolveExpandedPortraitLeadSpec(
  expandedTab: PcKeyboardExpandedTab,
): CompactPortraitLeadSpec =
  if (expandedTab == PcKeyboardExpandedTab.MAIN) {
    CompactPortraitLeadSpec(label = "小键盘", action = CompactPortraitLeadAction.COLLAPSE_COMPACT)
  } else {
    CompactPortraitLeadSpec(label = "主键盘", action = CompactPortraitLeadAction.RETURN_MAIN)
  }

internal fun resolveRemoteImeBadgeLabel(
  mode: DirectStreamProtocol.HostImeInputMode,
): String? = when (mode) {
  DirectStreamProtocol.HostImeInputMode.CHINESE -> "中"
  DirectStreamProtocol.HostImeInputMode.ENGLISH -> "英"
  DirectStreamProtocol.HostImeInputMode.UNKNOWN -> null
}

internal enum class PcKeyboardExpandedTab(val label: String) {
  MAIN("主键盘"),
  NAV_NUMPAD("导航·数字"),
}

internal enum class PcKeyboardLayoutVariant {
  PORTRAIT_COMPACT_PAGED,
  FULL_SINGLE_BLOCK,
  FULL_WIDE_WITH_SIDE_NUMPAD,
}

internal enum class PcDualSymbolCapLayout {
  STACKED_COLUMN,
  CENTER_WITH_TOP_END_SUB,
}

internal fun resolvePcDualSymbolCapLayout(
  rowHeightDp: Float,
  compactHorizontal: Boolean,
  isDigitKey: Boolean,
): PcDualSymbolCapLayout =
  if (isDigitKey || compactHorizontal || rowHeightDp <= 34f) {
    PcDualSymbolCapLayout.CENTER_WITH_TOP_END_SUB
  } else {
    PcDualSymbolCapLayout.STACKED_COLUMN
  }

internal data class PcKeyboardSizing(
  val outerPadH: Float,
  val outerPadV: Float,
  val sectionGap: Float,
  val topBarHeight: Float,
  val compactTopBar: Boolean,
  val fRowHeight: Float,
  val mainRowHeight: Float,
  val navNumpadRowHeight: Float,
  val rowGap: Float,
  val tabletColumnGap: Float,
  val isTabletSized: Boolean,
) {
  fun ansiMainBodyHeightDp(includeTopUtilityStrip: Boolean): Float {
    val fRows = if (includeTopUtilityStrip) 2 else 1
    val mainRows = 5
    val gaps = fRows + mainRows - 1
    return fRows * fRowHeight + mainRows * mainRowHeight + gaps * rowGap
  }

  fun ansiTotalHeightDp(includeTopUtilityStrip: Boolean): Float =
    outerPadV * 2f + topBarHeight + sectionGap + ansiMainBodyHeightDp(includeTopUtilityStrip)
}

internal fun resolvePcKeyboardSizing(
  availWidthDp: Float,
  screenHeightDp: Int,
  smallestScreenWidthDp: Int,
  layoutVariant: PcKeyboardLayoutVariant,
  includeTopUtilityStrip: Boolean,
): PcKeyboardSizing {
  val isShortLandscape =
    availWidthDp >= PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP && screenHeightDp <= 460
  val compactHorizontal =
    layoutVariant == PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK &&
      availWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP
  val isTabletSized =
    !isShortLandscape &&
      (smallestScreenWidthDp >= 600 ||
        (availWidthDp >= PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP && screenHeightDp >= 650))

  if (!isTabletSized) {
    return PcKeyboardSizing(
      outerPadH = if (availWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP) 4f else 6f,
      outerPadV = if (screenHeightDp <= 460) 3f else 5f,
      sectionGap = if (isShortLandscape) 3f else 5f,
      topBarHeight = if (isShortLandscape) 24f else 30f,
      compactTopBar = isShortLandscape,
      fRowHeight = if (isShortLandscape) 24f else 32f,
      mainRowHeight = when {
        isShortLandscape -> 27f
        compactHorizontal -> 36f
        else -> 38f
      },
      navNumpadRowHeight = if (isShortLandscape) 30f else 40f,
      rowGap = if (isShortLandscape || compactHorizontal) 2.5f else 3.5f,
      tabletColumnGap = 8f,
      isTabletSized = false,
    )
  }

  val isPortraitTablet = screenHeightDp.toFloat() > availWidthDp
  val outerPadH = 8f
  val outerPadV = 6f
  val sectionGap = 6f
  val topBarHeight = 34f
  val rowGap = if (isPortraitTablet) 5f else 4.5f
  val shortRows = if (includeTopUtilityStrip) 2 else 1
  val mainRows = 5
  val totalGaps = shortRows + mainRows - 1

  val targetTotalHeight = if (isPortraitTablet) {
    screenHeightDp * 0.34f
  } else {
    screenHeightDp * 0.45f
  }
  val chromeHeight = outerPadV * 2f + topBarHeight + sectionGap + totalGaps * rowGap
  val availableForRows = (targetTotalHeight - chromeHeight).coerceAtLeast(180f)

  val fToMainRatio = 0.78f
  val rawMainRow = availableForRows / (mainRows + shortRows * fToMainRatio)
  val mainRowHeight = if (isPortraitTablet) {
    rawMainRow.coerceIn(42f, 68f)
  } else {
    rawMainRow.coerceIn(40f, 58f)
  }
  val fRowHeight = if (isPortraitTablet) {
    (mainRowHeight * fToMainRatio).coerceIn(33f, 52f)
  } else {
    (mainRowHeight * fToMainRatio).coerceIn(32f, 45f)
  }
  val ansiBodyHeight = shortRows * fRowHeight + mainRows * mainRowHeight + totalGaps * rowGap
  val navNumpadRowHeight = ((ansiBodyHeight - 4f * rowGap) / 5f).coerceIn(mainRowHeight, 74f)

  return PcKeyboardSizing(
    outerPadH = outerPadH,
    outerPadV = outerPadV,
    sectionGap = sectionGap,
    topBarHeight = topBarHeight,
    compactTopBar = false,
    fRowHeight = fRowHeight,
    mainRowHeight = mainRowHeight,
    navNumpadRowHeight = navNumpadRowHeight,
    rowGap = rowGap,
    tabletColumnGap = 8f,
    isTabletSized = true,
  )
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
  val isDigitKey: Boolean = false,
  val flipWithNumLock: Boolean = false,
  val lockMaskKind: LockLedKind = LockLedKind.NONE,
  val denseFont: Boolean = false,
  val icon: MinimalGlyph? = null,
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
  primaryLabel = label.uppercase(),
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
  isDigitKey = normal.length == 1 && normal[0] in '0'..'9',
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
  icon: MinimalGlyph? = null,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = label,
  weight = weight,
  target = hwTarget(keyCode),
  role = role,
  denseFont = denseFont,
  icon = icon,
)

private fun arrowKeySpec(
  glyph: MinimalGlyph,
  keyCode: Int,
  weight: Float = 1f,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = "",
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.UTILITY,
  icon = glyph,
)

private fun backspaceKeySpec(weight: Float = 1f): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = "",
  weight = weight,
  target = hwTarget(KeyEvent.KEYCODE_DEL),
  role = PcKeyRole.UTILITY,
  icon = MinimalGlyph.KEY_BACKSPACE,
)

private fun enterKeySpec(
  keyCode: Int = KeyEvent.KEYCODE_ENTER,
  weight: Float = 1f,
): PcKeyCapSpec = PcKeyCapSpec(
  primaryLabel = "",
  weight = weight,
  target = hwTarget(keyCode),
  role = PcKeyRole.PRIMARY_ACTION,
  icon = MinimalGlyph.KEY_ENTER,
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
  remoteImeState: DirectStreamProtocol.HostImeState = DirectStreamProtocol.HostImeState(),
  onToggleRemoteIme: (() -> Unit)? = null,
  isMacOsHost: Boolean,
  portraitExpanded: Boolean,
  onTogglePortraitExpanded: (Boolean) -> Unit,
  showTabletSideNumpad: Boolean,
  onToggleTabletSideNumpad: (Boolean) -> Unit,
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

  val configuration = LocalConfiguration.current
  val screenHeightDp = configuration.screenHeightDp
  val smallestScreenWidthDp = configuration.smallestScreenWidthDp
  var portraitTab by rememberSaveable { mutableStateOf(PcKeyboardPortraitTab.MAIN) }
  var expandedTab by rememberSaveable { mutableStateOf(PcKeyboardExpandedTab.MAIN) }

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
      BoxWithConstraints(
        modifier = Modifier
          .fillMaxWidth()
          .windowInsetsPadding(
            WindowInsets.navigationBars.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal),
          ),
      ) {
        val availWidthDp = maxWidth.value
        val layoutVariant = resolvePcKeyboardLayoutVariant(
          availableWidthDp = availWidthDp,
          portraitExpanded = portraitExpanded,
        )
        val includeTopUtilityStrip =
          layoutVariant == PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK && availWidthDp < 720f
        val sizing = resolvePcKeyboardSizing(
          availWidthDp = availWidthDp,
          screenHeightDp = screenHeightDp,
          smallestScreenWidthDp = smallestScreenWidthDp,
          layoutVariant = layoutVariant,
          includeTopUtilityStrip = includeTopUtilityStrip,
        )
        val showPortraitToggle = availWidthDp < PC_KEYBOARD_PORTRAIT_COMPACT_MAX_WIDTH_DP

        Column(
          modifier = Modifier
            .fillMaxWidth()
            .padding(
              horizontal = sizing.outerPadH.dp,
              vertical = sizing.outerPadV.dp,
            ),
          verticalArrangement = Arrangement.spacedBy(sizing.sectionGap.dp),
        ) {
          PcKeyboardTopBar(
            layoutVariant = layoutVariant,
            portraitTab = portraitTab,
            onSelectPortraitTab = { portraitTab = it },
            expandedTab = expandedTab,
            onSelectExpandedTab = { expandedTab = it },
            showTabletSideNumpad = showTabletSideNumpad,
            onToggleTabletSideNumpad = { onToggleTabletSideNumpad(!showTabletSideNumpad) },
            showPortraitToggle = showPortraitToggle,
            portraitExpanded = portraitExpanded,
            onTogglePortraitExpanded = { onTogglePortraitExpanded(!portraitExpanded) },
            remoteImeState = remoteImeState,
            onToggleRemoteIme = onToggleRemoteIme,
            canPanUp = canPanUp,
            canPanDown = canPanDown,
            onManualPanUp = onManualPanUp,
            onManualPanDown = onManualPanDown,
            chipHeight = sizing.topBarHeight.dp,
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
                  fRowHeight = sizing.fRowHeight.dp,
                  mainRowHeight = sizing.mainRowHeight.dp,
                  rowGap = sizing.rowGap.dp,
                  includeTopUtilityStrip = includeTopUtilityStrip,
                  controller = controller,
                  visualState = visualState,
                )
              } else {
                ExpandedNavAndNumpadBlock(
                  isMacOsHost = isMacOsHost,
                  rowHeight = sizing.navNumpadRowHeight.dp,
                  rowGap = sizing.rowGap.dp,
                  controller = controller,
                  visualState = visualState,
                )
              }
            }

            PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD -> {
              if (showTabletSideNumpad) {
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.spacedBy(sizing.tabletColumnGap.dp),
                  verticalAlignment = Alignment.Bottom,
                ) {
                  Box(modifier = Modifier.weight(15f)) {
                    FullAnsiMainKeyboardBlock(
                      isMacOsHost = isMacOsHost,
                      compactHorizontal = false,
                      fRowHeight = sizing.fRowHeight.dp,
                      mainRowHeight = sizing.mainRowHeight.dp,
                      rowGap = sizing.rowGap.dp,
                      includeTopUtilityStrip = false,
                      controller = controller,
                      visualState = visualState,
                    )
                  }
                  Box(modifier = Modifier.weight(5.2f)) {
                    TabletSideNavAndNumpadColumn(
                      isMacOsHost = isMacOsHost,
                      topRowH = sizing.fRowHeight.dp,
                      numRowH = sizing.mainRowHeight.dp,
                      rowGap = sizing.rowGap.dp,
                      controller = controller,
                      visualState = visualState,
                    )
                  }
                }
              } else {
                FullAnsiMainKeyboardBlock(
                  isMacOsHost = isMacOsHost,
                  compactHorizontal = false,
                  fRowHeight = sizing.fRowHeight.dp,
                  mainRowHeight = sizing.mainRowHeight.dp,
                  rowGap = sizing.rowGap.dp,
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
  remoteImeState: DirectStreamProtocol.HostImeState,
  onToggleRemoteIme: (() -> Unit)?,
  canPanUp: Boolean,
  canPanDown: Boolean,
  onManualPanUp: () -> Unit,
  onManualPanDown: () -> Unit,
  chipHeight: Dp,
  onSwitchToSystemKeyboard: () -> Unit,
  onDismissKeyboard: () -> Unit,
) {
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
          if (showPortraitToggle) {
            val leadSpec = resolveCompactPortraitLeadSpec(portraitTab)
            PortraitMergedLeadChip(
              spec = leadSpec,
              chipHeight = chipHeight,
              onTogglePortraitMode = onTogglePortraitExpanded,
              onReturnMain = { onSelectPortraitTab(PcKeyboardPortraitTab.MAIN) },
            )
          }
          PcKeyboardPortraitTab.entries
            .filter { !showPortraitToggle || it != PcKeyboardPortraitTab.MAIN }
            .forEach { tab ->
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
          if (showPortraitToggle) {
            val leadSpec = resolveExpandedPortraitLeadSpec(expandedTab)
            PortraitMergedLeadChip(
              spec = leadSpec,
              chipHeight = chipHeight,
              onTogglePortraitMode = onTogglePortraitExpanded,
              onReturnMain = { onSelectExpandedTab(PcKeyboardExpandedTab.MAIN) },
            )
          }
          PcKeyboardExpandedTab.entries
            .filter { !showPortraitToggle || it != PcKeyboardExpandedTab.MAIN }
            .forEach { tab ->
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

    val imeBadgeLabel = resolveRemoteImeBadgeLabel(remoteImeState.mode)
    if (imeBadgeLabel != null) {
      val localView = LocalView.current
      PcToolbarImeBadge(
        label = imeBadgeLabel,
        isChinese = remoteImeState.mode == DirectStreamProtocol.HostImeInputMode.CHINESE,
        height = chipHeight,
        onClick = onToggleRemoteIme?.let { toggle ->
          {
            localView.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            toggle()
          }
        },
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
private fun PortraitMergedLeadChip(
  spec: CompactPortraitLeadSpec,
  chipHeight: Dp,
  onTogglePortraitMode: () -> Unit,
  onReturnMain: () -> Unit,
) {
  val isModeSwitch = spec.action != CompactPortraitLeadAction.RETURN_MAIN
  PcToolbarChip(
    label = spec.label,
    selected = false,
    textColor = if (isModeSwitch) StatusSuccess else TextPrimary,
    borderColor = if (isModeSwitch) StatusSuccess.copy(alpha = 0.65f) else BorderStrong,
    height = chipHeight,
    onClick = {
      when (spec.action) {
        CompactPortraitLeadAction.EXPAND_FULL,
        CompactPortraitLeadAction.COLLAPSE_COMPACT -> onTogglePortraitMode()
        CompactPortraitLeadAction.RETURN_MAIN -> onReturnMain()
      }
    },
  )
}

@Composable
private fun PcToolbarImeBadge(
  label: String,
  isChinese: Boolean,
  height: Dp = 28.dp,
  onClick: (() -> Unit)? = null,
) {
  val chipShape = RoundedCornerShape(7.dp)
  val accentColor = LocalLdqPalette.current.controlledAccent
  Surface(
    modifier = Modifier
      .height(height)
      .clip(chipShape)
      .then(
        if (onClick != null) {
          Modifier.clickable(onClick = onClick)
        } else {
          Modifier
        },
      ),
    shape = chipShape,
    color = if (isChinese) accentColor.copy(alpha = 0.16f) else SurfaceElevated,
    border = BorderStroke(
      1.dp,
      if (isChinese) accentColor.copy(alpha = 0.72f) else BorderStrong,
    ),
  ) {
    Box(
      modifier = Modifier.padding(horizontal = 7.dp),
      contentAlignment = Alignment.Center,
    ) {
      Text(
        text = label,
        style = MaterialTheme.typography.labelSmall,
        fontWeight = FontWeight.SemiBold,
        color = if (isChinese) accentColor else TextPrimary,
        maxLines = 1,
        softWrap = false,
      )
    }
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
  val chipShape = RoundedCornerShape(7.dp)
  Surface(
    modifier = Modifier
      .height(height)
      .clip(chipShape)
      .clickable(enabled = enabled, onClick = onClick),
    shape = chipShape,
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
  val ctrlLabel = if (isMacOsHost) "⌃" else "Ctrl"
  val altLabel = if (isMacOsHost) "⌥" else "Alt"
  val winLabel = if (isMacOsHost) "⌘" else "Win"
  val rCtrlLabel = if (isMacOsHost) "⌃" else "Ctrl"
  val rAltLabel = if (isMacOsHost) "⌥" else "Alt"
  val rWinLabel = if (isMacOsHost) "⌘" else "Win"
  val modDense = !isMacOsHost

  fun bottomModifierCluster(
    ctrlWeight: Float = 1.15f,
    otherWeight: Float = 1.05f,
  ): List<PcKeyCapSpec> = if (isMacOsHost) {
    listOf(
      modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = ctrlWeight, denseFont = modDense),
      modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = otherWeight, denseFont = modDense),
      modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = otherWeight, denseFont = modDense),
    )
  } else {
    listOf(
      modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = ctrlWeight, denseFont = modDense),
      modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = otherWeight, denseFont = modDense),
      modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = otherWeight, denseFont = modDense),
    )
  }

  val rows: List<Pair<Dp, List<PcKeyCapSpec>>> = remember(tab, isMacOsHost) {
    when (tab) {
      PcKeyboardPortraitTab.MAIN -> listOf(
        44.dp to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, weight = 1.0f, denseFont = true),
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
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, weight = 1.0f, denseFont = true),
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
          lockSpec("Caps", KeyEvent.KEYCODE_CAPS_LOCK, LockLedKind.CAPS, weight = 1.05f),
          letterSpec("a", KeyEvent.KEYCODE_A, weight = 0.98f),
          letterSpec("s", KeyEvent.KEYCODE_S, weight = 0.98f),
          letterSpec("d", KeyEvent.KEYCODE_D, weight = 0.98f),
          letterSpec("f", KeyEvent.KEYCODE_F, weight = 0.98f),
          letterSpec("g", KeyEvent.KEYCODE_G, weight = 0.98f),
          letterSpec("h", KeyEvent.KEYCODE_H, weight = 0.98f),
          letterSpec("j", KeyEvent.KEYCODE_J, weight = 0.98f),
          letterSpec("k", KeyEvent.KEYCODE_K, weight = 0.98f),
          letterSpec("l", KeyEvent.KEYCODE_L, weight = 0.98f),
          backspaceKeySpec(weight = 1.13f),
        ),
        44.dp to listOf(
          modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.25f, denseFont = true),
          letterSpec("z", KeyEvent.KEYCODE_Z, weight = 1.08f),
          letterSpec("x", KeyEvent.KEYCODE_X, weight = 1.08f),
          letterSpec("c", KeyEvent.KEYCODE_C, weight = 1.08f),
          letterSpec("v", KeyEvent.KEYCODE_V, weight = 1.08f),
          letterSpec("b", KeyEvent.KEYCODE_B, weight = 1.08f),
          letterSpec("n", KeyEvent.KEYCODE_N, weight = 1.08f),
          letterSpec("m", KeyEvent.KEYCODE_M, weight = 1.08f),
          arrowKeySpec(MinimalGlyph.KEY_ARROW_UP, KeyEvent.KEYCODE_DPAD_UP, weight = 1.05f),
          enterKeySpec(weight = 1.14f),
        ),
        44.dp to buildList {
          addAll(bottomModifierCluster(ctrlWeight = 1.10f, otherWeight = 1.00f))
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 4.66f, role = PcKeyRole.NORMAL, denseFont = true))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.05f))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.05f))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.14f))
        },
      )

      PcKeyboardPortraitTab.SYMBOLS -> listOf(
        44.dp to listOf(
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
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, weight = 1.45f, denseFont = true),
          utilitySpec("Tab", KeyEvent.KEYCODE_TAB, weight = 1.45f, denseFont = true),
          lockSpec("Caps", KeyEvent.KEYCODE_CAPS_LOCK, LockLedKind.CAPS, weight = 1.65f),
          utilitySpec("Ins", KeyEvent.KEYCODE_INSERT, weight = 1.45f, denseFont = true),
          utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, weight = 1.45f, denseFont = true),
          backspaceKeySpec(weight = 2.55f),
        ),
        44.dp to buildList {
          add(modifierSpec(rCtrlLabel, KeyEvent.KEYCODE_CTRL_RIGHT, weight = 1.25f, denseFont = modDense))
          if (isMacOsHost) {
            add(modifierSpec(rAltLabel, KeyEvent.KEYCODE_ALT_RIGHT, weight = 1.15f, denseFont = modDense))
            add(modifierSpec(rWinLabel, KeyEvent.KEYCODE_META_RIGHT, weight = 1.15f, denseFont = modDense))
          } else {
            add(modifierSpec(rWinLabel, KeyEvent.KEYCODE_META_RIGHT, weight = 1.15f, denseFont = modDense))
            add(modifierSpec(rAltLabel, KeyEvent.KEYCODE_ALT_RIGHT, weight = 1.15f, denseFont = modDense))
          }
          add(utilitySpec("Menu", KeyEvent.KEYCODE_MENU, weight = 1.30f, denseFont = true))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.2875f))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_UP, KeyEvent.KEYCODE_DPAD_UP, weight = 1.2875f))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.2875f))
          add(arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.2875f))
        },
        44.dp to buildList {
          add(modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.45f, denseFont = true))
          addAll(bottomModifierCluster())
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 3.55f, role = PcKeyRole.NORMAL, denseFont = true))
          add(enterKeySpec(weight = 1.75f))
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
          arrowKeySpec(MinimalGlyph.KEY_ARROW_UP, KeyEvent.KEYCODE_DPAD_UP),
          backspaceKeySpec(),
        ),
        40.dp to listOf(
          utilitySpec("Del", KeyEvent.KEYCODE_FORWARD_DEL, denseFont = true),
          utilitySpec("End", KeyEvent.KEYCODE_MOVE_END, denseFont = true),
          utilitySpec("PgDn", KeyEvent.KEYCODE_PAGE_DOWN, denseFont = true),
          spacerSpec(0.18f),
          arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT),
          arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN),
          arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT),
        ),
        38.dp to buildList {
          add(modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.15f, denseFont = modDense))
          add(modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.25f, denseFont = true))
          if (isMacOsHost) {
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = modDense))
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = modDense))
          } else {
            add(modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = modDense))
            add(modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = modDense))
          }
          add(utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 2.5f, role = PcKeyRole.NORMAL, denseFont = true))
          add(enterKeySpec(weight = 1.4f))
        },
      )

      PcKeyboardPortraitTab.NUMPAD -> listOf(
        42.dp to listOf(
          modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.1f, denseFont = modDense),
          lockSpec("Num", KeyEvent.KEYCODE_NUM_LOCK, LockLedKind.NUM),
          utilitySpec("/", KeyEvent.KEYCODE_NUMPAD_DIVIDE),
          utilitySpec("*", KeyEvent.KEYCODE_NUMPAD_MULTIPLY),
          utilitySpec("-", KeyEvent.KEYCODE_NUMPAD_SUBTRACT),
        ),
        42.dp to listOf(
          modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 1.1f, denseFont = true),
          numNavSpec("7", "Home", KeyEvent.KEYCODE_NUMPAD_7),
          numNavSpec("8", "↑", KeyEvent.KEYCODE_NUMPAD_8),
          numNavSpec("9", "PgUp", KeyEvent.KEYCODE_NUMPAD_9),
          utilitySpec("+", KeyEvent.KEYCODE_NUMPAD_ADD),
        ),
        42.dp to listOf(
          modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.1f, denseFont = modDense),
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
          backspaceKeySpec(),
        ),
        42.dp to listOf(
          utilitySpec("Esc", KeyEvent.KEYCODE_ESCAPE, weight = 1.1f, denseFont = true),
          numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
          numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
          enterKeySpec(KeyEvent.KEYCODE_NUMPAD_ENTER),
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
  fRowHeight: Dp,
  mainRowHeight: Dp,
  rowGap: Dp,
  includeTopUtilityStrip: Boolean,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val ctrlLabel = if (isMacOsHost) "⌃" else "Ctrl"
  val altLabel = if (isMacOsHost) "⌥" else "Alt"
  val winLabel = if (isMacOsHost) "⌘" else "Win"

  val rows: List<Pair<Dp, List<PcKeyCapSpec>>> = remember(isMacOsHost, compactHorizontal, fRowHeight, mainRowHeight, includeTopUtilityStrip) {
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
              modifierSpec("⌘", KeyEvent.KEYCODE_META_RIGHT, denseFont = false)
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
          backspaceKeySpec(weight = 2.0f),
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
          enterKeySpec(weight = 2.25f),
        ),
      )
      add(
        mainRowHeight to listOf(
          modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, weight = 2.40f, denseFont = true),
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
          arrowKeySpec(MinimalGlyph.KEY_ARROW_UP, KeyEvent.KEYCODE_DPAD_UP, weight = 1.20f),
          modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_RIGHT, weight = 1.40f, denseFont = true),
        ),
      )
      add(
        mainRowHeight to if (isMacOsHost) {
          listOf(
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.20f, denseFont = false),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = false),
            modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.20f, denseFont = false),
            utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 4.85f, role = PcKeyRole.NORMAL, denseFont = true),
            modifierSpec(winLabel, KeyEvent.KEYCODE_META_RIGHT, weight = 1.00f, denseFont = false),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_RIGHT, weight = 0.95f, denseFont = false),
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_RIGHT, weight = 0.95f, denseFont = false),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.20f),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.20f),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.40f),
          )
        } else {
          listOf(
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_LEFT, weight = 1.20f, denseFont = true),
            modifierSpec(winLabel, KeyEvent.KEYCODE_META_LEFT, weight = 1.05f, denseFont = true),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_LEFT, weight = 1.05f, denseFont = true),
            utilitySpec("Space", KeyEvent.KEYCODE_SPACE, weight = 5.00f, role = PcKeyRole.NORMAL, denseFont = true),
            modifierSpec(altLabel, KeyEvent.KEYCODE_ALT_RIGHT, weight = 1.00f, denseFont = true),
            utilitySpec(if (compactHorizontal) "App" else "Menu", KeyEvent.KEYCODE_MENU, weight = 0.95f, denseFont = true),
            modifierSpec(ctrlLabel, KeyEvent.KEYCODE_CTRL_RIGHT, weight = 0.95f, denseFont = true),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT, weight = 1.20f),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN, weight = 1.20f),
            arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT, weight = 1.40f),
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
  rowHeight: Dp,
  rowGap: Dp,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
  val rows: List<List<PcKeyCapSpec>> = remember(isMacOsHost) {
    listOf(
      listOf(
        utilitySpec("PrtSc", KeyEvent.KEYCODE_SYSRQ, denseFont = true),
        lockSpec("ScrLk", KeyEvent.KEYCODE_SCROLL_LOCK, LockLedKind.SCROLL),
        PcKeyCapSpec(primaryLabel = "Pause", target = PcKeyTarget.pauseBreak(), role = PcKeyRole.UTILITY, denseFont = true),
        if (isMacOsHost) {
          modifierSpec("⌘", KeyEvent.KEYCODE_META_RIGHT, denseFont = false)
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
        else modifierSpec("Win", KeyEvent.KEYCODE_META_RIGHT, denseFont = true),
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
        modifierSpec(if (isMacOsHost) "⌃" else "Ctrl", KeyEvent.KEYCODE_CTRL_LEFT, denseFont = !isMacOsHost),
        arrowKeySpec(MinimalGlyph.KEY_ARROW_UP, KeyEvent.KEYCODE_DPAD_UP),
        modifierSpec("Shift", KeyEvent.KEYCODE_SHIFT_LEFT, denseFont = true),
        backspaceKeySpec(),
        spacerSpec(0.3f),
        numNavSpec("1", "End", KeyEvent.KEYCODE_NUMPAD_1),
        numNavSpec("2", "↓", KeyEvent.KEYCODE_NUMPAD_2),
        numNavSpec("3", "PgDn", KeyEvent.KEYCODE_NUMPAD_3),
        enterKeySpec(KeyEvent.KEYCODE_NUMPAD_ENTER),
      ),
      listOf(
        arrowKeySpec(MinimalGlyph.KEY_ARROW_LEFT, KeyEvent.KEYCODE_DPAD_LEFT),
        arrowKeySpec(MinimalGlyph.KEY_ARROW_DOWN, KeyEvent.KEYCODE_DPAD_DOWN),
        arrowKeySpec(MinimalGlyph.KEY_ARROW_RIGHT, KeyEvent.KEYCODE_DPAD_RIGHT),
        modifierSpec(if (isMacOsHost) "⌥" else "Alt", KeyEvent.KEYCODE_ALT_LEFT, denseFont = !isMacOsHost),
        spacerSpec(0.3f),
        numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
        numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
        enterKeySpec(),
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
  topRowH: Dp,
  numRowH: Dp,
  rowGap: Dp,
  controller: VirtualPcKeyboardController,
  visualState: PcKeyboardVisualState,
) {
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
          modifierSpec("⌘", KeyEvent.KEYCODE_META_RIGHT, denseFont = false)
        } else {
          modifierSpec("Win", KeyEvent.KEYCODE_META_RIGHT, denseFont = true)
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
        backspaceKeySpec(),
      ),
      numRowH to listOf(
        utilitySpec(if (isMacOsHost) "Ins" else "Apps", if (isMacOsHost) KeyEvent.KEYCODE_INSERT else KeyEvent.KEYCODE_MENU, denseFont = true),
        numNavSpec("0", "Ins", KeyEvent.KEYCODE_NUMPAD_0, weight = 2.0f),
        numNavSpec(".", "Del", KeyEvent.KEYCODE_NUMPAD_DOT),
        enterKeySpec(KeyEvent.KEYCODE_NUMPAD_ENTER),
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
          rowHeight = rowHeight,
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
  rowHeight: Dp,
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
  val activeAccent = palette.controlledAccent
  val tallCap = !compactHorizontal && rowHeight >= 48.dp
  val extraTallCap = !compactHorizontal && rowHeight >= 58.dp
  val cornerRadius = when {
    compactHorizontal -> 5.dp
    tallCap -> 8.dp
    else -> 7.dp
  }
  val shape = RoundedCornerShape(cornerRadius)
  val isDownVisual = isFingerDown || modLatchState != PcModifierLatchState.IDLE

  val skirtColor = when {
    isDownVisual -> if (isLightTheme) Color(0xFFC5CCD7) else Color(0xFF151721)
    isLightTheme -> Color(0xFFD5DAE3)
    else -> Color(0xFF0A0A0E)
  }
  val skirtBorderColor = when {
    isDownVisual -> activeAccent.copy(alpha = 0.55f)
    isLightTheme -> BorderStrong
    else -> Color(0xFF23242D)
  }

  val faceColor = when {
    spec.role == PcKeyRole.DANGER -> if (isLightTheme) StatusDanger.copy(alpha = 0.14f) else StatusDanger.copy(alpha = 0.22f)
    isDownVisual -> if (isLightTheme) Color(0xFFE2E6EE) else Color(0xFF343746)
    spec.role == PcKeyRole.PRIMARY_ACTION -> if (isLightTheme) activeAccent.copy(alpha = 0.14f) else activeAccent.copy(alpha = 0.22f)
    spec.role == PcKeyRole.UTILITY || spec.role == PcKeyRole.MODIFIER || spec.role == PcKeyRole.LOCK ->
      if (isLightTheme) Color(0xFFEBEFF5) else Color(0xFF1D1F28)
    else -> if (isLightTheme) Color(0xFFFFFFFF) else Color(0xFF272935)
  }

  val faceBorderColor = when {
    spec.role == PcKeyRole.DANGER -> StatusDanger.copy(alpha = 0.65f)
    isDownVisual -> activeAccent.copy(alpha = 0.85f)
    spec.role == PcKeyRole.PRIMARY_ACTION -> activeAccent.copy(alpha = 0.55f)
    isLockedOn -> StatusSuccess.copy(alpha = 0.6f)
    spec.role == PcKeyRole.MODIFIER -> if (isLightTheme) Color(0xFFBAC0CC) else Color(0xFF474A5A)
    else -> BorderStrong
  }

  val mainLabelColor = when {
    spec.role == PcKeyRole.DANGER -> StatusDanger
    isDownVisual && !isLightTheme -> AccentWhite
    spec.role == PcKeyRole.PRIMARY_ACTION -> activeAccent
    else -> TextPrimary
  }

  val shiftActive = visualState.isShiftEffective
  val (resolvedMain, resolvedSub) = remember(spec, shiftActive, visualState.numLockOn) {
    when {
      spec.isLetter -> spec.primaryLabel.uppercase() to null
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

  val dualCapLayout = remember(rowHeight, compactHorizontal, spec.isDigitKey) {
    resolvePcDualSymbolCapLayout(
      rowHeightDp = rowHeight.value,
      compactHorizontal = compactHorizontal,
      isDigitKey = spec.isDigitKey,
    )
  }
  val compactVertical = rowHeight <= 34.dp
  val mainFontSize: TextUnit = when {
    compactHorizontal && spec.denseFont -> 9.sp
    compactHorizontal -> 11.5.sp
    extraTallCap && (spec.denseFont || resolvedMain.length >= 4) -> 12.sp
    tallCap && (spec.denseFont || resolvedMain.length >= 4) -> 11.5.sp
    spec.denseFont || resolvedMain.length >= 4 -> 10.sp
    extraTallCap -> 16.sp
    tallCap -> 15.sp
    else -> 13.sp
  }
  val cornerDualMainFontSize: TextUnit = when {
    compactHorizontal -> mainFontSize
    extraTallCap && (spec.isDigitKey || (spec.flipWithNumLock && resolvedMain.length == 1)) -> 17.sp
    tallCap && (spec.isDigitKey || (spec.flipWithNumLock && resolvedMain.length == 1)) -> 16.sp
    spec.isDigitKey || (spec.flipWithNumLock && resolvedMain.length == 1) -> 14.sp
    extraTallCap && spec.shiftLabel != null && !spec.denseFont && resolvedMain.length <= 2 -> 16.5.sp
    tallCap && spec.shiftLabel != null && !spec.denseFont && resolvedMain.length <= 2 -> 15.5.sp
    spec.shiftLabel != null && !spec.denseFont && resolvedMain.length <= 2 -> 13.5.sp
    else -> mainFontSize
  }

  val outerPadH = when {
    compactHorizontal -> 0.75.dp
    tallCap -> 2.dp
    else -> 1.5.dp
  }
  val outerPadV = when {
    compactHorizontal -> 1.dp
    tallCap -> 2.dp
    else -> 1.5.dp
  }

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
    }

    if (spec.icon != null) {
      val iconSize = when (spec.icon) {
        MinimalGlyph.KEY_BACKSPACE -> when {
          compactHorizontal -> 13.dp
          tallCap -> 20.dp
          else -> 17.dp
        }
        MinimalGlyph.KEY_ENTER -> when {
          compactHorizontal -> 12.dp
          tallCap -> 18.dp
          else -> 15.dp
        }
        else -> when {
          compactHorizontal -> 11.dp
          tallCap -> 17.dp
          else -> 14.dp
        }
      }
      MinimalVectorIcon(
        glyph = spec.icon,
        tint = mainLabelColor,
        modifier = Modifier
          .align(Alignment.Center)
          .size(iconSize),
      )
    } else if (resolvedSub == null || dualCapLayout == PcDualSymbolCapLayout.CENTER_WITH_TOP_END_SUB) {
      if (resolvedSub != null) {
        val cornerSubFontSize = when {
          compactHorizontal -> 7.5.sp
          tallCap -> 10.sp
          else -> 8.5.sp
        }
        Text(
          text = resolvedSub,
          fontSize = cornerSubFontSize,
          lineHeight = (cornerSubFontSize.value + 1.5f).sp,
          fontFamily = FontFamily.SansSerif,
          color = if (spec.flipWithNumLock) TextMuted else TextSecondary,
          maxLines = 1,
          softWrap = false,
          modifier = Modifier
            .align(Alignment.TopEnd)
            .padding(
              top = if (tallCap) 2.dp else 1.dp,
              end = when {
                compactHorizontal -> 2.dp
                spec.flipWithNumLock -> 3.5.dp
                tallCap -> 3.5.dp
                else -> 2.5.dp
              },
            ),
        )
      }
      Text(
        text = resolvedMain,
        fontSize = cornerDualMainFontSize,
        lineHeight = (cornerDualMainFontSize.value + 2f).sp,
        fontFamily = FontFamily.SansSerif,
        fontWeight = if (isDownVisual || spec.role == PcKeyRole.PRIMARY_ACTION) FontWeight.SemiBold else FontWeight.Medium,
        color = mainLabelColor,
        maxLines = 1,
        softWrap = false,
        overflow = TextOverflow.Clip,
        modifier = Modifier
          .align(Alignment.Center)
          .let { base ->
            if (compactVertical && !compactHorizontal && resolvedSub != null && !spec.flipWithNumLock) {
              base.padding(top = 1.dp, end = 4.dp)
            } else {
              base
            }
          },
      )
    } else if (spec.flipWithNumLock) {
      Column(
        modifier = Modifier.align(Alignment.Center),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(if (tallCap) 2.dp else 1.dp),
      ) {
        Text(
          text = resolvedMain,
          fontSize = if (tallCap) 16.sp else 13.5.sp,
          lineHeight = if (tallCap) 17.5.sp else 15.sp,
          fontFamily = FontFamily.SansSerif,
          fontWeight = if (isDownVisual) FontWeight.Bold else FontWeight.SemiBold,
          color = mainLabelColor,
          maxLines = 1,
          softWrap = false,
        )
        Text(
          text = resolvedSub,
          fontSize = if (tallCap) 10.sp else 9.sp,
          lineHeight = if (tallCap) 11.sp else 10.sp,
          fontFamily = FontFamily.SansSerif,
          fontWeight = FontWeight.Normal,
          color = TextMuted,
          maxLines = 1,
          softWrap = false,
        )
      }
    } else {
      Column(
        modifier = Modifier.align(Alignment.Center),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(if (tallCap) 2.dp else 1.dp),
      ) {
        Text(
          text = resolvedSub,
          fontSize = if (tallCap) 12.sp else 11.sp,
          lineHeight = if (tallCap) 13.sp else 12.sp,
          fontFamily = FontFamily.SansSerif,
          fontWeight = FontWeight.Normal,
          color = TextSecondary,
          maxLines = 1,
          softWrap = false,
        )
        Text(
          text = resolvedMain,
          fontSize = if (tallCap) 16.5.sp else 15.sp,
          lineHeight = if (tallCap) 18.sp else 16.sp,
          fontFamily = FontFamily.SansSerif,
          fontWeight = if (isDownVisual) FontWeight.Bold else FontWeight.SemiBold,
          color = mainLabelColor,
          maxLines = 1,
          softWrap = false,
        )
      }
    }
  }
}
