package com.ldq.rdp.ui.session

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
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
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.DirectStreamProtocol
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
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlin.math.roundToInt

data class ExtendUiState(
  val enabled: Boolean = false,
  val sessionId: String = "",
  val hostName: String = "",
  val placement: Int = DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT,
  val orientation: String = "landscape",
  val width: Int = 1920,
  val height: Int = 1080,
  val nativeWidth: Int = 1920,
  val nativeHeight: Int = 1080,
  val fps: Int = 60,
  val bitrateMbps: Int = 14,
  val scalePercent: Int = 125,
  val adaptiveCutout: Boolean = false,
  val nativeMode: Boolean = true,
  val viewOnly: Boolean = false,
  val tabletMultiTouch: Boolean = true,
  val virtualMouse: Boolean = false,
  val touchTab: Int = 0, // 0 = 屏幕触控, 1 = 鼠标指针
  val customBitrateTab: Boolean = false,
)

private enum class ExtendPanelPage(val title: String) {
  HOME("控制面板"),
  DISPLAY("显示与画质"),
  INPUT("触控与指针"),
  MORE("更多设置"),
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ExtendControlPanelOverlay(
  state: ExtendUiState,
  isConnected: Boolean,
  stats: ConnectionStats,
  keyboardActive: Boolean,
  preferredScreenKeyboard: PreferredScreenKeyboard = PreferredScreenKeyboard.SYSTEM,
  onSelectPreferredScreenKeyboard: (PreferredScreenKeyboard) -> Unit = {},
  showStatsHud: Boolean,
  mouseSensitivity: Float,
  anchorXFraction: Float = 1.0f,
  anchorYFraction: Float = 0.0f,
  revealProgress: Float = 1f,
  isClosing: Boolean = false,
  isInteractive: Boolean = true,
  overlayRegistry: OverlayBoundsRegistry,
  onDismiss: () -> Unit,
  onUpdateState: (ExtendUiState, Boolean) -> Unit,
  onSensitivityChanged: (Float) -> Unit,
  onToggleStatsHud: (Boolean) -> Unit,
  onOpenKeyboard: () -> Unit,
  onShowDesktop: () -> Unit,
  onTaskView: () -> Unit,
  onSyncClipboard: () -> Unit,
  onDisconnect: () -> Unit,
) {
  val context = LocalContext.current
  val palette = LocalLdqPalette.current
  val panelSurfaceColor = if (palette.isLight) Color(0xF7FFFFFF) else Color(0xF5111116)
  var page by remember { mutableStateOf(ExtendPanelPage.HOME) }
  var expandRes by remember { mutableStateOf(false) }
  var expandScale by remember { mutableStateOf(false) }
  var localSens by remember(mouseSensitivity) { mutableFloatStateOf(mouseSensitivity.coerceIn(0.2f, 2.5f)) }

  val touchSummary = when {
    state.viewOnly -> "仅观看"
    state.touchTab != 0 -> "鼠标指针"
    state.virtualMouse -> "虚拟鼠标"
    state.tabletMultiTouch -> "平板触控"
    else -> "屏幕触控"
  }

  if (isInteractive) {
    Box(
      modifier = Modifier
        .fillMaxSize()
        .pointerInput(Unit) {
          detectTapGestures(onTap = { onDismiss() })
        },
    )
  }

  AnchoredControlPanelBox(
    anchorXFraction = anchorXFraction,
    anchorYFraction = anchorYFraction,
    revealProgress = revealProgress,
    isClosing = isClosing,
  ) { panelWidth, panelMaxHeight ->
    Surface(
      modifier = Modifier
        .width(panelWidth)
        .heightIn(max = panelMaxHeight)
        .pointerInput(isInteractive) {
          if (isInteractive) {
            detectTapGestures { }
          }
        }
        .then(
          if (isInteractive) {
            Modifier.registerBlockingOverlay(overlayRegistry, "extend_control_panel")
          } else {
            Modifier
          },
        ),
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
          if (page == ExtendPanelPage.HOME) {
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
                  text = state.hostName.ifBlank { "无线副屏" },
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                  modifier = Modifier.weight(1f, fill = false),
                )
                MinimalTag(
                  text = if (stats.codecLabel != "--") "${stats.codecLabel} · 副屏" else "无线副屏",
                  textColor = TextSecondary,
                )
              }
              Text(
                text = "${state.width}×${state.height} · ${state.fps}fps · $touchSummary",
                style = MaterialTheme.typography.labelSmall,
                color = TextSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
              )
            }
          } else {
            Row(
              modifier = Modifier
                .weight(1f)
                .clip(RoundedCornerShape(8.dp))
                .clickable {
                  page = ExtendPanelPage.HOME
                  expandRes = false
                  expandScale = false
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
                text = page.title,
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
                maxLines = 1,
              )
            }
          }

