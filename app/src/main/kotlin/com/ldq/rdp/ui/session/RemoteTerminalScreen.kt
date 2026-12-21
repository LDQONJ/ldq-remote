package com.ldq.rdp.ui.session

import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import android.graphics.Typeface
import android.text.Editable
import android.text.InputType
import android.text.TextWatcher
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.EditText
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.mandatorySystemGestures
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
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
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Rect as ComposeRect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.core.view.WindowCompat
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.zIndex
import com.termux.terminal.TerminalEmulator
import com.termux.terminal.TerminalSession
import com.termux.terminal.TerminalSessionClient
import com.termux.view.TerminalView
import com.termux.view.TerminalViewClient
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.R
import com.ldq.rdp.input.AccessoryKeyController
import com.ldq.rdp.input.ActiveScreenKeyboardMode
import com.ldq.rdp.input.CustomShortcutCatalog
import com.ldq.rdp.input.CustomShortcutItem
import com.ldq.rdp.input.ImeViewportPanCalculator
import com.ldq.rdp.input.PcKeyboardVisualState
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.SoftKeyboardHeldModifiers
import com.ldq.rdp.input.TerminalScancodeTranslator
import com.ldq.rdp.input.VirtualPcKeyboardController
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.input.resolveTargetScreenKeyboardMode
import com.ldq.rdp.input.rime.NativeRimeBridge
import com.ldq.rdp.input.rime.RimeAssetManager
import com.ldq.rdp.input.rime.RimeKeyResult
import com.ldq.rdp.input.rime.RimeKeysym
import com.ldq.rdp.input.rime.TerminalRimeInputController
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.RdpMouseButton
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.RemoteTerminalSessionInfo
import com.ldq.rdp.tunnel.RemoteTerminalShellOption
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.TerminalActivityInputBridge
import com.ldq.rdp.ui.components.AccessibilityPermissionGuideDialog
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import com.ldq.rdp.ui.theme.AppThemeMode
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.TextPrimary
import java.io.File
import java.nio.charset.StandardCharsets
import java.util.Base64
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.roundToInt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.coroutineContext

private const val KEY_TERMINAL_CUSTOM_SHORTCUTS = "custom_ime_shortcuts_v1"
private const val KEY_TERMINAL_PREFERRED_KEYBOARD = "preferred_screen_keyboard"
private const val KEY_TERMINAL_PC_KB_EXPANDED = "pc_keyboard_portrait_expanded"
private const val KEY_TERMINAL_PC_KB_SIDE_NUMPAD = "pc_keyboard_tablet_side_numpad"
private const val KEY_TERMINAL_CUSTOM_TITLES_PREFIX = "terminal_custom_titles_v1_"
private const val MAX_STORED_CUSTOM_TITLES = 64

private fun loadTerminalCustomTitles(
  prefs: android.content.SharedPreferences,
  profileId: String,
): Map<String, String> {
  val raw = prefs.getString(KEY_TERMINAL_CUSTOM_TITLES_PREFIX + profileId, null).orEmpty()
  if (raw.isBlank()) return emptyMap()
  return runCatching {
    val obj = org.json.JSONObject(raw)
    buildMap {
      val keys = obj.keys()
      while (keys.hasNext()) {
        val k = keys.next()
        val v = obj.optString(k).trim()
        if (k.isNotBlank() && v.isNotBlank()) put(k, v)
      }
    }
  }.getOrDefault(emptyMap())
}

private fun saveTerminalCustomTitle(
  prefs: android.content.SharedPreferences,
  profileId: String,
  sessionId: String,
  customTitle: String?,
) {
  if (sessionId.isBlank()) return
  val key = KEY_TERMINAL_CUSTOM_TITLES_PREFIX + profileId
  val map = loadTerminalCustomTitles(prefs, profileId).toMutableMap()
  val cleaned = customTitle?.trim().orEmpty()
  if (cleaned.isEmpty()) {
    map.remove(sessionId)
  } else {
    map.remove(sessionId)
    map[sessionId] = cleaned
    while (map.size > MAX_STORED_CUSTOM_TITLES) {
      val oldest = map.keys.firstOrNull() ?: break
      map.remove(oldest)
    }
  }
  val obj = org.json.JSONObject()
  map.forEach { (k, v) -> obj.put(k, v) }
  prefs.edit().putString(key, obj.toString()).apply()
}

private data class AndroidTerminalTab(
  val localId: String,
  val sessionId: String = "",
  val title: String = "管理员:PowerShell",
  val autoTitle: String = title,
  val customTitle: String? = null,
  val shell: String = "",
  val elevated: Boolean = true,
  val status: String = "connecting", // connecting | connected | reconnecting | exited | error
  val lastSeq: Long = 0L,
  val termHandle: Long = 0L,
  val exitCode: Int = 0,
)

private data class PendingTerminalCreate(
  val shell: String = "",
  val elevated: Boolean = true,
  val forceLogon: Boolean = false,
)

private fun cursorStyleToTermuxInt(cursorStyle: String): Int = when (cursorStyle) {
  "block" -> TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK
  "underline" -> TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE
  else -> TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR
}

private val HARDWARE_TERMINAL_SPECIAL_KEYS = setOf(
  KeyEvent.KEYCODE_ESCAPE,
  KeyEvent.KEYCODE_TAB,
  KeyEvent.KEYCODE_INSERT,
  KeyEvent.KEYCODE_FORWARD_DEL,
  KeyEvent.KEYCODE_MOVE_HOME,
  KeyEvent.KEYCODE_MOVE_END,
  KeyEvent.KEYCODE_PAGE_UP,
  KeyEvent.KEYCODE_PAGE_DOWN,
  KeyEvent.KEYCODE_DPAD_UP,
  KeyEvent.KEYCODE_DPAD_DOWN,
  KeyEvent.KEYCODE_DPAD_LEFT,
  KeyEvent.KEYCODE_DPAD_RIGHT,
  KeyEvent.KEYCODE_F1,
  KeyEvent.KEYCODE_F2,
  KeyEvent.KEYCODE_F3,
  KeyEvent.KEYCODE_F4,
  KeyEvent.KEYCODE_F5,
  KeyEvent.KEYCODE_F6,
  KeyEvent.KEYCODE_F7,
  KeyEvent.KEYCODE_F8,
  KeyEvent.KEYCODE_F9,
  KeyEvent.KEYCODE_F10,
  KeyEvent.KEYCODE_F11,
  KeyEvent.KEYCODE_F12,
)

private fun shouldForwardHardwareTerminalKey(event: KeyEvent): Boolean {
  if (event.device?.isVirtual != false) return false
  if (event.keyCode == KeyEvent.KEYCODE_BACK ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_UP ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_DOWN ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_MUTE
  ) {
    return false
  }
  return event.isCtrlPressed || event.isAltPressed || event.keyCode in HARDWARE_TERMINAL_SPECIAL_KEYS
}

@Composable
internal fun StandaloneRemoteTerminalRoute(
  profile: ConnectionProfile,
  identityDir: String,
  onSaveCredentials: (username: String, password: String, domain: String) -> Unit,
  onPinPeerFingerprint: (String) -> Unit,
  onOverlayIpsDiscovered: (List<String>) -> Unit,
  onClose: () -> Unit,
) {
  val context = LocalContext.current
  val tunnelManager = remember { TunnelClientManager() }
  val latestOnPin by rememberUpdatedState(onPinPeerFingerprint)
  val latestOnOverlayIps by rememberUpdatedState(onOverlayIpsDiscovered)
  val latestOnSaveCreds by rememberUpdatedState(onSaveCredentials)

  var tunnelHandle by remember(profile.id) { mutableLongStateOf(0L) }
  var ownsHandle by remember(profile.id) { mutableStateOf(false) }
  var connecting by remember(profile.id) { mutableStateOf(true) }
  var connectError by remember(profile.id) { mutableStateOf<String?>(null) }
  var routeBadge by remember(profile.id) { mutableStateOf("") }
  var retrySeq by remember(profile.id) { mutableIntStateOf(0) }
  var hasConnectedOnce by remember(profile.id) { mutableStateOf(false) }
  var tunnelRetryAttempt by remember(profile.id) { mutableIntStateOf(0) }

  val disposedRef = remember(profile.id) { AtomicBoolean(false) }
  val activeOwnedHandleRef = remember(profile.id) { AtomicLong(0L) }
  val suspectChannel = remember(profile.id) { Channel<Unit>(Channel.CONFLATED) }

  DisposableEffect(profile.id) {
    onDispose {
      disposedRef.set(true)
      suspectChannel.close()
      val owned = activeOwnedHandleRef.getAndSet(0L)
      if (owned > 0L) {
        kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
          runCatching { tunnelManager.stop(owned) }
        }
      }
    }
  }

  LaunchedEffect(profile.id, retrySeq) {
    val prevOwned = activeOwnedHandleRef.getAndSet(0L)
    if (prevOwned > 0L) {
      withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(prevOwned) } }
    }
    tunnelHandle = 0L
    ownsHandle = false
    connectError = null
    connecting = true

    val liveHandle = RemoteSessionCoordinator.getSession(profile.id)?.engine?.activeTunnelHandle() ?: 0L
    if (liveHandle > 0L) {
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(liveHandle) }
      if (snap?.connected == true) {
        tunnelHandle = liveHandle
        ownsHandle = false
        connecting = false
        hasConnectedOnce = true
        tunnelRetryAttempt = 0
        connectError = null
        routeBadge = resolveStandaloneTunnelRouteLabel(snap)
        return@LaunchedEffect
      }
    }

    connecting = true
    val startRes = withContext(Dispatchers.IO) {
      File(identityDir).mkdirs()
      tunnelManager.start(profile = profile, identityDir = identityDir)
    }

    startRes.onSuccess { started ->
      if (disposedRef.get()) {
        withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(started.handle) } }
        return@onSuccess
      }
      activeOwnedHandleRef.set(started.handle)
      tunnelHandle = started.handle
      ownsHandle = true
      connecting = false
      hasConnectedOnce = true
      tunnelRetryAttempt = 0
      connectError = null
      if (started.peerFingerprint.isNotBlank() &&
        !started.peerFingerprint.equals(profile.peerCertFingerprint, ignoreCase = true)
      ) {
        latestOnPin(started.peerFingerprint)
      }
      if (started.overlayIps.isNotEmpty()) {
        latestOnOverlayIps(started.overlayIps)
      }
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(started.handle) }
      routeBadge = resolveStandaloneTunnelRouteLabel(snap).ifBlank {
        when {
          started.activeRoute.startsWith("lan", ignoreCase = true) -> "LAN 直连"
          started.activeRoute.startsWith("overlay", ignoreCase = true) -> "vLAN 直连"
          started.mode.equals("relay", ignoreCase = true) ||
            TunnelClientManager.isRelayRoute(started.activeRoute) -> "中继"
          else -> "P2P 直连"
        }
      }
    }.onFailure { err ->
      if (!disposedRef.get()) {
        tunnelHandle = 0L
        ownsHandle = false
        connecting = false
        if (hasConnectedOnce) {
          routeBadge = "重连中"
        }
        connectError = err.message?.takeIf { it.isNotBlank() } ?: "连接主机终端通道失败"
      }
    }
  }

  LaunchedEffect(hasConnectedOnce, tunnelHandle, connecting, connectError) {
    if (!TerminalReconnectPolicy.shouldAutoRetryTunnelFailure(hasConnectedOnce, disposedRef.get())) {
      return@LaunchedEffect
    }
    if (tunnelHandle > 0L || connecting) {
      return@LaunchedEffect
    }
    val waitMs = TerminalReconnectPolicy.nextTunnelRetryDelayMs(tunnelRetryAttempt, connectError)
    tunnelRetryAttempt = (tunnelRetryAttempt + 1).coerceAtMost(10)
    delay(waitMs)
    if (!disposedRef.get() && tunnelHandle <= 0L && !connecting) {
      retrySeq++
    }
  }

  LaunchedEffect(tunnelHandle, ownsHandle) {
    val curHandle = tunnelHandle
    if (curHandle <= 0L) return@LaunchedEffect
    while (suspectChannel.tryReceive().isSuccess) {
      // Drain stale suspect notifications from the previous handle.
    }
    while (true) {
      withTimeoutOrNull(2500L) {
        suspectChannel.receive()
      }
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(curHandle) }
      if (snap == null || !snap.connected) {
        if (ownsHandle && activeOwnedHandleRef.compareAndSet(curHandle, 0L)) {
          withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(curHandle) } }
        }
        // Reset state and let the dedicated auto-retry LaunchedEffect schedule retrySeq++
        // (calling delay/retrySeq++ here would be cancelled as soon as tunnelHandle changes to 0L).
        connectError = null
        tunnelRetryAttempt = 0
        routeBadge = "重连中"
        ownsHandle = false
        tunnelHandle = 0L
        break
      }
      val nextLabel = resolveStandaloneTunnelRouteLabel(snap)
      if (nextLabel.isNotBlank()) routeBadge = nextLabel
    }
  }

  RemoteTerminalScreen(
    profile = profile,
    tunnelHandle = tunnelHandle,
    tunnelConnecting = connecting,
    tunnelConnectError = connectError,
    routeBadge = routeBadge,
    onRetryTunnel = {
      tunnelRetryAttempt = 0
      retrySeq++
    },
    onTunnelSuspect = {
      suspectChannel.trySend(Unit)
    },
    onSaveCredentials = latestOnSaveCreds,
    onClose = onClose,
  )
}

