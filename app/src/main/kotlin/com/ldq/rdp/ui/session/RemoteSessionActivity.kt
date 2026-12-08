package com.ldq.rdp.ui.session

import android.annotation.SuppressLint
import android.app.ActivityOptions
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.graphics.Bitmap
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.util.Log
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.PixelCopy
import android.view.View
import android.view.ViewConfiguration
import android.view.WindowManager
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.VectorConverter
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitFirstDown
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
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imeAnimationSource
import androidx.compose.foundation.layout.imeAnimationTarget
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.changedToDown
import androidx.compose.ui.input.pointer.changedToUpIgnoreConsumed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.ContextCompat
import androidx.core.graphics.createBitmap
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.BuildConfig
import com.ldq.rdp.R
import com.ldq.rdp.ui.MainActivity
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.input.AccessoryKeyAction
import com.ldq.rdp.input.AccessoryKeyController
import com.ldq.rdp.input.AccessoryKeyTiming
import com.ldq.rdp.input.CustomShortcutCatalog
import com.ldq.rdp.input.CustomShortcutItem
import com.ldq.rdp.input.ConnectedPeripheral
import com.ldq.rdp.input.ImeViewportPanCalculator
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.SoftKeyboardDispatcher
import com.ldq.rdp.input.SoftKeyboardHeldModifiers
import com.ldq.rdp.input.TouchpadMouseButtonRouter
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.input.WindowsScancodeMap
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
import com.ldq.rdp.model.expandRelayPoolIds
import com.ldq.rdp.model.matchRelayPoolIdsForProfile
import com.ldq.rdp.model.normalizePortForwardRules
import com.ldq.rdp.model.profileSaveBlockerMessage
import com.ldq.rdp.model.validatePortForwardRules
import com.ldq.rdp.ui.home.RelayPoolChipSelector
import com.ldq.rdp.rdp.CaretFocusState
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.CursorVisualState
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.ExtendSessionOptions
import com.ldq.rdp.rdp.RdpMouseButton
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.rdp.StatsCalculator
import com.ldq.rdp.rdp.SwitchableRdpEngine
import com.ldq.rdp.rdp.resolveHudTransportModeLabel
import com.ldq.rdp.rdp.resolveQuickTransportSwitch
import com.ldq.rdp.tunnel.ExtendInvitePayload
import com.ldq.rdp.tunnel.ExtendStandbyCoordinator
import com.ldq.rdp.ui.components.AccessibilityPermissionGuideDialog
import com.ldq.rdp.ui.components.OverlayPermissionGuideDialog
import com.ldq.rdp.ui.components.LocalTextInputFocusObserver
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalCompactTextField
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalSectionTitle
import com.ldq.rdp.ui.components.MinimalSlider
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.PanelNavRow
import com.ldq.rdp.ui.components.PanelQuickTile
import com.ldq.rdp.ui.components.PanelQuickTileRow
import com.ldq.rdp.ui.components.SegmentedControl
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.components.mouseHorizontalScroll
import com.ldq.rdp.ui.components.shouldShowAccessibilityRestrictedSettingsGuide
import com.ldq.rdp.ui.theme.AccentCool
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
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
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import java.util.Locale
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.sqrt
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

class RemoteSessionActivity : ComponentActivity() {
  private lateinit var session: RemoteSessionCoordinator.ActiveSession
  private val engine: SwitchableRdpEngine
    get() = session.engine
  private val pointerController: PointerCaptureController
    get() = session.pointerController
  private lateinit var profile: ConnectionProfile
  private lateinit var profileRepository: ProfileRepository
  private var surfaceView: RdpSurfaceView? = null
  private var cursorOverlayView: CursorOverlayView? = null
  private val hasPointerCaptureState = mutableStateOf(false)
  private val cursorSuppressedByDirectTouchState = mutableStateOf(false)
  private val renderSurfaceResetEpochState = mutableIntStateOf(0)
  private val activeProfileState = mutableStateOf<ConnectionProfile?>(null)
  private val hasOverlayPermissionState = mutableStateOf(false)
  private val multiControlEnabledState = mutableStateOf(false)
  private val liveCursorState = mutableStateOf(CursorVisualState(visible = false))
  private val softKeyboardActiveState = mutableStateOf(false)
  private val heldModifiersState = mutableStateOf(SoftKeyboardHeldModifiers())
  private val imeComposingTextState = mutableStateOf("")
  private val customShortcutsState = mutableStateOf<List<CustomShortcutItem>>(CustomShortcutCatalog.defaultShortcuts())
  private val extendUiState = mutableStateOf(ExtendUiState())
  private val isPortraitOrientationState = mutableStateOf(false)
  private val uiPrefs by lazy {
    getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }
  private val accessoryKeyController by lazy {
    AccessoryKeyController(
      sendKey = { sc, isDown -> if (!isEffectiveViewOnly()) engine.sendKey(sc, isDown) },
      sendText = { text -> if (!isEffectiveViewOnly()) engine.sendText(text) },
      onCtrlAltDel = {
        if (!isEffectiveViewOnly()) {
          engine.sendCtrlAltDel()
        }
      },
      onHeldModifiersChanged = { next ->
        heldModifiersState.value = next
      },
    )
  }
  private val softKeyboardDispatcher by lazy {
    SoftKeyboardDispatcher(
      sendKey = { sc, isDown -> if (!isEffectiveViewOnly()) engine.sendKey(sc, isDown) },
      sendText = { text -> if (!isEffectiveViewOnly()) engine.sendText(text) },
      beforeDispatch = { accessoryKeyController.flushPendingModifiers() },
      heldModifiersProvider = { heldModifiersState.value },
    )
  }
  private var manualDisconnect = false
  private var suppressNextUserLeaveHint = false
  @Volatile private var floatingTransitionInFlight = false
  @Volatile private var localTextInputFocused = false
  private var pendingBridgeDismiss = false
  private var debugNetemReceiver: BroadcastReceiver? = null
  private val renderedTransitionSnapshotIdState = mutableLongStateOf(0L)
  private val mainHandler = Handler(Looper.getMainLooper())
  private val bridgeDismissRunnable = Runnable {
    RemoteSessionCoordinator.dismissFullscreenTransitionBridge()
  }
  private val overlayBoundsRegistry = OverlayBoundsRegistry()
  private val profilePersistExecutor = Executors.newSingleThreadExecutor()

  private fun isEffectiveViewOnly(): Boolean =
    if (extendUiState.value.enabled) extendUiState.value.viewOnly else RemoteSessionCoordinator.isViewOnly.value

  private fun disableSoftKeyboardForViewOnly() {
    softKeyboardActiveState.value = false
    accessoryKeyController.releaseAll()
    heldModifiersState.value = SoftKeyboardHeldModifiers()
    imeComposingTextState.value = ""
    surfaceView?.setSoftKeyboardActive(false)
  }

  private fun applyEffectiveViewOnly(enabled: Boolean) {
    RdpInputSessionBridge.setViewOnlyMode(enabled)
    if (enabled) {
      disableSoftKeyboardForViewOnly()
    }
    surfaceView?.setViewOnlyMode(enabled)
  }

