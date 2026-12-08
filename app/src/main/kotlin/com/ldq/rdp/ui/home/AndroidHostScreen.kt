package com.ldq.rdp.ui.home

import android.Manifest
import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.view.inputmethod.InputMethodManager
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.host.AndroidHostImeService
import com.ldq.rdp.host.AndroidHostMode
import com.ldq.rdp.host.AndroidHostQrGenerator
import com.ldq.rdp.host.AndroidHostTrustedRowModel
import com.ldq.rdp.host.buildAndroidHostClientsViewModel
import com.ldq.rdp.host.defaultAndroidHostDeviceName
import com.ldq.rdp.host.filterUnmergedHostTrustedRows
import com.ldq.rdp.host.summarizeAndroidHostPermissions
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.tunnel.HostPairingStatus
import com.ldq.rdp.tunnel.RemoteControllerInfo
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.components.AccessibilityPermissionGuideDialog
import com.ldq.rdp.ui.components.openBatteryOptimizationSettings
import com.ldq.rdp.ui.components.AndroidOsBadge
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.SegmentedControl
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.components.minimalTextFieldColors
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlinx.coroutines.delay

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AndroidHostScreen(
  relayPool: List<RelayPoolEntry>,
  profiles: List<ConnectionProfile> = emptyList(),
  onManageRelayPool: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  onOpenOverlaySettings: () -> Unit,
  onBack: () -> Unit,
) {
  BackHandler(onBack = onBack)
  val context = LocalContext.current
  val lifecycleOwner = LocalLifecycleOwner.current
  val settings by AndroidHostCoordinator.settings.collectAsStateWithLifecycle()
  val uiState by AndroidHostCoordinator.uiState.collectAsStateWithLifecycle()
  val textFieldColors = minimalTextFieldColors()

  LaunchedEffect(Unit) {
    AndroidHostCoordinator.initialize(context)
    AndroidHostCoordinator.syncStandbyOnForeground(context)
  }

  DisposableEffect(Unit) {
    AndroidHostCoordinator.setUiScreenVisible(true)
    onDispose {
      AndroidHostCoordinator.setUiScreenVisible(false)
    }
  }

  DisposableEffect(lifecycleOwner) {
    val observer = LifecycleEventObserver { _, event ->
      if (event == Lifecycle.Event.ON_RESUME) {
        AndroidHostCoordinator.refreshCapabilities(context)
        AndroidHostCoordinator.syncStandbyOnForeground(context)
      }
    }
    lifecycleOwner.lifecycle.addObserver(observer)
    onDispose {
      lifecycleOwner.lifecycle.removeObserver(observer)
    }
  }

  val permSummary = remember(
    uiState.accessibilityReady,
    uiState.overlayReady,
    uiState.writeSettingsGranted,
    uiState.storageAllFilesGranted,
    uiState.imeEnabled,
    uiState.imeSelected,
    uiState.configuredMode,
    uiState.autoDegradedFromControl,
  ) {
    summarizeAndroidHostPermissions(uiState)
  }

  val clientsViewModel = remember(uiState.controllers, uiState.trustedClients) {
    buildAndroidHostClientsViewModel(
      controllers = uiState.controllers,
      trustedClients = uiState.trustedClients,
    )
  }
  val legacyRows = remember(clientsViewModel.trustedRows, profiles) {
    filterUnmergedHostTrustedRows(clientsViewModel.trustedRows, profiles)
  }

  var showAccessibilityGuide by rememberSaveable { mutableStateOf(false) }
  var permissionsExpanded by rememberSaveable { mutableStateOf(permSummary.shouldAutoExpand) }
  var networkConfigExpanded by rememberSaveable { mutableStateOf(false) }
  var renamingClientFp by rememberSaveable { mutableStateOf<String?>(null) }
  var renamingClientDraft by rememberSaveable { mutableStateOf("") }
  var deviceNameDraft by remember(settings.deviceName) { mutableStateOf(settings.deviceName) }
  var copiedPinFeedback by remember { mutableStateOf(false) }
  var copiedRoomFeedback by remember { mutableStateOf(false) }
  var imePickerRefreshSeq by remember { mutableIntStateOf(0) }

  LaunchedEffect(permSummary.shouldAutoExpand) {
    if (permSummary.shouldAutoExpand) {
      permissionsExpanded = true
    }
  }

  LaunchedEffect(imePickerRefreshSeq) {
    if (imePickerRefreshSeq > 0) {
      repeat(8) {
        delay(500L)
        AndroidHostCoordinator.refreshCapabilities(context)
      }
    }
  }

  LaunchedEffect(copiedPinFeedback) {
    if (copiedPinFeedback) {
      delay(2000L)
      copiedPinFeedback = false
    }
  }
  LaunchedEffect(copiedRoomFeedback) {
    if (copiedRoomFeedback) {
      delay(2000L)
      copiedRoomFeedback = false
    }
  }
  LaunchedEffect(uiState.accessibilityReady) {
    if (uiState.accessibilityReady) {
      showAccessibilityGuide = false
    }
  }

  val projectionLauncher = rememberLauncherForActivityResult(
    contract = ActivityResultContracts.StartActivityForResult(),
  ) { result ->
    val data = result.data
    if (result.resultCode == Activity.RESULT_OK && data != null) {
      AndroidHostCoordinator.startWithMediaProjection(context, result.resultCode, data)
    }
  }

  val audioPermLauncher = rememberLauncherForActivityResult(
    contract = ActivityResultContracts.RequestPermission(),
  ) { granted ->
    AndroidHostCoordinator.refreshCapabilities(context)
    if (!granted) {
      Toast.makeText(context, "未授予录音权限，将仅共享屏幕画面（无声）", Toast.LENGTH_SHORT).show()
    }
  }

  fun launchMediaProjectionRequest() {
    val mpm = context.getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
    runCatching {
      projectionLauncher.launch(mpm.createScreenCaptureIntent())
    }.onFailure { err ->
      Toast.makeText(context, "无法拉起屏幕共享授权: ${err.message}", Toast.LENGTH_LONG).show()
    }
  }

  fun copyPlainText(label: String, text: String) {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    cm.setPrimaryClip(ClipData.newPlainText(label, text))
  }

  fun openBatteryOptimizationSettings() {
    openBatteryOptimizationSettings(context, onOpenAppDetailsSettings)
  }

  fun openImeSelectorOrSettings() {
    if (!uiState.imeEnabled) {
      runCatching {
        context.startActivity(
          Intent(Settings.ACTION_INPUT_METHOD_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
        )
      }.onFailure { onOpenAppDetailsSettings() }
    } else {
      val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      if (imm != null) {
        AndroidHostImeService.recordCurrentNonLdqImeIfApplicable(context)
        imm.showInputMethodPicker()
        imePickerRefreshSeq++
      } else {
        runCatching {
          context.startActivity(
            Intent(Settings.ACTION_INPUT_METHOD_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
          )
        }.onFailure { onOpenAppDetailsSettings() }
      }
    }
  }

  BoxWithConstraints(
    modifier = Modifier
      .fillMaxSize()
      .background(AppBackground)
      .safeDrawingPadding(),
    contentAlignment = Alignment.TopCenter,
  ) {
    val compactLayout = maxWidth < 600.dp
    Column(
      modifier = Modifier
        .fillMaxSize()
        .widthIn(max = 980.dp)
        .padding(
          horizontal = if (compactLayout) 16.dp else 24.dp,
          vertical = if (compactLayout) 14.dp else 20.dp,
        ),
      verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
      // Top header bar (aligned with Desktop panel-header).
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Row(
          horizontalArrangement = Arrangement.spacedBy(10.dp),
          verticalAlignment = Alignment.CenterVertically,
        ) {
          OutlinedButton(
            onClick = onBack,
            modifier = Modifier.height(34.dp),
            shape = RoundedCornerShape(9.dp),
            border = BorderStroke(1.dp, HairlineBorder),
            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
          ) {
            Row(
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
              MinimalVectorIcon(
                glyph = MinimalGlyph.CHEVRON_LEFT,
                tint = TextSecondary,
                modifier = Modifier.size(14.dp),
              )
              Text(
                text = "返回",
                style = MaterialTheme.typography.labelLarge,
                color = TextSecondary,
                maxLines = 1,
                softWrap = false,
              )
            }
          }
          AndroidOsBadge(modifier = Modifier.size(22.dp))
          Text(
            text = "作为被控端",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
            color = TextPrimary,
          )
        }
        Row(
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          StatusDot(
            color = when {
              uiState.awaitingConsentFrom.isNotBlank() || uiState.starting -> StatusWarning
              uiState.streaming -> StatusSuccess
              uiState.running || uiState.standbyActive ->
                if (uiState.standbyPausedLocked || uiState.autoDegradedFromControl) StatusWarning else StatusSuccess
              else -> TextMuted
            },
          )
          Text(
            text = when {
              uiState.awaitingConsentFrom.isNotBlank() -> "等待授权"
              uiState.streaming -> "推流中"
              uiState.hasMediaProjection -> "共享待机"
              uiState.standbyPausedLocked -> "锁屏休眠"
              uiState.running || uiState.standbyActive -> "轻待机在线"
              uiState.starting -> "启动中"
              else -> "未启动"
            },
            style = MaterialTheme.typography.labelMedium,
            color = TextSecondary,
          )
        }
      }

      Column(
        modifier = Modifier
          .fillMaxWidth()
          .weight(1f)
          .verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(12.dp),
      ) {
        if (uiState.lastError.isNotBlank()) {
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(12.dp),
            color = StatusDanger.copy(alpha = 0.10f),
            border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.40f)),
          ) {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 10.dp),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Text(
                text = uiState.lastError,
                style = MaterialTheme.typography.bodySmall,
                color = StatusDanger,
                modifier = Modifier.weight(1f).padding(end = 8.dp),
              )
              TextButton(
                onClick = { AndroidHostCoordinator.clearError() },
                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
              ) {
                Text("关闭", style = MaterialTheme.typography.labelMedium, color = StatusDanger)
              }
            }
          }
        }

        // 1. Service Status Strip (aligned with Desktop `.host-status-strip`).
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(
            1.dp,
            if (uiState.running || uiState.standbyActive) StatusSuccess.copy(alpha = 0.45f) else HairlineBorder,
          ),
        ) {
          val hostDisplay = uiState.hostName.ifBlank { settings.deviceName }
          val statusSubText = when {
            uiState.awaitingConsentFrom.isNotBlank() ->
              "${uiState.awaitingConsentFrom} 正在请求查看屏幕，请在系统弹窗确认"
            uiState.streaming -> {
              val names = uiState.controllers.mapNotNull { it.deviceName.takeIf { n -> n.isNotBlank() } }
              if (names.isNotEmpty()) {
                "正在向 ${names.joinToString("、")} 共享屏幕"
              } else {
                "正在向已授权设备共享屏幕"
              }
            }
            uiState.hasMediaProjection -> "已获取屏幕共享授权 · 等待控制端接入或重连"
            uiState.standbyPausedLocked -> "设备已锁屏 · 通道已自动休眠，解锁后自动恢复在线"
            uiState.running || uiState.standbyActive ->
              "轻待机在线（未录屏）· 仅未锁屏可连入，控制端接入时弹出系统录屏确认"
            uiState.starting -> "正在拉起屏幕共享授权..."
            else -> "开启轻待机后，无需提前录屏即可显示在线，控制端接入时再弹窗授权"
          }
          val statusLabel = when {
            uiState.awaitingConsentFrom.isNotBlank() -> "等待确认"
            uiState.streaming -> "推流中"
            uiState.hasMediaProjection -> "共享就绪"
            uiState.standbyPausedLocked -> "锁屏休眠"
            uiState.running || uiState.standbyActive -> "轻待机在线"
            uiState.starting -> "启动中"
            else -> "未启动"
          }
          val statusBadgeColor = when {
            uiState.awaitingConsentFrom.isNotBlank() || uiState.starting || uiState.standbyPausedLocked -> StatusWarning
            uiState.streaming || uiState.hasMediaProjection || uiState.running || uiState.standbyActive -> StatusSuccess
            else -> TextMuted
          }
          val modeBadgeColor = if (uiState.effectiveMode == AndroidHostMode.REMOTE_CONTROL) {
            StatusSuccess
          } else {
            StatusWarning
          }

          @Composable
          fun StatusMetaColumn(modifier: Modifier = Modifier) {
            Column(
              modifier = modifier,
              verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
              ) {
                StatusDot(color = statusBadgeColor)
                Text(
                  text = hostDisplay,
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                  modifier = Modifier.weight(1f, fill = false),
                )
              }
              FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
              ) {
                MinimalTag(text = statusLabel, textColor = statusBadgeColor)
                MinimalTag(text = uiState.effectiveMode.label, textColor = modeBadgeColor)
                if (uiState.streaming && uiState.streamWidth > 0 && uiState.streamHeight > 0) {
                  val codec = uiState.videoCodecLabel.ifBlank { "H.264" }
                  val audioPart = if (uiState.audioCapturing) " · 有声" else ""
                  MinimalTag(
                    text = "$codec · ${uiState.streamWidth}×${uiState.streamHeight} · ${uiState.streamFps}fps$audioPart",
                    textColor = TextSecondary,
                  )
                }
              }
              Text(
                text = statusSubText,
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            }
          }

          @Composable
          fun ServiceActionButtons(fullWidthPrimary: Boolean) {
            if (uiState.hasMediaProjection) {
              Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
                modifier = if (fullWidthPrimary) Modifier.fillMaxWidth() else Modifier,
              ) {
                if (uiState.room.isNotBlank()) {
                  OutlinedButton(
                    onClick = {
                      copyPlainText("ldq-host-room", uiState.room)
                      copiedRoomFeedback = true
                    },
                    modifier = Modifier
                      .let { if (fullWidthPrimary) it.weight(1f) else it }
                      .height(36.dp),
                    shape = RoundedCornerShape(9.dp),
                    border = BorderStroke(1.dp, HairlineBorder),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = if (copiedRoomFeedback) "已复制房间 ✓" else "复制房间标识",
                      style = MaterialTheme.typography.labelMedium,
                      color = if (copiedRoomFeedback) StatusSuccess else TextSecondary,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
                OutlinedButton(
                  onClick = { AndroidHostCoordinator.stopHost(context) },
                  modifier = Modifier
                    .let { if (fullWidthPrimary) it.weight(1f) else it }
                    .height(36.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.55f)),
                  contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "停止共享",
                    style = MaterialTheme.typography.labelMedium,
                    fontWeight = FontWeight.SemiBold,
                    color = StatusDanger,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
            } else if (uiState.running || uiState.standbyActive) {
              FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
                modifier = if (fullWidthPrimary) Modifier.fillMaxWidth() else Modifier,
              ) {
                if (uiState.room.isNotBlank()) {
                  OutlinedButton(
                    onClick = {
                      copyPlainText("ldq-host-room", uiState.room)
                      copiedRoomFeedback = true
                    },
                    modifier = Modifier.height(36.dp),
                    shape = RoundedCornerShape(9.dp),
                    border = BorderStroke(1.dp, HairlineBorder),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = if (copiedRoomFeedback) "已复制房间 ✓" else "复制房间标识",
                      style = MaterialTheme.typography.labelMedium,
                      color = if (copiedRoomFeedback) StatusSuccess else TextSecondary,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
                Button(
                  onClick = { launchMediaProjectionRequest() },
                  enabled = !uiState.starting,
                  modifier = Modifier.height(36.dp),
                  shape = RoundedCornerShape(9.dp),
                  colors = ButtonDefaults.buttonColors(
                    containerColor = AccentWhite,
                    contentColor = AccentOnWhite,
                  ),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "提前开启共享",
                    style = MaterialTheme.typography.labelMedium,
                    fontWeight = FontWeight.SemiBold,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
                OutlinedButton(
                  onClick = { AndroidHostCoordinator.disableStandby(context) },
                  modifier = Modifier.height(36.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.55f)),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "下线待机",
                    style = MaterialTheme.typography.labelMedium,
                    fontWeight = FontWeight.SemiBold,
                    color = StatusDanger,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
            } else {
              FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
                modifier = if (fullWidthPrimary) Modifier.fillMaxWidth() else Modifier,
              ) {
                OutlinedButton(
                  onClick = { AndroidHostCoordinator.startStandby(context, explicit = true) },
                  enabled = !uiState.starting,
                  modifier = Modifier.height(38.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, BorderStrong),
                  contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "开启轻待机",
                    style = MaterialTheme.typography.labelLarge,
                    color = TextPrimary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
                Button(
                  onClick = { launchMediaProjectionRequest() },
                  enabled = !uiState.starting,
                  modifier = Modifier.height(38.dp),
                  shape = RoundedCornerShape(9.dp),
                  colors = ButtonDefaults.buttonColors(
                    containerColor = AccentWhite,
                    contentColor = AccentOnWhite,
                  ),
                  contentPadding = PaddingValues(horizontal = 16.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = if (uiState.starting) "正在启动..." else "开启被控端（共享屏幕）",
                    style = MaterialTheme.typography.labelLarge,
                    fontWeight = FontWeight.SemiBold,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
            }
          }

          if (compactLayout) {
            Column(
              modifier = Modifier.padding(16.dp),
              verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
              StatusMetaColumn(modifier = Modifier.fillMaxWidth())
              ServiceActionButtons(fullWidthPrimary = true)
            }
          } else {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 18.dp, vertical = 14.dp),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              StatusMetaColumn(modifier = Modifier.weight(1f).padding(end = 16.dp))
              ServiceActionButtons(fullWidthPrimary = false)
            }
          }
        }

        // 2. On-Demand Pairing & Legacy One-Way Client Compatibility Card.
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
          ) {
            Row(
              modifier = Modifier.fillMaxWidth(),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier.weight(1f).padding(end = 8.dp),
              ) {
                Text(
                  text = if (legacyRows.isNotEmpty()) {
                    "仅可控制本机（旧版单向） (${legacyRows.size})"
                  } else {
                    "本机配对码"
                  },
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                )
                if (uiState.controllers.size > 1) {
                  TextButton(
                    onClick = { AndroidHostCoordinator.kickController("*") },
                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp),
                    modifier = Modifier.height(28.dp),
                  ) {
                    Text(
                      text = "全部断开",
                      style = MaterialTheme.typography.labelSmall,
                      color = StatusDanger,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
              }

              val pairingActive = uiState.running && uiState.pairing?.active == true
              if (pairingActive) {
                OutlinedButton(
                  onClick = { AndroidHostCoordinator.cancelPairing() },
                  modifier = Modifier.height(32.dp),
                  shape = RoundedCornerShape(8.dp),
                  border = BorderStroke(1.dp, HairlineBorder),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "取消配对",
                    style = MaterialTheme.typography.labelMedium,
                    color = TextSecondary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              } else {
                Button(
                  onClick = { AndroidHostCoordinator.startPairing() },
                  enabled = uiState.running,
                  modifier = Modifier.height(32.dp),
                  shape = RoundedCornerShape(8.dp),
                  colors = ButtonDefaults.buttonColors(
                    containerColor = AccentWhite,
                    contentColor = AccentOnWhite,
                  ),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "+ 生成配对码",
                    style = MaterialTheme.typography.labelMedium,
                    fontWeight = FontWeight.SemiBold,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
            }

            val pairing = uiState.pairing
            AnimatedVisibility(
              visible = uiState.running &&
                pairing != null &&
                (pairing.active || pairing.consumed || pairing.invalidReason.isNotBlank()),
              enter = fadeIn() + expandVertically(),
              exit = fadeOut() + shrinkVertically(),
            ) {
              if (pairing != null) {
                PairingSectionContent(
                  pairing = pairing,
                  copiedPinFeedback = copiedPinFeedback,
                  onCopyPin = { pin ->
                    copyPlainText("ldq-pair-pin", pin)
                    copiedPinFeedback = true
                  },
                )
              }
            }

            if (legacyRows.isNotEmpty() || clientsViewModel.unmatchedControllers.isNotEmpty()) {
              Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (legacyRows.isNotEmpty()) {
                  Text(
                    text = "在首页「+ 配对设备」与对方重新配对一次后，将自动合并至首页统一列表",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                }
                clientsViewModel.unmatchedControllers.forEach { ctrl ->
                  UnmatchedActiveControllerRow(
                    ctrl = ctrl,
                    onKick = { AndroidHostCoordinator.kickController(ctrl.sessionId) },
                  )
                }
                legacyRows.forEach { row ->
                  PairedDeviceCardRow(
                    row = row,
                    onToggleControlAllowed = { allowed ->
                      AndroidHostCoordinator.setClientControlAllowed(context, row.client.fingerprint, allowed)
                    },
                    onRename = {
                      renamingClientFp = row.client.fingerprint
                      renamingClientDraft = row.client.name
                    },
                    onRemove = {
                      AndroidHostCoordinator.unpinTrustedClient(row.client.fingerprint)
                    },
                    onKickSession = { sessionId ->
                      AndroidHostCoordinator.kickController(sessionId)
                    },
                  )
                }
              }
            } else {
              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(10.dp),
                color = SurfaceSubtle,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                val mergedCount = uiState.trustedClients.size
                val note = when {
                  mergedCount > 0 -> "已配对设备（$mergedCount 台）已整合至首页统一列表管理；点击右上角可生成配对码供其他设备双向绑定"
                  !uiState.running -> "开启上方服务后，点击右上角「+ 生成配对码」或前往首页「+ 配对设备」完成双向绑定"
                  else -> "点击右上角「+ 生成配对码」或前往首页「+ 配对设备」即可完成双向绑定"
                }
                Text(
                  text = note,
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                  modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                )
              }
            }
          }
        }

        // 3. Mode & Behavior Card (clean separation from Permissions).
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
          ) {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
              Text(
                text = "控制模式",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
              )
              SegmentedControl(
                options = listOf("远程控制", "仅共享/指点"),
                selectedIndex = if (settings.mode == AndroidHostMode.REMOTE_CONTROL) 0 else 1,
                onSelect = { idx ->
                  val targetMode = if (idx == 0) AndroidHostMode.REMOTE_CONTROL else AndroidHostMode.VIEW_AND_GUIDE
                  AndroidHostCoordinator.updateSettings(context) { it.copy(mode = targetMode) }
                },
              )
              Text(
                text = if (settings.mode == AndroidHostMode.REMOTE_CONTROL) {
                  "允许已授权控制端直接点击、滑动与输入文字（需开启无障碍服务）"
                } else {
                  "仅分享屏幕画面并在屏幕展示高亮指点光圈，不触发系统点击"
                },
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            }

            if (uiState.autoDegradedFromControl) {
              val needsRestart = uiState.accessibilityNeedsRestart
              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(10.dp),
                color = StatusWarning.copy(alpha = 0.10f),
                border = BorderStroke(1.dp, StatusWarning.copy(alpha = 0.40f)),
              ) {
                Row(
                  modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = if (needsRestart) {
                      "无障碍服务已掉线（后台绑定断开）· 当前降级为「仅共享/指点」，需关闭再重开开关"
                    } else {
                      "无障碍未开启 · 当前自动降级为「仅共享/指点」"
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = StatusWarning,
                    modifier = Modifier.weight(1f).padding(end = 8.dp),
                  )
                  Button(
                    onClick = { showAccessibilityGuide = true },
                    modifier = Modifier.height(30.dp),
                    shape = RoundedCornerShape(8.dp),
                    colors = ButtonDefaults.buttonColors(
                      containerColor = StatusWarning,
                      contentColor = Color.Black,
                    ),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = if (needsRestart) "去重启" else "去开启",
                      style = MaterialTheme.typography.labelMedium,
                      fontWeight = FontWeight.SemiBold,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
              }
            }

            HorizontalDivider(color = HairlineBorder.copy(alpha = 0.7f))

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
              Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                MinimalSwitchRow(
                  title = "同步系统声音",
                  subtitle = if (uiState.audioPermissionGranted) {
                    "将本机媒体与游戏音频同步至控制端"
                  } else {
                    "需要录音权限以采集系统播放声音（不录麦克风）"
                  },
                  checked = settings.audioEnabled,
                  onCheckedChange = { enabled ->
                    AndroidHostCoordinator.updateSettings(context) { it.copy(audioEnabled = enabled) }
                    if (enabled && !uiState.audioPermissionGranted) {
                      audioPermLauncher.launch(Manifest.permission.RECORD_AUDIO)
                    }
                  },
                )
                if (settings.audioEnabled && !uiState.audioPermissionGranted) {
                  OutlinedButton(
                    onClick = { audioPermLauncher.launch(Manifest.permission.RECORD_AUDIO) },
                    modifier = Modifier.height(32.dp),
                    shape = RoundedCornerShape(8.dp),
                    border = BorderStroke(1.dp, BorderStrong),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = "授予系统声音采集权限",
                      style = MaterialTheme.typography.labelMedium,
                      color = TextPrimary,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
              }
            }

            MinimalSwitchRow(
              title = "未锁屏时保持轻待机在线",
              subtitle = "不预先开启录屏，控制端接入时再弹出系统录屏确认；锁屏自动休眠省电",
              checked = settings.standbyWhenUnlocked,
              onCheckedChange = { enabled ->
                if (enabled) {
                  AndroidHostCoordinator.startStandby(context, explicit = true)
                } else {
                  AndroidHostCoordinator.disableStandby(context)
                }
              },
            )

            MinimalSwitchRow(
              title = "断开后保持共享待机",
              subtitle = "同一设备下次可直接重连，无需重新确认系统录屏弹窗（保持投屏授权）",
              checked = settings.keepStandby,
              onCheckedChange = { enabled ->
                AndroidHostCoordinator.updateSettings(context) { it.copy(keepStandby = enabled) }
              },
            )

            HorizontalDivider(color = HairlineBorder.copy(alpha = 0.7f))

            val hostRawScreen = remember(context) {
              DeviceDisplayResolver.detectRawPhysicalResolution(context)
            }
            val hostResOptions = remember(hostRawScreen) {
              AndroidResolutionPolicy.buildOptions(
                hostScreenWidth = hostRawScreen.first,
                hostScreenHeight = hostRawScreen.second,
                forHostDevice = true,
              )
            }
            val effectiveHostResMode = remember(settings.resolutionMode, hostRawScreen) {
              AndroidResolutionPolicy.resolveEffectiveOptionMode(
                storedMode = settings.resolutionMode,
                hostScreenWidth = hostRawScreen.first,
                hostScreenHeight = hostRawScreen.second,
              )
            }
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
              Text(
                text = "推流分辨率上限",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
              )
              FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
              ) {
                hostResOptions.forEach { opt ->
                  val selected = effectiveHostResMode == opt.mode
                  MinimalChip(
                    label = opt.label,
                    selected = selected,
                    onClick = {
                      AndroidHostCoordinator.updateSettings(context) { cur ->
                        val nextEdge = AndroidResolutionPolicy.longEdgeCapForMode(opt.mode)
                          .takeIf { it in 720..3840 }
                          ?: if (opt.mode == AndroidResolutionPolicy.MODE_NATIVE) 3840 else 0
                        cur.copy(resolutionMode = opt.mode, maxLongEdge = nextEdge)
                      }
                    },
                  )
                }
              }
              Text(
                text = if (effectiveHostResMode == AndroidResolutionPolicy.MODE_AUTO) {
                  "自动按控制端窗口/屏幕匹配或跟随控制端所选挡位；选择具体挡位将限制本机最高输出"
                } else {
                  val summary = AndroidResolutionPolicy.formatSummaryLabel(
                    mode = effectiveHostResMode,
                    hostScreenWidth = hostRawScreen.first,
                    hostScreenHeight = hostRawScreen.second,
                  )
                  "当前最高允许输出：$summary"
                },
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            }
          }
        }

        // 4. Collapsible Permissions Card (desktop-aligned calm summary, non-squishing tags).
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(modifier = Modifier.fillMaxWidth()) {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .clickable { permissionsExpanded = !permissionsExpanded }
                .padding(16.dp),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Column(
                modifier = Modifier.weight(1f).padding(end = 10.dp),
                verticalArrangement = Arrangement.spacedBy(3.dp),
              ) {
                Row(
                  verticalAlignment = Alignment.CenterVertically,
                  horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                  Text(
                    text = "系统权限与输入法",
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold,
                    color = TextPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                  )
                  val allCoreReady = permSummary.grantedCount == permSummary.totalCount
                  MinimalTag(
                    text = "${permSummary.grantedCount}/${permSummary.totalCount} 就绪",
                    textColor = if (allCoreReady) StatusSuccess else StatusWarning,
                    modifier = Modifier.wrapContentWidth(),
                  )
                }
                Text(
                  text = permSummary.summaryLine,
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                )
              }
              Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
              ) {
                Text(
                  text = if (permissionsExpanded) "收起" else "管理",
                  style = MaterialTheme.typography.labelMedium,
                  color = TextSecondary,
                  maxLines = 1,
                  softWrap = false,
                )
                MinimalVectorIcon(
                  glyph = if (permissionsExpanded) MinimalGlyph.CHEVRON_DOWN else MinimalGlyph.CHEVRON_RIGHT,
                  tint = TextMuted,
                  modifier = Modifier.size(14.dp),
                )
              }
            }

            AnimatedVisibility(
              visible = permissionsExpanded,
              enter = fadeIn() + expandVertically(),
              exit = fadeOut() + shrinkVertically(),
            ) {
              Column(
                modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
              ) {
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.7f))

                val a11yNeedsRestart = uiState.accessibilityNeedsRestart
                HostPermissionStatusRow(
                  title = "无障碍服务",
                  granted = uiState.accessibilityReady,
                  subtitle = if (a11yNeedsRestart) {
                    "开关虽打开但系统后台已断开（常因省电强杀），请关闭再重开"
                  } else {
                    "用于远程点击、滑动及返回桌面手势"
                  },
                  statusLabel = when {
                    uiState.accessibilityReady -> "已开启"
                    a11yNeedsRestart -> "已掉线"
                    else -> "未开启"
                  },
                  buttonLabel = when {
                    uiState.accessibilityReady -> "查看"
                    a11yNeedsRestart -> "去重启"
                    else -> "去开启"
                  },
                  onClick = { showAccessibilityGuide = true },
                )

                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                  HostPermissionStatusRow(
                    title = "后台不受限制",
                    granted = uiState.batteryOptimizationIgnored,
                    subtitle = "允许后台运行，防止被系统强杀导致无障碍掉线或待机断连",
                    statusLabel = if (uiState.batteryOptimizationIgnored) "已不受限" else "受省电限制",
                    buttonLabel = if (uiState.batteryOptimizationIgnored) "查看" else "去关闭",
                    onClick = { openBatteryOptimizationSettings() },
                  )
                }

                HostPermissionStatusRow(
                  title = "远程输入法",
                  granted = uiState.imeSelected,
                  statusLabel = when {
                    uiState.imeSelected -> "已激活"
                    uiState.imeEnabled -> "已启用"
                    else -> "未启用"
                  },
                  statusColor = when {
                    uiState.imeSelected -> StatusSuccess
                    uiState.imeEnabled -> TextSecondary
                    else -> StatusWarning
                  },
                  subtitle = when {
                    uiState.imeSelected -> "已激活「LDQ远程输入法」，断开后自动恢复原输入法"
                    uiState.imeEnabled -> "微信等应用内需键盘打字时，点右侧选择「LDQ远程输入法」"
                    else -> "用于微信等屏蔽无障碍读节点的应用内打字"
                  },
                  buttonLabel = when {
                    uiState.imeSelected -> "切换"
                    uiState.imeEnabled -> "去切换"
                    else -> "去开启"
                  },
                  onClick = ::openImeSelectorOrSettings,
                )

                HostPermissionStatusRow(
                  title = "悬浮窗权限",
                  granted = uiState.overlayReady,
                  subtitle = "仅共享/指点模式下在屏幕显示高亮引导光圈",
                  buttonLabel = if (uiState.overlayReady) "修改" else "去开启",
                  onClick = onOpenOverlaySettings,
                )

                HostPermissionStatusRow(
                  title = "亮度修改权限",
                  granted = uiState.writeSettingsGranted,
                  subtitle = "远控时支持一键降低屏幕亮度，断开后自动恢复",
                  buttonLabel = if (uiState.writeSettingsGranted) "修改" else "去开启",
                  onClick = {
                    runCatching {
                      context.startActivity(
                        Intent(
                          Settings.ACTION_MANAGE_WRITE_SETTINGS,
                          Uri.parse("package:${context.packageName}"),
                        ),
                      )
                    }.onFailure { onOpenAppDetailsSettings() }
                  },
                )

                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                  HostPermissionStatusRow(
                    title = "全部文件访问",
                    granted = uiState.storageAllFilesGranted,
                    subtitle = "完整互传本机文件并同步壁纸缩略图",
                    buttonLabel = if (uiState.storageAllFilesGranted) "修改" else "去授权",
                    onClick = {
                      runCatching {
                        context.startActivity(
                          Intent(
                            Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION,
                            Uri.parse("package:${context.packageName}"),
                          ),
                        )
                      }.onFailure { onOpenAppDetailsSettings() }
                    },
                  )
                }
              }
            }
          }
        }

        // 5. Collapsible Device & Network Config Card (aligned with Desktop secondary config card).
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(modifier = Modifier.fillMaxWidth()) {
            val relayDesc = if (settings.relayPoolIds.isEmpty()) {
              "仅局域网直连"
            } else {
              "${settings.relayPoolIds.size} 个中转节点"
            }
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .clickable { networkConfigExpanded = !networkConfigExpanded }
                .padding(16.dp),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Column(
                modifier = Modifier.weight(1f).padding(end = 10.dp),
                verticalArrangement = Arrangement.spacedBy(3.dp),
              ) {
                Text(
                  text = "本机与网络配置",
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                )
                Text(
                  text = "名称 ${settings.deviceName} · $relayDesc",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                )
              }
              Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
              ) {
                Text(
                  text = if (networkConfigExpanded) "收起" else "展开",
                  style = MaterialTheme.typography.labelMedium,
                  color = TextSecondary,
                  maxLines = 1,
                  softWrap = false,
                )
                MinimalVectorIcon(
                  glyph = if (networkConfigExpanded) MinimalGlyph.CHEVRON_DOWN else MinimalGlyph.CHEVRON_RIGHT,
                  tint = TextMuted,
                  modifier = Modifier.size(14.dp),
                )
              }
            }

            AnimatedVisibility(
              visible = networkConfigExpanded,
              enter = fadeIn() + expandVertically(),
              exit = fadeOut() + shrinkVertically(),
            ) {
              Column(
                modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 16.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
              ) {
                HorizontalDivider(color = HairlineBorder.copy(alpha = 0.7f))

                if (uiState.running) {
                  Surface(
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(10.dp),
                    color = SurfaceSubtle,
                    border = BorderStroke(1.dp, HairlineBorder),
                  ) {
                    Column(
                      modifier = Modifier.padding(12.dp),
                      verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                      ) {
                        Text(
                          text = "房间标识：${uiState.room.ifBlank { "-" }}",
                          style = MaterialTheme.typography.bodySmall,
                          fontFamily = FontFamily.Monospace,
                          color = TextSecondary,
                          modifier = Modifier.weight(1f),
                          maxLines = 1,
                          overflow = TextOverflow.Ellipsis,
                        )
                        if (uiState.room.isNotBlank()) {
                          TextButton(
                            onClick = {
                              copyPlainText("ldq-host-room", uiState.room)
                              copiedRoomFeedback = true
                            },
                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                            modifier = Modifier.height(28.dp),
                          ) {
                            Text(
                              text = if (copiedRoomFeedback) "已复制 ✓" else "复制",
                              style = MaterialTheme.typography.labelSmall,
                              color = if (copiedRoomFeedback) StatusSuccess else TextSecondary,
                            )
                          }
                        }
                      }
                      Text(
                        text = "本机指纹：${TunnelClientManager.shortFingerprint(uiState.fingerprint)}  ·  局域网端口：${if (uiState.lanPairPort > 0) uiState.lanPairPort else "自动"}",
                        style = MaterialTheme.typography.labelSmall,
                        fontFamily = FontFamily.Monospace,
                        color = TextMuted,
                      )
                    }
                  }
                }

                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.spacedBy(8.dp),
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  OutlinedTextField(
                    value = deviceNameDraft,
                    onValueChange = { deviceNameDraft = it.take(48) },
                    label = { Text("本机显示名称") },
                    singleLine = true,
                    colors = textFieldColors,
                    modifier = Modifier.weight(1f),
                  )
                  OutlinedButton(
                    onClick = {
                      val clean = deviceNameDraft.trim().ifBlank { defaultAndroidHostDeviceName(context) }.take(48)
                      deviceNameDraft = clean
                      AndroidHostCoordinator.updateSettings(context) { it.copy(deviceName = clean) }
                      Toast.makeText(
                        context,
                        if (uiState.running) "名称已保存（下次开启被控端后生效）" else "名称已保存",
                        Toast.LENGTH_SHORT,
                      ).show()
                    },
                    modifier = Modifier.height(48.dp),
                    shape = RoundedCornerShape(10.dp),
                    border = BorderStroke(1.dp, BorderStrong),
                  ) {
                    Text(
                      text = "保存",
                      style = MaterialTheme.typography.labelMedium,
                      color = TextPrimary,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }

                RelayPoolChipSelector(
                  title = "注册中转节点（公网穿透）",
                  subtitle = "不选节点时仅开启局域网直连（同 Wi-Fi 下高速互连）",
                  pool = relayPool,
                  selectedIds = settings.relayPoolIds,
                  onToggle = { id ->
                    AndroidHostCoordinator.updateSettings(context) { prev ->
                      val cur = prev.relayPoolIds
                      val next = if (cur.contains(id)) cur.filterNot { it == id } else cur + id
                      prev.copy(relayPoolIds = next)
                    }
                  },
                  onManagePool = onManageRelayPool,
                  emptyHint = "暂无全局中转节点，可前往「设置」同步或添加（未配置节点仍支持同局域网直连）",
                )

                if (uiState.running) {
                  Text(
                    text = "提示：修改名称或中转节点后，请停止并重新开启服务使其生效。",
                    style = MaterialTheme.typography.labelSmall,
                    color = TextMuted,
                  )
                }
              }
            }
          }
        }

        Spacer(modifier = Modifier.height(10.dp))
      }
    }

    if (showAccessibilityGuide) {
      AccessibilityPermissionGuideDialog(
        onOpenAccessibilitySettings = onOpenAccessibilitySettings,
        onOpenAppDetailsSettings = onOpenAppDetailsSettings,
        onDismiss = { showAccessibilityGuide = false },
        serviceNeedsRestart = uiState.accessibilityNeedsRestart,
        onOpenBatteryOptimizationSettings = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
          ::openBatteryOptimizationSettings
        } else {
          null
        },
      )
    }

    val renameFp = renamingClientFp
    if (renameFp != null) {
      AlertDialog(
        onDismissRequest = { renamingClientFp = null },
        containerColor = SurfaceBase,
        titleContentColor = TextPrimary,
        textContentColor = TextPrimary,
        shape = RoundedCornerShape(16.dp),
        title = {
          Text(
            text = "重命名已配对设备",
            style = MaterialTheme.typography.titleMedium,
            fontWeight = FontWeight.SemiBold,
          )
        },
        text = {
          OutlinedTextField(
            value = renamingClientDraft,
            onValueChange = { renamingClientDraft = it.take(40) },
            label = { Text("设备名称") },
            singleLine = true,
            colors = textFieldColors,
            modifier = Modifier.fillMaxWidth(),
          )
        },
        confirmButton = {
          Button(
            onClick = {
              val clean = renamingClientDraft.trim()
              if (clean.isNotEmpty()) {
                AndroidHostCoordinator.renameTrustedClient(renameFp, clean)
              }
              renamingClientFp = null
            },
            colors = ButtonDefaults.buttonColors(
              containerColor = AccentWhite,
              contentColor = AccentOnWhite,
            ),
          ) {
            Text("保存")
          }
        },
        dismissButton = {
          TextButton(onClick = { renamingClientFp = null }) {
            Text("取消", color = TextSecondary)
          }
        },
      )
    }
  }
}

