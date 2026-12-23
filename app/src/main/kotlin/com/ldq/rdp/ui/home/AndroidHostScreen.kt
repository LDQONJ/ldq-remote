package com.ldq.rdp.ui.home

import android.Manifest
import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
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
import androidx.compose.material3.AlertDialog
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
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.ui.security.DeviceConnectAuthGate
import com.ldq.rdp.host.AndroidHostImeService
import com.ldq.rdp.host.AndroidHostMode
import com.ldq.rdp.host.AndroidHostPreferences
import com.ldq.rdp.host.AndroidHostQrGenerator
import com.ldq.rdp.host.defaultAndroidHostDeviceName
import com.ldq.rdp.host.summarizeAndroidHostPermissions
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.tunnel.HostPairingStatus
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
  onManageRelayPool: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  onOpenOverlaySettings: () -> Unit,
  onBack: () -> Unit,
) {
  BackHandler(onBack = onBack)
  val uiState by AndroidHostCoordinator.uiState.collectAsStateWithLifecycle()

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
            text = "本机被控服务",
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
              uiState.streaming -> "屏幕共享中"
              uiState.hasMediaProjection -> "已获录屏授权"
              uiState.standbyPausedLocked -> "锁屏休眠"
              uiState.running || uiState.standbyActive -> "在线"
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
        AndroidHostManagementSections(
          relayPool = relayPool,
          compactLayout = compactLayout,
          onManageRelayPool = onManageRelayPool,
          onOpenAccessibilitySettings = onOpenAccessibilitySettings,
          onOpenAppDetailsSettings = onOpenAppDetailsSettings,
          onOpenOverlaySettings = onOpenOverlaySettings,
        )
        Spacer(modifier = Modifier.height(10.dp))
      }
    }
  }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AndroidHostManagementSections(
  relayPool: List<RelayPoolEntry>,
  compactLayout: Boolean,
  multiControlEnabled: Boolean = false,
  onManageRelayPool: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  onOpenOverlaySettings: () -> Unit,
) {
  val context = LocalContext.current
  val lifecycleOwner = LocalLifecycleOwner.current
  val settings by AndroidHostCoordinator.settings.collectAsStateWithLifecycle()
  val uiState by AndroidHostCoordinator.uiState.collectAsStateWithLifecycle()
  val textFieldColors = minimalTextFieldColors()

  LaunchedEffect(Unit) {
    AndroidHostCoordinator.initialize(context)
    AndroidHostCoordinator.refreshHostConfig(context)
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
        AndroidHostCoordinator.refreshHostConfig(context)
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
    uiState.notificationsEnabled,
    uiState.writeSettingsGranted,
    uiState.storageAllFilesGranted,
    uiState.imeEnabled,
    uiState.imeSelected,
    uiState.configuredMode,
    uiState.autoDegradedFromControl,
  ) {
    summarizeAndroidHostPermissions(uiState)
  }

  var showAccessibilityGuide by rememberSaveable { mutableStateOf(false) }
  var permissionsExpanded by rememberSaveable {
    mutableStateOf(permSummary.shouldAutoExpand || multiControlEnabled)
  }
  var deviceNameDraft by remember(settings.deviceName) { mutableStateOf(settings.deviceName) }
  var roomDraft by remember(uiState.room) { mutableStateOf(uiState.room) }
  var hostTokenDraft by remember(uiState.hostToken) { mutableStateOf(uiState.hostToken) }
  var showHostToken by rememberSaveable { mutableStateOf(false) }
  var savingHostConfig by remember { mutableStateOf(false) }
  var copiedHostFpFeedback by remember { mutableStateOf(false) }
  var copiedRoomFeedback by remember { mutableStateOf(false) }
  var copiedTokenFeedback by remember { mutableStateOf(false) }
  var imePickerRefreshSeq by remember { mutableIntStateOf(0) }

  LaunchedEffect(permSummary.shouldAutoExpand, multiControlEnabled) {
    if (permSummary.shouldAutoExpand || multiControlEnabled) {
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

  LaunchedEffect(copiedHostFpFeedback) {
    if (copiedHostFpFeedback) {
      delay(2000L)
      copiedHostFpFeedback = false
    }
  }
  LaunchedEffect(copiedRoomFeedback) {
    if (copiedRoomFeedback) {
      delay(2000L)
      copiedRoomFeedback = false
    }
  }
  LaunchedEffect(copiedTokenFeedback) {
    if (copiedTokenFeedback) {
      delay(2000L)
      copiedTokenFeedback = false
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

  val notificationPermLauncher = rememberLauncherForActivityResult(
    contract = ActivityResultContracts.RequestPermission(),
  ) { granted ->
    AndroidHostCoordinator.onNotificationPermissionResult(context)
    if (!granted && !AndroidHostCoordinator.areNotificationsEnabled(context)) {
      val activity = AndroidHostCoordinator.findHostActivity(context)
      val canPromptAgain = Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
        activity?.shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS) == true
      if (!canPromptAgain) {
        Toast.makeText(context, "请在系统设置中开启通知权限，以显示被控提醒", Toast.LENGTH_SHORT).show()
        AndroidHostCoordinator.openAppNotificationSettings(context, onOpenAppDetailsSettings)
      }
    }
  }

  fun maybePromptNotificationPermissionIfNeeded(openSettingsIfBlocked: Boolean = false) {
    if (AndroidHostCoordinator.areNotificationsEnabled(context)) return
    if (
      Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
      AndroidHostCoordinator.canAutoPromptNotificationPermission(context)
    ) {
      AndroidHostPreferences.markNotificationPermissionPrompted(context, true)
      runCatching {
        notificationPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
      }.onFailure {
        if (openSettingsIfBlocked) {
          AndroidHostCoordinator.openAppNotificationSettings(context, onOpenAppDetailsSettings)
        }
      }
    } else if (openSettingsIfBlocked) {
      AndroidHostCoordinator.openAppNotificationSettings(context, onOpenAppDetailsSettings)
    }
  }

  var showPreGrantConfirmDialog by remember { mutableStateOf(false) }

  fun launchSystemMediaProjectionPrompt() {
    runCatching {
      projectionLauncher.launch(AndroidHostCoordinator.createEntireScreenCaptureIntent(context))
    }.onFailure { err ->
      Toast.makeText(context, "无法拉起屏幕共享授权: ${err.message}", Toast.LENGTH_LONG).show()
    }
  }

  fun launchMediaProjectionRequest() {
    if (settings.requireAuthBeforeProjection) {
      showPreGrantConfirmDialog = true
    } else {
      launchSystemMediaProjectionPrompt()
    }
  }

  if (showPreGrantConfirmDialog) {
    AlertDialog(
      onDismissRequest = { showPreGrantConfirmDialog = false },
      containerColor = SurfaceBase,
      titleContentColor = TextPrimary,
      textContentColor = TextSecondary,
      shape = RoundedCornerShape(16.dp),
      title = {
        Text(
          text = "是否提前授予屏幕录制权限",
          style = MaterialTheme.typography.titleMedium,
          fontWeight = FontWeight.SemiBold,
        )
      },
      text = {
        Text(
          text = "确认后将验证身份并打开系统屏幕录制权限授权。",
          style = MaterialTheme.typography.bodyMedium,
        )
      },
      dismissButton = {
        TextButton(onClick = { showPreGrantConfirmDialog = false }) {
          Text("取消", color = TextSecondary)
        }
      },
      confirmButton = {
        Button(
          shape = RoundedCornerShape(9.dp),
          colors = ButtonDefaults.buttonColors(
            containerColor = AccentWhite,
            contentColor = AccentOnWhite,
          ),
          onClick = {
            showPreGrantConfirmDialog = false
            DeviceConnectAuthGate.authenticate(
              context = context,
              title = "验证身份",
              subtitle = "提前授予屏幕录制权限",
              onSuccess = { launchSystemMediaProjectionPrompt() },
              onUnavailable = { _, msg ->
                Toast.makeText(
                  context,
                  "$msg，无法提前授予屏幕录制权限",
                  Toast.LENGTH_LONG,
                ).show()
              },
              onCancelledOrFailed = { msg ->
                if (!msg.isNullOrBlank()) {
                  Toast.makeText(context, msg, Toast.LENGTH_SHORT).show()
                }
              },
            )
          },
        ) {
          Text("确认", fontWeight = FontWeight.SemiBold)
        }
      },
    )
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

  Column(
    modifier = Modifier.fillMaxWidth(),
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
            uiState.hasMediaProjection -> "已获取屏幕录制权限 · 控制端可随时连接"
            uiState.standbyPausedLocked -> "设备已锁屏 · 通道已自动休眠，解锁后自动恢复在线"
            uiState.running || uiState.standbyActive ->
              "未提前获取录屏权限，仅亮屏时可连入，控制端接入时弹出系统录屏确认"
            uiState.starting -> "正在拉起屏幕共享授权..."
            else -> "开启在线后，亮屏时显示在线，控制端接入时再弹窗获取录屏权限"
          }
          val statusLabel = when {
            uiState.awaitingConsentFrom.isNotBlank() -> "等待确认"
            uiState.streaming -> "屏幕共享中"
            uiState.hasMediaProjection -> "已获取录屏授权"
            uiState.standbyPausedLocked -> "锁屏休眠"
            uiState.running || uiState.standbyActive -> "在线"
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
                  text = "本机被控服务 · $hostDisplay",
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
                    text = "提前开启录屏授权",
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
                    text = "关闭在线",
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
                  onClick = {
                    AndroidHostCoordinator.startStandby(context, explicit = true)
                    maybePromptNotificationPermissionIfNeeded(openSettingsIfBlocked = false)
                  },
                  enabled = !uiState.starting,
                  modifier = Modifier.height(38.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, BorderStrong),
                  contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "开启在线",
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
                    text = if (uiState.starting) "正在启动..." else "提前开启录屏授权",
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

        // 2. Mode & Behavior Card (clean separation from Permissions).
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
                options = listOf("远程控制", "仅共享"),
                selectedIndex = if (settings.mode == AndroidHostMode.REMOTE_CONTROL) 0 else 1,
                onSelect = { idx ->
                  val targetMode = if (idx == 0) AndroidHostMode.REMOTE_CONTROL else AndroidHostMode.VIEW_AND_GUIDE
                  AndroidHostCoordinator.updateSettings(context) { it.copy(mode = targetMode) }
                },
              )
              Text(
                text = if (settings.mode == AndroidHostMode.REMOTE_CONTROL) {
                  "允许已授权控制端直接点击、滑动与输入文字"
                } else {
                  "仅分享屏幕画面并在屏幕展示指点操作"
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
                      "无障碍服务已失效 · 当前降级为「仅共享」，需关闭再重开开关"
                    } else {
                      "无障碍未开启 · 当前自动降级为「仅共享」"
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
                    "将本机媒体音频同步至控制端播放"
                  } else {
                    "需要录音权限以采集系统播放声音"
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
              title = "亮屏时保持在线",
              subtitle = "不提前获取录屏权限，控制端接入时再弹出系统录屏确认，锁屏时无活跃连接自动休眠省电",
              checked = settings.standbyWhenUnlocked,
              onCheckedChange = { enabled ->
                if (enabled) {
                  AndroidHostCoordinator.startStandby(context, explicit = true)
                  maybePromptNotificationPermissionIfNeeded(openSettingsIfBlocked = false)
                } else {
                  AndroidHostCoordinator.disableStandby(context)
                }
              },
            )

            MinimalSwitchRow(
              title = "断开后保持录屏权限",
              subtitle = "控制端可直接重连，无需重新确认系统录屏弹窗",
              checked = settings.keepStandby,
              onCheckedChange = { enabled ->
                AndroidHostCoordinator.updateSettings(context) { it.copy(keepStandby = enabled) }
              },
            )

            MinimalSwitchRow(
              title = "授予录屏权限前验证身份",
              subtitle = "本机或控制端请求授予屏幕录制权限前先确认并验证指纹或锁屏密码（开启或关闭均需验证；保持录屏权限期间重连不重复验证）",
              checked = settings.requireAuthBeforeProjection,
              onCheckedChange = { targetEnabled ->
                if (targetEnabled != settings.requireAuthBeforeProjection) {
                  val actionSubtitle = if (targetEnabled) {
                    "开启授予录屏权限前验证身份"
                  } else {
                    "关闭授予录屏权限前验证身份"
                  }
                  DeviceConnectAuthGate.toggleRequireAuthWithPrompt(
                    context = context,
                    targetEnabled = targetEnabled,
                    deviceLabel = settings.deviceName,
                    customActionSubtitle = actionSubtitle,
                  ) { nextEnabled ->
                    AndroidHostCoordinator.updateSettings(context) {
                      it.copy(requireAuthBeforeProjection = nextEnabled)
                    }
                  }
                }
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
                forHostDevice = true,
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
                          ?: 3840
                        cur.copy(resolutionMode = opt.mode, maxLongEdge = nextEdge)
                      }
                    },
                  )
                }
              }
              val summary = AndroidResolutionPolicy.formatSummaryLabel(
                mode = effectiveHostResMode,
                hostScreenWidth = hostRawScreen.first,
                hostScreenHeight = hostRawScreen.second,
              )
              Text(
                text = if (effectiveHostResMode == AndroidResolutionPolicy.MODE_NATIVE) {
                  "不限制输出上限，最高可达 $summary"
                } else {
                  "当前最高允许输出：$summary（控制端请求更高分辨率时将限制至此上限）"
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
                  granted = uiState.accessibilityReady && !multiControlEnabled,
                  subtitle = when {
                    multiControlEnabled ->
                      "已开启，但三星「多重控制」会覆盖输入与快捷键拦截，需关闭多重控制后重开无障碍"
                    a11yNeedsRestart ->
                      "开关虽已打开但系统后台已断开（常因省电强杀），请关闭后再重开"
                    else ->
                      "用于控制端远程操作本机，以及远控其他设备时实现全键盘按键拦截"
                  },
                  statusLabel = when {
                    multiControlEnabled -> "被多重控制覆盖"
                    uiState.accessibilityReady -> "已开启"
                    a11yNeedsRestart -> "已失效"
                    else -> "未开启"
                  },
                  buttonLabel = when {
                    uiState.accessibilityReady && !multiControlEnabled -> "查看"
                    a11yNeedsRestart -> "去重启"
                    else -> "去开启"
                  },
                  onClick = { showAccessibilityGuide = true },
                )

                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                  HostPermissionStatusRow(
                    title = "后台不受限制",
                    granted = uiState.batteryOptimizationIgnored,
                    subtitle = "允许后台运行，防止被系统强杀导致无障碍失效或在线状态失效",
                    statusLabel = if (uiState.batteryOptimizationIgnored) "已开启" else "未开启",
                    buttonLabel = if (uiState.batteryOptimizationIgnored) "查看" else "去关闭",
                    onClick = { openBatteryOptimizationSettings() },
                  )
                }

                HostPermissionStatusRow(
                  title = "LDQ远程输入法",
                  granted = uiState.imeSelected,
                  statusLabel = when {
                    uiState.imeSelected -> "使用中"
                    uiState.imeEnabled -> "已启用"
                    else -> "未启用"
                  },
                  statusColor = when {
                    uiState.imeSelected -> StatusSuccess
                    uiState.imeEnabled -> TextSecondary
                    else -> StatusWarning
                  },
                  subtitle = when {
                    uiState.imeSelected -> "正在使用「LDQ远程输入法」，断开被控后自动恢复原输入法"
                    uiState.imeEnabled -> "微信等应用内需物理键盘打字时，将系统键盘切换为「LDQ远程输入法」即可"
                    else -> "用于微信等屏蔽无障碍输入的应用内打字"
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
                  subtitle = "支持远控其他设备时启用悬浮小窗，以及仅共享被控模式显示指点操作",
                  buttonLabel = if (uiState.overlayReady) "修改" else "去开启",
                  onClick = onOpenOverlaySettings,
                )

                HostPermissionStatusRow(
                  title = "通知权限",
                  granted = uiState.notificationsEnabled,
                  subtitle = "后台在线及被查看屏幕时在通知栏显示连接状态与断开按钮",
                  buttonLabel = if (uiState.notificationsEnabled) "查看" else "去开启",
                  onClick = {
                    if (uiState.notificationsEnabled) {
                      AndroidHostCoordinator.openAppNotificationSettings(context, onOpenAppDetailsSettings)
                    } else {
                      maybePromptNotificationPermissionIfNeeded(openSettingsIfBlocked = true)
                    }
                  },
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

        // 4. Desktop-aligned Local Controlled Config Card (non-collapsible).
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
              Text(
                text = "本机被控配置",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
              )
              if (uiState.lanPairPort > 0) {
                Text(
                  text = "局域网端口 ${uiState.lanPairPort}",
                  style = MaterialTheme.typography.labelSmall,
                  fontFamily = FontFamily.Monospace,
                  color = TextMuted,
                )
              }
            }

            HorizontalDivider(color = HairlineBorder.copy(alpha = 0.7f))

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
              Text(
                text = "本机证书指纹",
                style = MaterialTheme.typography.labelMedium,
                color = TextSecondary,
              )
              Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
              ) {
                Surface(
                  modifier = Modifier.weight(1f),
                  shape = RoundedCornerShape(8.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  val shortFp = TunnelClientManager.shortFingerprint(uiState.fingerprint)
                  Text(
                    text = shortFp.ifBlank { "生成中..." },
                    style = MaterialTheme.typography.bodySmall,
                    fontFamily = FontFamily.Monospace,
                    color = if (shortFp.isNotBlank()) TextPrimary else TextMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 9.dp),
                  )
                }
                OutlinedButton(
                  onClick = {
                    if (uiState.fingerprint.isNotBlank()) {
                      copyPlainText("ldq-host-fingerprint", uiState.fingerprint)
                      copiedHostFpFeedback = true
                    }
                  },
                  enabled = uiState.fingerprint.isNotBlank(),
                  modifier = Modifier.height(36.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, BorderStrong),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = if (copiedHostFpFeedback) "已复制 ✓" else "复制完整指纹",
                    style = MaterialTheme.typography.labelMedium,
                    color = if (copiedHostFpFeedback) StatusSuccess else TextPrimary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
              Text(
                text = "扫码或配对时自动写入对端锁定，防中间人劫持",
                style = MaterialTheme.typography.labelSmall,
                color = TextMuted,
              )
            }

            HorizontalDivider(color = HairlineBorder.copy(alpha = 0.55f))

            RelayPoolChipSelector(
              title = "本机挂载的中转节点",
              subtitle = "其他设备可通过以下中转节点找到本机",
              pool = relayPool,
              selectedIds = settings.relayPoolIds,
              onSelectionChange = { next ->
                AndroidHostPreferences.markHostRelayUserModified(context, true)
                AndroidHostCoordinator.updateSettings(context) { prev ->
                  prev.copy(relayPoolIds = next)
                }
              },
              onManagePool = onManageRelayPool,
              emptyHint = "暂无全局中转节点，可前往下方「中转节点池」同步或添加（未配置节点仍支持同局域网直连）",
            )

            HorizontalDivider(color = HairlineBorder.copy(alpha = 0.55f))

            OutlinedTextField(
              value = deviceNameDraft,
              onValueChange = { deviceNameDraft = it.take(48) },
              label = { Text("本机显示名称") },
              singleLine = true,
              colors = textFieldColors,
              modifier = Modifier.fillMaxWidth(),
            )

            OutlinedTextField(
              value = roomDraft,
              onValueChange = { roomDraft = it.take(64) },
              label = { Text("房间标识") },
              placeholder = { Text("留空自动生成：设备名-指纹前缀") },
              singleLine = true,
              colors = textFieldColors,
              modifier = Modifier.fillMaxWidth(),
              trailingIcon = {
                val roomToCopy = roomDraft.trim().ifBlank { uiState.room }
                if (roomToCopy.isNotBlank()) {
                  TextButton(
                    onClick = {
                      copyPlainText("ldq-host-room", roomToCopy)
                      copiedRoomFeedback = true
                    },
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = if (copiedRoomFeedback) "已复制 ✓" else "复制",
                      style = MaterialTheme.typography.labelSmall,
                      color = if (copiedRoomFeedback) StatusSuccess else TextSecondary,
                    )
                  }
                }
              },
            )

            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
              OutlinedTextField(
                value = hostTokenDraft,
                onValueChange = { hostTokenDraft = it.take(128) },
                label = { Text("房间密钥（至少 12 位）") },
                placeholder = { Text("留空保存将自动随机生成") },
                singleLine = true,
                visualTransformation = if (showHostToken) VisualTransformation.None else PasswordVisualTransformation(),
                colors = textFieldColors,
                modifier = Modifier.fillMaxWidth(),
              )
              FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
              ) {
                OutlinedButton(
                  onClick = { showHostToken = !showHostToken },
                  modifier = Modifier.height(34.dp),
                  shape = RoundedCornerShape(8.dp),
                  border = BorderStroke(1.dp, HairlineBorder),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = if (showHostToken) "隐藏" else "显示",
                    style = MaterialTheme.typography.labelMedium,
                    color = TextSecondary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
                OutlinedButton(
                  onClick = {
                    hostTokenDraft = TunnelClientManager.generateRandomHostTokenHex()
                    showHostToken = true
                  },
                  modifier = Modifier.height(34.dp),
                  shape = RoundedCornerShape(8.dp),
                  border = BorderStroke(1.dp, HairlineBorder),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "随机",
                    style = MaterialTheme.typography.labelMedium,
                    color = TextPrimary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
                val tokenToCopy = hostTokenDraft.ifBlank { uiState.hostToken }
                OutlinedButton(
                  onClick = {
                    if (tokenToCopy.isNotBlank()) {
                      copyPlainText("ldq-host-token", tokenToCopy)
                      copiedTokenFeedback = true
                    }
                  },
                  enabled = tokenToCopy.isNotBlank(),
                  modifier = Modifier.height(34.dp),
                  shape = RoundedCornerShape(8.dp),
                  border = BorderStroke(1.dp, HairlineBorder),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = if (copiedTokenFeedback) "已复制 ✓" else "复制",
                    style = MaterialTheme.typography.labelMedium,
                    color = if (copiedTokenFeedback) StatusSuccess else TextSecondary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
            }

            Button(
              onClick = {
                val cleanName = deviceNameDraft.trim().ifBlank { defaultAndroidHostDeviceName(context) }.take(48)
                deviceNameDraft = cleanName
                savingHostConfig = true
                AndroidHostCoordinator.saveHostConfig(
                  context = context,
                  deviceName = cleanName,
                  room = roomDraft,
                  token = hostTokenDraft,
                ) { result ->
                  savingHostConfig = false
                  result.onSuccess { saved ->
                    roomDraft = saved.room
                    hostTokenDraft = saved.token
                    val msg = if (uiState.running && uiState.hasMediaProjection) {
                      "配置已保存（重新开启共享后生效）"
                    } else {
                      "配置已保存"
                    }
                    Toast.makeText(context, msg, Toast.LENGTH_SHORT).show()
                  }.onFailure { err ->
                    Toast.makeText(context, err.message ?: "保存配置失败", Toast.LENGTH_LONG).show()
                  }
                }
              },
              enabled = !savingHostConfig,
              modifier = Modifier.fillMaxWidth().height(42.dp),
              shape = RoundedCornerShape(10.dp),
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
            ) {
              Text(
                text = if (savingHostConfig) "正在保存..." else "保存配置",
                style = MaterialTheme.typography.labelLarge,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                softWrap = false,
              )
            }

            if (uiState.running) {
              Text(
                text = if (uiState.hasMediaProjection) {
                  "提示：当前正在屏幕共享，修改中转节点、房间或密钥后请重新开启共享使其完全生效。"
                } else {
                  "提示：后台待机中修改中转节点后，请点击一次「保存配置」重载服务。"
                },
                style = MaterialTheme.typography.labelSmall,
                color = TextMuted,
              )
            }
          }
        }

        Spacer(modifier = Modifier.height(2.dp))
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