  private fun isRemoteKeyboardBlockedByUi(): Boolean =
    localTextInputFocused || engine.pendingCertPrompt.value != null || isEffectiveViewOnly()
  private val finishFromOverlayCallback: () -> Unit = {
    runOnUiThread {
      if (!isFinishing) {
        manualDisconnect = true
        finish()
      }
    }
  }

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    configureImmersiveFullscreen()
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0)
      overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
    }
    com.ldq.rdp.tunnel.AndroidWifiNetworkHelper.register(this)

    profileRepository = ProfileRepository(this)
    customShortcutsState.value =
      CustomShortcutCatalog.decode(uiPrefs.getString(KEY_CUSTOM_IME_SHORTCUTS, null))
    val extendRequested = intent.getBooleanExtra(EXTRA_EXTEND_MODE, false)
    val resumeActive = intent.getBooleanExtra(EXTRA_RESUME_ACTIVE, false)
    val existing = if (resumeActive && !extendRequested) RemoteSessionCoordinator.getActiveSession() else null
    if (existing != null) {
      session = existing
      profile = existing.profile
      if (existing.isExtendMode) {
        applyExtendWindowConfiguration(extendUiState.value.orientation, extendUiState.value.adaptiveCutout)
      } else {
        applyNormalOrientation(resolveInitialPortraitForCurrentIntent(profile))
      }
    } else {
      val profileId = intent.getStringExtra(EXTRA_PROFILE_ID)
      val targetProfile = profileId?.let { profileRepository.findById(it) }
      if (targetProfile == null) {
        Toast.makeText(this, "未找到对应的主机配置", Toast.LENGTH_SHORT).show()
        finish()
        return
      }
      val extendOptions = if (extendRequested) {
        ExtendStandbyCoordinator.stop()
        val initOrient = intent.getStringExtra(EXTRA_EXTEND_ORIENTATION).orEmpty().ifBlank { "landscape" }
        val initCutout = intent.getBooleanExtra(EXTRA_EXTEND_ADAPTIVE_CUTOUT, false)
        val initNativeMode = intent.getBooleanExtra(EXTRA_EXTEND_NATIVE_MODE, true)
        val (natW, natH) = DeviceDisplayResolver.resolveExtendNativeSize(this, initOrient, initCutout)
        val initW = intent.getIntExtra(EXTRA_EXTEND_WIDTH, natW).takeIf { it >= 480 } ?: natW
        val initH = intent.getIntExtra(EXTRA_EXTEND_HEIGHT, natH).takeIf { it >= 480 } ?: natH
        val initFps = intent.getIntExtra(EXTRA_EXTEND_FPS, 60).coerceIn(15, 120)
        val initMbps = intent.getIntExtra(EXTRA_EXTEND_BITRATE_MBPS, 14).coerceIn(1, 80)
        val initScale = intent.getIntExtra(EXTRA_EXTEND_SCALE_PERCENT, 125)
        val initPlace = DeviceDisplayResolver.parseExtendPlacementCode(intent.getStringExtra(EXTRA_EXTEND_PLACEMENT))
        val initSessionId = intent.getStringExtra(EXTRA_EXTEND_SESSION_ID).orEmpty()
        val initHostName = intent.getStringExtra(EXTRA_EXTEND_HOST_NAME).orEmpty().ifBlank { targetProfile.name }
        val initRoute = intent.getStringExtra(EXTRA_EXTEND_PREFERRED_ROUTE).orEmpty()
        val initAddr = intent.getStringExtra(EXTRA_EXTEND_PREFERRED_ADDR).orEmpty()
        extendUiState.value = ExtendUiState(
          enabled = true,
          sessionId = initSessionId,
          hostName = initHostName,
          placement = initPlace,
          orientation = initOrient,
          width = initW,
          height = initH,
          nativeWidth = natW,
          nativeHeight = natH,
          fps = initFps,
          bitrateMbps = initMbps,
          scalePercent = initScale,
          adaptiveCutout = initCutout,
          nativeMode = initNativeMode,
          viewOnly = false,
          tabletMultiTouch = true,
          virtualMouse = false,
          touchTab = 0,
        )
        applyExtendWindowConfiguration(initOrient, initCutout)
        ExtendSessionOptions(
          enabled = true,
          sessionId = initSessionId,
          placement = initPlace,
          orientation = initOrient,
          scalePercent = initScale,
          fps = initFps,
          bitrateMbps = initMbps,
          width = initW,
          height = initH,
          adaptiveCutout = initCutout,
          nativeMode = initNativeMode,
          preferredRoute = initRoute,
          preferredAddr = initAddr,
        )
      } else {
        extendUiState.value = ExtendUiState(enabled = false)
        null
      }
      session = RemoteSessionCoordinator.startOrAttach(
        context = applicationContext,
        requestedProfile = targetProfile,
        resumeExistingOnly = false,
        extendOptions = extendOptions,
      )
      profile = session.profile
      if (!extendRequested) {
        applyNormalOrientation(resolveInitialPortraitForCurrentIntent(profile))
      }
    }

    activeProfileState.value = profile
    cursorSuppressedByDirectTouchState.value =
      profile.isAndroidHost && profile.touchInputMode == TouchInputMode.DIRECT_TOUCH
    hasOverlayPermissionState.value = Settings.canDrawOverlays(this)
    RemoteSessionCoordinator.attachActivityFinishCallback(finishFromOverlayCallback)

    if (RemoteSessionCoordinator.isFloatingMode.value) {
      RemoteSessionCoordinator.beginRestoreFromFloatingToFullscreen(applicationContext)
    }

    configureImmersiveFullscreen()
    window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)

    RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(this))
    multiControlEnabledState.value = RdpAccessibilityService.isSamsungMultiControlEnabled(this)
    RdpInputSessionBridge.attachSession(
      engine = engine,
      interceptKeys = profile.interceptSystemKeys,
      isWindowFocused = { hasWindowFocus() && !isRemoteKeyboardBlockedByUi() },
      onEmergencyRelease = {
        runOnUiThread {
          surfaceView?.releasePointerCaptureByUser("emergency_shortcut")
        }
      },
    )
    installSurfaceFrameRenderedListener()
    if (BuildConfig.DEBUG) {
      val receiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
          val spec = intent?.getStringExtra("preset")
            ?: intent?.getStringExtra("spec")
            ?: "off"
          RemoteSessionCoordinator.setDebugNetem(spec)
        }
      }
      debugNetemReceiver = receiver
      ContextCompat.registerReceiver(
        this,
        receiver,
        IntentFilter(ACTION_DEBUG_SET_NETEM),
        ContextCompat.RECEIVER_EXPORTED,
      )
    }

    setContent {
      LdqRemoteTheme {
        val pointerCaptured by hasPointerCaptureState
        val cursorSuppressedByDirectTouch by cursorSuppressedByDirectTouchState
        val renderSurfaceResetEpoch by renderSurfaceResetEpochState
        val hasOverlayPerm by hasOverlayPermissionState
        val syncedProfile by RemoteSessionCoordinator.activeProfile.collectAsStateWithLifecycle()
        val currentProfile = syncedProfile ?: activeProfileState.value ?: profile
        val remoteDesktopSize by session.desktopSizeFlow.collectAsStateWithLifecycle()
        val a11yRunning by RdpInputSessionBridge.accessibilityServiceRunning.collectAsStateWithLifecycle()
        val a11yBypassed by RdpInputSessionBridge.accessibilityBypassed.collectAsStateWithLifecycle()
        val multiControlEnabled by multiControlEnabledState
        val sessionState by engine.sessionState.collectAsStateWithLifecycle()
        val stats by engine.connectionStats.collectAsStateWithLifecycle()
        val caretState by engine.caretState.collectAsStateWithLifecycle()
        val pendingCertPrompt by engine.pendingCertPrompt.collectAsStateWithLifecycle()
        val isMuted by RemoteSessionCoordinator.isMuted.collectAsStateWithLifecycle()
        val sessionViewOnly by RemoteSessionCoordinator.isViewOnly.collectAsStateWithLifecycle()
        val isFloatingMode by RemoteSessionCoordinator.isFloatingMode.collectAsState()
        val fullscreenTransitionSnapshot by RemoteSessionCoordinator.fullscreenTransitionSnapshot.collectAsState()
        val pausedSessionBackdrop by RemoteSessionCoordinator.pausedSessionBackdrop.collectAsState()
        val renderedTransitionSnapshotId by renderedTransitionSnapshotIdState
        val softKeyboardActive by softKeyboardActiveState
        val heldModifiers by heldModifiersState
        val imeComposingText by imeComposingTextState
        val customShortcuts by customShortcutsState
        val curExtendState by extendUiState
        val isPortraitOrientation by isPortraitOrientationState
        val effectiveViewOnly = if (curExtendState.enabled) curExtendState.viewOnly else sessionViewOnly

        LaunchedEffect(effectiveViewOnly) {
          applyEffectiveViewOnly(effectiveViewOnly)
        }

        LaunchedEffect(engine, curExtendState.enabled) {
          if (!curExtendState.enabled) return@LaunchedEffect
          engine.extendControlEvents.collect { ev ->
            when (ev.action) {
              "disconnect" -> {
                Toast.makeText(this@RemoteSessionActivity, "电脑端已断开无线副屏", Toast.LENGTH_SHORT).show()
                manualDisconnect = true
                RemoteSessionCoordinator.disconnectAndClose(applicationContext)
                finish()
              }
              "update" -> {
                val prev = extendUiState.value
                val nextOrient = ev.orientation ?: prev.orientation
                val nextCutout = ev.adaptiveCutout ?: prev.adaptiveCutout
                val nextNativeMode = ev.nativeMode ?: prev.nativeMode
                val (natW, natH) = DeviceDisplayResolver.resolveExtendNativeSize(
                  context = this@RemoteSessionActivity,
                  orientation = nextOrient,
                  adaptiveCutout = nextCutout,
                )
                val (nextW, nextH) = if (nextNativeMode) {
                  natW to natH
                } else {
                  DeviceDisplayResolver.normalizeExtendSize(
                    ev.width ?: prev.width,
                    ev.height ?: prev.height,
                    nextOrient,
                  )
                }
                val nextPlace = ev.placement?.let { DeviceDisplayResolver.parseExtendPlacementCode(it) } ?: prev.placement
                val nextFps = ev.fps?.coerceIn(15, 120) ?: prev.fps
                val nextMbps = ev.bitrateMbps?.coerceIn(1, 80) ?: prev.bitrateMbps
                val nextScale = ev.scalePercent?.takeIf { it == 0 || it in 100..300 } ?: prev.scalePercent
                val updated = prev.copy(
                  orientation = nextOrient,
                  adaptiveCutout = nextCutout,
                  nativeMode = nextNativeMode,
                  nativeWidth = natW,
                  nativeHeight = natH,
                  width = nextW,
                  height = nextH,
                  placement = nextPlace,
                  fps = nextFps,
                  bitrateMbps = nextMbps,
                  scalePercent = nextScale,
                )
                extendUiState.value = updated
                if (nextOrient != prev.orientation || nextCutout != prev.adaptiveCutout) {
                  applyExtendWindowConfiguration(nextOrient, nextCutout)
                }
                engine.updateDirectStreamConfig(
                  width = nextW,
                  height = nextH,
                  fps = nextFps,
                  bitrateMbps = nextMbps,
                  useVirtualDisplay = true,
                  privacyScreen = false,
                  redirectAudio = false,
                  lockOnDisconnect = false,
                  streamScalePercent = nextScale,
                  extendDisplay = true,
                  extendPlacement = nextPlace,
                )
              }
            }
          }
        }

        RemoteSessionScreen(
          profile = currentProfile,
          remoteWidth = remoteDesktopSize.first,
          remoteHeight = remoteDesktopSize.second,
          sessionState = sessionState,
          stats = stats,
          extendState = curExtendState,
          renderSurfaceResetEpoch = renderSurfaceResetEpoch,
          pointerCaptured = pointerCaptured,
          a11yEnabled = a11yRunning,
          a11yBypassed = a11yBypassed,
          multiControlEnabled = multiControlEnabled,
          autoCaptureOnConnect = currentProfile.usePointerCapture && !curExtendState.enabled,
          isMuted = isMuted,
          isFloatingMode = isFloatingMode,
          viewOnly = effectiveViewOnly,
          isPortraitOrientation = isPortraitOrientation,
          hasOverlayPermission = hasOverlayPerm,
          overlayRegistry = overlayBoundsRegistry,
          softKeyboardActive = softKeyboardActive,
          heldModifiers = heldModifiers,
          accessoryKeyController = accessoryKeyController,
          imeComposingText = imeComposingText,
          customShortcuts = customShortcuts,
          caretState = caretState,
          cursorSuppressedByDirectTouch = cursorSuppressedByDirectTouch,
          liveCursorProvider = { liveCursorState.value },
          fallbackCursorYProvider = { pointerController.cursorY },
          onSendMouseButton = { button, isDown ->
            if (!isEffectiveViewOnly()) {
              RdpInputSessionBridge.notifyPointerInteraction()
              engine.sendPointerButton(
                button = button,
                isDown = isDown,
                x = pointerController.cursorX,
                y = pointerController.cursorY,
              )
            }
          },
          onSetExternalPrimaryButtonHeld = { held ->
            surfaceView?.setExternalPrimaryButtonHeld(held)
          },
          onDispatchExternalTouchpadFrame = { action, changedPointerId, eventTimeMs, pointers ->
            surfaceView?.dispatchExternalTouchpadFrame(
              action = action,
              changedPointerId = changedPointerId,
              eventTimeMs = eventTimeMs,
              pointers = pointers,
            )
          },
          surfaceViewWindowOffsetProvider = {
            val sv = surfaceView
            if (sv != null && sv.isAttachedToWindow) {
              val loc = IntArray(2)
              sv.getLocationInWindow(loc)
              loc[0].toFloat() to loc[1].toFloat()
            } else {
              0f to 0f
            }
          },
          onToggleSoftKeyboard = { enable ->
            if (enable && isEffectiveViewOnly()) {
              disableSoftKeyboardForViewOnly()
              return@RemoteSessionScreen
            }
            softKeyboardActiveState.value = enable
            if (!enable) {
              accessoryKeyController.releaseAll()
              heldModifiersState.value = SoftKeyboardHeldModifiers()
              imeComposingTextState.value = ""
            }
            surfaceView?.setSoftKeyboardActive(enable)
          },
          onRestoreSoftKeyboardFocus = {
            if (softKeyboardActiveState.value && !isEffectiveViewOnly()) {
              surfaceView?.setSoftKeyboardActive(true)
            }
          },
          onUpdateCustomShortcuts = { next ->
            customShortcutsState.value = next
            uiPrefs.edit().putString(KEY_CUSTOM_IME_SHORTCUTS, CustomShortcutCatalog.encode(next)).apply()
          },
          onEnsurePointerCapture = {
            if (hasWindowFocus() && !extendUiState.value.enabled && !isEffectiveViewOnly()) {
              surfaceView?.post {
                surfaceView?.requestPointerCaptureByUser("ensure_capture")
              }
            }
          },
          onCreateSurfaceView = { ctx ->
            val marginPx = 4f * ctx.resources.displayMetrics.density
              RdpSurfaceView(
                context = ctx,
                engine = engine,
                pointerController = pointerController,
                pointerCaptureEnabled = currentProfile.usePointerCapture && !curExtendState.enabled && !currentProfile.isAndroidHost,
                initialTouchInputMode = if (curExtendState.enabled) {
                  if (curExtendState.touchTab == 0 && !curExtendState.virtualMouse) TouchInputMode.DIRECT_TOUCH
                  else TouchInputMode.FULLSCREEN_TOUCHPAD
                } else currentProfile.touchInputMode,
                initialNaturalScroll = currentProfile.naturalScroll,
                onCaptureStateChanged = { captured -> hasPointerCaptureState.value = captured },
                isOverlayPointBlocked = { wx, wy -> overlayBoundsRegistry.contains(wx, wy, marginPx) },
                onImeCommitText = { text ->
                  softKeyboardDispatcher.dispatchCommittedText(text)
                },
                onImeComposingChanged = { comp -> imeComposingTextState.value = comp },
                onImeDeleteBackward = { count ->
                  softKeyboardDispatcher.dispatchDeleteBackward(count)
                },
                onImeKeyEvent = { keyCode, isDown, unicodeChar ->
                  softKeyboardDispatcher.dispatchImeKeyEvent(
                    keyCode = keyCode,
                    isDown = isDown,
                    unicodeChar = unicodeChar,
                  )
                },
                onImeActionEnter = {
                  WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ENTER)?.let { sc ->
                    softKeyboardDispatcher.dispatchKeyTap(sc)
                  }
                },
                onBeforePointerInteraction = {
                  if (!isEffectiveViewOnly()) {
                    accessoryKeyController.flushPendingModifiers()
                  }
                },
                onSurfaceAttached = {
                  RemoteSessionCoordinator.completeFloatingOverlayHandoff()
                },
                onPointerInputSourceChanged = { isDirectTouch ->
                  val cur = RemoteSessionCoordinator.activeProfile.value ?: activeProfileState.value ?: profile
                  val suppressed = isDirectTouch && cur.isAndroidHost
                  if (cursorSuppressedByDirectTouchState.value != suppressed) {
                    cursorSuppressedByDirectTouchState.value = suppressed
                  }
                  cursorOverlayView?.setSuppressedByDirectTouch(suppressed)
                },
                onAndroidEdgeNavAction = { action ->
                  if (!isEffectiveViewOnly()) {
                    engine.sendSpecialAction(action)
                  }
                },
              ).also { sv ->
                surfaceView = sv
                val curViewOnly = if (curExtendState.enabled) {
                  curExtendState.viewOnly
                } else {
                  RemoteSessionCoordinator.isViewOnly.value
                }
                sv.setViewOnlyMode(curViewOnly)
                sv.setMacOsHost(currentProfile.isMacOsHost)
                if (curExtendState.enabled) {
                  sv.setTabletMultiTouchMode(curExtendState.touchTab == 0 && curExtendState.tabletMultiTouch && !curExtendState.virtualMouse)
                }
                if (softKeyboardActiveState.value && !curViewOnly) {
                  sv.setSoftKeyboardActive(true)
                }
              }
          },
          onReleaseSurfaceView = { view ->
            if (surfaceView === view) {
              surfaceView = null
            }
          },
          onCreateCursorView = { ctx ->
            CursorOverlayView(ctx).also { overlay ->
              overlay.setSuppressedByDirectTouch(cursorSuppressedByDirectTouchState.value)
              cursorOverlayView = overlay
              attachCursorListener(overlay)
            }
          },
          onSetOverlayCaptureSuspended = { suspended ->
            surfaceView?.setCaptureSuspendedByOverlay(suspended)
          },
          onLocalTextInputFocusChanged = { focused ->
            val wasFocused = localTextInputFocused
            localTextInputFocused = focused
            if (focused && !wasFocused) {
              RdpInputSessionBridge.releaseAllModifiers()
            } else if (!focused && wasFocused && !softKeyboardActiveState.value && !isRemoteKeyboardBlockedByUi()) {
              surfaceView?.post {
                if (!softKeyboardActiveState.value && !isRemoteKeyboardBlockedByUi()) {
                  surfaceView?.requestFocus()
                }
              }
            }
          },
          onRestoreCanvasFocus = {
            if (!softKeyboardActiveState.value && !isRemoteKeyboardBlockedByUi()) {
              surfaceView?.post {
                if (!softKeyboardActiveState.value && !isRemoteKeyboardBlockedByUi()) {
                  surfaceView?.requestFocus()
                }
              }
            }
          },
          onOpenAccessibilitySettings = {
            suppressNextUserLeaveHint = true
            runCatching { startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
          },
          onOpenAppDetailsSettings = {
            suppressNextUserLeaveHint = true
            runCatching {
              startActivity(
                Intent(
                  Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                  Uri.parse("package:$packageName"),
                )
              )
            }.onFailure {
              runCatching { startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
            }
          },
          onToggleMute = { RemoteSessionCoordinator.toggleMute(applicationContext) },
          onToggleViewOnly = {
            val next = RemoteSessionCoordinator.toggleViewOnly()
            applyEffectiveViewOnly(next)
          },
          onToggleScreenOrientation = { toggleNormalScreenOrientation() },
          onEnterFloatingWindow = {
            if (Settings.canDrawOverlays(this)) {
              enterFloatingAndNavigateHome(showNoPermissionNotice = false)
            } else {
              suppressNextUserLeaveHint = true
              startActivity(
                Intent(
                  Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                  Uri.parse("package:$packageName"),
                )
              )
            }
          },
          onReturnHomeWithFloating = {
            enterFloatingAndNavigateHome(showNoPermissionNotice = true)
          },
          onReturnHomeAndDisconnectEnded = {
            manualDisconnect = true
            RemoteSessionCoordinator.disconnectAndClose(applicationContext)
            navigateToHomeActivity()
            finish()
          },
          fullscreenTransitionSnapshot = fullscreenTransitionSnapshot,
          pausedSessionBackdrop = pausedSessionBackdrop,
          renderedTransitionSnapshotId = renderedTransitionSnapshotId,
          onClearTransitionSnapshot = { snapId ->
            RemoteSessionCoordinator.clearFullscreenTransitionSnapshot(snapId)
          },
          onSendWinKey = { if (!isEffectiveViewOnly()) engine.sendWinKeyTap() },
          onSendCtrlAltDel = { if (!isEffectiveViewOnly()) engine.sendCtrlAltDel() },
          onSendAndroidNav = { action -> if (!isEffectiveViewOnly()) engine.sendSpecialAction(action) },
          onToggleAndroidKeepUnlocked = { keepUnlocked ->
            RemoteSessionCoordinator.setAndroidKeepUnlocked(keepUnlocked)
          },
          onToggleAndroidDimScreen = { dimmed ->
            RemoteSessionCoordinator.setAndroidDimScreen(dimmed)
          },
          onSyncClipboard = {
            engine.forceSyncClipboardToRemote()
            Toast.makeText(this, "已同步本机剪贴板到远端设备", Toast.LENGTH_SHORT).show()
          },
          onApplySettings = { updated, reconnectNow ->
            applyProfileSettings(updated, reconnectNow)
          },
          onSwitchTransportMode = { targetMode ->
            val curSession = engine.sessionState.value
            val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
            val relayUnavailable =
              com.ldq.rdp.tunnel.TunnelClientManager.shouldBlockSwitchToRelay(engine.currentTunnelStatus(), isLive) ||
                (isLive && engine.connectionStats.value.relayDisabled)
            if (targetMode == TransportMode.RELAY_ONLY && relayUnavailable) {
              Toast.makeText(
                this,
                com.ldq.rdp.tunnel.TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
                Toast.LENGTH_LONG,
              ).show()
              false
            } else {
              val updated = profile.copy(
                transportMode = targetMode,
                tunnelServer = profile.tunnelServer.ifBlank { profile.host },
              )
              profile = updated
              activeProfileState.value = updated
              RemoteSessionCoordinator.updateProfile(updated)
              profileRepository.upsertProfile(updated)
              engine.disconnect()
              engine.connect(updated)
              true
            }
          },
          onReconnect = {
            engine.disconnect()
            engine.connect(profile)
          },
          onUpdateExtendState = { nextState, applyStream ->
            val prev = extendUiState.value
            extendUiState.value = nextState
            if (nextState.orientation != prev.orientation || nextState.adaptiveCutout != prev.adaptiveCutout) {
              applyExtendWindowConfiguration(nextState.orientation, nextState.adaptiveCutout)
            }
            applyEffectiveViewOnly(if (nextState.enabled) nextState.viewOnly else RemoteSessionCoordinator.isViewOnly.value)
            surfaceView?.setTabletMultiTouchMode(nextState.touchTab == 0 && nextState.tabletMultiTouch && !nextState.virtualMouse)
            surfaceView?.updateTouchConfig(
              if (nextState.touchTab == 0 && !nextState.virtualMouse) TouchInputMode.DIRECT_TOUCH
              else TouchInputMode.FULLSCREEN_TOUCHPAD,
              currentProfile.naturalScroll,
            )
            if (applyStream) {
              engine.updateDirectStreamConfig(
                width = nextState.width,
                height = nextState.height,
                fps = nextState.fps,
                bitrateMbps = nextState.bitrateMbps,
                useVirtualDisplay = true,
                privacyScreen = false,
                redirectAudio = false,
                lockOnDisconnect = false,
                streamScalePercent = nextState.scalePercent,
                extendDisplay = true,
                extendPlacement = nextState.placement,
              )
            }
          },
          onExtendSensitivityChanged = { sens ->
            pointerController.sensitivity = sens.coerceIn(0.2f, 2.5f)
          },
          onExtendShowDesktop = {
            if (isEffectiveViewOnly()) return@RemoteSessionScreen
            val meta = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)
            val dKey = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_D)
            if (meta != null && dKey != null) {
              engine.sendKey(meta, true)
              engine.sendKey(dKey, true)
              engine.sendKey(dKey, false)
              engine.sendKey(meta, false)
            }
          },
          onExtendTaskView = {
            if (isEffectiveViewOnly()) return@RemoteSessionScreen
            val meta = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)
            val tabKey = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_TAB)
            if (meta != null && tabKey != null) {
              engine.sendKey(meta, true)
              engine.sendKey(tabKey, true)
              engine.sendKey(tabKey, false)
              engine.sendKey(meta, false)
            }
          },
          activeTunnelHandle = engine.activeTunnelHandle(),
          onBeforeExternalActivity = { suppressNextUserLeaveHint = true },
          onDisconnect = {
            manualDisconnect = true
            RemoteSessionCoordinator.disconnectAndClose(applicationContext)
            finish()
          },
        )
        pendingCertPrompt?.let { prompt ->
          val shortId = prompt.fingerprint.take(12)
          val prevShortId = prompt.previousFingerprint.take(12)
          AlertDialog(
            onDismissRequest = { engine.respondToDirectCertPrompt(false) },
            properties = DialogProperties(
              dismissOnBackPress = true,
              dismissOnClickOutside = false,
            ),
            title = {
              Text(if (prompt.isChanged) "目标设备身份发生变化" else "确认连接这台设备")
            },
            text = {
              Text(
                if (prompt.isChanged) {
                  "${prompt.host}:${prompt.port}\n原设备标识：$prevShortId\n新设备标识：$shortId\n\n如果该设备刚重装系统或重置应用可继续连接，否则建议先核对再连接。"
                } else {
                  "${prompt.host}:${prompt.port}\n设备标识：$shortId\n\n确认这是你自己的设备后再继续连接。"
                }
              )
            },
            confirmButton = {
              Button(onClick = { engine.respondToDirectCertPrompt(true) }) {
                Text(if (prompt.isChanged) "仍然连接" else "信任并连接")
              }
            },
            dismissButton = {
              TextButton(onClick = { engine.respondToDirectCertPrompt(false) }) {
                Text("取消")
              }
            },
          )
        }
      }
    }
  }

  override fun onStart() {
    super.onStart()
    if (::session.isInitialized) {
      configureImmersiveFullscreen()
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    if (!::session.isInitialized) return
    configureImmersiveFullscreen()
    val extendRequested = intent.getBooleanExtra(EXTRA_EXTEND_MODE, false)
    val resumeActive = intent.getBooleanExtra(EXTRA_RESUME_ACTIVE, false)
    val requestedProfileId = intent.getStringExtra(EXTRA_PROFILE_ID)
    val sessionEndedOrError = engine.sessionState.value is RdpSessionState.Disconnected ||
      engine.sessionState.value is RdpSessionState.Error
    if (
      shouldRecreateSessionOnNewIntent(
        resumeActive = resumeActive,
        extendRequested = extendRequested,
        currentIsExtend = extendUiState.value.enabled,
        requestedProfileId = requestedProfileId,
        currentProfileId = profile.id,
        sessionEndedOrError = sessionEndedOrError,
      )
    ) {
      if (RemoteSessionCoordinator.isFloatingMode.value) {
        RemoteSessionCoordinator.exitFloatingOverlayToFullscreen(applicationContext)
      }
      recreate()
      return
    }
    if (RemoteSessionCoordinator.isFloatingMode.value) {
      restoreFromFloatingToFullscreen()
    }
    if (!extendUiState.value.enabled) {
      applyNormalOrientation(profile.height > profile.width)
    }
  }

  override fun onResume() {
    super.onResume()
    floatingTransitionInFlight = false
    if (!::session.isInitialized) return
    hasOverlayPermissionState.value = Settings.canDrawOverlays(this)
    configureImmersiveFullscreen()
    if (RemoteSessionCoordinator.isFloatingMode.value) {
      restoreFromFloatingToFullscreen()
    } else {
      engine.setForeground(true)
    }
    RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(this))
    multiControlEnabledState.value = RdpAccessibilityService.isSamsungMultiControlEnabled(this)
    if (RemoteSessionCoordinator.hasPendingFullscreenBridge()) {
      pendingBridgeDismiss = true
      scheduleDismissFullscreenBridgeIfFocused()
    }
    if (hasWindowFocus()) {
      RdpInputSessionBridge.updateWindowFocus(true)
    }
  }

  override fun onUserLeaveHint() {
    super.onUserLeaveHint()
    if (!::session.isInitialized) return
    if (suppressNextUserLeaveHint) {
      suppressNextUserLeaveHint = false
      return
    }
    if (!isFinishing &&
      !manualDisconnect &&
      !extendUiState.value.enabled &&
      engine.sessionState.value is RdpSessionState.Connected &&
      Settings.canDrawOverlays(this)
    ) {
      if (RemoteSessionCoordinator.enterFloatingWindow(applicationContext)) {
        captureFullscreenSnapshotForFloating { snapshot ->
          if (snapshot != null) {
            RemoteSessionCoordinator.setPausedSessionBackdrop(snapshot)
            RemoteSessionCoordinator.updateFloatingTransitionCover(snapshot)
          }
        }
      }
    }
  }

  override fun onPause() {
    pendingBridgeDismiss = false
    mainHandler.removeCallbacks(bridgeDismissRunnable)
    RemoteSessionCoordinator.dismissFullscreenTransitionBridge()
    if (::session.isInitialized) {
      accessoryKeyController.releaseAll()
      if (!RemoteSessionCoordinator.isFloatingMode.value) {
        engine.setForeground(false)
      }
      RdpInputSessionBridge.updateWindowFocus(false)
    }
    super.onPause()
  }

  override fun onWindowFocusChanged(hasFocus: Boolean) {
    super.onWindowFocusChanged(hasFocus)
    if (!::session.isInitialized) return
    if (!hasFocus) {
      accessoryKeyController.releaseAll()
    }
    RdpInputSessionBridge.updateWindowFocus(hasFocus)
    if (hasFocus) {
      scheduleDismissFullscreenBridgeIfFocused()
      configureImmersiveFullscreen()
      engine.syncClipboardToRemote()
      if (!extendUiState.value.enabled &&
        !isEffectiveViewOnly() &&
        profile.usePointerCapture &&
        engine.sessionState.value is RdpSessionState.Connected &&
        surfaceView?.isUserReleasedCapture() != true &&
        !softKeyboardActiveState.value
      ) {
        surfaceView?.post {
          surfaceView?.requestPointerCaptureIfEligible("window_focus")
        }
      }
    }
  }

  @SuppressLint("RestrictedApi")
  override fun dispatchKeyEvent(event: KeyEvent): Boolean {
    val isKeyboardSource = (event.source and InputDevice.SOURCE_KEYBOARD) != 0
    if (::session.isInitialized && !isEffectiveViewOnly() && isKeyboardSource && event.device?.isVirtual != true) {
      if (RdpInputSessionBridge.handlePhysicalKeyEvent(event, sourceTag = "Activity")) {
        return true
      }
    }
    return super.dispatchKeyEvent(event)
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    if (::session.isInitialized) {
      configureImmersiveFullscreen()
    }
  }

  override fun onDestroy() {
    pendingBridgeDismiss = false
    mainHandler.removeCallbacks(bridgeDismissRunnable)
    RemoteSessionCoordinator.dismissFullscreenTransitionBridge()
    profilePersistExecutor.shutdown()
    debugNetemReceiver?.let { receiver ->
      runCatching { unregisterReceiver(receiver) }
    }
    debugNetemReceiver = null
    if (::session.isInitialized) {
      accessoryKeyController.releaseAll()
      engine.setSurfaceFrameRenderedListener(null)
      RemoteSessionCoordinator.detachActivityFinishCallback(finishFromOverlayCallback)
      RdpInputSessionBridge.detachSession(engine)
      if ((manualDisconnect || isFinishing) && !RemoteSessionCoordinator.isFloatingMode.value) {
        RemoteSessionCoordinator.releaseSession(applicationContext)
      }
    }
    floatingTransitionInFlight = false
    super.onDestroy()
  }

  private fun attachCursorListener(overlay: CursorOverlayView) {
    engine.setCursorListener { cursorState ->
      overlay.updateCursor(cursorState)
      liveCursorState.value = cursorState
    }
  }

  private fun installSurfaceFrameRenderedListener() {
    engine.setSurfaceFrameRenderedListener { renderedSurface ->
      runOnUiThread {
        val sv = surfaceView ?: return@runOnUiThread
        val snap = RemoteSessionCoordinator.fullscreenTransitionSnapshot.value ?: return@runOnUiThread
        if (sv.holder.surface === renderedSurface) {
          sv.postOnAnimation {
            if (RemoteSessionCoordinator.fullscreenTransitionSnapshot.value?.id == snap.id) {
              renderedTransitionSnapshotIdState.longValue = snap.id
            }
          }
        }
      }
    }
  }

  private fun captureFullscreenSnapshotForFloating(onReady: (Bitmap?) -> Unit) {
    val sv = surfaceView
    if (
      sv == null ||
      !sv.isAttachedToWindow ||
      !sv.holder.surface.isValid ||
      sv.width <= 0 ||
      sv.height <= 0 ||
      engine.sessionState.value !is RdpSessionState.Connected
    ) {
      onReady(null)
      return
    }
    val (snapW, snapH) = computeCompactTransitionSnapshotSize(sv.width, sv.height, maxEdgePx = 1600)
    val dest = runCatching { createBitmap(snapW, snapH) }.getOrNull() ?: run {
      onReady(null)
      return
    }
    val finished = AtomicBoolean(false)
    val timeoutRunnable = Runnable {
      if (finished.compareAndSet(false, true)) {
        onReady(null)
      }
    }
    mainHandler.postDelayed(timeoutRunnable, FLOATING_SNAPSHOT_COPY_TIMEOUT_MS)
    try {
      PixelCopy.request(
        sv,
        dest,
        { result ->
          if (finished.compareAndSet(false, true)) {
            mainHandler.removeCallbacks(timeoutRunnable)
            onReady(if (result == PixelCopy.SUCCESS && !dest.isRecycled) dest else null)
          }
        },
        mainHandler,
      )
    } catch (_: Throwable) {
      if (finished.compareAndSet(false, true)) {
        mainHandler.removeCallbacks(timeoutRunnable)
        onReady(null)
      }
    }
  }

  private fun enterFloatingAndNavigateHome(showNoPermissionNotice: Boolean) {
    if (floatingTransitionInFlight) return
    val canDrawOverlay = Settings.canDrawOverlays(this)
    if (!canDrawOverlay) {
      accessoryKeyController.releaseAll()
      if (softKeyboardActiveState.value) {
        disableSoftKeyboardForViewOnly()
      }
      if (showNoPermissionNotice) {
        Toast.makeText(this, "未开启悬浮窗权限，已后台保持连接并返回首页", Toast.LENGTH_SHORT).show()
      }
      navigateToHomeActivity()
      return
    }
    floatingTransitionInFlight = true
    captureFullscreenSnapshotForFloating { snapshot ->
      if (isFinishing || isDestroyed || manualDisconnect) {
        floatingTransitionInFlight = false
        return@captureFullscreenSnapshotForFloating
      }
      accessoryKeyController.releaseAll()
      if (softKeyboardActiveState.value) {
        disableSoftKeyboardForViewOnly()
      }
      RemoteSessionCoordinator.setPausedSessionBackdrop(snapshot)
      val floatingShown = RemoteSessionCoordinator.enterFloatingWindow(
        context = applicationContext,
        initialSnapshot = snapshot,
      )
      floatingTransitionInFlight = false
      if (!floatingShown) {
        RemoteSessionCoordinator.setPausedSessionBackdrop(null)
        Toast.makeText(this, "无法开启悬浮小窗，已后台保持连接并返回首页", Toast.LENGTH_SHORT).show()
      }
      navigateToHomeActivity()
    }
  }

  private fun navigateToHomeActivity() {
    suppressNextUserLeaveHint = true
    startActivity(
      MainActivity.createHomeIntent(this),
      createSmoothTransitionBundle(this),
    )
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      @Suppress("DEPRECATION")
      overridePendingTransition(0, 0)
    }
  }

  private fun restoreFromFloatingToFullscreen() {
    val validSv = surfaceView?.takeIf {
      it.holder.surface.isValid && it.width > 0 && it.height > 0
    }
    RemoteSessionCoordinator.beginRestoreFromFloatingToFullscreen(applicationContext)
    cursorOverlayView?.let { overlay ->
      attachCursorListener(overlay)
    }
    if (validSv != null) {
      engine.attachSurface(validSv.holder.surface, validSv.width, validSv.height)
      RemoteSessionCoordinator.completeFloatingOverlayHandoff()
    }
    if (RemoteSessionCoordinator.hasPendingFullscreenBridge()) {
      pendingBridgeDismiss = true
      scheduleDismissFullscreenBridgeIfFocused()
    }
  }

  private fun scheduleDismissFullscreenBridgeIfFocused() {
    if (!pendingBridgeDismiss) return
    if (!RemoteSessionCoordinator.hasPendingFullscreenBridge()) {
      pendingBridgeDismiss = false
      return
    }
    if (!hasWindowFocus()) return
    pendingBridgeDismiss = false
    mainHandler.removeCallbacks(bridgeDismissRunnable)
    val decor = window.decorView
    if (decor.isAttachedToWindow) {
      decor.postOnAnimation {
        if (!isFinishing && !isDestroyed) {
          mainHandler.postDelayed(bridgeDismissRunnable, FULLSCREEN_BRIDGE_SETTLE_DELAY_MS)
        }
      }
    } else {
      mainHandler.postDelayed(bridgeDismissRunnable, FULLSCREEN_BRIDGE_SETTLE_DELAY_MS)
    }
  }

  private fun resolveInitialPortraitForCurrentIntent(target: ConnectionProfile): Boolean =
    resolveInitialNormalOrientationPortrait(
      isAndroidHost = target.isAndroidHost,
      profileWidth = target.width,
      profileHeight = target.height,
      hasLaunchPortraitExtra = intent.hasExtra(EXTRA_LAUNCH_PORTRAIT),
      launchPortrait = intent.getBooleanExtra(EXTRA_LAUNCH_PORTRAIT, false),
      currentConfigPortrait = resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT,
    )

  private fun applyNormalOrientation(portrait: Boolean) {
    if (isInMultiWindowMode) {
      isPortraitOrientationState.value =
        resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT
      return
    }
    isPortraitOrientationState.value = portrait
    val targetOrientation = if (portrait) {
      ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
    } else {
      ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
    }
    if (requestedOrientation != targetOrientation) {
      requestedOrientation = targetOrientation
    }
  }

  private fun toggleNormalScreenOrientation() {
    if (extendUiState.value.enabled) return
    val nextPortrait = !isPortraitOrientationState.value
    applyNormalOrientation(nextPortrait)
    if (profile.isAndroidHost) {
      return
    }
    val (nextW, nextH) = DeviceDisplayResolver.orientedDimensions(
      width = profile.width,
      height = profile.height,
      portrait = nextPortrait,
    )
    if (nextW != profile.width || nextH != profile.height) {
      applyProfileSettings(
        updated = profile.copy(width = nextW, height = nextH),
        reconnectNow = false,
      )
    }
  }

  private fun applyProfileSettings(updated: ConnectionProfile, reconnectNow: Boolean) {
    val prevProfile = profile
    val prevProtocol = prevProfile.sessionProtocol
    val curSession = engine.sessionState.value
    val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
    val relayUnavailable =
      com.ldq.rdp.tunnel.TunnelClientManager.shouldBlockSwitchToRelay(engine.currentTunnelStatus(), isLive) ||
        (isLive && engine.connectionStats.value.relayDisabled)
    if (updated.transportMode == TransportMode.RELAY_ONLY &&
      prevProfile.transportMode != TransportMode.RELAY_ONLY &&
      relayUnavailable
    ) {
      Toast.makeText(
        this,
        com.ldq.rdp.tunnel.TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        Toast.LENGTH_LONG,
      ).show()
      return
    }
    val coordinatorActive = RemoteSessionCoordinator.activeProfile.value
    val mergedUpdated = if (
      updated.isAndroidHost &&
      !extendUiState.value.enabled &&
      coordinatorActive?.id == updated.id
    ) {
      updated.copy(
        androidKeepUnlocked = RemoteSessionCoordinator.androidKeepUnlocked.value,
        androidDimScreen = RemoteSessionCoordinator.androidDimScreen.value,
      )
    } else {
      updated
    }
    profile = mergedUpdated
    activeProfileState.value = mergedUpdated
    pointerController.sensitivity = mergedUpdated.mouseSensitivity
    surfaceView?.setPointerCaptureEnabled(
      mergedUpdated.usePointerCapture && !extendUiState.value.enabled && !mergedUpdated.isAndroidHost,
    )
    surfaceView?.updateTouchConfig(mergedUpdated.touchInputMode, mergedUpdated.naturalScroll)
    val suppressedCursor = mergedUpdated.isAndroidHost && mergedUpdated.touchInputMode == TouchInputMode.DIRECT_TOUCH
    cursorSuppressedByDirectTouchState.value = suppressedCursor
    cursorOverlayView?.setSuppressedByDirectTouch(suppressedCursor)
    RdpInputSessionBridge.setInterceptSystemKeys(mergedUpdated.interceptSystemKeys)
    RemoteSessionCoordinator.updateProfile(mergedUpdated)
    profilePersistExecutor.execute {
      runCatching { profileRepository.upsertProfile(mergedUpdated) }
        .onFailure { err -> Log.w("RemoteSessionActivity", "persist profile failed: ${err.message}") }
    }
    val streamResolutionMismatch = !updated.isAndroidHost && hasLiveStreamResolutionMismatch(
      sessionState = curSession,
      targetWidth = updated.width,
      targetHeight = updated.height,
    )
    val androidResChanged = updated.isAndroidHost &&
      (updated.androidResolutionMode != prevProfile.androidResolutionMode ||
        updated.width != prevProfile.width ||
        updated.height != prevProfile.height)
    val streamParamsChanged =
      androidResChanged ||
        (!updated.isAndroidHost && (updated.width != prevProfile.width || updated.height != prevProfile.height)) ||
        streamResolutionMismatch ||
        updated.streamFps != prevProfile.streamFps ||
        updated.targetBitrateMbps != prevProfile.targetBitrateMbps ||
        updated.streamScalePercent != prevProfile.streamScalePercent ||
        (!updated.isAndroidHost && updated.useVirtualDisplay != prevProfile.useVirtualDisplay) ||
        (!updated.isAndroidHost && updated.privacyScreen != prevProfile.privacyScreen) ||
        updated.redirectAudio != prevProfile.redirectAudio ||
        (!updated.isAndroidHost && updated.lockOnDisconnect != prevProfile.lockOnDisconnect) ||
        updated.blockHostInput != prevProfile.blockHostInput
    val portForwardsChanged = updated.portForwards != prevProfile.portForwards
    if (updated.sessionProtocol != prevProtocol || reconnectNow) {
      engine.disconnect()
      if (updated.sessionProtocol != prevProtocol) {
        engine.clearSurfaceForProtocolSwitch()
        renderSurfaceResetEpochState.intValue += 1
      }
      engine.connect(updated)
    } else {
      if (portForwardsChanged) {
        engine.setPortForwards(updated.portForwards) { res ->
          res.onFailure { err ->
            runOnUiThread {
              Toast.makeText(
                this,
                err.message ?: "端口映射生效失败",
                Toast.LENGTH_LONG,
              ).show()
            }
          }
        }
      }
      if (updated.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
        if (streamParamsChanged) {
          engine.updateDirectStreamConfig(
            width = updated.width,
            height = updated.height,
            fps = updated.streamFps,
            bitrateMbps = updated.targetBitrateMbps,
            useVirtualDisplay = updated.useVirtualDisplay,
            privacyScreen = updated.privacyScreen,
            redirectAudio = updated.redirectAudio,
            lockOnDisconnect = updated.lockOnDisconnect,
            streamScalePercent = updated.streamScalePercent,
            blockHostInput = updated.blockHostInput,
            androidResolutionMode = updated.androidResolutionMode,
            hostScreenWidth = updated.hostScreenWidth,
            hostScreenHeight = updated.hostScreenHeight,
          )
        }
      } else {
        val resolutionChanged = updated.width != prevProfile.width || updated.height != prevProfile.height
        if (resolutionChanged && !engine.updateRdpDisplayLayout(updated.width, updated.height)) {
          engine.disconnect()
          engine.connect(updated)
        } else {
          engine.updateBitrateCap(updated.targetBitrateMbps, updated.codecMode)
        }
      }
    }
  }

  private fun applyExtendWindowConfiguration(orientation: String, adaptiveCutout: Boolean) {
    requestedOrientation = if (orientation.equals("portrait", ignoreCase = true)) {
      ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
    } else {
      ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
      window.attributes = window.attributes.apply {
        layoutInDisplayCutoutMode = if (adaptiveCutout) {
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_NEVER
        } else {
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }
      }
    }
  }

  private fun configureImmersiveFullscreen() {
    WindowCompat.setDecorFitsSystemWindows(window, false)
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
      val avoidCutout = extendUiState.value.enabled && extendUiState.value.adaptiveCutout
      window.attributes = window.attributes.apply {
        layoutInDisplayCutoutMode = if (avoidCutout) {
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_NEVER
        } else {
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }
      }
    }
    WindowInsetsControllerCompat(window, window.decorView).apply {
      hide(WindowInsetsCompat.Type.systemBars())
      systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
    }
  }

  companion object {
    private const val EXTRA_PROFILE_ID = "profile_id"
    private const val EXTRA_RESUME_ACTIVE = "resume_active"
    private const val EXTRA_LAUNCH_PORTRAIT = "launch_portrait"
    private const val EXTRA_EXTEND_MODE = "extend_mode"
    private const val EXTRA_EXTEND_SESSION_ID = "extend_session_id"
    private const val EXTRA_EXTEND_HOST_NAME = "extend_host_name"
    private const val EXTRA_EXTEND_PLACEMENT = "extend_placement"
    private const val EXTRA_EXTEND_ORIENTATION = "extend_orientation"
    private const val EXTRA_EXTEND_WIDTH = "extend_width"
    private const val EXTRA_EXTEND_HEIGHT = "extend_height"
    private const val EXTRA_EXTEND_FPS = "extend_fps"
    private const val EXTRA_EXTEND_BITRATE_MBPS = "extend_bitrate_mbps"
    private const val EXTRA_EXTEND_SCALE_PERCENT = "extend_scale_percent"
    private const val EXTRA_EXTEND_ADAPTIVE_CUTOUT = "extend_adaptive_cutout"
    private const val EXTRA_EXTEND_NATIVE_MODE = "extend_native_mode"
    private const val EXTRA_EXTEND_PREFERRED_ROUTE = "extend_preferred_route"
    private const val EXTRA_EXTEND_PREFERRED_ADDR = "extend_preferred_addr"
    private const val KEY_CUSTOM_IME_SHORTCUTS = "custom_ime_shortcuts_v1"
    private const val ACTION_DEBUG_SET_NETEM = "com.ldq.rdp.DEBUG_SET_NETEM"
    private const val FLOATING_SNAPSHOT_COPY_TIMEOUT_MS = 90L
    private const val FULLSCREEN_BRIDGE_SETTLE_DELAY_MS = 85L

    fun createIntent(context: Context, profileId: String): Intent =
      Intent(context, RemoteSessionActivity::class.java)
        .putExtra(EXTRA_PROFILE_ID, profileId)
        .putExtra(
          EXTRA_LAUNCH_PORTRAIT,
          context.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT,
        )
        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)

    fun createExtendIntent(context: Context, invite: ExtendInvitePayload): Intent =
      Intent(context, RemoteSessionActivity::class.java)
        .putExtra(EXTRA_PROFILE_ID, invite.profileId)
        .putExtra(EXTRA_EXTEND_MODE, true)
        .putExtra(EXTRA_EXTEND_SESSION_ID, invite.sessionId)
        .putExtra(EXTRA_EXTEND_HOST_NAME, invite.hostName)
        .putExtra(EXTRA_EXTEND_PLACEMENT, invite.placement)
        .putExtra(EXTRA_EXTEND_ORIENTATION, invite.orientation)
        .putExtra(EXTRA_EXTEND_WIDTH, invite.width)
        .putExtra(EXTRA_EXTEND_HEIGHT, invite.height)
        .putExtra(EXTRA_EXTEND_FPS, invite.fps)
        .putExtra(EXTRA_EXTEND_BITRATE_MBPS, invite.bitrateMbps)
        .putExtra(EXTRA_EXTEND_SCALE_PERCENT, invite.scalePercent)
        .putExtra(EXTRA_EXTEND_ADAPTIVE_CUTOUT, invite.adaptiveCutout)
        .putExtra(EXTRA_EXTEND_NATIVE_MODE, invite.nativeMode)
        .putExtra(EXTRA_EXTEND_PREFERRED_ROUTE, invite.preferredRoute)
        .putExtra(EXTRA_EXTEND_PREFERRED_ADDR, invite.preferredAddr)
        .addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or
            Intent.FLAG_ACTIVITY_SINGLE_TOP or
            Intent.FLAG_ACTIVITY_NO_ANIMATION
        )

    fun createResumeIntent(context: Context): Intent =
      Intent(context, RemoteSessionActivity::class.java)
        .putExtra(EXTRA_RESUME_ACTIVE, true)
        .putExtra(
          EXTRA_LAUNCH_PORTRAIT,
          context.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT,
        )
        .addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or
            Intent.FLAG_ACTIVITY_SINGLE_TOP or
            Intent.FLAG_ACTIVITY_NO_ANIMATION
        )

    fun createSmoothTransitionBundle(context: Context): Bundle =
      ActivityOptions.makeCustomAnimation(context, 0, 0).toBundle()
  }
}

internal fun resolveInitialNormalOrientationPortrait(
  isAndroidHost: Boolean,
  profileWidth: Int,
  profileHeight: Int,
  hasLaunchPortraitExtra: Boolean,
  launchPortrait: Boolean,
  currentConfigPortrait: Boolean,
): Boolean {
  if (!isAndroidHost) {
    return profileHeight > profileWidth
  }
  return if (hasLaunchPortraitExtra) launchPortrait else currentConfigPortrait
}