@Composable
internal fun PairingSectionContent(
  pairing: HostPairingStatus,
  copiedPinFeedback: Boolean,
  onCopyPin: (String) -> Unit,
) {
  when {
    pairing.consumed -> {
      Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(10.dp),
        color = StatusSuccess.copy(alpha = 0.12f),
        border = BorderStroke(1.dp, StatusSuccess.copy(alpha = 0.45f)),
      ) {
        Text(
          text = "配对成功：已授权「${pairing.pairedDeviceName.ifBlank { "控制设备" }}」(${TunnelClientManager.shortFingerprint(pairing.pairedFingerprint)})",
          style = MaterialTheme.typography.bodySmall,
          color = StatusSuccess,
          modifier = Modifier.padding(12.dp),
        )
      }
    }

    pairing.active -> {
      val qrBitmap = remember(pairing.uri) {
        AndroidHostQrGenerator.generateBitmap(pairing.uri, 512)?.asImageBitmap()
      }
      val pinDisplay = pairing.formattedPinCode.ifBlank { pairing.pinCode }
      Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(12.dp),
        color = SurfaceSubtle,
        border = BorderStroke(1.dp, BorderStrong),
      ) {
        Column(
          modifier = Modifier.padding(14.dp),
          horizontalAlignment = Alignment.CenterHorizontally,
          verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
          if (qrBitmap != null) {
            Box(
              modifier = Modifier
                .size(180.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(Color.White)
                .padding(8.dp),
              contentAlignment = Alignment.Center,
            ) {
              Image(
                bitmap = qrBitmap,
                contentDescription = "被控端配对二维码",
                modifier = Modifier.fillMaxSize(),
              )
            }
          }
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
          ) {
            Text(
              text = pinDisplay,
              style = MaterialTheme.typography.titleMedium,
              fontFamily = FontFamily.Monospace,
              fontWeight = FontWeight.Bold,
              color = TextPrimary,
            )
            OutlinedButton(
              onClick = { onCopyPin(pairing.pinCode) },
              modifier = Modifier.height(30.dp),
              shape = RoundedCornerShape(8.dp),
              border = BorderStroke(1.dp, HairlineBorder),
              contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
            ) {
              Text(
                text = if (copiedPinFeedback) "已复制 ✓" else "复制配对码",
                style = MaterialTheme.typography.labelSmall,
                color = if (copiedPinFeedback) StatusSuccess else TextSecondary,
                maxLines = 1,
                softWrap = false,
              )
            }
          }
          Text(
            text = "有效期 ${pairing.remainingSec}s · 剩余尝试 ${((pairing.maxAttempts - pairing.failedAttempts).coerceAtLeast(0))}/${pairing.maxAttempts} 次",
            style = MaterialTheme.typography.labelSmall,
            color = TextMuted,
          )
        }
      }
    }

    pairing.invalidReason.isNotBlank() -> {
      Text(
        text = "上次配对已失效：${pairing.invalidReason}",
        style = MaterialTheme.typography.bodySmall,
        color = StatusWarning,
      )
    }
  }
}

