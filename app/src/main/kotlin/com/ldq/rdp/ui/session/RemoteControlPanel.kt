package com.ldq.rdp.ui.session

import android.content.Context
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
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
import androidx.compose.ui.focus.FocusManager
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.zIndex
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.ldq.rdp.R
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.bindProfileToRelayPool
import com.ldq.rdp.model.buildVideoEncoderOptions
import com.ldq.rdp.model.expandRelayPoolIds
import com.ldq.rdp.model.matchRelayPoolIdsForProfile
import com.ldq.rdp.model.normalizePortForwardRules
import com.ldq.rdp.model.normalizeVideoEncoderPreference
import com.ldq.rdp.model.profileSaveBlockerMessage
import com.ldq.rdp.model.resolveVideoEncoderSubtitle
import com.ldq.rdp.model.validatePortForwardRules
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.MicState
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.rdp.StatsCalculator
import com.ldq.rdp.rdp.resolveQuickTransportSwitch
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.components.LocalTextInputFocusObserver
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalCompactTextField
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
import com.ldq.rdp.ui.components.computePanelQuickTileWidthDp
import com.ldq.rdp.ui.components.mouseHorizontalScroll
import com.ldq.rdp.ui.components.shouldShowAccessibilityRestrictedSettingsGuide
import com.ldq.rdp.ui.home.RelayPoolChipSelector
import com.ldq.rdp.ui.home.computeDeviceTileAutoScrollDeltaPx
import com.ldq.rdp.ui.home.computeDeviceTileSwapTargetIndex
import com.ldq.rdp.ui.home.hitTestDeviceTileIndex
import com.ldq.rdp.ui.security.DeviceConnectAuthGate
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlin.math.abs
import kotlin.math.roundToInt

/**
 * Returns whether [RemoteControlPanel] has deferred edits that require tapping the bottom
 * "应用生效 / 应用并重连" bar. Instant-apply controls (sensitivities, touch mode, switches that
 * commit immediately via `onApplySettings`) are excluded so interacting with them never triggers
 * the confirmation bar.
 */
internal fun hasDeferredControlPanelChanges(
  profile: ConnectionProfile,
  needReconnect: Boolean,
  liveResolutionMismatch: Boolean,
  pendingFps: Int,
  pendingBitrateMbps: Int,
  pendingAndroidResMode: String,
  pendingWidth: Int,
  pendingHeight: Int,
  scaleChanged: Boolean,
  pendingVirtualDisplay: Boolean,
  pendingPrivacyScreen: Boolean,
  pendingAutoUnlockWindows: Boolean,
  pendingUnlockPassword: String,
  pendingCodecMode: CodecMode,
  physicalDisplayOverrideChanged: Boolean = false,
  pendingVideoEncoder: String = "",
  pendingPreferHevc: Boolean = profile.preferHevc,
  pendingLinuxScaleMode: String = profile.linuxScaleMode,
): Boolean = needReconnect ||
  liveResolutionMismatch ||
  physicalDisplayOverrideChanged ||
  pendingFps != profile.streamFps ||
  pendingPreferHevc != profile.preferHevc ||
  pendingBitrateMbps != profile.targetBitrateMbps ||
  (profile.isAndroidHost && pendingAndroidResMode != AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode)) ||
  (profile.isLinuxHost && com.ldq.rdp.model.normalizeLinuxScaleMode(pendingLinuxScaleMode) != com.ldq.rdp.model.normalizeLinuxScaleMode(profile.linuxScaleMode)) ||
  pendingWidth != profile.width ||
  pendingHeight != profile.height ||
  scaleChanged ||
  pendingVirtualDisplay != profile.useVirtualDisplay ||
  pendingPrivacyScreen != profile.privacyScreen ||
  pendingAutoUnlockWindows != profile.autoUnlockWindows ||
  pendingUnlockPassword != profile.unlockPassword ||
  pendingCodecMode != profile.codecMode ||
  normalizeVideoEncoderPreference(pendingVideoEncoder) != normalizeVideoEncoderPreference(profile.videoEncoder)

internal enum class ControlPanelPage(val title: String) {
  HOME("控制面板"),
  DISPLAY("显示与画质"),
  INPUT("键鼠与触控"),
  SECURITY("安全与隐私"),
  NETWORK("网络与线路"),
  PORT_FORWARD_EDIT("端口映射规则"),
  P2P("P2P 设置"),
  AUDIO("声音设置"),
  MORE("更多设置"),
}

internal fun resolveControlPanelBackTarget(currentPage: ControlPanelPage): ControlPanelPage =
  when (currentPage) {
    ControlPanelPage.PORT_FORWARD_EDIT -> ControlPanelPage.NETWORK
    else -> ControlPanelPage.HOME
  }

internal fun resolveControlPanelPageTitle(
  currentPage: ControlPanelPage,
  editingPortForwardRule: PortForwardRule?,
): String = when (currentPage) {
  ControlPanelPage.PORT_FORWARD_EDIT ->
    if (editingPortForwardRule == null) "新增 TCP 端口映射" else "编辑 TCP 端口映射"
  else -> currentPage.title
}

internal data class PortForwardRuleSaveOutcome(
  val savedRule: PortForwardRule? = null,
  val nextRules: List<PortForwardRule> = emptyList(),
  val errorMessage: String? = null,
)