private enum class ControlPanelPage(val title: String) {
  HOME("控制面板"),
  DISPLAY("显示与画质"),
  INPUT("键鼠与触控"),
  SECURITY("安全与隐私"),
  NETWORK("网络与线路"),
  MORE("更多设置"),
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RemoteSessionScreen(
  profile: ConnectionProfile,
  remoteWidth: Int,
  remoteHeight: Int,
  sessionState: RdpSessionState,
  stats: ConnectionStats,
  extendState: ExtendUiState,
  renderSurfaceResetEpoch: Int,
  pointerCaptured: Boolean,
  a11yEnabled: Boolean,
  a11yBypassed: Boolean,
  multiControlEnabled: Boolean,
  autoCaptureOnConnect: Boolean,
  isMuted: Boolean,
  isFloatingMode: Boolean,
  viewOnly: Boolean,
  isPortraitOrientation: Boolean,
  hasOverlayPermission: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  softKeyboardActive: Boolean,
  heldModifiers: SoftKeyboardHeldModifiers,
  accessoryKeyController: AccessoryKeyController,
  imeComposingText: String,
  customShortcuts: List<CustomShortcutItem>,
  caretState: CaretFocusState,
  cursorSuppressedByDirectTouch: Boolean = false,
  liveCursorProvider: () -> CursorVisualState,
  fallbackCursorYProvider: () -> Int,
  onSendMouseButton: (RdpMouseButton, Boolean) -> Unit,
  onSetExternalPrimaryButtonHeld: (Boolean) -> Unit,
  onDispatchExternalTouchpadFrame: (
    VirtualTouchpadController.TouchAction,
    Int,
    Long,
    List<VirtualTouchpadController.TouchPoint>,
  ) -> Unit,
  surfaceViewWindowOffsetProvider: () -> Pair<Float, Float>,
  onToggleSoftKeyboard: (Boolean) -> Unit,
  onRestoreSoftKeyboardFocus: () -> Unit,
  onUpdateCustomShortcuts: (List<CustomShortcutItem>) -> Unit,
  onEnsurePointerCapture: () -> Unit,
  onCreateSurfaceView: (Context) -> RdpSurfaceView,
  onReleaseSurfaceView: (RdpSurfaceView) -> Unit,
  onCreateCursorView: (Context) -> CursorOverlayView,
  onSetOverlayCaptureSuspended: (Boolean) -> Unit,
  onLocalTextInputFocusChanged: (Boolean) -> Unit,
  onRestoreCanvasFocus: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  onToggleMute: () -> Unit,
  onToggleViewOnly: () -> Unit,
  onToggleScreenOrientation: () -> Unit,
  onEnterFloatingWindow: () -> Unit,
  onReturnHomeWithFloating: () -> Unit,
  onReturnHomeAndDisconnectEnded: () -> Unit,
  fullscreenTransitionSnapshot: RemoteSessionCoordinator.TransitionSnapshot?,
  pausedSessionBackdrop: RemoteSessionCoordinator.TransitionSnapshot?,
  renderedTransitionSnapshotId: Long,
  onClearTransitionSnapshot: (Long) -> Unit,
  onSendWinKey: () -> Unit,
  onSendCtrlAltDel: () -> Unit,
  onSendAndroidNav: (Int) -> Unit = {},
  onToggleAndroidKeepUnlocked: (Boolean) -> Unit = {},
  onToggleAndroidDimScreen: (Boolean) -> Unit = {},
  onSyncClipboard: () -> Unit,
  onApplySettings: (ConnectionProfile, Boolean) -> Unit,
  onSwitchTransportMode: (TransportMode) -> Boolean,
  onReconnect: () -> Unit,
  onUpdateExtendState: (ExtendUiState, Boolean) -> Unit,
  onExtendSensitivityChanged: (Float) -> Unit,
  onExtendShowDesktop: () -> Unit,
  onExtendTaskView: () -> Unit,
  activeTunnelHandle: Long,
  onBeforeExternalActivity: () -> Unit,
  onDisconnect: () -> Unit,
) {
  val panelContext = LocalContext.current
  val panelPrefs = remember(panelContext) {
    panelContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }
  var panelAnchorXFraction by remember {
    mutableFloatStateOf(panelPrefs.getFloat("floating_control_btn_x_fraction", 1.0f).coerceIn(0f, 1f))
  }
  var panelAnchorYFraction by remember {
    mutableFloatStateOf(panelPrefs.getFloat("floating_control_btn_y_fraction", 0.38f).coerceIn(0f, 1f))
  }
  var toolbarExpanded by remember { mutableStateOf(false) }
  val panelRevealAnim = remember { Animatable(0f) }
  var panelClosingAnim by remember { mutableStateOf(false) }
  var panelExtendMode by remember { mutableStateOf(extendState.enabled) }
  val panelVisible = toolbarExpanded || panelRevealAnim.value > 0.005f
  var showFileTransferPage by remember { mutableStateOf(false) }
  var showShortcutEditor by remember { mutableStateOf(false) }
  var showPortForwardDialog by remember { mutableStateOf(false) }
  var editingPortForwardRule by remember { mutableStateOf<PortForwardRule?>(null) }
  var showAccessibilityGuide by remember { mutableStateOf(false) }
  var showOverlayPermissionGuide by remember { mutableStateOf(false) }
  var showTouchpadGestureGuide by remember { mutableStateOf(false) }
  var lastBackPressElapsedMs by remember { mutableLongStateOf(0L) }
  var backHintVisible by remember { mutableStateOf(false) }
  var backHintToken by remember { mutableIntStateOf(0) }
  LaunchedEffect(backHintToken) {
    if (backHintToken <= 0) return@LaunchedEffect
    delay(SESSION_BACK_CONFIRM_WINDOW_MS)
    backHintVisible = false
    lastBackPressElapsedMs = 0L
  }
  LaunchedEffect(a11yEnabled) {
    if (a11yEnabled) {
      showAccessibilityGuide = false
    }
  }
  LaunchedEffect(hasOverlayPermission) {
    if (hasOverlayPermission) {
      showOverlayPermissionGuide = false
    }
  }
  var panelPage by remember { mutableStateOf(ControlPanelPage.HOME) }
  var expandResPicker by remember { mutableStateOf(false) }
  var expandScalePicker by remember { mutableStateOf(false) }
  var expandProtocolConfig by remember { mutableStateOf(false) }
  var expandPortForward by remember { mutableStateOf(false) }
  var androidSideNavEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_side_nav_enabled", true))
  }
  var androidSideNavOnLeft by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_side_nav_on_left", false))
  }
  var androidSideNavCollapsed by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_side_nav_collapsed", false))
  }
  var androidEdgeGesturesEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_edge_gestures_enabled", true))
  }
  val androidKeepUnlocked by RemoteSessionCoordinator.androidKeepUnlocked.collectAsStateWithLifecycle()
  val androidDimScreen by RemoteSessionCoordinator.androidDimScreen.collectAsStateWithLifecycle()
  var networkInlineNotice by remember { mutableStateOf<String?>(null) }
  var showStatsHud by remember { mutableStateOf(true) }
  var wasToolbarExpanded by remember { mutableStateOf(false) }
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

  var wasFileTransferPageOpen by remember { mutableStateOf(false) }
  LaunchedEffect(toolbarExpanded, showFileTransferPage) {
    val overlaySuspended = toolbarExpanded || showFileTransferPage
    onSetOverlayCaptureSuspended(overlaySuspended)
    if ((wasToolbarExpanded && !toolbarExpanded) || (wasFileTransferPageOpen && !showFileTransferPage)) {
      focusManager.clearFocus(force = true)
      onRestoreCanvasFocus()
    }
    wasToolbarExpanded = toolbarExpanded
    wasFileTransferPageOpen = showFileTransferPage
  }
  LaunchedEffect(isFloatingMode) {
    if (isFloatingMode) {
      delay(160L)
      panelRevealAnim.snapTo(0f)
      panelClosingAnim = false
      toolbarExpanded = false
      backHintVisible = false
      lastBackPressElapsedMs = 0L
    }
  }
  LaunchedEffect(toolbarExpanded) {
    if (toolbarExpanded) {
      backHintVisible = false
      lastBackPressElapsedMs = 0L
      panelClosingAnim = false
      panelExtendMode = extendState.enabled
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
        animationSpec = tween(
          durationMillis = 185,
          easing = FastOutSlowInEasing,
        ),
      )
      panelClosingAnim = false
    }
  }
  LaunchedEffect(panelVisible) {
    if (!panelVisible) {
      panelPage = ControlPanelPage.HOME
      expandResPicker = false
      expandScalePicker = false
      expandProtocolConfig = false
      networkInlineNotice = null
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
    mutableStateOf(
      if (profile.isStreamOnlyHost) SessionProtocol.DIRECT_STREAM else profile.sessionProtocol,
    )
  }
  var pendingUsername by remember(profile.username) {
    mutableStateOf(profile.username)
  }
  var pendingDomain by remember(profile.domain) {
    mutableStateOf(profile.domain)
  }
  var pendingPassword by remember(profile.password) {
    mutableStateOf(profile.password)
  }
  var pendingAutoUnlockWindows by remember(profile.autoUnlockWindows) {
    mutableStateOf(profile.autoUnlockWindows)
  }
  var pendingUnlockPassword by remember(profile.unlockPassword) {
    mutableStateOf(profile.unlockPassword)
  }
  var pendingWidth by remember(profile.width) {
    mutableIntStateOf(profile.width)
  }
  var pendingHeight by remember(profile.height) {
    mutableIntStateOf(profile.height)
  }
  var pendingAndroidResMode by remember(profile.androidResolutionMode) {
    mutableStateOf(AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode))
  }
  var pendingFps by remember(profile.streamFps) {
    mutableIntStateOf(profile.streamFps)
  }
  var pendingScalePercent by remember(profile.id, profile.scalePercent, profile.streamScalePercent, profile.sessionProtocol) {
    mutableIntStateOf(profile.resolvedUnifiedScale())
  }
  var pendingBitrateMbps by remember(profile.targetBitrateMbps) {
    mutableIntStateOf(profile.targetBitrateMbps)
  }
  var pendingCodecMode by remember(profile.codecMode) {
    mutableStateOf(profile.codecMode)
  }
  var pendingTransportMode by remember(profile.sessionProtocol, profile.transportMode) {
    mutableStateOf(
      if (profile.sessionProtocol == SessionProtocol.DIRECT_STREAM && profile.transportMode == TransportMode.DIRECT_TCP) {
        TransportMode.P2P_FIRST
      } else {
        profile.transportMode
      }
    )
  }
  var pendingAutoSwitchRelay by remember(profile.autoSwitchRelay) {
    mutableStateOf(profile.autoSwitchRelay)
  }
  var pendingAggressivePunch by remember(profile.aggressivePunch) {
    mutableStateOf(profile.aggressivePunch)
  }
  val sessionContext = LocalContext.current
  val sessionRelayPool = remember(profile.id) {
    ProfileRepository(sessionContext).loadRelayPoolState().entries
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
      }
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
      }
    )
  }
  var pendingPortText by remember(profile.port) {
    mutableStateOf(profile.port.toString())
  }
  var pendingVirtualDisplay by remember(profile.useVirtualDisplay) {
    mutableStateOf(profile.useVirtualDisplay)
  }
  var pendingPrivacyScreen by remember(profile.privacyScreen) {
    mutableStateOf(profile.privacyScreen)
  }
  var pendingRedirectAudio by remember(profile.redirectAudio) {
    mutableStateOf(profile.redirectAudio)
  }
  var pendingBlockHostInput by remember(profile.blockHostInput) {
    mutableStateOf(profile.blockHostInput)
  }
  var pendingLockOnDisconnect by remember(profile.lockOnDisconnect) {
    mutableStateOf(profile.lockOnDisconnect)
  }
  var pendingTouchInputMode by remember(profile.touchInputMode) {
    mutableStateOf(profile.touchInputMode)
  }
  var pendingMouseSensitivity by remember(profile.mouseSensitivity) {
    mutableStateOf(profile.mouseSensitivity.coerceIn(0.2f, 2.5f))
  }
  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  val context = LocalContext.current
  val resolutionPresets = remember(context, isPortraitOrientation) {
    DeviceDisplayResolver.buildResolutionPresets(context, portrait = isPortraitOrientation)
  }
  LaunchedEffect(isPortraitOrientation) {
    if (profile.isAndroidHost) return@LaunchedEffect
    val (orientedW, orientedH) = DeviceDisplayResolver.orientedDimensions(
      width = pendingWidth,
      height = pendingHeight,
      portrait = isPortraitOrientation,
    )
    if (orientedW != pendingWidth || orientedH != pendingHeight) {
      pendingWidth = orientedW
      pendingHeight = orientedH
    }
  }
  val isConnected = sessionState is RdpSessionState.Connected
  var elapsedSeconds by remember { mutableLongStateOf(0L) }
  var networkLabel by remember { mutableStateOf(resolveActiveNetworkLabel(context)) }

  LaunchedEffect(isConnected) {
    if (!isConnected) {
      elapsedSeconds = 0L
      return@LaunchedEffect
    }
    elapsedSeconds = 0L
    while (true) {
      networkLabel = resolveActiveNetworkLabel(context)
      delay(1000L)
      elapsedSeconds += 1L
    }
  }

  LaunchedEffect(isConnected, autoCaptureOnConnect) {
    if (autoCaptureOnConnect && isConnected && !showFileTransferPage && !toolbarExpanded) {
      onEnsurePointerCapture()
    }
  }

  CompositionLocalProvider(LocalTextInputFocusObserver provides textInputFocusObserver) {
    Box(modifier = Modifier.fillMaxSize().background(Color.Black)) {
    val imeDensity = LocalDensity.current
    val imeBottomPx = WindowInsets.ime.getBottom(imeDensity).toFloat()
    val imeTargetBottomPx = WindowInsets.imeAnimationTarget.getBottom(imeDensity).toFloat()
    val imeSourceBottomPx = WindowInsets.imeAnimationSource.getBottom(imeDensity).toFloat()
    val imeVisible = imeBottomPx > 0f
    val isSessionEndedOrError = sessionState is RdpSessionState.Disconnected || sessionState is RdpSessionState.Error

    BackHandler(enabled = !showFileTransferPage) {
      val now = SystemClock.elapsedRealtime()
      when (
        resolveRemoteSessionBackDecision(
          toolbarExpanded = toolbarExpanded,
          keyboardOrImeVisible = softKeyboardActive || imeVisible,
          nowElapsedMs = now,
          lastBackPressElapsedMs = lastBackPressElapsedMs,
          hasConfirmWindowOpen = backHintVisible,
          isSessionEndedOrError = isSessionEndedOrError,
        )
      ) {
        RemoteSessionBackDecision.CLOSE_TOOLBAR -> {
          toolbarExpanded = false
        }
        RemoteSessionBackDecision.HIDE_KEYBOARD -> {
          onToggleSoftKeyboard(false)
        }
        RemoteSessionBackDecision.SHOW_BACK_TO_HOME_HINT -> {
          lastBackPressElapsedMs = now
          backHintVisible = true
          backHintToken += 1
        }
        RemoteSessionBackDecision.ENTER_FLOATING_AND_GO_HOME -> {
          backHintVisible = false
          lastBackPressElapsedMs = 0L
          onReturnHomeWithFloating()
        }
        RemoteSessionBackDecision.DISCONNECT_ENDED_SESSION_AND_GO_HOME -> {
          backHintVisible = false
          lastBackPressElapsedMs = 0L
          onReturnHomeAndDisconnectEnded()
        }
      }
    }

    var rememberedPcBarHeightPx by remember { mutableIntStateOf(0) }
    var lastOpenImeHeightPx by remember { mutableFloatStateOf(0f) }
    var prevImeBottomPx by remember { mutableFloatStateOf(0f) }
    var hasSettledOpen by remember { mutableStateOf(false) }
    var hasStartedOpenPan by remember { mutableStateOf(false) }
    var hadOsAnimatedIme by remember { mutableStateOf(false) }
    var wasImeVisible by remember { mutableStateOf(false) }
    var wasCaretValid by remember { mutableStateOf(false) }
    var trackedAutoPanPx by remember { mutableFloatStateOf(0f) }
    var manualPanDeltaPx by remember { mutableFloatStateOf(0f) }
    var maxPanPx by remember { mutableFloatStateOf(0f) }
    var currentAutoPanPx by remember { mutableFloatStateOf(0f) }
    var currentTargetPanPx by remember { mutableFloatStateOf(0f) }
    var lastOpenRestingPanPx by remember { mutableFloatStateOf(0f) }
    val panAnimatable = remember { Animatable(0f) }

    val imePhase = ImeViewportPanCalculator.resolveImeInsetsPhase(
      imeBottomPx = imeBottomPx,
      imeTargetBottomPx = imeTargetBottomPx,
      imeSourceBottomPx = imeSourceBottomPx,
      rememberedOpenImeHeightPx = lastOpenImeHeightPx,
      prevImeBottomPx = prevImeBottomPx,
    )
    val imeEngaged = imeVisible || imePhase.isOpening
    var standaloneAccessoryFallbackVisible by remember { mutableStateOf(false) }
    LaunchedEffect(softKeyboardActive, imeVisible, imePhase.isOpening, imePhase.isClosing) {
      if (!softKeyboardActive || imeVisible || imePhase.isOpening || imePhase.isClosing) {
        standaloneAccessoryFallbackVisible = false
      } else {
        delay(320L)
        if (softKeyboardActive && !imeVisible && !imePhase.isOpening && !imePhase.isClosing) {
          standaloneAccessoryFallbackVisible = true
        }
      }
    }
    val accessoryBarRevealFraction = resolveFloatingAccessoryBarRevealFraction(
      imeVisible = imeVisible,
      imeProgress = imePhase.progress,
      isImeOpening = imePhase.isOpening,
      isImeClosing = imePhase.isClosing,
      standaloneAccessoryFallbackVisible = standaloneAccessoryFallbackVisible,
    )
    val defaultPcBarHeightPx = with(imeDensity) { 40.dp.roundToPx() }
    val effectivePcBarHeightPx = if (toolbarExpanded || viewOnly) {
      0f
    } else {
      rememberedPcBarHeightPx.takeIf { it > 0 }?.toFloat() ?: defaultPcBarHeightPx.toFloat()
    }

    BoxWithConstraints(
      modifier = Modifier.fillMaxSize(),
      contentAlignment = Alignment.Center,
    ) {
      val containerW = maxWidth.value.coerceAtLeast(1f)
      val containerH = maxHeight.value.coerceAtLeast(1f)
      val viewAspect = containerW / containerH
      val desktopAspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
      val sidePillarWidthDp = if (desktopAspect < viewAspect) {
        ((containerW - containerH * desktopAspect) * 0.5f).coerceAtLeast(0f)
      } else {
        0f
      }
      val fittedModifier = if (desktopAspect >= viewAspect) {
        Modifier.fillMaxWidth().aspectRatio(desktopAspect)
      } else {
        Modifier.fillMaxHeight().aspectRatio(desktopAspect)
      }

      val cwPx = with(imeDensity) { maxWidth.toPx() }
      val chPx = with(imeDensity) { maxHeight.toPx() }
      val topSafePx = with(imeDensity) { 12.dp.toPx() }
      val clearancePx = with(imeDensity) { 64.dp.toPx() }
      val desktopRect = ImeViewportPanCalculator.computeDesktopViewportRect(
        containerWidthPx = cwPx,
        containerHeightPx = chPx,
        desktopWidth = remoteWidth,
        desktopHeight = remoteHeight,
      )
      val computedMaxPanPx = if (imePhase.isOpening || imePhase.isClosing) {
        ImeViewportPanCalculator.computeMaxPanPx(
          containerHeightPx = chPx,
          desktopRectTopPx = desktopRect.topPx,
          desktopRectHeightPx = desktopRect.heightPx,
          imeBottomPx = imePhase.fullImeHeightPx,
          pcBarHeightPx = effectivePcBarHeightPx,
          topSafePx = topSafePx,
        )
      } else {
        0f
      }
      val cursorSnapshot = if (imeEngaged) liveCursorProvider() else null
      val activeCursor = cursorSnapshot?.takeIf { it.x > 0 || it.y > 0 }
      val autoPanPx = if (imePhase.isOpening) {
        val anchor = ImeViewportPanCalculator.resolveFocusAnchor(
          caretValid = caretState.valid,
          caretY = caretState.y,
          caretDesktopHeight = caretState.desktopHeight,
          cursorY = activeCursor?.y ?: fallbackCursorYProvider(),
          cursorDesktopHeight = activeCursor?.desktopHeight ?: 0,
          fallbackCursorY = fallbackCursorYProvider(),
          remoteHeight = remoteHeight,
        )
        val allowHysteresis = hasSettledOpen && !imePhase.isAnimating
        ImeViewportPanCalculator.computeTargetPanPx(
          containerHeightPx = chPx,
          desktopRectTopPx = desktopRect.topPx,
          desktopRectHeightPx = desktopRect.heightPx,
          cursorY = anchor.y,
          desktopHeight = anchor.desktopHeight,
          imeBottomPx = imePhase.fullImeHeightPx,
          pcBarHeightPx = effectivePcBarHeightPx,
          currentPanPx = trackedAutoPanPx,
          clearancePx = clearancePx,
          topSafePx = topSafePx,
          forceRecenter = !allowHysteresis || (!wasCaretValid && caretState.valid),
        )
      } else if (imePhase.isClosing) {
        currentAutoPanPx.coerceIn(0f, computedMaxPanPx)
      } else {
        0f
      }
      val desiredRestingPanPx = when {
        imePhase.isOpening -> (autoPanPx + manualPanDeltaPx).coerceIn(0f, computedMaxPanPx)
        imePhase.isClosing -> lastOpenRestingPanPx.coerceAtLeast(0f)
        else -> 0f
      }

      LaunchedEffect(
        imeVisible,
        imeBottomPx,
        imePhase.isOpening,
        imePhase.isClosing,
        imePhase.isAnimating,
        imePhase.fullImeHeightPx,
        autoPanPx,
        desiredRestingPanPx,
        computedMaxPanPx,
        caretState.valid,
      ) {
        prevImeBottomPx = imeBottomPx
        if (imePhase.isOpening && imePhase.fullImeHeightPx > 0f) {
          lastOpenImeHeightPx = imePhase.fullImeHeightPx
          lastOpenRestingPanPx = desiredRestingPanPx
          if (imePhase.isAnimating) {
            hadOsAnimatedIme = true
          } else {
            hasSettledOpen = true
          }
        } else if (imePhase.isClosing) {
          hadOsAnimatedIme = true
          hasSettledOpen = false
        }
        trackedAutoPanPx = autoPanPx
        maxPanPx = computedMaxPanPx
        currentAutoPanPx = autoPanPx
        currentTargetPanPx = desiredRestingPanPx
        wasCaretValid = imeEngaged && caretState.valid

        if (wasImeVisible && !imeVisible && !imePhase.isOpening && !showShortcutEditor && !showPortForwardDialog && !showFileTransferPage) {
          if (softKeyboardActive) {
            onToggleSoftKeyboard(false)
          }
          trackedAutoPanPx = 0f
          manualPanDeltaPx = 0f
          maxPanPx = 0f
          currentAutoPanPx = 0f
          currentTargetPanPx = 0f
          lastOpenImeHeightPx = 0f
          lastOpenRestingPanPx = 0f
          wasCaretValid = false
          hasSettledOpen = false
        } else if (!imeVisible && !imePhase.isOpening && !imePhase.isClosing) {
          lastOpenImeHeightPx = 0f
          lastOpenRestingPanPx = 0f
          wasCaretValid = false
          hasSettledOpen = false
        }
        wasImeVisible = imeVisible
      }

      LaunchedEffect(imeVisible, caretState, desiredRestingPanPx, computedMaxPanPx) {
        if (imeVisible) {
          Log.i(
            "LdqCaret",
            "pan target=$desiredRestingPanPx auto=$autoPanPx manual=$manualPanDeltaPx max=$computedMaxPanPx " +
              "ime=$imeBottomPx/${imePhase.fullImeHeightPx} prog=${imePhase.progress} anim=${imePhase.isAnimating} " +
              "bar=$effectivePcBarHeightPx caret=(${caretState.valid},${caretState.y}/${caretState.desktopHeight}) " +
              "cursor=(${cursorSnapshot?.visible},${cursorSnapshot?.y}/${cursorSnapshot?.desktopHeight}) " +
              "fallbackY=${fallbackCursorYProvider()}",
          )
        }
      }

      LaunchedEffect(
        imePhase.isOpening,
        imePhase.isClosing,
        imePhase.isAnimating,
        desiredRestingPanPx,
      ) {
        when {
          imePhase.isOpening -> {
            if (!hasStartedOpenPan) {
              hasStartedOpenPan = true
              if (imePhase.isAnimating) {
                panAnimatable.snapTo(desiredRestingPanPx)
              } else {
                panAnimatable.animateTo(
                  targetValue = desiredRestingPanPx,
                  animationSpec = tween(durationMillis = 160),
                )
              }
            } else if (kotlin.math.abs(panAnimatable.targetValue - desiredRestingPanPx) > 0.5f) {
              panAnimatable.animateTo(
                targetValue = desiredRestingPanPx,
                animationSpec = tween(durationMillis = 150),
              )
            }
          }
          imePhase.isClosing -> {
            hasStartedOpenPan = true
          }
          else -> {
            val animatedClose = hadOsAnimatedIme
            hasStartedOpenPan = false
            if (animatedClose) {
              panAnimatable.snapTo(0f)
              hadOsAnimatedIme = false
            } else if (panAnimatable.value > 0.5f || panAnimatable.targetValue > 0.5f) {
              panAnimatable.animateTo(
                targetValue = 0f,
                animationSpec = tween(durationMillis = 160),
              )
            }
          }
        }
      }

      val snapBaseOnFirstFrame = imePhase.isOpening && imePhase.isAnimating && !hasStartedOpenPan
      val effectiveImeProgress = when {
        imeVisible || imePhase.isOpening -> imePhase.progress
        hadOsAnimatedIme -> 0f
        else -> 1f
      }
      val transitionCoverAlpha = remember(fullscreenTransitionSnapshot?.id) { Animatable(1f) }
      LaunchedEffect(fullscreenTransitionSnapshot?.id, renderedTransitionSnapshotId, isSessionEndedOrError) {
        val snap = fullscreenTransitionSnapshot ?: return@LaunchedEffect
        if (renderedTransitionSnapshotId == snap.id || isSessionEndedOrError) {
          transitionCoverAlpha.animateTo(
            targetValue = 0f,
            animationSpec = tween(durationMillis = 45),
          )
          onClearTransitionSnapshot(snap.id)
        }
      }
      LaunchedEffect(fullscreenTransitionSnapshot?.id) {
        val snap = fullscreenTransitionSnapshot ?: return@LaunchedEffect
        delay(800L)
        if (RemoteSessionCoordinator.fullscreenTransitionSnapshot.value?.id == snap.id) {
          transitionCoverAlpha.animateTo(
            targetValue = 0f,
            animationSpec = tween(durationMillis = 60),
          )
          onClearTransitionSnapshot(snap.id)
        }
      }

      Box(
        modifier = fittedModifier.graphicsLayer {
          val liveBasePan = if (snapBaseOnFirstFrame) desiredRestingPanPx else panAnimatable.value
          translationY = -(liveBasePan * effectiveImeProgress).coerceAtLeast(0f)
        },
      ) {
        key(profile.sessionProtocol, renderSurfaceResetEpoch) {
          AndroidView(
            factory = onCreateSurfaceView,
            update = { view ->
              view.setPointerCaptureEnabled(profile.usePointerCapture && !extendState.enabled && !profile.isAndroidHost)
              view.setViewOnlyMode(viewOnly)
              view.setMacOsHost(profile.isMacOsHost)
              if (extendState.enabled) {
                view.setTabletMultiTouchMode(extendState.touchTab == 0 && extendState.tabletMultiTouch && !extendState.virtualMouse)
                view.setAndroidEdgeGesturesEnabled(false)
                view.updateTouchConfig(
                  if (extendState.touchTab == 0 && !extendState.virtualMouse) TouchInputMode.DIRECT_TOUCH
                  else TouchInputMode.FULLSCREEN_TOUCHPAD,
                  profile.naturalScroll,
                )
              } else {
                view.setTabletMultiTouchMode(profile.isAndroidHost && profile.touchInputMode == TouchInputMode.DIRECT_TOUCH)
                view.setAndroidEdgeGesturesEnabled(
                  profile.isAndroidHost &&
                    profile.touchInputMode == TouchInputMode.DIRECT_TOUCH &&
                    androidEdgeGesturesEnabled,
                )
                view.updateTouchConfig(profile.touchInputMode, profile.naturalScroll)
              }
            },
            onRelease = onReleaseSurfaceView,
            modifier = Modifier.fillMaxSize(),
          )
        }
        AndroidView(
          factory = onCreateCursorView,
          update = { overlay ->
            overlay.setSuppressedByDirectTouch(cursorSuppressedByDirectTouch)
            overlay.setRemoteScalePercent(
              if (extendState.enabled) extendState.scalePercent else profile.resolvedUnifiedScale(),
            )
          },
          modifier = Modifier.fillMaxSize(),
        )
        val activeTransitionSnap = fullscreenTransitionSnapshot?.takeIf { !it.bitmap.isRecycled }
        val activeBackdropSnap = if (isFloatingMode) pausedSessionBackdrop?.takeIf { !it.bitmap.isRecycled } else null
        val activeCoverSnap = activeTransitionSnap ?: activeBackdropSnap
        if (activeCoverSnap != null) {
          val coverImageBitmap = remember(activeCoverSnap.id) { activeCoverSnap.bitmap.asImageBitmap() }
          Image(
            bitmap = coverImageBitmap,
            contentDescription = null,
            contentScale = ContentScale.FillBounds,
            filterQuality = FilterQuality.High,
            modifier = Modifier
              .fillMaxSize()
              .graphicsLayer {
                alpha = if (activeTransitionSnap != null) transitionCoverAlpha.value else 1f
              },
          )
        }
      }

      if (
        profile.isAndroidHost &&
        androidSideNavEnabled &&
        isConnected &&
        !toolbarExpanded &&
        !showFileTransferPage &&
        !isFloatingMode &&
        !extendState.enabled &&
        !viewOnly &&
        !softKeyboardActive &&
        !imeEngaged &&
        sidePillarWidthDp >= 64f
      ) {
        AndroidQuickNavBar(
          modifier = Modifier
            .align(if (androidSideNavOnLeft) Alignment.CenterStart else Alignment.CenterEnd)
            .windowInsetsPadding(WindowInsets.displayCutout.only(WindowInsetsSides.Horizontal))
            .padding(horizontal = 8.dp)
            .registerBlockingOverlay(overlayRegistry, "android_quick_nav"),
          collapsed = androidSideNavCollapsed,
          onLeftSide = androidSideNavOnLeft,
          onSendNav = onSendAndroidNav,
          onToggleSide = {
            val nextLeft = !androidSideNavOnLeft
            androidSideNavOnLeft = nextLeft
            panelPrefs.edit().putBoolean("android_host_side_nav_on_left", nextLeft).apply()
          },
          onToggleCollapsed = {
            val nextCollapsed = !androidSideNavCollapsed
            androidSideNavCollapsed = nextCollapsed
            panelPrefs.edit().putBoolean("android_host_side_nav_collapsed", nextCollapsed).apply()
          },
        )
      }
    }

    var connectWaitSeconds by remember { mutableIntStateOf(0) }
    val isConnectingState = sessionState is RdpSessionState.Connecting
    val isReconnectingState = (sessionState as? RdpSessionState.Connecting)?.isReconnecting == true
    LaunchedEffect(isConnectingState, isReconnectingState) {
      connectWaitSeconds = 0
      if (!isConnectingState) return@LaunchedEffect
      while (true) {
        delay(1000L)
        connectWaitSeconds += 1
      }
    }

    val canSwitchRelay =
      profile.transportMode == TransportMode.P2P_FIRST && !stats.isRelayActive(profile)

    when (sessionState) {
      is RdpSessionState.Connecting -> {
        val connectingTitle = if (sessionState.isReconnecting) {
          "连接中断，正在重连"
        } else if (sessionState.hostLabel.isNotBlank()) {
          "正在连接 ${sessionState.hostLabel}"
        } else {
          "正在连接主机"
        }
        SessionStatusModalCard(
          modifier = Modifier.align(Alignment.Center),
          overlayKey = "connecting_card",
          overlayRegistry = overlayRegistry,
          badgeText = if (sessionState.isReconnecting) "自动重连中" else "连接中",
          accentColor = if (sessionState.isReconnecting) StatusWarning else AccentWhite,
          title = connectingTitle,
          subtitle = sessionState.detail.ifBlank {
            if (sessionState.isReconnecting) "网络波动，正在尝试恢复" else "正在建立安全连接"
          },
          waitSeconds = connectWaitSeconds,
          dismissLabel = if (sessionState.isReconnecting) "退出" else "取消",
          dismissDanger = sessionState.isReconnecting,
          onDismiss = onDisconnect,
          secondaryLabel = if (canSwitchRelay) "切换中继" else null,
          onSecondary = if (canSwitchRelay) {
            {
              onSwitchTransportMode(TransportMode.RELAY_ONLY)
              Unit
            }
          } else {
            null
          },
          primaryLabel = "立即重试",
          onPrimary = onReconnect,
        )
      }

      is RdpSessionState.HostUpdating -> {
        SessionStatusModalCard(
          modifier = Modifier.align(Alignment.Center),
          overlayKey = "host_updating_card",
          overlayRegistry = overlayRegistry,
          badgeText = "更新维护中",
          accentColor = StatusWarning,
          title = "被控端更新中",
          subtitle = sessionState.detail.ifBlank { "更新完成后将自动重连" },
          waitSeconds = sessionState.waitSeconds,
          dismissLabel = "退出",
          dismissDanger = true,
          onDismiss = onDisconnect,
          primaryLabel = "立即重试",
          onPrimary = onReconnect,
        )
      }

      is RdpSessionState.Error,
      is RdpSessionState.Disconnected -> {
        val isError = sessionState is RdpSessionState.Error
        val discState = sessionState as? RdpSessionState.Disconnected
        val isTakeoverOrKick = discState?.isTakeoverOrKick == true
        val message = if (sessionState is RdpSessionState.Error) {
          sessionState.message
        } else {
          discState?.reason ?: "会话已断开"
        }
        val badgeText = when {
          isError -> "连接失败"
          isTakeoverOrKick -> when (discState.endKind) {
            "taken_over" -> "已被接管"
            "consent_rejected" -> "未获授权"
            "consent_timeout" -> "请求超时"
            "host_locked" -> "设备锁屏"
            "control_denied" -> "未允许控制"
            else -> "已被断开"
          }
          else -> "连接已断开"
        }
        val cardTitle = when {
          isError -> "无法连接主机"
          isTakeoverOrKick -> when (discState.endKind) {
            "taken_over" -> "当前远控已被接管"
            "consent_rejected" -> "未开启屏幕共享"
            "consent_timeout" -> "等待确认超时"
            "host_locked" -> "被控端已锁屏"
            "control_denied" -> "对方未允许控制"
            else -> "远控连接已断开"
          }
          else -> "会话已断开"
        }
        SessionStatusModalCard(
          modifier = Modifier.align(Alignment.Center),
          overlayKey = "status_card",
          overlayRegistry = overlayRegistry,
          badgeText = badgeText,
          accentColor = if (isError || isTakeoverOrKick) StatusDanger else StatusWarning,
          title = cardTitle,
          subtitle = message,
          waitSeconds = null,
          dismissLabel = if (isTakeoverOrKick) "退出会话" else "退出",
          dismissDanger = true,
          onDismiss = onDisconnect,
          secondaryLabel = if (isError && canSwitchRelay) "切换中继" else null,
          onSecondary = if (isError && canSwitchRelay) {
            {
              onSwitchTransportMode(TransportMode.RELAY_ONLY)
              Unit
            }
          } else {
            null
          },
          primaryLabel = when {
            isTakeoverOrKick && discState?.endKind == "control_denied" -> null
            isTakeoverOrKick -> "重新接管"
            else -> "重新连接"
          },
          onPrimary = onReconnect,
        )
      }

      RdpSessionState.Idle,
      is RdpSessionState.Connected -> Unit
    }

    if (showStatsHud && sessionState is RdpSessionState.Connected) {
      TransparentNetworkHud(
        modifier = Modifier
          .align(Alignment.TopStart)
          .padding(start = 8.dp, top = 6.dp),
        profile = profile,
        elapsedSeconds = elapsedSeconds,
        stats = stats,
        width = sessionState.width,
        height = sessionState.height,
        networkLabel = networkLabel,
      )
    }

    val rawShowReleasedPointerPrompt = !isFloatingMode && shouldShowReleasedPointerPrompt(
      isConnected = isConnected,
      isExtendMode = extendState.enabled,
      hasPhysicalMouse = hasPhysicalMouse,
      usePointerCapture = profile.usePointerCapture && !profile.isAndroidHost,
      pointerCaptured = pointerCaptured,
      toolbarExpanded = toolbarExpanded || showFileTransferPage,
      softKeyboardActive = softKeyboardActive,
      viewOnly = viewOnly,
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

    if (showReleasedPointerPrompt) {
      Surface(
        modifier = Modifier
          .align(Alignment.TopCenter)
          .safeDrawingPadding()
          .padding(top = 10.dp)
          .registerBlockingOverlay(overlayRegistry, "released_pointer_pill")
          .clickable { onEnsurePointerCapture() },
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

    if (
      isConnected &&
      !toolbarExpanded &&
      !showFileTransferPage &&
      !viewOnly &&
      !extendState.enabled &&
      profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD &&
      profile.showTouchpadMouseButtons &&
      !softKeyboardActive &&
      !imeEngaged
    ) {
      TouchpadMouseButtonsOverlay(
        overlayRegistry = overlayRegistry,
        onSendMouseButton = onSendMouseButton,
        onSetExternalPrimaryButtonHeld = onSetExternalPrimaryButtonHeld,
        onDispatchExternalTouchpadFrame = onDispatchExternalTouchpadFrame,
        surfaceViewWindowOffsetProvider = surfaceViewWindowOffsetProvider,
      )
    }

    if (!isFloatingMode && !toolbarExpanded && !showFileTransferPage) {
      val reservedAccessoryBarHeightPx = if ((softKeyboardActive || imeEngaged || imePhase.isClosing) && !viewOnly) {
        rememberedPcBarHeightPx.takeIf { it > 0 } ?: defaultPcBarHeightPx
      } else {
        0
      }
      DraggableSessionFloatingButtons(
        isConnected = isConnected,
        keyboardActive = softKeyboardActive || imeVisible,
        viewOnly = viewOnly,
        accessoryBarHeightPx = reservedAccessoryBarHeightPx,
        accessoryRevealFraction = accessoryBarRevealFraction,
        overlayRegistry = overlayRegistry,
        onOpenPanel = { xf, yf ->
          panelAnchorXFraction = xf
          panelAnchorYFraction = yf
          toolbarExpanded = true
        },
        onToggleKeyboard = { onToggleSoftKeyboard(!(softKeyboardActive || imeVisible)) },
      )
    }

    if (!panelVisible) {
      // Panel hidden and dock animation complete.
    } else if (panelExtendMode) {
      ExtendControlPanelOverlay(
        state = extendState,
        isConnected = isConnected,
        stats = stats,
        keyboardActive = softKeyboardActive || imeVisible,
        showStatsHud = showStatsHud,
        mouseSensitivity = profile.mouseSensitivity,
        anchorXFraction = panelAnchorXFraction,
        anchorYFraction = panelAnchorYFraction,
        revealProgress = panelRevealAnim.value,
        isClosing = panelClosingAnim,
        isInteractive = toolbarExpanded,
        overlayRegistry = overlayRegistry,
        onDismiss = { toolbarExpanded = false },
        onUpdateState = onUpdateExtendState,
        onSensitivityChanged = onExtendSensitivityChanged,
        onToggleStatsHud = { showStatsHud = it },
        onOpenKeyboard = {
          val next = !(softKeyboardActive || imeVisible)
          onToggleSoftKeyboard(next)
        },
        onShowDesktop = onExtendShowDesktop,
        onTaskView = onExtendTaskView,
        onSyncClipboard = onSyncClipboard,
        onDisconnect = onDisconnect,
      )
    } else {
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
          (effectivePendingTransport != TransportMode.DIRECT_TCP &&
            cleanServer != profile.tunnelServer) ||
          (effectivePendingTransport == TransportMode.DIRECT_TCP &&
            (cleanHost != profile.host || parsedPendingPort != profile.port))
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
          hasLiveStreamResolutionMismatch(
            sessionState = sessionState,
            targetWidth = pendingWidth,
            targetHeight = pendingHeight,
          )
      val hasPendingChanges = needReconnect ||
        liveResolutionMismatch ||
        pendingAutoSwitchRelay != profile.autoSwitchRelay ||
        pendingAggressivePunch != profile.aggressivePunch ||
        pendingFps != profile.streamFps ||
        pendingBitrateMbps != profile.targetBitrateMbps ||
        (profile.isAndroidHost && pendingAndroidResMode != AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode)) ||
        pendingWidth != profile.width ||
        pendingHeight != profile.height ||
        scaleChanged ||
        pendingVirtualDisplay != profile.useVirtualDisplay ||
        pendingPrivacyScreen != profile.privacyScreen ||
        pendingRedirectAudio != profile.redirectAudio ||
        pendingBlockHostInput != profile.blockHostInput ||
        pendingAutoUnlockWindows != profile.autoUnlockWindows ||
        pendingUnlockPassword != profile.unlockPassword ||
        pendingLockOnDisconnect != profile.lockOnDisconnect ||
        pendingTouchInputMode != profile.touchInputMode ||
        abs(pendingMouseSensitivity - profile.mouseSensitivity.coerceIn(0.2f, 2.5f)) >= 0.05f ||
        pendingCodecMode != profile.codecMode
      val panelSurfaceColor = if (LocalLdqPalette.current.isLight) Color(0xF7FFFFFF) else Color(0xF5111116)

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
        Surface(
          modifier = Modifier
            .width(panelWidth)
            .heightIn(max = panelMaxHeight)
            .pointerInput(toolbarExpanded) {
              if (toolbarExpanded) {
                detectTapGestures {
                  focusManager.clearFocus(force = true)
                }
              }
            }
            .then(
              if (toolbarExpanded) {
                Modifier.registerBlockingOverlay(overlayRegistry, "control_panel")
              } else {
                Modifier
              },
            ),
          shape = RoundedCornerShape(18.dp),
          color = panelSurfaceColor,
          border = BorderStroke(1.dp, BorderStrong.copy(alpha = 0.72f)),
          shadowElevation = 16.dp,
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
                      panelPage = ControlPanelPage.HOME
                      expandResPicker = false
                      expandScalePicker = false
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
                    text = panelPage.title,
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold,
                    color = TextPrimary,
                    maxLines = 1,
                  )
                }
              }
              TextButton(
                onClick = { toolbarExpanded = false },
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
                    PanelQuickTileRow(tileCount = 6) { tileModifier ->
                      PanelQuickTile(
                        label = "退出远控",
                        glyph = MinimalGlyph.POWER,
                        danger = true,
                        onClick = {
                          toolbarExpanded = false
                          onDisconnect()
                        },
                        modifier = tileModifier,
                      )
                      PanelQuickTile(
                        label = if (isMuted) "已静音" else "声音开启",
                        glyph = if (isMuted) MinimalGlyph.VOLUME_OFF else MinimalGlyph.VOLUME_ON,
                        active = !isMuted,
                        onClick = onToggleMute,
                        modifier = tileModifier,
                      )
                      PanelQuickTile(
                        label = "仅观看",
                        glyph = MinimalGlyph.EYE,
                        active = viewOnly,
                        onClick = onToggleViewOnly,
                        modifier = tileModifier,
                      )
                      PanelQuickTile(
                        label = if (softKeyboardActive || imeVisible) "收起键盘" else "屏幕键盘",
                        glyph = MinimalGlyph.KEYBOARD,
                        active = softKeyboardActive || imeVisible,
                        enabled = !viewOnly,
                        onClick = {
                          val next = !(softKeyboardActive || imeVisible)
                          toolbarExpanded = false
                          onToggleSoftKeyboard(next)
                        },
                        modifier = tileModifier,
                      )
                      PanelQuickTile(
                        label = if (hasOverlayPermission) "悬浮小窗" else "开启小窗",
                        glyph = MinimalGlyph.FLOATING_WINDOW,
                        onClick = {
                          if (hasOverlayPermission) {
                            onEnterFloatingWindow()
                          } else {
                            showOverlayPermissionGuide = true
                          }
                        },
                        modifier = tileModifier,
                      )
                      PanelQuickTile(
                        label = "旋转屏幕",
                        iconRes = R.drawable.ic_rotate_screen,
                        active = isPortraitOrientation,
                        onClick = onToggleScreenOrientation,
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
                          profile.isMacOsHost -> {
                            PanelActionChip(label = "Cmd 键", enabled = !viewOnly, onClick = onSendWinKey, modifier = Modifier.weight(1f))
                            PanelActionChip(label = "同步剪贴板", onClick = onSyncClipboard, modifier = Modifier.weight(1f))
                          }
                          else -> {
                            PanelActionChip(label = "Win 键", enabled = !viewOnly, onClick = onSendWinKey, modifier = Modifier.weight(0.9f))
                            PanelActionChip(label = "Ctrl+Alt+Del", enabled = !viewOnly, onClick = onSendCtrlAltDel, modifier = Modifier.weight(1.25f))
                            PanelActionChip(label = "同步剪贴板", onClick = onSyncClipboard, modifier = Modifier.weight(1.05f))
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
                            subtitle = "开启后防止自动熄屏锁定（断开期间恢复，重连后自动保持）",
                            checked = androidKeepUnlocked,
                            onCheckedChange = { enabled ->
                              onToggleAndroidKeepUnlocked(enabled)
                            },
                          )
                          HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                          MinimalSwitchRow(
                            title = "降低被控端亮度",
                            subtitle = "开启后将被控端亮度压至最低（断开期间恢复，重连后自动保持）",
                            checked = androidDimScreen,
                            onCheckedChange = { enabled ->
                              onToggleAndroidDimScreen(enabled)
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
                        if (profile.transportMode != TransportMode.DIRECT_TCP && !extendState.enabled) {
                          HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                          PanelNavRow(
                            title = "文件传输",
                            leadingGlyph = MinimalGlyph.NAV_FILES,
                            onClick = {
                              toolbarExpanded = false
                              showFileTransferPage = true
                            },
                          )
                        }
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
                              if (expandResPicker) expandScalePicker = false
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
                              if (expandResPicker) expandScalePicker = false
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
                          value = pendingBitrateMbps.coerceIn(1, 100).toFloat(),
                          onValueChange = { pendingBitrateMbps = it.roundToInt().coerceIn(1, 100) },
                          valueRange = 1f..100f,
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
                            subtitle = if (profile.isMacOsHost) {
                              "通过 macOS 原生虚拟显示器创建 HiDPI 虚拟桌面"
                            } else {
                              "创建虚拟屏以 1:1 匹配本机分辨率"
                            },
                            checked = pendingVirtualDisplay,
                            onCheckedChange = { pendingVirtualDisplay = it },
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
                            val mode = if (idx == 0) {
                              TouchInputMode.DIRECT_TOUCH
                            } else {
                              TouchInputMode.FULLSCREEN_TOUCHPAD
                            }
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
                            title = "侧边快捷导航条",
                            subtitle = "横屏两侧有留白时展示返回 / 桌面 / 多任务 / 通知栏快捷条，支持切换左右或收起",
                            checked = androidSideNavEnabled,
                            onCheckedChange = { enabled ->
                              androidSideNavEnabled = enabled
                              panelPrefs.edit().putBoolean("android_host_side_nav_enabled", enabled).apply()
                            },
                          )
                          HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                          MinimalSwitchRow(
                            title = "画布边缘手势辅助",
                            subtitle = "画布左/右边缘内滑返回、顶边下滑打开通知栏、底边上滑回桌面",
                            checked = androidEdgeGesturesEnabled,
                            onCheckedChange = { enabled ->
                              androidEdgeGesturesEnabled = enabled
                              panelPrefs.edit().putBoolean("android_host_edge_gestures_enabled", enabled).apply()
                            },
                          )
                        } else {
                          PanelNavRow(
                            title = "操作指南",
                            value = "查看单/双/三指手势",
                            onClick = { showTouchpadGestureGuide = true },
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
                        SegmentedControl(
                          options = listOf("全屏触控板", "触屏直点"),
                          selectedIndex = if (profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) 0 else 1,
                          onSelect = { idx ->
                            val mode = if (idx == 0) {
                              TouchInputMode.FULLSCREEN_TOUCHPAD
                            } else {
                              TouchInputMode.DIRECT_TOUCH
                            }
                            pendingTouchInputMode = mode
                            onApplySettings(profile.copy(touchInputMode = mode), false)
                          },
                          modifier = Modifier.fillMaxWidth(),
                        )
                        if (profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) {
                          PanelNavRow(
                            title = "操作指南",
                            value = "查看单/双/三指手势",
                            onClick = { showTouchpadGestureGuide = true },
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
                        } else {
                          Text(
                            text = "点击画面即左键绝对定位",
                            style = MaterialTheme.typography.labelSmall,
                            color = TextMuted,
                          )
                        }
                      }
                      if (!profile.isAndroidHost || profile.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD) {
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        val sensTenths = (pendingMouseSensitivity * 10f).roundToInt().coerceIn(2, 25)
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
                              text = "${sensTenths / 10}.${sensTenths % 10}x",
                              style = MaterialTheme.typography.labelMedium,
                              fontFamily = FontFamily.Monospace,
                              color = TextSecondary,
                            )
                          }
                          MinimalSlider(
                            value = pendingMouseSensitivity,
                            onValueChange = { pendingMouseSensitivity = ((it * 10f).roundToInt() / 10f).coerceIn(0.2f, 2.5f) },
                            onValueChangeFinished = {
                              if (pendingMouseSensitivity != profile.mouseSensitivity.coerceIn(0.2f, 2.5f)) {
                                onApplySettings(profile.copy(mouseSensitivity = pendingMouseSensitivity), false)
                              }
                            },
                            valueRange = 0.2f..2.5f,
                          )
                        }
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
                          !profile.interceptSystemKeys -> if (profile.isAndroidHost) {
                            "仅发送普通按键，系统快捷键交由本机系统处理"
                          } else if (profile.isMacOsHost) {
                            "仅发送普通按键，Cmd / 系统快捷键交由本机系统处理"
                          } else {
                            "仅发送普通按键，Win / Alt+Tab 交由本机系统处理"
                          }
                          !a11yEnabled -> if (profile.isAndroidHost) {
                            "已开启，需启用无障碍服务以接管外接键盘系统快捷键"
                          } else if (profile.isMacOsHost) {
                            "已开启，需启用无障碍服务以接管 Cmd / 系统快捷键"
                          } else {
                            "已开启，需启用无障碍服务以接管 Win / Alt+Tab"
                          }
                          a11yBypassed || multiControlEnabled -> "已开启，待无障碍服务恢复接管"
                          profile.isAndroidHost -> "远控焦点下接管外接键盘系统快捷键（如 Esc 返回、Win 回桌面）"
                          profile.isMacOsHost -> "远控焦点下接管 Cmd / Option+Tab 组合键"
                          else -> "远控焦点下接管 Win / Alt+Tab 组合键"
                        },
                        checked = profile.interceptSystemKeys,
                        onCheckedChange = { enabled ->
                          onApplySettings(profile.copy(interceptSystemKeys = enabled), false)
                          if (enabled && !a11yEnabled) {
                            if (shouldShowAccessibilityRestrictedSettingsGuide(accessibilityEnabled = false)) {
                              showAccessibilityGuide = true
                            } else {
                              onOpenAccessibilitySettings()
                            }
                          }
                        },
                      )
                      HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                      PeripheralGroupHeader(
                        label = "鼠标",
                        devices = connectedPeripherals.mice,
                        emptyText = "未检测到有线或蓝牙鼠标",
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
                                  showAccessibilityGuide = true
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
                              if (profile.isMacOsHost) {
                                "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Cmd / 系统快捷键。"
                              } else {
                                "系统无障碍服务未开启：点击查看开启与解除「受限设置」引导，以启用「LDQ远程」接管 Win / Alt+Tab。"
                              }
                            } else {
                              if (profile.isMacOsHost) {
                                "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Cmd / 系统快捷键。"
                              } else {
                                "系统无障碍服务未开启：点击前往 Android 无障碍设置启用「LDQ远程」以接管 Win / Alt+Tab。"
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
                  }

                  ControlPanelPage.SECURITY -> {
                    PanelSectionCard(title = "隐私与锁屏") {
                      if (profile.isAndroidHost) {
                        Text(
                          text = "Android 被控端的远程操控开关与指点模式权限由被控端设备在「作为被控端」页面统一配置；您仍可通过快捷面板的「仅观看」暂停发送触控输入。",
                          style = MaterialTheme.typography.bodySmall,
                          color = TextMuted,
                        )
                      } else if (pendingProtocol == SessionProtocol.DIRECT_STREAM) {
                        MinimalSwitchRow(
                          title = "隐私屏模式",
                          subtitle = if (profile.isMacOsHost) {
                            "连接时黑色遮罩覆盖 Mac 物理屏幕并锁住光标，断开自动恢复"
                          } else {
                            "连接时熄灭电脑物理显示器，断开自动恢复"
                          },
                          checked = pendingPrivacyScreen && pendingVirtualDisplay,
                          enabled = pendingVirtualDisplay,
                          onCheckedChange = { pendingPrivacyScreen = it },
                        )
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        MinimalSwitchRow(
                          title = "断开连接后自动锁屏",
                          subtitle = if (profile.isMacOsHost) {
                            "退出远控后恢复屏幕并锁定 Mac"
                          } else {
                            "退出远控后恢复屏幕并锁定 Windows"
                          },
                          checked = profile.lockOnDisconnect,
                          onCheckedChange = { enabled ->
                            pendingLockOnDisconnect = enabled
                            onApplySettings(profile.copy(lockOnDisconnect = enabled), false)
                          },
                        )
                        HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
                        MinimalSwitchRow(
                          title = if (profile.isMacOsHost) "自动解锁 Mac" else "自动解锁 Windows",
                          subtitle = if (profile.isMacOsHost) "锁屏或未登录时自动注入下方的 Mac 密码" else "锁屏时自动注入下方的锁屏 PIN / 密码",
                          checked = pendingAutoUnlockWindows,
                          onCheckedChange = { pendingAutoUnlockWindows = it },
                        )
                        if (pendingAutoUnlockWindows) {
                          MinimalCompactTextField(
                            value = pendingUnlockPassword,
                            onValueChange = { pendingUnlockPassword = it },
                            label = if (profile.isMacOsHost) "Mac 登录 / 锁屏密码" else "Windows 锁屏 PIN / 解锁密码",
                            placeholder = if (profile.isMacOsHost) "输入 Mac 登录或锁屏密码" else "输入锁屏 PIN 或密码",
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
                            toolbarExpanded = false
                          } else {
                            networkInlineNotice =
                              com.ldq.rdp.tunnel.TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER
                          }
                        },
                        modifier = Modifier.weight(1f),
                      )
                      PanelActionChip(
                        label = "重新连接",
                        onClick = {
                          toolbarExpanded = false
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
                              if (pendingProtocol == SessionProtocol.RDP) {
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
                            } else {
                              Text(
                                text = "会话协议：低延迟视频串流（macOS 原生）",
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
                              MinimalSwitchRow(
                                title = "自动切换强力P2P打洞",
                                subtitle = "常规直连失败后自动探测 NAT 并升级穿透；中继下在后台温和尝试升级直连",
                                checked = pendingAggressivePunch,
                                onCheckedChange = { enabled ->
                                  pendingAggressivePunch = enabled
                                  onApplySettings(profile.copy(aggressivePunch = enabled), false)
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
                                  onToggle = { id ->
                                    val next = if (pendingRelayPoolIds.contains(id)) {
                                      pendingRelayPoolIds - id
                                    } else {
                                      pendingRelayPoolIds + id
                                    }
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

                    // 双向 TCP 端口映射（可展开/收起，位于“网络与线路”页面最底部）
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
                                  onClick = {
                                    editingPortForwardRule = null
                                    showPortForwardDialog = true
                                  },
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
                                            onClick = {
                                              editingPortForwardRule = rule
                                              showPortForwardDialog = true
                                            },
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
                          MinimalSwitchRow(
                            title = "左上角状态监控",
                            subtitle = "显示时长、帧率、带宽与网络延迟",
                            checked = showStatsHud,
                            onCheckedChange = { showStatsHud = it },
                          )
                          HorizontalDivider(color = HairlineBorder.copy(alpha = 0.65f))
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

            if (hasPendingChanges) {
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
                    pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode)
                    pendingFps = profile.streamFps
                    pendingScalePercent = profile.resolvedUnifiedScale()
                    pendingBitrateMbps = profile.targetBitrateMbps
                    pendingCodecMode = profile.codecMode
                    pendingTransportMode = profile.transportMode
                    pendingAutoSwitchRelay = profile.autoSwitchRelay
                    pendingAggressivePunch = profile.aggressivePunch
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
                    pendingBlockHostInput = profile.blockHostInput
                    pendingLockOnDisconnect = profile.lockOnDisconnect
                    pendingTouchInputMode = profile.touchInputMode
                    pendingMouseSensitivity = profile.mouseSensitivity.coerceIn(0.2f, 2.5f)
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
                    val baseProfile = profile.copy(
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
                      streamFps = pendingFps,
                      targetBitrateMbps = pendingBitrateMbps,
                      codecMode = pendingCodecMode,
                      transportMode = effectivePendingTransport,
                      autoSwitchRelay = pendingAutoSwitchRelay,
                      aggressivePunch = pendingAggressivePunch,
                      tunnelServer = cleanServer,
                      useVirtualDisplay = pendingVirtualDisplay,
                      privacyScreen = pendingPrivacyScreen,
                      redirectAudio = pendingRedirectAudio,
                      blockHostInput = pendingBlockHostInput,
                      autoUnlockWindows = pendingAutoUnlockWindows,
                      lockOnDisconnect = pendingLockOnDisconnect,
                      touchInputMode = pendingTouchInputMode,
                      mouseSensitivity = pendingMouseSensitivity,
                    ).withUnifiedScale(pendingScalePercent)
                    val updated = if (sessionRelayPool.isNotEmpty() && (pendingRelayPoolIds.isNotEmpty() || cleanServer.isBlank())) {
                      bindProfileToRelayPool(baseProfile, pendingRelayPoolIds, sessionRelayPool)
                    } else if (cleanServer == profile.tunnelServer.trim()) {
                      baseProfile.copy(
                        relayServers = profile.relayServers,
                        tunnelServerToken = profile.tunnelServerToken,
                      )
                    } else {
                      val reconciled = com.ldq.rdp.tunnel.TunnelClientManager.reconcileRelayServerEntriesFromAddressList(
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
                    onApplySettings(updated, needReconnect)
                    toolbarExpanded = false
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

    if ((softKeyboardActive || imeEngaged || imePhase.isClosing) && !toolbarExpanded && !viewOnly) {
      val panStepPx = with(imeDensity) { 80.dp.toPx() }
      val curBarHeightPx = (rememberedPcBarHeightPx.takeIf { it > 0 } ?: defaultPcBarHeightPx).toFloat()
      LaunchedEffect(
        toolbarExpanded,
        viewOnly,
        showShortcutEditor,
        showPortForwardDialog,
        showFileTransferPage,
        imePhase.isClosing,
      ) {
        if (toolbarExpanded || viewOnly || showShortcutEditor || showPortForwardDialog || showFileTransferPage || imePhase.isClosing) {
          accessoryKeyController.releaseAll()
        }
      }
      SoftKeyboardAccessoryBar(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .windowInsetsPadding(WindowInsets.ime)
          .graphicsLayer {
            val hidden = accessoryBarRevealFraction <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = curBarHeightPx * (1f - accessoryBarRevealFraction)
          }
          .onSizeChanged { size ->
            if (size.height > 0) {
              rememberedPcBarHeightPx = size.height
            }
          }
          .registerBlockingOverlay(overlayRegistry, "ime_accessory_bar"),
        heldModifiers = heldModifiers,
        isMacOsHost = profile.isMacOsHost,
        isAndroidHost = profile.isAndroidHost,
        controller = accessoryKeyController,
        composingPreview = imeComposingText,
        customShortcuts = customShortcuts,
        canPanUp = imeVisible && maxPanPx > 0f && currentTargetPanPx < maxPanPx - 1f,
        canPanDown = imeVisible && maxPanPx > 0f && currentTargetPanPx > 1f,
        onManualPanUp = {
          manualPanDeltaPx = ImeViewportPanCalculator.applyManualPanStep(
            autoPanPx = currentAutoPanPx,
            currentManualDeltaPx = manualPanDeltaPx,
            deltaStepPx = panStepPx,
            maxPanPx = maxPanPx,
          )
        },
        onManualPanDown = {
          manualPanDeltaPx = ImeViewportPanCalculator.applyManualPanStep(
            autoPanPx = currentAutoPanPx,
            currentManualDeltaPx = manualPanDeltaPx,
            deltaStepPx = -panStepPx,
            maxPanPx = maxPanPx,
          )
        },
        onSendAndroidNav = onSendAndroidNav,
        onOpenShortcutEditor = { showShortcutEditor = true },
        onSyncClipboard = onSyncClipboard,
        onDismissKeyboard = { onToggleSoftKeyboard(false) },
      )
    } else {
      LaunchedEffect(accessoryKeyController) {
        accessoryKeyController.releaseAll()
      }
    }

    AnimatedVisibility(
      visible = backHintVisible && !isFloatingMode,
      enter = fadeIn(animationSpec = tween(140)),
      exit = fadeOut(animationSpec = tween(180)),
      modifier = Modifier
        .align(Alignment.BottomCenter)
        .safeDrawingPadding()
        .padding(bottom = 28.dp),
    ) {
      Surface(
        shape = RoundedCornerShape(999.dp),
        color = SurfaceBase.copy(alpha = 0.92f),
        border = BorderStroke(1.dp, BorderStrong.copy(alpha = 0.7f)),
        shadowElevation = 8.dp,
      ) {
        Row(
          modifier = Modifier.padding(horizontal = 16.dp, vertical = 9.dp),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
          StatusDot(color = AccentCool)
          Text(
            text = SESSION_BACK_TO_HOME_HINT_TEXT,
            style = MaterialTheme.typography.labelMedium,
            fontWeight = FontWeight.Medium,
            color = TextPrimary,
            maxLines = 1,
            softWrap = false,
          )
        }
      }
    }

    if (showShortcutEditor) {
      CustomShortcutEditorDialog(
        selectedItems = customShortcuts,
        isMacOsHost = profile.isMacOsHost,
        onUpdateSelected = onUpdateCustomShortcuts,
        onDismiss = {
          showShortcutEditor = false
          onRestoreSoftKeyboardFocus()
        },
      )
    }

    if (showPortForwardDialog) {
      PortForwardRuleDialog(
        existingRule = editingPortForwardRule,
        existingRules = profile.portForwards,
        onSave = { savedRule ->
          val nextRules = normalizePortForwardRules(
            if (editingPortForwardRule != null) {
              profile.portForwards.map { if (it.id == savedRule.id) savedRule else it }
            } else {
              profile.portForwards + savedRule
            },
          )
          networkInlineNotice = null
          showPortForwardDialog = false
          editingPortForwardRule = null
          focusManager.clearFocus(force = true)
          onApplySettings(profile.copy(portForwards = nextRules), false)
        },
        onDismiss = {
          showPortForwardDialog = false
          editingPortForwardRule = null
          focusManager.clearFocus(force = true)
        },
      )
    }

    if (showAccessibilityGuide) {
      AccessibilityPermissionGuideDialog(
        onOpenAccessibilitySettings = onOpenAccessibilitySettings,
        onOpenAppDetailsSettings = onOpenAppDetailsSettings,
        onDismiss = { showAccessibilityGuide = false },
      )
    }

    if (showOverlayPermissionGuide) {
      OverlayPermissionGuideDialog(
        onOpenOverlaySettings = onEnterFloatingWindow,
        onDismiss = { showOverlayPermissionGuide = false },
      )
    }

    if (showTouchpadGestureGuide) {
      TouchpadGestureGuideDialog(
        isMacOsHost = profile.isMacOsHost,
        onDismiss = { showTouchpadGestureGuide = false },
      )
    }
    if (showFileTransferPage) {
      FileTransferScreen(
        hostName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } },
        tunnelHandle = activeTunnelHandle,
        overlayRegistry = overlayRegistry,
        onBeforeExternalActivity = onBeforeExternalActivity,
        onClose = { showFileTransferPage = false },
      )
    }
  }
  }
}

private data class HudLine(
  val text: String,
  val isAlert: Boolean = false,
)

@Composable
private fun TransparentNetworkHud(
  modifier: Modifier = Modifier,
  profile: ConnectionProfile,
  elapsedSeconds: Long,
  stats: ConnectionStats,
  width: Int,
  height: Int,
  networkLabel: String,
) {
  val durationStr = StatsCalculator.formatElapsedHms(elapsedSeconds)
  val hudTransportLabel = resolveHudTransportModeLabel(profile, stats)
  val bwStr = StatsCalculator.formatBitrateSpaced(stats.rxBytesPerSec)
  val rttStr = if (stats.rttMs >= 0) "${stats.rttMs.roundToInt()} ms" else "-- ms"
  val jitterLine = if (stats.jitterMs >= 0) {
    String.format(Locale.US, "%.1f ms jit.", stats.jitterMs)
  } else {
    null
  }
  val lossStr = String.format(Locale.US, "%.1f%% loss", stats.packetLossPercent)
  val modePrefix = if (profile.sessionProtocol == SessionProtocol.DIRECT_STREAM) "串流" else "RDP"

  val lines = buildList {
    add(HudLine(durationStr))
    add(HudLine(hudTransportLabel))
    add(HudLine("$modePrefix ${stats.codecLabel}"))
    add(HudLine("${stats.fps} fps"))
    add(HudLine(bwStr))
    add(HudLine(rttStr, isAlert = stats.isRttHigh()))
    if (jitterLine != null) add(HudLine(jitterLine))
    add(HudLine(lossStr, isAlert = stats.isPacketLossHigh()))
    add(HudLine("${width}x$height"))
    add(HudLine(networkLabel))
  }

  val strokeWidthPx = with(LocalDensity.current) { 1.15.dp.toPx() }
  val baseStyle = TextStyle(
    fontSize = 10.sp,
    lineHeight = 13.sp,
    letterSpacing = 0.15.sp,
    fontFamily = FontFamily.Monospace,
    fontWeight = FontWeight.Medium,
  )
  val outlineStyle = baseStyle.copy(
    color = Color(0x9E09090B),
    drawStyle = Stroke(
      width = strokeWidthPx,
      join = StrokeJoin.Round,
    ),
  )
  val normalFillStyle = baseStyle.copy(
    color = Color(0xEFFAFAFA),
  )
  val alertFillStyle = baseStyle.copy(
    color = StatusDanger,
  )

  Column(
    modifier = modifier.padding(horizontal = 2.dp, vertical = 1.dp),
  ) {
    lines.forEach { line ->
      Box {
        Text(text = line.text, style = outlineStyle, maxLines = 1)
        Text(
          text = line.text,
          style = if (line.isAlert) alertFillStyle else normalFillStyle,
          maxLines = 1,
        )
      }
    }
  }
}

private fun resolveActiveNetworkLabel(context: Context): String {
  val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
    ?: return "Network"
  val network = cm.activeNetwork ?: return "Offline"
  val caps = cm.getNetworkCapabilities(network) ?: return "Network"
  return when {
    caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "Wi-Fi"
    caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "Ethernet"
    caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "Mobile Data"
    else -> "Network"
  }
}

internal fun shouldShowReleasedPointerPrompt(
  isConnected: Boolean,
  isExtendMode: Boolean,
  hasPhysicalMouse: Boolean,
  usePointerCapture: Boolean,
  pointerCaptured: Boolean,
  toolbarExpanded: Boolean,
  softKeyboardActive: Boolean,
  viewOnly: Boolean = false,
): Boolean =
  isConnected &&
    !isExtendMode &&
    !viewOnly &&
    hasPhysicalMouse &&
    usePointerCapture &&
    !pointerCaptured &&
    !toolbarExpanded &&
    !softKeyboardActive

internal fun hasLiveStreamResolutionMismatch(
  sessionState: RdpSessionState,
  targetWidth: Int,
  targetHeight: Int,
): Boolean {
  val connected = sessionState as? RdpSessionState.Connected ?: return false
  if (connected.width <= 0 || connected.height <= 0 || targetWidth <= 0 || targetHeight <= 0) {
    return false
  }
  return connected.width != targetWidth || connected.height != targetHeight
}

internal fun resolveControlPanelStatusSubtitle(
  modeHint: String,
  hasPendingChanges: Boolean,
  needReconnect: Boolean,
  hasPhysicalMouse: Boolean,
  usePointerCapture: Boolean,
  viewOnly: Boolean = false,
): String {
  if (hasPendingChanges) {
    return if (needReconnect) "参数已调整 · 点击底部应用并重连" else "参数已调整 · 点击底部应用生效"
  }
  if (viewOnly) {
    return "$modeHint · 仅观看模式"
  }
  if (!hasPhysicalMouse) {
    return modeHint
  }
  val captureHint = if (usePointerCapture) "沉浸式鼠标" else "标准鼠标"
  return "$modeHint · $captureHint"
}

@Composable
internal fun PanelActionChip(
  label: String,
  textColor: Color = TextPrimary,
  borderColor: Color = BorderStrong,
  enabled: Boolean = true,
  modifier: Modifier = Modifier,
  onClick: () -> Unit,
) {
  val effectiveTextColor = if (enabled) textColor else textColor.copy(alpha = 0.38f)
  val effectiveBorderColor = if (enabled) borderColor else borderColor.copy(alpha = 0.4f)
  OutlinedButton(
    onClick = onClick,
    enabled = enabled,
    modifier = modifier.height(34.dp),
    shape = RoundedCornerShape(9.dp),
    border = BorderStroke(1.dp, effectiveBorderColor),
    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp),
  ) {
    Text(
      text = label,
      style = MaterialTheme.typography.labelMedium,
      color = effectiveTextColor,
      maxLines = 1,
      softWrap = false,
    )
  }
}

@Composable
private fun PeripheralGroupHeader(
  label: String,
  devices: List<ConnectedPeripheral>,
  emptyText: String,
) {
  Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.SpaceBetween,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Text(
        text = label,
        style = MaterialTheme.typography.labelMedium,
        fontWeight = FontWeight.SemiBold,
        color = TextPrimary,
        maxLines = 1,
      )
      Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
      ) {
        StatusDot(color = if (devices.isNotEmpty()) StatusSuccess else TextMuted)
        Text(
          text = if (devices.isNotEmpty()) "已连接 ${devices.size} 个" else "未连接",
          style = MaterialTheme.typography.labelSmall,
          color = if (devices.isNotEmpty()) StatusSuccess else TextMuted,
          maxLines = 1,
          softWrap = false,
        )
      }
    }
    if (devices.isEmpty()) {
      Text(
        text = emptyText,
        fontSize = 11.sp,
        color = TextMuted,
      )
    } else {
      Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        devices.forEach { dev ->
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(7.dp),
            color = AppBackground.copy(alpha = 0.68f),
          ) {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 9.dp, vertical = 5.dp),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Row(
                modifier = Modifier
                  .weight(1f)
                  .padding(end = if (dev.transport.label.isNotEmpty()) 8.dp else 0.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
              ) {
                Box(
                  modifier = Modifier
                    .size(5.dp)
                    .clip(androidx.compose.foundation.shape.CircleShape)
                    .background(StatusSuccess),
                )
                Text(
                  text = dev.name,
                  fontSize = 11.5.sp,
                  color = TextPrimary,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                )
              }
              if (dev.transport.label.isNotEmpty()) {
                MinimalTag(
                  text = dev.transport.label,
                  textColor = StatusSuccess,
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
internal fun PanelSectionCard(
  title: String,
  content: @Composable () -> Unit,
) {
  Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
    MinimalSectionTitle(title, modifier = Modifier.padding(start = 2.dp))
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
        content()
      }
    }
  }
}

private data class MetricCardSpec(
  val label: String,
  val value: String,
  val detail: String,
  val valueColor: Color? = null,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun StatsDetailGrid(
  stats: ConnectionStats,
  sessionState: RdpSessionState,
  elapsedSeconds: Long,
  networkLabel: String,
  columns: Int,
) {
  val rttStr = if (stats.rttMs >= 0) String.format(Locale.US, "%.1f ms", stats.rttMs) else "--"
  val minRttStr = if (stats.minRttMs >= 0) String.format(Locale.US, "最小 %.1f ms", stats.minRttMs) else "最小 --"
  val jitterStr = if (stats.jitterMs >= 0) String.format(Locale.US, "±%.1f ms", stats.jitterMs) else "--"
  val lossStr = String.format(Locale.US, "%.2f%%", stats.packetLossPercent)
  val rxRate = StatsCalculator.formatBitrateSpaced(stats.rxBytesPerSec)
  val txRate = StatsCalculator.formatBitrateSpaced(stats.txBytesPerSec)
  val rxTotal = StatsCalculator.formatBytesTotal(stats.totalRxBytes)
  val txTotal = StatsCalculator.formatBytesTotal(stats.totalTxBytes)
  val resStr = if (sessionState is RdpSessionState.Connected) {
    "${sessionState.width}×${sessionState.height}"
  } else {
    "--"
  }
  val durationStr = StatsCalculator.formatElapsedHms(elapsedSeconds)
  val rawPeerAddr = stats.activeAddr.ifBlank { stats.tunnelRemoteAddr }
  val activeCand = stats.routeCandidates.firstOrNull { cand ->
    (stats.activeRoute.isBlank() || cand.kind.equals(stats.activeRoute, ignoreCase = true)) &&
      (rawPeerAddr.isBlank() || cand.addr.equals(rawPeerAddr, ignoreCase = true))
  }
  val peerDetail = (activeCand?.let { com.ldq.rdp.rdp.formatRouteNodeDisplay(it) }
    ?: com.ldq.rdp.rdp.formatRouteAddrForDisplay(rawPeerAddr))
    .ifBlank { networkLabel }

  val cards = listOf(
    MetricCardSpec(
      label = "网络延迟",
      value = rttStr,
      detail = minRttStr,
      valueColor = if (stats.isRttHigh()) StatusDanger else TextPrimary,
    ),
    MetricCardSpec(
      label = "抖动丢包",
      value = "$lossStr · $jitterStr",
      detail = "重传 ${stats.retransTotal}",
      valueColor = if (stats.isPacketLossHigh()) StatusDanger else TextPrimary,
    ),
    MetricCardSpec(
      label = "实时下载",
      value = rxRate,
      detail = "累计 $rxTotal",
    ),
    MetricCardSpec(
      label = "实时上行",
      value = txRate,
      detail = "累计 $txTotal",
    ),
    MetricCardSpec(
      label = "远控参数",
      value = "${stats.fps} fps",
      detail = "$resStr · ${stats.codecLabel}",
    ),
    MetricCardSpec(
      label = "连接信息",
      value = "$durationStr · $networkLabel",
      detail = peerDetail,
    ),
  )

  val safeCols = columns.coerceAtLeast(1)
  Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
    cards.chunked(safeCols).forEach { rowCards ->
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
      ) {
        rowCards.forEach { card ->
          MetricTile(
            label = card.label,
            value = card.value,
            detail = card.detail,
            valueColor = card.valueColor ?: TextPrimary,
            modifier = Modifier.weight(1f),
          )
        }
        repeat(safeCols - rowCards.size) {
          Spacer(modifier = Modifier.weight(1f))
        }
      }
    }
    if (stats.routeCandidates.isNotEmpty() || stats.routeCandidatesSummary.isNotBlank()) {
      MultiPathProbeCard(
        activeRoute = stats.activeRoute,
        activeAddr = stats.activeAddr.ifBlank { stats.tunnelRemoteAddr },
        candidates = stats.routeCandidates,
        fallbackSummary = stats.routeCandidatesSummary,
      )
    }
  }
}

@Composable
private fun MultiPathProbeCard(
  activeRoute: String,
  activeAddr: String,
  candidates: List<com.ldq.rdp.tunnel.RouteQualitySnapshot>,
  fallbackSummary: String,
) {
  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(10.dp),
    color = SurfaceElevated,
    border = BorderStroke(1.dp, HairlineBorder),
  ) {
    Column(
      modifier = Modifier.padding(horizontal = 10.dp, vertical = 8.dp),
      verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Text(
          text = "线路质量监测",
          style = MaterialTheme.typography.labelSmall,
          color = TextMuted,
        )
        if (candidates.isNotEmpty()) {
          Text(
            text = "${candidates.size} 条可达",
            style = MaterialTheme.typography.labelSmall,
            color = TextSecondary,
          )
        }
      }
      if (candidates.isNotEmpty()) {
        Column(
          modifier = Modifier.fillMaxWidth(),
          verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          candidates.forEach { cand ->
            val sameKind = activeRoute.isNotBlank() && cand.kind.equals(activeRoute, ignoreCase = true)
            val isActive = sameKind && (
              activeAddr.isBlank() || cand.addr.isBlank() || cand.addr.equals(activeAddr, ignoreCase = true)
            )
            val baseTitle = cand.label.ifBlank { cand.kind }
            val displayNode = com.ldq.rdp.rdp.formatRouteNodeDisplay(cand)
            val routeTitle = if (displayNode.isNotBlank()) "$baseTitle · $displayNode" else baseTitle
            val lossText = if (cand.lossPct >= 0.1) {
              String.format(Locale.US, " · %.1f%%", cand.lossPct)
            } else {
              ""
            }
            Surface(
              modifier = Modifier.fillMaxWidth(),
              shape = RoundedCornerShape(8.dp),
              color = if (isActive) StatusSuccess.copy(alpha = 0.14f) else SurfaceSubtle,
              border = BorderStroke(
                1.dp,
                if (isActive) StatusSuccess.copy(alpha = 0.58f) else HairlineBorder,
              ),
            ) {
              Row(
                modifier = Modifier
                  .fillMaxWidth()
                  .padding(horizontal = 9.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
              ) {
                Row(
                  modifier = Modifier
                    .weight(1f)
                    .padding(end = 8.dp),
                  verticalAlignment = Alignment.CenterVertically,
                  horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                  StatusDot(color = if (isActive) StatusSuccess else TextMuted)
                  Text(
                    text = routeTitle,
                    style = MaterialTheme.typography.labelSmall,
                    fontWeight = if (isActive) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (isActive) TextPrimary else TextSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                  )
                }
                Row(
                  verticalAlignment = Alignment.CenterVertically,
                  horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                  Text(
                    text = "${cand.rttMs.roundToInt()}ms$lossText",
                    style = MaterialTheme.typography.labelSmall,
                    fontFamily = FontFamily.Monospace,
                    color = if (isActive) StatusSuccess else TextMuted,
                    maxLines = 1,
                    softWrap = false,
                  )
                  if (isActive) {
                    Text(
                      text = "当前",
                      style = MaterialTheme.typography.labelSmall,
                      fontWeight = FontWeight.SemiBold,
                      color = StatusSuccess,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
              }
            }
          }
        }
      } else {
        Text(
          text = fallbackSummary,
          style = MaterialTheme.typography.bodySmall,
          color = TextPrimary,
        )
      }
    }
  }
}

@Composable
private fun MetricTile(
  label: String,
  value: String,
  detail: String = "",
  valueColor: Color = TextPrimary,
  modifier: Modifier = Modifier,
) {
  Surface(
    modifier = modifier,
    shape = RoundedCornerShape(10.dp),
    color = SurfaceElevated,
    border = BorderStroke(1.dp, HairlineBorder),
  ) {
    Column(
      modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
      verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
      Text(
        text = label,
        fontSize = 10.sp,
        lineHeight = 13.sp,
        color = TextMuted,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
      )
      Text(
        text = value,
        style = MaterialTheme.typography.bodySmall,
        fontWeight = FontWeight.SemiBold,
        fontFamily = FontFamily.Monospace,
        color = valueColor,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
      )
      if (detail.isNotBlank()) {
        Text(
          text = detail,
          fontSize = 10.sp,
          lineHeight = 13.sp,
          color = TextSecondary,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
        )
      }
    }
  }
}

internal enum class FloatingSessionButton {
  CONTROL,
  KEYBOARD,
}

internal data class FloatingButtonBoundsPx(
  val minX: Float,
  val maxX: Float,
  val minY: Float,
  val maxY: Float,
) {
  val travelX: Float get() = (maxX - minX).coerceAtLeast(0f)
  val travelY: Float get() = (maxY - minY).coerceAtLeast(0f)

  fun clampPoint(x: Float, y: Float): Pair<Float, Float> =
    x.coerceIn(minX, maxX) to y.coerceIn(minY, maxY)

  fun fractionToPx(xFraction: Float, yFraction: Float): Pair<Float, Float> =
    (minX + travelX * xFraction.coerceIn(0f, 1f)) to
      (minY + travelY * yFraction.coerceIn(0f, 1f))

  fun pxToFraction(
    xPx: Float,
    yPx: Float,
    fallbackXFraction: Float = 0f,
    fallbackYFraction: Float = 0f,
  ): Pair<Float, Float> {
    val xf = if (travelX > 1e-3f) ((xPx - minX) / travelX).coerceIn(0f, 1f) else fallbackXFraction.coerceIn(0f, 1f)
    val yf = if (travelY > 1e-3f) ((yPx - minY) / travelY).coerceIn(0f, 1f) else fallbackYFraction.coerceIn(0f, 1f)
    return xf to yf
  }
}

internal data class FloatingSessionLayoutPx(
  val bounds: FloatingButtonBoundsPx,
  val controlPx: Pair<Float, Float>,
  val keyboardPx: Pair<Float, Float>,
)

internal fun computeFloatingButtonBoundsPx(
  containerWidthPx: Float,
  containerHeightPx: Float,
  buttonSizePx: Float,
  edgeMarginPx: Float,
): FloatingButtonBoundsPx {
  val availX = (containerWidthPx - buttonSizePx).coerceAtLeast(0f)
  val availY = (containerHeightPx - buttonSizePx).coerceAtLeast(0f)
  val minX = edgeMarginPx.coerceAtMost(availX * 0.5f)
  val maxX = (availX - minX).coerceAtLeast(minX)
  val minY = edgeMarginPx.coerceAtMost(availY * 0.5f)
  val maxY = (availY - minY).coerceAtLeast(minY)
  return FloatingButtonBoundsPx(minX = minX, maxX = maxX, minY = minY, maxY = maxY)
}

internal fun resolveFloatingIconOffsetPx(
  containerWidthPx: Float,
  containerHeightPx: Float,
  buttonSizePx: Float,
  edgeMarginPx: Float,
  xFraction: Float,
  yFraction: Float,
): Pair<Float, Float> {
  return computeFloatingButtonBoundsPx(
    containerWidthPx = containerWidthPx,
    containerHeightPx = containerHeightPx,
    buttonSizePx = buttonSizePx,
    edgeMarginPx = edgeMarginPx,
  ).fractionToPx(xFraction, yFraction)
}

/**
 * Resolves overlap between the anchor/dragged floating button and the yielding button.
 * Keeps both inside [bounds] and maintains at least [minSeparationPx] center-to-center distance
 * by sliding cleanly along any touched screen edge or corner.
 */
internal fun resolveFloatingButtonCollisionPx(
  bounds: FloatingButtonBoundsPx,
  primaryPx: Pair<Float, Float>,
  secondaryPx: Pair<Float, Float>,
  minSeparationPx: Float,
): Pair<Pair<Float, Float>, Pair<Float, Float>> {
  val (ax, ay) = bounds.clampPoint(primaryPx.first, primaryPx.second)
  val (bx, by) = bounds.clampPoint(secondaryPx.first, secondaryPx.second)
  if (minSeparationPx <= 0f) return (ax to ay) to (bx to by)

  val dx = bx - ax
  val dy = by - ay
  val dist = hypot(dx.toDouble(), dy.toDouble()).toFloat()
  if (dist >= minSeparationPx - 0.01f) {
    return (ax to ay) to (bx to by)
  }

  val (ux, uy) = if (dist > 1e-3f) {
    (dx / dist) to (dy / dist)
  } else {
    val downRoom = bounds.maxY - ay
    val upRoom = ay - bounds.minY
    val rightRoom = bounds.maxX - ax
    val leftRoom = ax - bounds.minX
    when {
      downRoom >= minSeparationPx && downRoom >= upRoom -> 0f to 1f
      upRoom >= minSeparationPx -> 0f to -1f
      rightRoom >= minSeparationPx && rightRoom >= leftRoom -> 1f to 0f
      leftRoom >= minSeparationPx -> -1f to 0f
      maxOf(downRoom, upRoom) >= maxOf(rightRoom, leftRoom) ->
        0f to (if (downRoom >= upRoom) 1f else -1f)
      else -> (if (rightRoom >= leftRoom) 1f else -1f) to 0f
    }
  }

  val rawPx = ax + ux * minSeparationPx
  val rawPy = ay + uy * minSeparationPx
  if (rawPx in bounds.minX..bounds.maxX && rawPy in bounds.minY..bounds.maxY) {
    return (ax to ay) to (rawPx to rawPy)
  }

  val candidates = ArrayList<Pair<Float, Float>>(13)
  candidates.add(bounds.clampPoint(rawPx, rawPy))

  val rSq = minSeparationPx * minSeparationPx
  for (ex in listOf(bounds.minX, bounds.maxX).distinct()) {
    val remSq = rSq - (ex - ax) * (ex - ax)
    if (remSq >= 0f) {
      val remY = sqrt(remSq.toDouble()).toFloat()
      if ((ay + remY) in bounds.minY..bounds.maxY) candidates.add(ex to (ay + remY))
      if ((ay - remY) in bounds.minY..bounds.maxY) candidates.add(ex to (ay - remY))
    }
  }
  for (ey in listOf(bounds.minY, bounds.maxY).distinct()) {
    val remSq = rSq - (ey - ay) * (ey - ay)
    if (remSq >= 0f) {
      val remX = sqrt(remSq.toDouble()).toFloat()
      if ((ax + remX) in bounds.minX..bounds.maxX) candidates.add((ax + remX) to ey)
      if ((ax - remX) in bounds.minX..bounds.maxX) candidates.add((ax - remX) to ey)
    }
  }
  candidates.add(bounds.minX to bounds.minY)
  candidates.add(bounds.maxX to bounds.minY)
  candidates.add(bounds.minX to bounds.maxY)
  candidates.add(bounds.maxX to bounds.maxY)

  val validCandidates = candidates.filter { (cx, cy) ->
    hypot((cx - ax).toDouble(), (cy - ay).toDouble()).toFloat() >= minSeparationPx - 0.05f
  }
  if (validCandidates.isNotEmpty()) {
    val best = validCandidates.minWith(
      compareBy<Pair<Float, Float>>(
        { (cx, cy) -> hypot((cx - rawPx).toDouble(), (cy - rawPy).toDouble()) },
        { (cx, cy) -> hypot((cx - bx).toDouble(), (cy - by).toDouble()) },
        { (cx, cy) ->
          val edgeMargin = minOf(cx - bounds.minX, bounds.maxX - cx, cy - bounds.minY, bounds.maxY - cy)
          -edgeMargin.toDouble()
        },
      ),
    )
    return (ax to ay) to best
  }

  val bestFallback = candidates.maxByOrNull { (cx, cy) ->
    hypot((cx - ax).toDouble(), (cy - ay).toDouble())
  } ?: (bx to by)
  val fbDist = hypot((bestFallback.first - ax).toDouble(), (bestFallback.second - ay).toDouble()).toFloat()
  if (fbDist < minSeparationPx - 0.05f) {
    val sepDx = ax - bestFallback.first
    val sepDy = ay - bestFallback.second
    val sepLen = hypot(sepDx.toDouble(), sepDy.toDouble()).toFloat()
    if (sepLen > 1e-3f) {
      val shiftedPrimary = bounds.clampPoint(
        bestFallback.first + (sepDx / sepLen) * minSeparationPx,
        bestFallback.second + (sepDy / sepLen) * minSeparationPx,
      )
      return shiftedPrimary to bestFallback
    }
  }
  return (ax to ay) to bestFallback
}

internal fun resolveFloatingSessionLayoutPx(
  containerWidthPx: Float,
  containerHeightPx: Float,
  buttonSizePx: Float,
  edgeMarginPx: Float,
  minGapPx: Float,
  controlXFraction: Float,
  controlYFraction: Float,
  keyboardXFraction: Float,
  keyboardYFraction: Float,
  keyboardVisible: Boolean,
  anchorButton: FloatingSessionButton = FloatingSessionButton.CONTROL,
): FloatingSessionLayoutPx {
  val bounds = computeFloatingButtonBoundsPx(
    containerWidthPx = containerWidthPx,
    containerHeightPx = containerHeightPx,
    buttonSizePx = buttonSizePx,
    edgeMarginPx = edgeMarginPx,
  )
  val rawControl = bounds.fractionToPx(controlXFraction, controlYFraction)
  val rawKeyboard = bounds.fractionToPx(keyboardXFraction, keyboardYFraction)
  if (!keyboardVisible) {
    return FloatingSessionLayoutPx(
      bounds = bounds,
      controlPx = rawControl,
      keyboardPx = rawKeyboard,
    )
  }
  val minSeparationPx = buttonSizePx + minGapPx.coerceAtLeast(0f)
  return when (anchorButton) {
    FloatingSessionButton.CONTROL -> {
      val (resolvedControl, resolvedKeyboard) = resolveFloatingButtonCollisionPx(
        bounds = bounds,
        primaryPx = rawControl,
        secondaryPx = rawKeyboard,
        minSeparationPx = minSeparationPx,
      )
      FloatingSessionLayoutPx(
        bounds = bounds,
        controlPx = resolvedControl,
        keyboardPx = resolvedKeyboard,
      )
    }

    FloatingSessionButton.KEYBOARD -> {
      val (resolvedKeyboard, resolvedControl) = resolveFloatingButtonCollisionPx(
        bounds = bounds,
        primaryPx = rawKeyboard,
        secondaryPx = rawControl,
        minSeparationPx = minSeparationPx,
      )
      FloatingSessionLayoutPx(
        bounds = bounds,
        controlPx = resolvedControl,
        keyboardPx = resolvedKeyboard,
      )
    }
  }
}

internal fun resolveFloatingAccessoryBarRevealFraction(
  imeVisible: Boolean,
  imeProgress: Float,
  isImeOpening: Boolean,
  isImeClosing: Boolean,
  standaloneAccessoryFallbackVisible: Boolean,
): Float = when {
  imeVisible || isImeOpening || isImeClosing -> imeProgress.coerceIn(0f, 1f)
  standaloneAccessoryFallbackVisible -> 1f
  else -> 0f
}

internal data class ControlPanelDockTransform(
  val scaleX: Float,
  val scaleY: Float,
  val alpha: Float,
)

internal fun resolveControlPanelDockTransform(
  progress: Float,
  closing: Boolean = false,
): ControlPanelDockTransform {
  val p = progress.coerceIn(0f, 1.15f)
  val t = progress.coerceIn(0f, 1f)
  val scaleX = (0.16f + (1.0f - 0.16f) * p).coerceIn(0.12f, 1.06f)
  val scaleY = (0.10f + (1.0f - 0.10f) * p).coerceIn(0.08f, 1.06f)
  val alpha = if (!closing) {
    (0.18f + t * 2.6f).coerceIn(0f, 1f)
  } else {
    t.pow(0.75f).coerceIn(0f, 1f)
  }
  return ControlPanelDockTransform(scaleX = scaleX, scaleY = scaleY, alpha = alpha)
}

internal fun resolveAnchoredControlPanelOffsetPx(
  containerWidthPx: Int,
  containerHeightPx: Int,
  panelWidthPx: Int,
  panelHeightPx: Int,
  marginPx: Int,
  anchorXFraction: Float,
  anchorYFraction: Float,
): Pair<Int, Int> {
  val safeMargin = marginPx.coerceAtLeast(0)
  val xFrac = anchorXFraction.coerceIn(0f, 1f)
  val yFrac = anchorYFraction.coerceIn(0f, 1f)
  val minX = safeMargin
  val maxX = (containerWidthPx - panelWidthPx - safeMargin).coerceAtLeast(minX)
  val x = (minX + (maxX - minX) * xFrac).roundToInt().coerceIn(minX, maxX)
  val minY = safeMargin
  val maxY = (containerHeightPx - panelHeightPx - safeMargin).coerceAtLeast(minY)
  val y = (minY + (maxY - minY) * yFrac).roundToInt().coerceIn(minY, maxY)
  return x to y
}

@Composable
internal fun AnchoredControlPanelBox(
  anchorXFraction: Float,
  anchorYFraction: Float,
  revealProgress: Float = 1f,
  isClosing: Boolean = false,
  content: @Composable (panelWidth: Dp, panelMaxHeight: Dp) -> Unit,
) {
  val density = LocalDensity.current
  val marginPx = with(density) { 10.dp.roundToPx() }
  val dockTransform = resolveControlPanelDockTransform(revealProgress, closing = isClosing)
  val pivotX = anchorXFraction.coerceIn(0.04f, 0.96f)
  val pivotY = anchorYFraction.coerceIn(0.04f, 0.96f)
  BoxWithConstraints(
    modifier = Modifier
      .fillMaxSize()
      .safeDrawingPadding(),
  ) {
    val panelWidth = if (maxWidth >= 520.dp) {
      (maxWidth - 36.dp).coerceIn(300.dp, 356.dp)
    } else {
      (maxWidth - 52.dp).coerceIn(264.dp, 320.dp)
    }
    val panelMaxHeight = (maxHeight - 20.dp).coerceIn(280.dp, 640.dp)
    Layout(
      modifier = Modifier.fillMaxSize(),
      content = { content(panelWidth, panelMaxHeight) },
    ) { measurables, constraints ->
      val childConstraints = constraints.copy(minWidth = 0, minHeight = 0)
      val placeable = measurables.firstOrNull()?.measure(childConstraints)
      val w = constraints.maxWidth
      val h = constraints.maxHeight
      layout(w, h) {
        if (placeable != null) {
          val (x, y) = resolveAnchoredControlPanelOffsetPx(
            containerWidthPx = w,
            containerHeightPx = h,
            panelWidthPx = placeable.width,
            panelHeightPx = placeable.height,
            marginPx = marginPx,
            anchorXFraction = anchorXFraction,
            anchorYFraction = anchorYFraction,
          )
          placeable.placeRelativeWithLayer(x, y) {
            transformOrigin = TransformOrigin(pivotFractionX = pivotX, pivotFractionY = pivotY)
            scaleX = dockTransform.scaleX
            scaleY = dockTransform.scaleY
            alpha = dockTransform.alpha
          }
        }
      }
    }
  }
}

internal fun resolveFloatingBottomInsetPx(
  baseBottomInsetPx: Int,
  imeBottomPx: Int,
  accessoryBarHeightPx: Int,
  accessoryRevealFraction: Float = 1f,
): Int {
  val effectiveAccessoryPx = (accessoryBarHeightPx.coerceAtLeast(0).toFloat() * accessoryRevealFraction.coerceIn(0f, 1f)).roundToInt()
  return maxOf(
    baseBottomInsetPx.coerceAtLeast(0),
    imeBottomPx.coerceAtLeast(0) + effectiveAccessoryPx,
  )
}

internal fun shouldSnapFloatingButtonOffset(
  isAnyButtonDragging: Boolean,
  lastBounds: FloatingButtonBoundsPx,
  currentBounds: FloatingButtonBoundsPx,
): Boolean = isAnyButtonDragging || lastBounds != currentBounds

internal data class TouchpadMouseButtonsLayoutPx(
  val bounds: FloatingButtonBoundsPx,
  val leftPx: Pair<Float, Float>,
  val rightPx: Pair<Float, Float>,
)

internal fun resolveTouchpadMouseButtonsLayoutPx(
  containerWidthPx: Float,
  containerHeightPx: Float,
  buttonSizePx: Float,
  edgeMarginPx: Float,
  minGapPx: Float,
  defaultGapPx: Float,
  bottomOffsetPx: Float,
  leftXFraction: Float,
  leftYFraction: Float,
  rightXFraction: Float,
  rightYFraction: Float,
  anchorButton: TouchpadMouseButtonRouter.ButtonId = TouchpadMouseButtonRouter.ButtonId.LEFT,
): TouchpadMouseButtonsLayoutPx {
  val bounds = computeFloatingButtonBoundsPx(
    containerWidthPx = containerWidthPx,
    containerHeightPx = containerHeightPx,
    buttonSizePx = buttonSizePx,
    edgeMarginPx = edgeMarginPx,
  )
  val pairWidth = buttonSizePx * 2f + defaultGapPx
  val defaultPairLeft = ((containerWidthPx - pairWidth) * 0.5f).coerceIn(bounds.minX, bounds.maxX)
  val defaultRightLeft = (defaultPairLeft + buttonSizePx + defaultGapPx).coerceIn(bounds.minX, bounds.maxX)
  val defaultTop = (bounds.maxY - bottomOffsetPx).coerceIn(bounds.minY, bounds.maxY)

  val rawLeft = if (leftXFraction in 0f..1f && leftYFraction in 0f..1f) {
    bounds.fractionToPx(leftXFraction, leftYFraction)
  } else {
    defaultPairLeft to defaultTop
  }
  val rawRight = if (rightXFraction in 0f..1f && rightYFraction in 0f..1f) {
    bounds.fractionToPx(rightXFraction, rightYFraction)
  } else {
    defaultRightLeft to defaultTop
  }

  val minSeparationPx = buttonSizePx + minGapPx.coerceAtLeast(0f)
  return when (anchorButton) {
    TouchpadMouseButtonRouter.ButtonId.LEFT -> {
      val (resolvedLeft, resolvedRight) = resolveFloatingButtonCollisionPx(
        bounds = bounds,
        primaryPx = rawLeft,
        secondaryPx = rawRight,
        minSeparationPx = minSeparationPx,
      )
      TouchpadMouseButtonsLayoutPx(
        bounds = bounds,
        leftPx = resolvedLeft,
        rightPx = resolvedRight,
      )
    }

    TouchpadMouseButtonRouter.ButtonId.RIGHT -> {
      val (resolvedRight, resolvedLeft) = resolveFloatingButtonCollisionPx(
        bounds = bounds,
        primaryPx = rawRight,
        secondaryPx = rawLeft,
        minSeparationPx = minSeparationPx,
      )
      TouchpadMouseButtonsLayoutPx(
        bounds = bounds,
        leftPx = resolvedLeft,
        rightPx = resolvedRight,
      )
    }
  }
}

private const val KEY_MOUSE_LEFT_X_FRACTION = "floating_mouse_left_btn_x_fraction"
private const val KEY_MOUSE_LEFT_Y_FRACTION = "floating_mouse_left_btn_y_fraction"
private const val KEY_MOUSE_RIGHT_X_FRACTION = "floating_mouse_right_btn_x_fraction"
private const val KEY_MOUSE_RIGHT_Y_FRACTION = "floating_mouse_right_btn_y_fraction"
private const val OVERLAY_KEY_MOUSE_LEFT = "mouse_left_button"
private const val OVERLAY_KEY_MOUSE_RIGHT = "mouse_right_button"
private val MOUSE_BUTTON_OVERLAY_KEYS = setOf(OVERLAY_KEY_MOUSE_LEFT, OVERLAY_KEY_MOUSE_RIGHT)

private class WindowCircleBounds {
  var centerX: Float = 0f
  var centerY: Float = 0f
  var radiusPx: Float = 0f

  fun contains(windowX: Float, windowY: Float, slopPx: Float = 0f): Boolean {
    if (radiusPx <= 0f) return false
    val r = radiusPx + slopPx.coerceAtLeast(0f)
    val dx = windowX - centerX
    val dy = windowY - centerY
    return (dx * dx + dy * dy) <= (r * r)
  }

  fun clear() {
    radiusPx = 0f
  }
}

private class TouchpadMouseOverlayBridge {
  var onSendMouseButton: (RdpMouseButton, Boolean) -> Unit = { _, _ -> }
  var onSetExternalPrimaryHeld: (Boolean) -> Unit = {}
  var onDispatchCanvas: (
    VirtualTouchpadController.TouchAction,
    Int,
    Long,
    List<VirtualTouchpadController.TouchPoint>,
  ) -> Unit = { _, _, _, _ -> }
  var surfaceViewWindowOffsetProvider: () -> Pair<Float, Float> = { 0f to 0f }
  var onDragStart: (TouchpadMouseButtonRouter.ButtonId) -> Unit = {}
  var onDragDelta: (TouchpadMouseButtonRouter.ButtonId, Float, Float) -> Unit = { _, _, _ -> }
  var onDragEnd: (TouchpadMouseButtonRouter.ButtonId) -> Unit = {}
  var onVisualStateChanged: (
    TouchpadMouseButtonRouter.ButtonVisualState,
    TouchpadMouseButtonRouter.ButtonVisualState,
  ) -> Unit = { _, _ -> }
}

private class TouchpadMouseOverlayDragTracker {
  var activeButton: TouchpadMouseButtonRouter.ButtonId? = null
  var leftPx: Float = 0f
  var topPx: Float = 0f
}

private class TouchpadMouseOverlayTouchView(
  context: Context,
  private val overlayRegistry: OverlayBoundsRegistry,
  private val router: TouchpadMouseButtonRouter,
) : View(context) {
  init {
    isFocusable = false
    isFocusableInTouchMode = false
    isClickable = false
    setWillNotDraw(true)
  }

  @SuppressLint("ClickableViewAccessibility")
  override fun onTouchEvent(event: MotionEvent): Boolean {
    if (event.isFromSource(InputDevice.SOURCE_MOUSE)) {
      return false
    }
    if (event.pointerCount > 0 && event.getToolType(0) == MotionEvent.TOOL_TYPE_MOUSE) {
      return false
    }
    val action = when (event.actionMasked) {
      MotionEvent.ACTION_DOWN -> VirtualTouchpadController.TouchAction.DOWN
      MotionEvent.ACTION_POINTER_DOWN -> VirtualTouchpadController.TouchAction.POINTER_DOWN
      MotionEvent.ACTION_MOVE -> VirtualTouchpadController.TouchAction.MOVE
      MotionEvent.ACTION_POINTER_UP -> VirtualTouchpadController.TouchAction.POINTER_UP
      MotionEvent.ACTION_UP -> VirtualTouchpadController.TouchAction.UP
      MotionEvent.ACTION_CANCEL -> VirtualTouchpadController.TouchAction.CANCEL
      else -> return false
    }
    val count = event.pointerCount
    val loc = IntArray(2)
    getLocationInWindow(loc)
    val pointers = ArrayList<TouchpadMouseButtonRouter.RawPointer>(count)
    for (i in 0 until count) {
      pointers.add(
        TouchpadMouseButtonRouter.RawPointer(
          id = event.getPointerId(i),
          xPx = loc[0] + event.getX(i),
          yPx = loc[1] + event.getY(i),
        )
      )
    }
    if (action == VirtualTouchpadController.TouchAction.DOWN && count > 0) {
      val marginPx = 4f * resources.displayMetrics.density
      if (
        overlayRegistry.containsExcluding(
          windowX = pointers[0].xPx,
          windowY = pointers[0].yPx,
          marginPx = marginPx,
          excludedKeys = MOUSE_BUTTON_OVERLAY_KEYS,
        )
      ) {
        return false
      }
    }
    val actionIdx = event.actionIndex.coerceIn(0, (count - 1).coerceAtLeast(0))
    val changedId = if (count > 0) event.getPointerId(actionIdx) else -1
    router.onTouchFrame(
      action = action,
      changedPointerId = changedId,
      eventTimeMs = event.eventTime,
      pointers = pointers,
    )
    return true
  }
}

@Composable
private fun TouchpadMouseButtonsOverlay(
  overlayRegistry: OverlayBoundsRegistry,
  onSendMouseButton: (RdpMouseButton, Boolean) -> Unit,
  onSetExternalPrimaryButtonHeld: (Boolean) -> Unit,
  onDispatchExternalTouchpadFrame: (
    VirtualTouchpadController.TouchAction,
    Int,
    Long,
    List<VirtualTouchpadController.TouchPoint>,
  ) -> Unit,
  surfaceViewWindowOffsetProvider: () -> Pair<Float, Float>,
) {
  val context = LocalContext.current
  val density = LocalDensity.current.density
  val touchSlopPx = remember(context) { ViewConfiguration.get(context).scaledTouchSlop.toFloat() }
  val uiPrefs = remember(context) {
    context.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }

  var leftXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(KEY_MOUSE_LEFT_X_FRACTION, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var leftYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(KEY_MOUSE_LEFT_Y_FRACTION, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var rightXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(KEY_MOUSE_RIGHT_X_FRACTION, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var rightYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(KEY_MOUSE_RIGHT_Y_FRACTION, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var activeDragButton by remember { mutableStateOf<TouchpadMouseButtonRouter.ButtonId?>(null) }
  var anchorButton by remember { mutableStateOf(TouchpadMouseButtonRouter.ButtonId.LEFT) }
  var leftVisualState by remember { mutableStateOf(TouchpadMouseButtonRouter.ButtonVisualState.IDLE) }
  var rightVisualState by remember { mutableStateOf(TouchpadMouseButtonRouter.ButtonVisualState.IDLE) }

  val leftBounds = remember { WindowCircleBounds() }
  val rightBounds = remember { WindowCircleBounds() }
  val bridge = remember { TouchpadMouseOverlayBridge() }
  val dragTracker = remember { TouchpadMouseOverlayDragTracker() }
  val mainHandler = remember { Handler(Looper.getMainLooper()) }
  val overlayViewHolder = remember { arrayOfNulls<View>(1) }

  val routerAndRunnable = remember(density, touchSlopPx) {
    lateinit var router: TouchpadMouseButtonRouter
    val timeoutRunnable = Runnable {
      router.onLongPressTimeout(SystemClock.uptimeMillis())
    }
    router = TouchpadMouseButtonRouter(
      density = density,
      touchSlopPx = touchSlopPx,
      sink = object : TouchpadMouseButtonRouter.Sink {
        override fun hitTestButton(
          windowXPx: Float,
          windowYPx: Float,
        ): TouchpadMouseButtonRouter.ButtonId? {
          val slopPx = 2f * density
          return when {
            leftBounds.contains(windowXPx, windowYPx, slopPx) -> TouchpadMouseButtonRouter.ButtonId.LEFT
            rightBounds.contains(windowXPx, windowYPx, slopPx) -> TouchpadMouseButtonRouter.ButtonId.RIGHT
            else -> null
          }
        }

        override fun sendMouseButton(button: RdpMouseButton, isDown: Boolean) {
          bridge.onSendMouseButton(button, isDown)
        }

        override fun setExternalPrimaryButtonHeld(held: Boolean) {
          bridge.onSetExternalPrimaryHeld(held)
        }

        override fun sendCanvasTouch(
          action: VirtualTouchpadController.TouchAction,
          changedPointerId: Int,
          eventTimeMs: Long,
          pointers: List<VirtualTouchpadController.TouchPoint>,
        ) {
          val (svOffX, svOffY) = bridge.surfaceViewWindowOffsetProvider()
          val translated = if (svOffX == 0f && svOffY == 0f) {
            pointers
          } else {
            pointers.map { pt ->
              VirtualTouchpadController.TouchPoint(
                id = pt.id,
                xPx = pt.xPx - svOffX,
                yPx = pt.yPx - svOffY,
              )
            }
          }
          bridge.onDispatchCanvas(action, changedPointerId, eventTimeMs, translated)
        }

        override fun onVisualStateChanged(
          leftState: TouchpadMouseButtonRouter.ButtonVisualState,
          rightState: TouchpadMouseButtonRouter.ButtonVisualState,
        ) {
          bridge.onVisualStateChanged(leftState, rightState)
        }

        override fun onRepositionReady(button: TouchpadMouseButtonRouter.ButtonId) {
          overlayViewHolder[0]?.performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
        }

        override fun onDragStart(button: TouchpadMouseButtonRouter.ButtonId) {
          bridge.onDragStart(button)
        }

        override fun onDragDelta(
          button: TouchpadMouseButtonRouter.ButtonId,
          dxPx: Float,
          dyPx: Float,
        ) {
          bridge.onDragDelta(button, dxPx, dyPx)
        }

        override fun onDragEnd(button: TouchpadMouseButtonRouter.ButtonId) {
          bridge.onDragEnd(button)
        }

        override fun scheduleLongPressCheck(delayMs: Long) {
          mainHandler.removeCallbacks(timeoutRunnable)
          mainHandler.postDelayed(timeoutRunnable, delayMs)
        }

        override fun cancelLongPressCheck() {
          mainHandler.removeCallbacks(timeoutRunnable)
        }
      },
    )
    router to timeoutRunnable
  }
  val router = routerAndRunnable.first
  val timeoutRunnable = routerAndRunnable.second

  bridge.onSendMouseButton = onSendMouseButton
  bridge.onSetExternalPrimaryHeld = onSetExternalPrimaryButtonHeld
  bridge.onDispatchCanvas = onDispatchExternalTouchpadFrame
  bridge.surfaceViewWindowOffsetProvider = surfaceViewWindowOffsetProvider
  bridge.onVisualStateChanged = { lState, rState ->
    leftVisualState = lState
    rightVisualState = rState
  }

  DisposableEffect(router) {
    onDispose {
      mainHandler.removeCallbacks(timeoutRunnable)
      router.reset()
      leftBounds.clear()
      rightBounds.clear()
    }
  }

  Box(modifier = Modifier.fillMaxSize()) {
    BoxWithConstraints(
      modifier = Modifier
        .fillMaxSize()
        .safeDrawingPadding(),
    ) {
      val localDensity = LocalDensity.current
      val containerWidthPx = with(localDensity) { maxWidth.toPx() }
      val containerHeightPx = with(localDensity) { maxHeight.toPx() }
      val buttonSizeDp = 42.dp
      val buttonSizePx = with(localDensity) { buttonSizeDp.toPx() }
      val edgeMarginPx = with(localDensity) { 8.dp.toPx() }
      val minGapPx = with(localDensity) { 10.dp.toPx() }
      val defaultGapPx = with(localDensity) { 16.dp.toPx() }
      val bottomOffsetPx = with(localDensity) { 56.dp.toPx() }

      val layout = resolveTouchpadMouseButtonsLayoutPx(
        containerWidthPx = containerWidthPx,
        containerHeightPx = containerHeightPx,
        buttonSizePx = buttonSizePx,
        edgeMarginPx = edgeMarginPx,
        minGapPx = minGapPx,
        defaultGapPx = defaultGapPx,
        bottomOffsetPx = bottomOffsetPx,
        leftXFraction = leftXFraction,
        leftYFraction = leftYFraction,
        rightXFraction = rightXFraction,
        rightYFraction = rightYFraction,
        anchorButton = activeDragButton ?: anchorButton,
      )
      val liveLayout = rememberUpdatedState(layout)

      bridge.onDragStart = { button ->
        val cur = liveLayout.value
        if (leftXFraction !in 0f..1f || leftYFraction !in 0f..1f) {
          val (xf, yf) = cur.bounds.pxToFraction(cur.leftPx.first, cur.leftPx.second, 0.42f, 0.92f)
          leftXFraction = xf
          leftYFraction = yf
        }
        if (rightXFraction !in 0f..1f || rightYFraction !in 0f..1f) {
          val (xf, yf) = cur.bounds.pxToFraction(cur.rightPx.first, cur.rightPx.second, 0.58f, 0.92f)
          rightXFraction = xf
          rightYFraction = yf
        }
        activeDragButton = button
        anchorButton = button
        dragTracker.activeButton = button
        val startPx = if (button == TouchpadMouseButtonRouter.ButtonId.LEFT) cur.leftPx else cur.rightPx
        dragTracker.leftPx = startPx.first
        dragTracker.topPx = startPx.second
      }

      bridge.onDragDelta = { button, dxPx, dyPx ->
        val cur = liveLayout.value
        if (dragTracker.activeButton != button) {
          dragTracker.activeButton = button
          val startPx = if (button == TouchpadMouseButtonRouter.ButtonId.LEFT) cur.leftPx else cur.rightPx
          dragTracker.leftPx = startPx.first
          dragTracker.topPx = startPx.second
        }
        dragTracker.leftPx = (dragTracker.leftPx + dxPx).coerceIn(cur.bounds.minX, cur.bounds.maxX)
        dragTracker.topPx = (dragTracker.topPx + dyPx).coerceIn(cur.bounds.minY, cur.bounds.maxY)
        val (targetXf, targetYf) = cur.bounds.pxToFraction(dragTracker.leftPx, dragTracker.topPx)
        val resolved = resolveTouchpadMouseButtonsLayoutPx(
          containerWidthPx = containerWidthPx,
          containerHeightPx = containerHeightPx,
          buttonSizePx = buttonSizePx,
          edgeMarginPx = edgeMarginPx,
          minGapPx = minGapPx,
          defaultGapPx = defaultGapPx,
          bottomOffsetPx = bottomOffsetPx,
          leftXFraction = if (button == TouchpadMouseButtonRouter.ButtonId.LEFT) targetXf else leftXFraction,
          leftYFraction = if (button == TouchpadMouseButtonRouter.ButtonId.LEFT) targetYf else leftYFraction,
          rightXFraction = if (button == TouchpadMouseButtonRouter.ButtonId.RIGHT) targetXf else rightXFraction,
          rightYFraction = if (button == TouchpadMouseButtonRouter.ButtonId.RIGHT) targetYf else rightYFraction,
          anchorButton = button,
        )
        val (lXf, lYf) = resolved.bounds.pxToFraction(
          resolved.leftPx.first,
          resolved.leftPx.second,
          leftXFraction.coerceIn(0f, 1f),
          leftYFraction.coerceIn(0f, 1f),
        )
        val (rXf, rYf) = resolved.bounds.pxToFraction(
          resolved.rightPx.first,
          resolved.rightPx.second,
          rightXFraction.coerceIn(0f, 1f),
          rightYFraction.coerceIn(0f, 1f),
        )
        leftXFraction = lXf
        leftYFraction = lYf
        rightXFraction = rXf
        rightYFraction = rYf
      }

      bridge.onDragEnd = { button ->
        if (activeDragButton == button) {
          activeDragButton = null
        }
        if (dragTracker.activeButton == button) {
          dragTracker.activeButton = null
        }
        if (leftXFraction in 0f..1f && leftYFraction in 0f..1f && rightXFraction in 0f..1f && rightYFraction in 0f..1f) {
          uiPrefs.edit()
            .putFloat(KEY_MOUSE_LEFT_X_FRACTION, leftXFraction)
            .putFloat(KEY_MOUSE_LEFT_Y_FRACTION, leftYFraction)
            .putFloat(KEY_MOUSE_RIGHT_X_FRACTION, rightXFraction)
            .putFloat(KEY_MOUSE_RIGHT_Y_FRACTION, rightYFraction)
            .apply()
        }
      }

      val isAnyDragging = activeDragButton != null
      TouchpadMouseButtonCircle(
        buttonId = TouchpadMouseButtonRouter.ButtonId.LEFT,
        targetLeftPx = layout.leftPx.first,
        targetTopPx = layout.leftPx.second,
        isAnyButtonDragging = isAnyDragging,
        visualState = leftVisualState,
        iconRes = R.drawable.ic_mouse_left,
        contentDescription = "鼠标左键",
        overlayKey = OVERLAY_KEY_MOUSE_LEFT,
        overlayRegistry = overlayRegistry,
        boundsHolder = leftBounds,
      )
      TouchpadMouseButtonCircle(
        buttonId = TouchpadMouseButtonRouter.ButtonId.RIGHT,
        targetLeftPx = layout.rightPx.first,
        targetTopPx = layout.rightPx.second,
        isAnyButtonDragging = isAnyDragging,
        visualState = rightVisualState,
        iconRes = R.drawable.ic_mouse_right,
        contentDescription = "鼠标右键",
        overlayKey = OVERLAY_KEY_MOUSE_RIGHT,
        overlayRegistry = overlayRegistry,
        boundsHolder = rightBounds,
      )
    }

    AndroidView(
      modifier = Modifier.fillMaxSize(),
      factory = { ctx ->
        TouchpadMouseOverlayTouchView(
          context = ctx,
          overlayRegistry = overlayRegistry,
          router = router,
        ).also { overlayViewHolder[0] = it }
      },
      onRelease = { view ->
        if (overlayViewHolder[0] === view) {
          overlayViewHolder[0] = null
        }
      },
    )
  }
}

@Composable
private fun TouchpadMouseButtonCircle(
  buttonId: TouchpadMouseButtonRouter.ButtonId,
  targetLeftPx: Float,
  targetTopPx: Float,
  isAnyButtonDragging: Boolean,
  visualState: TouchpadMouseButtonRouter.ButtonVisualState,
  iconRes: Int,
  contentDescription: String,
  overlayKey: String,
  overlayRegistry: OverlayBoundsRegistry,
  boundsHolder: WindowCircleBounds,
) {
  val targetOffset = IntOffset(targetLeftPx.roundToInt(), targetTopPx.roundToInt())
  val animOffset = remember(buttonId) { Animatable(targetOffset, IntOffset.VectorConverter) }
  LaunchedEffect(targetOffset, isAnyButtonDragging) {
    if (isAnyButtonDragging) {
      animOffset.snapTo(targetOffset)
    } else if (animOffset.value != targetOffset) {
      animOffset.animateTo(
        targetValue = targetOffset,
        animationSpec = spring(
          dampingRatio = Spring.DampingRatioNoBouncy,
          stiffness = Spring.StiffnessMediumLow,
        ),
      )
    }
  }
  val placedOffset = if (isAnyButtonDragging) targetOffset else animOffset.value

  val (containerColor, borderColor, borderWidthDp, scale) = when (visualState) {
    TouchpadMouseButtonRouter.ButtonVisualState.IDLE ->
      Tuple4(Color(0x943C3C44), Color(0x42FFFFFF), 1.dp, 1f)
    TouchpadMouseButtonRouter.ButtonVisualState.PRESSED ->
      Tuple4(Color(0xBD4B5263), Color(0xFF6B8BFF), 1.5.dp, 0.94f)
    TouchpadMouseButtonRouter.ButtonVisualState.REPOSITION_READY ->
      Tuple4(Color(0xCC4B5263), StatusWarning, 1.5.dp, 1.07f)
    TouchpadMouseButtonRouter.ButtonVisualState.DRAGGING ->
      Tuple4(Color(0xD94B5263), StatusWarning, 1.5.dp, 1.10f)
  }

  Box(
    modifier = Modifier
      .offset { placedOffset }
      .size(42.dp)
      .onGloballyPositioned { coords ->
        if (coords.isAttached) {
          val b = coords.boundsInWindow()
          boundsHolder.centerX = (b.left + b.right) * 0.5f
          boundsHolder.centerY = (b.top + b.bottom) * 0.5f
          boundsHolder.radiusPx = minOf(b.width, b.height) * 0.5f
        } else {
          boundsHolder.clear()
        }
      }
      .drawBehind {
        val buttonRadius = size.minDimension / 2f
        val outerRadius = buttonRadius + 4.dp.toPx()
        val rimStop = (buttonRadius / outerRadius).coerceIn(0.05f, 0.96f)
        drawCircle(
          brush = Brush.radialGradient(
            colorStops = arrayOf(
              0.0f to Color.Transparent,
              (rimStop - 0.02f).coerceAtLeast(0f) to Color.Transparent,
              rimStop to Color(0x36000000),
              1.0f to Color.Transparent,
            ),
            center = center,
            radius = outerRadius,
          ),
          radius = outerRadius,
          center = center,
        )
      },
  ) {
    Box(
      modifier = Modifier
        .fillMaxSize()
        .graphicsLayer {
          scaleX = scale
          scaleY = scale
        }
        .clip(CircleShape)
        .background(containerColor, CircleShape)
        .border(borderWidthDp, borderColor, CircleShape)
        .registerBlockingOverlay(overlayRegistry, overlayKey),
      contentAlignment = Alignment.Center,
    ) {
      Icon(
        painter = painterResource(id = iconRes),
        contentDescription = contentDescription,
        tint = Color.Unspecified,
        modifier = Modifier.size(22.dp),
      )
    }
  }
}

private data class Tuple4<A, B, C, D>(
  val first: A,
  val second: B,
  val third: C,
  val fourth: D,
)

@Composable
private fun DraggableSessionFloatingButtons(
  isConnected: Boolean,
  keyboardActive: Boolean,
  viewOnly: Boolean,
  accessoryBarHeightPx: Int = 0,
  accessoryRevealFraction: Float = 1f,
  overlayRegistry: OverlayBoundsRegistry,
  onOpenPanel: (anchorXFraction: Float, anchorYFraction: Float) -> Unit,
  onToggleKeyboard: () -> Unit,
) {
  val context = LocalContext.current
  val uiPrefs = remember(context) {
    context.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }
  val buttonBg = Color(0x943C3C44)
  val baseBorder = Color(0x42FFFFFF)
  // Keep video-overlay orbs legible on dark translucent glass even when the app uses light mode.
  val overlayIconTint = Color(0xFFF4F4F5)
  val overlayWarningColor = Color(0xFFF59E0B)
  val overlaySuccessColor = Color(0xFF34C759)

  var controlXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat("floating_control_btn_x_fraction", 1.0f).coerceIn(0f, 1f))
  }
  var controlYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat("floating_control_btn_y_fraction", 0.38f).coerceIn(0f, 1f))
  }
  var keyboardXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat("floating_keyboard_btn_x_fraction", 1.0f).coerceIn(0f, 1f))
  }
  var keyboardYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat("floating_keyboard_btn_y_fraction", 0.58f).coerceIn(0f, 1f))
  }
  var activeDragButton by remember { mutableStateOf<FloatingSessionButton?>(null) }
  var anchorButton by remember { mutableStateOf(FloatingSessionButton.CONTROL) }

  val insetDensity = LocalDensity.current
  val topAndHorizontalInsets = WindowInsets.displayCutout.only(
    WindowInsetsSides.Horizontal + WindowInsetsSides.Top,
  )
  val baseBottomInsetPx = WindowInsets.displayCutout.getBottom(insetDensity)
  val imeBottomPx = WindowInsets.ime.getBottom(insetDensity)
  val effectiveBottomInsetPx = resolveFloatingBottomInsetPx(
    baseBottomInsetPx = baseBottomInsetPx,
    imeBottomPx = imeBottomPx,
    accessoryBarHeightPx = accessoryBarHeightPx,
    accessoryRevealFraction = accessoryRevealFraction,
  )

  BoxWithConstraints(
    modifier = Modifier
      .fillMaxSize()
      .windowInsetsPadding(topAndHorizontalInsets)
      .padding(bottom = with(insetDensity) { effectiveBottomInsetPx.toDp() }),
  ) {
    val density = LocalDensity.current
    val containerWidthPx = with(density) { maxWidth.toPx() }
    val containerHeightPx = with(density) { maxHeight.toPx() }
    val buttonSizeDp = 42.dp
    val buttonSizePx = with(density) { buttonSizeDp.toPx() }
    val edgeMarginPx = with(density) { 8.dp.toPx() }
    val minGapPx = with(density) { 8.dp.toPx() }

    val layout = resolveFloatingSessionLayoutPx(
      containerWidthPx = containerWidthPx,
      containerHeightPx = containerHeightPx,
      buttonSizePx = buttonSizePx,
      edgeMarginPx = edgeMarginPx,
      minGapPx = minGapPx,
      controlXFraction = controlXFraction,
      controlYFraction = controlYFraction,
      keyboardXFraction = keyboardXFraction,
      keyboardYFraction = keyboardYFraction,
      keyboardVisible = !viewOnly,
      anchorButton = activeDragButton ?: anchorButton,
    )

    fun handleDragStart(button: FloatingSessionButton) {
      activeDragButton = button
      anchorButton = button
    }

    fun handleDragTo(button: FloatingSessionButton, targetXFraction: Float, targetYFraction: Float) {
      val resolved = resolveFloatingSessionLayoutPx(
        containerWidthPx = containerWidthPx,
        containerHeightPx = containerHeightPx,
        buttonSizePx = buttonSizePx,
        edgeMarginPx = edgeMarginPx,
        minGapPx = minGapPx,
        controlXFraction = if (button == FloatingSessionButton.CONTROL) targetXFraction else controlXFraction,
        controlYFraction = if (button == FloatingSessionButton.CONTROL) targetYFraction else controlYFraction,
        keyboardXFraction = if (button == FloatingSessionButton.KEYBOARD) targetXFraction else keyboardXFraction,
        keyboardYFraction = if (button == FloatingSessionButton.KEYBOARD) targetYFraction else keyboardYFraction,
        keyboardVisible = !viewOnly,
        anchorButton = button,
      )
      val (cXf, cYf) = resolved.bounds.pxToFraction(
        resolved.controlPx.first,
        resolved.controlPx.second,
        controlXFraction,
        controlYFraction,
      )
      val (kXf, kYf) = resolved.bounds.pxToFraction(
        resolved.keyboardPx.first,
        resolved.keyboardPx.second,
        keyboardXFraction,
        keyboardYFraction,
      )
      controlXFraction = cXf
      controlYFraction = cYf
      if (!viewOnly) {
        keyboardXFraction = kXf
        keyboardYFraction = kYf
      }
    }

    fun handleDragEnd(button: FloatingSessionButton) {
      if (activeDragButton == button) {
        activeDragButton = null
      }
      val editor = uiPrefs.edit()
        .putFloat("floating_control_btn_x_fraction", controlXFraction)
        .putFloat("floating_control_btn_y_fraction", controlYFraction)
      if (!viewOnly) {
        editor
          .putFloat("floating_keyboard_btn_x_fraction", keyboardXFraction)
          .putFloat("floating_keyboard_btn_y_fraction", keyboardYFraction)
      }
      editor.apply()
    }

    val isAnyDragging = activeDragButton != null

    DraggableFloatingIconButton(
      buttonId = FloatingSessionButton.CONTROL,
      bounds = layout.bounds,
      targetLeftPx = layout.controlPx.first,
      targetTopPx = layout.controlPx.second,
      isAnyButtonDragging = isAnyDragging,
      glyph = MinimalGlyph.CONTROL_PANEL,
      overlayKey = "control_button",
      overlayRegistry = overlayRegistry,
      containerColor = buttonBg,
      iconTint = if (isConnected) overlayIconTint else overlayWarningColor,
      borderColor = if (isConnected) baseBorder else overlayWarningColor.copy(alpha = 0.72f),
      onDragStart = { handleDragStart(FloatingSessionButton.CONTROL) },
      onDragTo = { xf, yf -> handleDragTo(FloatingSessionButton.CONTROL, xf, yf) },
      onDragEnd = { handleDragEnd(FloatingSessionButton.CONTROL) },
      onClick = {
        val (ax, ay) = layout.bounds.pxToFraction(
          layout.controlPx.first,
          layout.controlPx.second,
          controlXFraction,
          controlYFraction,
        )
        onOpenPanel(ax, ay)
      },
    )

    if (!viewOnly) {
      DraggableFloatingIconButton(
        buttonId = FloatingSessionButton.KEYBOARD,
        bounds = layout.bounds,
        targetLeftPx = layout.keyboardPx.first,
        targetTopPx = layout.keyboardPx.second,
        isAnyButtonDragging = isAnyDragging,
        glyph = MinimalGlyph.KEYBOARD,
        overlayKey = "keyboard_button",
        overlayRegistry = overlayRegistry,
        containerColor = buttonBg,
        iconTint = if (keyboardActive) overlaySuccessColor else overlayIconTint,
        borderColor = if (keyboardActive) overlaySuccessColor.copy(alpha = 0.85f) else baseBorder,
        onDragStart = { handleDragStart(FloatingSessionButton.KEYBOARD) },
        onDragTo = { xf, yf -> handleDragTo(FloatingSessionButton.KEYBOARD, xf, yf) },
        onDragEnd = { handleDragEnd(FloatingSessionButton.KEYBOARD) },
        onClick = onToggleKeyboard,
      )
    }
  }
}

@Composable
private fun DraggableFloatingIconButton(
  buttonId: FloatingSessionButton,
  bounds: FloatingButtonBoundsPx,
  targetLeftPx: Float,
  targetTopPx: Float,
  isAnyButtonDragging: Boolean,
  glyph: MinimalGlyph,
  overlayKey: String,
  overlayRegistry: OverlayBoundsRegistry,
  containerColor: Color,
  iconTint: Color,
  borderColor: Color,
  onDragStart: () -> Unit,
  onDragTo: (xFraction: Float, yFraction: Float) -> Unit,
  onDragEnd: () -> Unit,
  onClick: () -> Unit,
) {
  val touchSlop = LocalViewConfiguration.current.touchSlop
  val targetOffset = IntOffset(targetLeftPx.roundToInt(), targetTopPx.roundToInt())
  val animOffset = remember(buttonId) { Animatable(targetOffset, IntOffset.VectorConverter) }
  var lastStableBounds by remember(buttonId) { mutableStateOf(bounds) }
  val snapImmediate = shouldSnapFloatingButtonOffset(
    isAnyButtonDragging = isAnyButtonDragging,
    lastBounds = lastStableBounds,
    currentBounds = bounds,
  )
  LaunchedEffect(targetOffset, bounds, isAnyButtonDragging) {
    if (shouldSnapFloatingButtonOffset(isAnyButtonDragging, lastStableBounds, bounds)) {
      animOffset.snapTo(targetOffset)
      lastStableBounds = bounds
    } else if (animOffset.value != targetOffset) {
      animOffset.animateTo(
        targetValue = targetOffset,
        animationSpec = spring(
          dampingRatio = Spring.DampingRatioNoBouncy,
          stiffness = Spring.StiffnessMediumLow,
        ),
      )
    }
  }
  val placedOffset = if (snapImmediate) targetOffset else animOffset.value

  val livePlacedLeftPx = rememberUpdatedState(placedOffset.x.toFloat())
  val livePlacedTopPx = rememberUpdatedState(placedOffset.y.toFloat())
  val liveBounds = rememberUpdatedState(bounds)
  val liveOnDragStart = rememberUpdatedState(onDragStart)
  val liveOnDragTo = rememberUpdatedState(onDragTo)
  val liveOnDragEnd = rememberUpdatedState(onDragEnd)
  val liveOnClick = rememberUpdatedState(onClick)

  Box(
    modifier = Modifier
      .offset { placedOffset }
      .size(42.dp)
      .drawBehind {
        // Draw a pure circular outer halo outside the translucent rim instead of Surface shadowElevation,
        // whose 8-sided Skia spot-shadow polygon bleeds through semi-transparent circles.
        val buttonRadius = size.minDimension / 2f
        val outerRadius = buttonRadius + 4.dp.toPx()
        val rimStop = (buttonRadius / outerRadius).coerceIn(0.05f, 0.96f)
        drawCircle(
          brush = Brush.radialGradient(
            colorStops = arrayOf(
              0.0f to Color.Transparent,
              (rimStop - 0.02f).coerceAtLeast(0f) to Color.Transparent,
              rimStop to Color(0x36000000),
              1.0f to Color.Transparent,
            ),
            center = center,
            radius = outerRadius,
          ),
          radius = outerRadius,
          center = center,
        )
      },
  ) {
    Surface(
      modifier = Modifier
        .fillMaxSize()
        .registerBlockingOverlay(overlayRegistry, overlayKey)
        .pointerInput(touchSlop, buttonId) {
          while (currentCoroutineContext().isActive) {
            var didDrag = false
            var shouldTap = false
            try {
              awaitPointerEventScope {
                val down = awaitFirstDown(requireUnconsumed = false)
                down.consume()
                val startParentX = livePlacedLeftPx.value + down.position.x
                val startParentY = livePlacedTopPx.value + down.position.y
                var prevParentX = startParentX
                var prevParentY = startParentY
                var trackedLeftPx = livePlacedLeftPx.value
                var trackedTopPx = livePlacedTopPx.value
                var insideOnRelease = true

                while (true) {
                  val event = awaitPointerEvent()
                  val change = event.changes.firstOrNull { it.id == down.id } ?: event.changes.firstOrNull()
                  if (change == null) break
                  val parentX = livePlacedLeftPx.value + change.position.x
                  val parentY = livePlacedTopPx.value + change.position.y
                  if (!change.pressed) {
                    insideOnRelease =
                      change.position.x in -touchSlop..(size.width + touchSlop) &&
                        change.position.y in -touchSlop..(size.height + touchSlop)
                    change.consume()
                    break
                  }
                  if (!didDrag && hypot((parentX - startParentX).toDouble(), (parentY - startParentY).toDouble()) > touchSlop) {
                    didDrag = true
                    liveOnDragStart.value()
                  }
                  if (didDrag) {
                    val dx = parentX - prevParentX
                    val dy = parentY - prevParentY
                    if (dx != 0f || dy != 0f) {
                      val b = liveBounds.value
                      trackedLeftPx = (trackedLeftPx + dx).coerceIn(b.minX, b.maxX)
                      trackedTopPx = (trackedTopPx + dy).coerceIn(b.minY, b.maxY)
                      val (xf, yf) = b.pxToFraction(trackedLeftPx, trackedTopPx)
                      liveOnDragTo.value(xf, yf)
                    }
                    change.consume()
                  }
                  prevParentX = parentX
                  prevParentY = parentY
                }

                shouldTap = !didDrag && insideOnRelease
              }
            } finally {
              if (didDrag) {
                liveOnDragEnd.value()
              }
            }

            if (!didDrag && shouldTap) {
              liveOnClick.value()
            }
          }
        },
      shape = CircleShape,
      color = containerColor,
      border = BorderStroke(1.dp, borderColor),
      shadowElevation = 0.dp,
    ) {
      Box(
        modifier = Modifier.fillMaxSize(),
        contentAlignment = Alignment.Center,
      ) {
        MinimalVectorIcon(
          glyph = glyph,
          tint = iconTint,
          modifier = Modifier.size(21.dp),
        )
      }
    }
  }
}

@Composable
private fun AndroidQuickNavBar(
  modifier: Modifier = Modifier,
  collapsed: Boolean,
  onLeftSide: Boolean,
  onSendNav: (Int) -> Unit,
  onToggleSide: () -> Unit,
  onToggleCollapsed: () -> Unit,
) {
  val view = LocalView.current
  val glassBg = Color(0xD6101218)
  val borderCol = Color.White.copy(alpha = 0.16f)
  val fgCol = Color(0xFFF3F4F6)
  val subFgCol = Color(0xFFB4B9C4)

  if (collapsed) {
    Surface(
      modifier = modifier
        .width(26.dp)
        .clickable {
          view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
          onToggleCollapsed()
        },
      shape = RoundedCornerShape(13.dp),
      color = glassBg,
      border = BorderStroke(1.dp, borderCol),
      shadowElevation = 6.dp,
    ) {
      Column(
        modifier = Modifier.padding(vertical = 10.dp, horizontal = 3.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(4.dp),
      ) {
        Text(
          text = if (onLeftSide) "›" else "‹",
          style = MaterialTheme.typography.labelSmall,
          fontWeight = FontWeight.Bold,
          color = fgCol,
        )
        Text(
          text = "导\n航",
          style = TextStyle(fontSize = 10.sp, lineHeight = 12.sp, fontWeight = FontWeight.Medium),
          color = subFgCol,
        )
      }
    }
    return
  }

  Surface(
    modifier = modifier.width(50.dp),
    shape = RoundedCornerShape(18.dp),
    color = glassBg,
    border = BorderStroke(1.dp, borderCol),
    shadowElevation = 8.dp,
  ) {
    Column(
      modifier = Modifier.padding(horizontal = 4.dp, vertical = 7.dp),
      horizontalAlignment = Alignment.CenterHorizontally,
      verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
      val navItems = listOf(
        Triple("返回", DirectStreamProtocol.SPECIAL_ANDROID_BACK, 0),
        Triple("桌面", DirectStreamProtocol.SPECIAL_ANDROID_HOME, 1),
        Triple("任务", DirectStreamProtocol.SPECIAL_ANDROID_RECENTS, 2),
        Triple("通知", DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS, 3),
      )
      navItems.forEach { (label, action, iconKind) ->
        Column(
          modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .clickable {
              view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
              onSendNav(action)
            }
            .padding(vertical = 5.dp),
          horizontalAlignment = Alignment.CenterHorizontally,
          verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
          Canvas(modifier = Modifier.size(16.dp)) {
            val s = size.minDimension
            val strokePx = 1.65.dp.toPx()
            val stroke = Stroke(width = strokePx, cap = StrokeCap.Round, join = StrokeJoin.Round)
            when (iconKind) {
              0 -> { // Back triangle
                val p = Path().apply {
                  moveTo(s * 0.72f, s * 0.16f)
                  lineTo(s * 0.22f, s * 0.50f)
                  lineTo(s * 0.72f, s * 0.84f)
                  close()
                }
                drawPath(p, color = fgCol, style = stroke)
              }
              1 -> { // Home circle
                drawCircle(
                  color = fgCol,
                  radius = s * 0.34f,
                  center = Offset(s * 0.5f, s * 0.5f),
                  style = stroke,
                )
              }
              2 -> { // Recents square
                drawRoundRect(
                  color = fgCol,
                  topLeft = Offset(s * 0.2f, s * 0.2f),
                  size = androidx.compose.ui.geometry.Size(s * 0.6f, s * 0.6f),
                  cornerRadius = androidx.compose.ui.geometry.CornerRadius(2.5.dp.toPx()),
                  style = stroke,
                )
              }
              else -> { // Notifications shade lines
                drawLine(fgCol, Offset(s * 0.16f, s * 0.24f), Offset(s * 0.84f, s * 0.24f), strokeWidth = strokePx, cap = StrokeCap.Round)
                drawLine(fgCol, Offset(s * 0.26f, s * 0.52f), Offset(s * 0.74f, s * 0.52f), strokeWidth = strokePx, cap = StrokeCap.Round)
                drawLine(fgCol, Offset(s * 0.38f, s * 0.78f), Offset(s * 0.62f, s * 0.78f), strokeWidth = strokePx, cap = StrokeCap.Round)
              }
            }
          }
          Text(
            text = label,
            style = TextStyle(fontSize = 9.sp, fontWeight = FontWeight.Medium),
            color = subFgCol,
            maxLines = 1,
            softWrap = false,
          )
        }
      }

      HorizontalDivider(
        modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp),
        color = borderCol,
      )

      Column(
        modifier = Modifier
          .fillMaxWidth()
          .clip(RoundedCornerShape(10.dp))
          .clickable {
            view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
            onToggleSide()
          }
          .padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
      ) {
        Text(
          text = "⇄ 换边",
          style = TextStyle(fontSize = 9.sp, fontWeight = FontWeight.Medium),
          color = subFgCol,
          maxLines = 1,
          softWrap = false,
        )
      }

      Column(
        modifier = Modifier
          .fillMaxWidth()
          .clip(RoundedCornerShape(10.dp))
          .clickable {
            view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
            onToggleCollapsed()
          }
          .padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
      ) {
        Text(
          text = if (onLeftSide) "‹ 收起" else "收起 ›",
          style = TextStyle(fontSize = 9.sp, fontWeight = FontWeight.Medium),
          color = subFgCol,
          maxLines = 1,
          softWrap = false,
        )
      }
    }
  }
}

@Composable
private fun SoftKeyboardAccessoryBar(
  modifier: Modifier = Modifier,
  heldModifiers: SoftKeyboardHeldModifiers,
  isMacOsHost: Boolean = false,
  isAndroidHost: Boolean = false,
  controller: AccessoryKeyController,
  composingPreview: String,
  customShortcuts: List<CustomShortcutItem>,
  canPanUp: Boolean,
  canPanDown: Boolean,
  onManualPanUp: () -> Unit,
  onManualPanDown: () -> Unit,
  onSendAndroidNav: (Int) -> Unit = {},
  onOpenShortcutEditor: () -> Unit,
  onSyncClipboard: () -> Unit,
  onDismissKeyboard: () -> Unit,
) {
  DisposableEffect(controller) {
    onDispose {
      controller.releaseAll()
    }
  }

  val androidShortcuts = remember {
    listOf(
      "全选" to AccessoryKeyAction.KeyChord(listOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_A)),
      "复制" to AccessoryKeyAction.KeyChord(listOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_C)),
      "粘贴" to AccessoryKeyAction.KeyChord(listOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_V)),
      "撤回" to AccessoryKeyAction.KeyChord(listOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_Z)),
    )
  }
  val modifierKeys = remember(isMacOsHost) {
    listOfNotNull(
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)?.let {
        Triple(KeyEvent.KEYCODE_CTRL_LEFT, "Ctrl", it)
      },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)?.let {
        Triple(KeyEvent.KEYCODE_ALT_LEFT, if (isMacOsHost) "Opt" else "Alt", it)
      },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)?.let {
        Triple(KeyEvent.KEYCODE_META_LEFT, if (isMacOsHost) "Cmd" else "Win", it)
      },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)?.let {
        Triple(KeyEvent.KEYCODE_SHIFT_LEFT, "Shift", it)
      },
    )
  }
  val quickKeys = remember {
    listOfNotNull(
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ESCAPE)?.let { "Esc" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_TAB)?.let { "Tab" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_FORWARD_DEL)?.let { "Del" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_LEFT)?.let { "←" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_UP)?.let { "↑" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_DOWN)?.let { "↓" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_RIGHT)?.let { "→" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ENTER)?.let { "Enter" to it },
    )
  }
  val androidQuickKeys = remember {
    listOfNotNull(
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_LEFT)?.let { "←" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_UP)?.let { "↑" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_DOWN)?.let { "↓" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_RIGHT)?.let { "→" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_FORWARD_DEL)?.let { "Del" to it },
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ENTER)?.let { "Enter" to it },
    )
  }

  // Follow the OS dark/light mode so the docked shortcut bar always matches the system IME keyboard.
  LdqRemoteTheme(themeMode = AppThemeMode.SYSTEM) {
    Surface(
      modifier = modifier.fillMaxWidth(),
      color = if (LocalLdqPalette.current.isLight) SurfaceBase.copy(alpha = 0.97f) else Color(0xF5111116),
      border = BorderStroke(1.dp, HairlineBorder),
    ) {
      Row(
        modifier = Modifier
          .fillMaxWidth()
          .padding(horizontal = 8.dp, vertical = 5.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        val accessoryScrollState = rememberScrollState()
        Row(
          modifier = Modifier
            .weight(1f)
            .mouseHorizontalScroll(accessoryScrollState)
            .horizontalScroll(accessoryScrollState),
          horizontalArrangement = Arrangement.spacedBy(5.dp),
          verticalAlignment = Alignment.CenterVertically,
        ) {
          if (composingPreview.isNotBlank()) {
            MinimalTag(text = "拼: $composingPreview", textColor = StatusWarning)
          }
          if (isAndroidHost) {
            ImeBarChip(
              label = "返回",
              selected = false,
              onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_BACK) },
            )
            ImeBarChip(
              label = "桌面",
              selected = false,
              onClick = { onSendAndroidNav(DirectStreamProtocol.SPECIAL_ANDROID_HOME) },
            )
            Box(
              modifier = Modifier
                .width(1.dp)
                .height(16.dp)
                .background(HairlineBorder),
            )
            androidShortcuts.forEach { (label, action) ->
              ImeKeyboardKeyCap(
                label = label,
                action = action,
                controller = controller,
              )
            }
            Box(
              modifier = Modifier
                .width(1.dp)
                .height(16.dp)
                .background(HairlineBorder),
            )
            androidQuickKeys.forEach { (label, scancode) ->
              ImeKeyboardKeyCap(
                label = label,
                action = AccessoryKeyAction.HardwareKey(scancode),
                controller = controller,
              )
            }
            ImeBarChip(
              label = "发送剪贴板",
              selected = false,
              onClick = onSyncClipboard,
            )
          } else {
            modifierKeys.forEach { (keyCode, label, scancode) ->
              val held = when (keyCode) {
                KeyEvent.KEYCODE_CTRL_LEFT -> heldModifiers.ctrl
                KeyEvent.KEYCODE_ALT_LEFT -> heldModifiers.alt
                KeyEvent.KEYCODE_META_LEFT -> heldModifiers.win
                KeyEvent.KEYCODE_SHIFT_LEFT -> heldModifiers.shift
                else -> false
              }
              ImeKeyboardKeyCap(
                label = label,
                action = AccessoryKeyAction.HardwareKey(scancode, repeatable = false),
                controller = controller,
                isModifierKey = true,
                modifierHeld = held,
              )
            }
            Box(
              modifier = Modifier
                .width(1.dp)
                .height(16.dp)
                .background(HairlineBorder),
            )
            customShortcuts.forEach { item ->
              key(item.id) {
                val action = remember(item) { AccessoryKeyAction.fromCustomShortcut(item) }
                if (action != null) {
                  ImeKeyboardKeyCap(
                    label = item.label,
                    action = action,
                    controller = controller,
                  )
                }
              }
            }
            ImeBarChip(
              label = "+ 定制",
              selected = false,
              textColor = StatusSuccess,
              borderColor = StatusSuccess.copy(alpha = 0.5f),
              onClick = onOpenShortcutEditor,
            )
            Box(
              modifier = Modifier
                .width(1.dp)
                .height(16.dp)
                .background(HairlineBorder),
            )
            quickKeys.forEach { (label, scancode) ->
              ImeKeyboardKeyCap(
                label = label,
                action = AccessoryKeyAction.HardwareKey(scancode),
                controller = controller,
              )
            }
            ImeBarChip(
              label = "发送剪贴板",
              selected = false,
              onClick = onSyncClipboard,
            )
          }
        }
        Spacer(modifier = Modifier.width(6.dp))
        Box(
          modifier = Modifier
            .width(1.dp)
            .height(16.dp)
            .background(HairlineBorder),
        )
        Spacer(modifier = Modifier.width(6.dp))
        ImeBarChip(
          label = "画面▲",
          selected = false,
          enabled = canPanUp,
          textColor = if (canPanUp) TextPrimary else TextMuted,
          borderColor = if (canPanUp) BorderStrong else HairlineBorder,
          onClick = onManualPanUp,
        )
        Spacer(modifier = Modifier.width(4.dp))
        ImeBarChip(
          label = "画面▼",
          selected = false,
          enabled = canPanDown,
          textColor = if (canPanDown) TextPrimary else TextMuted,
          borderColor = if (canPanDown) BorderStrong else HairlineBorder,
          onClick = onManualPanDown,
        )
        Spacer(modifier = Modifier.width(6.dp))
        ImeBarChip(
          label = "收起",
          selected = false,
          textColor = StatusWarning,
          borderColor = StatusWarning.copy(alpha = 0.55f),
          onClick = onDismissKeyboard,
        )
      }
    }
  }
}