@Composable
private fun PairedDeviceCardRow(
  row: AndroidHostTrustedRowModel,
  onToggleControlAllowed: (Boolean) -> Unit,
  onRename: () -> Unit,
  onRemove: () -> Unit,
  onKickSession: (String) -> Unit,
) {
  val client = row.client
  val activeCtrl = row.activeControllers.firstOrNull()
  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(11.dp),
    color = if (row.isConnected) SurfaceElevated else SurfaceSubtle,
    border = BorderStroke(
      1.dp,
      if (row.isConnected) StatusSuccess.copy(alpha = 0.45f) else HairlineBorder,
    ),
  ) {
    Column(
      modifier = Modifier
        .fillMaxWidth()
        .padding(horizontal = 12.dp, vertical = 10.dp),
      verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Column(
          modifier = Modifier.weight(1f).padding(end = 8.dp),
          verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
          ) {
            StatusDot(color = if (row.isConnected) StatusSuccess else TextMuted)
            Text(
              text = client.name.ifBlank { client.shortFingerprint.ifBlank { "已授权设备" } },
              style = MaterialTheme.typography.bodyMedium,
              fontWeight = FontWeight.Medium,
              color = TextPrimary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
              modifier = Modifier.weight(1f, fill = false),
            )
            if (row.isConnected) {
              MinimalTag(
                text = "连接中",
                textColor = StatusSuccess,
                modifier = Modifier.wrapContentWidth(),
              )
            } else if (client.controlDenied) {
              MinimalTag(
                text = "禁止控制本机",
                textColor = StatusWarning,
                modifier = Modifier.wrapContentWidth(),
              )
            }
          }
          Text(
            text = client.shortFingerprint.ifBlank {
              TunnelClientManager.shortFingerprint(client.fingerprint)
            },
            style = MaterialTheme.typography.labelSmall,
            fontFamily = FontFamily.Monospace,
            color = TextMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
          )
        }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
          OutlinedButton(
            onClick = onRename,
            modifier = Modifier.height(30.dp),
            shape = RoundedCornerShape(8.dp),
            border = BorderStroke(1.dp, HairlineBorder),
            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
          ) {
            Text(
              text = "改名",
              style = MaterialTheme.typography.labelSmall,
              color = TextSecondary,
              maxLines = 1,
              softWrap = false,
            )
          }
          OutlinedButton(
            onClick = onRemove,
            modifier = Modifier.height(30.dp),
            shape = RoundedCornerShape(8.dp),
            border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.45f)),
            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
          ) {
            Text(
              text = "移除",
              style = MaterialTheme.typography.labelSmall,
              color = StatusDanger,
              maxLines = 1,
              softWrap = false,
            )
          }
        }
      }

      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.55f))
      MinimalSwitchRow(
        title = "允许控制本机",
        subtitle = if (client.controlDenied) "对方可看到本机在线，但无法发起远程控制或文件传输" else "允许该设备发起远程控制与文件传输",
        checked = !client.controlDenied,
        onCheckedChange = onToggleControlAllowed,
      )

      if (activeCtrl != null) {
        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.55f))
        Row(
          modifier = Modifier.fillMaxWidth(),
          horizontalArrangement = Arrangement.SpaceBetween,
          verticalAlignment = Alignment.CenterVertically,
        ) {
          val proto = activeCtrl.protocol.ifBlank { "stream" }
          Text(
            text = if (row.activeControllers.size > 1) {
              "当前共 ${row.activeControllers.size} 个连接 · $proto"
            } else {
              "正在查看或控制本机 · $proto"
            },
            style = MaterialTheme.typography.labelSmall,
            color = StatusSuccess,
            modifier = Modifier.weight(1f).padding(end = 8.dp),
          )
          OutlinedButton(
            onClick = { onKickSession(activeCtrl.sessionId) },
            modifier = Modifier.height(28.dp),
            shape = RoundedCornerShape(7.dp),
            border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.45f)),
            contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
          ) {
            Text(
              text = "断开",
              style = MaterialTheme.typography.labelSmall,
              color = StatusDanger,
              maxLines = 1,
              softWrap = false,
            )
          }
        }
      }
    }
  }
}