          TextButton(
            onClick = onDismiss,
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
            when (page) {
              ExtendPanelPage.HOME -> {
                PanelQuickTileRow(tileCount = 4) { tileModifier ->
                  PanelQuickTile(
                    label = "退出副屏",
                    glyph = MinimalGlyph.POWER,
                    danger = true,
                    onClick = {
                      onDismiss()
                      onDisconnect()
                    },
                    modifier = tileModifier,
                  )
                  PanelQuickTile(
                    label = if (state.orientation == "portrait") "竖屏中" else "旋转屏幕",
                    glyph = MinimalGlyph.MONITOR,
                    active = state.orientation == "portrait",
                    onClick = {
                      val nextOrient = if (state.orientation == "portrait") "landscape" else "portrait"
                      val (nw, nh) = if (state.nativeMode) {
                        DeviceDisplayResolver.resolveExtendNativeSize(context, nextOrient, state.adaptiveCutout)
                      } else {
                        DeviceDisplayResolver.normalizeExtendSize(state.width, state.height, nextOrient)
                      }
                      onUpdateState(
                        state.copy(orientation = nextOrient, width = nw, height = nh),
                        true,
                      )
                    },
                    modifier = tileModifier,
                  )
                  PanelQuickTile(
                    label = "仅观看",
                    glyph = MinimalGlyph.EYE,
                    active = state.viewOnly,
                    onClick = {
                      onUpdateState(state.copy(viewOnly = !state.viewOnly), false)
                    },
                    modifier = tileModifier,
                  )
                  PanelQuickTile(
                    label = if (keyboardActive) "收起键盘" else "屏幕键盘",
                    glyph = MinimalGlyph.KEYBOARD,
                    active = keyboardActive,
                    enabled = !state.viewOnly,
                    onClick = {
                      onDismiss()
                      onOpenKeyboard()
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
                      label = "显示桌面",
                      enabled = !state.viewOnly,
                      onClick = onShowDesktop,
                      modifier = Modifier.weight(1f),
                    )
                    PanelActionChip(
                      label = "所有窗口",
                      enabled = !state.viewOnly,
                      onClick = onTaskView,
                      modifier = Modifier.weight(1f),
                    )
                    PanelActionChip(
                      label = "同步剪贴板",
                      onClick = onSyncClipboard,
                      modifier = Modifier.weight(1.1f),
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
                      title = "显示与画质",
                      leadingGlyph = MinimalGlyph.NAV_DISPLAY,
                      value = if (state.nativeMode) {
                        "跟随本机 · ${state.fps}fps"
                      } else {
                        "${state.width}×${state.height} · ${state.fps}fps"
                      },
                      onClick = { page = ExtendPanelPage.DISPLAY },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "触控与指针",
                      leadingGlyph = MinimalGlyph.NAV_INPUT,
                      value = touchSummary,
                      onClick = { page = ExtendPanelPage.INPUT },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "更多设置",
                      leadingGlyph = MinimalGlyph.NAV_MORE,
                      value = if (state.adaptiveCutout) "防遮挡已开" else "",
                      onClick = { page = ExtendPanelPage.MORE },
                    )
                  }
                }
              }

              ExtendPanelPage.DISPLAY -> {
                val (orientedNatW, orientedNatH) = DeviceDisplayResolver.resolveExtendNativeSize(
                  context = context,
                  orientation = state.orientation,
                  adaptiveCutout = state.adaptiveCutout,
                )
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(12.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 2.dp)) {
                    PanelNavRow(
                      title = "分辨率",
                      value = if (state.nativeMode) {
                        "跟随当前 (${orientedNatW}×${orientedNatH})"
                      } else {
                        "${state.width}×${state.height}"
                      },
                      expanded = expandRes,
                      onClick = {
                        expandRes = !expandRes
                        if (expandRes) expandScale = false
                      },
                    )
                    if (expandRes) {
                      FlowRow(
                        modifier = Modifier
                          .fillMaxWidth()
                          .padding(bottom = 10.dp),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        MinimalChip(
                          label = "跟随当前 (${orientedNatW}×${orientedNatH})",
                          selected = state.nativeMode,
                          onClick = {
                            onUpdateState(
                              state.copy(nativeMode = true, width = orientedNatW, height = orientedNatH),
                              true,
                            )
                            expandRes = false
                          },
                        )
                        listOf(1920 to 1080, 2560 to 1440, 2560 to 1600, 3840 to 2160).forEach { (pw, ph) ->
                          val (rw, rh) = if (state.orientation == "portrait") ph to pw else pw to ph
                          MinimalChip(
                            label = "${rw}×${rh}",
                            selected = !state.nativeMode && state.width == rw && state.height == rh,
                            onClick = {
                              onUpdateState(state.copy(nativeMode = false, width = rw, height = rh), true)
                              expandRes = false
                            },
                          )
                        }
                      }
                    }

                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "显示缩放",
                      value = if (state.scalePercent <= 0) "默认" else "${state.scalePercent}%",
                      expanded = expandScale,
                      onClick = {
                        expandScale = !expandScale
                        if (expandScale) expandRes = false
                      },
                    )
                    if (expandScale) {
                      FlowRow(
                        modifier = Modifier
                          .fillMaxWidth()
                          .padding(bottom = 10.dp),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        listOf(100, 125, 150, 175, 200).forEach { pct ->
                          MinimalChip(
                            label = "${pct}%",
                            selected = state.scalePercent == pct,
                            onClick = {
                              onUpdateState(state.copy(scalePercent = pct), true)
                              expandScale = false
                            },
                          )
                        }
                      }
                    }

                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    Row(
                      modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 8.dp),
                      horizontalArrangement = Arrangement.SpaceBetween,
                      verticalAlignment = Alignment.CenterVertically,
                    ) {
                      Text(
                        text = "屏幕方向",
                        style = MaterialTheme.typography.bodyMedium,
                        color = TextPrimary,
                      )
                      Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        listOf("landscape" to "横向", "portrait" to "纵向").forEach { (orientKey, orientLabel) ->
                          MinimalChip(
                            label = orientLabel,
                            selected = (orientKey == "portrait") == (state.orientation == "portrait"),
                            onClick = {
                              if (state.orientation != orientKey) {
                                val (nw, nh) = if (state.nativeMode) {
                                  DeviceDisplayResolver.resolveExtendNativeSize(context, orientKey, state.adaptiveCutout)
                                } else {
                                  DeviceDisplayResolver.normalizeExtendSize(state.width, state.height, orientKey)
                                }
                                onUpdateState(state.copy(orientation = orientKey, width = nw, height = nh), true)
                              }
                            },
                          )
                        }
                      }
                    }
                  }
                }

                PanelSectionCard(title = "帧率与码率") {
                  val fpsPresets = listOf(30, 60, 90, 120)
                  val fpsIdx = fpsPresets.indexOf(state.fps).coerceAtLeast(0)
                  SegmentedControl(
                    options = fpsPresets.map { "${it}fps" },
                    selectedIndex = fpsIdx,
                    onSelect = { idx ->
                      onUpdateState(state.copy(fps = fpsPresets[idx]), true)
                    },
                    modifier = Modifier.fillMaxWidth(),
                  )

                  Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row(
                      modifier = Modifier.fillMaxWidth(),
                      horizontalArrangement = Arrangement.SpaceBetween,
                      verticalAlignment = Alignment.CenterVertically,
                    ) {
                      Text(
                        text = "目标码率",
                        style = MaterialTheme.typography.bodySmall,
                        color = TextPrimary,
                      )
                      Text(
                        text = "${state.bitrateMbps} Mbps",
                        style = MaterialTheme.typography.labelMedium,
                        fontFamily = FontFamily.Monospace,
                        color = TextSecondary,
                      )
                    }
                    FlowRow(
                      modifier = Modifier.fillMaxWidth(),
                      horizontalArrangement = Arrangement.spacedBy(6.dp),
                      verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      listOf(
                        8 to "高清 8M",
                        10 to "自动 10M",
                        14 to "超清 14M",
                        30 to "原画 30M",
                        60 to "60M",
                        120 to "120M",
                        200 to "200M",
                      ).forEach { (mbps, lbl) ->
                        MinimalChip(
                          label = lbl,
                          selected = state.bitrateMbps == mbps,
                          onClick = { onUpdateState(state.copy(bitrateMbps = mbps), true) },
                        )
                      }
                    }
                    MinimalSlider(
                      value = com.ldq.rdp.model.ConnectionProfile.bitrateMbpsToSliderProgress(state.bitrateMbps),
                      onValueChange = { v ->
                        onUpdateState(
                          state.copy(bitrateMbps = com.ldq.rdp.model.ConnectionProfile.sliderProgressToBitrateMbps(v)),
                          false,
                        )
                      },
                      onValueChangeFinished = {
                        onUpdateState(state, true)
                      },
                      valueRange = 0f..1f,
                    )
                    val estMbPerMin = (state.bitrateMbps * 7.5).roundToInt()
                    Text(
                      text = "使用流量时，预估消耗：$estMbPerMin MB/分钟",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                  }
                }

                PanelSectionCard(title = "屏幕适配") {
                  MinimalSwitchRow(
                    title = "自适应防遮挡",
                    subtitle = "跟随当前显示屏分辨率时避开摄像头遮挡区域",
                    checked = state.adaptiveCutout,
                    onCheckedChange = { enabled ->
                      val (nw, nh) = if (state.nativeMode) {
                        DeviceDisplayResolver.resolveExtendNativeSize(context, state.orientation, enabled)
                      } else {
                        state.width to state.height
                      }
                      onUpdateState(
                        state.copy(adaptiveCutout = enabled, width = nw, height = nh),
                        state.nativeMode,
                      )
                    },
                  )
                }
              }

              ExtendPanelPage.INPUT -> {
                PanelSectionCard(title = "触控") {
                  SegmentedControl(
                    options = listOf("屏幕触控", "鼠标指针"),
                    selectedIndex = state.touchTab,
                    onSelect = { idx ->
                      onUpdateState(state.copy(touchTab = idx), false)
                    },
                    modifier = Modifier.fillMaxWidth(),
                  )

                  if (state.touchTab == 0) {
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    MinimalSwitchRow(
                      title = "平板触控模式",
                      subtitle = "支持多点触控，不抢占电脑实体鼠标位置",
                      checked = state.tabletMultiTouch,
                      onCheckedChange = { checked ->
                        onUpdateState(
                          state.copy(
                            tabletMultiTouch = checked,
                            virtualMouse = if (checked) false else state.virtualMouse,
                          ),
                          false,
                        )
                      },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    MinimalSwitchRow(
                      title = "虚拟鼠标",
                      subtitle = "滑动屏幕直接控制副屏上的鼠标指针",
                      checked = state.virtualMouse,
                      onCheckedChange = { checked ->
                        onUpdateState(
                          state.copy(
                            virtualMouse = checked,
                            tabletMultiTouch = if (checked) false else state.tabletMultiTouch,
                          ),
                          false,
                        )
                      },
                    )
                  } else {
                    Text(
                      text = "单指移动/点击 · 长按拖拽 · 双指右键/滚轮/缩放 · 三指切窗",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    val tenths = (localSens * 10f).roundToInt().coerceIn(2, 25)
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                      Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                      ) {
                        Text(
                          text = "指针移动灵敏度",
                          style = MaterialTheme.typography.bodySmall,
                          color = TextPrimary,
                        )
                        Text(
                          text = "${tenths / 10}.${tenths % 10}x",
                          style = MaterialTheme.typography.labelMedium,
                          fontFamily = FontFamily.Monospace,
                          color = TextSecondary,
                        )
                      }
                      MinimalSlider(
                        value = localSens,
                        onValueChange = { localSens = ((it * 10f).roundToInt() / 10f).coerceIn(0.2f, 2.5f) },
                        onValueChangeFinished = { onSensitivityChanged(localSens) },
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
                      "点击悬浮键盘按钮时弹出电脑键盘，支持完整物理键位"
                    } else {
                      "点击悬浮键盘按钮时弹出手机系统输入法与快捷工具栏"
                    },
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                }

                PanelSectionCard(title = "交互保护") {
                  MinimalSwitchRow(
                    title = "仅观看模式",
                    subtitle = "关闭屏幕触控与手势响应，仅作为扩展屏幕浏览",
                    checked = state.viewOnly,
                    onCheckedChange = { enabled ->
                      onUpdateState(state.copy(viewOnly = enabled), false)
                    },
                  )
                }
              }

              ExtendPanelPage.MORE -> {
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(12.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  Column(
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                  ) {
                    MinimalSwitchRow(
                      title = "左上角状态监控",
                      subtitle = "显示时长、帧率、带宽与网络延迟",
                      checked = showStatsHud,
                      onCheckedChange = onToggleStatsHud,
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    MinimalSwitchRow(
                      title = "自适应防遮挡",
                      subtitle = "跟随当前显示屏分辨率时避开摄像头遮挡区域",
                      checked = state.adaptiveCutout,
                      onCheckedChange = { enabled ->
                        val (nw, nh) = if (state.nativeMode) {
                          DeviceDisplayResolver.resolveExtendNativeSize(context, state.orientation, enabled)
                        } else {
                          state.width to state.height
                        }
                        onUpdateState(
                          state.copy(adaptiveCutout = enabled, width = nw, height = nh),
                          state.nativeMode,
                        )
                      },
                    )
                  }
                }
              }
            }
            Spacer(modifier = Modifier.height(4.dp))
          }

          Box(
            modifier = Modifier
              .align(Alignment.TopCenter)
              .fillMaxWidth()
              .height(8.dp)
              .background(
                Brush.verticalGradient(
                  colors = listOf(panelSurfaceColor, panelSurfaceColor.copy(alpha = 0f)),
                ),
              ),
          )
          Box(
            modifier = Modifier
              .align(Alignment.BottomCenter)
              .fillMaxWidth()
              .height(8.dp)
              .background(
                Brush.verticalGradient(
                  colors = listOf(panelSurfaceColor.copy(alpha = 0f), panelSurfaceColor),
                ),
              ),
          )
        }
      }
    }
  }
}