@Composable
private fun ImeKeyboardKeyCap(
  label: String,
  action: AccessoryKeyAction,
  controller: AccessoryKeyController,
  isModifierKey: Boolean = false,
  modifierHeld: Boolean = false,
  enabled: Boolean = true,
) {
  val view = LocalView.current
  val viewConfig = LocalViewConfiguration.current
  val currentAction by rememberUpdatedState(action)
  val currentController by rememberUpdatedState(controller)
  var isFingerDown by remember { mutableStateOf(false) }
  var activeToken by remember { mutableLongStateOf(-1L) }

  DisposableEffect(controller, action) {
    onDispose {
      val token = activeToken
      if (token > 0L) {
        activeToken = -1L
        isFingerDown = false
        controller.cancelPending(token)
        controller.completeReleaseOrTap(token)
      }
    }
  }

  val gestureModifier = Modifier.pointerInput(controller, action, enabled) {
    if (!enabled) return@pointerInput
    coroutineScope {
      awaitPointerEventScope {
        while (true) {
          val firstEvent = awaitPointerEvent(PointerEventPass.Main)
          val downChange = firstEvent.changes.firstOrNull { it.changedToDown() && !it.isConsumed }
            ?: continue
          val pointerId = downChange.id
          val downPos = downChange.position
          val slop = viewConfig.touchSlop
          val token = currentController.beginPending(currentAction) {
            view.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
          }
          activeToken = token
          isFingerDown = true

          val holdJob = launch {
            delay(AccessoryKeyTiming.HOLD_COMMIT_DELAY_MS)
            if (currentController.commitHold(token)) {
              val repeatRemaining = (
                AccessoryKeyTiming.REPEAT_INITIAL_DELAY_MS -
                  AccessoryKeyTiming.HOLD_COMMIT_DELAY_MS
                ).coerceAtLeast(0L)
              delay(repeatRemaining)
              while (isActive) {
                if (!currentController.repeatTick(token)) break
                delay(AccessoryKeyTiming.REPEAT_INTERVAL_MS)
              }
            }
          }

          var scrolledAway = false
          var liftedCleanly = false
          try {
            while (true) {
              val event = awaitPointerEvent(PointerEventPass.Main)
              val change = event.changes.firstOrNull { it.id == pointerId } ?: break
              val committed = currentController.isTokenCommitted(token)
              if (!change.pressed || change.changedToUpIgnoreConsumed()) {
                if (committed || !change.isConsumed) {
                  change.consume()
                  liftedCleanly = true
                }
                break
              }

              if (committed) {
                change.consume()
              } else {
                val dx = abs(change.position.x - downPos.x)
                val dy = abs(change.position.y - downPos.y)
                if (change.isConsumed || dx > slop || dy > slop * 2.5f) {
                  scrolledAway = true
                  currentController.cancelPending(token)
                  isFingerDown = false
                  holdJob.cancel()
                  break
                }
              }
            }
          } finally {
            holdJob.cancel()
            activeToken = -1L
            isFingerDown = false
            val committedAfterWait = currentController.isTokenCommitted(token)
            when {
              committedAfterWait || liftedCleanly -> {
                if (!scrolledAway || committedAfterWait) {
                  currentController.completeReleaseOrTap(token)
                } else {
                  currentController.cancelPending(token)
                }
              }
              else -> {
                currentController.cancelPending(token)
              }
            }
          }
        }
      }
    }
  }

  val downVisual = isFingerDown || (isModifierKey && modifierHeld)
  val isLightTheme = LocalLdqPalette.current.isLight
  val shape = RoundedCornerShape(7.dp)
  val skirtColor = if (isLightTheme) {
    when {
      downVisual && isModifierKey -> Color(0xFFBBF7D0)
      downVisual -> Color(0xFFC7CDD8)
      else -> Color(0xFFD5DAE3)
    }
  } else {
    when {
      downVisual && isModifierKey -> Color(0xFF154524)
      downVisual -> Color(0xFF161822)
      else -> Color(0xFF0A0A0E)
    }
  }
  val skirtBorderColor = when {
    downVisual && isModifierKey -> StatusSuccess.copy(alpha = 0.75f)
    downVisual -> AccentCool.copy(alpha = 0.55f)
    isLightTheme -> BorderStrong
    else -> Color(0xFF23242D)
  }
  val faceColor = if (isLightTheme) {
    when {
      downVisual && isModifierKey -> StatusSuccess.copy(alpha = 0.16f)
      downVisual -> Color(0xFFE5E7EB)
      isModifierKey -> Color(0xFFEEF0F5)
      else -> Color(0xFFFFFFFF)
    }
  } else {
    when {
      downVisual && isModifierKey -> StatusSuccess.copy(alpha = 0.24f)
      downVisual -> Color(0xFF333645)
      isModifierKey -> Color(0xFF1F212B)
      else -> Color(0xFF262834)
    }
  }
  val faceBorderColor = when {
    downVisual && isModifierKey -> StatusSuccess
    downVisual -> AccentCool.copy(alpha = 0.85f)
    isModifierKey && isLightTheme -> Color(0xFFBAC0CC)
    isModifierKey -> Color(0xFF474A5A)
    else -> BorderStrong
  }
  val labelColor = when {
    !enabled -> TextMuted
    downVisual && isModifierKey -> StatusSuccess
    downVisual && isLightTheme -> TextPrimary
    downVisual -> AccentWhite
    else -> TextPrimary
  }

  Box(
    modifier = Modifier
      .height(31.dp)
      .defaultMinSize(minWidth = if (isModifierKey) 38.dp else 32.dp)
      .then(gestureModifier)
      .background(skirtColor, shape)
      .border(1.dp, skirtBorderColor, shape)
      .padding(
        top = if (downVisual) 2.dp else 0.dp,
        bottom = if (downVisual) 0.5.dp else 2.5.dp,
      )
      .background(faceColor, shape)
      .border(1.dp, faceBorderColor, shape)
      .padding(horizontal = if (isModifierKey) 10.dp else 9.dp),
    contentAlignment = Alignment.Center,
  ) {
    Text(
      text = label,
      style = MaterialTheme.typography.labelSmall,
      fontFamily = FontFamily.Monospace,
      fontWeight = if (downVisual || isModifierKey) FontWeight.SemiBold else FontWeight.Medium,
      color = labelColor,
      maxLines = 1,
      softWrap = false,
    )
  }
}