internal fun buildValidatedPortForwardRuleSave(
  existingRule: PortForwardRule?,
  existingRules: List<PortForwardRule>,
  direction: PortForwardDirection,
  nameText: String,
  localPortText: String,
  remotePortText: String,
  targetHostText: String,
): PortForwardRuleSaveOutcome {
  val lp = localPortText.toIntOrNull() ?: 0
  val rp = remotePortText.toIntOrNull() ?: 0
  val host = targetHostText.trim().ifBlank { "127.0.0.1" }
  val rule = PortForwardRule(
    id = existingRule?.id?.takeIf { it.isNotBlank() } ?: "",
    name = nameText.trim(),
    direction = direction,
    enabled = existingRule?.enabled ?: true,
    localPort = lp,
    remotePort = rp,
    remoteHost = if (direction == PortForwardDirection.FORWARD) host else "127.0.0.1",
    localHost = if (direction == PortForwardDirection.REVERSE) host else "127.0.0.1",
  )
  val candidate = normalizePortForwardRules(
    if (existingRule != null) {
      existingRules.map { if (it.id == existingRule.id) rule else it }
    } else {
      existingRules + rule
    },
  )
  val err = validatePortForwardRules(candidate)
  if (err != null) {
    return PortForwardRuleSaveOutcome(errorMessage = err)
  }
  val saved = if (existingRule != null) {
    candidate.firstOrNull { it.id == existingRule.id } ?: rule
  } else {
    candidate.last()
  }
  return PortForwardRuleSaveOutcome(savedRule = saved, nextRules = candidate)
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun RemoteSessionControlPanelCard(
  profile: ConnectionProfile,
  sessionState: RdpSessionState,
  stats: ConnectionStats,
  elapsedSeconds: Long,
  networkLabel: String,
  a11yEnabled: Boolean,
  a11yBypassed: Boolean,
  multiControlEnabled: Boolean,
  isConnected: Boolean,
  isMuted: Boolean,
  muteLocked: Boolean = false,
  viewOnly: Boolean,
  isPortraitOrientation: Boolean,
  hasOverlayPermission: Boolean,
  softKeyboardActive: Boolean,
  imeVisible: Boolean,
  preferredScreenKeyboard: PreferredScreenKeyboard = PreferredScreenKeyboard.SYSTEM,
  onSelectPreferredScreenKeyboard: (PreferredScreenKeyboard) -> Unit = {},
  showStatsHud: Boolean,
  onToggleStatsHud: (Boolean) -> Unit,
  androidKeepUnlocked: Boolean,
  androidDimScreen: Boolean,
  panelWidth: Dp,
  panelMaxHeight: Dp,
  isInteractive: Boolean = true,
  isFloatingPopupMode: Boolean = false,
  openResetToken: Int = 0,
  modifier: Modifier = Modifier,
  onDismissPanel: () -> Unit,
  onDisconnect: () -> Unit,
  micState: MicState = MicState.OFF,
  onToggleMicrophone: (Boolean) -> Unit = {},
  onToggleMute: () -> Unit,
  onAudioVolumeLiveChange: (Int) -> Unit = {},
  onToggleMuteWhenUnfocused: (Boolean) -> Unit = {},
  onToggleRedirectClipboard: (Boolean) -> Unit = {},
  onToggleViewOnly: () -> Unit,
  onToggleSoftKeyboard: (Boolean) -> Unit,
  onEnterOrExitFloating: () -> Unit,
  onOpenOverlayGuide: () -> Unit = {},
  onToggleScreenOrientation: () -> Unit,
  onSendWinKey: () -> Unit,
  onSendCtrlAltDel: () -> Unit,
  onSendMacCmdTab: () -> Unit = {},
  onSendMacSpotlight: () -> Unit = {},
  onSendAndroidNav: (Int) -> Unit,
  onToggleAndroidKeepUnlocked: (Boolean) -> Unit,
  onToggleAndroidDimScreen: (Boolean) -> Unit,
  onSyncClipboard: () -> Unit,
  onApplySettings: (ConnectionProfile, Boolean) -> Unit,
  displayList: com.ldq.rdp.rdp.DirectStreamProtocol.HostDisplayListState = com.ldq.rdp.rdp.DirectStreamProtocol.HostDisplayListState(),
  encoderList: com.ldq.rdp.rdp.DirectStreamProtocol.HostEncoderListState = com.ldq.rdp.rdp.DirectStreamProtocol.HostEncoderListState(),
  onSelectDisplay: (String) -> Unit = {},
  onSwitchTransportMode: (TransportMode) -> Boolean,
  onReconnect: () -> Unit,
  onOpenFileTransfer: () -> Unit,
  onOpenPortForwardDialog: ((PortForwardRule?) -> Unit)? = null,
  onOpenAccessibilityGuide: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenTouchpadGestureGuide: () -> Unit,
  onAndroidNavPrefsChanged: () -> Unit = {},
  onLocalTextInputFocusChanged: (Boolean) -> Unit = {},
) {
  val panelContext = LocalContext.current
  val panelPrefs = remember(panelContext) {
    panelContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }
  val focusManager = LocalFocusManager.current
  val activeTextInputTokens = remember { mutableSetOf<Any>() }
  val liveOnTextInputFocusChanged = rememberUpdatedState(onLocalTextInputFocusChanged)
  val textInputFocusObserver = remember {
    { token: Any, focused: Boolean ->
      val changed = if (focused) {
        activeTextInputTokens.add(token)
      } else {
        activeTextInputTokens.remove(token)
      }
      if (changed) {
        liveOnTextInputFocusChanged.value(activeTextInputTokens.isNotEmpty())
      }
    }
  }
  DisposableEffect(Unit) {
    onDispose {
      activeTextInputTokens.clear()
      liveOnTextInputFocusChanged.value(false)
    }
  }

  var panelPage by remember { mutableStateOf(ControlPanelPage.HOME) }
  var editingPortForwardRule by remember { mutableStateOf<PortForwardRule?>(null) }
  var portForwardEditorEpoch by remember { mutableIntStateOf(0) }
  var expandResPicker by remember { mutableStateOf(false) }
  var expandScalePicker by remember { mutableStateOf(false) }
  var expandLinuxScaleModePicker by remember { mutableStateOf(false) }
  var expandProtocolConfig by remember { mutableStateOf(false) }
  var expandPortForward by remember { mutableStateOf(false) }
  var networkInlineNotice by remember { mutableStateOf<String?>(null) }

  var androidBottomNavEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_bottom_nav_enabled", false))
  }
  var androidEdgeGesturesEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_edge_gestures_enabled", true))
  }

  LaunchedEffect(openResetToken, isInteractive) {
    if (isInteractive) {
      androidBottomNavEnabled = panelPrefs.getBoolean("android_host_bottom_nav_enabled", false)
      androidEdgeGesturesEnabled = panelPrefs.getBoolean("android_host_edge_gestures_enabled", true)
    }
  }

  LaunchedEffect(openResetToken) {
    if (openResetToken > 0) {
      panelPage = ControlPanelPage.HOME
      editingPortForwardRule = null
      expandResPicker = false
      expandScalePicker = false
      expandLinuxScaleModePicker = false
      expandProtocolConfig = false
      expandPortForward = false
      networkInlineNotice = null
      focusManager.clearFocus(force = true)
    }
  }
  val openPortForwardEditor: (PortForwardRule?) -> Unit = { existingRule ->
    if (onOpenPortForwardDialog != null && !isFloatingPopupMode) {
      onOpenPortForwardDialog(existingRule)
    } else {
      editingPortForwardRule = existingRule
      portForwardEditorEpoch += 1
      panelPage = ControlPanelPage.PORT_FORWARD_EDIT
      focusManager.clearFocus(force = true)
    }
  }
  LaunchedEffect(panelPage) {
    if (panelPage != ControlPanelPage.NETWORK) {
      networkInlineNotice = null
    }
  }
  LaunchedEffect(networkInlineNotice) {
    if (networkInlineNotice != null) {
      delay(5000L)
      networkInlineNotice = null
    }
  }

  var pendingProtocol by remember(profile.sessionProtocol, profile.isStreamOnlyHost) {
    mutableStateOf(if (profile.isStreamOnlyHost) SessionProtocol.DIRECT_STREAM else profile.sessionProtocol)
  }
  var pendingUsername by remember(profile.username) { mutableStateOf(profile.username) }
  var pendingDomain by remember(profile.domain) { mutableStateOf(profile.domain) }
  var pendingPassword by remember(profile.password) { mutableStateOf(profile.password) }
  var pendingAutoUnlockWindows by remember(profile.autoUnlockWindows) { mutableStateOf(profile.autoUnlockWindows) }
  var pendingUnlockPassword by remember(profile.unlockPassword) { mutableStateOf(profile.unlockPassword) }
  var pendingWidth by remember(profile.width) { mutableIntStateOf(profile.width) }
  var pendingHeight by remember(profile.height) { mutableIntStateOf(profile.height) }
  var pendingAndroidResMode by remember(profile.androidResolutionMode) {
    mutableStateOf(AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode))
  }
  var pendingLinuxScaleMode by remember(profile.id, profile.linuxScaleMode) {
    mutableStateOf(com.ldq.rdp.model.normalizeLinuxScaleMode(profile.linuxScaleMode))
  }
  var pendingFps by remember(profile.streamFps) { mutableIntStateOf(profile.streamFps) }
  var pendingPreferHevc by remember(profile.id, profile.preferHevc) { mutableStateOf(profile.preferHevc) }
  var pendingScalePercent by remember(profile.id, profile.scalePercent, profile.streamScalePercent, profile.sessionProtocol) {
    mutableIntStateOf(profile.resolvedUnifiedScale())
  }
  var pendingBitrateMbps by remember(profile.targetBitrateMbps) { mutableIntStateOf(profile.targetBitrateMbps) }
  var pendingCodecMode by remember(profile.codecMode) { mutableStateOf(profile.codecMode) }
  var pendingVideoEncoder by remember(profile.id, profile.videoEncoder) {
    mutableStateOf(normalizeVideoEncoderPreference(profile.videoEncoder))
  }
  var pendingTransportMode by remember(profile.sessionProtocol, profile.transportMode) {
    mutableStateOf(
      if (profile.sessionProtocol == SessionProtocol.DIRECT_STREAM && profile.transportMode == TransportMode.DIRECT_TCP) {
        TransportMode.P2P_FIRST
      } else {
        profile.transportMode
      },
    )
  }
  var pendingAutoSwitchRelay by remember(profile.autoSwitchRelay) { mutableStateOf(profile.autoSwitchRelay) }
  var pendingAggressivePunch by remember(profile.aggressivePunch) { mutableStateOf(profile.aggressivePunch) }
  var pendingIdlePrewarmMode by remember(profile.idlePrewarmMode) { mutableStateOf(profile.idlePrewarmMode) }
  var pendingPunchStrength by remember(profile.punchStrength) { mutableStateOf(profile.punchStrength) }
  var sessionRelayPool by remember(profile.id) {
    mutableStateOf(
      ProfileRepository(panelContext).peekCachedRelayPoolState()?.entries.orEmpty(),
    )
  }
  LaunchedEffect(panelContext, profile.id) {
    sessionRelayPool = withContext(Dispatchers.IO) {
      ProfileRepository(panelContext).loadRelayPoolState().entries
    }
  }
  var pendingRelayPoolIds by remember(profile.id, profile.relayPoolIds, profile.relayServers, sessionRelayPool) {
    mutableStateOf(matchRelayPoolIdsForProfile(profile, sessionRelayPool))
  }
  var pendingTunnelServer by remember(profile.tunnelServer, profile.relayServers, profile.host, profile.transportMode, profile.tunnelToken) {
    val baseServer = profile.tunnelServer.ifBlank { profile.relayServers.joinToString(",") { it.addr } }
    mutableStateOf(
      if (profile.transportMode != TransportMode.DIRECT_TCP && profile.tunnelToken.isBlank()) {
        baseServer.ifBlank { profile.host }
      } else {
        baseServer
      },
    )
  }
  var pendingHost by remember(profile.host, profile.tunnelServer, profile.tunnelPort, profile.transportMode) {
    mutableStateOf(
      if (
        profile.transportMode != TransportMode.DIRECT_TCP &&
        ConnectionProfile.isDirectTargetMirroringTunnelServer(
          profile.host,
          profile.tunnelServer,
          profile.tunnelPort,
          profile.resolvedRelayServers(),
        )
      ) {
        ""
      } else {
        profile.host
      },
    )
  }
  var pendingPortText by remember(profile.port) { mutableStateOf(profile.port.toString()) }
  var pendingVirtualDisplay by remember(profile.useVirtualDisplay) { mutableStateOf(profile.useVirtualDisplay) }
  var pendingPrivacyScreen by remember(profile.privacyScreen) { mutableStateOf(profile.privacyScreen) }
  var pendingRedirectAudio by remember(profile.redirectAudio) { mutableStateOf(profile.redirectAudio) }
  var pendingAudioVolume by remember(profile.audioVolume) {
    mutableIntStateOf(com.ldq.rdp.model.clampAudioVolume(profile.audioVolume))
  }
  var pendingBlockHostInput by remember(profile.blockHostInput) { mutableStateOf(profile.blockHostInput) }
  var pendingLockOnDisconnect by remember(profile.lockOnDisconnect) { mutableStateOf(profile.lockOnDisconnect) }
  var pendingTouchInputMode by remember(profile.touchInputMode) { mutableStateOf(profile.touchInputMode) }
  var pendingMouseSensitivity by remember(profile.mouseSensitivity) {
    mutableStateOf(profile.mouseSensitivity.coerceIn(0.2f, 2.5f))
  }
  var pendingPhysicalMouseSensitivity by remember(profile.physicalMouseSensitivity) {
    mutableStateOf(profile.physicalMouseSensitivity.coerceIn(0.2f, 2.5f))
  }

  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  val activeHostDisplay = remember(displayList, profile.selectedDisplayId) {
    val activeId = displayList.activeDisplayId.ifBlank { profile.selectedDisplayId }
    displayList.displays.firstOrNull { it.id == activeId } ?: displayList.findActive()
  }
  val switchingOnVirtual = !profile.useVirtualDisplay && pendingVirtualDisplay
  val editingPhysicalDisplay =
    pendingProtocol == SessionProtocol.DIRECT_STREAM &&
      !profile.isAndroidHost &&
      !switchingOnVirtual &&
      !(pendingVirtualDisplay && pendingPrivacyScreen) &&
      activeHostDisplay != null &&
      !activeHostDisplay.isVirtual
  val savedPhysOverride = remember(activeHostDisplay?.id, profile.displayOverrides) {
    val id = activeHostDisplay?.id.orEmpty()
    if (id.isNotEmpty() && id != "vdd") profile.overrideForDisplay(id) else com.ldq.rdp.model.DisplayOverrideConfig()
  }
  var pendingPhysWidth by remember(activeHostDisplay?.id, savedPhysOverride) { mutableIntStateOf(savedPhysOverride.width) }
  var pendingPhysHeight by remember(activeHostDisplay?.id, savedPhysOverride) { mutableIntStateOf(savedPhysOverride.height) }
  var pendingPhysScalePercent by remember(activeHostDisplay?.id, savedPhysOverride) { mutableIntStateOf(savedPhysOverride.scalePercent) }
  val physicalDisplayOverrideChanged = editingPhysicalDisplay && (
    pendingPhysWidth != savedPhysOverride.width ||
      pendingPhysHeight != savedPhysOverride.height ||
      pendingPhysScalePercent != savedPhysOverride.scalePercent
    )

  val resolutionPresets = remember(panelContext, isPortraitOrientation) {
    DeviceDisplayResolver.buildResolutionPresets(panelContext, portrait = isPortraitOrientation)
  }
  LaunchedEffect(isPortraitOrientation) {
    if (profile.isAndroidHost || editingPhysicalDisplay) return@LaunchedEffect
    val (orientedW, orientedH) = DeviceDisplayResolver.orientedDimensions(
      width = pendingWidth,
      height = pendingHeight,
      portrait = isPortraitOrientation,
    )
    pendingWidth = orientedW
    pendingHeight = orientedH
  }

  val cleanServer = pendingTunnelServer.trim()
  val effectivePendingTransport =
    if (pendingProtocol == SessionProtocol.DIRECT_STREAM && pendingTransportMode == TransportMode.DIRECT_TCP) {
      TransportMode.P2P_FIRST
    } else {
      pendingTransportMode
    }
  val cleanHost = if (effectivePendingTransport == TransportMode.DIRECT_TCP) {
    pendingHost.trim()
  } else {
    pendingHost.trim().takeUnless {
      ConnectionProfile.isDirectTargetMirroringTunnelServer(it, cleanServer, profile.tunnelPort, profile.resolvedRelayServers())
    }.orEmpty()
  }
  val parsedPendingPort = pendingPortText.toIntOrNull()?.coerceIn(1, 65535) ?: profile.port
  val protocolChanged = pendingProtocol != profile.sessionProtocol
  val credentialsChanged =
    pendingProtocol == SessionProtocol.RDP &&
      (pendingUsername.trim() != profile.username ||
        pendingDomain.trim() != profile.domain ||
        pendingPassword != profile.password)
  val transportChanged =
    effectivePendingTransport != profile.transportMode ||
      (effectivePendingTransport != TransportMode.DIRECT_TCP && cleanServer != profile.tunnelServer) ||
      (effectivePendingTransport == TransportMode.DIRECT_TCP && (cleanHost != profile.host || parsedPendingPort != profile.port))
  val scaleChanged = pendingScalePercent != profile.resolvedUnifiedScale()
  val rdpEncodingChanged =
    pendingProtocol == SessionProtocol.RDP &&
      (pendingCodecMode != profile.codecMode ||
        pendingBitrateMbps != profile.targetBitrateMbps ||
        scaleChanged)
  val needReconnect = protocolChanged || credentialsChanged || transportChanged || rdpEncodingChanged
  val sessionSaveBlocker = profileSaveBlockerMessage(
    sessionProtocol = pendingProtocol,
    transportMode = pendingTransportMode,
    host = cleanHost,
    username = pendingUsername,
    password = pendingPassword,
    selectedRelayCount = pendingRelayPoolIds.size,
    hasLegacyFallbackRelay = sessionRelayPool.isEmpty() && cleanServer.isNotBlank(),
    tunnelToken = profile.tunnelToken,
  )
  val hasCredsIfRdp = sessionSaveBlocker == null
  val liveResolutionMismatch =
    pendingProtocol == SessionProtocol.DIRECT_STREAM &&
      pendingVirtualDisplay &&
      !editingPhysicalDisplay &&
      hasLiveStreamResolutionMismatch(
        sessionState = sessionState,
        targetWidth = pendingWidth,
        targetHeight = pendingHeight,
        isLinuxProportionalScale = profile.isLinuxHost &&
          com.ldq.rdp.model.normalizeLinuxScaleMode(pendingLinuxScaleMode) == com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL,
        scalePercent = pendingScalePercent,
      )
  val hasPendingChanges = hasDeferredControlPanelChanges(
    profile = profile,
    needReconnect = needReconnect,
    liveResolutionMismatch = liveResolutionMismatch,
    pendingFps = pendingFps,
    pendingBitrateMbps = pendingBitrateMbps,
    pendingAndroidResMode = pendingAndroidResMode,
    pendingWidth = pendingWidth,
    pendingHeight = pendingHeight,
    scaleChanged = scaleChanged,
    pendingVirtualDisplay = pendingVirtualDisplay,
    pendingPrivacyScreen = pendingPrivacyScreen,
    pendingAutoUnlockWindows = pendingAutoUnlockWindows,
    pendingUnlockPassword = pendingUnlockPassword,
    pendingCodecMode = pendingCodecMode,
    physicalDisplayOverrideChanged = physicalDisplayOverrideChanged,
    pendingVideoEncoder = pendingVideoEncoder,
    pendingPreferHevc = pendingPreferHevc,
    pendingLinuxScaleMode = pendingLinuxScaleMode,
  )

  val panelSurfaceColor = if (LocalLdqPalette.current.isLight) Color(0xF7FFFFFF) else Color(0xF5111116)

  CompositionLocalProvider(LocalTextInputFocusObserver provides textInputFocusObserver) {
    Surface(
      modifier = modifier
        .width(panelWidth)
        .heightIn(max = panelMaxHeight)
        .pointerInput(isInteractive) {
          if (isInteractive) {
            detectTapGestures {
              focusManager.clearFocus(force = true)
            }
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
          if (panelPage == ControlPanelPage.HOME) {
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
                  text = profile.name.ifBlank { "控制面板" },
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                  modifier = Modifier.weight(1f, fill = false),
                )
                if (micState == MicState.STREAMING) {
                  MinimalTag(text = "麦克风开启", textColor = StatusWarning)
                }
                if (stats.codecLabel != "--") {
                  MinimalTag(text = stats.codecLabel, textColor = TextSecondary)
                }
              }
              Text(
                text = resolveControlPanelStatusSubtitle(
                  modeHint = stats.transportLabel.ifBlank { profile.transportMode.shortLabel },
                  hasPendingChanges = hasPendingChanges,
                  needReconnect = needReconnect,
                  hasPhysicalMouse = hasPhysicalMouse,
                  usePointerCapture = profile.usePointerCapture,
                  viewOnly = viewOnly,
                ),
                style = MaterialTheme.typography.labelSmall,
                color = if (hasPendingChanges || viewOnly) StatusWarning else TextSecondary,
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
                  val targetPage = resolveControlPanelBackTarget(panelPage)
                  if (panelPage == ControlPanelPage.PORT_FORWARD_EDIT) {
                    editingPortForwardRule = null
                    focusManager.clearFocus(force = true)
                  }
                  panelPage = targetPage
                  expandResPicker = false
                  expandScalePicker = false
                  expandLinuxScaleModePicker = false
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
                text = resolveControlPanelPageTitle(panelPage, editingPortForwardRule),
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

        val activeInlineNotice = if (panelPage == ControlPanelPage.NETWORK) networkInlineNotice else null
        if (!activeInlineNotice.isNullOrBlank()) {
          Surface(
            modifier = Modifier
              .fillMaxWidth()
              .padding(horizontal = 12.dp)
              .padding(top = 8.dp),
            shape = RoundedCornerShape(10.dp),
            color = StatusWarning.copy(alpha = 0.14f),
            border = BorderStroke(1.dp, StatusWarning.copy(alpha = 0.55f)),
          ) {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 11.dp, vertical = 8.dp),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
              StatusDot(color = StatusWarning)
              Text(
                text = activeInlineNotice,
                style = MaterialTheme.typography.bodySmall,
                color = StatusWarning,
              )
            }
          }
        }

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
              ControlPanelPage.HOME -> {
                val tileHaptic = LocalHapticFeedback.current
                val tileDensity = LocalDensity.current
                var fullTileOrder by remember {
                  mutableStateOf(
                    mergeRemotePanelTileOrder(
                      loadRemotePanelTileOrder(panelContext),
                    ),
                  )
                }
                val visibleTiles = remember(fullTileOrder, isFloatingPopupMode) {
                  visibleRemotePanelTiles(fullTileOrder, isFloatingPopupMode)
                }
                val tileSpacing = 6.dp
                val tileSpacingPx = with(tileDensity) { tileSpacing.toPx() }
                val autoScrollEdgePx = with(tileDensity) { 36.dp.toPx() }
                val autoScrollMaxStepPx = with(tileDensity) { 10.dp.toPx() }
                val tileScrollState = rememberScrollState()

                var rowViewportWidthPx by remember { mutableFloatStateOf(0f) }
                var draggingTileKind by remember { mutableStateOf<RemotePanelTileKind?>(null) }
                var dragOffsetX by remember { mutableFloatStateOf(0f) }
                var dragPointerXInRow by remember { mutableFloatStateOf(0f) }
                var dragStartOrder by remember { mutableStateOf<List<RemotePanelTileKind>?>(null) }

                fun isPanelTileEnabled(kind: RemotePanelTileKind): Boolean = when (kind) {
                  RemotePanelTileKind.AUDIO -> !muteLocked
                  RemotePanelTileKind.KEYBOARD -> !viewOnly
                  else -> true
                }

                val latestFullTileOrder by rememberUpdatedState(fullTileOrder)
                val latestVisibleTiles by rememberUpdatedState(visibleTiles)
                val latestMuteLocked by rememberUpdatedState(muteLocked)
                val latestViewOnly by rememberUpdatedState(viewOnly)

                fun isLatestPanelTileEnabled(kind: RemotePanelTileKind): Boolean = when (kind) {
                  RemotePanelTileKind.AUDIO -> !latestMuteLocked
                  RemotePanelTileKind.KEYBOARD -> !latestViewOnly
                  else -> true
                }

                BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
                  val tileWidth = computePanelQuickTileWidthDp(
                    availableWidthDp = maxWidth.value,
                    tileCount = visibleTiles.size,
                    spacingDp = tileSpacing.value,
                    minTileWidthDp = 68f,
                  ).dp
                  val tileWidthPx = with(tileDensity) { tileWidth.toPx() }
                  val tileStepPx = tileWidthPx + tileSpacingPx

                  fun maybeSwapDraggedPanelTile() {
                    val movingKind = draggingTileKind ?: return
                    val curVisible = latestVisibleTiles
                    val curIdx = curVisible.indexOf(movingKind)
                    if (curIdx < 0 || curVisible.size <= 1) return
                    val targetIdx = computeDeviceTileSwapTargetIndex(
                      currentIndex = curIdx,
                      itemWidthPx = tileWidthPx,
                      itemSpacingPx = tileSpacingPx,
                      dragOffsetX = dragOffsetX,
                      itemCount = curVisible.size,
                    )
                    if (targetIdx != curIdx) {
                      val targetKind = curVisible[targetIdx]
                      fullTileOrder = reorderRemotePanelFullOrderByVisibleSwap(
                        latestFullTileOrder,
                        movingKind,
                        targetKind,
                      )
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
                          maybeSwapDraggedPanelTile()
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
                            val curVisible = latestVisibleTiles
                            if (curVisible.size <= 1) return@detectDragGesturesAfterLongPress
                            val hitIdx = hitTestDeviceTileIndex(
                              xInContentPx = startOffsetInBox.x + tileScrollState.value,
                              itemWidthPx = tileWidthPx,
                              itemSpacingPx = tileSpacingPx,
                              itemCount = curVisible.size,
                            )
                            val hitKind = curVisible.getOrNull(hitIdx) ?: return@detectDragGesturesAfterLongPress
                            if (!isLatestPanelTileEnabled(hitKind)) return@detectDragGesturesAfterLongPress
                            tileHaptic.performHapticFeedback(HapticFeedbackType.LongPress)
                            draggingTileKind = hitKind
                            dragOffsetX = 0f
                            dragPointerXInRow = startOffsetInBox.x
                            dragStartOrder = latestFullTileOrder
                          },
                          onDrag = { change, dragAmount ->
                            if (draggingTileKind == null) return@detectDragGesturesAfterLongPress
                            change.consume()
                            dragPointerXInRow = change.position.x
                            dragOffsetX += dragAmount.x
                            maybeSwapDraggedPanelTile()
                          },
                          onDragEnd = {
                            val startOrder = dragStartOrder
                            val endOrder = latestFullTileOrder
                            draggingTileKind = null
                            dragOffsetX = 0f
                            dragStartOrder = null
                            if (startOrder != null && endOrder != startOrder) {
                              saveRemotePanelTileOrder(panelContext, endOrder)
                            }
                          },
                          onDragCancel = {
                            val startOrder = dragStartOrder
                            draggingTileKind = null
                            dragOffsetX = 0f
                            dragStartOrder = null
                            if (startOrder != null) {
                              fullTileOrder = startOrder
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
                      visibleTiles.forEach { kind ->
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
                            RemotePanelTileKind.DISCONNECT -> PanelQuickTile(
                              label = "退出远控",
                              glyph = MinimalGlyph.POWER,
                              danger = true,
                              isDragging = isDraggingThis,
                              onClick = {
                                onDismissPanel()
                                onDisconnect()
                              },
                              modifier = tileModifier,
                            )
                            RemotePanelTileKind.AUDIO -> PanelQuickTile(
                              label = when {
                                muteLocked -> "强制播放"
                                isMuted -> "已静音"
                                else -> "声音开启"
                              },
                              glyph = if (isMuted && !muteLocked) MinimalGlyph.VOLUME_OFF else MinimalGlyph.VOLUME_ON,
                              active = !isMuted && !muteLocked,
                              enabled = isPanelTileEnabled(kind),
                              isDragging = isDraggingThis,
                              onClick = onToggleMute,
                              modifier = tileModifier,
                            )
                            RemotePanelTileKind.VIEW_ONLY -> PanelQuickTile(
                              label = "仅观看",
                              glyph = MinimalGlyph.EYE,
                              active = viewOnly,
                              isDragging = isDraggingThis,
                              onClick = onToggleViewOnly,
                              modifier = tileModifier,
                            )
                            RemotePanelTileKind.KEYBOARD -> PanelQuickTile(
                              label = if (softKeyboardActive || imeVisible) "收起键盘" else "屏幕键盘",
                              glyph = MinimalGlyph.KEYBOARD,
                              active = softKeyboardActive || imeVisible,
                              enabled = isPanelTileEnabled(kind),
                              isDragging = isDraggingThis,
                              onClick = {
                                val next = !(softKeyboardActive || imeVisible)
                                onDismissPanel()
                                onToggleSoftKeyboard(next)
                              },
                              modifier = tileModifier,
                            )
                            RemotePanelTileKind.FLOATING -> PanelQuickTile(
                              label = when {
                                isFloatingPopupMode -> "全屏显示"
                                hasOverlayPermission -> "悬浮小窗"
                                else -> "开启小窗"
                              },
                              glyph = MinimalGlyph.FLOATING_WINDOW,
                              active = isFloatingPopupMode,
                              isDragging = isDraggingThis,
                              onClick = {
                                if (isFloatingPopupMode || hasOverlayPermission) {
                                  onDismissPanel()
                                  onEnterOrExitFloating()
                                } else {
                                  onOpenOverlayGuide()
                                }
                              },
                              modifier = tileModifier,
                            )
                            RemotePanelTileKind.ROTATE -> PanelQuickTile(
                              label = "旋转屏幕",
                              iconRes = R.drawable.ic_rotate_screen,
                              active = isPortraitOrientation,
                              isDragging = isDraggingThis,
                              onClick = onToggleScreenOrientation,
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
                  if (profile.isMacOsHost) {
                    Column(
                      modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 10.dp, vertical = 10.dp),
                      verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        PanelActionChip(label = "Cmd 键", enabled = !viewOnly, onClick = onSendWinKey, modifier = Modifier.weight(1f))
                        PanelActionChip(label = "Cmd+Tab", enabled = !viewOnly, onClick = onSendMacCmdTab, modifier = Modifier.weight(1f))
                      }
                      Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        PanelActionChip(label = "聚焦搜索", enabled = !viewOnly, onClick = onSendMacSpotlight, modifier = Modifier.weight(1f))
                        PanelActionChip(label = "同步剪贴板", onClick = onSyncClipboard, modifier = Modifier.weight(1f))
                      }
                    }
                  } else {
                    Row(
                      modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 10.dp, vertical = 10.dp),
                      horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      when {
                        profile.isAndroidHost -> {
                          PanelActionChip(
                            label = "返回",
                            enabled = !viewOnly,
                            onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_BACK) },
                            modifier = Modifier.weight(0.9f),
                          )
                          PanelActionChip(
                            label = "主页",
                            enabled = !viewOnly,
                            onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_HOME) },
                            modifier = Modifier.weight(0.9f),
                          )
                          PanelActionChip(
                            label = "多任务",
                            enabled = !viewOnly,
                            onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_RECENTS) },
                            modifier = Modifier.weight(1.0f),
                          )
                          PanelActionChip(
                            label = "锁屏",
                            enabled = !viewOnly,
                            onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN) },
                            modifier = Modifier.weight(0.9f),
                          )
                          PanelActionChip(
                            label = "剪贴板",
                            onClick = onSyncClipboard,
                            modifier = Modifier.weight(1.0f),
                          )
                        }
                        profile.isLinuxHost -> {
                          PanelActionChip(label = "Super 键", enabled = !viewOnly, onClick = onSendWinKey, modifier = Modifier.weight(0.9f))
                          PanelActionChip(label = "Ctrl+Alt+Del", enabled = !viewOnly, onClick = onSendCtrlAltDel, modifier = Modifier.weight(1.25f))
                          PanelActionChip(label = "同步剪贴板", onClick = onSyncClipboard, modifier = Modifier.weight(1.05f))
                        }
                        else -> {
                          PanelActionChip(label = "Win 键", enabled = !viewOnly, onClick = onSendWinKey, modifier = Modifier.weight(0.9f))
                          PanelActionChip(label = "Ctrl+Alt+Del", enabled = !viewOnly, onClick = onSendCtrlAltDel, modifier = Modifier.weight(1.25f))
                          PanelActionChip(label = "同步剪贴板", onClick = onSyncClipboard, modifier = Modifier.weight(1.05f))
                        }
                      }
                    }
                  }
                }

                if (profile.isAndroidHost) {
                  Surface(
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    color = SurfaceSubtle,
                    border = BorderStroke(1.dp, HairlineBorder),
                  ) {
                    Column(
                      modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                      verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                      MinimalSwitchRow(
                        title = "保持被控端解锁",
                        subtitle = "防止被控端自动熄屏锁定",
                        checked = androidKeepUnlocked,
                        onCheckedChange = onToggleAndroidKeepUnlocked,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "降低被控端亮度",
                        subtitle = "将被控端的屏幕显示亮度调到最低",
                        checked = androidDimScreen,
                        onCheckedChange = onToggleAndroidDimScreen,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "底部导航按钮",
                        subtitle = "在画面底部显示安卓导航按钮",
                        checked = androidBottomNavEnabled,
                        onCheckedChange = { enabled ->
                          androidBottomNavEnabled = enabled
                          panelPrefs.edit().putBoolean("android_host_bottom_nav_enabled", enabled).apply()
                          onAndroidNavPrefsChanged()
                        },
                      )
                    }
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
                      onClick = { panelPage = ControlPanelPage.DISPLAY },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "键鼠与触控",
                      leadingGlyph = MinimalGlyph.NAV_INPUT,
                      onClick = { panelPage = ControlPanelPage.INPUT },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "安全与隐私",
                      leadingGlyph = MinimalGlyph.NAV_SECURITY,
                      onClick = { panelPage = ControlPanelPage.SECURITY },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "网络与线路",
                      leadingGlyph = MinimalGlyph.NAV_NETWORK,
                      onClick = { panelPage = ControlPanelPage.NETWORK },
                    )
                    if (profile.transportMode != TransportMode.DIRECT_TCP) {
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      PanelNavRow(
                        title = "文件传输",
                        leadingGlyph = MinimalGlyph.NAV_FILES,
                        onClick = {
                          onDismissPanel()
                          onOpenFileTransfer()
                        },
                      )
                    }
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "P2P 设置",
                      leadingGlyph = MinimalGlyph.NAV_P2P,
                      onClick = { panelPage = ControlPanelPage.P2P },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "声音设置",
                      leadingGlyph = MinimalGlyph.NAV_AUDIO,
                      onClick = { panelPage = ControlPanelPage.AUDIO },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    PanelNavRow(
                      title = "更多设置",
                      leadingGlyph = MinimalGlyph.NAV_MORE,
                      onClick = { panelPage = ControlPanelPage.MORE },
                    )
                  }
                }
              }

              ControlPanelPage.DISPLAY -> {
                if (pendingProtocol == SessionProtocol.DIRECT_STREAM && !profile.isAndroidHost) {
                  Surface(
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    color = SurfaceSubtle,
                    border = BorderStroke(1.dp, HairlineBorder),
                  ) {
                    Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                      MinimalSwitchRow(
                        title = "虚拟屏模式",
                        subtitle = when {
                          profile.isMacOsHost -> "通过 macOS 原生虚拟显示器创建 HiDPI 虚拟桌面"
                          profile.isLinuxHost -> "通过 Mutter RecordVirtual / XRandR 动态调整 Linux 分辨率以匹配本机"
                          else -> "创建虚拟屏以 1:1 匹配本机分辨率"
                        },
                        checked = pendingVirtualDisplay,
                        onCheckedChange = { pendingVirtualDisplay = it },
                      )
                    }
                  }
                }
                if (pendingProtocol == SessionProtocol.DIRECT_STREAM &&
                  !profile.isAndroidHost &&
                  displayList.displays.isNotEmpty()
                ) {
                  PanelSectionCard(title = "显示器") {
                    FlowRow(
                      modifier = Modifier.fillMaxWidth(),
                      horizontalArrangement = Arrangement.spacedBy(6.dp),
                      verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                      displayList.displays.forEach { disp ->
                        val selected = disp.id == activeHostDisplay?.id
                        val tag = buildString {
                          append(disp.name)
                          if (disp.isPrimary) append(" (主)")
                          if (disp.width > 0 && disp.height > 0) {
                            append(" · ${disp.width}×${disp.height}")
                          }
                        }
                        MinimalChip(
                          label = tag,
                          selected = selected,
                          onClick = {
                            if (!selected) {
                              expandResPicker = false
                              expandScalePicker = false
                              onSelectDisplay(disp.id)
                            }
                          },
                        )
                      }
                    }
                    if (displayList.displays.size > 1) {
                      Text(
                        text = "将远控画面切换到指定显示器，不同显示器的分辨率及缩放设置相互独立",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                    }
                  }
                }
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(12.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 2.dp)) {
                    if (profile.isAndroidHost) {
                      val connectedRes = sessionState as? RdpSessionState.Connected
                      val effScreenW = connectedRes?.captureWidth?.takeIf { it > 0 } ?: profile.hostScreenWidth
                      val effScreenH = connectedRes?.captureHeight?.takeIf { it > 0 } ?: profile.hostScreenHeight
                      val androidOptions = remember(effScreenW, effScreenH) {
                        AndroidResolutionPolicy.buildOptions(
                          hostScreenWidth = effScreenW,
                          hostScreenHeight = effScreenH,
                          forHostDevice = false,
                        )
                      }
                      val effectiveAndroidMode = remember(pendingAndroidResMode, effScreenW, effScreenH) {
                        AndroidResolutionPolicy.resolveEffectiveOptionMode(
                          storedMode = pendingAndroidResMode,
                          hostScreenWidth = effScreenW,
                          hostScreenHeight = effScreenH,
                        )
                      }
                      val modeLabel = AndroidResolutionPolicy.formatSummaryLabel(
                        mode = effectiveAndroidMode,
                        hostScreenWidth = effScreenW,
                        hostScreenHeight = effScreenH,
                        liveStreamWidth = connectedRes?.width ?: 0,
                        liveStreamHeight = connectedRes?.height ?: 0,
                      )
                      PanelNavRow(
                        title = "分辨率",
                        value = modeLabel,
                        expanded = expandResPicker,
                        onClick = {
                          expandResPicker = !expandResPicker
                          if (expandResPicker) {
                            expandScalePicker = false
                            expandLinuxScaleModePicker = false
                          }
                        },
                      )
                      if (expandResPicker) {
                        FlowRow(
                          modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          androidOptions.forEach { opt ->
                            MinimalChip(
                              label = opt.label,
                              selected = effectiveAndroidMode == opt.mode,
                              onClick = {
                                pendingAndroidResMode = opt.mode
                                pendingWidth = opt.width
                                pendingHeight = opt.height
                                expandResPicker = false
                              },
                            )
                          }
                        }
                      }
                    } else if (editingPhysicalDisplay && activeHostDisplay != null) {
                      val natW = activeHostDisplay.nativeWidth.takeIf { it > 0 } ?: activeHostDisplay.width
                      val natH = activeHostDisplay.nativeHeight.takeIf { it > 0 } ?: activeHostDisplay.height
                      val natScale = activeHostDisplay.nativeScalePercent.takeIf { it > 0 } ?: activeHostDisplay.scalePercent
                      val resValueText = if (pendingPhysWidth <= 0 || pendingPhysHeight <= 0) {
                        if (natW > 0 && natH > 0) "默认 (${natW}×$natH)" else "默认 (物理屏原生)"
                      } else {
                        "${pendingPhysWidth}×$pendingPhysHeight"
                      }
                      PanelNavRow(
                        title = "分辨率",
                        value = resValueText,
                        expanded = expandResPicker,
                        onClick = {
                          expandResPicker = !expandResPicker
                          if (expandResPicker) {
                            expandScalePicker = false
                            expandLinuxScaleModePicker = false
                          }
                        },
                      )
                      if (expandResPicker) {
                        FlowRow(
                          modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          MinimalChip(
                            label = if (natW > 0 && natH > 0) "默认 (${natW}×$natH)" else "默认",
                            selected = pendingPhysWidth <= 0 || pendingPhysHeight <= 0,
                            onClick = {
                              pendingPhysWidth = 0
                              pendingPhysHeight = 0
                              expandResPicker = false
                            },
                          )
                          val physModes = activeHostDisplay.modes.ifEmpty {
                            resolutionPresets.map {
                              com.ldq.rdp.rdp.DirectStreamProtocol.DisplayModeOption(it.width, it.height)
                            }
                          }
                          physModes.forEach { mode ->
                            MinimalChip(
                              label = "${mode.width}×${mode.height}",
                              selected = pendingPhysWidth == mode.width && pendingPhysHeight == mode.height,
                              onClick = {
                                pendingPhysWidth = mode.width
                                pendingPhysHeight = mode.height
                                expandResPicker = false
                              },
                            )
                          }
                        }
                      }
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      PanelNavRow(
                        title = "显示缩放",
                        value = if (pendingPhysScalePercent <= 0) "默认 ($natScale%)" else "$pendingPhysScalePercent%",
                        expanded = expandScalePicker,
                        onClick = {
                          expandScalePicker = !expandScalePicker
                          if (expandScalePicker) expandResPicker = false
                        },
                      )
                      if (expandScalePicker) {
                        FlowRow(
                          modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          ConnectionProfile.UNIFIED_SCALE_PRESETS.forEach { preset ->
                            MinimalChip(
                              label = if (preset == 0) "默认 ($natScale%)" else "$preset%",
                              selected = pendingPhysScalePercent == preset,
                              onClick = {
                                pendingPhysScalePercent = preset
                                expandScalePicker = false
                              },
                            )
                          }
                        }
                      }
                    } else {
                      val connectedRes = (sessionState as? RdpSessionState.Connected)?.takeIf { liveResolutionMismatch }
                      PanelNavRow(
                        title = "分辨率",
                        value = if (connectedRes != null) {
                          "${pendingWidth}×$pendingHeight (当前 ${connectedRes.width}×${connectedRes.height})"
                        } else {
                          "${pendingWidth}×$pendingHeight"
                        },
                        expanded = expandResPicker,
                        onClick = {
                          expandResPicker = !expandResPicker
                          if (expandResPicker) {
                            expandScalePicker = false
                            expandLinuxScaleModePicker = false
                          }
                        },
                      )
                      if (expandResPicker) {
                        FlowRow(
                          modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          resolutionPresets.forEach { preset ->
                            MinimalChip(
                              label = preset.chipLabel,
                              selected = pendingWidth == preset.width && pendingHeight == preset.height,
                              onClick = {
                                pendingWidth = preset.width
                                pendingHeight = preset.height
                                expandResPicker = false
                              },
                            )
                          }
                        }
                      }
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      PanelNavRow(
                        title = "显示缩放",
                        value = if (pendingScalePercent <= 0) "默认 (100%)" else "$pendingScalePercent%",
                        expanded = expandScalePicker,
                        onClick = {
                          expandScalePicker = !expandScalePicker
                          if (expandScalePicker) {
                            expandResPicker = false
                            expandLinuxScaleModePicker = false
                          }
                        },
                      )
                      if (expandScalePicker) {
                        FlowRow(
                          modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          ConnectionProfile.UNIFIED_SCALE_PRESETS.forEach { preset ->
                            MinimalChip(
                              label = if (preset == 0) "默认" else "$preset%",
                              selected = pendingScalePercent == preset,
                              onClick = {
                                pendingScalePercent = preset
                                expandScalePicker = false
                              },
                            )
                          }
                        }
                      }
                      if (profile.isLinuxHost && pendingVirtualDisplay) {
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        PanelNavRow(
                          title = "缩放模式",
                          value = com.ldq.rdp.model.linuxScaleModeLabel(pendingLinuxScaleMode),
                          expanded = expandLinuxScaleModePicker,
                          onClick = {
                            expandLinuxScaleModePicker = !expandLinuxScaleModePicker
                            if (expandLinuxScaleModePicker) {
                              expandResPicker = false
                              expandScalePicker = false
                            }
                          },
                        )
                        if (expandLinuxScaleModePicker) {
                          Column(
                            modifier = Modifier.fillMaxWidth().padding(bottom = 10.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                          ) {
                            FlowRow(
                              modifier = Modifier.fillMaxWidth(),
                              horizontalArrangement = Arrangement.spacedBy(6.dp),
                              verticalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                              listOf(
                                com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL to "等比放大",
                                com.ldq.rdp.model.LINUX_SCALE_MODE_FRACTIONAL to "分数缩放",
                              ).forEach { (modeVal, modeLabel) ->
                                MinimalChip(
                                  label = modeLabel,
                                  selected = pendingLinuxScaleMode == modeVal,
                                  onClick = {
                                    pendingLinuxScaleMode = modeVal
                                  },
                                )
                              }
                            }
                            Text(
                              text = com.ldq.rdp.model.linuxScaleModeSubtitle(pendingLinuxScaleMode),
                              style = MaterialTheme.typography.bodySmall,
                              color = TextMuted,
                            )
                          }
                        }
                      }
                    }
                  }
                }

                PanelSectionCard(title = if (pendingProtocol == SessionProtocol.DIRECT_STREAM) "帧率与码率" else "编码与码率") {
                  if (pendingProtocol == SessionProtocol.DIRECT_STREAM) {
                    val fpsIdx = ConnectionProfile.FPS_PRESETS.indexOf(pendingFps).coerceAtLeast(0)
                    SegmentedControl(
                      options = ConnectionProfile.FPS_PRESETS.map { "${it}fps" },
                      selectedIndex = fpsIdx,
                      onSelect = { idx -> pendingFps = ConnectionProfile.FPS_PRESETS[idx] },
                      modifier = Modifier.fillMaxWidth(),
                    )
                  } else {
                    val codecIdx = CodecMode.entries.indexOf(pendingCodecMode).coerceAtLeast(0)
                    SegmentedControl(
                      options = CodecMode.entries.map { it.shortLabel },
                      selectedIndex = codecIdx,
                      onSelect = { idx -> pendingCodecMode = CodecMode.entries[idx] },
                      modifier = Modifier.fillMaxWidth(),
                    )
                  }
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
                        text = if (pendingBitrateMbps <= 0) "自动" else "$pendingBitrateMbps Mbps",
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
                      ConnectionProfile.BITRATE_PRESETS_MBPS.forEach { mbps ->
                        MinimalChip(
                          label = if (mbps == 0) "自动" else "${mbps}M",
                          selected = pendingBitrateMbps == mbps,
                          onClick = { pendingBitrateMbps = mbps },
                        )
                      }
                    }
                    MinimalSlider(
                      value = ConnectionProfile.bitrateMbpsToSliderProgress(pendingBitrateMbps),
                      onValueChange = { pendingBitrateMbps = ConnectionProfile.sliderProgressToBitrateMbps(it) },
                      valueRange = 0f..1f,
                    )
                  }
                  if (pendingProtocol != SessionProtocol.DIRECT_STREAM) {
                    Text(
                      text = "分辨率支持在线切换；调整缩放、编码或码率将自动重连 RDP",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                  }
                }

                if (pendingProtocol == SessionProtocol.DIRECT_STREAM) {
                  PanelSectionCard(title = "串流编码设置") {
                    Text(
                      text = "编码格式",
                      style = MaterialTheme.typography.bodySmall,
                      color = TextPrimary,
                    )
                    SegmentedControl(
                      options = listOf("HEVC 优先", "H.264"),
                      selectedIndex = if (pendingPreferHevc) 0 else 1,
                      onSelect = { idx -> pendingPreferHevc = (idx == 0) },
                      modifier = Modifier.fillMaxWidth(),
                    )
                    if (profile.supportsHostVideoEncoderSelection) {
                      val effectiveCaps = if (encoderList.caps.detected) encoderList.caps else profile.hostVideoEncoders
                      val (encOptions, effSelectedEnc) = remember(effectiveCaps, pendingVideoEncoder) {
                        buildVideoEncoderOptions(effectiveCaps, pendingVideoEncoder)
                      }
                      LaunchedEffect(effSelectedEnc) {
                        if (effSelectedEnc != pendingVideoEncoder) {
                          pendingVideoEncoder = effSelectedEnc
                        }
                      }
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      Text(
                        text = "编码设备",
                        style = MaterialTheme.typography.bodySmall,
                        color = TextPrimary,
                      )
                      FlowRow(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                      ) {
                        encOptions.forEach { opt ->
                          MinimalChip(
                            label = opt.label,
                            selected = effSelectedEnc == opt.id && opt.enabled,
                            enabled = opt.enabled,
                            onClick = { pendingVideoEncoder = opt.id },
                          )
                        }
                      }
                      Text(
                        text = resolveVideoEncoderSubtitle(
                          caps = effectiveCaps,
                          selectedEncoder = effSelectedEnc,
                          activeEncoderName = encoderList.activeEncoderName,
                          activeCodec = encoderList.activeCodec,
                        ),
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                    }
                  }
                }
              }

              ControlPanelPage.INPUT -> {
                PanelSectionCard(title = "触控") {
                  if (profile.isAndroidHost) {
                    SegmentedControl(
                      options = listOf("原生触控", "触控板"),
                      selectedIndex = if (profile.touchInputMode == TouchInputMode.DIRECT_TOUCH) 0 else 1,
                      onSelect = { idx ->
                        val mode = if (idx == 0) TouchInputMode.DIRECT_TOUCH else TouchInputMode.FULLSCREEN_TOUCHPAD
                        pendingTouchInputMode = mode
                        onApplySettings(profile.copy(touchInputMode = mode), false)
                      },
                      modifier = Modifier.fillMaxWidth(),
                    )
                    if (profile.touchInputMode == TouchInputMode.DIRECT_TOUCH) {
                      Text(
                        text = "手指与手写笔直接操作被控端屏幕，支持实时跟手拖动、长按与双指缩放；外接鼠标自动浮现光标",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "画布边缘手势辅助",
                        subtitle = "画布左/右边缘内滑返回、顶边下滑打开通知栏、底边上滑回桌面",
                        checked = androidEdgeGesturesEnabled,
                        onCheckedChange = { enabled ->
                          androidEdgeGesturesEnabled = enabled
                          panelPrefs.edit().putBoolean("android_host_edge_gestures_enabled", enabled).apply()
                          onAndroidNavPrefsChanged()
                        },
                      )
                    } else {
                      PanelNavRow(
                        title = "操作指南",
                        value = "查看单/双/三/四指手势",
                        onClick = onOpenTouchpadGestureGuide,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "自然滚动",
                        subtitle = "双指滑动方向与内容滚动方向一致",
                        checked = profile.naturalScroll,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(naturalScroll = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "指针加速",
                        subtitle = "慢滑精准微调，快滑轻松跨屏",
                        checked = profile.pointerAcceleration,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(pointerAcceleration = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "显示鼠标按键",
                        subtitle = if (profile.showTouchpadMouseButtons) {
                          "底部显示左/右键 · 按住可搭配触控板滑动 · 静止长按拖动位置"
                        } else {
                          "开启后在屏幕底部显示悬浮鼠标左键与右键"
                        },
                        checked = profile.showTouchpadMouseButtons,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(showTouchpadMouseButtons = enabled), false)
                        },
                      )
                    }
                  } else {
                    val directTouchLabel = if (profile.supportsWindowsNativeTouch) "原生触屏" else "触屏直点"
                    SegmentedControl(
                      options = listOf("全屏触控板", directTouchLabel),
                      selectedIndex = if (profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) 0 else 1,
                      onSelect = { idx ->
                        val mode = if (idx == 0) TouchInputMode.FULLSCREEN_TOUCHPAD else TouchInputMode.DIRECT_TOUCH
                        pendingTouchInputMode = mode
                        onApplySettings(profile.copy(touchInputMode = mode), false)
                      },
                      modifier = Modifier.fillMaxWidth(),
                    )
                    if (profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) {
                      PanelNavRow(
                        title = "操作指南",
                        value = "查看单/双/三/四指手势",
                        onClick = onOpenTouchpadGestureGuide,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "自然滚动",
                        subtitle = "双指滑动方向与内容滚动方向一致",
                        checked = profile.naturalScroll,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(naturalScroll = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "三指拖移",
                        subtitle = "三指滑动直接按住左键拖拽窗口或框选，多任务手势由四指触发",
                        checked = profile.threeFingerDrag,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(threeFingerDrag = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "指针加速",
                        subtitle = "慢滑精准微调，快滑轻松跨屏",
                        checked = profile.pointerAcceleration,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(pointerAcceleration = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "显示鼠标按键",
                        subtitle = if (profile.showTouchpadMouseButtons) {
                          "底部显示左/右键 · 按住可搭配触控板滑动 · 静止长按拖动位置"
                        } else {
                          "开启后在屏幕底部显示悬浮鼠标左键与右键"
                        },
                        checked = profile.showTouchpadMouseButtons,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(showTouchpadMouseButtons = enabled), false)
                        },
                      )
                    } else if (profile.supportsWindowsNativeTouch) {
                      Text(
                        text = "Windows 原生触屏：支持多种触控手势操作",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      PanelNavRow(
                        title = "操作指南",
                        value = "查看单/双/三/四指手势",
                        onClick = onOpenTouchpadGestureGuide,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "增强手势",
                        subtitle = "开启双指滚轮/右键与三四指手势，关闭后仅透传给 Windows 多点触控",
                        checked = profile.windowsNativeTouchGestures,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(windowsNativeTouchGestures = enabled), false)
                        },
                      )
                      if (profile.windowsNativeTouchGestures) {
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        MinimalSwitchRow(
                          title = "自然滚动",
                          subtitle = "双指平行滑动方向与内容滚动方向一致",
                          checked = profile.naturalScroll,
                          onCheckedChange = { enabled ->
                            onApplySettings(profile.copy(naturalScroll = enabled), false)
                          },
                        )
                      }
                    } else {
                      Text(
                        text = "点击画面即左键绝对定位",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                    }
                  }
                  if (profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) {
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    ControlPanelSensitivitySliderRow(
                      title = "触控板指针灵敏度",
                      value = pendingMouseSensitivity,
                      onValueChange = { pendingMouseSensitivity = it },
                      onValueChangeFinished = {
                        if (pendingMouseSensitivity != profile.mouseSensitivity.coerceIn(0.2f, 2.5f)) {
                          onApplySettings(profile.copy(mouseSensitivity = pendingMouseSensitivity), false)
                        }
                      },
                    )
                  }
                }

                if (!profile.isAndroidHost && !isFloatingPopupMode) {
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
                      !profile.interceptSystemKeys -> when {
                        profile.isAndroidHost -> "仅发送普通按键，系统快捷键交由本机系统处理"
                        profile.isMacOsHost -> "仅发送普通按键，Cmd / 系统快捷键交由本机系统处理"
                        profile.isLinuxHost -> "仅发送普通按键，Super / Alt+Tab 交由本机系统处理"
                        else -> "仅发送普通按键，Win / Alt+Tab 交由本机系统处理"
                      }
                      !a11yEnabled -> when {
                        profile.isAndroidHost -> "已开启，需启用无障碍服务以接管外接键盘系统快捷键"
                        profile.isMacOsHost -> "已开启，需启用无障碍服务以接管 Cmd / 系统快捷键"
                        profile.isLinuxHost -> "已开启，需启用无障碍服务以接管 Super / Alt+Tab"
                        else -> "已开启，需启用无障碍服务以接管 Win / Alt+Tab"
                      }
                      a11yBypassed || multiControlEnabled -> "已开启，待无障碍服务恢复接管"
                      profile.isAndroidHost -> "远控焦点下接管外接键盘系统快捷键（如 Esc 返回、Win 回桌面）"
                      profile.isMacOsHost -> "远控焦点下接管 Cmd / Option+Tab 组合键"
                      profile.isLinuxHost -> "远控焦点下接管 Super / Alt+Tab 组合键"
                      else -> "远控焦点下接管 Win / Alt+Tab 组合键"
                    },
                    checked = profile.interceptSystemKeys,
                    onCheckedChange = { enabled ->
                      onApplySettings(profile.copy(interceptSystemKeys = enabled), false)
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
                  PeripheralGroupHeader(
                    label = "鼠标 / 触控板",
                    devices = connectedPeripherals.mice,
                    emptyText = "未检测到有线或蓝牙鼠标 / 触控板",
                  )
                  if (!profile.isAndroidHost) {
                    MinimalSwitchRow(
                      title = "沉浸式鼠标",
                      subtitle = "锁定光标，防止滑至屏幕边缘误触系统手势",
                      checked = profile.usePointerCapture,
                      onCheckedChange = { enabled ->
                        onApplySettings(profile.copy(usePointerCapture = enabled), false)
                      },
                    )
                    ControlPanelSensitivitySliderRow(
                      title = "物理鼠标指针灵敏度",
                      value = pendingPhysicalMouseSensitivity,
                      enabled = profile.usePointerCapture,
                      onValueChange = { pendingPhysicalMouseSensitivity = it },
                      onValueChangeFinished = {
                        if (pendingPhysicalMouseSensitivity != profile.physicalMouseSensitivity.coerceIn(0.2f, 2.5f)) {
                          onApplySettings(
                            profile.copy(physicalMouseSensitivity = pendingPhysicalMouseSensitivity),
                            false,
                          )
                        }
                      },
                    )
                    if (!profile.usePointerCapture) {
                      Text(
                        text = "当前为标准鼠标绝对定位，开启「沉浸式鼠标」后可调节物理鼠标灵敏度",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                    }
                  } else {
                    Text(
                      text = "检测到外接鼠标时自动显示远程指针并使用绝对点击定位；手指触摸自动隐藏指针",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                  }
                }

                if (profile.interceptSystemKeys && (!a11yEnabled || a11yBypassed || multiControlEnabled)) {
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
                          when {
                            profile.isMacOsHost -> "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Cmd / 系统快捷键。"
                            profile.isLinuxHost -> "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Super / Alt+Tab。"
                            else -> "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Win / Alt+Tab。"
                          }
                        } else {
                          when {
                            profile.isMacOsHost -> "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Cmd / 系统快捷键。"
                            profile.isLinuxHost -> "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Super / Alt+Tab。"
                            else -> "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Win / Alt+Tab。"
                          }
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

                if (profile.supportsWindowsNativeStylus) {
                  PanelSectionCard(title = "手写笔") {
                    MinimalSwitchRow(
                      title = "Windows 手写笔",
                      subtitle = "自动识别安卓手写笔，支持悬停、压感、倾角与防误触",
                      checked = profile.windowsNativeStylus,
                      onCheckedChange = { enabled ->
                        onApplySettings(profile.copy(windowsNativeStylus = enabled), false)
                      },
                    )
                    if (profile.windowsNativeStylus) {
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "侧键橡皮擦",
                        subtitle = if (profile.stylusSideButtonAsEraser) {
                          "按住手写笔侧键切换为橡皮擦"
                        } else {
                          "关闭时保持原本侧键功能"
                        },
                        checked = profile.stylusSideButtonAsEraser,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(stylusSideButtonAsEraser = enabled), false)
                        },
                      )
                      Text(
                        text = "提示：若按下侧键被安卓功能拦截可以关闭安卓内的侧键功能",
                        style = MaterialTheme.typography.labelSmall,
                        color = TextMuted,
                      )
                    }
                  }
                }
              }

              ControlPanelPage.SECURITY -> {
                PanelSectionCard(title = "隐私与锁屏") {
                  MinimalSwitchRow(
                    title = "连接前验证",
                    subtitle = "新建连接（远控、终端、双向文件传输、独立端口映射）前验证指纹或锁屏密码",
                    checked = profile.requireAuthBeforeConnect,
                    onCheckedChange = { targetEnabled ->
                      if (targetEnabled != profile.requireAuthBeforeConnect) {
                        val deviceLabel = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } }
                        DeviceConnectAuthGate.toggleRequireAuthWithPrompt(
                          context = panelContext,
                          targetEnabled = targetEnabled,
                          deviceLabel = deviceLabel,
                        ) { nextEnabled ->
                          onApplySettings(profile.copy(requireAuthBeforeConnect = nextEnabled), false)
                        }
                      }
                    },
                  )
                  HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                  if (profile.isAndroidHost) {
                    Text(
                      text = "Android 被控端的远程操控开关与指点模式权限由被控端设备在「本机被控服务」页面统一配置；您仍可通过快捷面板的「仅观看」暂停发送触控输入。",
                      style = MaterialTheme.typography.bodySmall,
                      color = TextMuted,
                    )
                  } else if (pendingProtocol == SessionProtocol.DIRECT_STREAM) {
                    MinimalSwitchRow(
                      title = "隐私屏模式",
                      subtitle = when {
                        profile.isMacOsHost -> "连接时黑色遮罩覆盖 Mac 物理屏幕并锁住光标，断开自动恢复"
                        profile.isLinuxHost -> "Linux 隐私屏将在后续版本支持"
                        else -> "连接时熄灭电脑物理显示器，断开自动恢复"
                      },
                      checked = pendingPrivacyScreen && pendingVirtualDisplay,
                      enabled = pendingVirtualDisplay,
                      onCheckedChange = { pendingPrivacyScreen = it },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    MinimalSwitchRow(
                      title = "断开连接后自动锁屏",
                      subtitle = when {
                        profile.isMacOsHost -> "退出远控后恢复屏幕并锁定 Mac"
                        profile.isLinuxHost -> "退出远控后恢复屏幕并锁定 Linux 会话"
                        else -> "退出远控后恢复屏幕并锁定 Windows"
                      },
                      checked = profile.lockOnDisconnect,
                      onCheckedChange = { enabled ->
                        pendingLockOnDisconnect = enabled
                        onApplySettings(profile.copy(lockOnDisconnect = enabled), false)
                      },
                    )
                    HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                    MinimalSwitchRow(
                      title = when {
                        profile.isMacOsHost -> "自动解锁 Mac"
                        profile.isLinuxHost -> "自动解锁 Linux"
                        else -> "自动解锁 Windows"
                      },
                      subtitle = when {
                        profile.isMacOsHost -> "锁屏或未登录时自动注入下方的 Mac 密码"
                        profile.isLinuxHost -> "Linux 自动解锁将在后续版本支持"
                        else -> "锁屏时自动注入下方的锁屏 PIN / 密码"
                      },
                      checked = pendingAutoUnlockWindows,
                      onCheckedChange = { pendingAutoUnlockWindows = it },
                    )
                    if (pendingAutoUnlockWindows) {
                      MinimalCompactTextField(
                        value = pendingUnlockPassword,
                        onValueChange = { pendingUnlockPassword = it },
                        label = when {
                          profile.isMacOsHost -> "Mac 登录 / 锁屏密码"
                          profile.isLinuxHost -> "Linux 登录 / 锁屏密码"
                          else -> "Windows 锁屏 PIN / 解锁密码"
                        },
                        placeholder = when {
                          profile.isMacOsHost -> "输入 Mac 登录或锁屏密码"
                          profile.isLinuxHost -> "输入 Linux 登录或锁屏密码"
                          else -> "输入锁屏 PIN 或密码"
                        },
                        supportingText = if (pendingUnlockPassword.isBlank()) {
                          "未填写解锁 PIN / 密码，锁屏时需手动解锁"
                        } else {
                          "本地加密存储，通过加密隧道认证"
                        },
                        visualTransformation = PasswordVisualTransformation(),
                        modifier = Modifier.fillMaxWidth(),
                      )
                    }
                  } else {
                    Text(
                      text = "当前为传统 RDP 模式，隐私屏与自动锁屏仅串流模式可用",
                      style = MaterialTheme.typography.labelSmall,
                      color = TextMuted,
                    )
                    if (!profile.isStreamOnlyHost) {
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        MinimalCompactTextField(
                          value = pendingUsername,
                          onValueChange = { pendingUsername = it },
                          label = "Windows 用户名",
                          modifier = Modifier.weight(1.15f),
                        )
                        MinimalCompactTextField(
                          value = pendingDomain,
                          onValueChange = { pendingDomain = it },
                          label = "域（可选）",
                          modifier = Modifier.weight(0.85f),
                        )
                      }
                      MinimalCompactTextField(
                        value = pendingPassword,
                        onValueChange = { pendingPassword = it },
                        label = "Windows RDP 登录密码",
                        visualTransformation = PasswordVisualTransformation(),
                        modifier = Modifier.fillMaxWidth(),
                      )
                      if (pendingUsername.isBlank() || pendingPassword.isBlank()) {
                        Text(
                          text = "切换为 RDP 模式前请先填写用户名和登录密码",
                          style = MaterialTheme.typography.bodySmall,
                          color = StatusWarning,
                        )
                      }
                    }
                  }
                }
              }

              ControlPanelPage.NETWORK -> {
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                  val quickSwitch = resolveQuickTransportSwitch(profile, stats)
                  PanelActionChip(
                    label = quickSwitch.label,
                    onClick = {
                      if (onSwitchTransportMode(quickSwitch.targetMode)) {
                        networkInlineNotice = null
                        onDismissPanel()
                      } else {
                        networkInlineNotice = TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER
                      }
                    },
                    modifier = Modifier.weight(1f),
                  )
                  PanelActionChip(
                    label = "重新连接",
                    onClick = {
                      onDismissPanel()
                      onReconnect()
                    },
                    modifier = Modifier.weight(1f),
                  )
                }

                StatsDetailGrid(
                  stats = stats,
                  sessionState = sessionState,
                  elapsedSeconds = elapsedSeconds,
                  networkLabel = networkLabel,
                  columns = 2,
                )

                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(12.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp)) {
                    PanelNavRow(
                      title = "协议与通道参数",
                      value = "${pendingProtocol.shortLabel} · ${pendingTransportMode.shortLabel}",
                      expanded = expandProtocolConfig,
                      onClick = { expandProtocolConfig = !expandProtocolConfig },
                    )
                    if (expandProtocolConfig) {
                      Column(
                        modifier = Modifier.padding(top = 4.dp, bottom = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                      ) {
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        if (!profile.isStreamOnlyHost) {
                          SegmentedControl(
                            options = SessionProtocol.entries.map { it.shortLabel },
                            selectedIndex = SessionProtocol.entries.indexOf(pendingProtocol).coerceAtLeast(0),
                            onSelect = { idx ->
                              val nextProto = SessionProtocol.entries[idx]
                              pendingProtocol = nextProto
                              if (nextProto == SessionProtocol.DIRECT_STREAM && pendingTransportMode == TransportMode.DIRECT_TCP) {
                                pendingTransportMode = TransportMode.P2P_FIRST
                              }
                            },
                            modifier = Modifier.fillMaxWidth(),
                          )
                          if (pendingProtocol == SessionProtocol.RDP && (pendingUsername.isBlank() || pendingPassword.isBlank())) {
                            Text(
                              text = "切换为 RDP 模式前请前往「安全与隐私」填写 Windows 用户名和登录密码",
                              style = MaterialTheme.typography.bodySmall,
                              color = StatusWarning,
                            )
                          }
                        } else {
                          Text(
                            text = when {
                              profile.isAndroidHost -> "会话协议：低延迟视频串流（Android）"
                              profile.isLinuxHost -> "会话协议：低延迟视频串流（Linux 原生）"
                              else -> "会话协议：低延迟视频串流（macOS 原生）"
                            },
                            style = MaterialTheme.typography.labelSmall,
                            color = TextMuted,
                          )
                        }
                        FlowRow(
                          modifier = Modifier.fillMaxWidth(),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                          TransportMode.availableFor(pendingProtocol).forEach { mode ->
                            MinimalChip(
                              label = mode.shortLabel,
                              selected = pendingTransportMode == mode,
                              onClick = {
                                pendingTransportMode = mode
                                if (
                                  mode == TransportMode.DIRECT_TCP &&
                                  ConnectionProfile.isDirectTargetMirroringTunnelServer(
                                    pendingHost,
                                    pendingTunnelServer,
                                    profile.tunnelPort,
                                    profile.resolvedRelayServers(),
                                  )
                                ) {
                                  pendingHost = ""
                                }
                              },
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
                              onApplySettings(profile.copy(autoSwitchRelay = enabled), false)
                            },
                          )
                        }
                        if (pendingTransportMode != TransportMode.DIRECT_TCP) {
                          Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            RelayPoolChipSelector(
                              title = "中转节点",
                              subtitle = if (effectivePendingTransport == TransportMode.P2P_FIRST) {
                                "可全不选以仅局域网直连（需已配对）"
                              } else {
                                "中继模式需至少选择一个节点"
                              },
                              pool = sessionRelayPool,
                              selectedIds = pendingRelayPoolIds,
                              onSelectionChange = { next ->
                                pendingRelayPoolIds = next
                                pendingTunnelServer = expandRelayPoolIds(sessionRelayPool, next)
                                  .joinToString(",") { it.addr }
                              },
                              emptyHint = if (effectivePendingTransport == TransportMode.P2P_FIRST && profile.tunnelToken.isNotBlank()) {
                                "暂未配置中转节点（已配对主机可保持仅局域网，或返回首页「设置」添加）"
                              } else {
                                "暂未配置中转节点，可返回首页「设置」中添加"
                              },
                            )
                            if (pendingRelayPoolIds.isEmpty() && !(sessionRelayPool.isEmpty() && cleanServer.isNotBlank())) {
                              Text(
                                text = when {
                                  effectivePendingTransport == TransportMode.RELAY_ONLY ->
                                    "当前为「中继模式」，请至少选择一个中转节点"
                                  profile.tunnelToken.isNotBlank() ->
                                    "未选中转节点：将作为「仅局域网」直连应用"
                                  else ->
                                    "未配对主机需至少选择一个中转节点"
                                },
                                style = MaterialTheme.typography.bodySmall,
                                color = if (effectivePendingTransport == TransportMode.RELAY_ONLY || profile.tunnelToken.isBlank()) {
                                  LocalLdqPalette.current.bannerWarningText
                                } else {
                                  TextSecondary
                                },
                              )
                            }
                          }
                        } else {
                          Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            MinimalCompactTextField(
                              value = pendingHost,
                              onValueChange = { pendingHost = it },
                              label = "被控设备 IP / 域名",
                              placeholder = "如 192.168.1.10",
                              fontFamily = FontFamily.Monospace,
                              modifier = Modifier.weight(2.1f),
                            )
                            MinimalCompactTextField(
                              value = pendingPortText,
                              onValueChange = { pendingPortText = it.filter(Char::isDigit) },
                              label = "RDP 端口",
                              fontFamily = FontFamily.Monospace,
                              modifier = Modifier.weight(1f),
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
                  Column(modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp)) {
                    val enabledCount = profile.portForwards.count { it.enabled }
                    val activeCount = stats.portForwardStatuses.count { it.active }
                    val pfSummary = when {
                      expandPortForward -> "已配置 ${profile.portForwards.size} 条 · 收起"
                      profile.portForwards.isEmpty() -> "未配置"
                      else -> "运行 $activeCount/$enabledCount 条"
                    }
                    PanelNavRow(
                      title = "TCP 端口映射",
                      value = pfSummary,
                      expanded = expandPortForward,
                      onClick = { expandPortForward = !expandPortForward },
                    )
                    if (expandPortForward) {
                      Column(
                        modifier = Modifier.padding(top = 4.dp, bottom = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                      ) {
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        if (profile.transportMode == TransportMode.DIRECT_TCP) {
                          Text(
                            text = "直连 TCP 模式未使用加密隧道，暂不支持双向端口映射。",
                            style = MaterialTheme.typography.bodySmall,
                            color = TextMuted,
                          )
                        } else {
                          Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                          ) {
                            Text(
                              text = "仅绑定 127.0.0.1 · 实时热生效",
                              style = MaterialTheme.typography.labelSmall,
                              color = TextMuted,
                            )
                            MinimalChip(
                              label = "+ 新增规则",
                              selected = true,
                              onClick = { openPortForwardEditor(null) },
                            )
                          }
                          if (stats.reverseForwardUnsupported) {
                            Surface(
                              modifier = Modifier.fillMaxWidth(),
                              shape = RoundedCornerShape(8.dp),
                              color = StatusWarning.copy(alpha = 0.12f),
                              border = BorderStroke(1.dp, StatusWarning.copy(alpha = 0.4f)),
                            ) {
                              Text(
                                text = "提示：当前被控端版本较旧，暂不支持反向端口映射（正向映射可用）。",
                                style = MaterialTheme.typography.bodySmall,
                                color = StatusWarning,
                                modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
                              )
                            }
                          }
                          if (profile.portForwards.isEmpty()) {
                            Text(
                              text = "暂无映射规则，点击右上角「+ 新增规则」添加正向或反向端口映射。",
                              style = MaterialTheme.typography.bodySmall,
                              color = TextMuted,
                            )
                          } else {
                            val statusMap = remember(stats.portForwardStatuses) {
                              stats.portForwardStatuses.associateBy { it.ruleId }
                            }
                            profile.portForwards.forEachIndexed { idx, rule ->
                              val ruleStatus = statusMap[rule.id]
                              val isRev = rule.direction == PortForwardDirection.REVERSE
                              val title = rule.name.ifBlank { "规则 ${idx + 1}" }
                              val mappingDesc = if (isRev) {
                                "被控端 127.0.0.1:${rule.remotePort} → 本机 ${rule.localHost.ifBlank { "127.0.0.1" }}:${rule.localPort}"
                              } else {
                                "本机 127.0.0.1:${rule.localPort} → 被控端 ${rule.remoteHost.ifBlank { "127.0.0.1" }}:${rule.remotePort}"
                              }
                              val statusPair: Pair<String, Color> = when {
                                !rule.enabled -> "已停用" to TextMuted
                                ruleStatus != null && ruleStatus.error.isNotBlank() -> ruleStatus.error to StatusDanger
                                ruleStatus != null && ruleStatus.active -> {
                                  val tx = StatsCalculator.formatBytesTotal(ruleStatus.bytesTx)
                                  val rx = StatsCalculator.formatBytesTotal(ruleStatus.bytesRx)
                                  "运行中 · ${ruleStatus.activeConns} 连接 · ↑$tx ↓$rx" to StatusSuccess
                                }
                                else -> "正在同步映射..." to StatusWarning
                              }
                              Surface(
                                modifier = Modifier.fillMaxWidth(),
                                shape = RoundedCornerShape(10.dp),
                                color = AppBackground.copy(alpha = 0.55f),
                                border = BorderStroke(1.dp, HairlineBorder),
                              ) {
                                Column(
                                  modifier = Modifier.padding(horizontal = 10.dp, vertical = 8.dp),
                                  verticalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                  MinimalSwitchRow(
                                    title = "[${rule.direction.label}] $title",
                                    subtitle = mappingDesc,
                                    checked = rule.enabled,
                                    onCheckedChange = { checked ->
                                      val candidate = normalizePortForwardRules(
                                        profile.portForwards.map { r ->
                                          if (r.id == rule.id) r.copy(enabled = checked) else r
                                        },
                                      )
                                      val err = validatePortForwardRules(candidate)
                                      if (err != null) {
                                        networkInlineNotice = err
                                      } else {
                                        networkInlineNotice = null
                                        onApplySettings(profile.copy(portForwards = candidate), false)
                                      }
                                    },
                                  )
                                  Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically,
                                  ) {
                                    Text(
                                      text = statusPair.first,
                                      style = MaterialTheme.typography.labelSmall,
                                      color = statusPair.second,
                                      maxLines = 2,
                                      overflow = TextOverflow.Ellipsis,
                                      modifier = Modifier.weight(1f).padding(end = 8.dp),
                                    )
                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                      MinimalChip(
                                        label = "编辑",
                                        selected = false,
                                        onClick = { openPortForwardEditor(rule) },
                                      )
                                      MinimalChip(
                                        label = "删除",
                                        selected = false,
                                        onClick = {
                                          val nextRules = normalizePortForwardRules(
                                            profile.portForwards.filterNot { it.id == rule.id },
                                          )
                                          onApplySettings(profile.copy(portForwards = nextRules), false)
                                        },
                                      )
                                    }
                                  }
                                }
                              }
                            }
                          }
                        }
                      }
                    }
                  }
                }
              }

              ControlPanelPage.PORT_FORWARD_EDIT -> {
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(12.dp),
                  color = SurfaceSubtle,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  PortForwardRuleEditorContent(
                    existingRule = editingPortForwardRule,
                    existingRules = profile.portForwards,
                    editorResetKey = portForwardEditorEpoch,
                    showHeaderTitle = false,
                    compactLabels = isFloatingPopupMode,
                    focusManager = focusManager,
                    onSaveRule = { _, nextRules ->
                      editingPortForwardRule = null
                      panelPage = ControlPanelPage.NETWORK
                      focusManager.clearFocus(force = true)
                      onApplySettings(profile.copy(portForwards = nextRules), false)
                    },
                    onCancel = {
                      editingPortForwardRule = null
                      panelPage = ControlPanelPage.NETWORK
                      focusManager.clearFocus(force = true)
                    },
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                  )
                }
              }

              ControlPanelPage.P2P -> {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                  Surface(
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    color = SurfaceSubtle,
                    border = BorderStroke(1.dp, HairlineBorder),
                  ) {
                    Column(
                      modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                      verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                      if (pendingTransportMode != TransportMode.P2P_FIRST) {
                        Text(
                          text = "当前传输模式为「${pendingTransportMode.displayName}」，以下 P2P 策略仅在「P2P 直连」模式下生效。",
                          style = MaterialTheme.typography.bodySmall,
                          color = TextMuted,
                        )
                      }
                      Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(
                          text = "预热策略",
                          style = MaterialTheme.typography.bodyMedium,
                          color = TextPrimary,
                        )
                        val prewarmOpts = com.ldq.rdp.model.IdlePrewarmMode.entries
                        com.ldq.rdp.ui.components.SegmentedControl(
                          options = prewarmOpts.map { it.displayName },
                          selectedIndex = prewarmOpts.indexOf(pendingIdlePrewarmMode).coerceAtLeast(0),
                          onSelect = { idx ->
                            val next = prewarmOpts[idx]
                            pendingIdlePrewarmMode = next
                            onApplySettings(profile.copy(idlePrewarmMode = next), false)
                          },
                          modifier = Modifier.fillMaxWidth(),
                        )
                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                          prewarmOpts.forEach { opt ->
                            val selected = pendingIdlePrewarmMode == opt
                            Text(
                              text = "${opt.displayName}：${opt.description}",
                              style = MaterialTheme.typography.bodySmall,
                              fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal,
                              color = if (selected) TextPrimary else TextMuted,
                            )
                          }
                        }
                      }
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(
                          text = "打洞能力",
                          style = MaterialTheme.typography.bodyMedium,
                          color = TextPrimary,
                        )
                        val strengthOpts = com.ldq.rdp.model.PunchStrength.entries
                        com.ldq.rdp.ui.components.SegmentedControl(
                          options = strengthOpts.map { it.displayName },
                          selectedIndex = strengthOpts.indexOf(pendingPunchStrength).coerceAtLeast(0),
                          onSelect = { idx ->
                            val next = strengthOpts[idx]
                            pendingPunchStrength = next
                            val agg = next != com.ldq.rdp.model.PunchStrength.GENTLE
                            pendingAggressivePunch = agg
                            val nextTs = if (next != profile.punchStrength) {
                              maxOf(System.currentTimeMillis(), profile.punchStrengthUpdatedAtMs + 1L)
                            } else {
                              profile.punchStrengthUpdatedAtMs
                            }
                            onApplySettings(
                              profile.copy(
                                punchStrength = next,
                                aggressivePunch = agg,
                                punchStrengthUpdatedAtMs = nextTs,
                              ),
                              false,
                            )
                          },
                          modifier = Modifier.fillMaxWidth(),
                        )
                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                          strengthOpts.forEach { opt ->
                            val selected = pendingPunchStrength == opt
                            Text(
                              text = "${opt.displayName}：${opt.description}",
                              style = MaterialTheme.typography.bodySmall,
                              fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal,
                              color = if (selected) TextPrimary else TextMuted,
                            )
                          }
                        }
                      }
                    }
                  }
                }
              }

              ControlPanelPage.AUDIO -> {
                val volEnabled = !muteLocked && profile.redirectAudio
                val activeMicCodec = com.ldq.rdp.model.normalizeMicrophoneCodec(profile.microphoneCodec)
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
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
                        title = "音频重定向",
                        subtitle = "开启时被控端静音，音频转发到本机播放",
                        checked = profile.redirectAudio,
                        onCheckedChange = { enabled ->
                          pendingRedirectAudio = enabled
                          onApplySettings(profile.copy(redirectAudio = enabled), false)
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Row(
                          modifier = Modifier.fillMaxWidth(),
                          horizontalArrangement = Arrangement.SpaceBetween,
                          verticalAlignment = Alignment.CenterVertically,
                        ) {
                          Text(
                            text = "播放音量",
                            style = MaterialTheme.typography.bodySmall,
                            color = if (volEnabled) TextPrimary else TextMuted,
                          )
                          Text(
                            text = "$pendingAudioVolume%",
                            style = MaterialTheme.typography.labelMedium,
                            fontFamily = FontFamily.Monospace,
                            color = if (volEnabled) TextSecondary else TextMuted,
                          )
                        }
                        MinimalSlider(
                          value = pendingAudioVolume.toFloat(),
                          onValueChange = { raw ->
                            val pct = com.ldq.rdp.model.clampAudioVolume(raw.roundToInt())
                            pendingAudioVolume = pct
                            onAudioVolumeLiveChange(pct)
                          },
                          onValueChangeFinished = {
                            if (pendingAudioVolume != profile.audioVolume) {
                              onApplySettings(profile.copy(audioVolume = pendingAudioVolume), false)
                            }
                          },
                          valueRange = 0f..100f,
                          enabled = volEnabled,
                        )
                        if (muteLocked) {
                          Text(
                            text = "传统 RDP 模式暂不支持会话内单独调节音量",
                            style = MaterialTheme.typography.labelSmall,
                            color = TextMuted,
                          )
                        }
                      }
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "失焦时静音",
                        subtitle = if (muteLocked) {
                          "传统 RDP 模式受底层限制不支持单窗/失焦静音（已锁定播放），串流模式可用"
                        } else {
                          "切到其他应用或操作其他远控小窗时自动静音此窗口"
                        },
                        checked = if (muteLocked) false else profile.muteWhenUnfocused,
                        enabled = !muteLocked,
                        onCheckedChange = onToggleMuteWhenUnfocused,
                      )
                    }
                  }

                  if (profile.supportsStreamMicrophone && !isFloatingPopupMode) {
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
                          title = "麦克风重定向",
                          subtitle = if (viewOnly) "请先退出仅观看" else micState.hintForHost(profile.isLinuxHost, profile.isMacOsHost),
                          checked = micState.enabled,
                          enabled = isConnected && !viewOnly,
                          onCheckedChange = onToggleMicrophone,
                        )
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        MinimalSwitchRow(
                          title = "显示麦克风悬浮按钮",
                          subtitle = "在远控界面显示快捷开关与实时环形音量指示",
                          checked = profile.showMicFloatingButton,
                          onCheckedChange = { enabled ->
                            onApplySettings(profile.copy(showMicFloatingButton = enabled), false)
                          },
                        )
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                          Text(
                            text = "麦克风编码",
                            style = MaterialTheme.typography.bodySmall,
                            color = TextPrimary,
                          )
                          SegmentedControl(
                            options = listOf("PCM", "Opus"),
                            selectedIndex = if (activeMicCodec == "opus") 1 else 0,
                            onSelect = { idx ->
                              val nextCodec = if (idx == 1) "opus" else "pcm"
                              if (nextCodec != activeMicCodec) {
                                onApplySettings(profile.copy(microphoneCodec = nextCodec), false)
                              }
                            },
                            modifier = Modifier.fillMaxWidth(),
                          )
                          Text(
                            text = if (activeMicCodec == "opus") {
                              "Opus 压缩：弱网更稳、延迟略高"
                            } else {
                              "PCM 原声：无损最低延迟"
                            },
                            style = MaterialTheme.typography.labelSmall,
                            color = TextMuted,
                          )
                        }
                      }
                    }
                  }
                }
              }

              ControlPanelPage.MORE -> {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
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
                      if (!isFloatingPopupMode) {
                        MinimalSwitchRow(
                          title = "左上角状态监控",
                          subtitle = "显示时长、帧率、带宽与网络延迟",
                          checked = showStatsHud,
                          onCheckedChange = onToggleStatsHud,
                        )
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      }
                      MinimalSwitchRow(
                        title = "剪贴板同步",
                        subtitle = "允许本机与被控端双向同步剪贴板",
                        checked = profile.redirectClipboard,
                        onCheckedChange = onToggleRedirectClipboard,
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      MinimalSwitchRow(
                        title = "阻止被控端输入",
                        subtitle = if (profile.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
                          "开启后远控时不响应被控端物理键鼠输入"
                        } else {
                          "传统 RDP 模式暂不支持此功能"
                        },
                        checked = profile.blockHostInput && profile.sessionProtocol == SessionProtocol.DIRECT_STREAM,
                        enabled = profile.sessionProtocol == SessionProtocol.DIRECT_STREAM,
                        onCheckedChange = { enabled ->
                          pendingBlockHostInput = enabled
                          onApplySettings(profile.copy(blockHostInput = enabled), false)
                        },
                      )
                    }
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

        if (hasPendingChanges && panelPage != ControlPanelPage.PORT_FORWARD_EDIT) {
          HorizontalDivider(color = HairlineBorder)
          sessionSaveBlocker?.let { blocker ->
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
                pendingProtocol = if (profile.isStreamOnlyHost) SessionProtocol.DIRECT_STREAM else profile.sessionProtocol
                pendingUsername = profile.username
                pendingDomain = profile.domain
                pendingPassword = profile.password
                pendingAutoUnlockWindows = profile.autoUnlockWindows
                pendingUnlockPassword = profile.unlockPassword
                pendingWidth = profile.width
                pendingHeight = profile.height
                pendingPhysWidth = savedPhysOverride.width
                pendingPhysHeight = savedPhysOverride.height
                pendingPhysScalePercent = savedPhysOverride.scalePercent
                pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode)
                pendingLinuxScaleMode = com.ldq.rdp.model.normalizeLinuxScaleMode(profile.linuxScaleMode)
                pendingFps = profile.streamFps
                pendingPreferHevc = profile.preferHevc
                pendingScalePercent = profile.resolvedUnifiedScale()
                pendingBitrateMbps = profile.targetBitrateMbps
                pendingCodecMode = profile.codecMode
                pendingVideoEncoder = normalizeVideoEncoderPreference(profile.videoEncoder)
                pendingTransportMode = profile.transportMode
                pendingAutoSwitchRelay = profile.autoSwitchRelay
                pendingAggressivePunch = profile.aggressivePunch
                pendingIdlePrewarmMode = profile.idlePrewarmMode
                pendingPunchStrength = profile.punchStrength
                val baseServer = profile.tunnelServer.ifBlank { profile.relayServers.joinToString(",") { it.addr } }
                pendingRelayPoolIds = matchRelayPoolIdsForProfile(profile, sessionRelayPool)
                pendingTunnelServer = if (profile.transportMode != TransportMode.DIRECT_TCP && profile.tunnelToken.isBlank()) {
                  baseServer.ifBlank { profile.host }
                } else {
                  baseServer
                }
                pendingHost = if (
                  profile.transportMode != TransportMode.DIRECT_TCP &&
                  ConnectionProfile.isDirectTargetMirroringTunnelServer(
                    profile.host,
                    profile.tunnelServer,
                    profile.tunnelPort,
                    profile.resolvedRelayServers(),
                  )
                ) {
                  ""
                } else {
                  profile.host
                }
                pendingPortText = profile.port.toString()
                pendingVirtualDisplay = profile.useVirtualDisplay
                pendingPrivacyScreen = profile.privacyScreen
                pendingRedirectAudio = profile.redirectAudio
                pendingAudioVolume = com.ldq.rdp.model.clampAudioVolume(profile.audioVolume)
                pendingBlockHostInput = profile.blockHostInput
                pendingLockOnDisconnect = profile.lockOnDisconnect
                pendingTouchInputMode = profile.touchInputMode
                pendingMouseSensitivity = profile.mouseSensitivity.coerceIn(0.2f, 2.5f)
                pendingPhysicalMouseSensitivity = profile.physicalMouseSensitivity.coerceIn(0.2f, 2.5f)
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
              enabled = hasCredsIfRdp,
              modifier = Modifier.weight(1.4f).height(36.dp),
              shape = RoundedCornerShape(10.dp),
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
              onClick = {
                val nextSelectedDisplayId = when {
                  profile.isAndroidHost -> ""
                  !profile.useVirtualDisplay && pendingVirtualDisplay -> "vdd"
                  profile.useVirtualDisplay && !pendingVirtualDisplay && profile.selectedDisplayId == "vdd" -> ""
                  pendingVirtualDisplay && pendingPrivacyScreen -> "vdd"
                  else -> profile.selectedDisplayId
                }
                val baseProfile0 = profile.copy(
                  host = cleanHost,
                  port = parsedPendingPort,
                  username = pendingUsername.trim(),
                  domain = pendingDomain.trim(),
                  password = pendingPassword,
                  unlockPassword = pendingUnlockPassword,
                  sessionProtocol = if (profile.isStreamOnlyHost) SessionProtocol.DIRECT_STREAM else pendingProtocol,
                  width = pendingWidth,
                  height = pendingHeight,
                  androidResolutionMode = if (profile.isAndroidHost) pendingAndroidResMode else profile.androidResolutionMode,
                  linuxScaleMode = if (profile.isLinuxHost) pendingLinuxScaleMode else profile.linuxScaleMode,
                  streamFps = pendingFps,
                  preferHevc = pendingPreferHevc,
                  targetBitrateMbps = pendingBitrateMbps,
                  codecMode = pendingCodecMode,
                  videoEncoder = normalizeVideoEncoderPreference(pendingVideoEncoder),
                  hostVideoEncoders = if (encoderList.caps.detected) encoderList.caps else profile.hostVideoEncoders,
                  transportMode = effectivePendingTransport,
                  autoSwitchRelay = pendingAutoSwitchRelay,
                  aggressivePunch = pendingPunchStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
                  idlePrewarmMode = pendingIdlePrewarmMode,
                  punchStrength = pendingPunchStrength,
                  punchStrengthUpdatedAtMs = if (pendingPunchStrength != profile.punchStrength) {
                    maxOf(System.currentTimeMillis(), profile.punchStrengthUpdatedAtMs + 1L)
                  } else {
                    profile.punchStrengthUpdatedAtMs
                  },
                  tunnelServer = cleanServer,
                  useVirtualDisplay = pendingVirtualDisplay,
                  privacyScreen = pendingPrivacyScreen,
                  redirectAudio = pendingRedirectAudio,
                  blockHostInput = pendingBlockHostInput,
                  autoUnlockWindows = pendingAutoUnlockWindows,
                  lockOnDisconnect = pendingLockOnDisconnect,
                  touchInputMode = pendingTouchInputMode,
                  mouseSensitivity = pendingMouseSensitivity,
                  physicalMouseSensitivity = pendingPhysicalMouseSensitivity,
                  selectedDisplayId = nextSelectedDisplayId,
                ).withUnifiedScale(pendingScalePercent)
                val baseProfile = if (editingPhysicalDisplay && activeHostDisplay != null) {
                  baseProfile0.withDisplayOverride(
                    displayId = activeHostDisplay.id,
                    overrideWidth = pendingPhysWidth,
                    overrideHeight = pendingPhysHeight,
                    overrideScalePercent = pendingPhysScalePercent,
                  )
                } else {
                  baseProfile0
                }
                val updated = if (sessionRelayPool.isNotEmpty() && (pendingRelayPoolIds.isNotEmpty() || cleanServer.isBlank())) {
                  bindProfileToRelayPool(baseProfile, pendingRelayPoolIds, sessionRelayPool)
                } else if (cleanServer == profile.tunnelServer.trim()) {
                  baseProfile.copy(
                    relayServers = profile.relayServers,
                    tunnelServerToken = profile.tunnelServerToken,
                  )
                } else {
                  val reconciled = TunnelClientManager.reconcileRelayServerEntriesFromAddressList(
                    addressList = cleanServer,
                    existing = profile.resolvedRelayServers(),
                    legacyFallbackToken = profile.tunnelServerToken,
                    defaultPort = profile.tunnelPort,
                  )
                  baseProfile.copy(
                    relayServers = reconciled,
                    tunnelServerToken = reconciled.map { it.token }.distinct().singleOrNull().orEmpty(),
                  )
                }
                onApplySettings(updated.retainRdpMicrophoneFrom(profile), needReconnect)
                onDismissPanel()
              },
            ) {
              Text(
                text = if (needReconnect) "应用并重连" else "应用生效",
                style = MaterialTheme.typography.labelLarge,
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

/** Shared port-forward rule add/edit form reused by the fullscreen dialog and floating panel subpage. */
@Composable
internal fun PortForwardRuleEditorContent(
  existingRule: PortForwardRule?,
  existingRules: List<PortForwardRule>,
  editorResetKey: Any? = existingRule,
  showHeaderTitle: Boolean = true,
  compactLabels: Boolean = false,
  focusManager: FocusManager = LocalFocusManager.current,
  onSaveRule: (savedRule: PortForwardRule, nextRules: List<PortForwardRule>) -> Unit,
  onCancel: () -> Unit,
  modifier: Modifier = Modifier,
) {
  var direction by remember(existingRule, editorResetKey) {
    mutableStateOf(existingRule?.direction ?: PortForwardDirection.FORWARD)
  }
  var nameText by remember(existingRule, editorResetKey) {
    mutableStateOf(existingRule?.name.orEmpty())
  }
  var localPortText by remember(existingRule, editorResetKey) {
    mutableStateOf(existingRule?.localPort?.takeIf { it > 0 }?.toString().orEmpty())
  }
  var remotePortText by remember(existingRule, editorResetKey) {
    mutableStateOf(existingRule?.remotePort?.takeIf { it > 0 }?.toString().orEmpty())
  }
  var targetHostText by remember(existingRule, editorResetKey) {
    mutableStateOf(
      if (existingRule != null) {
        if (existingRule.direction == PortForwardDirection.REVERSE) {
          existingRule.localHost.ifBlank { "127.0.0.1" }
        } else {
          existingRule.remoteHost.ifBlank { "127.0.0.1" }
        }
      } else {
        "127.0.0.1"
      },
    )
  }
  var validationError by remember(existingRule, editorResetKey) { mutableStateOf<String?>(null) }

  Column(
    modifier = modifier,
    verticalArrangement = Arrangement.spacedBy(10.dp),
  ) {
    if (showHeaderTitle) {
      Text(
        text = if (existingRule == null) "新增 TCP 端口映射" else "编辑 TCP 端口映射",
        style = MaterialTheme.typography.titleMedium,
        fontWeight = FontWeight.SemiBold,
        color = TextPrimary,
      )
    }

    SegmentedControl(
      options = if (compactLabels) {
        listOf("正向 · 连远端", "反向 · 连本机")
      } else {
        listOf("正向（访问被控端）", "反向（被控端访问我）")
      },
      selectedIndex = if (direction == PortForwardDirection.REVERSE) 1 else 0,
      onSelect = { idx ->
        direction = if (idx == 1) PortForwardDirection.REVERSE else PortForwardDirection.FORWARD
        validationError = null
      },
      modifier = Modifier.fillMaxWidth(),
    )

    MinimalCompactTextField(
      value = nameText,
      onValueChange = { nameText = it },
      label = "规则名称（可选）",
      placeholder = "如 Web 调试 / 本地服务",
      modifier = Modifier.fillMaxWidth(),
    )

    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
      MinimalCompactTextField(
        value = localPortText,
        onValueChange = {
          localPortText = it.filter(Char::isDigit).take(5)
          validationError = null
        },
        label = if (compactLabels) "本机端口" else "控制端端口（本机）",
        placeholder = "1-65535",
        fontFamily = FontFamily.Monospace,
        modifier = Modifier.weight(1f),
      )
      MinimalCompactTextField(
        value = remotePortText,
        onValueChange = {
          remotePortText = it.filter(Char::isDigit).take(5)
          validationError = null
        },
        label = if (compactLabels) "被控端端口" else "被控端端口（远端）",
        placeholder = "1-65535",
        fontFamily = FontFamily.Monospace,
        modifier = Modifier.weight(1f),
      )
    }

    MinimalCompactTextField(
      value = targetHostText,
      onValueChange = {
        targetHostText = it
        validationError = null
      },
      label = if (direction == PortForwardDirection.REVERSE) "本机目标地址" else "被控端目标地址",
      placeholder = "默认 127.0.0.1",
      fontFamily = FontFamily.Monospace,
      modifier = Modifier.fillMaxWidth(),
    )

    Text(
      text = if (direction == PortForwardDirection.REVERSE) {
        "反向：在被控端监听 127.0.0.1:被控端端口，经加密隧道转发到控制端 目标地址:控制端端口。"
      } else {
        "正向：在本机监听 127.0.0.1:控制端端口，经加密隧道转发到被控端 目标地址:被控端端口。"
      },
      style = MaterialTheme.typography.bodySmall,
      color = TextMuted,
    )

    if (!validationError.isNullOrBlank()) {
      Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(8.dp),
        color = StatusDanger.copy(alpha = 0.14f),
        border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.45f)),
      ) {
        Text(
          text = validationError.orEmpty(),
          style = MaterialTheme.typography.bodySmall,
          color = StatusDanger,
          modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
        )
      }
    }

    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.End,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      TextButton(
        onClick = {
          focusManager.clearFocus(force = true)
          onCancel()
        },
      ) {
        Text("取消")
      }
      Spacer(modifier = Modifier.width(6.dp))
      Button(
        onClick = {
          val outcome = buildValidatedPortForwardRuleSave(
            existingRule = existingRule,
            existingRules = existingRules,
            direction = direction,
            nameText = nameText,
            localPortText = localPortText,
            remotePortText = remotePortText,
            targetHostText = targetHostText,
          )
          val err = outcome.errorMessage
          val saved = outcome.savedRule
          if (err != null || saved == null) {
            validationError = err ?: "规则无效"
            return@Button
          }
          focusManager.clearFocus(force = true)
          onSaveRule(saved, outcome.nextRules)
        },
      ) {
        Text("保存规则")
      }
    }
  }
}

@Composable
private fun ControlPanelSensitivitySliderRow(
  title: String,
  value: Float,
  onValueChange: (Float) -> Unit,
  onValueChangeFinished: () -> Unit,
  enabled: Boolean = true,
) {
  val sensTenths = (value * 10f).roundToInt().coerceIn(2, 25)
  Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.SpaceBetween,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Text(
        text = title,
        style = MaterialTheme.typography.bodySmall,
        color = if (enabled) TextPrimary else TextMuted,
      )
      Text(
        text = "${sensTenths / 10}.${sensTenths % 10}x",
        style = MaterialTheme.typography.labelMedium,
        fontFamily = FontFamily.Monospace,
        color = if (enabled) TextSecondary else TextMuted,
      )
    }
    MinimalSlider(
      value = value,
      onValueChange = { onValueChange(((it * 10f).roundToInt() / 10f).coerceIn(0.2f, 2.5f)) },
      onValueChangeFinished = onValueChangeFinished,
      valueRange = 0.2f..2.5f,
      enabled = enabled,
    )
  }
}