@OptIn(ExperimentalFoundationApi::class)
@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun RemoteTerminalScreen(
  profile: ConnectionProfile,
  tunnelHandle: Long,
  tunnelConnecting: Boolean,
  tunnelConnectError: String?,
  routeBadge: String,
  onRetryTunnel: () -> Unit,
  onTunnelSuspect: () -> Unit = {},
  onSaveCredentials: (username: String, password: String, domain: String) -> Unit,
  onClose: () -> Unit,
) {
  val context = LocalContext.current
  val density = LocalDensity.current
  val scope = rememberCoroutineScope()
  val tunnelManager = remember { TunnelClientManager() }
  val localDeviceName = remember(context) { AndroidDeviceNameResolver.resolve(context) }
  val uiPrefs = remember(context) { context.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE) }
  val overlayRegistry = remember { OverlayBoundsRegistry() }

  var settings by remember { mutableStateOf(TerminalUiSettingsPrefs.load(uiPrefs)) }
  fun updateSettings(next: TerminalUiSettings) {
    settings = next
    TerminalUiSettingsPrefs.save(uiPrefs, next)
  }

  val appThemeMode by AppThemePreferences.themeFlow(context).collectAsStateWithLifecycle()
  val isSystemDark = isSystemInDarkTheme()
  val appIsLight = when (appThemeMode) {
    AppThemeMode.LIGHT -> true
    AppThemeMode.DARK -> false
    AppThemeMode.SYSTEM -> !isSystemDark
  }
  val activeColorScheme = remember(settings.colorSchemeId, settings.themeOverride, appIsLight) {
    TerminalColorSchemes.resolve(
      colorSchemeId = settings.colorSchemeId,
      themeOverride = settings.themeOverride,
      appIsLight = appIsLight,
    )
  }
  val isLightTheme = activeColorScheme.isLight

  val stripBg = activeColorScheme.stripBgCompose
  val paneBg = activeColorScheme.bgCompose
  val tabHoverBg = activeColorScheme.tabHoverBgCompose
  val dividerCol = if (isLightTheme) Color(0x26000000) else Color(0x24FFFFFF)
  val textPrimaryCol = activeColorScheme.textPrimaryCompose
  val textMutedCol = activeColorScheme.textMutedCompose

  val hostView = LocalView.current
  val hostWindow = remember(hostView, context) {
    generateSequence(hostView.context) { (it as? ContextWrapper)?.baseContext }
      .filterIsInstance<Activity>()
      .firstOrNull()?.window
      ?: (context as? Activity)?.window
  }
  val latestAppIsLight by rememberUpdatedState(appIsLight)
  LaunchedEffect(hostWindow, hostView, isLightTheme) {
    TerminalActivityInputBridge.systemBarsLightOverride = isLightTheme
    val win = hostWindow ?: return@LaunchedEffect
    WindowCompat.getInsetsController(win, hostView).apply {
      isAppearanceLightStatusBars = isLightTheme
      isAppearanceLightNavigationBars = isLightTheme
    }
  }
  DisposableEffect(hostWindow, hostView) {
    onDispose {
      TerminalActivityInputBridge.systemBarsLightOverride = null
      val win = hostWindow ?: return@onDispose
      WindowCompat.getInsetsController(win, hostView).apply {
        isAppearanceLightStatusBars = latestAppIsLight
        isAppearanceLightNavigationBars = latestAppIsLight
      }
    }
  }

  val tabs = remember { mutableStateListOf<AndroidTerminalTab>() }
  val tabWidthsPx = remember { mutableStateMapOf<String, Int>() }
  var draggingTabId by remember { mutableStateOf<String?>(null) }
  var dragTabOffsetX by remember { mutableFloatStateOf(0f) }
  var dragTabReordered by remember { mutableStateOf(false) }
  val haptic = LocalHapticFeedback.current
  var activeTabId by remember { mutableStateOf<String?>(null) }
  var availableShells by remember { mutableStateOf<List<RemoteTerminalShellOption>>(emptyList()) }
  var remoteHostOs by remember(profile.id) { mutableStateOf(profile.hostOs.trim().lowercase()) }
  val isDarwinHost = remoteHostOs == "darwin"
  val defaultElevated = !isDarwinHost
  fun defaultShellLabel() = availableShells.firstOrNull()?.label ?: if (isDarwinHost) "Zsh" else "PowerShell"
  fun formatDefaultTitle(label: String, elevated: Boolean) =
    if (isDarwinHost) {
      if (elevated) "root:$label" else label
    } else {
      if (elevated) "管理员:$label" else label
    }
  var initSyncDone by remember { mutableStateOf(false) }
  var fatalError by remember { mutableStateOf<String?>(null) }
  var termViewReady by remember { mutableStateOf(false) }
  var termViewRef by remember { mutableStateOf<TerminalView?>(null) }
  var viewportWindowBounds by remember { mutableStateOf(ComposeRect.Zero) }
  var touchOverlayRef by remember { mutableStateOf<TerminalTouchOverlayView?>(null) }
  var cursorOverlayRef by remember { mutableStateOf<CursorOverlayView?>(null) }
  var menuExpanded by remember { mutableStateOf(false) }
  var editingTabId by remember { mutableStateOf<String?>(null) }
  var editingTabTitleText by remember { mutableStateOf("") }
  var editingTabClearNonce by remember { mutableIntStateOf(0) }
  var imeWasVisibleWhileEditingTab by remember { mutableStateOf(false) }
  val inlineTitleEditor = remember { InlineTitleEditorState() }
  var inlineTitleCursor by remember { mutableIntStateOf(0) }
  var inlineTitleAnchor by remember { mutableIntStateOf(0) }
  var openedPcKeyboardForTabRename by remember { mutableStateOf(false) }
  var titleEditorCursorLeftWinPx by remember { mutableIntStateOf(0) }
  var titleEditorCursorTopWinPx by remember { mutableIntStateOf(0) }
  var titleEditorCursorBottomWinPx by remember { mutableIntStateOf(0) }
  var rootWindowBounds by remember { mutableStateOf(ComposeRect.Zero) }
  var suppressViewportMouseUpAfterTitleDismiss by remember { mutableStateOf(false) }
  val softwareKeyboardController = LocalSoftwareKeyboardController.current
  val customTitleCache = remember(profile.id) { loadTerminalCustomTitles(uiPrefs, profile.id).toMutableMap() }

  // Control panel state & anchor (matches RemoteSessionActivity floating button dock reveal)
  var toolbarExpanded by remember { mutableStateOf(false) }
  var panelAnchorXFraction by remember { mutableFloatStateOf(1.0f) }
  var panelAnchorYFraction by remember { mutableFloatStateOf(0.38f) }
  val panelRevealAnim = remember { Animatable(0f) }
  var panelClosingAnim by remember { mutableStateOf(false) }
  LaunchedEffect(toolbarExpanded) {
    if (toolbarExpanded) {
      panelClosingAnim = false
      panelRevealAnim.animateTo(
        targetValue = 1f,
        animationSpec = spring(
          dampingRatio = 0.74f,
          stiffness = 480f,
          visibilityThreshold = 0.002f,
        ),
      )
    } else if (panelRevealAnim.value > 0f) {
      panelClosingAnim = true
      panelRevealAnim.animateTo(
        targetValue = 0f,
        animationSpec = tween(durationMillis = 185, easing = FastOutSlowInEasing),
      )
      panelClosingAnim = false
    }
  }
  val panelVisible = toolbarExpanded || panelRevealAnim.value > 0.005f

  // Keyboard & accessory / VirtualPcKeyboard states
  var preferredScreenKeyboard by remember {
    mutableStateOf(PreferredScreenKeyboard.fromStorage(uiPrefs.getString(KEY_TERMINAL_PREFERRED_KEYBOARD, null)))
  }
  var activeKeyboardMode by remember { mutableStateOf(ActiveScreenKeyboardMode.NONE) }
  var pcKeyboardPortraitExpanded by remember {
    mutableStateOf(uiPrefs.getBoolean(KEY_TERMINAL_PC_KB_EXPANDED, false))
  }
  var pcKeyboardTabletSideNumpad by remember {
    mutableStateOf(uiPrefs.getBoolean(KEY_TERMINAL_PC_KB_SIDE_NUMPAD, true))
  }
  var customShortcuts by remember {
    mutableStateOf(CustomShortcutCatalog.decode(uiPrefs.getString(KEY_TERMINAL_CUSTOM_SHORTCUTS, null)))
  }
  var pcKeyboardVisualState by remember { mutableStateOf(PcKeyboardVisualState()) }
  var heldModifiers by remember { mutableStateOf(SoftKeyboardHeldModifiers()) }
  var canPanUp by remember { mutableStateOf(false) }
  var canPanDown by remember { mutableStateOf(false) }

  // Selection action pill, context bar & pinch-zoom feedback
  var selectionText by remember { mutableStateOf("") }
  var showQuickActionPill by remember { mutableStateOf(false) }
  var pinchFontBadgePx by remember { mutableIntStateOf(0) }
  var pinchHideNonce by remember { mutableIntStateOf(0) }
  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  val useSystemImeForTabRename =
    editingTabId != null &&
      (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME ||
        (settings.tapOpensKeyboard &&
          activeKeyboardMode == ActiveScreenKeyboardMode.NONE &&
          preferredScreenKeyboard == PreferredScreenKeyboard.SYSTEM))
  val isUnifiedInlineTitleEditing = editingTabId != null && !useSystemImeForTabRename
  val latestIsUnifiedInlineTitleEditing by rememberUpdatedState(isUnifiedInlineTitleEditing)
  val latestUseSystemImeForTabRename by rememberUpdatedState(useSystemImeForTabRename)
  var pointerCaptured by remember { mutableStateOf(false) }
  var cursorSuppressedByFinger by remember(hasPhysicalMouse) { mutableStateOf(!hasPhysicalMouse) }

  LaunchedEffect(pinchHideNonce) {
    if (pinchFontBadgePx > 0) {
      delay(1100L)
      pinchFontBadgePx = 0
    }
  }

  // Modals
  var showShortcutEditor by remember { mutableStateOf(false) }
  var showGestureGuide by remember { mutableStateOf(false) }
  var showAccessibilityGuide by remember { mutableStateOf(false) }
  var showCredDialog by remember { mutableStateOf(false) }
  var credDialogTitle by remember { mutableStateOf("登录凭证") }
  var credDialogHint by remember { mutableStateOf("") }
  var credUserInput by remember { mutableStateOf("") }
  var credPassInput by remember { mutableStateOf("") }
  var credDomainInput by remember { mutableStateOf("") }
  var credElevatedChecked by remember { mutableStateOf(true) }
  var credSaveChecked by remember { mutableStateOf(true) }
  var pendingCreateAfterCred by remember { mutableStateOf<PendingTerminalCreate?>(null) }

  val pollJobs = remember { mutableMapOf<String, Job>() }
  val activeStreamHandle = remember { mutableMapOf<String, Long>() }
  val recentlyKilledSessionIds = remember { mutableSetOf<String>() }
  val paneDims = remember { mutableMapOf<String, Pair<Int, Int>>() }
  val sessionMap = remember { mutableMapOf<String, TerminalSession>() }
  val latestProfile by rememberUpdatedState(profile)
  val latestTunnelHandle by rememberUpdatedState(tunnelHandle)
  val latestSettings by rememberUpdatedState(settings)
  val latestActiveTabId by rememberUpdatedState(activeTabId)
  var pinchStartFontSizeDp by remember { mutableIntStateOf(0) }
  val pointerController = remember { PointerCaptureController(desktopWidth = 1080, desktopHeight = 1920) }
  val scancodeTranslator = remember { TerminalScancodeTranslator() }

  val a11yEnabled by RdpInputSessionBridge.accessibilityServiceRunning.collectAsStateWithLifecycle()
  val a11yBypassed by RdpInputSessionBridge.accessibilityBypassed.collectAsStateWithLifecycle()
  var multiControlEnabled by remember { mutableStateOf(false) }
  val lifecycleOwner = LocalLifecycleOwner.current
  DisposableEffect(lifecycleOwner, context) {
    fun refreshA11y() {
      RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(context))
      multiControlEnabled = RdpAccessibilityService.isSamsungMultiControlEnabled(context)
    }
    refreshA11y()
    val observer = LifecycleEventObserver { _, event ->
      if (event == Lifecycle.Event.ON_RESUME) {
        refreshA11y()
        termViewRef?.setTerminalCursorBlinkerState(true, true)
      } else if (event == Lifecycle.Event.ON_PAUSE) {
        termViewRef?.setTerminalCursorBlinkerState(false, false)
      }
    }
    lifecycleOwner.lifecycle.addObserver(observer)
    onDispose {
      lifecycleOwner.lifecycle.removeObserver(observer)
    }
  }

  fun sendBytesToActive(bytes: ByteArray) {
    val active = tabs.firstOrNull { it.localId == activeTabId } ?: return
    if (active.termHandle <= 0L || bytes.isEmpty()) return
    scope.launch(Dispatchers.IO) {
      tunnelManager.terminalWriteBytes(active.termHandle, bytes)
    }
  }

  fun sendUtf8ToActive(text: String) {
    if (text.isEmpty()) return
    sendBytesToActive(text.toByteArray(StandardCharsets.UTF_8))
  }

  fun syncInlineEditorToCompose() {
    editingTabTitleText = inlineTitleEditor.text
    inlineTitleCursor = inlineTitleEditor.cursor
    inlineTitleAnchor = inlineTitleEditor.anchor
  }

  fun readClipboardText(): String {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
    return cm?.primaryClip?.getItemAt(0)?.coerceToText(context)?.toString().orEmpty()
  }

  fun writeClipboardText(txt: String) {
    if (txt.isEmpty()) return
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
    cm?.setPrimaryClip(ClipData.newPlainText("terminal", txt))
  }

  fun commitTextToActiveInput(text: String) {
    if (text.isEmpty()) return
    if (latestIsUnifiedInlineTitleEditing) {
      inlineTitleEditor.insertText(text)
      syncInlineEditorToCompose()
    } else {
      sendUtf8ToActive(text)
    }
  }

  val rimeController = remember {
    TerminalRimeInputController(
      engine = NativeRimeBridge,
      onModeChanged = { _, asciiPunct ->
        if (latestSettings.rimeAsciiPunct != asciiPunct) {
          val next = latestSettings.copy(rimeAsciiPunct = asciiPunct)
          termViewRef?.post { updateSettings(next) }
        }
      },
      onCommitAsync = { text ->
        if (text.isNotEmpty()) {
          commitTextToActiveInput(text)
        }
      },
    )
  }
  val rimeUiState by rimeController.uiState.collectAsStateWithLifecycle()
  var cursorAnchorLeftPx by remember { mutableIntStateOf(0) }
  var cursorAnchorTopPx by remember { mutableIntStateOf(0) }
  var cursorAnchorBottomPx by remember { mutableIntStateOf(0) }

  LaunchedEffect(settings.builtinChineseImeEnabled) {
    rimeController.enabled = settings.builtinChineseImeEnabled
    if (!settings.builtinChineseImeEnabled) {
      rimeController.cancelComposition()
      return@LaunchedEffect
    }
    if (rimeUiState.ready || rimeUiState.loading) return@LaunchedEffect
    rimeController.markLoading(true)
    val dirs = RimeAssetManager.ensureExtracted(context)
    if (dirs == null) {
      rimeController.markLoading(false, "词库资源缺失")
      return@LaunchedEffect
    }
    val ok = withContext(Dispatchers.IO) {
      NativeRimeBridge.initialize(
        sharedDataDir = dirs.sharedDir.absolutePath,
        userDataDir = dirs.userDir.absolutePath,
        prebuiltDataDir = dirs.prebuiltDir.absolutePath,
        stagingDir = dirs.stagingDir.absolutePath,
        fullCheck = false,
      )
    }
    if (ok) {
      rimeController.attachInitializedEngine(
        initialSchemaId = latestSettings.rimeSchemaId,
        initialChineseMode = false,
        initialAsciiPunct = latestSettings.rimeAsciiPunct,
      )
    } else {
      rimeController.markLoading(false, "输入法引擎初始化失败")
    }
  }
  LaunchedEffect(rimeUiState.ready, settings.rimeSchemaId) {
    if (rimeUiState.ready && rimeUiState.schemaId != settings.rimeSchemaId) {
      rimeController.selectSchema(settings.rimeSchemaId)
    }
  }
  LaunchedEffect(rimeUiState.ready, settings.rimeAsciiPunct) {
    if (rimeUiState.ready && rimeUiState.asciiPunct != settings.rimeAsciiPunct) {
      rimeController.setAsciiPunct(settings.rimeAsciiPunct)
    }
  }
  DisposableEffect(rimeController) {
    onDispose {
      rimeController.release()
    }
  }

  val finishEditTabTitleRef = remember { arrayOf<((Boolean) -> Unit)?>(null) }

  fun dispatchHardwareScancode(
    sc: com.ldq.rdp.input.RdpScancode,
    isDown: Boolean,
    numLockOverride: Boolean? = null,
  ) {
    val isModOrLock = RimeKeysym.isShiftScancode(sc) ||
      RimeKeysym.isCtrlScancode(sc) ||
      RimeKeysym.isAltScancode(sc) ||
      RimeKeysym.isMetaScancode(sc) ||
      RimeKeysym.isCapsLockScancode(sc) ||
      (!sc.extended && sc.code == 0x45)
    when (val res = rimeController.onScancodeEvent(sc, isDown, numLockOverride = numLockOverride)) {
      is RimeKeyResult.Consumed -> {
        if (isModOrLock) {
          scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
        }
        val committed = res.commitText
        if (!committed.isNullOrEmpty()) {
          commitTextToActiveInput(committed)
        }
      }
      RimeKeyResult.PassThrough -> {
        if (latestIsUnifiedInlineTitleEditing) {
          scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
          if (isModOrLock) return
          val mods = scancodeTranslator.currentModifiers()
          val action = inlineTitleEditor.handleScancode(
            sc = sc,
            isDown = isDown,
            shift = mods.shift,
            ctrl = mods.ctrl,
            alt = mods.alt,
            meta = mods.win,
            capsLock = scancodeTranslator.isCapsLockOn(),
            numLock = numLockOverride ?: scancodeTranslator.isNumLockOn(),
          )
          when (action) {
            InlineTitleKeyAction.Ignored -> Unit
            InlineTitleKeyAction.Handled -> syncInlineEditorToCompose()
            InlineTitleKeyAction.Commit -> finishEditTabTitleRef[0]?.invoke(true)
            InlineTitleKeyAction.Cancel -> finishEditTabTitleRef[0]?.invoke(false)
            is InlineTitleKeyAction.Copy -> writeClipboardText(action.text)
            is InlineTitleKeyAction.Cut -> {
              writeClipboardText(action.text)
              syncInlineEditorToCompose()
            }
            InlineTitleKeyAction.RequestPaste -> {
              val pasted = readClipboardText()
              if (pasted.isNotEmpty()) {
                inlineTitleEditor.insertText(pasted)
                syncInlineEditorToCompose()
              }
            }
          }
        } else {
          val bytes = scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
          if (bytes.isNotEmpty()) {
            sendBytesToActive(bytes)
          }
        }
      }
    }
  }

  val accessoryKeyController = remember {
    AccessoryKeyController(
      sendKey = { sc, isDown ->
        val bytes = scancodeTranslator.onScancodeEvent(sc, isDown = isDown)
        if (bytes.isNotEmpty()) sendBytesToActive(bytes)
      },
      sendText = { txt ->
        sendUtf8ToActive(txt)
      },
      onCtrlAltDel = null,
      onHeldModifiersChanged = { next ->
        heldModifiers = next
      },
    )
  }

  val pcKeyboardController = remember {
    VirtualPcKeyboardController(
      sendKey = { sc, isDown, numLockOn ->
        dispatchHardwareScancode(sc, isDown, numLockOverride = numLockOn)
      },
      onCtrlAltDel = null,
      onStateChanged = { next ->
        pcKeyboardVisualState = next
      },
    )
  }

  fun showSystemIme(show: Boolean) {
    val tv = termViewRef ?: return
    tv.setAllowSystemIme(show)
    val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
    if (show) {
      tv.requestFocus()
      tv.post { imm?.showSoftInput(tv, InputMethodManager.SHOW_IMPLICIT) }
    } else {
      imm?.hideSoftInputFromWindow(tv.windowToken, 0)
      if (settings.usePointerCapture) {
        touchOverlayRef?.requestFocus()
      }
    }
  }

  fun setKeyboardMode(target: ActiveScreenKeyboardMode) {
    if (activeKeyboardMode == target) {
      if (target == ActiveScreenKeyboardMode.SYSTEM_IME) {
        showSystemIme(true)
      }
      return
    }
    if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME && target != ActiveScreenKeyboardMode.SYSTEM_IME) {
      accessoryKeyController.releaseAll()
      heldModifiers = SoftKeyboardHeldModifiers()
      showSystemIme(false)
    }
    if (activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD && target != ActiveScreenKeyboardMode.PC_KEYBOARD) {
      pcKeyboardController.releaseAll()
    }
    scancodeTranslator.resetModifiers()
    activeKeyboardMode = target
    when (target) {
      ActiveScreenKeyboardMode.SYSTEM_IME -> {
        rimeController.cancelComposition()
        showSystemIme(true)
      }
      ActiveScreenKeyboardMode.PC_KEYBOARD -> {
        showSystemIme(false)
        termViewRef?.requestFocus()
      }
      ActiveScreenKeyboardMode.NONE -> showSystemIme(false)
    }
  }

  // Track real soft-keyboard IME height (ignore <80dp OS hardware-keyboard floating indicator pills)
  val imeBottomPx = WindowInsets.ime.getBottom(density)
  val navBarRawBottomPx = WindowInsets.navigationBars.getBottom(density)
  val gestureRawBottomPx = WindowInsets.mandatorySystemGestures.getBottom(density)
  // On gesture-bar devices (e.g. Samsung OneUI) navigationBars.bottom is 0 while mandatorySystemGestures covers the handle.
  // Add a compact clearance spacer so the bottom terminal row stays centered between the rule and screen bottom without hitting the handle.
  val navBottomPx = if (navBarRawBottomPx > 0) {
    navBarRawBottomPx
  } else if (gestureRawBottomPx > 0) {
    minOf(gestureRawBottomPx, with(density) { 5.dp.roundToPx() })
  } else {
    0
  }
  val statusTopPx = WindowInsets.statusBars.getTop(density)
  val tabBarHeightPx = with(density) { 44.dp.roundToPx() }
  val realSoftImeThresholdPx = with(density) { 80.dp.roundToPx() }
  var imeMaxBottomPx by remember { mutableFloatStateOf(0f) }
  var prevImeBottomPx by remember { mutableFloatStateOf(0f) }
  val imeBottomFloatPx = imeBottomPx.toFloat()
  val isImeVisible = (imeBottomPx - navBottomPx) > realSoftImeThresholdPx
  if (isImeVisible && imeBottomFloatPx > imeMaxBottomPx) imeMaxBottomPx = imeBottomFloatPx
  val imeSourceBottomPx = remember(imeBottomPx) { if (prevImeBottomPx > imeBottomFloatPx) imeMaxBottomPx else 0f }
  LaunchedEffect(imeBottomFloatPx) { prevImeBottomPx = imeBottomFloatPx }
  val imePhase = ImeViewportPanCalculator.resolveImeInsetsPhase(
    imeBottomPx = imeBottomFloatPx,
    imeTargetBottomPx = if (isImeVisible) imeMaxBottomPx else 0f,
    imeSourceBottomPx = imeSourceBottomPx,
    rememberedOpenImeHeightPx = imeMaxBottomPx,
    prevImeBottomPx = prevImeBottomPx,
  )
  val imeEngaged = isImeVisible || imePhase.isOpening

  // Keep activeKeyboardMode aligned if user hides system IME via OS Back gesture
  val latestImeBottomPx by rememberUpdatedState(imeBottomPx)
  var wasSystemImeVisiblyOpen by remember { mutableStateOf(false) }
  LaunchedEffect(isImeVisible, activeKeyboardMode) {
    if (isImeVisible) {
      wasSystemImeVisiblyOpen = true
    } else if (wasSystemImeVisiblyOpen && activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
      wasSystemImeVisiblyOpen = false
      delay(120L)
      if ((latestImeBottomPx - navBottomPx) <= realSoftImeThresholdPx &&
        activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME
      ) {
        setKeyboardMode(ActiveScreenKeyboardMode.NONE)
      }
    }
  }

  var rememberedAccessoryHeightPx by remember { mutableIntStateOf(0) }
  val defaultAccessoryHeightPx = with(density) { 40.dp.roundToPx() }
  val showAccessoryBar =
    (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME || ((imeEngaged || imePhase.isClosing) && activeKeyboardMode != ActiveScreenKeyboardMode.PC_KEYBOARD)) &&
      !toolbarExpanded
  val accessoryRevealFraction = when {
    isImeVisible || imePhase.isOpening || imePhase.isClosing -> imePhase.progress.coerceIn(0f, 1f)
    activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME -> 1f
    else -> 0f
  }

  val pcKeyboardEngaged = activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD && !toolbarExpanded
  var rememberedPcKeyboardHeightPx by remember { mutableIntStateOf(0) }
  val defaultPcKeyboardHeightPx = with(density) { 276.dp.roundToPx() }
  val currentPcKeyboardHeightPx = (rememberedPcKeyboardHeightPx.takeIf { it > 0 } ?: defaultPcKeyboardHeightPx).toFloat()
  val pcKeyboardRevealAnim = remember { Animatable(0f) }
  LaunchedEffect(pcKeyboardEngaged) {
    if (pcKeyboardEngaged) {
      pcKeyboardRevealAnim.animateTo(
        targetValue = 1f,
        animationSpec = tween(durationMillis = 180, easing = FastOutSlowInEasing),
      )
    } else if (pcKeyboardRevealAnim.value > 0f) {
      pcKeyboardRevealAnim.animateTo(
        targetValue = 0f,
        animationSpec = tween(durationMillis = 160, easing = FastOutSlowInEasing),
      )
    }
  }
  val showPcKeyboard = (pcKeyboardEngaged || pcKeyboardRevealAnim.value > 0.001f) && !toolbarExpanded
  val isAnyKeyboardOpen =
    activeKeyboardMode != ActiveScreenKeyboardMode.NONE || isImeVisible

  val effectiveKeyboardBottomPx = maxOf(
    if (isImeVisible || imePhase.isOpening) imeBottomPx + (rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx) else 0,
    if (showPcKeyboard) (currentPcKeyboardHeightPx * pcKeyboardRevealAnim.value.coerceIn(0f, 1f)).roundToInt() else 0,
  )
  val overlapOverViewportPx = (effectiveKeyboardBottomPx - navBottomPx).coerceAtLeast(0)

  LaunchedEffect(toolbarExpanded, showShortcutEditor, showGestureGuide, showCredDialog, pcKeyboardEngaged) {
    if (!pcKeyboardEngaged || toolbarExpanded || showShortcutEditor || showGestureGuide || showCredDialog) {
      pcKeyboardController.releaseAll()
    }
    if (toolbarExpanded || showShortcutEditor || showGestureGuide || showCredDialog) {
      accessoryKeyController.releaseAll()
    }
  }

  fun copyTextToClipboard(txt: String, notify: Boolean = true) {
    if (txt.isEmpty()) return
    writeClipboardText(txt)
    if (notify) {
      Toast.makeText(context, "已复制选中文本", Toast.LENGTH_SHORT).show()
    }
  }

  fun pasteClipboardToActive() {
    val txt = readClipboardText()
    if (txt.isEmpty()) {
      Toast.makeText(context, "剪贴板为空", Toast.LENGTH_SHORT).show()
      return
    }
    if (latestIsUnifiedInlineTitleEditing) {
      inlineTitleEditor.insertText(txt)
      syncInlineEditorToCompose()
      return
    }
    val active = activeTabId?.let { sessionMap[it] }
    if (active?.emulator != null) {
      active.emulator.paste(txt)
    } else {
      sendUtf8ToActive(txt)
    }
  }

  fun copySelectionFromTerminal() {
    val cleaned = termViewRef?.selectedText.orEmpty()
    if (cleaned.isNotEmpty()) {
      copyTextToClipboard(cleaned)
    } else {
      Toast.makeText(context, "当前未选中文本", Toast.LENGTH_SHORT).show()
    }
    termViewRef?.clearSelection()
    selectionText = ""
    showQuickActionPill = false
  }

  fun detachAllAndExit() {
    rimeController.cancelComposition()
    touchOverlayRef?.shutdownBeforeDetach()
    setKeyboardMode(ActiveScreenKeyboardMode.NONE)
    pollJobs.values.forEach { it.cancel() }
    pollJobs.clear()
    activeStreamHandle.clear()
    sessionMap.values.forEach { it.finishIfRunning() }
    sessionMap.clear()
    val handles = tabs.map { it.termHandle }.filter { it > 0L }
    if (handles.isNotEmpty()) {
      kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
        handles.forEach { h -> tunnelManager.terminalClose(h, kill = false) }
      }
    }
    onClose()
  }

  val latestHasPhysicalMouse by rememberUpdatedState(hasPhysicalMouse)
  val latestActiveKeyboardMode by rememberUpdatedState(activeKeyboardMode)
  val latestIsAnyKeyboardOpen by rememberUpdatedState(isAnyKeyboardOpen)
  val latestModalSuspendsCapture by rememberUpdatedState(
    menuExpanded || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide,
  )

  fun restoreFocusAfterTitleEdit(closingPcKeyboard: Boolean = false) {
    val overlay = touchOverlayRef
    val keepOverlayCapture =
      latestActiveKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME &&
        latestSettings.usePointerCapture &&
        latestHasPhysicalMouse &&
        !latestModalSuspendsCapture &&
        (!latestIsAnyKeyboardOpen || closingPcKeyboard)
    if (keepOverlayCapture && overlay != null) {
      if (!overlay.hasFocus()) overlay.requestFocus()
      if (!overlay.hasPointerCapture()) {
        overlay.requestPointerCaptureIfEligible("tab_rename_done")
      }
    } else if (!closingPcKeyboard) {
      termViewRef?.requestFocus()
    }
  }

  BackHandler {
    when {
      editingTabId != null -> {
        if (latestIsUnifiedInlineTitleEditing && rimeUiState.isComposing) {
          rimeController.cancelComposition()
        } else {
          val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
          val wasSysIme = latestUseSystemImeForTabRename
          editingTabId = null
          imeWasVisibleWhileEditingTab = false
          val closePcKb = openedPcKeyboardForTabRename
          openedPcKeyboardForTabRename = false
          rimeController.cancelComposition()
          if (closePcKb && activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD) {
            setKeyboardMode(ActiveScreenKeyboardMode.NONE)
          } else if (wasSysIme && activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME) {
            imm?.hideSoftInputFromWindow(hostView.windowToken, 0)
            softwareKeyboardController?.hide()
          }
          restoreFocusAfterTitleEdit(closingPcKeyboard = closePcKb)
        }
      }
      toolbarExpanded -> toolbarExpanded = false
      isAnyKeyboardOpen -> setKeyboardMode(ActiveScreenKeyboardMode.NONE)
      selectionText.isNotEmpty() || showQuickActionPill -> {
        selectionText = ""
        showQuickActionPill = false
        termViewRef?.clearSelection()
      }
      else -> detachAllAndExit()
    }
  }

  DisposableEffect(Unit) {
    onDispose {
      touchOverlayRef?.shutdownBeforeDetach()
      touchOverlayRef = null
      pollJobs.values.forEach { it.cancel() }
      pollJobs.clear()
      sessionMap.values.forEach { it.finishIfRunning() }
      sessionMap.clear()
      val handles = tabs.map { it.termHandle }.filter { it > 0L }
      if (handles.isNotEmpty()) {
        kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
          handles.forEach { h -> tunnelManager.terminalClose(h, kill = false) }
        }
      }
      termViewRef?.setTerminalCursorBlinkerState(false, false)
      termViewRef = null
    }
  }

  fun updateTab(localId: String, transform: (AndroidTerminalTab) -> AndroidTerminalTab) {
    val idx = tabs.indexOfFirst { it.localId == localId }
    if (idx >= 0) {
      tabs[idx] = transform(tabs[idx])
    }
  }

  fun finishEditTabTitle(commit: Boolean) {
    val targetId = editingTabId ?: return
    val rawText = if (latestUseSystemImeForTabRename) editingTabTitleText else inlineTitleEditor.text
    val shouldClosePcKb = openedPcKeyboardForTabRename
    val wasSystemImeRename = latestUseSystemImeForTabRename
    openedPcKeyboardForTabRename = false
    editingTabId = null
    imeWasVisibleWhileEditingTab = false
    rimeController.cancelComposition()
    if (commit) {
      val trimmed = rawText.trim()
      val tab = tabs.firstOrNull { it.localId == targetId }
      if (tab != null) {
        if (trimmed.isEmpty()) {
          updateTab(targetId) { it.copy(customTitle = null, title = it.autoTitle) }
          if (tab.sessionId.isNotBlank()) {
            customTitleCache.remove(tab.sessionId)
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, tab.sessionId, null)
          }
        } else {
          updateTab(targetId) { it.copy(customTitle = trimmed, title = trimmed) }
          if (tab.sessionId.isNotBlank()) {
            customTitleCache[tab.sessionId] = trimmed
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, tab.sessionId, trimmed)
          }
        }
        val h = latestTunnelHandle
        val sid = tab.sessionId
        if (sid.isNotBlank() && h > 0L) {
          scope.launch {
            val resp = withContext(Dispatchers.IO) { tunnelManager.terminalRename(h, sid, trimmed) }
            val updated = resp.session
            if (resp.ok && updated != null && updated.title.isNotBlank()) {
              updateTab(targetId) { cur ->
                if (trimmed.isEmpty() || !updated.customTitle) {
                  customTitleCache.remove(sid)
                  saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, null)
                  cur.copy(autoTitle = updated.title, customTitle = null, title = updated.title)
                } else {
                  customTitleCache[sid] = updated.title
                  saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, updated.title)
                  cur.copy(customTitle = updated.title, title = updated.title)
                }
              }
            }
          }
        }
      }
    }
    if (shouldClosePcKb && activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD) {
      setKeyboardMode(ActiveScreenKeyboardMode.NONE)
    } else if (wasSystemImeRename && activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME) {
      val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      imm?.hideSoftInputFromWindow(hostView.windowToken, 0)
      softwareKeyboardController?.hide()
    }
    restoreFocusAfterTitleEdit(closingPcKeyboard = shouldClosePcKb)
  }
  finishEditTabTitleRef[0] = ::finishEditTabTitle

  fun getOrCreateSession(localId: String): TerminalSession {
    return sessionMap.getOrPut(localId) {
      val client = object : TerminalSessionClient {
        override fun onTextChanged(changedSession: TerminalSession) {
          if (latestActiveTabId == localId) {
            scancodeTranslator.applicationCursorKeys = changedSession.emulator?.isCursorKeysApplicationMode == true
            termViewRef?.onScreenUpdated()
          }
        }

        override fun onTitleChanged(changedSession: TerminalSession) {
          val nextTitle = changedSession.title?.trim().orEmpty()
          if (nextTitle.isNotEmpty()) {
            updateTab(localId) { cur ->
              if (cur.customTitle.isNullOrBlank() && cur.termHandle == 0L) {
                cur.copy(autoTitle = nextTitle, title = nextTitle)
              } else {
                cur.copy(autoTitle = nextTitle)
              }
            }
          }
        }

        override fun onSessionFinished(finishedSession: TerminalSession) = Unit

        override fun onCopyTextToClipboard(session: TerminalSession, text: String?) {
          if (!text.isNullOrEmpty()) copyTextToClipboard(text)
        }

        override fun onPasteTextFromClipboard(session: TerminalSession?) {
          pasteClipboardToActive()
        }

        override fun onBell(session: TerminalSession) = Unit

        override fun onColorsChanged(session: TerminalSession) {
          if (latestActiveTabId == localId) {
            termViewRef?.invalidate()
          }
        }

        override fun onTerminalCursorStateChange(state: Boolean) {
          if (latestActiveTabId == localId) {
            termViewRef?.setTerminalCursorBlinkerState(state, true)
          }
        }

        override fun setTerminalShellPid(session: TerminalSession, pid: Int) = Unit

        override fun getTerminalCursorStyle(): Int = cursorStyleToTermuxInt(latestSettings.cursorStyle)

        override fun logError(tag: String?, message: String?) = Unit
        override fun logWarn(tag: String?, message: String?) = Unit
        override fun logInfo(tag: String?, message: String?) = Unit
        override fun logDebug(tag: String?, message: String?) = Unit
        override fun logVerbose(tag: String?, message: String?) = Unit
        override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = Unit
        override fun logStackTrace(tag: String?, e: Exception?) = Unit
        override fun hasLogLevelDebug(): Boolean = false
        override fun hasLogLevelVerbose(): Boolean = false
      }
      val transport = object : TerminalSession.RemoteTransport {
        override fun sendToRemote(data: ByteArray, offset: Int, count: Int) {
          val tab = tabs.firstOrNull { it.localId == localId } ?: return
          if (tab.termHandle <= 0L || count <= 0) return
          val slice = if (offset == 0 && count == data.size) data.copyOf() else data.copyOfRange(offset, offset + count)
          accessoryKeyController.flushPendingModifiers()
          val finalBytes = scancodeTranslator.applyModifiersToBytes(
            raw = slice,
            extraHeld = accessoryKeyController.currentHeldModifiers(),
          )
          val th = tab.termHandle
          scope.launch(Dispatchers.IO) {
            tunnelManager.terminalWriteBytes(th, finalBytes)
          }
        }

        override fun resizeRemote(columns: Int, rows: Int, cellWidthPixels: Int, cellHeightPixels: Int) {
          val c = columns.coerceIn(20, 500)
          val r = rows.coerceIn(5, 200)
          val prev = paneDims[localId]
          if (prev == c to r) return
          paneDims[localId] = c to r
          val tab = tabs.firstOrNull { it.localId == localId } ?: return
          if (tab.termHandle > 0L) {
            val th = tab.termHandle
            scope.launch(Dispatchers.IO) {
              tunnelManager.terminalResize(th, c, r)
            }
          }
        }
      }
      TerminalSession(2500, client, transport)
    }
  }

  fun attachSessionToView(localId: String) {
    val tv = termViewRef ?: return
    val session = getOrCreateSession(localId)
    tv.attachSession(session)
    tv.applyColorSchemeToSession(session)
    session.emulator?.setLockCursorStyle(true)
    tv.setCursorStyleCode(cursorStyleToTermuxInt(latestSettings.cursorStyle))
    tv.setTerminalCursorBlinkerState(true, true)
    scancodeTranslator.applicationCursorKeys = session.emulator?.isCursorKeysApplicationMode == true
  }

  fun activateTab(localId: String) {
    if (editingTabId != null && editingTabId != localId) {
      finishEditTabTitle(commit = true)
    }
    rimeController.cancelComposition()
    activeTabId = localId
    selectionText = ""
    showQuickActionPill = false
    termViewRef?.clearSelection()
    attachSessionToView(localId)
  }

  fun beginEditTabTitle(tab: AndroidTerminalTab) {
    if (editingTabId == tab.localId) return
    if (editingTabId != null) {
      finishEditTabTitle(commit = true)
    }
    if (activeTabId != tab.localId) {
      activateTab(tab.localId)
    }
    rimeController.cancelComposition()
    val initial = tab.customTitle?.ifBlank { tab.title } ?: tab.title
    inlineTitleEditor.reset(initial, selectAll = true)
    syncInlineEditorToCompose()
    imeWasVisibleWhileEditingTab = false
    editingTabClearNonce = 0
    suppressViewportMouseUpAfterTitleDismiss = false
    editingTabId = tab.localId
    openedPcKeyboardForTabRename = false
    if (latestSettings.tapOpensKeyboard &&
      preferredScreenKeyboard == PreferredScreenKeyboard.PC &&
      activeKeyboardMode == ActiveScreenKeyboardMode.NONE
    ) {
      openedPcKeyboardForTabRename = true
      setKeyboardMode(ActiveScreenKeyboardMode.PC_KEYBOARD)
    }
  }

  fun switchRelativeTab(delta: Int) {
    if (tabs.size <= 1) return
    val curIdx = tabs.indexOfFirst { it.localId == activeTabId }.coerceAtLeast(0)
    val nextIdx = (curIdx + delta + tabs.size) % tabs.size
    activateTab(tabs[nextIdx].localId)
    termViewRef?.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
  }

  fun removeTabLocal(localId: String, exitIfEmpty: Boolean = true) {
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    sessionMap.remove(localId)?.finishIfRunning()
    paneDims.remove(localId)
    val idx = tabs.indexOfFirst { it.localId == localId }
    if (idx < 0) return
    tabs.removeAt(idx)
    if (tabs.isEmpty()) {
      activeTabId = null
      if (exitIfEmpty) detachAllAndExit()
      return
    }
    if (activeTabId == localId) {
      val nextIdx = idx.coerceAtMost(tabs.lastIndex)
      activateTab(tabs[nextIdx].localId)
    }
  }

  fun openCredPrompt(
    title: String,
    hint: String,
    defaultUser: String,
    elevated: Boolean,
    pendingCreate: PendingTerminalCreate?,
  ) {
    credDialogTitle = title
    credDialogHint = hint.ifBlank {
      "用于目标主机尚未登录桌面会话或切换账号时在后台登录（保持锁屏状态）。Microsoft 账户请使用账户密码，不支持 PIN。"
    }
    credUserInput = defaultUser.ifBlank {
      latestProfile.terminalUsername.ifBlank { latestProfile.username }
    }
    credPassInput = ""
    credDomainInput = latestProfile.terminalDomain.ifBlank { latestProfile.domain }
    credElevatedChecked = elevated
    credSaveChecked = true
    pendingCreateAfterCred = pendingCreate
    showCredDialog = true
  }

  fun startTabStream(
    localId: String,
    action: String,
    sessionId: String = "",
    shell: String = "",
    elevated: Boolean = true,
    lastSeq: Long = 0L,
    username: String = "",
    password: String = "",
    domain: String = "",
    forceLogon: Boolean = false,
  ) {
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    lateinit var launchedJob: Job
    launchedJob = scope.launch {
      val myJob = coroutineContext[Job]
      var curAction = action
      var curSessionId = sessionId
      var attempt = 0
      try {
        while (isActive) {
          val h = latestTunnelHandle
          if (h <= 0L) {
            updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
            return@launch
          }
          activeStreamHandle[localId] = h
          val dims = paneDims[localId] ?: (44 to 26)
          val effectiveLastSeq = if (curAction == "attach" && curSessionId.isNotBlank()) {
            tabs.firstOrNull { it.localId == localId }?.lastSeq ?: lastSeq
          } else {
            lastSeq
          }
          val effUser: String
          val effPass: String
          val effDomain: String
          if (username.isNotBlank() && password.isNotEmpty()) {
            effUser = username
            effPass = password
            effDomain = domain
          } else if (latestProfile.terminalUsername.isNotBlank() && latestProfile.terminalPassword.isNotEmpty()) {
            effUser = latestProfile.terminalUsername
            effPass = latestProfile.terminalPassword
            effDomain = latestProfile.terminalDomain
          } else if (latestProfile.username.isNotBlank() && latestProfile.password.isNotEmpty()) {
            effUser = latestProfile.username
            effPass = latestProfile.password
            effDomain = latestProfile.domain
          } else {
            effUser = ""
            effPass = ""
            effDomain = ""
          }

          val openRes = withContext(Dispatchers.IO) {
            tunnelManager.terminalOpen(
              tunnelHandle = h,
              action = curAction,
              sessionId = curSessionId,
              shell = shell,
              cols = dims.first,
              rows = dims.second,
              elevated = elevated,
              lastSeq = effectiveLastSeq,
              username = effUser,
              password = effPass,
              domain = effDomain,
              forceLogon = forceLogon,
              clientName = localDeviceName,
            )
          }

          if (!isActive) {
            if (openRes.termHandle > 0L) {
              kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
                tunnelManager.terminalClose(openRes.termHandle, kill = false)
              }
            }
            return@launch
          }

          if (!openRes.ok || openRes.termHandle <= 0L) {
            val code = openRes.resp.errorCode
            val errMsg = openRes.error.ifBlank { "打开远程终端失败" }
            when (TerminalReconnectPolicy.classifyOpenFailure(curAction, code)) {
              TerminalAttachFailureAction.PROMPT_CREDENTIALS -> {
                val tabNow = tabs.firstOrNull { it.localId == localId }
                if (tabNow != null && tabNow.sessionId.isBlank()) {
                  removeTabLocal(localId, exitIfEmpty = false)
                }
                val hostOsName = if (isDarwinHost) "macOS" else "Windows"
                openCredPrompt(
                  title = if (code == "auth_failed") "$hostOsName 登录验证失败" else "需要 $hostOsName 登录凭证",
                  hint = errMsg,
                  defaultUser = openRes.resp.defaultUser,
                  elevated = elevated,
                  pendingCreate = PendingTerminalCreate(
                    shell = shell,
                    elevated = elevated,
                    forceLogon = forceLogon,
                  ),
                )
                return@launch
              }
              TerminalAttachFailureAction.FATAL -> {
                if (code == "terminal_denied" || code == "unsupported_os") {
                  fatalError = errMsg
                  removeTabLocal(localId, exitIfEmpty = false)
                  return@launch
                }
                val session = getOrCreateSession(localId)
                attachSessionToView(localId)
                session.appendRemoteOutput("\r\n\u001B[31m[错误] $errMsg\u001B[0m\r\n".toByteArray(StandardCharsets.UTF_8))
                updateTab(localId) { it.copy(status = "error", termHandle = 0L) }
                return@launch
              }
              TerminalAttachFailureAction.MARK_EXITED -> {
                val msg = "\r\n\u001B[33m[该终端会话已在远程主机结束]\u001B[0m\r\n"
                getOrCreateSession(localId).markExited(-1, msg)
                updateTab(localId) { it.copy(status = "exited", termHandle = 0L, exitCode = -1) }
                return@launch
              }
              TerminalAttachFailureAction.RETRY -> {
                updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
                onTunnelSuspect()
                val waitMs = TerminalReconnectPolicy.attachRetryDelayMs(attempt)
                attempt = (attempt + 1).coerceAtMost(10)
                delay(waitMs)
                val tabNow = tabs.firstOrNull { it.localId == localId }
                if (tabNow == null || tabNow.status == "exited" || tabNow.sessionId.isBlank()) {
                  return@launch
                }
                if (latestTunnelHandle <= 0L) {
                  return@launch
                }
                continue
              }
            }
          }

          if (openRes.resp.availableShells.isNotEmpty()) {
            availableShells = openRes.resp.availableShells
          }
          val info = openRes.resp.session
          val th = openRes.termHandle
          val resolvedSid = info?.sessionId?.ifBlank { curSessionId } ?: curSessionId
          val pendingLocalRename = tabs.firstOrNull { it.localId == localId }?.let { cur ->
            if (cur.sessionId.isBlank() && !cur.customTitle.isNullOrBlank()) cur.customTitle else null
          }
          updateTab(localId) { cur ->
            val serverTitle = info?.title?.takeIf { it.isNotBlank() }
            val nextAuto = if (info?.customTitle == true) cur.autoTitle else (serverTitle ?: cur.autoTitle)
            val effectiveCustom = when {
              pendingLocalRename != null -> pendingLocalRename
              info?.customTitle == true && serverTitle != null -> serverTitle
              else -> null
            }
            if (resolvedSid.isNotBlank()) {
              if (effectiveCustom != null) {
                customTitleCache[resolvedSid] = effectiveCustom
                saveTerminalCustomTitle(uiPrefs, latestProfile.id, resolvedSid, effectiveCustom)
              } else {
                customTitleCache.remove(resolvedSid)
                saveTerminalCustomTitle(uiPrefs, latestProfile.id, resolvedSid, null)
              }
            }
            cur.copy(
              sessionId = resolvedSid,
              autoTitle = nextAuto,
              customTitle = effectiveCustom,
              title = effectiveCustom ?: (serverTitle ?: nextAuto),
              shell = info?.shell?.ifBlank { cur.shell } ?: cur.shell,
              elevated = info?.elevated ?: cur.elevated,
              status = "connected",
              termHandle = th,
              lastSeq = maxOf(cur.lastSeq, openRes.resp.replayBaseSeq),
            )
          }
          if (resolvedSid.isNotBlank() && pendingLocalRename != null && latestTunnelHandle > 0L) {
            scope.launch(Dispatchers.IO) {
              tunnelManager.terminalRename(h, resolvedSid, pendingLocalRename)
            }
          }

          val connectedAtMs = System.currentTimeMillis()
          var shouldReconnect = false
          while (isActive) {
            val ev = withContext(Dispatchers.IO) { tunnelManager.terminalPollEvent(th, 250) }
            if (!ev.hasEvent) continue
            when (ev.kind) {
              "data" -> {
                if (ev.seq > 0L) {
                  updateTab(localId) { cur ->
                    if (ev.seq > cur.lastSeq) cur.copy(lastSeq = ev.seq) else cur
                  }
                }
                if (ev.dataBase64.isNotEmpty()) {
                  val decoded = runCatching { Base64.getDecoder().decode(ev.dataBase64) }.getOrNull()
                  if (decoded != null && decoded.isNotEmpty()) {
                    getOrCreateSession(localId).appendRemoteOutput(decoded)
                  }
                }
              }
              "title" -> {
                if (ev.title.isNotBlank()) {
                  // Host suppresses OSC updates while customTitle is active, so every host title event is authoritative.
                  updateTab(localId) { cur ->
                    if (cur.customTitle != null) {
                      if (cur.sessionId.isNotBlank()) {
                        customTitleCache[cur.sessionId] = ev.title
                        saveTerminalCustomTitle(uiPrefs, latestProfile.id, cur.sessionId, ev.title)
                      }
                      cur.copy(customTitle = ev.title, title = ev.title)
                    } else {
                      cur.copy(autoTitle = ev.title, title = ev.title)
                    }
                  }
                }
              }
              "exit" -> {
                withContext(Dispatchers.IO) { tunnelManager.terminalClose(th, kill = false) }
                if (ev.exitCode == 0) {
                  removeTabLocal(localId, exitIfEmpty = true)
                } else {
                  val msg = "\r\n\u001B[90m[进程已退出，退出代码 ${ev.exitCode}]\u001B[0m\r\n"
                  getOrCreateSession(localId).markExited(ev.exitCode, msg)
                  updateTab(localId) { it.copy(status = "exited", termHandle = 0L, exitCode = ev.exitCode) }
                }
                return@launch
              }
              "closed" -> {
                withContext(Dispatchers.IO) { tunnelManager.terminalClose(th, kill = false) }
                val cur = tabs.firstOrNull { it.localId == localId }
                if (cur == null || cur.sessionId.isBlank() || cur.status == "exited") {
                  return@launch
                }
                updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
                onTunnelSuspect()
                attempt = if (System.currentTimeMillis() - connectedAtMs >= 3000L) 0 else (attempt + 1).coerceAtMost(10)
                delay(TerminalReconnectPolicy.attachRetryDelayMs(attempt))
                if (latestTunnelHandle <= 0L) {
                  return@launch
                }
                curAction = "attach"
                curSessionId = cur.sessionId
                shouldReconnect = true
                break
              }
            }
          }
          if (!shouldReconnect) {
            return@launch
          }
        }
      } catch (_: CancellationException) {
        // Detached or killed explicitly.
      } finally {
        if (pollJobs[localId] === myJob) {
          pollJobs.remove(localId)
          activeStreamHandle.remove(localId)
        }
      }
    }
    pollJobs[localId] = launchedJob
  }

  fun createNewTab(
    shell: String = "",
    elevated: Boolean = true,
    username: String = "",
    password: String = "",
    domain: String = "",
    forceLogon: Boolean = false,
  ) {
    fatalError = null
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val label = availableShells.firstOrNull { it.id.equals(shell, ignoreCase = true) }?.label
      ?: defaultShellLabel()
    val tab = AndroidTerminalTab(
      localId = localId,
      title = formatDefaultTitle(label, elevated),
      shell = shell,
      elevated = elevated,
      status = "connecting",
    )
    tabs.add(tab)
    activeTabId = localId
    getOrCreateSession(localId)
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[localId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    attachSessionToView(localId)
    if (tabs.any { it.localId == localId }) {
      startTabStream(
        localId = localId,
        action = "create",
        shell = shell,
        elevated = elevated,
        username = username,
        password = password,
        domain = domain,
        forceLogon = forceLogon,
      )
    }
  }

  fun attachExistingSession(info: RemoteTerminalSessionInfo) {
    if (info.sessionId.isBlank()) return
    val existing = tabs.firstOrNull { it.sessionId == info.sessionId }
    if (existing != null) {
      if (info.title.isNotBlank()) {
        updateTab(existing.localId) { cur ->
          if (info.customTitle) {
            customTitleCache[info.sessionId] = info.title
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, info.title)
            cur.copy(customTitle = info.title, title = info.title)
          } else {
            customTitleCache.remove(info.sessionId)
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
            cur.copy(autoTitle = info.title, customTitle = null, title = info.title)
          }
        }
      }
      activateTab(existing.localId)
      if ((existing.status == "reconnecting" || existing.status == "detached") && latestTunnelHandle > 0L) {
        startTabStream(
          localId = existing.localId,
          action = "attach",
          sessionId = existing.sessionId,
          shell = existing.shell,
          elevated = existing.elevated,
          lastSeq = existing.lastSeq,
        )
      }
      return
    }
    fatalError = null
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val defaultAutoTitle = info.title.ifBlank {
      formatDefaultTitle(info.shellLabel.ifBlank { defaultShellLabel() }, info.elevated)
    }
    val initialCustom = if (info.customTitle && info.title.isNotBlank()) info.title else null
    if (initialCustom != null) {
      customTitleCache[info.sessionId] = initialCustom
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, initialCustom)
    } else {
      customTitleCache.remove(info.sessionId)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
    }
    val tab = AndroidTerminalTab(
      localId = localId,
      sessionId = info.sessionId,
      title = initialCustom ?: defaultAutoTitle,
      autoTitle = defaultAutoTitle,
      customTitle = initialCustom,
      shell = info.shell,
      elevated = info.elevated,
      status = "connecting",
    )
    tabs.add(tab)
    activeTabId = localId
    getOrCreateSession(localId)
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[localId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    attachSessionToView(localId)
    if (tabs.any { it.localId == localId }) {
      startTabStream(
        localId = localId,
        action = "attach",
        sessionId = info.sessionId,
        shell = info.shell,
        elevated = info.elevated,
        lastSeq = 0L,
      )
    }
  }

  fun closeAndKillTab(localId: String) {
    val tab = tabs.firstOrNull { it.localId == localId } ?: return
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    val th = tab.termHandle
    val sid = tab.sessionId
    if (sid.isNotBlank()) {
      recentlyKilledSessionIds.add(sid)
      customTitleCache.remove(sid)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, null)
    }
    if (editingTabId == localId) {
      finishEditTabTitle(commit = false)
    }
    val h = latestTunnelHandle
    scope.launch(Dispatchers.IO) {
      if (th > 0L) {
        tunnelManager.terminalClose(th, kill = true)
      } else if (sid.isNotBlank() && h > 0L) {
        tunnelManager.terminalKill(h, sid)
      }
    }
    removeTabLocal(localId, exitIfEmpty = true)
  }

  fun syncRemoteSessionSilent(info: RemoteTerminalSessionInfo) {
    if (info.sessionId.isBlank()) return
    val existing = tabs.firstOrNull { it.sessionId == info.sessionId }
    if (existing != null) {
      if (editingTabId == existing.localId || info.title.isBlank()) return
      val nextCustom = if (info.customTitle) info.title else null
      if (existing.title == info.title && existing.customTitle == nextCustom) return
      updateTab(existing.localId) { cur ->
        if (nextCustom != null) {
          customTitleCache[info.sessionId] = nextCustom
          saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, nextCustom)
          cur.copy(customTitle = nextCustom, title = nextCustom)
        } else {
          customTitleCache.remove(info.sessionId)
          saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
          cur.copy(autoTitle = info.title, customTitle = null, title = info.title)
        }
      }
      return
    }
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val defaultAutoTitle = info.title.ifBlank {
      formatDefaultTitle(info.shellLabel.ifBlank { defaultShellLabel() }, info.elevated)
    }
    val initialCustom = if (info.customTitle && info.title.isNotBlank()) info.title else null
    if (initialCustom != null) {
      customTitleCache[info.sessionId] = initialCustom
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, initialCustom)
    } else {
      customTitleCache.remove(info.sessionId)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
    }
    tabs.add(
      AndroidTerminalTab(
        localId = localId,
        sessionId = info.sessionId,
        title = initialCustom ?: defaultAutoTitle,
        autoTitle = defaultAutoTitle,
        customTitle = initialCustom,
        shell = info.shell,
        elevated = info.elevated,
        status = "detached",
      ),
    )
  }

  fun applyRemoteSessionOrder(remoteSessions: List<RemoteTerminalSessionInfo>) {
    if (draggingTabId != null || remoteSessions.size < 2 || tabs.size < 2) return
    val rank = HashMap<String, Int>(remoteSessions.size)
    remoteSessions.forEachIndexed { idx, info ->
      if (info.sessionId.isNotBlank()) rank[info.sessionId] = idx
    }
    val defaultRank = remoteSessions.size
    val sorted = tabs.withIndex().sortedWith(
      compareBy(
        { indexed ->
          val sid = indexed.value.sessionId
          if (sid.isBlank()) defaultRank + 1 else (rank[sid] ?: defaultRank)
        },
        { indexed -> indexed.index },
      ),
    ).map { it.value }
    val changed = sorted.indices.any { sorted[it].localId != tabs[it].localId }
    if (changed) {
      tabs.clear()
      tabs.addAll(sorted)
    }
  }

  fun sendTabReorderToHost() {
    val h = latestTunnelHandle
    if (h <= 0L) return
    val ids = tabs.mapNotNull { it.sessionId.takeIf(String::isNotBlank) }
    if (ids.size < 2) return
    scope.launch(Dispatchers.IO) {
      tunnelManager.terminalReorder(h, ids)
    }
  }

  fun syncRemoteSessions(autoCreateIfEmpty: Boolean) {
    val h = latestTunnelHandle
    if (h <= 0L) return
    scope.launch {
      val listRes = withContext(Dispatchers.IO) { tunnelManager.terminalList(h) }
      if (!listRes.ok) {
        if (tabs.isEmpty()) {
          fatalError = listRes.error.ifBlank { "无法连接远程终端" }
        } else {
          Toast.makeText(context, listRes.error.ifBlank { "同步会话失败" }, Toast.LENGTH_SHORT).show()
        }
        return@launch
      }
      if (listRes.hostOs.isNotBlank()) {
        remoteHostOs = listRes.hostOs.trim().lowercase()
      }
      if (listRes.availableShells.isNotEmpty()) {
        availableShells = listRes.availableShells
      }
      val running = listRes.sessions.filter { it.state == "running" }
      if (running.isNotEmpty()) {
        running.forEach { attachExistingSession(it) }
        applyRemoteSessionOrder(running)
      } else if (autoCreateIfEmpty && tabs.isEmpty()) {
        createNewTab(elevated = defaultElevated)
      } else if (!autoCreateIfEmpty) {
        Toast.makeText(context, "当前没有其他后台运行中的终端会话", Toast.LENGTH_SHORT).show()
      }
    }
  }

  // Sync native TerminalView settings without resizing the viewport during IME/PC keyboard animations
  LaunchedEffect(termViewReady, activeColorScheme) {
    if (termViewReady) {
      termViewRef?.applyColorScheme(
        activeColorScheme.ansi16Argb,
        activeColorScheme.foregroundArgb,
        activeColorScheme.backgroundArgb,
        activeColorScheme.cursorArgb,
        activeColorScheme.accentArgb,
      )
    }
  }
  LaunchedEffect(termViewReady, settings.fontSizePx) {
    if (termViewReady && pinchStartFontSizeDp == 0) {
      termViewRef?.setFontSizeDp(settings.fontSizePx.toFloat())
    }
  }
  LaunchedEffect(termViewReady, settings.cursorStyle) {
    if (termViewReady) {
      termViewRef?.setCursorStyleCode(cursorStyleToTermuxInt(settings.cursorStyle))
    }
  }
  LaunchedEffect(
    termViewReady,
    settings.touchInputMode,
    settings.naturalScroll,
    settings.autoCopySelection,
  ) {
    if (termViewReady) {
      val nativeEnabled = settings.touchInputMode == TouchInputMode.DIRECT_TOUCH
      termViewRef?.apply {
        setNativeTouchEnabled(nativeEnabled)
        setNaturalScroll(settings.naturalScroll)
        setAutoCopySelection(settings.autoCopySelection)
      }
    }
  }
  LaunchedEffect(termViewReady, overlapOverViewportPx) {
    if (termViewReady) {
      termViewRef?.setBottomOverlapPx(overlapOverViewportPx)
    }
  }
  LaunchedEffect(termViewReady, activeKeyboardMode) {
    if (termViewReady) {
      val imeAllowed = activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME
      termViewRef?.setAllowSystemIme(imeAllowed)
    }
  }
  LaunchedEffect(
    settings.touchInputMode,
    settings.naturalScroll,
    settings.threeFingerDrag,
    settings.pointerAcceleration,
    settings.mouseSensitivity,
    settings.usePointerCapture,
    settings.physicalMouseSensitivity,
    hasPhysicalMouse,
  ) {
    touchOverlayRef?.updateConfig(
      mode = settings.touchInputMode,
      naturalScroll = settings.naturalScroll,
      threeFingerDrag = settings.threeFingerDrag,
      pointerAcceleration = settings.pointerAcceleration,
      touchpadSensitivity = settings.mouseSensitivity,
      usePointerCapture = settings.usePointerCapture,
      physicalMouseSensitivity = settings.physicalMouseSensitivity,
      physicalMouseConnected = hasPhysicalMouse,
    )
    if (settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD || hasPhysicalMouse) {
      cursorSuppressedByFinger = false
    }
    cursorOverlayRef?.setSuppressedByDirectTouch(
      settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && cursorSuppressedByFinger,
    )
  }

  // Suspend pointer capture only for true separate Android popup/dialog windows (▾ menu, AlertDialogs, System IME)
  // or when renaming a tab title with System IME (no physical keyboard + System IME preference).
  // Physical-keyboard & VirtualPcKeyboard renaming keep pointer capture and full keyboard interception active.
  val overlaySuspendsPointerCapture =
    menuExpanded || useSystemImeForTabRename || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide
  val latestOverlaySuspendsPointerCapture by rememberUpdatedState(overlaySuspendsPointerCapture)
  val blockPhysicalKeyboardIntercept by rememberUpdatedState(
    toolbarExpanded || useSystemImeForTabRename || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide ||
      activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME,
  )
  val latestInterceptSystemKeys by rememberUpdatedState(settings.interceptSystemKeys)
  val latestUsePointerCapture by rememberUpdatedState(settings.usePointerCapture)

  LaunchedEffect(touchOverlayRef, overlaySuspendsPointerCapture) {
    touchOverlayRef?.setOverlaySuspended(overlaySuspendsPointerCapture)
  }
  LaunchedEffect(touchOverlayRef, isAnyKeyboardOpen) {
    touchOverlayRef?.setAnyOnScreenKeyboardActive(isAnyKeyboardOpen)
  }
  val terminalInputSink = remember {
    object : RdpInputSessionBridge.InputSink {
      override fun sendKey(scancode: com.ldq.rdp.input.RdpScancode, isDown: Boolean) {
        dispatchHardwareScancode(scancode, isDown)
      }

      override fun handlesAltTab(): Boolean = true

      override fun onAltTab(reverse: Boolean): Boolean {
        val delta = if (reverse) -1 else +1
        val posted = termViewRef?.post { switchRelativeTab(delta) } == true
        if (!posted) {
          scope.launch { switchRelativeTab(delta) }
        }
        return true
      }
    }
  }

  LaunchedEffect(settings.interceptSystemKeys) {
    RdpInputSessionBridge.setInterceptSystemKeysForSink(terminalInputSink, settings.interceptSystemKeys)
  }

  var terminalHostResumed by remember { mutableStateOf(true) }
  var wasSystemImeTabRename by remember { mutableStateOf(false) }

  LaunchedEffect(useSystemImeForTabRename, isImeVisible) {
    if (!useSystemImeForTabRename) {
      imeWasVisibleWhileEditingTab = false
    } else if (isImeVisible) {
      imeWasVisibleWhileEditingTab = true
    } else if (imeWasVisibleWhileEditingTab) {
      // Closing the soft keyboard exits System-IME tab rename so focus recovers immediately.
      imeWasVisibleWhileEditingTab = false
      finishEditTabTitle(commit = true)
    }
  }

  LaunchedEffect(editingTabId, useSystemImeForTabRename) {
    if (editingTabId != null) {
      if (useSystemImeForTabRename) wasSystemImeTabRename = true
    } else if (wasSystemImeTabRename) {
      wasSystemImeTabRename = false
      if (terminalHostResumed && latestUsePointerCapture && !overlaySuspendsPointerCapture && !isAnyKeyboardOpen) {
        delay(60L)
        touchOverlayRef?.requestPointerCaptureIfEligible("tab_rename_done")
      }
    }
  }

  LaunchedEffect(isUnifiedInlineTitleEditing) {
    if (isUnifiedInlineTitleEditing) {
      inlineTitleEditor.syncFromExternal(editingTabTitleText)
      syncInlineEditorToCompose()
    }
  }

  fun attachTerminalInputBridge(forceAttach: Boolean = true) {
    RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(context))
    multiControlEnabled = RdpAccessibilityService.isSamsungMultiControlEnabled(context)
    if (forceAttach || !RdpInputSessionBridge.isSinkAttached(terminalInputSink)) {
      RdpInputSessionBridge.attachSink(
        sink = terminalInputSink,
        interceptKeys = latestInterceptSystemKeys,
        isWindowFocused = {
          terminalHostResumed && !blockPhysicalKeyboardIntercept
        },
        onEmergencyRelease = {
          rimeController.resetModifiersAndCancelComposition()
          touchOverlayRef?.releasePointerCaptureByUser("ctrl_alt_hotkey")
        },
      )
    }
    RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, terminalHostResumed)
  }

  DisposableEffect(lifecycleOwner, terminalInputSink) {
    terminalHostResumed = lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
    if (terminalHostResumed) {
      attachTerminalInputBridge(forceAttach = true)
    }
    val lifecycleObserver = LifecycleEventObserver { _, event ->
      when (event) {
        Lifecycle.Event.ON_RESUME -> {
          terminalHostResumed = true
          attachTerminalInputBridge(forceAttach = true)
        }
        Lifecycle.Event.ON_PAUSE -> {
          terminalHostResumed = false
          RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, false)
        }
        else -> Unit
      }
    }
    lifecycleOwner.lifecycle.addObserver(lifecycleObserver)

    TerminalActivityInputBridge.onGenericMotionEvent = { ev ->
      terminalHostResumed && touchOverlayRef?.dispatchActivityGenericMotionEvent(ev) == true
    }
    TerminalActivityInputBridge.onKeyEvent = { ev ->
      val isKeyboardSource = (ev.source and InputDevice.SOURCE_KEYBOARD) != 0
      if (terminalHostResumed && isKeyboardSource && ev.device?.isVirtual != true) {
        if (!RdpInputSessionBridge.isSinkAttached(terminalInputSink)) {
          attachTerminalInputBridge(forceAttach = true)
        }
        if (!blockPhysicalKeyboardIntercept) {
          RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, true)
        }
        RdpInputSessionBridge.handlePhysicalKeyEvent(ev, sourceTag = "Activity")
      } else {
        false
      }
    }
    TerminalActivityInputBridge.onWindowFocusChanged = { hasFocus ->
      if (hasFocus && terminalHostResumed) {
        attachTerminalInputBridge(forceAttach = false)
      } else {
        RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, hasFocus)
      }
      if (hasFocus && terminalHostResumed && latestUsePointerCapture && !overlaySuspendsPointerCapture && !isAnyKeyboardOpen) {
        touchOverlayRef?.post {
          touchOverlayRef?.requestPointerCaptureIfEligible("activity_focus")
        }
      }
    }
    onDispose {
      lifecycleOwner.lifecycle.removeObserver(lifecycleObserver)
      TerminalActivityInputBridge.onGenericMotionEvent = null
      TerminalActivityInputBridge.onKeyEvent = null
      TerminalActivityInputBridge.onWindowFocusChanged = null
      RdpInputSessionBridge.detachSink(terminalInputSink)
    }
  }
  LaunchedEffect(termViewReady) {
    if (termViewReady && terminalHostResumed) {
      delay(150L)
      RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, true)
    }
  }

  LaunchedEffect(tunnelHandle, termViewReady) {
    if (tunnelHandle <= 0L || !termViewReady) return@LaunchedEffect
    if (!initSyncDone) {
      initSyncDone = true
      syncRemoteSessions(autoCreateIfEmpty = true)
    } else {
      tabs.filter { tab ->
        TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
          tabStatus = tab.status,
          sessionId = tab.sessionId,
          currentHandle = tunnelHandle,
          activeHandleForTab = activeStreamHandle[tab.localId],
          jobActive = pollJobs[tab.localId]?.isActive == true,
        )
      }.forEach { tab ->
        startTabStream(
          localId = tab.localId,
          action = "attach",
          sessionId = tab.sessionId,
          shell = tab.shell,
          elevated = tab.elevated,
          lastSeq = tab.lastSeq,
        )
      }
    }
  }

  // Lazy-attach a silently synced background session only once the user selects its tab.
  val activeTabStatus = tabs.firstOrNull { it.localId == activeTabId }?.status
  LaunchedEffect(activeTabId, activeTabStatus, tunnelHandle, termViewReady) {
    val curId = activeTabId ?: return@LaunchedEffect
    if (tunnelHandle <= 0L || !termViewReady || activeTabStatus != "detached") return@LaunchedEffect
    val tab = tabs.firstOrNull { it.localId == curId } ?: return@LaunchedEffect
    if (tab.sessionId.isBlank() || tab.termHandle > 0L) return@LaunchedEffect
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[curId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    updateTab(curId) { it.copy(status = "connecting") }
    startTabStream(
      localId = curId,
      action = "attach",
      sessionId = tab.sessionId,
      shell = tab.shell,
      elevated = tab.elevated,
      lastSeq = tab.lastSeq,
    )
  }

  // Lightweight background discovery: detect new host/WT sessions and title updates without
  // stealing tab focus or taking over the host terminal's active PTY dimensions.
  LaunchedEffect(tunnelHandle, termViewReady, initSyncDone, terminalHostResumed) {
    if (tunnelHandle <= 0L || !termViewReady || !initSyncDone || !terminalHostResumed) return@LaunchedEffect
    while (isActive) {
      delay(4000L)
      val h = latestTunnelHandle
      if (h <= 0L) break
      val listRes = withContext(Dispatchers.IO) { tunnelManager.terminalList(h) }
      if (!listRes.ok) continue
      if (listRes.availableShells.isNotEmpty()) {
        availableShells = listRes.availableShells
      }
      val running = listRes.sessions.filter { it.state == "running" && it.sessionId.isNotBlank() }
      val runningIds = running.mapTo(mutableSetOf()) { it.sessionId }
      recentlyKilledSessionIds.retainAll(runningIds)
      running.forEach { info ->
        if (info.sessionId !in recentlyKilledSessionIds) {
          syncRemoteSessionSilent(info)
        }
      }
      val staleDetached = tabs.filter {
        it.status == "detached" && it.sessionId.isNotBlank() && it.sessionId !in runningIds
      }.map { it.localId }
      staleDetached.forEach { localId ->
        removeTabLocal(localId, exitIfEmpty = false)
      }
      applyRemoteSessionOrder(running)
    }
  }

  val activeTab = tabs.firstOrNull { it.localId == activeTabId }
  val hostDisplayName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } }
  val activeColsRows = paneDims[activeTabId] ?: (44 to 26)
  val isAnyTabConnected = tabs.any { it.status == "connected" }
  val latestFinishEditTabTitle by rememberUpdatedState(::finishEditTabTitle)

  Box(
    modifier = Modifier
      .fillMaxSize()
      .background(paneBg)
      .onGloballyPositioned { coords ->
        if (coords.isAttached) {
          rootWindowBounds = coords.boundsInWindow()
        }
      },
  ) {
    // 1. Fixed-height Column: WebView never resizes during IME/PC keyboard animations.
    Column(modifier = Modifier.fillMaxSize()) {
      // Windows Terminal-style Top Tab Bar
      Box(
        modifier = Modifier
          .fillMaxWidth()
          .background(stripBg),
      ) {
        if (editingTabId != null) {
          Box(
            modifier = Modifier
              .matchParentSize()
              .pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              },
          )
        }
        Row(
          modifier = Modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .height(44.dp)
            .padding(start = 4.dp, end = 6.dp, top = 6.dp),
          verticalAlignment = Alignment.Bottom,
        ) {
        Box(
          modifier = Modifier
            .padding(bottom = 4.dp, end = 2.dp)
            .size(32.dp)
            .clip(RoundedCornerShape(6.dp))
            .clickable { detachAllAndExit() },
          contentAlignment = Alignment.Center,
        ) {
          Icon(
            painter = painterResource(R.drawable.ic_key_left),
            contentDescription = "返回（后台保留终端）",
            tint = textMutedCol,
            modifier = Modifier.size(16.dp),
          )
        }

        val tabScroll = rememberScrollState()
        val tabOverflow = tabScroll.maxValue > 0
        val tabScrollStepPx = with(LocalDensity.current) { 220.dp.toPx() }
        LaunchedEffect(tabs.size, activeTabId) {
          val activeIdx = tabs.indexOfFirst { it.localId == activeTabId }
          if (activeIdx == tabs.lastIndex && tabs.size > 1) {
            tabScroll.animateScrollTo(tabScroll.maxValue)
          }
        }
        Row(
          modifier = Modifier
            .weight(1f)
            .fillMaxHeight()
            .pointerInput(Unit) {
              awaitPointerEventScope {
                while (true) {
                  val event = awaitPointerEvent()
                  if (event.type == PointerEventType.Scroll && tabScroll.maxValue > 0) {
                    val sd = event.changes.firstOrNull()?.scrollDelta ?: continue
                    val raw = if (kotlin.math.abs(sd.x) > kotlin.math.abs(sd.y)) sd.x else sd.y
                    if (raw != 0f) {
                      tabScroll.dispatchRawDelta(raw * 64f)
                      event.changes.forEach { it.consume() }
                    }
                  }
                }
              }
            },
          verticalAlignment = Alignment.Bottom,
        ) {
          if (tabOverflow) {
            Box(
              modifier = Modifier
                .width(24.dp)
                .fillMaxHeight()
                .padding(bottom = 4.dp)
                .clickable(enabled = tabScroll.canScrollBackward) {
                  scope.launch {
                    val target = (tabScroll.value - tabScrollStepPx).toInt().coerceAtLeast(0)
                    tabScroll.animateScrollTo(target)
                  }
                },
              contentAlignment = Alignment.Center,
            ) {
              Text(
                text = "◀",
                color = textPrimaryCol.copy(alpha = if (tabScroll.canScrollBackward) 0.86f else 0.28f),
                fontSize = 10.sp,
              )
            }
          }
          Box(
            modifier = Modifier
              .weight(1f, fill = false)
              .fillMaxHeight(),
            contentAlignment = Alignment.BottomStart,
          ) {
            Row(
              modifier = Modifier
                .fillMaxHeight()
                .horizontalScroll(tabScroll),
              verticalAlignment = Alignment.Bottom,
            ) {
          tabs.forEachIndexed { idx, tab ->
            key(tab.localId) {
            val isActive = tab.localId == activeTabId
            val isEditing = tab.localId == editingTabId
            val isDragged = tab.localId == draggingTabId
            val prevActive = idx > 0 && tabs[idx - 1].localId == activeTabId
            if (idx > 0 && !isActive && !prevActive && !isDragged && tabs[idx - 1].localId != draggingTabId) {
              Box(
                modifier = Modifier
                  .padding(vertical = 10.dp)
                  .width(1.dp)
                  .fillMaxHeight()
                  .background(dividerCol),
              )
            }
            Row(
              modifier = Modifier
                .zIndex(if (isDragged) 10f else 0f)
                .graphicsLayer {
                  if (isDragged) {
                    translationX = dragTabOffsetX
                    alpha = 0.94f
                    scaleX = 1.02f
                    scaleY = 1.02f
                  }
                }
                .onSizeChanged { tabWidthsPx[tab.localId] = it.width }
                .fillMaxHeight()
                .widthIn(min = if (isEditing) 148.dp else 106.dp, max = if (isEditing) 236.dp else 188.dp)
                .clip(RoundedCornerShape(topStart = 8.dp, topEnd = 8.dp))
                .background(if (isActive || isDragged) paneBg else Color.Transparent)
                .pointerInput(tab.localId, isEditing) {
                  if (!isEditing) {
                    detectDragGesturesAfterLongPress(
                      onDragStart = {
                        if (tabs.size > 1) {
                          draggingTabId = tab.localId
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                          haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                        }
                      },
                      onDrag = { change, dragAmount ->
                        if (draggingTabId == tab.localId) {
                          change.consume()
                          dragTabOffsetX += dragAmount.x
                          val curIdx = tabs.indexOfFirst { it.localId == tab.localId }
                          if (curIdx >= 0) {
                            val myW = (tabWidthsPx[tab.localId] ?: 120).toFloat()
                            if (curIdx > 0) {
                              val prevW = (tabWidthsPx[tabs[curIdx - 1].localId] ?: myW.toInt()).toFloat()
                              if (dragTabOffsetX < -prevW * 0.5f) {
                                val moved = tabs.removeAt(curIdx)
                                tabs.add(curIdx - 1, moved)
                                dragTabOffsetX += prevW
                                dragTabReordered = true
                              }
                            }
                            val afterLeftIdx = tabs.indexOfFirst { it.localId == tab.localId }
                            if (afterLeftIdx >= 0 && afterLeftIdx + 1 < tabs.size) {
                              val nextW = (tabWidthsPx[tabs[afterLeftIdx + 1].localId] ?: myW.toInt()).toFloat()
                              if (dragTabOffsetX > nextW * 0.5f) {
                                val moved = tabs.removeAt(afterLeftIdx)
                                tabs.add(afterLeftIdx + 1, moved)
                                dragTabOffsetX -= nextW
                                dragTabReordered = true
                              }
                            }
                          }
                        }
                      },
                      onDragEnd = {
                        if (draggingTabId == tab.localId) {
                          val didReorder = dragTabReordered
                          draggingTabId = null
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                          if (didReorder) sendTabReorderToHost()
                        }
                      },
                      onDragCancel = {
                        if (draggingTabId == tab.localId) {
                          draggingTabId = null
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                        }
                      },
                    )
                  }
                }
                .combinedClickable(
                  enabled = !isEditing,
                  onClick = { activateTab(tab.localId) },
                  onDoubleClick = { beginEditTabTitle(tab) },
                )
                .padding(start = 10.dp, end = 6.dp),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              Icon(
                painter = painterResource(R.drawable.ic_nav_terminal),
                contentDescription = null,
                tint = if (isActive) textPrimaryCol else textMutedCol,
                modifier = Modifier.size(14.dp),
              )
              if (isEditing) {
                val accentColor = Color(activeColorScheme.accentArgb)
                val editorBg = if (isLightTheme) Color(0xFFFFFFFF) else Color(0xFF1F1F1F)
                val editorBorder = if (isLightTheme) Color(0x24000000) else Color(0x2EFFFFFF)
                Box(
                  modifier = Modifier
                    .weight(1f)
                    .height(26.dp)
                    .clip(RoundedCornerShape(4.dp))
                    .background(editorBg),
                ) {
                  Box(
                    modifier = Modifier
                      .matchParentSize()
                      .pointerInput(Unit) {
                        detectTapGestures(onTap = {})
                      },
                  )
                  Surface(
                    modifier = Modifier.matchParentSize(),
                    shape = RoundedCornerShape(4.dp),
                    color = Color.Transparent,
                    border = BorderStroke(0.5.dp, editorBorder),
                  ) {}
                  Row(
                    modifier = Modifier
                      .matchParentSize()
                      .padding(start = 6.dp, end = 2.dp, bottom = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    val latestTabLocalId by rememberUpdatedState(tab.localId)
                    val latestEditingTabId by rememberUpdatedState(editingTabId)
                    val latestFinishEdit by rememberUpdatedState(::finishEditTabTitle)
                    if (useSystemImeForTabRename) {
                      val textPrimaryArgb = textPrimaryCol.toArgb()
                      val highlightArgb = accentColor.copy(alpha = 0.35f).toArgb()
                      AndroidView(
                        modifier = Modifier
                          .weight(1f)
                          .fillMaxHeight(),
                        factory = { ctx ->
                          EditText(ctx).apply {
                            layoutParams = ViewGroup.LayoutParams(
                              ViewGroup.LayoutParams.MATCH_PARENT,
                              ViewGroup.LayoutParams.MATCH_PARENT,
                            )
                            background = null
                            isSingleLine = true
                            maxLines = 1
                            gravity = Gravity.CENTER_VERTICAL
                            includeFontPadding = false
                            setPadding(0, 0, 0, 0)
                            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
                            setTextColor(textPrimaryArgb)
                            highlightColor = highlightArgb
                            imeOptions = EditorInfo.IME_ACTION_DONE or EditorInfo.IME_FLAG_NO_EXTRACT_UI
                            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
                            showSoftInputOnFocus = true
                            tag = 0
                            setText(editingTabTitleText)

                            var hadFocus = false
                            setOnFocusChangeListener { _, hasFocus ->
                              if (hasFocus) {
                                hadFocus = true
                              } else if (hadFocus && latestEditingTabId == latestTabLocalId) {
                                latestFinishEdit(true)
                              }
                            }
                            addTextChangedListener(object : TextWatcher {
                              override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
                              override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = Unit
                              override fun afterTextChanged(s: Editable?) {
                                val str = s?.toString().orEmpty()
                                if (str.contains('\n') || str.contains('\r')) {
                                  val cleaned = str.replace("\r", "").replace("\n", "")
                                  setText(cleaned)
                                  setSelection(cleaned.length)
                                  editingTabTitleText = cleaned
                                } else {
                                  editingTabTitleText = str
                                }
                              }
                            })
                            setOnEditorActionListener { _, actionId, _ ->
                              if (actionId == EditorInfo.IME_ACTION_DONE) {
                                latestFinishEdit(true)
                                true
                              } else {
                                false
                              }
                            }
                            setOnKeyListener { _, keyCode, event ->
                              when (keyCode) {
                                KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_NUMPAD_ENTER -> {
                                  if (event.action == KeyEvent.ACTION_DOWN) latestFinishEdit(true)
                                  true
                                }
                                KeyEvent.KEYCODE_ESCAPE -> {
                                  if (event.action == KeyEvent.ACTION_DOWN) latestFinishEdit(false)
                                  true
                                }
                                else -> false
                              }
                            }
                            post {
                              if (latestEditingTabId == latestTabLocalId) {
                                requestFocus()
                                selectAll()
                                val imm = ctx.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
                                imm?.showSoftInput(this, InputMethodManager.SHOW_IMPLICIT)
                              }
                            }
                          }
                        },
                        update = { et ->
                          et.setTextColor(textPrimaryArgb)
                          et.highlightColor = highlightArgb
                          et.showSoftInputOnFocus = true
                          if (et.tag != editingTabClearNonce) {
                            et.tag = editingTabClearNonce
                            et.setText("")
                            et.requestFocus()
                          }
                        },
                      )
                    } else {
                      val preeditDisplay = if (settings.builtinChineseImeEnabled && rimeUiState.isComposing) {
                        formatInlinePreedit(rimeUiState.preedit, rimeUiState.rawInput)
                      } else {
                        ""
                      }
                      InlineTabTitleEditor(
                        text = editingTabTitleText,
                        cursor = inlineTitleCursor,
                        anchor = inlineTitleAnchor,
                        preeditDisplay = preeditDisplay,
                        preeditCursorUtf8Bytes = rimeUiState.cursorPos,
                        textColor = textPrimaryCol,
                        selectionColor = accentColor.copy(alpha = 0.35f),
                        caretColor = textPrimaryCol,
                        onSetCursor = { idx, extend ->
                          inlineTitleEditor.setCursor(idx, extendSelection = extend)
                          syncInlineEditorToCompose()
                        },
                        onSelectWordAt = { idx ->
                          inlineTitleEditor.selectWordAt(idx)
                          syncInlineEditorToCompose()
                        },
                        onSelectAll = {
                          inlineTitleEditor.selectAll()
                          syncInlineEditorToCompose()
                        },
                        onCancelCompositionIfActive = {
                          rimeController.cancelComposition()
                        },
                        onCursorWindowAnchorChanged = { l, t, b ->
                          titleEditorCursorLeftWinPx = l
                          titleEditorCursorTopWinPx = t
                          titleEditorCursorBottomWinPx = b
                        },
                        modifier = Modifier.weight(1f),
                      )
                    }
                    if (editingTabTitleText.isNotEmpty() || (!useSystemImeForTabRename && rimeUiState.isComposing)) {
                      Box(
                        modifier = Modifier
                          .size(18.dp)
                          .clip(RoundedCornerShape(3.dp))
                          .clickable {
                            rimeController.cancelComposition()
                            inlineTitleEditor.clear()
                            syncInlineEditorToCompose()
                            editingTabClearNonce++
                          },
                        contentAlignment = Alignment.Center,
                      ) {
                        Text(
                          text = "×",
                          color = textMutedCol,
                          fontSize = 12.sp,
                          lineHeight = 12.sp,
                        )
                      }
                    }
                  }
                  Box(
                    modifier = Modifier
                      .align(Alignment.BottomCenter)
                      .fillMaxWidth()
                      .height(2.dp)
                      .background(accentColor),
                  )
                }
              } else {
                Text(
                  text = tab.title,
                  color = if (isActive) textPrimaryCol else textMutedCol,
                  fontSize = 12.sp,
                  fontWeight = if (isActive) FontWeight.Medium else FontWeight.Normal,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                  modifier = Modifier.weight(1f, fill = false),
                )
              }
              if (tab.status == "reconnecting" || tab.status == "exited" || tab.status == "detached") {
                Box(
                  modifier = Modifier
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(
                      when (tab.status) {
                        "reconnecting" -> Color(0xFFF59E0B)
                        "detached" -> Color(0xFF22C55E).copy(alpha = 0.75f)
                        else -> textMutedCol
                      },
                    ),
                )
              }
              Box(
                modifier = Modifier
                  .size(22.dp)
                  .clip(RoundedCornerShape(4.dp))
                  .clickable { closeAndKillTab(tab.localId) },
                contentAlignment = Alignment.Center,
              ) {
                Text(
                  text = "×",
                  color = if (isActive) textPrimaryCol.copy(alpha = 0.8f) else textMutedCol,
                  fontSize = 15.sp,
                  lineHeight = 15.sp,
                )
              }
            }
            }
          }
          }
          }
          if (tabOverflow) {
            Box(
              modifier = Modifier
                .width(24.dp)
                .fillMaxHeight()
                .padding(bottom = 4.dp)
                .clickable(enabled = tabScroll.canScrollForward) {
                  scope.launch {
                    val target = (tabScroll.value + tabScrollStepPx).toInt().coerceAtMost(tabScroll.maxValue)
                    tabScroll.animateScrollTo(target)
                  }
                },
              contentAlignment = Alignment.Center,
            ) {
              Text(
                text = "▶",
                color = textPrimaryCol.copy(alpha = if (tabScroll.canScrollForward) 0.86f else 0.28f),
                fontSize = 10.sp,
              )
            }
          }

          Row(
            modifier = Modifier
              .padding(start = 4.dp, bottom = 4.dp)
              .height(30.dp)
              .clip(RoundedCornerShape(6.dp)),
            verticalAlignment = Alignment.CenterVertically,
          ) {
            Box(
              modifier = Modifier
                .size(30.dp)
                .clickable(enabled = tunnelHandle > 0L) { createNewTab(elevated = defaultElevated) },
              contentAlignment = Alignment.Center,
            ) {
              Text(
                text = "+",
                color = if (tunnelHandle > 0L) textPrimaryCol else textMutedCol.copy(alpha = 0.4f),
                fontSize = 18.sp,
                fontWeight = FontWeight.Light,
              )
            }
            Box(
              modifier = Modifier
                .width(1.dp)
                .height(14.dp)
                .background(dividerCol),
            )
            Box {
              Box(
                modifier = Modifier
                  .width(26.dp)
                  .fillMaxHeight()
                  .clickable { menuExpanded = true },
                contentAlignment = Alignment.Center,
              ) {
                Text(text = "▾", color = textMutedCol, fontSize = 12.sp)
              }
              // Keep Windows Terminal tab profile creation menu inside ▾; move all settings to Control Panel
              DropdownMenu(
                expanded = menuExpanded,
                onDismissRequest = { menuExpanded = false },
              ) {
                val shells = availableShells.ifEmpty {
                  if (isDarwinHost) {
                    listOf(
                      RemoteTerminalShellOption("zsh", "Zsh"),
                      RemoteTerminalShellOption("bash", "Bash"),
                      RemoteTerminalShellOption("sh", "sh"),
                    )
                  } else {
                    listOf(
                      RemoteTerminalShellOption("pwsh", "PowerShell 7"),
                      RemoteTerminalShellOption("powershell", "PowerShell"),
                      RemoteTerminalShellOption("cmd", "命令提示符"),
                    )
                  }
                }
                if (isDarwinHost) {
                  shells.forEachIndexed { i, sh ->
                    DropdownMenuItem(
                      text = { Text("普通用户: ${sh.label}" + if (i == 0) " (默认)" else "") },
                      onClick = {
                        menuExpanded = false
                        createNewTab(shell = sh.id, elevated = false)
                      },
                    )
                  }
                  HorizontalDivider()
                  shells.forEach { sh ->
                    DropdownMenuItem(
                      text = { Text("root: ${sh.label}") },
                      onClick = {
                        menuExpanded = false
                        createNewTab(shell = sh.id, elevated = true)
                      },
                    )
                  }
                  HorizontalDivider()
                  DropdownMenuItem(
                    text = { Text("使用指定 macOS 账号新建...") },
                    onClick = {
                      menuExpanded = false
                      openCredPrompt(
                        title = "使用指定 macOS 账号启动终端",
                        hint = "将在目标 Mac 上以该本地账号启动终端会话。",
                        defaultUser = profile.terminalUsername.ifBlank { profile.username },
                        elevated = false,
                        pendingCreate = PendingTerminalCreate(elevated = false, forceLogon = true),
                      )
                    },
                  )
                } else {
                  shells.forEachIndexed { i, sh ->
                    DropdownMenuItem(
                      text = { Text("管理员: ${sh.label}" + if (i == 0) " (默认)" else "") },
                      onClick = {
                        menuExpanded = false
                        createNewTab(shell = sh.id, elevated = true)
                      },
                    )
                  }
                  HorizontalDivider()
                  shells.forEach { sh ->
                    DropdownMenuItem(
                      text = { Text("普通用户: ${sh.label}") },
                      onClick = {
                        menuExpanded = false
                        createNewTab(shell = sh.id, elevated = false)
                      },
                    )
                  }
                  HorizontalDivider()
                  DropdownMenuItem(
                    text = { Text("使用指定 Windows 账号新建...") },
                    onClick = {
                      menuExpanded = false
                      openCredPrompt(
                        title = "使用指定 Windows 账号启动终端",
                        hint = "将在目标主机后台登录该 Windows 账号（保持锁屏状态）。",
                        defaultUser = profile.terminalUsername.ifBlank { profile.username },
                        elevated = true,
                        pendingCreate = PendingTerminalCreate(elevated = true, forceLogon = true),
                      )
                    },
                  )
                }
              }
            }
          }
        }

        if (settings.builtinChineseImeEnabled && (rimeUiState.ready || rimeUiState.loading)) {
          val zhActive = rimeUiState.chineseMode
          Surface(
            modifier = Modifier
              .padding(start = 4.dp, bottom = 6.dp)
              .clip(RoundedCornerShape(999.dp))
              .clickable(enabled = rimeUiState.ready) { rimeController.toggleChineseMode() },
            shape = RoundedCornerShape(999.dp),
            color = if (zhActive) Color(activeColorScheme.accentArgb).copy(alpha = 0.22f) else tabHoverBg,
            border = if (zhActive) BorderStroke(1.dp, Color(activeColorScheme.accentArgb).copy(alpha = 0.65f)) else null,
          ) {
            Text(
              text = when {
                rimeUiState.loading -> "词库…"
                zhActive && rimeUiState.asciiPunct -> "中·"
                zhActive -> "中"
                else -> "英"
              },
              color = if (zhActive) Color(activeColorScheme.accentArgb) else textMutedCol,
              fontSize = 10.sp,
              fontWeight = if (zhActive) FontWeight.SemiBold else FontWeight.Normal,
              maxLines = 1,
              modifier = Modifier.padding(horizontal = 7.dp, vertical = 2.dp),
            )
          }
        }

        if (routeBadge.isNotBlank()) {
          Surface(
            modifier = Modifier.padding(start = 4.dp, bottom = 6.dp),
            shape = RoundedCornerShape(999.dp),
            color = tabHoverBg,
          ) {
            Text(
              text = routeBadge,
              color = textMutedCol,
              fontSize = 10.sp,
              maxLines = 1,
              modifier = Modifier.padding(horizontal = 7.dp, vertical = 2.dp),
            )
          }
        }
        }
      }

      // Terminal Viewport: Native Termux Canvas TerminalView
      Box(
        modifier = Modifier
          .weight(1f)
          .fillMaxWidth()
          .clipToBounds()
          .background(paneBg)
          .onGloballyPositioned { coords ->
            if (coords.isAttached) {
              viewportWindowBounds = coords.boundsInWindow()
            }
          },
      ) {
        AndroidView(
          modifier = Modifier.fillMaxSize(),
          factory = { ctx ->
            TerminalView(ctx, null).apply {
              layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
              )
              isFocusable = true
              isFocusableInTouchMode = true
              defaultFocusHighlightEnabled = false
              setTerminalViewClient(
                object : TerminalViewClient {
                  override fun onScale(scale: Float): Float {
                    if (pinchStartFontSizeDp <= 0) {
                      pinchStartFontSizeDp = latestSettings.fontSizePx
                    }
                    val targetDp = (pinchStartFontSizeDp * scale).roundToInt().coerceIn(9, 24)
                    setFontSizeDp(targetDp.toFloat())
                    post {
                      pinchFontBadgePx = targetDp
                      pinchHideNonce++
                    }
                    return scale.coerceIn(0.4f, 2.8f)
                  }

                  override fun onSingleTapUp(e: MotionEvent) = Unit

                  override fun shouldBackButtonBeMappedToEscape(): Boolean = false

                  override fun shouldEnforceCharBasedInput(): Boolean = false

                  override fun shouldUseCtrlSpaceWorkaround(): Boolean = false

                  override fun isTerminalViewSelected(): Boolean = true

                  override fun copyModeChanged(copyMode: Boolean) = Unit

                  override fun onKeyDown(keyCode: Int, e: KeyEvent, session: TerminalSession): Boolean = false

                  override fun onKeyUp(keyCode: Int, e: KeyEvent): Boolean = false

                  override fun onLongPress(event: MotionEvent): Boolean = false

                  override fun readControlKey(): Boolean = heldModifiers.ctrl

                  override fun readAltKey(): Boolean = heldModifiers.alt

                  override fun readShiftKey(): Boolean = heldModifiers.shift

                  override fun readFnKey(): Boolean = false

                  override fun onCodePoint(codePoint: Int, ctrlDown: Boolean, session: TerminalSession): Boolean = false

                  override fun onEmulatorSet() {
                    val cur = mEmulator ?: return
                    cur.mColors.reset()
                    cur.setLockCursorStyle(true)
                    cur.setCursorStyle(cursorStyleToTermuxInt(latestSettings.cursorStyle))
                    setTerminalCursorBlinkerState(true, true)
                    scancodeTranslator.applicationCursorKeys = cur.isCursorKeysApplicationMode
                  }

                  override fun logError(tag: String?, message: String?) = Unit
                  override fun logWarn(tag: String?, message: String?) = Unit
                  override fun logInfo(tag: String?, message: String?) = Unit
                  override fun logDebug(tag: String?, message: String?) = Unit
                  override fun logVerbose(tag: String?, message: String?) = Unit
                  override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = Unit
                  override fun logStackTrace(tag: String?, e: Exception?) = Unit
                },
              )
              setUseSystemActionMode(false)
              setAllowSystemIme(activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME)
              setNativeTouchEnabled(settings.touchInputMode == TouchInputMode.DIRECT_TOUCH)
              setNaturalScroll(settings.naturalScroll)
              setAutoCopySelection(settings.autoCopySelection)
              setTypeface(Typeface.MONOSPACE)
              setFontSizeDp(settings.fontSizePx.toFloat())
              setContentPaddingDp(8f, 4f, 8f, 6f)
              applyColorScheme(
                activeColorScheme.ansi16Argb,
                activeColorScheme.foregroundArgb,
                activeColorScheme.backgroundArgb,
                activeColorScheme.cursorArgb,
                activeColorScheme.accentArgb,
              )
              setTerminalCursorBlinkerRate(550)
              setLdqCallbacks(
                object : TerminalView.LdqTerminalCallbacks {
                  override fun onTerminalSizeChanged(cols: Int, rows: Int) {
                    val aid = latestActiveTabId ?: return
                    paneDims[aid] = cols.coerceIn(20, 500) to rows.coerceIn(5, 200)
                  }

                  override fun onSelectionStateChanged(selectedText: String, isFinalSelection: Boolean) {
                    post {
                      selectionText = selectedText
                      if (selectedText.isEmpty()) {
                        showQuickActionPill = false
                      } else if (isFinalSelection) {
                        showQuickActionPill = true
                      }
                    }
                  }

                  override fun onAutoCopySelection(selectedText: String) {
                    post {
                      copyTextToClipboard(selectedText, notify = true)
                      selectionText = ""
                      showQuickActionPill = false
                    }
                  }

                  override fun onRequestPaste() {
                    post { pasteClipboardToActive() }
                  }

                  override fun onPointerClickNonTracked() {
                    post {
                      if (editingTabId != null) finishEditTabTitle(commit = true)
                      selectionText = ""
                      showQuickActionPill = false
                    }
                  }

                  override fun onNativeTap(wasMouseTracked: Boolean) {
                    post {
                      if (editingTabId != null) {
                        finishEditTabTitle(commit = true)
                        return@post
                      }
                      showQuickActionPill = false
                      if (!wasMouseTracked && latestSettings.tapOpensKeyboard && !toolbarExpanded) {
                        val target = resolveTargetScreenKeyboardMode(
                          isAndroidHost = false,
                          preferred = preferredScreenKeyboard,
                        )
                        setKeyboardMode(target)
                      }
                    }
                  }

                  override fun onTwoFingerTap() {
                    post { showQuickActionPill = true }
                  }

                  override fun onThreeFingerSwipe(isNextTab: Boolean) {
                    post { switchRelativeTab(if (isNextTab) +1 else -1) }
                  }

                  override fun onPinchScale(scaleFactor: Float, isFinal: Boolean) {
                    if (!isFinal) return
                    val base = if (pinchStartFontSizeDp > 0) pinchStartFontSizeDp else latestSettings.fontSizePx
                    val finalDp = (base * scaleFactor).roundToInt().coerceIn(9, 24)
                    pinchStartFontSizeDp = 0
                    post {
                      pinchFontBadgePx = finalDp
                      pinchHideNonce++
                      updateSettings(latestSettings.copy(fontSizePx = finalDp))
                    }
                  }

                  override fun onPanStateChanged(canUp: Boolean, canDown: Boolean) {
                    post {
                      canPanUp = canUp
                      canPanDown = canDown
                    }
                  }

                  override fun onCursorAnchorChanged(leftPx: Int, topPx: Int, bottomPx: Int) {
                    cursorAnchorLeftPx = leftPx
                    cursorAnchorTopPx = topPx
                    cursorAnchorBottomPx = bottomPx
                  }

                  override fun onEmptyBackspace() {
                    sendBytesToActive(byteArrayOf(0x7F))
                  }

                  override fun shouldHideSystemPointer(event: MotionEvent): Boolean {
                    val overlay = touchOverlayRef
                    val tv = termViewRef
                    return if (overlay == null || tv == null || !event.isFromSource(InputDevice.SOURCE_MOUSE)) {
                      false
                    } else {
                      val loc = IntArray(2)
                      tv.getLocationInWindow(loc)
                      overlay.shouldHideSystemPointerOver(loc[0] + event.x, loc[1] + event.y)
                    }
                  }

                  override fun onHardwareKey(keyCode: Int, isDown: Boolean, event: KeyEvent): Boolean {
                    if (latestUseSystemImeForTabRename) return false
                    if (!shouldForwardHardwareTerminalKey(event)) return false
                    val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode) ?: return false
                    dispatchHardwareScancode(sc, isDown)
                    return true
                  }
                },
              )
              addOnLayoutChangeListener { v, _, _, _, _, _, _, _, _ ->
                if (!termViewReady && v.width > 0 && v.height > 0) {
                  v.post { termViewReady = true }
                }
              }
              post {
                if (!termViewReady && width > 0 && height > 0) {
                  termViewReady = true
                }
              }
              termViewRef = this
            }
          },
          update = { tv ->
            tv.setAllowSystemIme(activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME)
            val preeditDisplay = if (!isUnifiedInlineTitleEditing && settings.builtinChineseImeEnabled && rimeUiState.isComposing) {
              formatInlinePreedit(rimeUiState.preedit, rimeUiState.rawInput)
            } else {
              ""
            }
            tv.setImePreedit(preeditDisplay, rimeUiState.cursorPos)
          },
        )

        if (editingTabId != null) {
          Box(
            modifier = Modifier
              .fillMaxSize()
              .pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              },
          )
        }

        // Selection / Two-finger quick context pill
        if ((showQuickActionPill || selectionText.isNotEmpty()) && !toolbarExpanded) {
          Surface(
            modifier = Modifier
              .align(Alignment.TopCenter)
              .padding(top = 10.dp)
              .registerBlockingOverlay(overlayRegistry, "terminal_context_pill"),
            shape = RoundedCornerShape(999.dp),
            color = SurfaceBase.copy(alpha = 0.94f),
            border = BorderStroke(1.dp, BorderStrong),
            shadowElevation = 6.dp,
          ) {
            Row(
              modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
              horizontalArrangement = Arrangement.spacedBy(6.dp),
              verticalAlignment = Alignment.CenterVertically,
            ) {
              if (selectionText.isNotEmpty()) {
                MinimalChip(
                  label = "复制",
                  selected = true,
                  onClick = { copySelectionFromTerminal() },
                )
              }
              MinimalChip(
                label = "粘贴",
                selected = false,
                onClick = {
                  showQuickActionPill = false
                  pasteClipboardToActive()
                },
              )
              MinimalChip(
                label = "全选",
                selected = false,
                onClick = { termViewRef?.selectAll() },
              )
              MinimalChip(
                label = "Ctrl+C",
                selected = false,
                onClick = {
                  showQuickActionPill = false
                  sendBytesToActive(byteArrayOf(0x03))
                },
              )
              MinimalChip(
                label = "关闭",
                selected = false,
                onClick = {
                  selectionText = ""
                  showQuickActionPill = false
                  termViewRef?.clearSelection()
                },
              )
            }
          }
        }

        // Pinch-to-zoom font badge
        if (pinchFontBadgePx > 0) {
          Surface(
            modifier = Modifier
              .align(Alignment.Center)
              .padding(bottom = 48.dp),
            shape = RoundedCornerShape(999.dp),
            color = Color(0xCC18181B),
            border = BorderStroke(1.dp, Color(0x44FFFFFF)),
          ) {
            Text(
              text = "字号 ${pinchFontBadgePx}px",
              color = Color.White,
              fontSize = 13.sp,
              fontWeight = FontWeight.Medium,
              modifier = Modifier.padding(horizontal = 14.dp, vertical = 7.dp),
            )
          }
        }

        if (tabs.isEmpty() && (tunnelConnecting || tunnelConnectError != null || fatalError != null)) {
          Box(
            modifier = Modifier
              .fillMaxSize()
              .background(paneBg.copy(alpha = 0.94f)),
            contentAlignment = Alignment.Center,
          ) {
            Surface(
              modifier = Modifier.padding(horizontal = 24.dp),
              shape = RoundedCornerShape(12.dp),
              color = stripBg,
              border = BorderStroke(1.dp, dividerCol),
            ) {
              Column(
                modifier = Modifier.padding(20.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp),
              ) {
                if (tunnelConnecting && fatalError == null) {
                  CircularProgressIndicator(modifier = Modifier.size(26.dp), strokeWidth = 2.4.dp)
                  Text("正在连接 $hostDisplayName 终端...", color = textPrimaryCol, fontWeight = FontWeight.Medium)
                  Text("复用加密长连接隧道，无需开启远控画面", color = textMutedCol, fontSize = 12.sp)
                } else {
                  Text(
                    text = fatalError ?: tunnelConnectError ?: "连接失败",
                    color = textPrimaryCol,
                    fontSize = 13.sp,
                  )
                  Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedButton(onClick = { detachAllAndExit() }) { Text("返回") }
                    Button(
                      onClick = {
                        fatalError = null
                        initSyncDone = false
                        if (tunnelHandle <= 0L) onRetryTunnel() else syncRemoteSessions(true)
                      },
                    ) { Text("重试") }
                  }
                }
              }
            }
          }
        }

        if (activeTab?.status == "reconnecting") {
          Surface(
            modifier = Modifier
              .align(Alignment.TopCenter)
              .padding(top = 10.dp),
            shape = RoundedCornerShape(999.dp),
            color = stripBg,
            border = BorderStroke(1.dp, dividerCol),
            shadowElevation = 4.dp,
          ) {
            Row(
              modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
              CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.8.dp)
              Text(
                text = TerminalReconnectPolicy.formatReconnectBannerText(tunnelConnectError),
                color = textPrimaryCol,
                fontSize = 11.5.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
              )
              Text(
                text = "重试",
                color = activeColorScheme.accentCompose,
                fontSize = 11.5.sp,
                fontWeight = FontWeight.Medium,
                modifier = Modifier
                  .clip(RoundedCornerShape(6.dp))
                  .clickable {
                    if (latestTunnelHandle <= 0L) {
                      onRetryTunnel()
                    } else {
                      onTunnelSuspect()
                      tabs.filter { it.status == "reconnecting" && it.sessionId.isNotBlank() }.forEach { tab ->
                        startTabStream(
                          localId = tab.localId,
                          action = "attach",
                          sessionId = tab.sessionId,
                          shell = tab.shell,
                          elevated = tab.elevated,
                          lastSeq = tab.lastSeq,
                        )
                      }
                    }
                  }
                  .padding(horizontal = 4.dp, vertical = 1.dp),
              )
            }
          }
        }
      }

      // Reserve navigation-bar / compact gesture-handle inset below TerminalView without shifting viewport height on IME open/close
      Spacer(
        modifier = Modifier
          .fillMaxWidth()
          .height(with(density) { navBottomPx.toDp() })
          .background(paneBg)
          .then(
            if (editingTabId != null) {
              Modifier.pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              }
            } else {
              Modifier
            },
          ),
      )
    }

    // 2. Touchpad floating mouse buttons overlay (when FULLSCREEN_TOUCHPAD + "显示鼠标按键")
    if (
      isAnyTabConnected &&
      !toolbarExpanded &&
      settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD &&
      settings.showTouchpadMouseButtons &&
      !isAnyKeyboardOpen
    ) {
      TouchpadMouseButtonsOverlay(
        overlayRegistry = overlayRegistry,
        onSendMouseButton = { button, isDown ->
          touchOverlayRef?.sendExternalMouseButton(button, isDown)
        },
        onSetExternalPrimaryButtonHeld = { held ->
          touchOverlayRef?.setExternalPrimaryButtonHeld(held)
        },
        onDispatchExternalTouchpadFrame = { action, changedId, eventTime, pts ->
          touchOverlayRef?.dispatchExternalTouchpadFrame(action, changedId, eventTime, pts)
        },
        surfaceViewWindowOffsetProvider = {
          val view = touchOverlayRef
          if (view == null) {
            0f to 0f
          } else {
            val loc = IntArray(2)
            view.getLocationInWindow(loc)
            loc[0].toFloat() to loc[1].toFloat()
          }
        },
        prefsKeyPrefix = "terminal_floating_mouse",
      )
    }

    // 3. Draggable Right-Side Control & Keyboard Floating Buttons
    if (!toolbarExpanded) {
      val reservedAccessoryBarHeightPx = if (showAccessoryBar) {
        rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx
      } else {
        0
      }
      val reservedPcKeyboardBottomPx = if (showPcKeyboard) {
        (currentPcKeyboardHeightPx * pcKeyboardRevealAnim.value.coerceIn(0f, 1f)).roundToInt()
      } else {
        0
      }
      DraggableSessionFloatingButtons(
        isConnected = isAnyTabConnected || tunnelHandle > 0L,
        keyboardActive = isAnyKeyboardOpen,
        viewOnly = false,
        accessoryBarHeightPx = reservedAccessoryBarHeightPx,
        accessoryRevealFraction = accessoryRevealFraction,
        pcKeyboardBottomPx = reservedPcKeyboardBottomPx,
        overlayRegistry = overlayRegistry,
        onOpenPanel = { xf, yf ->
          panelAnchorXFraction = xf
          panelAnchorYFraction = yf
          toolbarExpanded = true
        },
        onToggleKeyboard = {
          if (isAnyKeyboardOpen) {
            setKeyboardMode(ActiveScreenKeyboardMode.NONE)
          } else {
            setKeyboardMode(resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard))
          }
        },
        prefsKeyPrefix = "terminal_floating",
        topSafeMarginPx = statusTopPx + tabBarHeightPx,
      )
    }

    // 4. Anchored Terminal Control Panel
    if (panelVisible) {
      if (toolbarExpanded) {
        Box(
          modifier = Modifier
            .fillMaxSize()
            .pointerInput(Unit) {
              detectTapGestures(onTap = { toolbarExpanded = false })
            },
        )
      }
      AnchoredControlPanelBox(
        anchorXFraction = panelAnchorXFraction,
        anchorYFraction = panelAnchorYFraction,
        revealProgress = panelRevealAnim.value,
        isClosing = panelClosingAnim,
      ) { panelWidth, panelMaxHeight ->
        TerminalControlPanelCard(
          hostDisplayName = hostDisplayName,
          routeBadge = routeBadge,
          isConnected = isAnyTabConnected || tunnelHandle > 0L,
          tabCount = tabs.size,
          activeTitle = activeTab?.title.orEmpty(),
          activeColsRows = activeColsRows,
          profile = profile,
          isDarwinHost = isDarwinHost,
          settings = settings,
          activeColorScheme = activeColorScheme,
          a11yEnabled = a11yEnabled,
          a11yBypassed = a11yBypassed,
          multiControlEnabled = multiControlEnabled,
          keyboardActive = isAnyKeyboardOpen,
          preferredScreenKeyboard = preferredScreenKeyboard,
          panelWidth = panelWidth,
          panelMaxHeight = panelMaxHeight,
          isInteractive = toolbarExpanded,
          modifier = Modifier.then(
            if (toolbarExpanded) {
              Modifier.registerBlockingOverlay(overlayRegistry, "terminal_control_panel")
            } else {
              Modifier
            },
          ),
          onDismissPanel = { toolbarExpanded = false },
          onDetachAndExit = { detachAllAndExit() },
          onToggleKeyboard = {
            if (isAnyKeyboardOpen) {
              setKeyboardMode(ActiveScreenKeyboardMode.NONE)
            } else {
              setKeyboardMode(resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard))
            }
          },
          onSelectPreferredScreenKeyboard = { nextPref ->
            preferredScreenKeyboard = nextPref
            uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, nextPref.storageValue).apply()
            if (isAnyKeyboardOpen) {
              setKeyboardMode(resolveTargetScreenKeyboardMode(false, nextPref))
            }
          },
          onUpdateSettings = ::updateSettings,
          onSendCtrlC = { sendBytesToActive(byteArrayOf(0x03)) },
          onCopySelection = { copySelectionFromTerminal() },
          onPasteClipboard = { pasteClipboardToActive() },
          onSelectAll = { termViewRef?.selectAll() },
          onSyncRemoteSessions = { syncRemoteSessions(autoCreateIfEmpty = false) },
          onOpenCredentialManager = {
            openCredPrompt(
              title = "管理加密登录凭证",
              hint = "使用 Android Keystore 加密保存，用于目标机开机未登录或切换账号时登录。",
              defaultUser = profile.terminalUsername.ifBlank { profile.username },
              elevated = true,
              pendingCreate = null,
            )
          },
          onOpenForceLogonDialog = {
            openCredPrompt(
              title = if (isDarwinHost) "使用指定 macOS 账号启动终端" else "使用指定 Windows 账号启动终端",
              hint = if (isDarwinHost) "将在目标 Mac 上以该本地账号启动终端会话。" else "将在目标主机后台登录该 Windows 账号（保持锁屏状态）。",
              defaultUser = profile.terminalUsername.ifBlank { profile.username },
              elevated = defaultElevated,
              pendingCreate = PendingTerminalCreate(elevated = defaultElevated, forceLogon = true),
            )
          },
          onOpenGestureGuide = { showGestureGuide = true },
          onOpenShortcutEditor = { showShortcutEditor = true },
          onOpenAccessibilityGuide = { showAccessibilityGuide = true },
          onOpenAccessibilitySettings = {
            runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
          },
        )
      }
    }

    // 5. Reused System IME SoftKeyboardAccessoryBar
    if (showAccessoryBar) {
      val curBarHeightPx = (rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx).toFloat()
      SoftKeyboardAccessoryBar(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .windowInsetsPadding(WindowInsets.ime)
          .graphicsLayer {
            val hidden = accessoryRevealFraction <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = curBarHeightPx * (1f - accessoryRevealFraction)
          }
          .onSizeChanged { sz ->
            if (sz.height > 0) rememberedAccessoryHeightPx = sz.height
          }
          .registerBlockingOverlay(overlayRegistry, "ime_accessory_bar"),
        heldModifiers = heldModifiers,
        isMacOsHost = false,
        isAndroidHost = false,
        controller = accessoryKeyController,
        composingPreview = "",
        customShortcuts = customShortcuts,
        canPanUp = canPanUp,
        canPanDown = canPanDown,
        onManualPanUp = { termViewRef?.panStepPx(with(density) { 80.dp.roundToPx() }) },
        onManualPanDown = { termViewRef?.panStepPx(-with(density) { 80.dp.roundToPx() }) },
        onOpenShortcutEditor = { showShortcutEditor = true },
        onSwitchToPcKeyboard = {
          preferredScreenKeyboard = PreferredScreenKeyboard.PC
          uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, PreferredScreenKeyboard.PC.storageValue).apply()
          setKeyboardMode(ActiveScreenKeyboardMode.PC_KEYBOARD)
        },
        onSyncClipboard = { pasteClipboardToActive() },
        onDismissKeyboard = { setKeyboardMode(ActiveScreenKeyboardMode.NONE) },
      )
    } else {
      LaunchedEffect(accessoryKeyController) {
        accessoryKeyController.releaseAll()
      }
    }

    // 6. Reused Built-in VirtualPcKeyboard
    if (showPcKeyboard) {
      VirtualPcKeyboard(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .graphicsLayer {
            val hidden = pcKeyboardRevealAnim.value <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = currentPcKeyboardHeightPx * (1f - pcKeyboardRevealAnim.value)
          }
          .onSizeChanged { sz ->
            if (sz.height > 0) rememberedPcKeyboardHeightPx = sz.height
          }
          .then(
            if (pcKeyboardEngaged) {
              Modifier.registerBlockingOverlay(overlayRegistry, "virtual_pc_keyboard")
            } else {
              Modifier
            },
          ),
        controller = pcKeyboardController,
        visualState = pcKeyboardVisualState,
        remoteImeState = if (settings.builtinChineseImeEnabled && rimeUiState.ready) {
          DirectStreamProtocol.HostImeState(
            mode = if (rimeUiState.chineseMode) {
              DirectStreamProtocol.HostImeInputMode.CHINESE
            } else {
              DirectStreamProtocol.HostImeInputMode.ENGLISH
            },
          )
        } else {
          DirectStreamProtocol.HostImeState()
        },
        onToggleRemoteIme = if (settings.builtinChineseImeEnabled && rimeUiState.ready) {
          { rimeController.toggleChineseMode() }
        } else {
          null
        },
        isMacOsHost = false,
        portraitExpanded = pcKeyboardPortraitExpanded,
        onTogglePortraitExpanded = { next ->
          pcKeyboardPortraitExpanded = next
          uiPrefs.edit().putBoolean(KEY_TERMINAL_PC_KB_EXPANDED, next).apply()
        },
        showTabletSideNumpad = pcKeyboardTabletSideNumpad,
        onToggleTabletSideNumpad = { next ->
          pcKeyboardTabletSideNumpad = next
          uiPrefs.edit().putBoolean(KEY_TERMINAL_PC_KB_SIDE_NUMPAD, next).apply()
        },
        canPanUp = canPanUp,
        canPanDown = canPanDown,
        onManualPanUp = { termViewRef?.panStepPx(with(density) { 80.dp.roundToPx() }) },
        onManualPanDown = { termViewRef?.panStepPx(-with(density) { 80.dp.roundToPx() }) },
        onSwitchToSystemKeyboard = {
          preferredScreenKeyboard = PreferredScreenKeyboard.SYSTEM
          uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, PreferredScreenKeyboard.SYSTEM.storageValue).apply()
          setKeyboardMode(ActiveScreenKeyboardMode.SYSTEM_IME)
        },
        onDismissKeyboard = { setKeyboardMode(ActiveScreenKeyboardMode.NONE) },
      )
    }

    // 7. Released immersive mouse prompt pill
    val rawShowReleasedPointerPrompt = shouldShowReleasedPointerPrompt(
      isConnected = isAnyTabConnected || tunnelHandle > 0L,
      isExtendMode = false,
      hasPhysicalMouse = hasPhysicalMouse,
      usePointerCapture = settings.usePointerCapture,
      pointerCaptured = pointerCaptured,
      toolbarExpanded = menuExpanded || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide,
      softKeyboardActive = isAnyKeyboardOpen,
      viewOnly = false,
    )
    var showReleasedPointerPrompt by remember { mutableStateOf(false) }
    LaunchedEffect(rawShowReleasedPointerPrompt) {
      if (!rawShowReleasedPointerPrompt) {
        showReleasedPointerPrompt = false
      } else {
        delay(RELEASED_POINTER_PROMPT_DELAY_MS)
        showReleasedPointerPrompt = true
      }
    }
    LaunchedEffect(isAnyTabConnected, hasPhysicalMouse, settings.usePointerCapture, overlaySuspendsPointerCapture, isAnyKeyboardOpen) {
      if ((isAnyTabConnected || tunnelHandle > 0L) &&
        hasPhysicalMouse &&
        settings.usePointerCapture &&
        !overlaySuspendsPointerCapture &&
        !isAnyKeyboardOpen
      ) {
        touchOverlayRef?.post {
          touchOverlayRef?.requestPointerCaptureIfEligible("connected")
        }
      }
    }
    if (showReleasedPointerPrompt) {
      Surface(
        modifier = Modifier
          .align(Alignment.TopCenter)
          .statusBarsPadding()
          .padding(top = 54.dp)
          .registerBlockingOverlay(overlayRegistry, "terminal_released_pointer_pill")
          .clickable {
            touchOverlayRef?.requestPointerCaptureByUser("pill_click")
          },
        shape = RoundedCornerShape(999.dp),
        color = SurfaceBase.copy(alpha = 0.88f),
        border = BorderStroke(1.dp, HairlineBorder),
        shadowElevation = 6.dp,
      ) {
        Row(
          modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          StatusDot(color = StatusWarning)
          Text(
            text = "已释放沉浸式鼠标 · 点击画面即可恢复",
            style = MaterialTheme.typography.labelSmall,
            color = TextPrimary,
            maxLines = 1,
            softWrap = false,
          )
        }
      }
    }

    // 7b. Root-level cursor-anchored Rime Chinese candidate bar (floats beneath either the terminal caret or the inline tab title editor without viewport clipping)
    if (settings.builtinChineseImeEnabled && rimeUiState.isComposing && rootWindowBounds.width > 1f) {
      val candLeftPx: Int
      val candTopPx: Int
      val candBottomPx: Int
      if (isUnifiedInlineTitleEditing) {
        candLeftPx = (titleEditorCursorLeftWinPx - rootWindowBounds.left).roundToInt()
        candTopPx = (titleEditorCursorTopWinPx - rootWindowBounds.top).roundToInt()
        candBottomPx = (titleEditorCursorBottomWinPx - rootWindowBounds.top).roundToInt()
      } else {
        candLeftPx = (viewportWindowBounds.left - rootWindowBounds.left).roundToInt() + cursorAnchorLeftPx
        candTopPx = (viewportWindowBounds.top - rootWindowBounds.top).roundToInt() + cursorAnchorTopPx
        candBottomPx = (viewportWindowBounds.top - rootWindowBounds.top).roundToInt() + cursorAnchorBottomPx
      }
      TerminalRimeCandidateOverlay(
        state = rimeUiState,
        cursorLeftPx = candLeftPx,
        cursorTopPx = candTopPx,
        cursorBottomPx = candBottomPx,
        viewportWidthPx = rootWindowBounds.width.roundToInt(),
        viewportHeightPx = rootWindowBounds.height.roundToInt(),
        bottomOverlapPx = navBottomPx + overlapOverViewportPx,
        backgroundArgb = activeColorScheme.backgroundArgb,
        foregroundArgb = activeColorScheme.foregroundArgb,
        accentArgb = activeColorScheme.accentArgb,
        isDarkTheme = !isLightTheme,
        overlayRegistry = overlayRegistry,
        onSelectCandidate = { idx -> rimeController.selectCandidate(idx) },
        onPrevPage = { rimeController.prevPage() },
        onNextPage = { rimeController.nextPage() },
      )
    }

    // 8. Fullscreen Unified Mouse / Touchpad / PointerCapture Overlay (covers tabs, buttons, panel & viewport)
    AndroidView(
      modifier = Modifier.fillMaxSize(),
      factory = { ctx ->
        TerminalTouchOverlayView(
          context = ctx,
          overlayRegistry = overlayRegistry,
          viewportBoundsProvider = { viewportWindowBounds },
          pointerController = pointerController,
          cursorOverlayProvider = { cursorOverlayRef },
          cssScaleProvider = { 1f },
          onPointerMoveCss = { xPx, yPx, heldBtnCode ->
            if (!suppressViewportMouseUpAfterTitleDismiss) {
              termViewRef?.pointerMouseMove(xPx, yPx, heldBtnCode)
            }
          },
          onPointerButtonCss = { button, isDown, xPx, yPx ->
            if (latestIsUnifiedInlineTitleEditing) {
              if (isDown) {
                suppressViewportMouseUpAfterTitleDismiss = true
                latestFinishEditTabTitle(true)
              }
            } else {
              var swallowEvent = false
              if (suppressViewportMouseUpAfterTitleDismiss) {
                suppressViewportMouseUpAfterTitleDismiss = false
                if (!isDown) {
                  swallowEvent = true
                }
              }
              if (!swallowEvent) {
                val btnCode = when (button) {
                  RdpMouseButton.LEFT -> 0
                  RdpMouseButton.MIDDLE -> 1
                  RdpMouseButton.RIGHT -> 2
                  else -> 0
                }
                if (isDown) {
                  termViewRef?.pointerMouseDown(xPx, yPx, btnCode)
                } else {
                  termViewRef?.pointerMouseUp(xPx, yPx, btnCode, settings.autoCopySelection)
                }
              }
            }
          },
          onPointerWheelCss = { xPx, yPx, deltaLines ->
            termViewRef?.pointerWheel(xPx, yPx, deltaLines.toFloat())
          },
          onShortcutAction = { shortcut ->
            when (shortcut) {
              VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_IN -> {
                updateSettings(settings.copy(fontSizePx = (settings.fontSizePx + 1).coerceIn(9, 24)))
              }
              VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_OUT -> {
                updateSettings(settings.copy(fontSizePx = (settings.fontSizePx - 1).coerceIn(9, 24)))
              }
              VirtualTouchpadController.RemoteShortcut.ALT_TAB_NEXT -> switchRelativeTab(+1)
              VirtualTouchpadController.RemoteShortcut.ALT_TAB_PREV -> switchRelativeTab(-1)
              VirtualTouchpadController.RemoteShortcut.TASK_VIEW -> {
                val target = resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard)
                setKeyboardMode(target)
              }
              VirtualTouchpadController.RemoteShortcut.SHOW_DESKTOP -> {
                setKeyboardMode(ActiveScreenKeyboardMode.NONE)
              }
              else -> Unit
            }
          },
          onCursorInputSourceChanged = { suppressed ->
            cursorSuppressedByFinger = suppressed
            val shouldSuppress =
              latestOverlaySuspendsPointerCapture ||
                (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && suppressed && !hasPhysicalMouse)
            cursorOverlayRef?.setSuppressedByDirectTouch(shouldSuppress)
          },
          onCaptureStateChanged = { captured ->
            pointerCaptured = captured
            if (!captured) {
              suppressViewportMouseUpAfterTitleDismiss = false
            }
          },
          isControlPanelOpenProvider = { toolbarExpanded },
          onDismissControlPanel = { toolbarExpanded = false },
        ).apply {
          layoutParams = ViewGroup.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.MATCH_PARENT,
          )
          updateConfig(
            mode = settings.touchInputMode,
            naturalScroll = settings.naturalScroll,
            threeFingerDrag = settings.threeFingerDrag,
            pointerAcceleration = settings.pointerAcceleration,
            touchpadSensitivity = settings.mouseSensitivity,
            usePointerCapture = settings.usePointerCapture,
            physicalMouseSensitivity = settings.physicalMouseSensitivity,
            physicalMouseConnected = hasPhysicalMouse,
          )
          touchOverlayRef = this
        }
      },
      update = { view ->
        view.updateConfig(
          mode = settings.touchInputMode,
          naturalScroll = settings.naturalScroll,
          threeFingerDrag = settings.threeFingerDrag,
          pointerAcceleration = settings.pointerAcceleration,
          touchpadSensitivity = settings.mouseSensitivity,
          usePointerCapture = settings.usePointerCapture,
          physicalMouseSensitivity = settings.physicalMouseSensitivity,
          physicalMouseConnected = hasPhysicalMouse,
        )
        view.setOverlaySuspended(overlaySuspendsPointerCapture)
        view.setAnyOnScreenKeyboardActive(isAnyKeyboardOpen)
      },
    )

    // 9. Topmost Fullscreen Hardware CursorOverlayView (floats cleanly above Top Tab Bar, Buttons & Control Panel)
    val effectiveCursorScalePercent = (settings.cursorScalePercent * (density.density / 1.35f).coerceAtLeast(1f))
      .roundToInt()
      .coerceIn(100, 500)
    val suppressOverlayCursor =
      overlaySuspendsPointerCapture ||
        (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && cursorSuppressedByFinger && !hasPhysicalMouse)
    AndroidView(
      modifier = Modifier.fillMaxSize(),
      factory = { ctx ->
        CursorOverlayView(ctx).apply {
          layoutParams = ViewGroup.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.MATCH_PARENT,
          )
          setRemoteScalePercent(effectiveCursorScalePercent)
          setSuppressedByDirectTouch(suppressOverlayCursor)
          cursorOverlayRef = this
        }
      },
      update = { overlay ->
        overlay.setRemoteScalePercent(effectiveCursorScalePercent)
        overlay.setSuppressedByDirectTouch(suppressOverlayCursor)
      },
    )
  }

  // Reused Accessibility Permission Guide Dialog
  if (showAccessibilityGuide) {
    AccessibilityPermissionGuideDialog(
      onOpenAccessibilitySettings = {
        runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
      },
      onOpenAppDetailsSettings = {
        runCatching {
          context.startActivity(
            Intent(
              Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
              Uri.parse("package:${context.packageName}"),
            ),
          )
        }.onFailure {
          runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
        }
      },
      onDismiss = { showAccessibilityGuide = false },
    )
  }

  // Reused Shortcut Editor Dialog
  if (showShortcutEditor) {
    CustomShortcutEditorDialog(
      selectedItems = customShortcuts,
      isMacOsHost = false,
      onUpdateSelected = { next: List<CustomShortcutItem> ->
        customShortcuts = next
        uiPrefs.edit().putString(KEY_TERMINAL_CUSTOM_SHORTCUTS, CustomShortcutCatalog.encode(next)).apply()
      },
      onDismiss = {
        showShortcutEditor = false
        if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
          showSystemIme(true)
        }
      },
    )
  }

  // Reused Touchpad / Native Touch Gesture Guide Dialog
  if (showGestureGuide) {
    val isNative = settings.touchInputMode == TouchInputMode.DIRECT_TOUCH
    TouchpadGestureGuideDialog(
      customTitle = if (isNative) "安卓原生触控手势指南" else "终端全屏触控板手势指南",
      customGroups = terminalTouchGestureGuideGroups(
        isNativeTouchMode = isNative,
        threeFingerDragEnabled = settings.threeFingerDrag,
      ),
      onDismiss = { showGestureGuide = false },
    )
  }

  // Host Login Credentials Dialog
  if (showCredDialog) {
    val hostOsName = if (isDarwinHost) "macOS" else "Windows"
    AlertDialog(
      onDismissRequest = {
        showCredDialog = false
        pendingCreateAfterCred = null
      },
      title = { Text(credDialogTitle, style = MaterialTheme.typography.titleMedium) },
      text = {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
          Text(credDialogHint, style = MaterialTheme.typography.bodySmall)
          OutlinedTextField(
            value = credUserInput,
            onValueChange = { credUserInput = it },
            label = { Text("$hostOsName 用户名") },
            placeholder = { Text(if (isDarwinHost) "输入 macOS 本地用户名" else "如 Administrator 或 user@outlook.com") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          OutlinedTextField(
            value = credPassInput,
            onValueChange = { credPassInput = it },
            label = { Text("$hostOsName 密码") },
            visualTransformation = PasswordVisualTransformation(),
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          OutlinedTextField(
            value = credDomainInput,
            onValueChange = { credDomainInput = it },
            label = { Text(if (isDarwinHost) "域（macOS 本地账号留空）" else "域（可选，本地账户留空）") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.clickable { credElevatedChecked = !credElevatedChecked },
          ) {
            Checkbox(checked = credElevatedChecked, onCheckedChange = { credElevatedChecked = it })
            Text(if (isDarwinHost) "以 root 身份运行终端" else "以管理员身份运行终端", style = MaterialTheme.typography.bodySmall)
          }
          Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.clickable { credSaveChecked = !credSaveChecked },
          ) {
            Checkbox(checked = credSaveChecked, onCheckedChange = { credSaveChecked = it })
            Text("在控制端加密保存此登录凭证", style = MaterialTheme.typography.bodySmall)
          }
          if (profile.terminalUsername.isNotBlank() || profile.terminalPassword.isNotEmpty()) {
            TextButton(
              onClick = {
                onSaveCredentials("", "", "")
                Toast.makeText(context, "已清除保存的终端凭证", Toast.LENGTH_SHORT).show()
              },
              contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp),
            ) {
              Text("清除已保存的终端凭证", color = MaterialTheme.colorScheme.error, fontSize = 12.sp)
            }
          }
        }
      },
      confirmButton = {
        Button(
          onClick = {
            val u = credUserInput.trim()
            val p = credPassInput
            val d = credDomainInput.trim()
            if (u.isBlank() || p.isEmpty()) {
              Toast.makeText(context, if (isDarwinHost) "请输入 macOS 用户名和密码" else "请输入 Windows 用户名和密码", Toast.LENGTH_SHORT).show()
              return@Button
            }
            if (credSaveChecked) {
              onSaveCredentials(u, p, d)
            }
            val pending = pendingCreateAfterCred
            showCredDialog = false
            pendingCreateAfterCred = null
            if (pending != null) {
              createNewTab(
                shell = pending.shell,
                elevated = credElevatedChecked,
                username = u,
                password = p,
                domain = d,
                forceLogon = pending.forceLogon,
              )
            } else {
              Toast.makeText(context, "已加密保存终端登录凭证", Toast.LENGTH_SHORT).show()
            }
          },
        ) { Text("确认") }
      },
      dismissButton = {
        TextButton(
          onClick = {
            showCredDialog = false
            pendingCreateAfterCred = null
          },
        ) { Text("取消") }
      },
    )
  }
}