@Composable
private fun PortForwardRuleDialog(
  existingRule: PortForwardRule?,
  existingRules: List<PortForwardRule>,
  onSave: (PortForwardRule) -> Unit,
  onDismiss: () -> Unit,
) {
  var direction by remember(existingRule) {
    mutableStateOf(existingRule?.direction ?: PortForwardDirection.FORWARD)
  }
  var nameText by remember(existingRule) { mutableStateOf(existingRule?.name.orEmpty()) }
  var localPortText by remember(existingRule) {
    mutableStateOf(existingRule?.localPort?.takeIf { it > 0 }?.toString().orEmpty())
  }
  var remotePortText by remember(existingRule) {
    mutableStateOf(existingRule?.remotePort?.takeIf { it > 0 }?.toString().orEmpty())
  }
  var targetHostText by remember(existingRule) {
    mutableStateOf(
      if (existingRule != null) {
        if (existingRule.direction == PortForwardDirection.REVERSE) {
          existingRule.localHost.ifBlank { "127.0.0.1" }
        } else {
          existingRule.remoteHost.ifBlank { "127.0.0.1" }
        }
      } else {
        "127.0.0.1"
      }
    )
  }
  var validationError by remember(existingRule) { mutableStateOf<String?>(null) }

  Dialog(
    onDismissRequest = onDismiss,
    properties = DialogProperties(usePlatformDefaultWidth = false),
  ) {
    Surface(
      modifier = Modifier
        .fillMaxWidth(0.92f)
        .widthIn(max = 460.dp),
      shape = RoundedCornerShape(16.dp),
      color = SurfaceBase,
      border = BorderStroke(1.dp, BorderStrong),
    ) {
      Column(
        modifier = Modifier
          .padding(16.dp)
          .verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(12.dp),
      ) {
        Text(
          text = if (existingRule == null) "新增 TCP 端口映射" else "编辑 TCP 端口映射",
          style = MaterialTheme.typography.titleMedium,
          fontWeight = FontWeight.SemiBold,
          color = TextPrimary,
        )

        SegmentedControl(
          options = listOf("正向（访问被控端）", "反向（被控端访问我）"),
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
            label = "控制端端口（本机）",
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
            label = "被控端端口（远端）",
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
          TextButton(onClick = onDismiss) {
            Text("取消")
          }
          Spacer(modifier = Modifier.width(6.dp))
          Button(
            onClick = {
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
                validationError = err
                return@Button
              }
              val saved = if (existingRule != null) {
                candidate.firstOrNull { it.id == existingRule.id } ?: rule
              } else {
                candidate.last()
              }
              onSave(saved)
            },
          ) {
            Text("保存规则")
          }
        }
      }
    }
  }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun CustomShortcutEditorDialog(
  selectedItems: List<CustomShortcutItem>,
  isMacOsHost: Boolean = false,
  onUpdateSelected: (List<CustomShortcutItem>) -> Unit,
  onDismiss: () -> Unit,
) {
  var customInput by remember { mutableStateOf("") }
  val selectedIds = remember(selectedItems) { selectedItems.map { it.id }.toSet() }

  Dialog(
    onDismissRequest = onDismiss,
    properties = DialogProperties(usePlatformDefaultWidth = false),
  ) {
    Surface(
      modifier = Modifier
        .fillMaxWidth(0.92f)
        .widthIn(max = 560.dp)
        .heightIn(max = 540.dp),
      shape = RoundedCornerShape(16.dp),
      color = SurfaceBase,
      border = BorderStroke(1.dp, BorderStrong),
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
            text = "自定义键盘快捷栏",
            style = MaterialTheme.typography.titleMedium,
            fontWeight = FontWeight.SemiBold,
            color = TextPrimary,
          )
          MinimalChip(
            label = "完成",
            selected = true,
            onClick = onDismiss,
          )
        }

        Column(
          modifier = Modifier
            .weight(1f, fill = false)
            .verticalScroll(rememberScrollState()),
          verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
          Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
          ) {
            MinimalSectionTitle(text = "当前栏位（点击移除）")
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
              Text(
                text = "恢复默认",
                style = MaterialTheme.typography.labelSmall,
                color = StatusSuccess,
                modifier = Modifier
                  .clickable { onUpdateSelected(CustomShortcutCatalog.defaultShortcuts()) }
                  .padding(horizontal = 4.dp, vertical = 2.dp),
              )
              if (selectedItems.isNotEmpty()) {
                Text(
                  text = "清空",
                  style = MaterialTheme.typography.labelSmall,
                  color = StatusWarning,
                  modifier = Modifier
                    .clickable { onUpdateSelected(emptyList()) }
                    .padding(horizontal = 4.dp, vertical = 2.dp),
                )
              }
            }
          }

          if (selectedItems.isEmpty()) {
            Text(
              text = "当前未选快捷键，可在下方点选或输入自定义符号。",
              style = MaterialTheme.typography.bodySmall,
              color = TextMuted,
            )
          } else {
            FlowRow(
              horizontalArrangement = Arrangement.spacedBy(6.dp),
              verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              selectedItems.forEach { item ->
                ImeBarChip(
                  label = "${item.label} ×",
                  selected = true,
                  onClick = {
                    onUpdateSelected(CustomShortcutCatalog.removeItem(selectedItems, item.id))
                  },
                )
              }
            }
          }

          HorizontalDivider(color = HairlineBorder)

          MinimalSectionTitle(text = "自定义符号或短语")
          Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
          ) {
            MinimalCompactTextField(
              value = customInput,
              onValueChange = { customInput = it },
              placeholder = "如 -、/、~/、--help",
              fontFamily = FontFamily.Monospace,
              modifier = Modifier.weight(1f),
            )
            Button(
              onClick = {
                val created = CustomShortcutCatalog.createCustomTextItem(customInput)
                if (created != null) {
                  val next = if (selectedIds.contains(created.id)) {
                    selectedItems
                  } else {
                    selectedItems + created
                  }
                  onUpdateSelected(next)
                  customInput = ""
                }
              },
              enabled = customInput.isNotEmpty(),
              modifier = Modifier.height(34.dp),
              shape = RoundedCornerShape(8.dp),
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
            ) {
              Text(
                text = "添加",
                style = MaterialTheme.typography.labelMedium,
                fontWeight = FontWeight.SemiBold,
              )
            }
          }

          CustomShortcutCatalog.presetGroupsForHost(isMacOsHost).forEach { group ->
            MinimalSectionTitle(text = group.title)
            FlowRow(
              horizontalArrangement = Arrangement.spacedBy(6.dp),
              verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              group.items.forEach { preset ->
                val isSelected = selectedIds.contains(preset.id)
                ImeBarChip(
                  label = preset.label,
                  selected = isSelected,
                  onClick = {
                    onUpdateSelected(CustomShortcutCatalog.toggleItem(selectedItems, preset))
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

internal data class TouchpadGestureGuideItem(
  val action: String,
  val detail: String,
)

internal data class TouchpadGestureGuideGroup(
  val title: String,
  val items: List<TouchpadGestureGuideItem>,
)

internal fun touchpadGestureGuideGroups(isMacOsHost: Boolean = false): List<TouchpadGestureGuideGroup> = listOf(
  TouchpadGestureGuideGroup(
    title = "单指操作",
    items = listOf(
      TouchpadGestureGuideItem("滑动", "移动鼠标指针"),
      TouchpadGestureGuideItem("轻点", "点击鼠标左键（快速连点可触发双击）"),
      TouchpadGestureGuideItem("长按后滑动", "按住左键拖拽窗口或框选内容"),
    ),
  ),
  TouchpadGestureGuideGroup(
    title = "双指操作",
    items = listOf(
      TouchpadGestureGuideItem("轻点", "点击鼠标右键"),
      TouchpadGestureGuideItem("滑动", "上下 / 左右滚动鼠标滚轮"),
      TouchpadGestureGuideItem("捏合", "缩放画面内容（Ctrl + 滚轮）"),
    ),
  ),
  TouchpadGestureGuideGroup(
    title = "三指操作",
    items = if (isMacOsHost) {
      listOf(
        TouchpadGestureGuideItem("轻点", "点击鼠标中键"),
        TouchpadGestureGuideItem("上滑", "打开调度中心（Control + ↑）"),
        TouchpadGestureGuideItem("下滑", "显示应用窗口（Control + ↓）"),
        TouchpadGestureGuideItem("右滑 / 左滑", "向后 / 向前切换应用（Cmd + Tab / Cmd + Shift + Tab）"),
      )
    } else {
      listOf(
        TouchpadGestureGuideItem("轻点", "点击鼠标中键"),
        TouchpadGestureGuideItem("上滑", "打开任务视图（Win + Tab）"),
        TouchpadGestureGuideItem("下滑", "显示 / 最小化桌面（Win + D）"),
        TouchpadGestureGuideItem("右滑 / 左滑", "向后 / 向前切换窗口（Alt + Tab / Alt + Shift + Tab）"),
      )
    },
  ),
)

@Composable
private fun TouchpadGestureGuideDialog(
  isMacOsHost: Boolean = false,
  onDismiss: () -> Unit,
) {
  val groups = remember(isMacOsHost) { touchpadGestureGuideGroups(isMacOsHost) }
  Dialog(
    onDismissRequest = onDismiss,
    properties = DialogProperties(usePlatformDefaultWidth = false),
  ) {
    Surface(
      modifier = Modifier
        .fillMaxWidth(0.90f)
        .widthIn(max = 460.dp)
        .heightIn(max = 560.dp),
      shape = RoundedCornerShape(16.dp),
      color = SurfaceBase,
      border = BorderStroke(1.dp, BorderStrong),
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
            text = "全屏触控板手势操作指南",
            style = MaterialTheme.typography.titleMedium,
            fontWeight = FontWeight.SemiBold,
            color = TextPrimary,
          )
          MinimalChip(
            label = "关闭",
            selected = true,
            onClick = onDismiss,
          )
        }

        Column(
          modifier = Modifier
            .weight(1f, fill = false)
            .verticalScroll(rememberScrollState()),
          verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
          groups.forEach { group ->
            TouchpadGestureGuideSectionCard(group = group)
          }
        }
      }
    }
  }
}

@Composable
private fun TouchpadGestureGuideSectionCard(
  group: TouchpadGestureGuideGroup,
) {
  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(12.dp),
    color = SurfaceElevated,
    border = BorderStroke(1.dp, HairlineBorder),
  ) {
    Column(
      modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
      verticalArrangement = Arrangement.spacedBy(7.dp),
    ) {
      MinimalSectionTitle(text = group.title)
      group.items.forEach { item ->
        Row(
          modifier = Modifier.fillMaxWidth(),
          horizontalArrangement = Arrangement.spacedBy(8.dp),
          verticalAlignment = Alignment.Top,
        ) {
          Box(
            modifier = Modifier
              .padding(top = 7.dp)
              .size(5.dp)
              .background(TextSecondary, CircleShape),
          )
          val actionColor = TextPrimary
          val detailColor = TextSecondary
          Text(
            text = buildAnnotatedString {
              withStyle(SpanStyle(color = actionColor, fontWeight = FontWeight.SemiBold)) {
                append(item.action)
              }
              withStyle(SpanStyle(color = detailColor)) {
                append("：${item.detail}")
              }
            },
            style = MaterialTheme.typography.bodySmall,
            lineHeight = 19.sp,
            modifier = Modifier.weight(1f),
          )
        }
      }
    }
  }
}

@Composable
private fun ImeBarChip(
  label: String,
  selected: Boolean,
  enabled: Boolean = true,
  textColor: Color = TextPrimary,
  borderColor: Color = BorderStrong,
  onClick: () -> Unit,
) {
  Surface(
    modifier = Modifier
      .height(28.dp)
      .clickable(enabled = enabled, onClick = onClick),
    shape = RoundedCornerShape(7.dp),
    color = if (selected) StatusSuccess.copy(alpha = 0.2f) else SurfaceElevated,
    border = BorderStroke(
      1.dp,
      if (selected) StatusSuccess.copy(alpha = 0.7f) else borderColor,
    ),
  ) {
    Box(
      modifier = Modifier.padding(horizontal = 9.dp),
      contentAlignment = Alignment.Center,
    ) {
      Text(
        text = label,
        style = MaterialTheme.typography.labelSmall,
        fontFamily = FontFamily.Monospace,
        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
        color = if (selected) StatusSuccess else textColor,
        maxLines = 1,
        softWrap = false,
      )
    }
  }
}

@Composable
private fun SessionStatusModalCard(
  modifier: Modifier = Modifier,
  overlayKey: String,
  overlayRegistry: OverlayBoundsRegistry,
  badgeText: String,
  accentColor: Color,
  title: String,
  subtitle: String,
  waitSeconds: Int?,
  dismissLabel: String,
  dismissDanger: Boolean,
  onDismiss: () -> Unit,
  secondaryLabel: String? = null,
  onSecondary: (() -> Unit)? = null,
  primaryLabel: String? = null,
  onPrimary: () -> Unit,
) {
  Surface(
    modifier = modifier
      .padding(horizontal = 16.dp)
      .widthIn(max = 380.dp)
      .registerBlockingOverlay(overlayRegistry, overlayKey),
    shape = RoundedCornerShape(16.dp),
    color = SurfaceBase.copy(alpha = 0.96f),
    border = BorderStroke(1.dp, BorderStrong.copy(alpha = 0.72f)),
  ) {
    Column(
      modifier = Modifier
        .fillMaxWidth()
        .padding(20.dp),
      verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
      Surface(
        shape = RoundedCornerShape(999.dp),
        color = accentColor.copy(alpha = 0.12f),
        border = BorderStroke(1.dp, accentColor.copy(alpha = 0.35f)),
      ) {
        Row(
          modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          StatusDot(color = accentColor)
          Text(
            text = badgeText,
            style = MaterialTheme.typography.labelSmall,
            fontWeight = FontWeight.Medium,
            color = accentColor,
            maxLines = 1,
            softWrap = false,
          )
        }
      }

      Text(
        text = title,
        style = MaterialTheme.typography.titleMedium,
        fontWeight = FontWeight.SemiBold,
        color = TextPrimary,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
      )

      if (subtitle.isNotBlank()) {
        Text(
          text = subtitle,
          style = MaterialTheme.typography.bodySmall,
          color = TextSecondary,
          maxLines = 2,
          overflow = TextOverflow.Ellipsis,
        )
      }

      if (waitSeconds != null) {
        val sec = waitSeconds.coerceAtLeast(0)
        val waitTimeStr = String.format(Locale.US, "%02d:%02d", sec / 60, sec % 60)
        Surface(
          shape = RoundedCornerShape(8.dp),
          color = SurfaceElevated,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Row(
            modifier = Modifier
              .fillMaxWidth()
              .padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
          ) {
            CircularProgressIndicator(
              modifier = Modifier.size(14.dp),
              color = accentColor,
              trackColor = BorderStrong,
              strokeWidth = 2.dp,
            )
            Text(
              text = "已等待 $waitTimeStr",
              style = MaterialTheme.typography.bodySmall,
              fontFamily = FontFamily.Monospace,
              color = TextPrimary,
              maxLines = 1,
              softWrap = false,
            )
          }
        }
      }

      Row(
        modifier = Modifier
          .fillMaxWidth()
          .padding(top = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Spacer(modifier = Modifier.weight(1f))
        OutlinedButton(
          onClick = onDismiss,
          shape = RoundedCornerShape(9.dp),
          contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
          modifier = Modifier.height(36.dp),
          colors = ButtonDefaults.outlinedButtonColors(
            containerColor = if (dismissDanger) StatusDanger.copy(alpha = 0.12f) else Color.Transparent,
            contentColor = if (dismissDanger) StatusDanger else TextPrimary,
          ),
          border = BorderStroke(
            1.dp,
            if (dismissDanger) StatusDanger.copy(alpha = 0.48f) else BorderStrong,
          ),
        ) {
          Text(dismissLabel, maxLines = 1, softWrap = false)
        }

        if (!secondaryLabel.isNullOrBlank() && onSecondary != null) {
          OutlinedButton(
            onClick = onSecondary,
            shape = RoundedCornerShape(9.dp),
            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
            modifier = Modifier.height(36.dp),
            border = BorderStroke(1.dp, BorderStrong),
          ) {
            Text(secondaryLabel, color = TextPrimary, maxLines = 1, softWrap = false)
          }
        }

        if (!primaryLabel.isNullOrBlank()) {
          Button(
            onClick = onPrimary,
            shape = RoundedCornerShape(9.dp),
            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
            modifier = Modifier.height(36.dp),
            colors = ButtonDefaults.buttonColors(
              containerColor = AccentWhite,
              contentColor = AccentOnWhite,
            ),
          ) {
            Text(primaryLabel, maxLines = 1, softWrap = false)
          }
        }
      }
    }
  }
}

internal class OverlayBoundsRegistry {
  data class WindowBox(
    val left: Float,
    val top: Float,
    val right: Float,
    val bottom: Float,
  )

  private val rects = java.util.concurrent.ConcurrentHashMap<String, WindowBox>()

  fun update(key: String, left: Float, top: Float, right: Float, bottom: Float) {
    rects[key] = WindowBox(left, top, right, bottom)
  }

  fun remove(key: String) {
    rects.remove(key)
  }

  fun contains(windowX: Float, windowY: Float, marginPx: Float = 0f): Boolean =
    containsExcluding(windowX, windowY, marginPx, emptySet())

  fun containsExcluding(
    windowX: Float,
    windowY: Float,
    marginPx: Float = 0f,
    excludedKeys: Set<String> = emptySet(),
  ): Boolean {
    for ((key, box) in rects) {
      if (key in excludedKeys) continue
      if (
        windowX >= box.left - marginPx &&
        windowX <= box.right + marginPx &&
        windowY >= box.top - marginPx &&
        windowY <= box.bottom + marginPx
      ) {
        return true
      }
    }
    return false
  }
}

@Composable
internal fun Modifier.registerBlockingOverlay(
  registry: OverlayBoundsRegistry,
  key: String,
): Modifier {
  DisposableEffect(registry, key) {
    onDispose { registry.remove(key) }
  }
  return this.onGloballyPositioned { coords ->
    if (coords.isAttached) {
      val bounds = coords.boundsInWindow()
      registry.update(key, bounds.left, bounds.top, bounds.right, bounds.bottom)
    } else {
      registry.remove(key)
    }
  }
}

internal const val SESSION_BACK_CONFIRM_WINDOW_MS = 2200L
internal const val SESSION_BACK_TO_HOME_HINT_TEXT = "再次返回时将回到首页"
private const val RELEASED_POINTER_PROMPT_DELAY_MS = 450L

internal enum class RemoteSessionBackDecision {
  CLOSE_TOOLBAR,
  HIDE_KEYBOARD,
  SHOW_BACK_TO_HOME_HINT,
  ENTER_FLOATING_AND_GO_HOME,
  DISCONNECT_ENDED_SESSION_AND_GO_HOME,
}

/** Resolves system back action during remote control: collapse overlays first, then confirm twice before entering floating home flow. */
internal fun resolveRemoteSessionBackDecision(
  toolbarExpanded: Boolean,
  keyboardOrImeVisible: Boolean,
  nowElapsedMs: Long,
  lastBackPressElapsedMs: Long,
  hasConfirmWindowOpen: Boolean,
  isSessionEndedOrError: Boolean,
  confirmWindowMs: Long = SESSION_BACK_CONFIRM_WINDOW_MS,
): RemoteSessionBackDecision {
  if (toolbarExpanded) return RemoteSessionBackDecision.CLOSE_TOOLBAR
  if (keyboardOrImeVisible) return RemoteSessionBackDecision.HIDE_KEYBOARD

  val withinWindow = hasConfirmWindowOpen &&
    lastBackPressElapsedMs > 0L &&
    (nowElapsedMs - lastBackPressElapsedMs) in 0L..confirmWindowMs
  if (!withinWindow) {
    return RemoteSessionBackDecision.SHOW_BACK_TO_HOME_HINT
  }
  return if (isSessionEndedOrError) {
    RemoteSessionBackDecision.DISCONNECT_ENDED_SESSION_AND_GO_HOME
  } else {
    RemoteSessionBackDecision.ENTER_FLOATING_AND_GO_HOME
  }
}

/** Determines whether a new Intent delivered to singleTask RemoteSessionActivity targets a different or ended session. */
internal fun shouldRecreateSessionOnNewIntent(
  resumeActive: Boolean,
  extendRequested: Boolean,
  currentIsExtend: Boolean,
  requestedProfileId: String?,
  currentProfileId: String,
  sessionEndedOrError: Boolean,
): Boolean {
  if (resumeActive && !extendRequested) return false
  if (extendRequested != currentIsExtend) return true
  if (extendRequested) return true
  if (!requestedProfileId.isNullOrBlank() && requestedProfileId != currentProfileId) return true
  return sessionEndedOrError
}

/** Scales down a SurfaceView viewport size for fast PixelCopy transition covers without distorting aspect ratio. */
internal fun computeCompactTransitionSnapshotSize(
  srcWidth: Int,
  srcHeight: Int,
  maxEdgePx: Int = 480,
): Pair<Int, Int> {
  val safeW = srcWidth.coerceAtLeast(1)
  val safeH = srcHeight.coerceAtLeast(1)
  val cap = maxEdgePx.coerceAtLeast(64)
  val maxSide = maxOf(safeW, safeH)
  if (maxSide <= cap) return safeW to safeH
  val scale = cap.toFloat() / maxSide.toFloat()
  val scaledW = (safeW * scale).roundToInt().coerceAtLeast(1)
  val scaledH = (safeH * scale).roundToInt().coerceAtLeast(1)
  return scaledW to scaledH
}
