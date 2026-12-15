package com.ldq.rdp.ui.home

import android.Manifest
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.pm.PackageManager
import android.util.Size
import android.view.ViewGroup
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.camera.core.Camera
import androidx.camera.core.CameraSelector
import androidx.camera.core.FocusMeteringAction
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size as ComposeSize
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.Binarizer
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.host.AndroidHostPreferences
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.google.zxing.qrcode.QRCodeReader
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.expandRelayPoolIds
import com.ldq.rdp.model.filterValidRelayPoolIds
import com.ldq.rdp.model.splitManualPeerHintIps
import com.ldq.rdp.tunnel.PairHostResult
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.minimalTextFieldColors
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import java.io.File
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private enum class AddDeviceTab(val label: String) {
  ADD_PEER("添加对方设备"),
  MY_PAIR_CODE("本机配对码"),
}

private enum class PairMode(val label: String) {
  QR_SCAN("扫码配对"),
  PIN_CODE("输入配对码"),
}

@Composable
fun PairHostDialog(
  relayPool: List<RelayPoolEntry>,
  defaultSelectedPoolIds: List<String>,
  onDefaultSelectedIdsChange: (List<String>) -> Unit,
  onOpenPoolSettings: () -> Unit,
  onDismiss: () -> Unit,
  onPaired: (PairHostResult) -> Unit,
  onOpenManualAdd: () -> Unit,
  onInboundPaired: () -> Unit = {},
) {
  val context = LocalContext.current
  val scope = rememberCoroutineScope()
  val textFieldColors = minimalTextFieldColors()
  val tunnelManager = remember { TunnelClientManager() }
  val identityDir = remember { File(context.filesDir, "ldq-tunnel").absolutePath }

  var activeTab by remember { mutableStateOf(AddDeviceTab.ADD_PEER) }
  var pairMode by remember { mutableStateOf(PairMode.QR_SCAN) }
  var deviceName by remember(context) { mutableStateOf(AndroidDeviceNameResolver.resolve(context)) }
  var allowPeerControlMe by remember { mutableStateOf(false) }
  var pinCode by remember { mutableStateOf("") }
  val hostState by AndroidHostCoordinator.uiState.collectAsStateWithLifecycle()
  var copiedMyPinFeedback by remember { mutableStateOf(false) }
  var inboundPairedHandled by remember { mutableStateOf(false) }
  var myCodeAutoStarted by remember { mutableStateOf(false) }
  var sawActivePairingInTab by remember { mutableStateOf(false) }
  var selectedPoolIds by remember(relayPool) {
    mutableStateOf(
      filterValidRelayPoolIds(defaultSelectedPoolIds, relayPool)
        .ifEmpty { relayPool.map { it.id } }
    )
  }
  var showServerOverride by remember { mutableStateOf(false) }
  var serverHost by remember { mutableStateOf("") }
  var serverPortText by remember { mutableStateOf("34880") }
  var peerHintIp by remember { mutableStateOf("") }
  var isPairing by remember { mutableStateOf(false) }
  var statusHint by remember { mutableStateOf<String?>(null) }
  var errorText by remember { mutableStateOf<String?>(null) }
  var scanCooldownKey by remember { mutableIntStateOf(0) }

  var hasCameraPermission by remember {
    mutableStateOf(
      ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
        PackageManager.PERMISSION_GRANTED
    )
  }
  val permissionLauncher = rememberLauncherForActivityResult(
    ActivityResultContracts.RequestPermission()
  ) { granted ->
    hasCameraPermission = granted
    if (!granted) {
      errorText = "未授予相机权限，您仍可切换至「输入配对码」完成配对"
    }
  }

  DisposableEffect(activeTab) {
    if (activeTab == AddDeviceTab.MY_PAIR_CODE) {
      AndroidHostCoordinator.setUiScreenVisible(true)
    } else {
      AndroidHostCoordinator.setUiScreenVisible(false)
    }
    onDispose {
      AndroidHostCoordinator.setUiScreenVisible(false)
    }
  }

  LaunchedEffect(
    activeTab,
    hostState.running,
    hostState.starting,
    hostState.pairing?.active,
    hostState.pairing?.consumed,
  ) {
    if (activeTab != AddDeviceTab.MY_PAIR_CODE) {
      sawActivePairingInTab = false
      inboundPairedHandled = false
      myCodeAutoStarted = false
      return@LaunchedEffect
    }
    val curPairing = hostState.pairing
    if (curPairing?.active == true) {
      sawActivePairingInTab = true
    }
    if (!hostState.running && !hostState.starting && !myCodeAutoStarted) {
      myCodeAutoStarted = true
      AndroidHostCoordinator.startStandbyForPairingIfIdle(context)
    } else if (
      hostState.running &&
      (curPairing == null || (!curPairing.active && (!curPairing.consumed || !sawActivePairingInTab)))
    ) {
      AndroidHostCoordinator.startPairing()
    }
  }

  LaunchedEffect(activeTab, hostState.pairing?.consumed, sawActivePairingInTab) {
    if (
      activeTab == AddDeviceTab.MY_PAIR_CODE &&
      sawActivePairingInTab &&
      hostState.pairing?.consumed == true &&
      !inboundPairedHandled
    ) {
      inboundPairedHandled = true
      onInboundPaired()
      delay(1200L)
      onDismiss()
    }
  }

  LaunchedEffect(copiedMyPinFeedback) {
    if (copiedMyPinFeedback) {
      delay(2000L)
      copiedMyPinFeedback = false
    }
  }

  fun submitPair(qrUri: String = "", pin: String = "") {
    if (isPairing) return
    errorText = null
    statusHint = "正在进行 P2P 打洞穿透并协商双向加密配对..."
    isPairing = true
    val cleanName = deviceName.trim().ifBlank { AndroidDeviceNameResolver.resolve(context) }
    val detectedType = if (context.resources.configuration.smallestScreenWidthDp >= 600) "tablet" else "mobile"
    val port = serverPortText.toIntOrNull()?.coerceIn(1, 65535) ?: 34880
    val selectedRelays = expandRelayPoolIds(relayPool, selectedPoolIds)
    val overrideAddr = if (showServerOverride) serverHost.trim() else ""
    val combinedRelays = if (qrUri.isNotBlank()) {
      emptyList()
    } else {
      TunnelClientManager.mergeRelayServerEntries(
        existing = selectedRelays,
        discovered = listOfNotNull(overrideAddr.takeIf { it.isNotEmpty() }),
        defaultPort = port,
      )
    }
    val combinedServer = if (qrUri.isNotBlank()) "" else combinedRelays.joinToString(",") { it.addr }
    val hostSettings = AndroidHostPreferences.load(context)
    val hostScreen = DeviceDisplayResolver.detectRawPhysicalResolution(context)
    val hostStateDir = File(context.filesDir, "ldq-host").absolutePath
    val hostRelays = expandRelayPoolIds(relayPool, hostSettings.relayPoolIds).ifEmpty { combinedRelays }
    scope.launch {
      val result = withContext(Dispatchers.IO) {
        tunnelManager.pairHost(
          identityDir = identityDir,
          deviceName = cleanName,
          qrUri = qrUri,
          pinCode = pin,
          serverHost = combinedServer,
          serverPort = port,
          relayServers = combinedRelays,
          timeoutMs = 20_000,
          deviceType = detectedType,
          allowPeerControlMe = allowPeerControlMe,
          hostStateDir = hostStateDir,
          hostName = hostSettings.deviceName.ifBlank { cleanName },
          hostRelayServers = hostRelays,
          hostScreenWidth = hostScreen.first,
          hostScreenHeight = hostScreen.second,
          peerHintIps = splitManualPeerHintIps(peerHintIp),
        )
      }
      isPairing = false
      statusHint = null
      result.onSuccess { paired ->
        AndroidHostCoordinator.refreshTrustedClients(context)
        onPaired(paired)
      }.onFailure { err ->
        errorText = err.message ?: "配对失败，请重试"
        scanCooldownKey += 1
      }
    }
  }

  Dialog(
    onDismissRequest = { if (!isPairing) onDismiss() },
    properties = DialogProperties(usePlatformDefaultWidth = false),
  ) {
    Surface(
      modifier = Modifier
        .fillMaxWidth(0.94f)
        .widthIn(max = 460.dp)
        .heightIn(max = 720.dp),
      shape = RoundedCornerShape(16.dp),
      color = SurfaceBase,
      border = BorderStroke(1.dp, HairlineBorder),
    ) {
      Column(
        modifier = Modifier
          .fillMaxWidth()
          .padding(horizontal = 20.dp, vertical = 18.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
      ) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
          Text(
            text = "添加设备",
            style = MaterialTheme.typography.titleMedium,
            fontWeight = FontWeight.SemiBold,
            color = TextPrimary,
          )
          Text(
            text = if (activeTab == AddDeviceTab.ADD_PEER) {
              "配对成功后两端自动互添至设备列表；默认不开放对方控制本机"
            } else {
              "让另一台设备扫码或输入本机配对码完成双向添加"
            },
            style = MaterialTheme.typography.bodySmall,
            color = TextSecondary,
          )
        }

        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
          AddDeviceTab.entries.forEach { tab ->
            MinimalChip(
              label = tab.label,
              selected = activeTab == tab,
              onClick = {
                if (!isPairing) {
                  activeTab = tab
                  errorText = null
                }
              },
            )
          }
        }

        Column(
          modifier = Modifier
            .fillMaxWidth()
            .weight(1f, fill = false)
            .verticalScroll(rememberScrollState()),
          verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
        if (activeTab == AddDeviceTab.ADD_PEER) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
          PairMode.entries.forEach { mode ->
            MinimalChip(
              label = mode.label,
              selected = pairMode == mode,
              onClick = {
                if (!isPairing) {
                  pairMode = mode
                  errorText = null
                }
              },
            )
          }
        }

        OutlinedTextField(
          value = deviceName,
          onValueChange = { deviceName = it.take(48) },
          label = { Text("本机名称") },
          singleLine = true,
          enabled = !isPairing,
          colors = textFieldColors,
          modifier = Modifier.fillMaxWidth(),
        )

        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(10.dp),
          color = SurfaceSubtle,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Box(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
            MinimalSwitchRow(
              title = "同时允许对方控制本机",
              subtitle = "默认关闭；添加后可在设备详情中随时开关",
              checked = allowPeerControlMe,
              enabled = !isPairing,
              onCheckedChange = { allowPeerControlMe = it },
            )
          }
        }

        if (pairMode == PairMode.QR_SCAN) {
          QrScannerSection(
            hasCameraPermission = hasCameraPermission,
            isPairing = isPairing,
            rescanKey = scanCooldownKey,
            onRequestPermission = { permissionLauncher.launch(Manifest.permission.CAMERA) },
            onQrDetected = { rawUri ->
              if (rawUri.startsWith("ldq://pair", ignoreCase = true)) {
                submitPair(qrUri = rawUri)
              } else {
                errorText = "检测到非「LDQ远程」配对二维码，请扫描被控端「LDQ远程」上的二维码"
              }
            },
          )
        } else {
          OutlinedTextField(
            value = pinCode,
            onValueChange = { input ->
              pinCode = input
                .uppercase()
                .filter { it in '0'..'9' || it in 'A'..'Z' || it == '-' || it == ' ' }
                .take(16)
              if (errorText != null) errorText = null
            },
            label = { Text("配对码") },
            placeholder = { Text("例如 K7M3P-9WQ2R") },
            supportingText = {
              Text("不区分大小写，自动忽略空格和横杠；同一 Wi-Fi / 局域网自动发现，跨网配对通过下方中转服务器定位")
            },
            singleLine = true,
            enabled = !isPairing,
            keyboardOptions = KeyboardOptions(
              capitalization = KeyboardCapitalization.Characters,
              keyboardType = KeyboardType.Ascii,
            ),
            textStyle = MaterialTheme.typography.titleMedium.copy(
              fontFamily = FontFamily.Monospace,
              fontWeight = FontWeight.SemiBold,
            ),
            colors = textFieldColors,
            modifier = Modifier.fillMaxWidth(),
          )

          RelayPoolChipSelector(
            title = "选择跨网配对中转节点",
            subtitle = "点击名字标签勾选；同局域网无需选择也可自动发现",
            pool = relayPool,
            selectedIds = selectedPoolIds,
            onToggle = { id ->
              val next = if (selectedPoolIds.contains(id)) {
                selectedPoolIds - id
              } else {
                selectedPoolIds + id
              }
              selectedPoolIds = next
              onDefaultSelectedIdsChange(next)
            },
            onManagePool = {
              onDismiss()
              onOpenPoolSettings()
            },
            emptyHint = "暂未添加中转节点，仅能通过局域网发现",
          )

          TextButton(
            onClick = { showServerOverride = !showServerOverride },
            contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp),
          ) {
            Text(
              text = if (showServerOverride) "收起临时补充地址" else "临时补充中转地址",
              style = MaterialTheme.typography.labelMedium,
              color = TextSecondary,
            )
          }

          if (showServerOverride) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
              OutlinedTextField(
                value = serverHost,
                onValueChange = { serverHost = it },
                label = { Text("临时中转地址") },
                placeholder = { Text("例如 203.0.113.10") },
                singleLine = true,
                enabled = !isPairing,
                colors = textFieldColors,
                modifier = Modifier.weight(2.6f),
              )
              OutlinedTextField(
                value = serverPortText,
                onValueChange = { serverPortText = it.filter(Char::isDigit) },
                label = { Text("默认端口") },
                singleLine = true,
                enabled = !isPairing,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                colors = textFieldColors,
                modifier = Modifier.weight(1.2f),
              )
            }
          }

          OutlinedTextField(
            value = peerHintIp,
            onValueChange = { peerHintIp = it },
            label = { Text("对端虚拟网或局域网 IP（可选）") },
            placeholder = { Text("例如 100.64.0.2 或 10.126.126.2") },
            singleLine = true,
            enabled = !isPairing,
            colors = textFieldColors,
            modifier = Modifier.fillMaxWidth(),
          )
        }

        if (isPairing && statusHint != null) {
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(10.dp),
            color = SurfaceElevated,
            border = BorderStroke(1.dp, HairlineBorder),
          ) {
            Row(
              modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
              horizontalArrangement = Arrangement.spacedBy(10.dp),
              verticalAlignment = Alignment.CenterVertically,
            ) {
              CircularProgressIndicator(
                modifier = Modifier.size(16.dp),
                strokeWidth = 2.dp,
                color = StatusSuccess,
              )
              Text(
                text = statusHint.orEmpty(),
                style = MaterialTheme.typography.bodySmall,
                color = TextPrimary,
              )
            }
          }
        }

        if (!errorText.isNullOrBlank()) {
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(10.dp),
            color = StatusDanger.copy(alpha = 0.10f),
            border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.4f)),
          ) {
            Text(
              text = errorText.orEmpty(),
              style = MaterialTheme.typography.bodySmall,
              color = StatusDanger,
              modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
            )
          }
        }

        HorizontalDivider(color = HairlineBorder)
        Row(
          modifier = Modifier.fillMaxWidth(),
          horizontalArrangement = Arrangement.SpaceBetween,
          verticalAlignment = Alignment.CenterVertically,
        ) {
          Text(
            text = "高级用法",
            style = MaterialTheme.typography.labelSmall,
            color = TextMuted,
          )
          TextButton(
            enabled = !isPairing,
            onClick = {
              onDismiss()
              onOpenManualAdd()
            },
            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
          ) {
            Text(
              text = "手动填写凭据 / 直连 IP",
              style = MaterialTheme.typography.labelMedium,
              color = TextSecondary,
            )
          }
        }
        } else {
          val curPairing = hostState.pairing
          if (!hostState.running) {
            Surface(
              modifier = Modifier.fillMaxWidth(),
              shape = RoundedCornerShape(10.dp),
              color = SurfaceElevated,
              border = BorderStroke(1.dp, HairlineBorder),
            ) {
              Row(
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
              ) {
                CircularProgressIndicator(
                  modifier = Modifier.size(16.dp),
                  strokeWidth = 2.dp,
                  color = StatusSuccess,
                )
                Text(
                  text = hostState.lastError.ifBlank { "正在启动本机被控待机以生成配对码..." },
                  style = MaterialTheme.typography.bodySmall,
                  color = if (hostState.lastError.isNotBlank()) StatusDanger else TextPrimary,
                )
              }
            }
          } else if (curPairing != null) {
            PairingSectionContent(
              pairing = curPairing,
              copiedPinFeedback = copiedMyPinFeedback,
              onCopyPin = { pin ->
                val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                cm.setPrimaryClip(ClipData.newPlainText("ldq-pair-pin", pin))
                copiedMyPinFeedback = true
              },
            )
            if (!curPairing.consumed) {
              Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
              ) {
                OutlinedButton(
                  onClick = {
                    sawActivePairingInTab = false
                    AndroidHostCoordinator.startPairing()
                  },
                  modifier = Modifier.height(32.dp),
                  shape = RoundedCornerShape(8.dp),
                  border = BorderStroke(1.dp, HairlineBorder),
                  contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "换一组配对码",
                    style = MaterialTheme.typography.labelMedium,
                    color = TextSecondary,
                  )
                }
              }
            }
          } else {
            Surface(
              modifier = Modifier.fillMaxWidth(),
              shape = RoundedCornerShape(10.dp),
              color = SurfaceElevated,
              border = BorderStroke(1.dp, HairlineBorder),
            ) {
              Row(
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
              ) {
                CircularProgressIndicator(
                  modifier = Modifier.size(16.dp),
                  strokeWidth = 2.dp,
                  color = StatusSuccess,
                )
                Text(
                  text = "正在生成配对码...",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextPrimary,
                )
              }
            }
          }
        }
        }

        Row(
          modifier = Modifier.fillMaxWidth(),
          horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
          verticalAlignment = Alignment.CenterVertically,
        ) {
          TextButton(
            enabled = !isPairing,
            onClick = onDismiss,
          ) {
            Text("关闭", color = TextSecondary, maxLines = 1, softWrap = false)
          }
          if (activeTab == AddDeviceTab.ADD_PEER && pairMode == PairMode.PIN_CODE) {
            val cleanPin = pinCode.uppercase().filter { it in '0'..'9' || it in 'A'..'Z' }
            Button(
              enabled = !isPairing && cleanPin.length in 8..12,
              shape = RoundedCornerShape(9.dp),
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              onClick = { submitPair(pin = cleanPin) },
            ) {
              Text(
                text = if (isPairing) "配对中..." else "立即配对",
                fontWeight = FontWeight.SemiBold,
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
private fun QrScannerSection(
  hasCameraPermission: Boolean,
  isPairing: Boolean,
  rescanKey: Int,
  onRequestPermission: () -> Unit,
  onQrDetected: (String) -> Unit,
) {
  if (!hasCameraPermission) {
    Surface(
      modifier = Modifier
        .fillMaxWidth()
        .height(210.dp),
      shape = RoundedCornerShape(12.dp),
      color = SurfaceElevated,
      border = BorderStroke(1.dp, BorderStrong),
    ) {
      Column(
        modifier = Modifier
          .fillMaxSize()
          .padding(20.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterVertically),
      ) {
        Text(
          text = "需要相机权限以扫描设备上的二维码",
          style = MaterialTheme.typography.titleSmall,
          color = TextPrimary,
        )
        Text(
          text = "如不便使用相机，可直接切换到上方「输入配对码」完成配对",
          style = MaterialTheme.typography.bodySmall,
          color = TextMuted,
        )
        OutlinedButton(
          onClick = onRequestPermission,
          shape = RoundedCornerShape(8.dp),
          border = BorderStroke(1.dp, BorderStrong),
        ) {
          Text("授权相机扫码", color = TextPrimary)
        }
      }
    }
    return
  }

  val context = LocalContext.current
  val lifecycleOwner = LocalLifecycleOwner.current
  val mainExecutor = remember(context) { ContextCompat.getMainExecutor(context) }
  val analysisExecutor = remember { Executors.newSingleThreadExecutor() }
  val previewView = remember(context) {
    PreviewView(context).apply {
      layoutParams = ViewGroup.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.MATCH_PARENT,
      )
      scaleType = PreviewView.ScaleType.FILL_CENTER
    }
  }
  val handled = remember { AtomicBoolean(false) }
  var boundCamera by remember { mutableStateOf<Camera?>(null) }
  var zoom2x by remember { mutableStateOf(false) }

  LaunchedEffect(rescanKey) {
    if (rescanKey > 0) {
      handled.set(false)
    }
  }

  LaunchedEffect(boundCamera, zoom2x) {
    val cam = boundCamera ?: return@LaunchedEffect
    val zoomState = cam.cameraInfo.zoomState.value
    val targetZoom = if (zoom2x) {
      2.0f.coerceAtMost(zoomState?.maxZoomRatio ?: 2.0f)
    } else {
      zoomState?.minZoomRatio?.coerceAtLeast(1.0f) ?: 1.0f
    }
    cam.cameraControl.setZoomRatio(targetZoom)
  }

  DisposableEffect(lifecycleOwner, previewView) {
    var cameraProvider: ProcessCameraProvider? = null
    val providerFuture = ProcessCameraProvider.getInstance(context)
    val qrReader = QRCodeReader()
    val qrHints = mapOf(
      DecodeHintType.TRY_HARDER to true,
      DecodeHintType.ALSO_INVERTED to true,
      DecodeHintType.CHARACTER_SET to "UTF-8",
    )
    var lastRejectedAtMs = 0L

    providerFuture.addListener(
      {
        val provider = runCatching { providerFuture.get() }.getOrNull() ?: return@addListener
        cameraProvider = provider
        val resolutionSelector = ResolutionSelector.Builder()
          .setResolutionStrategy(
            ResolutionStrategy(
              Size(1920, 1080),
              ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER,
            ),
          )
          .build()
        val preview = Preview.Builder()
          .setResolutionSelector(resolutionSelector)
          .build()
          .apply {
            surfaceProvider = previewView.surfaceProvider
          }
        val analysis = ImageAnalysis.Builder()
          .setResolutionSelector(resolutionSelector)
          .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
          .build()
          .apply {
            setAnalyzer(analysisExecutor) { image ->
              try {
                if (isPairing || handled.get()) return@setAnalyzer
                val text = decodeQrFromYuvImage(image, qrReader, qrHints) ?: return@setAnalyzer
                if (text.startsWith("ldq://pair", ignoreCase = true)) {
                  if (handled.compareAndSet(false, true)) {
                    mainExecutor.execute { onQrDetected(text) }
                  }
                } else {
                  val now = System.currentTimeMillis()
                  if (now - lastRejectedAtMs > 1500L) {
                    lastRejectedAtMs = now
                    mainExecutor.execute { onQrDetected(text) }
                  }
                }
              } finally {
                image.close()
              }
            }
          }

        runCatching {
          provider.unbindAll()
          boundCamera = provider.bindToLifecycle(
            lifecycleOwner,
            CameraSelector.DEFAULT_BACK_CAMERA,
            preview,
            analysis,
          )
        }
      },
      mainExecutor,
    )

    onDispose {
      boundCamera = null
      runCatching { cameraProvider?.unbindAll() }
    }
  }

  DisposableEffect(Unit) {
    onDispose { analysisExecutor.shutdown() }
  }

  Box(
    modifier = Modifier
      .fillMaxWidth()
      .height(264.dp)
      .clip(RoundedCornerShape(12.dp))
      .background(AppBackground)
      .pointerInput(boundCamera) {
        detectTapGestures { tapOffset ->
          val cam = boundCamera ?: return@detectTapGestures
          val point = previewView.meteringPointFactory.createPoint(tapOffset.x, tapOffset.y)
          val action = FocusMeteringAction.Builder(
            point,
            FocusMeteringAction.FLAG_AF or FocusMeteringAction.FLAG_AE,
          )
            .setAutoCancelDuration(3, TimeUnit.SECONDS)
            .build()
          cam.cameraControl.startFocusAndMetering(action)
        }
      },
  ) {
    AndroidView(
      factory = { previewView },
      modifier = Modifier.fillMaxSize(),
    )
    Canvas(modifier = Modifier.fillMaxSize()) {
      val boxSide = minOf(size.width, size.height) * 0.68f
      val left = (size.width - boxSide) / 2f
      val top = (size.height - boxSide) / 2f
      val right = left + boxSide
      val bottom = top + boxSide
      val arm = 18.dp.toPx()
      val stroke = 2.5.dp.toPx()
      val frameColor = Color.White.copy(alpha = 0.85f)
      // Subtle translucent mask outside the sweet-spot scan frame
      drawRect(color = Color.Black.copy(alpha = 0.24f), topLeft = Offset.Zero, size = ComposeSize(size.width, top))
      drawRect(color = Color.Black.copy(alpha = 0.24f), topLeft = Offset(0f, bottom), size = ComposeSize(size.width, size.height - bottom))
      drawRect(color = Color.Black.copy(alpha = 0.24f), topLeft = Offset(0f, top), size = ComposeSize(left, boxSide))
      drawRect(color = Color.Black.copy(alpha = 0.24f), topLeft = Offset(right, top), size = ComposeSize(size.width - right, boxSide))
      // Corner brackets
      drawLine(frameColor, Offset(left, top), Offset(left + arm, top), stroke)
      drawLine(frameColor, Offset(left, top), Offset(left, top + arm), stroke)
      drawLine(frameColor, Offset(right, top), Offset(right - arm, top), stroke)
      drawLine(frameColor, Offset(right, top), Offset(right, top + arm), stroke)
      drawLine(frameColor, Offset(left, bottom), Offset(left + arm, bottom), stroke)
      drawLine(frameColor, Offset(left, bottom), Offset(left, bottom - arm), stroke)
      drawLine(frameColor, Offset(right, bottom), Offset(right - arm, bottom), stroke)
      drawLine(frameColor, Offset(right, bottom), Offset(right, bottom - arm), stroke)
    }
    Surface(
      modifier = Modifier
        .align(Alignment.TopEnd)
        .padding(10.dp)
        .clickable { zoom2x = !zoom2x },
      shape = RoundedCornerShape(999.dp),
      color = AppBackground.copy(alpha = 0.78f),
      border = BorderStroke(1.dp, if (zoom2x) StatusSuccess.copy(alpha = 0.8f) else BorderStrong),
    ) {
      Text(
        text = if (zoom2x) "2x 放大中" else "1x / 点此 2x 放大",
        style = MaterialTheme.typography.labelSmall,
        color = TextPrimary,
        modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp),
      )
    }
    Surface(
      modifier = Modifier
        .align(Alignment.BottomCenter)
        .padding(bottom = 10.dp),
      shape = RoundedCornerShape(8.dp),
      color = AppBackground.copy(alpha = 0.74f),
      border = BorderStroke(1.dp, HairlineBorder),
    ) {
      Text(
        text = "将二维码放入框内（支持点击屏幕对焦或放大）",
        style = MaterialTheme.typography.labelSmall,
        color = TextPrimary,
        modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp),
      )
    }
  }
}

private fun decodeQrFromYuvImage(
  image: ImageProxy,
  reader: QRCodeReader,
  hints: Map<DecodeHintType, Any>,
): String? {
  val plane = image.planes.firstOrNull() ?: return null
  val width = image.width
  val height = image.height
  if (width <= 0 || height <= 0) return null

  val yBytes = extractYLuminance(plane, width, height)
  val fullSource = PlanarYUVLuminanceSource(yBytes, width, height, 0, 0, width, height, false)

  // First decode inside the center 72% square so bright LCD/OLED screen QRs aren't
  // washed out by dark surroundings, trying both Hybrid and GlobalHistogram binarizers.
  if (width >= 200 && height >= 200) {
    val cropSize = (minOf(width, height) * 0.76f).toInt().coerceAtLeast(160)
    val cropLeft = (width - cropSize) / 2
    val cropTop = (height - cropSize) / 2
    val centerSource = PlanarYUVLuminanceSource(
      yBytes,
      width,
      height,
      cropLeft,
      cropTop,
      cropSize,
      cropSize,
      false,
    )
    tryDecodeWithBinarizer(reader, hints, HybridBinarizer(centerSource))?.let { return it }
    tryDecodeWithBinarizer(reader, hints, GlobalHistogramBinarizer(centerSource))?.let { return it }
  }

  tryDecodeWithBinarizer(reader, hints, HybridBinarizer(fullSource))?.let { return it }
  return tryDecodeWithBinarizer(reader, hints, GlobalHistogramBinarizer(fullSource))
}

private fun extractYLuminance(plane: ImageProxy.PlaneProxy, width: Int, height: Int): ByteArray {
  val buffer = plane.buffer
  val rowStride = plane.rowStride
  val pixelStride = plane.pixelStride
  if (pixelStride == 1 && rowStride == width) {
    val out = ByteArray(width * height)
    buffer.get(out, 0, minOf(out.size, buffer.remaining()))
    return out
  }
  val dense = ByteArray(width * height)
  val rowBuffer = ByteArray(rowStride)
  for (row in 0 until height) {
    val toRead = minOf(rowStride, buffer.remaining())
    if (toRead <= 0) break
    buffer.get(rowBuffer, 0, toRead)
    if (pixelStride == 1) {
      System.arraycopy(rowBuffer, 0, dense, row * width, minOf(width, toRead))
    } else {
      val dstOffset = row * width
      var srcIdx = 0
      for (col in 0 until width) {
        if (srcIdx >= toRead) break
        dense[dstOffset + col] = rowBuffer[srcIdx]
        srcIdx += pixelStride
      }
    }
  }
  return dense
}

private fun tryDecodeWithBinarizer(
  reader: QRCodeReader,
  hints: Map<DecodeHintType, Any>,
  binarizer: Binarizer,
): String? {
  return try {
    reader.decode(BinaryBitmap(binarizer), hints).text?.trim()
  } catch (_: Throwable) {
    null
  } finally {
    reader.reset()
  }
}