@Composable
private fun UnmatchedActiveControllerRow(
  ctrl: RemoteControllerInfo,
  onKick: () -> Unit,
) {
  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(11.dp),
    color = SurfaceElevated,
    border = BorderStroke(1.dp, StatusSuccess.copy(alpha = 0.45f)),
  ) {
    Row(
      modifier = Modifier
        .fillMaxWidth()
        .padding(horizontal = 12.dp, vertical = 10.dp),
      horizontalArrangement = Arrangement.SpaceBetween,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Column(
        modifier = Modifier.weight(1f).padding(end = 8.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
      ) {
        Row(
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          StatusDot(color = StatusSuccess)
          Text(
            text = ctrl.deviceName.ifBlank { "控制端" },
            style = MaterialTheme.typography.bodyMedium,
            fontWeight = FontWeight.Medium,
            color = TextPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
          )
          MinimalTag(
            text = "连接中",
            textColor = StatusSuccess,
            modifier = Modifier.wrapContentWidth(),
          )
        }
        Text(
          text = "指纹 ${ctrl.clientFp} · ${ctrl.protocol.ifBlank { "stream" }}",
          style = MaterialTheme.typography.labelSmall,
          fontFamily = FontFamily.Monospace,
          color = TextMuted,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
        )
      }
      OutlinedButton(
        onClick = onKick,
        modifier = Modifier.height(30.dp),
        shape = RoundedCornerShape(8.dp),
        border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.45f)),
        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
      ) {
        Text(
          text = "断开",
          style = MaterialTheme.typography.labelSmall,
          color = StatusDanger,
          maxLines = 1,
          softWrap = false,
        )
      }
    }
  }
}

@Composable
private fun HostPermissionStatusRow(
  title: String,
  granted: Boolean,
  subtitle: String,
  buttonLabel: String,
  statusLabel: String = if (granted) "已开启" else "未开启",
  statusColor: Color = if (granted) StatusSuccess else StatusWarning,
  onClick: () -> Unit,
) {
  Row(
    modifier = Modifier.fillMaxWidth(),
    horizontalArrangement = Arrangement.SpaceBetween,
    verticalAlignment = Alignment.CenterVertically,
  ) {
    Column(
      modifier = Modifier.weight(1f).padding(end = 10.dp),
      verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
      Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
      ) {
        StatusDot(color = statusColor)
        Text(
          text = title,
          style = MaterialTheme.typography.bodyMedium,
          fontWeight = FontWeight.Medium,
          color = TextPrimary,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
          modifier = Modifier.weight(1f, fill = false),
        )
        MinimalTag(
          text = statusLabel,
          textColor = statusColor,
          modifier = Modifier.wrapContentWidth(),
        )
      }
      Text(
        text = subtitle,
        style = MaterialTheme.typography.bodySmall,
        color = TextMuted,
      )
    }
    OutlinedButton(
      onClick = onClick,
      modifier = Modifier.height(32.dp),
      shape = RoundedCornerShape(8.dp),
      border = BorderStroke(1.dp, if (granted) HairlineBorder else BorderStrong),
      contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
    ) {
      Text(
        text = buttonLabel,
        style = MaterialTheme.typography.labelMedium,
        color = if (granted) TextSecondary else TextPrimary,
        maxLines = 1,
        softWrap = false,
      )
    }
  }
}
