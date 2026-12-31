package com.ldq.rdp.ui.session

import android.Manifest
import android.annotation.SuppressLint
import android.app.ActivityOptions
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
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
import androidx.fragment.app.FragmentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.VectorConverter
import androidx.compose.animation.core.animateFloatAsState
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
import androidx.compose.foundation.gestures.awaitEachGesture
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
import androidx.compose.ui.graphics.lerp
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
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.withResumed
import com.ldq.rdp.BuildConfig
import com.ldq.rdp.R
import com.ldq.rdp.ui.MainActivity
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.input.AccessoryKeyAction
import com.ldq.rdp.input.AccessoryKeyController
import com.ldq.rdp.input.AccessoryKeyTiming
import com.ldq.rdp.input.ActiveScreenKeyboardMode
import com.ldq.rdp.input.AndroidBottomNavSwipeHelper
import com.ldq.rdp.input.CustomShortcutCatalog
import com.ldq.rdp.input.CustomShortcutItem
import com.ldq.rdp.input.ConnectedPeripheral
import com.ldq.rdp.input.ImeViewportPanCalculator
import com.ldq.rdp.input.PcKeyboardVisualState
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.input.SoftKeyboardDispatcher
import com.ldq.rdp.input.SoftKeyboardHeldModifiers
import com.ldq.rdp.input.TouchpadMouseButtonRouter
import com.ldq.rdp.input.VirtualPcKeyboardController
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.input.resolveEffectiveKeyboardPanPhase
import com.ldq.rdp.input.resolveTargetScreenKeyboardMode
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
import com.ldq.rdp.rdp.MicState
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

class RemoteSessionActivity : FragmentActivity() {
  private lateinit var session: RemoteSessionCoordinator.ActiveSession
  private val engine: SwitchableRdpEngine
    get() = session.engine
  private var pendingMicSession: RdpSessionState.Connected? = null
  private fun showSessionToast(
    message: String,
    tone: RemoteSessionCoordinator.SessionToastTone = RemoteSessionCoordinator.SessionToastTone.INFO,
    durationMs: Long = 2600L,
  ) {
    if (!::session.isInitialized) {
      Toast.makeText(this, message, if (durationMs >= 3200L) Toast.LENGTH_LONG else Toast.LENGTH_SHORT).show()
      return
    }
    RemoteSessionCoordinator.emitSessionToast(this, session.sessionId, message, tone, durationMs)
  }

  private fun sendMacShortcutCombo(keyScancode: Int, keyVk: Int, keyLabel: String) {
    if (isEffectiveViewOnly()) return
    val lCmd = RdpScancode(
      code = 0x5B,
      extended = true,
      vkCode = WindowsScancodeMap.VK_LWIN or WindowsScancodeMap.VK_EXT_KEY,
      label = "Cmd",
    )
    val key = RdpScancode(
      code = keyScancode,
      extended = false,
      vkCode = keyVk,
      label = keyLabel,
    )
    engine.sendKey(lCmd, true)
    engine.sendKey(key, true)
    engine.sendKey(key, false)
    engine.sendKey(lCmd, false)
  }

  private val microphonePermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
    val requested = pendingMicSession ?: return@registerForActivityResult
    pendingMicSession = null
    if (!granted) {
      showSessionToast("未授予麦克风权限", RemoteSessionCoordinator.SessionToastTone.WARNING, 3600L)
    } else {
      lifecycleScope.launch {
        lifecycle.withResumed {
          if (engine.sessionState.value === requested && !isEffectiveViewOnly() && !session.isFloatingFlow.value) {
            engine.setMicrophoneEnabled(true)
          }
        }
      }
    }
  }

  private fun toggleMicrophone(enabled: Boolean) {
    if (!enabled) return engine.setMicrophoneEnabled(false)
    if (isEffectiveViewOnly() || session.isFloatingFlow.value) return
    if (ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
      engine.setMicrophoneEnabled(true)
    } else {
      pendingMicSession = engine.sessionState.value as? RdpSessionState.Connected ?: return
      microphonePermission.launch(Manifest.permission.RECORD_AUDIO)
    }
  }

  private val pointerController: PointerCaptureController
    get() = session.pointerController
  private lateinit var profile: ConnectionProfile
  private lateinit var profileRepository: ProfileRepository
  private val activeSessionState = mutableStateOf<RemoteSessionCoordinator.ActiveSession?>(null)
  private var surfaceView: RdpSurfaceView? = null
  private var cursorOverlayView: CursorOverlayView? = null
  private var isActivityResumed = false
  private var recreatingForSessionSwitch = false
  private val hasPointerCaptureState = mutableStateOf(false)
  private val cursorSuppressedByDirectTouchState = mutableStateOf(false)
  private val renderSurfaceResetEpochState = mutableIntStateOf(0)
  private val activeProfileState = mutableStateOf<ConnectionProfile?>(null)
  private val hasOverlayPermissionState = mutableStateOf(false)
  private val multiControlEnabledState = mutableStateOf(false)
  private val liveCursorState = mutableStateOf(CursorVisualState(visible = false))
  private val activeKeyboardModeState = mutableStateOf(ActiveScreenKeyboardMode.NONE)
  private val preferredScreenKeyboardState = mutableStateOf(PreferredScreenKeyboard.SYSTEM)
  private val pcKeyboardPortraitExpandedState = mutableStateOf(false)
  private val pcKeyboardTabletSideNumpadState = mutableStateOf(true)
  private val pcKeyboardVisualState = mutableStateOf(PcKeyboardVisualState())
  private val heldModifiersState = mutableStateOf(SoftKeyboardHeldModifiers())
  private val imeComposingTextState = mutableStateOf("")
  private val customShortcutsState = mutableStateOf<List<CustomShortcutItem>>(CustomShortcutCatalog.defaultShortcuts())
  private val extendUiState = mutableStateOf(ExtendUiState())
  private val isPortraitOrientationState = mutableStateOf(false)
  private val uiPrefs by lazy {
    getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }
  private val isAnySoftKeyboardActive: Boolean
    get() = activeKeyboardModeState.value != ActiveScreenKeyboardMode.NONE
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
  private val pcKeyboardController by lazy {
    VirtualPcKeyboardController(
      sendKey = { sc, isDown, numLockOn ->
        if (!isEffectiveViewOnly()) {
          engine.sendKeyWithNumLock(sc, isDown, numLockOn)
        }
      },
      onCtrlAltDel = {
        if (!isEffectiveViewOnly()) {
          engine.sendCtrlAltDel()
        }
      },
      onStateChanged = { next ->
        pcKeyboardVisualState.value = next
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
    if (extendUiState.value.enabled) {
      extendUiState.value.viewOnly
    } else if (::session.isInitialized) {
      session.isViewOnlyFlow.value
    } else {
      false
    }

  private val fullscreenHostCallback = object : RemoteSessionCoordinator.FullscreenActivityHost {
    override val sessionId: String
      get() = session.sessionId

    override fun isResumedForInPlaceSwitch(): Boolean =
      isActivityResumed &&
        !isFinishing &&
        !isDestroyed &&
        !recreatingForSessionSwitch &&
        !extendUiState.value.enabled &&
        ::session.isInitialized

    override fun switchToSessionInPlace(targetSessionId: String): Boolean {
      if (!isResumedForInPlaceSwitch()) return false
      val next = RemoteSessionCoordinator.getSession(targetSessionId)
        ?.takeIf { !it.isExtendMode }
        ?: return false
      if (next === session) {
        if (session.isFloatingFlow.value) {
          restoreFromFloatingToFullscreen()
        }
        return true
      }
      return bindSessionInPlace(next, alreadyRestoredByCoordinator = true)
    }

    override fun finishHost() {
      runOnUiThread {
        if (!isFinishing) {
          manualDisconnect = true
          finish()
        }
      }
    }

    override fun requestSnapshotForDemote(onCaptured: (Bitmap?) -> Unit) {
      runOnUiThread {
        if (isFinishing || isDestroyed || !::session.isInitialized) {
          onCaptured(null)
          return@runOnUiThread
        }
        captureFullscreenSnapshotForFloating { snap ->
          onCaptured(snap)
        }
      }
    }

    override fun releasePointerCaptureForDemote() {
      runOnUiThread {
        surfaceView?.releasePointerCaptureForTransition("demote")
      }
    }
  }

  private fun setActiveKeyboardMode(mode: ActiveScreenKeyboardMode) {
    val activeProfile = if (::session.isInitialized) session.profileFlow.value else if (::profile.isInitialized) profile else null
    val effectiveTarget = when {
      mode != ActiveScreenKeyboardMode.NONE && isEffectiveViewOnly() -> ActiveScreenKeyboardMode.NONE
      mode == ActiveScreenKeyboardMode.PC_KEYBOARD && activeProfile?.isAndroidHost == true ->
        ActiveScreenKeyboardMode.SYSTEM_IME
      else -> mode
    }
    val prev = activeKeyboardModeState.value
    if (prev == effectiveTarget) {
      when (effectiveTarget) {
        ActiveScreenKeyboardMode.SYSTEM_IME -> surfaceView?.setSoftKeyboardActive(true)
        ActiveScreenKeyboardMode.PC_KEYBOARD -> surfaceView?.setVirtualPcKeyboardActive(true)
        ActiveScreenKeyboardMode.NONE -> Unit
      }
      return
    }
    if (prev == ActiveScreenKeyboardMode.SYSTEM_IME || effectiveTarget != ActiveScreenKeyboardMode.SYSTEM_IME) {
      accessoryKeyController.releaseAll()
      heldModifiersState.value = SoftKeyboardHeldModifiers()
      imeComposingTextState.value = ""
      surfaceView?.setSoftKeyboardActive(false)
    }
    if (prev == ActiveScreenKeyboardMode.PC_KEYBOARD || effectiveTarget != ActiveScreenKeyboardMode.PC_KEYBOARD) {
      pcKeyboardController.releaseAll()
      surfaceView?.setVirtualPcKeyboardActive(false)
    }
    activeKeyboardModeState.value = effectiveTarget
    when (effectiveTarget) {
      ActiveScreenKeyboardMode.SYSTEM_IME -> surfaceView?.setSoftKeyboardActive(true)
      ActiveScreenKeyboardMode.PC_KEYBOARD -> surfaceView?.setVirtualPcKeyboardActive(true)
      ActiveScreenKeyboardMode.NONE -> Unit
    }
  }

  private fun disableSoftKeyboardForViewOnly() {
    setActiveKeyboardMode(ActiveScreenKeyboardMode.NONE)
  }

  private fun applyEffectiveViewOnly(enabled: Boolean) {
    RdpInputSessionBridge.setViewOnlyMode(enabled)
    if (enabled) {
      engine.setMicrophoneEnabled(false)
      disableSoftKeyboardForViewOnly()
    }
    surfaceView?.setViewOnlyMode(enabled)
  }

  private fun isRemoteKeyboardBlockedByUi(): Boolean =
    localTextInputFocused || engine.pendingCertPrompt.value != null || isEffectiveViewOnly()

  private fun attachInputBridge(forceAttach: Boolean = true) {
    if (!::session.isInitialized || !::profile.isInitialized) return
    RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(this))
    multiControlEnabledState.value = RdpAccessibilityService.isSamsungMultiControlEnabled(this)
    if (forceAttach || !RdpInputSessionBridge.isEngineAttached(engine)) {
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
      RdpInputSessionBridge.setViewOnlyMode(isEffectiveViewOnly())
    }
    RdpInputSessionBridge.updateWindowFocusForEngine(engine, hasWindowFocus())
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
    preferredScreenKeyboardState.value =
      PreferredScreenKeyboard.fromStorage(uiPrefs.getString(KEY_PREFERRED_SCREEN_KEYBOARD, null))
    pcKeyboardPortraitExpandedState.value =
      uiPrefs.getBoolean(KEY_PC_KEYBOARD_PORTRAIT_EXPANDED, false)
    pcKeyboardTabletSideNumpadState.value =
      uiPrefs.getBoolean(KEY_PC_KEYBOARD_TABLET_SIDE_NUMPAD, true)
    val extendRequested = intent.getBooleanExtra(EXTRA_EXTEND_MODE, false)
    val resumeActive = intent.getBooleanExtra(EXTRA_RESUME_ACTIVE, false)
    val requestedSessionId = intent.getStringExtra(EXTRA_SESSION_ID)?.takeIf { it.isNotBlank() }
    val existing = if (resumeActive && !extendRequested) {
      (requestedSessionId?.let { RemoteSessionCoordinator.getSession(it) }
        ?: RemoteSessionCoordinator.getFullscreenSession()
        ?: RemoteSessionCoordinator.getFallbackActiveSession())
        ?.takeIf { !it.isExtendMode }
    } else {
      null
    }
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
        val initMbps = intent.getIntExtra(EXTRA_EXTEND_BITRATE_MBPS, 14)
          .coerceIn(1, com.ldq.rdp.model.ConnectionProfile.MAX_STREAM_BITRATE_MBPS)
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
    activeSessionState.value = session
    cursorSuppressedByDirectTouchState.value = profile.usesNativeMultiTouch
    hasOverlayPermissionState.value = Settings.canDrawOverlays(this)
    RemoteSessionCoordinator.attachFullscreenHost(fullscreenHostCallback)

    if (session.isFloatingFlow.value || RemoteSessionCoordinator.fullscreenSessionId.value != session.sessionId) {
      RemoteSessionCoordinator.beginRestoreFromFloatingToFullscreen(applicationContext, session.sessionId)
    }
    RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = true)

    configureImmersiveFullscreen()
    window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)

    attachInputBridge(forceAttach = true)
    installSurfaceFrameRenderedListener(session)
    if (BuildConfig.DEBUG) {
      val receiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
          val spec = intent?.getStringExtra("preset")
            ?: intent?.getStringExtra("spec")
            ?: "off"
          RemoteSessionCoordinator.setDebugNetem(spec, session.sessionId)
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
        val currentSession = activeSessionState.value ?: return@LdqRemoteTheme
        key(currentSession.sessionId, currentSession.createdAtMs) {
        val currentEngine = currentSession.engine
        val currentPointerController = currentSession.pointerController
        val pointerCaptured by hasPointerCaptureState
        val cursorSuppressedByDirectTouch by cursorSuppressedByDirectTouchState
        val renderSurfaceResetEpoch by renderSurfaceResetEpochState
        val hasOverlayPerm by hasOverlayPermissionState
        val syncedProfile by currentSession.profileFlow.collectAsStateWithLifecycle()
        val currentProfile = syncedProfile
        val remoteDesktopSize by currentSession.desktopSizeFlow.collectAsStateWithLifecycle()
        val connectedSinceElapsedMs by currentSession.connectedSinceElapsedMsFlow.collectAsStateWithLifecycle()
        val a11yRunning by RdpInputSessionBridge.accessibilityServiceRunning.collectAsStateWithLifecycle()
        val a11yBypassed by RdpInputSessionBridge.accessibilityBypassed.collectAsStateWithLifecycle()
        val multiControlEnabled by multiControlEnabledState
        val sessionState by currentEngine.sessionState.collectAsStateWithLifecycle()
        val stats by currentEngine.connectionStats.collectAsStateWithLifecycle()
        val micState by currentEngine.microphoneState.collectAsStateWithLifecycle()
        val displayList by currentEngine.displayList.collectAsStateWithLifecycle()
        val encoderList by currentEngine.encoderList.collectAsStateWithLifecycle()
        val caretState by currentEngine.caretState.collectAsStateWithLifecycle()
        val remoteImeState by currentEngine.remoteImeState.collectAsStateWithLifecycle()
        val pendingCertPrompt by currentEngine.pendingCertPrompt.collectAsStateWithLifecycle()
        val isMuted by currentSession.isMutedFlow.collectAsStateWithLifecycle()
        val muteLocked by currentSession.muteLockedFlow.collectAsStateWithLifecycle()
        val sessionViewOnly by currentSession.isViewOnlyFlow.collectAsStateWithLifecycle()
        val isFloatingMode by currentSession.isFloatingFlow.collectAsState()
        val pendingFullscreenModal by currentSession.pendingFullscreenModalFlow.collectAsStateWithLifecycle()
        val fullscreenTransitionSnapshot by currentSession.fullscreenTransitionSnapshotFlow.collectAsState()
        val pausedSessionBackdrop by currentSession.pausedSessionBackdropFlow.collectAsState()
        val sessionToastEvent by currentSession.toastFlow.collectAsStateWithLifecycle()
        val androidKeepUnlocked by currentSession.androidKeepUnlockedFlow.collectAsStateWithLifecycle()
        val androidDimScreen by currentSession.androidDimScreenFlow.collectAsStateWithLifecycle()
        val renderedTransitionSnapshotId by renderedTransitionSnapshotIdState
        val activeKeyboardMode by activeKeyboardModeState
        val preferredScreenKeyboard by preferredScreenKeyboardState
        val pcKeyboardPortraitExpanded by pcKeyboardPortraitExpandedState
        val pcKeyboardTabletSideNumpad by pcKeyboardTabletSideNumpadState
        val pcKeyboardVisual by pcKeyboardVisualState
        val heldModifiers by heldModifiersState
        val imeComposingText by imeComposingTextState
        val customShortcuts by customShortcutsState
        val curExtendState by extendUiState
        val isPortraitOrientation by isPortraitOrientationState
        val effectiveViewOnly = if (curExtendState.enabled) curExtendState.viewOnly else sessionViewOnly

        LaunchedEffect(effectiveViewOnly) {
          applyEffectiveViewOnly(effectiveViewOnly)
        }

        LaunchedEffect(currentEngine, curExtendState.enabled) {
          if (!curExtendState.enabled) return@LaunchedEffect
          currentEngine.extendControlEvents.collect { ev ->
            when (ev.action) {
              "disconnect" -> {
                Toast.makeText(this@RemoteSessionActivity, "电脑端已断开无线副屏", Toast.LENGTH_SHORT).show()
                manualDisconnect = true
                RemoteSessionCoordinator.disconnectAndClose(applicationContext, currentSession.sessionId)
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
                val nextMbps = ev.bitrateMbps?.coerceIn(1, com.ldq.rdp.model.ConnectionProfile.MAX_STREAM_BITRATE_MBPS) ?: prev.bitrateMbps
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
                currentEngine.updateDirectStreamConfig(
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
          sessionId = currentSession.sessionId,
          profile = currentProfile,
          remoteWidth = remoteDesktopSize.first,
          remoteHeight = remoteDesktopSize.second,
          connectedSinceElapsedMs = connectedSinceElapsedMs,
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
          muteLocked = muteLocked,
          isFloatingMode = isFloatingMode,
          pendingFullscreenModal = pendingFullscreenModal,
          androidKeepUnlocked = androidKeepUnlocked,
          androidDimScreen = androidDimScreen,
          viewOnly = effectiveViewOnly,
          isPortraitOrientation = isPortraitOrientation,
          hasOverlayPermission = hasOverlayPerm,
          overlayRegistry = overlayBoundsRegistry,
          activeKeyboardMode = activeKeyboardMode,
          preferredScreenKeyboard = preferredScreenKeyboard,
          pcKeyboardController = pcKeyboardController,
          pcKeyboardVisualState = pcKeyboardVisual,
          pcKeyboardPortraitExpanded = pcKeyboardPortraitExpanded,
          pcKeyboardTabletSideNumpad = pcKeyboardTabletSideNumpad,
          heldModifiers = heldModifiers,
          accessoryKeyController = accessoryKeyController,
          imeComposingText = imeComposingText,
          customShortcuts = customShortcuts,
          caretState = caretState,
          remoteImeState = remoteImeState,
          cursorSuppressedByDirectTouch = cursorSuppressedByDirectTouch,
          liveCursorProvider = { liveCursorState.value },
          fallbackCursorYProvider = { pointerController.cursorY },
          onSendMouseButton = { button, isDown ->
            if (!isEffectiveViewOnly()) {
              RdpInputSessionBridge.notifyPointerInteraction()
              if (isDown) {
                pcKeyboardController.onPointerButtonDown()
                engine.sendPointerButton(
                  button = button,
                  isDown = true,
                  x = pointerController.cursorX,
                  y = pointerController.cursorY,
                )
              } else {
                engine.sendPointerButton(
                  button = button,
                  isDown = false,
                  x = pointerController.cursorX,
                  y = pointerController.cursorY,
                )
                pcKeyboardController.onPointerButtonUp()
              }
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
            if (!enable || isEffectiveViewOnly()) {
              setActiveKeyboardMode(ActiveScreenKeyboardMode.NONE)
            } else {
              val isAndroid = session.profileFlow.value.isAndroidHost
              setActiveKeyboardMode(
                resolveTargetScreenKeyboardMode(
                  isAndroidHost = isAndroid,
                  preferred = preferredScreenKeyboardState.value,
                ),
              )
            }
          },
          onSwitchKeyboardMode = { targetMode ->
            setActiveKeyboardMode(targetMode)
          },
          onSelectPreferredScreenKeyboard = { nextPreferred ->
            preferredScreenKeyboardState.value = nextPreferred
            uiPrefs.edit().putString(KEY_PREFERRED_SCREEN_KEYBOARD, nextPreferred.storageValue).apply()
            if (isAnySoftKeyboardActive && !session.profileFlow.value.isAndroidHost) {
              setActiveKeyboardMode(
                resolveTargetScreenKeyboardMode(
                  isAndroidHost = false,
                  preferred = nextPreferred,
                ),
              )
            }
          },
          onTogglePcKeyboardPortraitExpanded = { expanded ->
            pcKeyboardPortraitExpandedState.value = expanded
            uiPrefs.edit().putBoolean(KEY_PC_KEYBOARD_PORTRAIT_EXPANDED, expanded).apply()
          },
          onTogglePcKeyboardTabletSideNumpad = { visible ->
            pcKeyboardTabletSideNumpadState.value = visible
            uiPrefs.edit().putBoolean(KEY_PC_KEYBOARD_TABLET_SIDE_NUMPAD, visible).apply()
          },
          onRestoreSoftKeyboardFocus = {
            if (activeKeyboardModeState.value == ActiveScreenKeyboardMode.SYSTEM_IME && !isEffectiveViewOnly()) {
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
                engine = currentEngine,
                pointerController = currentPointerController,
                pointerCaptureEnabled = currentProfile.usePointerCapture && !curExtendState.enabled && !currentProfile.isAndroidHost,
                initialTouchInputMode = if (curExtendState.enabled) {
                  if (curExtendState.touchTab == 0 && !curExtendState.virtualMouse) TouchInputMode.DIRECT_TOUCH
                  else TouchInputMode.FULLSCREEN_TOUCHPAD
                } else currentProfile.touchInputMode,
                initialNaturalScroll = currentProfile.naturalScroll,
                initialThreeFingerDrag = currentProfile.threeFingerDrag,
                initialPointerAcceleration = currentProfile.pointerAcceleration,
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
                onPointerButtonChanged = { isDown ->
                  if (isDown) {
                    if (!isEffectiveViewOnly()) {
                      pcKeyboardController.onPointerButtonDown()
                    }
                  } else {
                    pcKeyboardController.onPointerButtonUp()
                  }
                },
                onSurfaceAttached = {
                  RemoteSessionCoordinator.completeFloatingOverlayHandoff(currentSession.sessionId)
                },
                onPointerInputSourceChanged = { isDirectTouch ->
                  val cur = currentSession.profileFlow.value
                  val suppressed = isDirectTouch && cur.usesNativeMultiTouch
                  if (cursorSuppressedByDirectTouchState.value != suppressed) {
                    cursorSuppressedByDirectTouchState.value = suppressed
                  }
                  cursorOverlayView?.setSuppressedByDirectTouch(suppressed)
                },
                onAndroidEdgeNavAction = { action ->
                  if (!isEffectiveViewOnly()) {
                    currentEngine.sendSpecialAction(action)
                  }
                },
                shouldAllowSurfaceAttach = {
                  !currentSession.isFloatingFlow.value &&
                    ::session.isInitialized &&
                    session === currentSession
                },
              ).also { sv ->
                surfaceView = sv
                val curViewOnly = if (curExtendState.enabled) {
                  curExtendState.viewOnly
                } else {
                  currentSession.isViewOnlyFlow.value
                }
                sv.setViewOnlyMode(curViewOnly)
                sv.setMacOsHost(currentProfile.isMacOsHost)
                sv.setWindowsStreamNativePinchEnabled(currentProfile.supportsWindowsNativeTouch)
                sv.setWindowsNativeStylusConfig(
                  enabled = currentProfile.supportsWindowsNativeStylus && currentProfile.windowsNativeStylus,
                  sideButtonAsEraser = currentProfile.stylusSideButtonAsEraser,
                )
                if (curExtendState.enabled) {
                  sv.setTabletMultiTouchMode(curExtendState.touchTab == 0 && curExtendState.tabletMultiTouch && !curExtendState.virtualMouse)
                  sv.setWindowsNativeTouchGesturesEnabled(false)
                } else {
                  sv.setTabletMultiTouchMode(currentProfile.usesNativeMultiTouch)
                  sv.setWindowsNativeTouchGesturesEnabled(
                    currentProfile.supportsWindowsNativeTouch &&
                      currentProfile.touchInputMode == TouchInputMode.DIRECT_TOUCH &&
                      currentProfile.windowsNativeTouchGestures,
                  )
                }
                when (activeKeyboardModeState.value) {
                  ActiveScreenKeyboardMode.SYSTEM_IME -> if (!curViewOnly) sv.setSoftKeyboardActive(true)
                  ActiveScreenKeyboardMode.PC_KEYBOARD -> if (!curViewOnly) sv.setVirtualPcKeyboardActive(true)
                  ActiveScreenKeyboardMode.NONE -> Unit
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
              attachCursorListener(overlay, currentSession)
            }
          },
          onReleaseCursorView = { view ->
            if (cursorOverlayView === view) {
              cursorOverlayView = null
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
            } else if (!focused && wasFocused && !isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
              surfaceView?.post {
                if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
                  surfaceView?.requestFocus()
                }
              }
            }
          },
          onRestoreCanvasFocus = {
            if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
              surfaceView?.post {
                if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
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
          micState = micState,
          micLevelProvider = { engine.microphoneLevel.value },
          onToggleMicrophone = ::toggleMicrophone,
          onToggleMute = { RemoteSessionCoordinator.toggleMute(applicationContext, session.sessionId) },
          onAudioVolumeLiveChange = { vol ->
            RemoteSessionCoordinator.setAudioVolumeLive(session.sessionId, vol)
          },
          onToggleMuteWhenUnfocused = { enabled ->
            RemoteSessionCoordinator.setMuteWhenUnfocused(applicationContext, session.sessionId, enabled)
          },
          onToggleRedirectClipboard = { enabled ->
            RemoteSessionCoordinator.setRedirectClipboard(applicationContext, session.sessionId, enabled)
          },
          onToggleViewOnly = {
            val next = RemoteSessionCoordinator.toggleViewOnly(session.sessionId)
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
            RemoteSessionCoordinator.disconnectAndClose(applicationContext, session.sessionId)
            navigateToHomeActivity()
            finish()
          },
          fullscreenTransitionSnapshot = fullscreenTransitionSnapshot,
          pausedSessionBackdrop = pausedSessionBackdrop,
          renderedTransitionSnapshotId = renderedTransitionSnapshotId,
          onClearTransitionSnapshot = { snapId ->
            RemoteSessionCoordinator.clearFullscreenTransitionSnapshot(currentSession.sessionId, snapId)
          },
          onRequestKeyFrame = {
            currentEngine.requestKeyFrame()
          },
          onSendWinKey = { if (!isEffectiveViewOnly()) engine.sendWinKeyTap() },
          onSendCtrlAltDel = { if (!isEffectiveViewOnly()) engine.sendCtrlAltDel() },
          onSendMacCmdTab = { sendMacShortcutCombo(0x0F, WindowsScancodeMap.VK_TAB, "Tab") },
          onSendMacSpotlight = { sendMacShortcutCombo(0x39, 0x20, "Space") },
          sessionToastEvent = sessionToastEvent,
          onConsumeSessionToast = { id ->
            RemoteSessionCoordinator.consumeSessionToast(session.sessionId, id)
          },
          onSendAndroidNav = { action -> if (!isEffectiveViewOnly()) engine.sendSpecialAction(action) },
          onToggleRemoteIme = {
            if (!isEffectiveViewOnly()) {
              engine.sendToggleRemoteIme(
                DirectStreamProtocol.resolveImeToggleTargetMode(remoteImeState.mode),
              )
            }
          },
          onForwardCanvasBottomSwipe = { action, downTimeMs, eventTimeMs, downXPx, downYPx, curXPx, curYPx ->
            val sv = surfaceView
            if (sv != null && sv.width > 0 && sv.height > 0 && !isEffectiveViewOnly()) {
              val (mappedX, mappedY) = if (action == MotionEvent.ACTION_DOWN) {
                AndroidBottomNavSwipeHelper.computeCanvasStartPoint(downXPx, sv.width, sv.height)
              } else {
                AndroidBottomNavSwipeHelper.computeCanvasDragPoint(downYPx, curXPx, curYPx, sv.width, sv.height)
              }
              val ev = MotionEvent.obtain(downTimeMs, eventTimeMs, action, mappedX, mappedY, 0).apply {
                source = InputDevice.SOURCE_TOUCHSCREEN
              }
              try {
                sv.dispatchNativeMultiTouchBypassingEdgeGesture(ev)
              } finally {
                ev.recycle()
              }
              true
            } else {
              false
            }
          },
          onToggleAndroidKeepUnlocked = { keepUnlocked ->
            RemoteSessionCoordinator.setAndroidKeepUnlocked(session.sessionId, keepUnlocked)
          },
          onToggleAndroidDimScreen = { dimmed ->
            RemoteSessionCoordinator.setAndroidDimScreen(session.sessionId, dimmed)
          },
          onSyncClipboard = {
            engine.forceSyncClipboardToRemote()
            showSessionToast("已同步本机剪贴板到远端设备", RemoteSessionCoordinator.SessionToastTone.INFO, 2600L)
          },
          onApplySettings = { updated, reconnectNow ->
            applyProfileSettings(updated, reconnectNow)
          },
          displayList = displayList,
          encoderList = encoderList,
          onSelectDisplay = { displayId ->
            selectDirectStreamDisplay(displayId)
          },
          onSwitchTransportMode = { targetMode ->
            val curSession = engine.sessionState.value
            val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
            val relayUnavailable =
              com.ldq.rdp.tunnel.TunnelClientManager.shouldBlockSwitchToRelay(engine.currentTunnelStatus(), isLive) ||
                (isLive && engine.connectionStats.value.relayDisabled)
            if (targetMode == TransportMode.RELAY_ONLY && relayUnavailable) {
              showSessionToast(
                com.ldq.rdp.tunnel.TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
                RemoteSessionCoordinator.SessionToastTone.WARNING,
                3800L,
              )
              false
            } else {
              val updated = profile.copy(
                transportMode = targetMode,
                tunnelServer = profile.tunnelServer.ifBlank { profile.host },
              ).retainRdpMicrophoneFrom(profile)
              profile = updated
              activeProfileState.value = updated
              RemoteSessionCoordinator.updateProfile(session.sessionId, updated)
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
            applyEffectiveViewOnly(if (nextState.enabled) nextState.viewOnly else session.isViewOnlyFlow.value)
            surfaceView?.setTabletMultiTouchMode(nextState.touchTab == 0 && nextState.tabletMultiTouch && !nextState.virtualMouse)
            surfaceView?.setWindowsNativeTouchGesturesEnabled(false)
            surfaceView?.setWindowsStreamNativePinchEnabled(currentProfile.supportsWindowsNativeTouch)
            surfaceView?.setWindowsNativeStylusConfig(
              enabled = currentProfile.supportsWindowsNativeStylus && currentProfile.windowsNativeStylus,
              sideButtonAsEraser = currentProfile.stylusSideButtonAsEraser,
            )
            surfaceView?.updateTouchConfig(
              if (nextState.touchTab == 0 && !nextState.virtualMouse) TouchInputMode.DIRECT_TOUCH
              else TouchInputMode.FULLSCREEN_TOUCHPAD,
              currentProfile.naturalScroll,
              currentProfile.threeFingerDrag,
              currentProfile.pointerAcceleration,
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
            pointerController.touchpadSensitivity = sens.coerceIn(0.2f, 2.5f)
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
            RemoteSessionCoordinator.disconnectAndClose(applicationContext, session.sessionId)
            finish()
          },
        )
        pendingCertPrompt?.let { prompt ->
          val shortId = prompt.fingerprint.take(12)
          val prevShortId = prompt.previousFingerprint.take(12)
          AlertDialog(
            onDismissRequest = { currentEngine.respondToDirectCertPrompt(false) },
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
              Button(onClick = { currentEngine.respondToDirectCertPrompt(true) }) {
                Text(if (prompt.isChanged) "仍然连接" else "信任并连接")
              }
            },
            dismissButton = {
              TextButton(onClick = { currentEngine.respondToDirectCertPrompt(false) }) {
                Text("取消")
              }
            },
          )
        }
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
    val requestedSessionId = intent.getStringExtra(EXTRA_SESSION_ID)
    val sessionEndedOrError = engine.sessionState.value is RdpSessionState.Disconnected ||
      engine.sessionState.value is RdpSessionState.Error
    if (
      shouldRecreateSessionOnNewIntent(
        resumeActive = resumeActive,
        extendRequested = extendRequested,
        currentIsExtend = extendUiState.value.enabled,
        requestedProfileId = requestedProfileId,
        currentProfileId = profile.id,
        requestedSessionId = requestedSessionId,
        currentSessionId = session.sessionId,
        sessionEndedOrError = sessionEndedOrError,
      )
    ) {
      if (canSwitchSessionInPlaceOnNewIntent(extendRequested = extendRequested, currentIsExtend = extendUiState.value.enabled)) {
        val nextSession = resolveTargetSessionForInPlaceNewIntent(
          resumeActive = resumeActive,
          requestedSessionId = requestedSessionId,
          requestedProfileId = requestedProfileId,
        )
        if (nextSession != null) {
          if (nextSession === session) {
            if (session.isFloatingFlow.value) {
              restoreFromFloatingToFullscreen()
            }
            RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = hasWindowFocus())
          } else {
            bindSessionInPlace(nextSession, alreadyRestoredByCoordinator = false)
          }
          return
        }
      }
      val cleanRequestedSessionId = requestedSessionId?.takeIf { it.isNotBlank() }
      val cleanRequestedProfileId = requestedProfileId?.takeIf { it.isNotBlank() }
      val switchingToDifferentSession =
        (cleanRequestedSessionId != null && cleanRequestedSessionId != session.sessionId) ||
          (cleanRequestedSessionId == null && cleanRequestedProfileId != null && cleanRequestedProfileId != profile.id)
      if (!switchingToDifferentSession && session.isFloatingFlow.value) {
        RemoteSessionCoordinator.exitFloatingOverlayToFullscreen(applicationContext, session.sessionId)
      } else if (switchingToDifferentSession && !extendUiState.value.enabled) {
        RemoteSessionCoordinator.demoteFullscreenSessionToFloating(
          applicationContext,
          keepFullscreenSessionId = cleanRequestedSessionId,
        )
      }
      recreatingForSessionSwitch = true
      surfaceView?.releasePointerCaptureForTransition("new_intent_recreate")
      recreate()
      return
    }
    if (session.isFloatingFlow.value) {
      restoreFromFloatingToFullscreen()
    }
    RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = true)
    if (!extendUiState.value.enabled) {
      applyNormalOrientation(resolveInitialPortraitForCurrentIntent(profile))
    }
  }

  private fun resolveTargetSessionForInPlaceNewIntent(
    resumeActive: Boolean,
    requestedSessionId: String?,
    requestedProfileId: String?,
  ): RemoteSessionCoordinator.ActiveSession? {
    val cleanSessionId = requestedSessionId?.takeIf { it.isNotBlank() }
    if (resumeActive) {
      return (cleanSessionId?.let { RemoteSessionCoordinator.getSession(it) }
        ?: RemoteSessionCoordinator.getFullscreenSession()
        ?: RemoteSessionCoordinator.getFallbackActiveSession())
        ?.takeIf { !it.isExtendMode }
    }
    val cleanProfileId = requestedProfileId?.takeIf { it.isNotBlank() } ?: return null
    val targetProfile = profileRepository.findById(cleanProfileId) ?: return null
    return RemoteSessionCoordinator.startOrAttach(
      context = applicationContext,
      requestedProfile = targetProfile,
      resumeExistingOnly = false,
      extendOptions = null,
    )
  }

  private fun bindSessionInPlace(
    nextSession: RemoteSessionCoordinator.ActiveSession,
    alreadyRestoredByCoordinator: Boolean,
  ): Boolean {
    if (isFinishing || isDestroyed || !::session.isInitialized) return false
    val prevSession = session
    val prevEngine = prevSession.engine

    pendingMicSession = null
    prevEngine.setMicrophoneEnabled(false)
    setActiveKeyboardMode(ActiveScreenKeyboardMode.NONE)
    surfaceView?.releasePointerCaptureForTransition("in_place_switch")
    surfaceView = null
    cursorOverlayView = null
    hasPointerCaptureState.value = false
    accessoryKeyController.releaseAll()
    pcKeyboardController.releaseAll()
    localTextInputFocused = false
    prevEngine.setSurfaceFrameRenderedListener(null)
    prevEngine.setCursorListener(null)
    RdpInputSessionBridge.detachSession(prevEngine)

    session = nextSession
    profile = nextSession.profile
    extendUiState.value = ExtendUiState(enabled = false)
    activeProfileState.value = profile
    cursorSuppressedByDirectTouchState.value = profile.usesNativeMultiTouch
    liveCursorState.value = CursorVisualState(visible = false)
    renderedTransitionSnapshotIdState.longValue = 0L

    if (!alreadyRestoredByCoordinator &&
      (nextSession.isFloatingFlow.value || RemoteSessionCoordinator.fullscreenSessionId.value != nextSession.sessionId)
    ) {
      RemoteSessionCoordinator.beginRestoreFromFloatingToFullscreen(applicationContext, nextSession.sessionId)
    }

    applyNormalOrientation(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = profile.isAndroidHost,
        profileWidth = profile.width,
        profileHeight = profile.height,
        hasLaunchPortraitExtra = false,
        launchPortrait = false,
        currentConfigPortrait = resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT,
      ),
    )
    configureImmersiveFullscreen()
    installSurfaceFrameRenderedListener(nextSession)
    attachInputBridge(forceAttach = true)
    RemoteSessionCoordinator.onFullscreenSessionFocused(nextSession.sessionId, hasFocus = hasWindowFocus())

    activeSessionState.value = nextSession

    if (RemoteSessionCoordinator.hasPendingFullscreenBridge()) {
      pendingBridgeDismiss = true
      scheduleDismissFullscreenBridgeIfFocused()
    }
    return true
  }

  override fun onResume() {
    super.onResume()
    isActivityResumed = true
    floatingTransitionInFlight = false
    if (recreatingForSessionSwitch || !::session.isInitialized) return
    hasOverlayPermissionState.value = Settings.canDrawOverlays(this)
    configureImmersiveFullscreen()
    if (session.isFloatingFlow.value) {
      restoreFromFloatingToFullscreen()
    } else {
      engine.setForeground(true)
      RemoteSessionCoordinator.demoteFullscreenSessionToFloating(applicationContext, keepFullscreenSessionId = session.sessionId)
      attachInputBridge(forceAttach = true)
    }
    if (RemoteSessionCoordinator.hasPendingFullscreenBridge()) {
      pendingBridgeDismiss = true
      scheduleDismissFullscreenBridgeIfFocused()
    }
    if (hasWindowFocus()) {
      RdpInputSessionBridge.updateWindowFocusForEngine(engine, true)
      RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = true)
    }
  }

  override fun onStop() {
    pendingMicSession = null
    super.onStop()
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
      if (RemoteSessionCoordinator.enterFloatingWindow(applicationContext, session.sessionId)) {
        captureFullscreenSnapshotForFloating { snapshot ->
          if (snapshot != null) {
            RemoteSessionCoordinator.setPausedSessionBackdrop(session.sessionId, snapshot)
            RemoteSessionCoordinator.updateFloatingTransitionCover(session.sessionId, snapshot)
          }
        }
      }
    }
  }

  override fun onPause() {
    isActivityResumed = false
    pendingBridgeDismiss = false
    mainHandler.removeCallbacks(bridgeDismissRunnable)
    if (!recreatingForSessionSwitch) {
      RemoteSessionCoordinator.dismissFullscreenTransitionBridge()
    }
    if (::session.isInitialized) {
      engine.setMicrophoneEnabled(false)
      surfaceView?.releasePointerCaptureForTransition("pause")
      accessoryKeyController.releaseAll()
      pcKeyboardController.releaseAll()
      if (!session.isFloatingFlow.value) {
        engine.setForeground(false)
      }
      RdpInputSessionBridge.updateWindowFocusForEngine(engine, false)
      RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = false)
    }
    super.onPause()
  }

  override fun onWindowFocusChanged(hasFocus: Boolean) {
    super.onWindowFocusChanged(hasFocus)
    if (!::session.isInitialized) return
    if (!hasFocus) {
      accessoryKeyController.releaseAll()
      pcKeyboardController.releaseAll()
      RdpInputSessionBridge.updateWindowFocusForEngine(engine, false)
    } else if (!session.isFloatingFlow.value) {
      attachInputBridge(forceAttach = false)
    }
    RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = hasFocus)
    if (hasFocus) {
      scheduleDismissFullscreenBridgeIfFocused()
      configureImmersiveFullscreen()
      engine.syncClipboardToRemote()
      if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
        surfaceView?.post {
          if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
            surfaceView?.requestFocus()
          }
        }
      }
      if (!extendUiState.value.enabled &&
        !isEffectiveViewOnly() &&
        profile.usePointerCapture &&
        engine.sessionState.value is RdpSessionState.Connected &&
        surfaceView?.isUserReleasedCapture() != true &&
        !isAnySoftKeyboardActive
      ) {
        surfaceView?.post {
          surfaceView?.requestPointerCaptureIfEligible("window_focus")
        }
      }
    }
  }

  override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
    if (ev.actionMasked == MotionEvent.ACTION_DOWN && ::session.isInitialized && !session.isFloatingFlow.value) {
      RemoteSessionCoordinator.onFullscreenSessionFocused(session.sessionId, hasFocus = true)
    }
    return super.dispatchTouchEvent(ev)
  }

  override fun dispatchGenericMotionEvent(ev: MotionEvent): Boolean {
    if (::session.isInitialized && !session.isFloatingFlow.value) {
      val sv = surfaceView
      if (sv != null &&
        (sv.dispatchActivityStylusGenericMotionEvent(ev) || sv.dispatchActivityPointerHoverEvent(ev))
      ) {
        return true
      }
    }
    return super.dispatchGenericMotionEvent(ev)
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
    isActivityResumed = false
    pendingBridgeDismiss = false
    mainHandler.removeCallbacks(bridgeDismissRunnable)
    if (!recreatingForSessionSwitch) {
      RemoteSessionCoordinator.dismissFullscreenTransitionBridge()
    }
    profilePersistExecutor.shutdown()
    debugNetemReceiver?.let { receiver ->
      runCatching { unregisterReceiver(receiver) }
    }
    debugNetemReceiver = null
    if (::session.isInitialized) {
      surfaceView?.releasePointerCaptureForTransition("destroy")
      accessoryKeyController.releaseAll()
      pcKeyboardController.releaseAll()
      engine.setSurfaceFrameRenderedListener(null)
      RemoteSessionCoordinator.detachFullscreenHost(fullscreenHostCallback)
      RdpInputSessionBridge.detachSession(engine)
      if ((manualDisconnect || isFinishing) && !session.isFloatingFlow.value) {
        RemoteSessionCoordinator.releaseSession(applicationContext, session.sessionId)
      }
    }
    floatingTransitionInFlight = false
    super.onDestroy()
  }

  private fun attachCursorListener(
    overlay: CursorOverlayView,
    targetSession: RemoteSessionCoordinator.ActiveSession = session,
  ) {
    targetSession.engine.setCursorListener { cursorState ->
      if (!::session.isInitialized || session !== targetSession) return@setCursorListener
      overlay.updateCursor(cursorState)
      liveCursorState.value = cursorState
    }
  }

  private fun installSurfaceFrameRenderedListener(
    targetSession: RemoteSessionCoordinator.ActiveSession = session,
  ) {
    targetSession.engine.setSurfaceFrameRenderedListener { renderedSurface ->
      runOnUiThread {
        if (!::session.isInitialized || session !== targetSession) return@runOnUiThread
        val sv = surfaceView ?: return@runOnUiThread
        val snap = targetSession.fullscreenTransitionSnapshotFlow.value ?: return@runOnUiThread
        if (sv.holder.surface === renderedSurface) {
          sv.postOnAnimation {
            if (::session.isInitialized &&
              session === targetSession &&
              targetSession.fullscreenTransitionSnapshotFlow.value?.id == snap.id
            ) {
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
      pcKeyboardController.releaseAll()
      if (isAnySoftKeyboardActive) {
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
      pcKeyboardController.releaseAll()
      if (isAnySoftKeyboardActive) {
        disableSoftKeyboardForViewOnly()
      }
      RemoteSessionCoordinator.setPausedSessionBackdrop(session.sessionId, snapshot)
      val floatingShown = RemoteSessionCoordinator.enterFloatingWindow(
        context = applicationContext,
        sessionId = session.sessionId,
        initialSnapshot = snapshot,
      )
      floatingTransitionInFlight = false
      if (!floatingShown) {
        RemoteSessionCoordinator.setPausedSessionBackdrop(session.sessionId, null)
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
    RemoteSessionCoordinator.beginRestoreFromFloatingToFullscreen(applicationContext, session.sessionId)
    cursorOverlayView?.let { overlay ->
      attachCursorListener(overlay)
    }
    if (validSv != null) {
      engine.attachSurface(validSv.holder.surface, validSv.width, validSv.height)
      RemoteSessionCoordinator.completeFloatingOverlayHandoff(session.sessionId)
    }
    attachInputBridge(forceAttach = true)
    if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
      surfaceView?.post {
        if (!isAnySoftKeyboardActive && !isRemoteKeyboardBlockedByUi()) {
          surfaceView?.requestFocus()
        }
      }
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
    val activeDisp = engine.displayList.value.findActive()
    if (activeDisp != null && !activeDisp.isVirtual) {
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

  private fun selectDirectStreamDisplay(displayId: String) {
    if (profile.isAndroidHost || extendUiState.value.enabled) return
    val cleanId = displayId.trim().take(256)
    val updated = profile.copy(selectedDisplayId = cleanId)
    profile = updated
    activeProfileState.value = updated
    RemoteSessionCoordinator.updateProfile(session.sessionId, updated)
    profilePersistExecutor.execute {
      runCatching { profileRepository.upsertProfile(updated) }
        .onFailure { err -> Log.w("RemoteSessionActivity", "persist display selection failed: ${err.message}") }
    }
    if (updated.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
      val (w, h, sc) = if (cleanId == "vdd") {
        Triple(updated.width, updated.height, updated.streamScalePercent)
      } else {
        val ov = updated.overrideForDisplay(cleanId)
        Triple(ov.width, ov.height, ov.scalePercent)
      }
      engine.selectDirectStreamDisplay(cleanId, w, h, sc)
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
      showSessionToast(
        com.ldq.rdp.tunnel.TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        RemoteSessionCoordinator.SessionToastTone.WARNING,
        3800L,
      )
      return
    }
    val coordinatorActive = session.profileFlow.value
    val mergedUpdated = if (
      updated.isAndroidHost &&
      !extendUiState.value.enabled &&
      coordinatorActive.id == updated.id
    ) {
      updated.copy(
        androidKeepUnlocked = session.androidKeepUnlockedFlow.value,
        androidDimScreen = session.androidDimScreenFlow.value,
      )
    } else {
      updated
    }
    profile = mergedUpdated
    activeProfileState.value = mergedUpdated
    pointerController.touchpadSensitivity = mergedUpdated.mouseSensitivity.coerceIn(0.2f, 2.5f)
    pointerController.sensitivity = mergedUpdated.physicalMouseSensitivity.coerceIn(0.2f, 2.5f)
    surfaceView?.setPointerCaptureEnabled(
      mergedUpdated.usePointerCapture && !extendUiState.value.enabled && !mergedUpdated.isAndroidHost,
    )
    surfaceView?.setWindowsStreamNativePinchEnabled(mergedUpdated.supportsWindowsNativeTouch)
    surfaceView?.setWindowsNativeStylusConfig(
      enabled = mergedUpdated.supportsWindowsNativeStylus && mergedUpdated.windowsNativeStylus,
      sideButtonAsEraser = mergedUpdated.stylusSideButtonAsEraser,
    )
    if (!extendUiState.value.enabled) {
      surfaceView?.setTabletMultiTouchMode(mergedUpdated.usesNativeMultiTouch)
      surfaceView?.setWindowsNativeTouchGesturesEnabled(
        mergedUpdated.supportsWindowsNativeTouch &&
          mergedUpdated.touchInputMode == TouchInputMode.DIRECT_TOUCH &&
          mergedUpdated.windowsNativeTouchGestures,
      )
    }
    surfaceView?.updateTouchConfig(
      mergedUpdated.touchInputMode,
      mergedUpdated.naturalScroll,
      mergedUpdated.threeFingerDrag,
      mergedUpdated.pointerAcceleration,
    )
    val suppressedCursor = mergedUpdated.usesNativeMultiTouch
    cursorSuppressedByDirectTouchState.value = suppressedCursor
    cursorOverlayView?.setSuppressedByDirectTouch(suppressedCursor)
    RdpInputSessionBridge.setInterceptSystemKeys(mergedUpdated.interceptSystemKeys)
    if (!session.isFloatingFlow.value) {
      attachInputBridge(forceAttach = false)
    }
    RemoteSessionCoordinator.updateProfile(session.sessionId, mergedUpdated)
    profilePersistExecutor.execute {
      runCatching { profileRepository.upsertProfile(mergedUpdated) }
        .onFailure { err -> Log.w("RemoteSessionActivity", "persist profile failed: ${err.message}") }
    }
    val activeDispForApply = engine.displayList.value.findActive()
    val isCurrentlyPhysical = !updated.isAndroidHost &&
      activeDispForApply != null &&
      !activeDispForApply.isVirtual &&
      !(updated.useVirtualDisplay && updated.privacyScreen) &&
      !(!prevProfile.useVirtualDisplay && updated.useVirtualDisplay)
    val streamResolutionMismatch = !updated.isAndroidHost && !isCurrentlyPhysical && hasLiveStreamResolutionMismatch(
      sessionState = curSession,
      targetWidth = updated.width,
      targetHeight = updated.height,
      isLinuxProportionalScale = updated.isLinuxHost &&
        updated.useVirtualDisplay &&
        com.ldq.rdp.model.normalizeLinuxScaleMode(updated.linuxScaleMode) == com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL,
      scalePercent = updated.streamScalePercent,
    )
    val androidResChanged = updated.isAndroidHost &&
      (updated.androidResolutionMode != prevProfile.androidResolutionMode ||
        updated.width != prevProfile.width ||
        updated.height != prevProfile.height)
    val linuxScaleModeChanged = updated.isLinuxHost &&
      com.ldq.rdp.model.normalizeLinuxScaleMode(updated.linuxScaleMode) !=
      com.ldq.rdp.model.normalizeLinuxScaleMode(prevProfile.linuxScaleMode)
    val displaySelectionChanged = !updated.isAndroidHost &&
      (updated.selectedDisplayId != prevProfile.selectedDisplayId ||
        updated.displayOverrides != prevProfile.displayOverrides)
    val streamParamsChanged =
      androidResChanged ||
        linuxScaleModeChanged ||
        (!updated.isAndroidHost && (updated.width != prevProfile.width || updated.height != prevProfile.height)) ||
        streamResolutionMismatch ||
        updated.streamFps != prevProfile.streamFps ||
        updated.preferHevc != prevProfile.preferHevc ||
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
            showSessionToast(
              err.message ?: "端口映射生效失败",
              RemoteSessionCoordinator.SessionToastTone.DANGER,
              3800L,
            )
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
            linuxScaleMode = updated.linuxScaleMode,
            hostScreenWidth = updated.hostScreenWidth,
            hostScreenHeight = updated.hostScreenHeight,
            preferHevc = updated.preferHevc,
          )
        }
        if (displaySelectionChanged || (!updated.isAndroidHost && updated.useVirtualDisplay != prevProfile.useVirtualDisplay)) {
          val effDispId = when {
            updated.useVirtualDisplay && updated.privacyScreen -> "vdd"
            !prevProfile.useVirtualDisplay && updated.useVirtualDisplay -> "vdd"
            prevProfile.useVirtualDisplay && !updated.useVirtualDisplay && updated.selectedDisplayId == "vdd" -> ""
            else -> updated.selectedDisplayId.ifBlank { activeDispForApply?.id.orEmpty() }
          }
          val (selW, selH, selSc) = if (effDispId == "vdd" || (effDispId.isEmpty() && updated.useVirtualDisplay)) {
            Triple(updated.width, updated.height, updated.streamScalePercent)
          } else {
            val ov = updated.overrideForDisplay(effDispId)
            Triple(ov.width, ov.height, ov.scalePercent)
          }
          engine.selectDirectStreamDisplay(effDispId, selW, selH, selSc)
        }
        val nextEncoder = com.ldq.rdp.model.normalizeVideoEncoderPreference(updated.videoEncoder)
        val prevEncoder = com.ldq.rdp.model.normalizeVideoEncoderPreference(prevProfile.videoEncoder)
        if (updated.supportsHostVideoEncoderSelection && !extendUiState.value.enabled && nextEncoder != prevEncoder) {
          engine.setDirectStreamVideoEncoder(nextEncoder)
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
    private const val EXTRA_SESSION_ID = "session_id"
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
    private const val KEY_PREFERRED_SCREEN_KEYBOARD = "preferred_screen_keyboard"
    private const val KEY_PC_KEYBOARD_PORTRAIT_EXPANDED = "pc_keyboard_portrait_expanded"
    private const val KEY_PC_KEYBOARD_TABLET_SIDE_NUMPAD = "pc_keyboard_tablet_side_numpad"
    private const val ACTION_DEBUG_SET_NETEM = "com.ldq.rdp.DEBUG_SET_NETEM"
    private const val FLOATING_SNAPSHOT_COPY_TIMEOUT_MS = 150L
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

    fun createResumeIntent(context: Context, sessionId: String? = null): Intent =
      Intent(context, RemoteSessionActivity::class.java)
        .putExtra(EXTRA_RESUME_ACTIVE, true)
        .apply {
          if (!sessionId.isNullOrBlank()) {
            putExtra(EXTRA_SESSION_ID, sessionId)
          }
        }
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RemoteSessionScreen(
  sessionId: String,
  profile: ConnectionProfile,
  remoteWidth: Int,
  remoteHeight: Int,
  connectedSinceElapsedMs: Long = 0L,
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
  muteLocked: Boolean,
  isFloatingMode: Boolean,
  pendingFullscreenModal: RemoteSessionCoordinator.PendingFullscreenModal = RemoteSessionCoordinator.PendingFullscreenModal.NONE,
  androidKeepUnlocked: Boolean,
  androidDimScreen: Boolean,
  viewOnly: Boolean,
  isPortraitOrientation: Boolean,
  hasOverlayPermission: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  activeKeyboardMode: ActiveScreenKeyboardMode,
  preferredScreenKeyboard: PreferredScreenKeyboard,
  pcKeyboardController: VirtualPcKeyboardController,
  pcKeyboardVisualState: PcKeyboardVisualState,
  pcKeyboardPortraitExpanded: Boolean,
  pcKeyboardTabletSideNumpad: Boolean,
  heldModifiers: SoftKeyboardHeldModifiers,
  accessoryKeyController: AccessoryKeyController,
  imeComposingText: String,
  customShortcuts: List<CustomShortcutItem>,
  caretState: CaretFocusState,
  remoteImeState: DirectStreamProtocol.HostImeState = DirectStreamProtocol.HostImeState(),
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
  onSwitchKeyboardMode: (ActiveScreenKeyboardMode) -> Unit,
  onSelectPreferredScreenKeyboard: (PreferredScreenKeyboard) -> Unit,
  onTogglePcKeyboardPortraitExpanded: (Boolean) -> Unit,
  onTogglePcKeyboardTabletSideNumpad: (Boolean) -> Unit,
  onRestoreSoftKeyboardFocus: () -> Unit,
  onUpdateCustomShortcuts: (List<CustomShortcutItem>) -> Unit,
  onEnsurePointerCapture: () -> Unit,
  onCreateSurfaceView: (Context) -> RdpSurfaceView,
  onReleaseSurfaceView: (RdpSurfaceView) -> Unit,
  onCreateCursorView: (Context) -> CursorOverlayView,
  onReleaseCursorView: (CursorOverlayView) -> Unit = {},
  onSetOverlayCaptureSuspended: (Boolean) -> Unit,
  onLocalTextInputFocusChanged: (Boolean) -> Unit,
  onRestoreCanvasFocus: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  micState: MicState,
  micLevelProvider: () -> Float = { 0f },
  onToggleMicrophone: (Boolean) -> Unit,
  onToggleMute: () -> Unit,
  onAudioVolumeLiveChange: (Int) -> Unit = {},
  onToggleMuteWhenUnfocused: (Boolean) -> Unit,
  onToggleRedirectClipboard: (Boolean) -> Unit,
  onToggleViewOnly: () -> Unit,
  onToggleScreenOrientation: () -> Unit,
  onEnterFloatingWindow: () -> Unit,
  onReturnHomeWithFloating: () -> Unit,
  onReturnHomeAndDisconnectEnded: () -> Unit,
  fullscreenTransitionSnapshot: RemoteSessionCoordinator.TransitionSnapshot?,
  pausedSessionBackdrop: RemoteSessionCoordinator.TransitionSnapshot?,
  renderedTransitionSnapshotId: Long,
  onClearTransitionSnapshot: (Long) -> Unit,
  onRequestKeyFrame: () -> Unit = {},
  onSendWinKey: () -> Unit,
  onSendCtrlAltDel: () -> Unit,
  onSendMacCmdTab: () -> Unit = {},
  onSendMacSpotlight: () -> Unit = {},
  sessionToastEvent: RemoteSessionCoordinator.SessionToastEvent? = null,
  onConsumeSessionToast: (Long) -> Unit = {},
  onSendAndroidNav: (Int) -> Unit = {},
  onToggleRemoteIme: () -> Unit = {},
  onForwardCanvasBottomSwipe: (
    action: Int,
    downTimeMs: Long,
    eventTimeMs: Long,
    downXPx: Float,
    downYPx: Float,
    currentXPx: Float,
    currentYPx: Float,
  ) -> Boolean = { _, _, _, _, _, _, _ -> false },
  onToggleAndroidKeepUnlocked: (Boolean) -> Unit = {},
  onToggleAndroidDimScreen: (Boolean) -> Unit = {},
  onSyncClipboard: () -> Unit,
  onApplySettings: (ConnectionProfile, Boolean) -> Unit,
  displayList: com.ldq.rdp.rdp.DirectStreamProtocol.HostDisplayListState = com.ldq.rdp.rdp.DirectStreamProtocol.HostDisplayListState(),
  encoderList: com.ldq.rdp.rdp.DirectStreamProtocol.HostEncoderListState = com.ldq.rdp.rdp.DirectStreamProtocol.HostEncoderListState(),
  onSelectDisplay: (String) -> Unit = {},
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
  var localToastMessage by remember { mutableStateOf("") }
  var localToastTone by remember { mutableStateOf(RemoteSessionCoordinator.SessionToastTone.INFO) }
  var localToastDurationMs by remember { mutableLongStateOf(2600L) }
  var localToastVisible by remember { mutableStateOf(false) }
  var localToastToken by remember { mutableIntStateOf(0) }
  var lastObservedMicState by remember { mutableStateOf(micState) }
  LaunchedEffect(sessionToastEvent?.id) {
    val ev = sessionToastEvent ?: return@LaunchedEffect
    localToastMessage = ev.message
    localToastTone = ev.tone
    localToastDurationMs = ev.durationMs
    localToastVisible = true
    localToastToken += 1
    onConsumeSessionToast(ev.id)
  }
  LaunchedEffect(micState, toolbarExpanded) {
    if (lastObservedMicState.enabled && !micState.enabled && micState != MicState.OFF && !toolbarExpanded) {
      localToastMessage = micState.hintForHost(profile.isLinuxHost, profile.isMacOsHost)
      localToastTone = if (micState == MicState.LOCAL_ERROR || micState == MicState.REMOTE_ERROR || micState == MicState.TIMEOUT) {
        RemoteSessionCoordinator.SessionToastTone.DANGER
      } else {
        RemoteSessionCoordinator.SessionToastTone.WARNING
      }
      localToastDurationMs = 3800L
      localToastVisible = true
      localToastToken += 1
    }
    lastObservedMicState = micState
  }
  LaunchedEffect(localToastToken) {
    if (localToastToken <= 0) return@LaunchedEffect
    delay(localToastDurationMs)
    localToastVisible = false
  }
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
  LaunchedEffect(pendingFullscreenModal) {
    when (RemoteSessionCoordinator.consumePendingFullscreenModal(sessionId)) {
      RemoteSessionCoordinator.PendingFullscreenModal.NONE -> Unit
      RemoteSessionCoordinator.PendingFullscreenModal.FILE_TRANSFER -> {
        toolbarExpanded = false
        showFileTransferPage = true
      }
      RemoteSessionCoordinator.PendingFullscreenModal.PORT_FORWARD_ADD -> {
        editingPortForwardRule = RemoteSessionCoordinator.consumePendingPortForwardRule(sessionId)
        showPortForwardDialog = true
      }
      RemoteSessionCoordinator.PendingFullscreenModal.ACCESSIBILITY_GUIDE -> {
        showAccessibilityGuide = true
      }
      RemoteSessionCoordinator.PendingFullscreenModal.TOUCHPAD_GUIDE -> {
        showTouchpadGestureGuide = true
      }
    }
  }
  var androidBottomNavEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_bottom_nav_enabled", false))
  }
  var androidEdgeGesturesEnabled by remember {
    mutableStateOf(panelPrefs.getBoolean("android_host_edge_gestures_enabled", true))
  }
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
    } else {
      androidBottomNavEnabled = panelPrefs.getBoolean("android_host_bottom_nav_enabled", false)
      androidEdgeGesturesEnabled = panelPrefs.getBoolean("android_host_edge_gestures_enabled", true)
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
  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  val context = LocalContext.current
  val isConnected = sessionState is RdpSessionState.Connected
  var elapsedSeconds by remember(connectedSinceElapsedMs) {
    mutableLongStateOf(
      if (isConnected && connectedSinceElapsedMs > 0L) {
        ((SystemClock.elapsedRealtime() - connectedSinceElapsedMs) / 1000L).coerceAtLeast(0L)
      } else {
        0L
      },
    )
  }
  var networkLabel by remember { mutableStateOf(resolveActiveNetworkLabel(context)) }

  LaunchedEffect(isConnected, connectedSinceElapsedMs) {
    if (!isConnected) {
      elapsedSeconds = 0L
      return@LaunchedEffect
    }
    val baseElapsedMs = if (connectedSinceElapsedMs > 0L) {
      connectedSinceElapsedMs
    } else {
      SystemClock.elapsedRealtime()
    }
    while (true) {
      elapsedSeconds = ((SystemClock.elapsedRealtime() - baseElapsedMs) / 1000L).coerceAtLeast(0L)
      networkLabel = resolveActiveNetworkLabel(context)
      delay(1000L)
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
    val softKeyboardActive = activeKeyboardMode != ActiveScreenKeyboardMode.NONE
    val systemImeModeActive = activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME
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
    val pcKeyboardEngaged =
      activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD &&
        !profile.isAndroidHost &&
        !toolbarExpanded &&
        !viewOnly &&
        !showFileTransferPage
    var rememberedPcKeyboardHeightPx by remember { mutableIntStateOf(0) }
    val defaultPcKeyboardHeightPx = with(imeDensity) { 276.dp.roundToPx() }
    val currentPcKeyboardHeightPx =
      (rememberedPcKeyboardHeightPx.takeIf { it > 0 } ?: defaultPcKeyboardHeightPx).toFloat()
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
    var standaloneAccessoryFallbackVisible by remember { mutableStateOf(false) }
    LaunchedEffect(systemImeModeActive, imeVisible, imePhase.isOpening, imePhase.isClosing) {
      if (!systemImeModeActive || imeVisible || imePhase.isOpening || imePhase.isClosing) {
        standaloneAccessoryFallbackVisible = false
      } else {
        delay(320L)
        if (systemImeModeActive && !imeVisible && !imePhase.isOpening && !imePhase.isClosing) {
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
    val effectivePanPhase = resolveEffectiveKeyboardPanPhase(
      imePhase = imePhase,
      imeVisible = imeVisible,
      imeAccessoryBarHeightPx = effectivePcBarHeightPx,
      pcKeyboardEngaged = pcKeyboardEngaged,
      pcKeyboardHeightPx = currentPcKeyboardHeightPx,
      pcKeyboardRevealProgress = pcKeyboardRevealAnim.value,
    )
    val anyKeyboardEngaged = imeEngaged || pcKeyboardEngaged
    var heldValidCaret by remember { mutableStateOf<CaretFocusState?>(null) }
    LaunchedEffect(anyKeyboardEngaged, caretState.valid, if (caretState.valid) caretState else null) {
      if (!anyKeyboardEngaged) {
        heldValidCaret = null
        return@LaunchedEffect
      }
      if (caretState.valid && caretState.desktopHeight > 0) {
        heldValidCaret = caretState
      } else if (heldValidCaret != null) {
        delay(ImeViewportPanCalculator.CARET_INVALID_GRACE_HOLD_MS)
        heldValidCaret = null
      }
    }
    val effectiveCaretState = ImeViewportPanCalculator.resolveEffectiveCaretState(
      liveCaret = caretState,
      heldCaret = heldValidCaret,
      keyboardEngaged = anyKeyboardEngaged,
    )

    BoxWithConstraints(
      modifier = Modifier.fillMaxSize(),
      contentAlignment = Alignment.Center,
    ) {
      val desktopAspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
      val showBottomNavBar =
        profile.isAndroidHost &&
          androidBottomNavEnabled &&
          !extendState.enabled
      val bottomNavBarHeight = 40.dp
      val maxVideoContainerH = if (showBottomNavBar) {
        (maxHeight - bottomNavBarHeight).coerceAtLeast(1.dp)
      } else {
        maxHeight
      }
      val availAspect = maxWidth.value.coerceAtLeast(1f) / maxVideoContainerH.value.coerceAtLeast(1f)
      val (videoWidthDp, videoHeightDp) = if (desktopAspect >= availAspect) {
        maxWidth to (maxWidth / desktopAspect)
      } else {
        (maxVideoContainerH * desktopAspect) to maxVideoContainerH
      }

      val cwPx = with(imeDensity) { maxWidth.toPx() }
      val chPx = with(imeDensity) { maxHeight.toPx() }
      val videoWidthPx = with(imeDensity) { videoWidthDp.toPx() }
      val videoHeightPx = with(imeDensity) { videoHeightDp.toPx() }
      val bottomNavBarHeightPx = if (showBottomNavBar) with(imeDensity) { bottomNavBarHeight.toPx() } else 0f
      val topSafePx = with(imeDensity) { 12.dp.toPx() }
      val clearancePx = with(imeDensity) { 64.dp.toPx() }
      val desktopRect = ImeViewportPanCalculator.ViewportRect(
        leftPx = ((cwPx - videoWidthPx) * 0.5f).coerceAtLeast(0f),
        topPx = ((chPx - (videoHeightPx + bottomNavBarHeightPx)) * 0.5f).coerceAtLeast(0f),
        widthPx = videoWidthPx,
        heightPx = videoHeightPx,
      )
      val computedMaxPanPx = if (effectivePanPhase.isOpening || effectivePanPhase.isClosing) {
        ImeViewportPanCalculator.computeMaxPanPx(
          containerHeightPx = chPx,
          desktopRectTopPx = desktopRect.topPx,
          desktopRectHeightPx = desktopRect.heightPx,
          imeBottomPx = effectivePanPhase.fullBottomPx,
          pcBarHeightPx = effectivePanPhase.extraBarHeightPx,
          topSafePx = topSafePx,
        )
      } else {
        0f
      }
      val cursorSnapshot = if (anyKeyboardEngaged) liveCursorProvider() else null
      val activeCursor = cursorSnapshot?.takeIf { it.x > 0 || it.y > 0 }
      val autoPanPx = if (effectivePanPhase.isOpening) {
        val anchor = ImeViewportPanCalculator.resolveFocusAnchor(
          caretValid = effectiveCaretState.valid,
          caretY = effectiveCaretState.y,
          caretDesktopHeight = effectiveCaretState.desktopHeight,
          cursorY = activeCursor?.y ?: fallbackCursorYProvider(),
          cursorDesktopHeight = activeCursor?.desktopHeight ?: 0,
          fallbackCursorY = fallbackCursorYProvider(),
          remoteHeight = remoteHeight,
        )
        val allowHysteresis = hasSettledOpen && !effectivePanPhase.isAnimating
        ImeViewportPanCalculator.computeTargetPanPx(
          containerHeightPx = chPx,
          desktopRectTopPx = desktopRect.topPx,
          desktopRectHeightPx = desktopRect.heightPx,
          cursorY = anchor.y,
          desktopHeight = anchor.desktopHeight,
          imeBottomPx = effectivePanPhase.fullBottomPx,
          pcBarHeightPx = effectivePanPhase.extraBarHeightPx,
          currentPanPx = trackedAutoPanPx,
          clearancePx = clearancePx,
          topSafePx = topSafePx,
          forceRecenter = !allowHysteresis || (!wasCaretValid && effectiveCaretState.valid),
        )
      } else if (effectivePanPhase.isClosing) {
        currentAutoPanPx.coerceIn(0f, computedMaxPanPx)
      } else {
        0f
      }
      val desiredRestingPanPx = when {
        effectivePanPhase.isOpening -> (autoPanPx + manualPanDeltaPx).coerceIn(0f, computedMaxPanPx)
        effectivePanPhase.isClosing -> lastOpenRestingPanPx.coerceAtLeast(0f)
        else -> 0f
      }

      LaunchedEffect(
        imeVisible,
        imeBottomPx,
        systemImeModeActive,
        pcKeyboardEngaged,
        effectivePanPhase.isOpening,
        effectivePanPhase.isClosing,
        effectivePanPhase.isAnimating,
        effectivePanPhase.fullBottomPx,
        autoPanPx,
        desiredRestingPanPx,
        computedMaxPanPx,
        effectiveCaretState.valid,
      ) {
        prevImeBottomPx = imeBottomPx
        if (effectivePanPhase.isOpening && effectivePanPhase.fullBottomPx > 0f) {
          lastOpenImeHeightPx = effectivePanPhase.fullBottomPx
          lastOpenRestingPanPx = desiredRestingPanPx
          if (effectivePanPhase.isAnimating) {
            hadOsAnimatedIme = true
          } else {
            hasSettledOpen = true
          }
        } else if (effectivePanPhase.isClosing) {
          hadOsAnimatedIme = true
          hasSettledOpen = false
        }
        trackedAutoPanPx = autoPanPx
        maxPanPx = computedMaxPanPx
        currentAutoPanPx = autoPanPx
        currentTargetPanPx = desiredRestingPanPx
        wasCaretValid = anyKeyboardEngaged && effectiveCaretState.valid

        if (wasImeVisible && !imeVisible && !imePhase.isOpening && systemImeModeActive && !showShortcutEditor && !showPortForwardDialog && !showFileTransferPage) {
          onToggleSoftKeyboard(false)
        }
        if (!effectivePanPhase.isOpening && !effectivePanPhase.isClosing) {
          trackedAutoPanPx = 0f
          manualPanDeltaPx = 0f
          maxPanPx = 0f
          currentAutoPanPx = 0f
          currentTargetPanPx = 0f
          lastOpenImeHeightPx = 0f
          lastOpenRestingPanPx = 0f
          wasCaretValid = false
          hasSettledOpen = false
        }
        wasImeVisible = imeVisible
      }

      LaunchedEffect(effectivePanPhase.isVisible, effectiveCaretState, desiredRestingPanPx, computedMaxPanPx) {
        if (effectivePanPhase.isVisible) {
          Log.i(
            "LdqCaret",
            "pan target=$desiredRestingPanPx auto=$autoPanPx manual=$manualPanDeltaPx max=$computedMaxPanPx " +
              "bottom=${effectivePanPhase.fullBottomPx} prog=${effectivePanPhase.progress} anim=${effectivePanPhase.isAnimating} " +
              "bar=${effectivePanPhase.extraBarHeightPx} caret=(${effectiveCaretState.valid},${effectiveCaretState.y}/${effectiveCaretState.desktopHeight}) " +
              "rawValid=${caretState.valid} " +
              "cursor=(${cursorSnapshot?.visible},${cursorSnapshot?.y}/${cursorSnapshot?.desktopHeight}) " +
              "fallbackY=${fallbackCursorYProvider()}",
          )
        }
      }

      LaunchedEffect(
        effectivePanPhase.isOpening,
        effectivePanPhase.isClosing,
        effectivePanPhase.isAnimating,
        desiredRestingPanPx,
      ) {
        when {
          effectivePanPhase.isOpening -> {
            if (!hasStartedOpenPan) {
              hasStartedOpenPan = true
              if (effectivePanPhase.isAnimating) {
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
          effectivePanPhase.isClosing -> {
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

      val snapBaseOnFirstFrame = effectivePanPhase.isOpening && effectivePanPhase.isAnimating && !hasStartedOpenPan
      val effectiveImeProgress = when {
        effectivePanPhase.isVisible || effectivePanPhase.isOpening || effectivePanPhase.isClosing ->
          effectivePanPhase.progress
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
        // Hold the crisp static transition cover until the new SurfaceView renders its first live
        // frame (matching FloatingSessionOverlay) and nudge the host for recovery IDRs if needed,
        // instead of dropping to a pure black screen after 800ms on low-FPS desktops.
        var retries = 0
        while (retries < 10) {
          delay(if (retries == 0) 550L else 850L)
          if (RemoteSessionCoordinator.getSession(sessionId)?.fullscreenTransitionSnapshotFlow?.value?.id != snap.id) {
            return@LaunchedEffect
          }
          onRequestKeyFrame()
          retries += 1
        }
        if (RemoteSessionCoordinator.getSession(sessionId)?.fullscreenTransitionSnapshotFlow?.value?.id == snap.id) {
          transitionCoverAlpha.animateTo(
            targetValue = 0f,
            animationSpec = tween(durationMillis = 60),
          )
          onClearTransitionSnapshot(snap.id)
        }
      }

      Column(
        modifier = Modifier.graphicsLayer {
          val liveBasePan = if (snapBaseOnFirstFrame) desiredRestingPanPx else panAnimatable.value
          translationY = -(liveBasePan * effectiveImeProgress).coerceAtLeast(0f)
        },
        horizontalAlignment = Alignment.CenterHorizontally,
      ) {
        Box(
          modifier = Modifier.size(width = videoWidthDp, height = videoHeightDp),
        ) {
          key(profile.sessionProtocol, renderSurfaceResetEpoch) {
            AndroidView(
              factory = onCreateSurfaceView,
              update = { view ->
                view.setPointerCaptureEnabled(profile.usePointerCapture && !extendState.enabled && !profile.isAndroidHost)
                view.setViewOnlyMode(viewOnly)
                view.setMacOsHost(profile.isMacOsHost)
                view.setWindowsStreamNativePinchEnabled(profile.supportsWindowsNativeTouch)
                view.setWindowsNativeStylusConfig(
                  enabled = profile.supportsWindowsNativeStylus && profile.windowsNativeStylus,
                  sideButtonAsEraser = profile.stylusSideButtonAsEraser,
                )
                if (extendState.enabled) {
                  view.setTabletMultiTouchMode(extendState.touchTab == 0 && extendState.tabletMultiTouch && !extendState.virtualMouse)
                  view.setAndroidEdgeGesturesEnabled(false)
                  view.setWindowsNativeTouchGesturesEnabled(false)
                  view.updateTouchConfig(
                    if (extendState.touchTab == 0 && !extendState.virtualMouse) TouchInputMode.DIRECT_TOUCH
                    else TouchInputMode.FULLSCREEN_TOUCHPAD,
                    profile.naturalScroll,
                    profile.threeFingerDrag,
                    profile.pointerAcceleration,
                  )
                } else {
                  view.setTabletMultiTouchMode(profile.usesNativeMultiTouch)
                  view.setAndroidEdgeGesturesEnabled(
                    profile.isAndroidHost &&
                      profile.touchInputMode == TouchInputMode.DIRECT_TOUCH &&
                      androidEdgeGesturesEnabled,
                  )
                  view.setWindowsNativeTouchGesturesEnabled(
                    profile.supportsWindowsNativeTouch &&
                      profile.touchInputMode == TouchInputMode.DIRECT_TOUCH &&
                      profile.windowsNativeTouchGestures,
                  )
                  view.updateTouchConfig(
                    profile.touchInputMode,
                    profile.naturalScroll,
                    profile.threeFingerDrag,
                    profile.pointerAcceleration,
                  )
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
            onRelease = onReleaseCursorView,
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
        if (showBottomNavBar) {
          AndroidBottomNavBar(
            modifier = Modifier
              .width(videoWidthDp)
              .height(bottomNavBarHeight)
              .registerBlockingOverlay(overlayRegistry, "android_bottom_nav"),
            viewOnly = viewOnly,
            onSendNav = onSendAndroidNav,
            onForwardCanvasBottomSwipe = onForwardCanvasBottomSwipe,
          )
        }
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
            "peer_unpaired" -> "配对已解除"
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
            "peer_unpaired" -> "对方已解除配对"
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
            isTakeoverOrKick && (discState?.endKind == "control_denied" || discState?.endKind == "peer_unpaired") -> null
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
          .safeDrawingPadding()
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

    val showAccessoryBar =
      (systemImeModeActive || ((imeEngaged || imePhase.isClosing) && !pcKeyboardEngaged)) &&
        !toolbarExpanded &&
        !viewOnly &&
        !showFileTransferPage
    val showPcKeyboard =
      (pcKeyboardEngaged || pcKeyboardRevealAnim.value > 0.001f) &&
        !toolbarExpanded &&
        !viewOnly &&
        !showFileTransferPage

    if (!isFloatingMode && !toolbarExpanded && !showFileTransferPage) {
      val reservedAccessoryBarHeightPx = if (showAccessoryBar) {
        rememberedPcBarHeightPx.takeIf { it > 0 } ?: defaultPcBarHeightPx
      } else {
        0
      }
      val reservedPcKeyboardBottomPx = if (showPcKeyboard) {
        (currentPcKeyboardHeightPx * pcKeyboardRevealAnim.value.coerceIn(0f, 1f)).roundToInt()
      } else {
        0
      }
      val showMicFloatingOrb =
        !viewOnly &&
          !extendState.enabled &&
          isConnected &&
          profile.supportsStreamMicrophone &&
          profile.showMicFloatingButton
      DraggableSessionFloatingButtons(
        isConnected = isConnected,
        keyboardActive = softKeyboardActive || imeVisible,
        viewOnly = viewOnly,
        accessoryBarHeightPx = reservedAccessoryBarHeightPx,
        accessoryRevealFraction = accessoryBarRevealFraction,
        pcKeyboardBottomPx = reservedPcKeyboardBottomPx,
        overlayRegistry = overlayRegistry,
        onOpenPanel = { xf, yf ->
          panelAnchorXFraction = xf
          panelAnchorYFraction = yf
          toolbarExpanded = true
        },
        onToggleKeyboard = { onToggleSoftKeyboard(!(softKeyboardActive || imeVisible)) },
        showMicButton = showMicFloatingOrb,
        micState = micState,
        micLevelProvider = micLevelProvider,
        onToggleMicrophone = onToggleMicrophone,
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
        preferredScreenKeyboard = preferredScreenKeyboard,
        onSelectPreferredScreenKeyboard = onSelectPreferredScreenKeyboard,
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
        RemoteSessionControlPanelCard(
          profile = profile,
          sessionState = sessionState,
          stats = stats,
          elapsedSeconds = elapsedSeconds,
          networkLabel = networkLabel,
          a11yEnabled = a11yEnabled,
          a11yBypassed = a11yBypassed,
          multiControlEnabled = multiControlEnabled,
          isConnected = isConnected,
          isMuted = isMuted,
          muteLocked = muteLocked,
          viewOnly = viewOnly,
          isPortraitOrientation = isPortraitOrientation,
          hasOverlayPermission = hasOverlayPermission,
          softKeyboardActive = softKeyboardActive,
          imeVisible = imeVisible,
          preferredScreenKeyboard = preferredScreenKeyboard,
          onSelectPreferredScreenKeyboard = onSelectPreferredScreenKeyboard,
          showStatsHud = showStatsHud,
          onToggleStatsHud = { showStatsHud = it },
          androidKeepUnlocked = androidKeepUnlocked,
          androidDimScreen = androidDimScreen,
          panelWidth = panelWidth,
          panelMaxHeight = panelMaxHeight,
          isInteractive = toolbarExpanded,
          isFloatingPopupMode = false,
          modifier = Modifier.then(
            if (toolbarExpanded) {
              Modifier.registerBlockingOverlay(overlayRegistry, "control_panel")
            } else {
              Modifier
            },
          ),
          onDismissPanel = { toolbarExpanded = false },
          onDisconnect = onDisconnect,
          micState = micState,
          onToggleMicrophone = onToggleMicrophone,
          onToggleMute = onToggleMute,
          onAudioVolumeLiveChange = onAudioVolumeLiveChange,
          onToggleMuteWhenUnfocused = onToggleMuteWhenUnfocused,
          onToggleRedirectClipboard = onToggleRedirectClipboard,
          onToggleViewOnly = onToggleViewOnly,
          onToggleSoftKeyboard = onToggleSoftKeyboard,
          onEnterOrExitFloating = onEnterFloatingWindow,
          onOpenOverlayGuide = { showOverlayPermissionGuide = true },
          onToggleScreenOrientation = onToggleScreenOrientation,
          onSendWinKey = onSendWinKey,
          onSendCtrlAltDel = onSendCtrlAltDel,
          onSendMacCmdTab = onSendMacCmdTab,
          onSendMacSpotlight = onSendMacSpotlight,
          onSendAndroidNav = onSendAndroidNav,
          onToggleAndroidKeepUnlocked = onToggleAndroidKeepUnlocked,
          onToggleAndroidDimScreen = onToggleAndroidDimScreen,
          onSyncClipboard = onSyncClipboard,
          onApplySettings = onApplySettings,
          displayList = displayList,
          encoderList = encoderList,
          onSelectDisplay = onSelectDisplay,
          onSwitchTransportMode = onSwitchTransportMode,
          onReconnect = onReconnect,
          onOpenFileTransfer = {
            toolbarExpanded = false
            showFileTransferPage = true
          },
          onOpenPortForwardDialog = { existing ->
            editingPortForwardRule = existing
            showPortForwardDialog = true
          },
          onOpenAccessibilityGuide = { showAccessibilityGuide = true },
          onOpenAccessibilitySettings = onOpenAccessibilitySettings,
          onOpenTouchpadGestureGuide = { showTouchpadGestureGuide = true },
          onAndroidNavPrefsChanged = {
            androidBottomNavEnabled = panelPrefs.getBoolean("android_host_bottom_nav_enabled", false)
            androidEdgeGesturesEnabled = panelPrefs.getBoolean("android_host_edge_gestures_enabled", true)
          },
          onLocalTextInputFocusChanged = onLocalTextInputFocusChanged,
        )
      }
    }

    val panStepPx = with(imeDensity) { 80.dp.toPx() }
    LaunchedEffect(
      toolbarExpanded,
      viewOnly,
      showShortcutEditor,
      showPortForwardDialog,
      showFileTransferPage,
      pcKeyboardEngaged,
    ) {
      if (!pcKeyboardEngaged || toolbarExpanded || viewOnly || showShortcutEditor || showPortForwardDialog || showFileTransferPage) {
        pcKeyboardController.releaseAll()
      }
    }

    if (showAccessoryBar) {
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
        onSwitchToPcKeyboard = if (profile.isAndroidHost) {
          null
        } else {
          { onSwitchKeyboardMode(ActiveScreenKeyboardMode.PC_KEYBOARD) }
        },
        onSyncClipboard = onSyncClipboard,
        onDismissKeyboard = { onToggleSoftKeyboard(false) },
      )
    } else {
      LaunchedEffect(accessoryKeyController) {
        accessoryKeyController.releaseAll()
      }
    }

    if (showPcKeyboard) {
      VirtualPcKeyboard(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .graphicsLayer {
            val hidden = pcKeyboardRevealAnim.value <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = currentPcKeyboardHeightPx * (1f - pcKeyboardRevealAnim.value)
          }
          .onSizeChanged { size ->
            if (size.height > 0) {
              rememberedPcKeyboardHeightPx = size.height
            }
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
        remoteImeState = remoteImeState,
        onToggleRemoteIme = onToggleRemoteIme,
        isMacOsHost = profile.isMacOsHost,
        portraitExpanded = pcKeyboardPortraitExpanded,
        onTogglePortraitExpanded = onTogglePcKeyboardPortraitExpanded,
        showTabletSideNumpad = pcKeyboardTabletSideNumpad,
        onToggleTabletSideNumpad = onTogglePcKeyboardTabletSideNumpad,
        canPanUp = pcKeyboardEngaged && maxPanPx > 0f && currentTargetPanPx < maxPanPx - 1f,
        canPanDown = pcKeyboardEngaged && maxPanPx > 0f && currentTargetPanPx > 1f,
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
        onSwitchToSystemKeyboard = {
          onSwitchKeyboardMode(ActiveScreenKeyboardMode.SYSTEM_IME)
        },
        onDismissKeyboard = { onToggleSoftKeyboard(false) },
      )
    }

    val activeToastText = when {
      backHintVisible && !isFloatingMode && !toolbarExpanded -> SESSION_BACK_TO_HOME_HINT_TEXT
      localToastVisible && !isFloatingMode && localToastMessage.isNotBlank() -> localToastMessage
      else -> ""
    }
    val activeToastTone = if (backHintVisible && !isFloatingMode && !toolbarExpanded) {
      RemoteSessionCoordinator.SessionToastTone.INFO
    } else {
      localToastTone
    }
    val toastDotColor = when (activeToastTone) {
      RemoteSessionCoordinator.SessionToastTone.WARNING -> StatusWarning
      RemoteSessionCoordinator.SessionToastTone.DANGER -> StatusDanger
      RemoteSessionCoordinator.SessionToastTone.INFO -> AccentCool
    }
    val toastBorderColor = when (activeToastTone) {
      RemoteSessionCoordinator.SessionToastTone.WARNING -> StatusWarning.copy(alpha = 0.48f)
      RemoteSessionCoordinator.SessionToastTone.DANGER -> StatusDanger.copy(alpha = 0.48f)
      RemoteSessionCoordinator.SessionToastTone.INFO -> BorderStrong.copy(alpha = 0.70f)
    }
    AnimatedVisibility(
      visible = activeToastText.isNotEmpty(),
      enter = fadeIn(animationSpec = tween(140)),
      exit = fadeOut(animationSpec = tween(180)),
      modifier = Modifier
        .align(Alignment.BottomCenter)
        .safeDrawingPadding()
        .padding(start = 16.dp, end = 16.dp, bottom = 28.dp),
    ) {
      Surface(
        modifier = Modifier.widthIn(max = 460.dp),
        shape = RoundedCornerShape(22.dp),
        color = SurfaceBase.copy(alpha = 0.92f),
        border = BorderStroke(1.dp, toastBorderColor),
        shadowElevation = 8.dp,
      ) {
        Row(
          modifier = Modifier.padding(horizontal = 16.dp, vertical = 9.dp),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
          StatusDot(color = toastDotColor)
          Text(
            text = activeToastText,
            style = MaterialTheme.typography.labelMedium,
            fontWeight = FontWeight.Medium,
            color = TextPrimary,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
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
        isWindowsNativeTouchMode = profile.supportsWindowsNativeTouch && profile.touchInputMode == TouchInputMode.DIRECT_TOUCH,
        supportsWindowsNativePinch = profile.supportsWindowsNativeTouch,
        threeFingerDragEnabled = profile.threeFingerDrag,
        windowsNativeTouchGesturesEnabled = profile.windowsNativeTouchGestures,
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
  val jitterLine = if (stats.rttMs >= 0 && stats.jitterMs >= 0) {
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
    color = Color(0xFFEF4444),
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

internal fun resolveActiveNetworkLabel(context: Context): String {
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
  isLinuxProportionalScale: Boolean = false,
  scalePercent: Int = 100,
): Boolean {
  val connected = sessionState as? RdpSessionState.Connected ?: return false
  if (connected.width <= 0 || connected.height <= 0 || targetWidth <= 0 || targetHeight <= 0) {
    return false
  }
  if (connected.width == targetWidth && connected.height == targetHeight) {
    return false
  }
  if (isLinuxProportionalScale && scalePercent > 100) {
    val expW = (((targetWidth * 100.0 / scalePercent) / 2.0).roundToInt() * 2).coerceIn(640, 4096)
    val expH = (((targetHeight * 100.0 / scalePercent) / 2.0).roundToInt() * 2).coerceIn(480, 4096)
    if (kotlin.math.abs(connected.width - expW) <= 4 && kotlin.math.abs(connected.height - expH) <= 4) {
      return false
    }
  }
  return true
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
internal fun PeripheralGroupHeader(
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
internal fun StatsDetailGrid(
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
internal fun MultiPathProbeCard(
  activeRoute: String,
  activeAddr: String,
  candidates: List<com.ldq.rdp.tunnel.RouteQualitySnapshot>,
  fallbackSummary: String,
  onSelectRoute: ((com.ldq.rdp.tunnel.RouteQualitySnapshot) -> Unit)? = null,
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
              modifier = Modifier
                .fillMaxWidth()
                .let { mod ->
                  if (onSelectRoute != null && !isActive && cand.reachable) {
                    mod.clickable { onSelectRoute(cand) }
                  } else {
                    mod
                  }
                },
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
internal fun MetricTile(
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
  MICROPHONE,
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
  val micPx: Pair<Float, Float> = controlPx,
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

/**
 * Resolves overlap for a yielding button against one or more already-placed buttons.
 * Preserves smooth single-step chain pushing (A -> B -> C) when the closest blocker suffices,
 * and falls back to exact multi-circle tangent / wall-intersection candidates when squeezed
 * between multiple obstacles or in a tight corner.
 */
private fun resolveFloatingButtonAgainstObstaclesPx(
  bounds: FloatingButtonBoundsPx,
  obstacles: List<Pair<Float, Float>>,
  targetPx: Pair<Float, Float>,
  minSeparationPx: Float,
): Pair<Float, Float> {
  val raw = bounds.clampPoint(targetPx.first, targetPx.second)
  if (minSeparationPx <= 0f || obstacles.isEmpty()) return raw

  fun dist(a: Pair<Float, Float>, b: Pair<Float, Float>): Float =
    hypot((b.first - a.first).toDouble(), (b.second - a.second).toDouble()).toFloat()

  fun clearsAll(p: Pair<Float, Float>): Boolean =
    obstacles.all { dist(p, it) >= minSeparationPx - 0.05f }

  if (clearsAll(raw)) return raw

  if (obstacles.size == 1) {
    return resolveFloatingButtonCollisionPx(
      bounds = bounds,
      primaryPx = obstacles[0],
      secondaryPx = raw,
      minSeparationPx = minSeparationPx,
    ).second
  }

  val closestBlocker = obstacles.minByOrNull { dist(raw, it) }!!
  val singleResolved = resolveFloatingButtonCollisionPx(
    bounds = bounds,
    primaryPx = closestBlocker,
    secondaryPx = raw,
    minSeparationPx = minSeparationPx,
  ).second
  if (clearsAll(singleResolved)) return singleResolved

  val candidates = ArrayList<Pair<Float, Float>>(36)
  val r = minSeparationPx
  val rSq = r * r
  val eps = 1e-3f

  fun addIfInBounds(x: Float, y: Float) {
    if (x in (bounds.minX - eps)..(bounds.maxX + eps) &&
      y in (bounds.minY - eps)..(bounds.maxY + eps)
    ) {
      candidates.add(bounds.clampPoint(x, y))
    }
  }

  // 1. Circle-circle intersections between pairs of placed obstacles (exact 2-obstacle tangent pockets).
  for (i in obstacles.indices) {
    val (x0, y0) = obstacles[i]
    for (j in i + 1 until obstacles.size) {
      val (x1, y1) = obstacles[j]
      val dx = x1 - x0
      val dy = y1 - y0
      val d = hypot(dx.toDouble(), dy.toDouble()).toFloat()
      if (d > 1e-3f && d <= 2f * r + 0.05f) {
        val halfD = (d * 0.5f).coerceAtMost(r)
        val h = sqrt((rSq - halfD * halfD).coerceAtLeast(0f).toDouble()).toFloat()
        val mx = (x0 + x1) * 0.5f
        val my = (y0 + y1) * 0.5f
        val nx = -dy / d
        val ny = dx / d
        addIfInBounds(mx + nx * h, my + ny * h)
        addIfInBounds(mx - nx * h, my - ny * h)
      }
    }
  }

  // 2. Single-obstacle pushes & circle-wall intersections for every placed obstacle.
  val wallXs = listOf(bounds.minX, bounds.maxX).distinct()
  val wallYs = listOf(bounds.minY, bounds.maxY).distinct()
  for (obs in obstacles) {
    val (ox, oy) = obs
    candidates.add(resolveFloatingButtonCollisionPx(bounds, obs, raw, r).second)
    candidates.add(resolveFloatingButtonCollisionPx(bounds, obs, singleResolved, r).second)
    for (ex in wallXs) {
      val remSq = rSq - (ex - ox) * (ex - ox)
      if (remSq >= 0f) {
        val remY = sqrt(remSq.toDouble()).toFloat()
        addIfInBounds(ex, oy + remY)
        addIfInBounds(ex, oy - remY)
      }
    }
    for (ey in wallYs) {
      val remSq = rSq - (ey - oy) * (ey - oy)
      if (remSq >= 0f) {
        val remX = sqrt(remSq.toDouble()).toFloat()
        addIfInBounds(ox + remX, ey)
        addIfInBounds(ox - remX, ey)
      }
    }
  }

  // 3. All 4 corners of bounds.
  candidates.add(bounds.minX to bounds.minY)
  candidates.add(bounds.maxX to bounds.minY)
  candidates.add(bounds.minX to bounds.maxY)
  candidates.add(bounds.maxX to bounds.maxY)

  val valid = candidates.filter { clearsAll(it) }
  if (valid.isNotEmpty()) {
    return valid.minWith(
      compareBy<Pair<Float, Float>>(
        { dist(it, singleResolved).toDouble() },
        { dist(it, raw).toDouble() },
        { (cx, cy) ->
          val edgeMargin = minOf(cx - bounds.minX, bounds.maxX - cx, cy - bounds.minY, bounds.maxY - cy)
          -edgeMargin.toDouble()
        },
      ),
    )
  }

  return candidates.maxByOrNull { c ->
    obstacles.minOf { dist(c, it) }
  } ?: singleResolved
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
  micXFraction: Float = 1.0f,
  micYFraction: Float = 0.74f,
  micVisible: Boolean = false,
): FloatingSessionLayoutPx {
  val bounds = computeFloatingButtonBoundsPx(
    containerWidthPx = containerWidthPx,
    containerHeightPx = containerHeightPx,
    buttonSizePx = buttonSizePx,
    edgeMarginPx = edgeMarginPx,
  )
  val rawControl = bounds.fractionToPx(controlXFraction, controlYFraction)
  val rawKeyboard = bounds.fractionToPx(keyboardXFraction, keyboardYFraction)
  val rawMic = bounds.fractionToPx(micXFraction, micYFraction)
  val minSeparationPx = buttonSizePx + minGapPx.coerceAtLeast(0f)

  if (!micVisible) {
    if (!keyboardVisible) {
      return FloatingSessionLayoutPx(
        bounds = bounds,
        controlPx = rawControl,
        keyboardPx = rawKeyboard,
        micPx = rawMic,
      )
    }
    return when (anchorButton) {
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
          micPx = rawMic,
        )
      }

      else -> {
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
          micPx = rawMic,
        )
      }
    }
  }

  val positions = linkedMapOf(
    FloatingSessionButton.CONTROL to bounds.clampPoint(rawControl.first, rawControl.second),
    FloatingSessionButton.KEYBOARD to bounds.clampPoint(rawKeyboard.first, rawKeyboard.second),
    FloatingSessionButton.MICROPHONE to bounds.clampPoint(rawMic.first, rawMic.second),
  )
  val visibleButtons = buildList {
    add(FloatingSessionButton.CONTROL)
    if (keyboardVisible) add(FloatingSessionButton.KEYBOARD)
    add(FloatingSessionButton.MICROPHONE)
  }
  val anchor = if (anchorButton in visibleButtons) anchorButton else visibleButtons.first()
  val anchorPos = positions.getValue(anchor)

  // Sort non-anchor visible buttons by spatial distance to anchor so chain pushes
  // (anchor -> middle -> far) always propagate outward regardless of enum declaration order.
  val others = visibleButtons
    .filter { it != anchor }
    .sortedWith(
      compareBy<FloatingSessionButton>(
        { btn ->
          val p = positions.getValue(btn)
          hypot((p.first - anchorPos.first).toDouble(), (p.second - anchorPos.second).toDouble())
        },
        { visibleButtons.indexOf(it) },
      ),
    )

  val placed = ArrayList<Pair<Float, Float>>(visibleButtons.size)
  placed.add(anchorPos)

  if (others.isNotEmpty()) {
    val firstOther = others[0]
    val (resolvedAnchor, resolvedFirst) = resolveFloatingButtonCollisionPx(
      bounds = bounds,
      primaryPx = positions.getValue(anchor),
      secondaryPx = positions.getValue(firstOther),
      minSeparationPx = minSeparationPx,
    )
    positions[anchor] = resolvedAnchor
    positions[firstOther] = resolvedFirst
    placed[0] = resolvedAnchor
    placed.add(resolvedFirst)
  }

  for (idx in 1 until others.size) {
    val btn = others[idx]
    val resolved = resolveFloatingButtonAgainstObstaclesPx(
      bounds = bounds,
      obstacles = placed,
      targetPx = positions.getValue(btn),
      minSeparationPx = minSeparationPx,
    )
    positions[btn] = resolved
    placed.add(resolved)
  }

  return FloatingSessionLayoutPx(
    bounds = bounds,
    controlPx = positions.getValue(FloatingSessionButton.CONTROL),
    keyboardPx = positions.getValue(FloatingSessionButton.KEYBOARD),
    micPx = positions.getValue(FloatingSessionButton.MICROPHONE),
  )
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
  pcKeyboardBottomPx: Int = 0,
): Int {
  val effectiveAccessoryPx = (accessoryBarHeightPx.coerceAtLeast(0).toFloat() * accessoryRevealFraction.coerceIn(0f, 1f)).roundToInt()
  return maxOf(
    baseBottomInsetPx.coerceAtLeast(0),
    imeBottomPx.coerceAtLeast(0) + effectiveAccessoryPx,
    pcKeyboardBottomPx.coerceAtLeast(0),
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
    if (event.isFromSource(InputDevice.SOURCE_MOUSE) || event.isFromSource(InputDevice.SOURCE_TOUCHPAD)) {
      return false
    }
    if (event.isFromSource(InputDevice.SOURCE_STYLUS)) {
      return false
    }
    for (i in 0 until event.pointerCount) {
      val tt = event.getToolType(i)
      if (tt == MotionEvent.TOOL_TYPE_MOUSE ||
        tt == MotionEvent.TOOL_TYPE_STYLUS ||
        tt == MotionEvent.TOOL_TYPE_ERASER
      ) {
        return false
      }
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
internal fun TouchpadMouseButtonsOverlay(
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
  prefsKeyPrefix: String = "floating_mouse",
) {
  val context = LocalContext.current
  val density = LocalDensity.current.density
  val touchSlopPx = remember(context) { ViewConfiguration.get(context).scaledTouchSlop.toFloat() }
  val uiPrefs = remember(context) {
    context.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  }

  val leftXPrefKey = "${prefsKeyPrefix}_left_btn_x_fraction"
  val leftYPrefKey = "${prefsKeyPrefix}_left_btn_y_fraction"
  val rightXPrefKey = "${prefsKeyPrefix}_right_btn_x_fraction"
  val rightYPrefKey = "${prefsKeyPrefix}_right_btn_y_fraction"

  var leftXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(leftXPrefKey, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var leftYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(leftYPrefKey, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var rightXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(rightXPrefKey, -1f).let { if (it in 0f..1f) it else -1f })
  }
  var rightYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(rightYPrefKey, -1f).let { if (it in 0f..1f) it else -1f })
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
            .putFloat(leftXPrefKey, leftXFraction)
            .putFloat(leftYPrefKey, leftYFraction)
            .putFloat(rightXPrefKey, rightXFraction)
            .putFloat(rightYPrefKey, rightYFraction)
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
internal fun DraggableSessionFloatingButtons(
  isConnected: Boolean,
  keyboardActive: Boolean,
  viewOnly: Boolean,
  accessoryBarHeightPx: Int = 0,
  accessoryRevealFraction: Float = 1f,
  pcKeyboardBottomPx: Int = 0,
  overlayRegistry: OverlayBoundsRegistry,
  onOpenPanel: (anchorXFraction: Float, anchorYFraction: Float) -> Unit,
  onToggleKeyboard: () -> Unit,
  prefsKeyPrefix: String = "floating",
  topSafeMarginPx: Int = 0,
  showMicButton: Boolean = false,
  micState: MicState = MicState.OFF,
  micLevelProvider: () -> Float = { 0f },
  onToggleMicrophone: (Boolean) -> Unit = {},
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

  val controlXKey = "${prefsKeyPrefix}_control_btn_x_fraction"
  val controlYKey = "${prefsKeyPrefix}_control_btn_y_fraction"
  val keyboardXKey = "${prefsKeyPrefix}_keyboard_btn_x_fraction"
  val keyboardYKey = "${prefsKeyPrefix}_keyboard_btn_y_fraction"
  val micXKey = "${prefsKeyPrefix}_mic_btn_x_fraction"
  val micYKey = "${prefsKeyPrefix}_mic_btn_y_fraction"

  var controlXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(controlXKey, 1.0f).coerceIn(0f, 1f))
  }
  var controlYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(controlYKey, 0.38f).coerceIn(0f, 1f))
  }
  var keyboardXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(keyboardXKey, 1.0f).coerceIn(0f, 1f))
  }
  var keyboardYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(keyboardYKey, 0.58f).coerceIn(0f, 1f))
  }
  var micXFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(micXKey, 1.0f).coerceIn(0f, 1f))
  }
  var micYFraction by remember {
    mutableFloatStateOf(uiPrefs.getFloat(micYKey, 0.74f).coerceIn(0f, 1f))
  }
  var activeDragButton by remember { mutableStateOf<FloatingSessionButton?>(null) }
  var anchorButton by remember { mutableStateOf(FloatingSessionButton.CONTROL) }

  var smoothedMicLevel by remember { mutableFloatStateOf(0f) }
  val liveMicLevelProvider = rememberUpdatedState(micLevelProvider)
  LaunchedEffect(showMicButton, micState) {
    if (!showMicButton || micState != MicState.STREAMING) {
      smoothedMicLevel = 0f
      return@LaunchedEffect
    }
    while (isActive) {
      val target = liveMicLevelProvider.value().coerceIn(0f, 1f)
      val alpha = if (target > smoothedMicLevel) 0.65f else 0.25f
      var next = smoothedMicLevel + (target - smoothedMicLevel) * alpha
      if (next < 0.015f && target < 0.015f) next = 0f
      if (abs(next - smoothedMicLevel) >= 0.008f || (next == 0f && smoothedMicLevel > 0f)) {
        smoothedMicLevel = next
      }
      delay(50L)
    }
  }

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
    pcKeyboardBottomPx = pcKeyboardBottomPx,
  )

  BoxWithConstraints(
    modifier = Modifier
      .fillMaxSize()
      .windowInsetsPadding(topAndHorizontalInsets)
      .padding(
        top = with(insetDensity) { topSafeMarginPx.coerceAtLeast(0).toDp() },
        bottom = with(insetDensity) { effectiveBottomInsetPx.toDp() },
      ),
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
      micXFraction = micXFraction,
      micYFraction = micYFraction,
      micVisible = showMicButton,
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
        micXFraction = if (button == FloatingSessionButton.MICROPHONE) targetXFraction else micXFraction,
        micYFraction = if (button == FloatingSessionButton.MICROPHONE) targetYFraction else micYFraction,
        micVisible = showMicButton,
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
      val (mXf, mYf) = resolved.bounds.pxToFraction(
        resolved.micPx.first,
        resolved.micPx.second,
        micXFraction,
        micYFraction,
      )
      controlXFraction = cXf
      controlYFraction = cYf
      if (!viewOnly) {
        keyboardXFraction = kXf
        keyboardYFraction = kYf
      }
      if (showMicButton) {
        micXFraction = mXf
        micYFraction = mYf
      }
    }

    fun handleDragEnd(button: FloatingSessionButton) {
      if (activeDragButton == button) {
        activeDragButton = null
      }
      val editor = uiPrefs.edit()
        .putFloat(controlXKey, controlXFraction)
        .putFloat(controlYKey, controlYFraction)
      if (!viewOnly) {
        editor
          .putFloat(keyboardXKey, keyboardXFraction)
          .putFloat(keyboardYKey, keyboardYFraction)
      }
      if (showMicButton) {
        editor
          .putFloat(micXKey, micXFraction)
          .putFloat(micYKey, micYFraction)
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

    if (showMicButton) {
      val isMicStreaming = micState == MicState.STREAMING
      val isMicWaiting = micState == MicState.WAITING
      DraggableFloatingIconButton(
        buttonId = FloatingSessionButton.MICROPHONE,
        bounds = layout.bounds,
        targetLeftPx = layout.micPx.first,
        targetTopPx = layout.micPx.second,
        isAnyButtonDragging = isAnyDragging,
        glyph = if (isMicStreaming || isMicWaiting) MinimalGlyph.MIC_ON else MinimalGlyph.MIC_OFF,
        overlayKey = "mic_button",
        overlayRegistry = overlayRegistry,
        containerColor = buttonBg,
        iconTint = when {
          isMicStreaming -> overlaySuccessColor
          isMicWaiting -> overlayWarningColor
          else -> overlayIconTint
        },
        borderColor = if (isMicStreaming) Color(0x33FFFFFF) else baseBorder,
        levelRingProgress = if (isMicStreaming) smoothedMicLevel else 0f,
        levelRingColor = if (isMicStreaming) overlaySuccessColor else Color.Transparent,
        onDragStart = { handleDragStart(FloatingSessionButton.MICROPHONE) },
        onDragTo = { xf, yf -> handleDragTo(FloatingSessionButton.MICROPHONE, xf, yf) },
        onDragEnd = { handleDragEnd(FloatingSessionButton.MICROPHONE) },
        onClick = { onToggleMicrophone(!micState.enabled) },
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
  levelRingProgress: Float = 0f,
  levelRingColor: Color = Color.Transparent,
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
    if (levelRingColor != Color.Transparent && levelRingProgress > 0.004f) {
      Canvas(modifier = Modifier.matchParentSize()) {
        val strokePx = 2.4.dp.toPx()
        val inset = strokePx * 0.5f
        val arcSize = androidx.compose.ui.geometry.Size(
          (size.width - strokePx).coerceAtLeast(1f),
          (size.height - strokePx).coerceAtLeast(1f),
        )
        drawArc(
          color = levelRingColor,
          startAngle = 90f,
          sweepAngle = levelRingProgress.coerceIn(0f, 1f) * 360f,
          useCenter = false,
          topLeft = Offset(inset, inset),
          size = arcSize,
          style = Stroke(width = strokePx, cap = StrokeCap.Round),
        )
      }
    }
  }
}

@Composable
private fun AndroidBottomNavBar(
  modifier: Modifier = Modifier,
  viewOnly: Boolean,
  onSendNav: (Int) -> Unit,
  onForwardCanvasBottomSwipe: (
    action: Int,
    downTimeMs: Long,
    eventTimeMs: Long,
    downXPx: Float,
    downYPx: Float,
    currentXPx: Float,
    currentYPx: Float,
  ) -> Boolean,
) {
  val view = LocalView.current
  val viewConfig = LocalViewConfiguration.current
  val barBg = Color(0xFF16181E)
  val topBorderCol = Color.White.copy(alpha = 0.12f)
  val liveViewOnly by rememberUpdatedState(viewOnly)
  val liveSendNav by rememberUpdatedState(onSendNav)
  val liveForwardCanvasSwipe by rememberUpdatedState(onForwardCanvasBottomSwipe)

  val navItems = remember {
    listOf(
      R.drawable.ic_android_nav_recents to "最近任务",
      R.drawable.ic_android_nav_home to "返回桌面",
      R.drawable.ic_android_nav_back to "返回",
    )
  }
  var pressedIndex by remember { mutableIntStateOf(-1) }

  Row(
    modifier = modifier
      .background(barBg)
      .drawBehind {
        val strokePx = 1.dp.toPx()
        drawLine(
          color = topBorderCol,
          start = Offset(0f, strokePx * 0.5f),
          end = Offset(size.width, strokePx * 0.5f),
          strokeWidth = strokePx,
        )
      }
      .pointerInput(Unit) {
        awaitEachGesture {
          val down = awaitFirstDown(requireUnconsumed = false)
          if (liveViewOnly) return@awaitEachGesture
          val barW = size.width.toFloat().coerceAtLeast(1f)
          val barH = size.height.toFloat().coerceAtLeast(1f)
          val touchSlop = viewConfig.touchSlop
          val downPos = down.position
          val downIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(downPos.x, barW)
          val downUptimeMs = down.uptimeMillis
          val activePointerId = down.id
          var handedOff = false
          var cancelledClick = false
          var lastPos = downPos
          var lastUptimeMs = downUptimeMs

          pressedIndex = downIdx
          down.consume()

          try {
            while (true) {
              val event = awaitPointerEvent()
              if (event.changes.any { it.id != activePointerId && it.pressed }) {
                if (handedOff) {
                  liveForwardCanvasSwipe(
                    MotionEvent.ACTION_CANCEL,
                    downUptimeMs,
                    lastUptimeMs.coerceAtLeast(downUptimeMs),
                    downPos.x,
                    downPos.y,
                    lastPos.x,
                    lastPos.y,
                  )
                  handedOff = false
                }
                cancelledClick = true
                pressedIndex = -1
                break
              }
              val change = event.changes.firstOrNull { it.id == activePointerId } ?: break
              lastPos = change.position
              lastUptimeMs = change.uptimeMillis
              change.consume()

              if (change.pressed) {
                if (!handedOff) {
                  if (lastPos.y < 0f) {
                    pressedIndex = -1
                    cancelledClick = true
                    handedOff = true
                    liveForwardCanvasSwipe(
                      MotionEvent.ACTION_DOWN,
                      downUptimeMs,
                      downUptimeMs,
                      downPos.x,
                      downPos.y,
                      downPos.x,
                      downPos.y,
                    )
                    liveForwardCanvasSwipe(
                      MotionEvent.ACTION_MOVE,
                      downUptimeMs,
                      lastUptimeMs.coerceAtLeast(downUptimeMs),
                      downPos.x,
                      downPos.y,
                      lastPos.x,
                      lastPos.y,
                    )
                  } else {
                    val curIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(lastPos.x, barW)
                    if (curIdx != downIdx || lastPos.y > barH || abs(lastPos.x - downPos.x) > touchSlop) {
                      pressedIndex = -1
                      cancelledClick = true
                    }
                  }
                } else {
                  liveForwardCanvasSwipe(
                    MotionEvent.ACTION_MOVE,
                    downUptimeMs,
                    lastUptimeMs.coerceAtLeast(downUptimeMs),
                    downPos.x,
                    downPos.y,
                    lastPos.x,
                    lastPos.y,
                  )
                }
              } else {
                pressedIndex = -1
                if (handedOff) {
                  liveForwardCanvasSwipe(
                    MotionEvent.ACTION_UP,
                    downUptimeMs,
                    lastUptimeMs.coerceAtLeast(downUptimeMs),
                    downPos.x,
                    downPos.y,
                    lastPos.x,
                    lastPos.y,
                  )
                  handedOff = false
                } else if (!cancelledClick) {
                  val curIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(lastPos.x, barW)
                  val inBounds = lastPos.y in 0f..barH && curIdx == downIdx
                  if (inBounds && hypot(lastPos.x - downPos.x, lastPos.y - downPos.y) <= touchSlop * 1.5f) {
                    view.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
                    liveSendNav(AndroidBottomNavSwipeHelper.actionForTabIndex(downIdx))
                  }
                }
                break
              }
            }
          } finally {
            if (handedOff) {
              liveForwardCanvasSwipe(
                MotionEvent.ACTION_CANCEL,
                downUptimeMs,
                lastUptimeMs.coerceAtLeast(downUptimeMs),
                downPos.x,
                downPos.y,
                lastPos.x,
                lastPos.y,
              )
            }
            pressedIndex = -1
          }
        }
      },
    verticalAlignment = Alignment.CenterVertically,
  ) {
    navItems.forEachIndexed { idx, (iconRes, label) ->
      val isPressed = pressedIndex == idx && !viewOnly
      val highlightAlpha by animateFloatAsState(
        targetValue = if (isPressed) 1f else 0f,
        animationSpec = tween(durationMillis = if (isPressed) 45 else 150),
        label = "bottom_nav_highlight_$idx",
      )
      val iconScale by animateFloatAsState(
        targetValue = if (isPressed) 0.88f else 1f,
        animationSpec = tween(durationMillis = if (isPressed) 45 else 150),
        label = "bottom_nav_scale_$idx",
      )
      val iconTint = if (viewOnly) {
        Color(0xFFE5E7EB).copy(alpha = 0.36f)
      } else {
        lerp(Color(0xFFE5E7EB).copy(alpha = 0.90f), Color.White, highlightAlpha)
      }
      Box(
        modifier = Modifier
          .weight(1f)
          .fillMaxHeight()
          .padding(horizontal = 8.dp, vertical = 4.dp)
          .clip(RoundedCornerShape(10.dp))
          .background(Color.White.copy(alpha = 0.14f * highlightAlpha)),
        contentAlignment = Alignment.Center,
      ) {
        Icon(
          painter = painterResource(iconRes),
          contentDescription = label,
          tint = iconTint,
          modifier = Modifier
            .size(18.dp)
            .graphicsLayer {
              scaleX = iconScale
              scaleY = iconScale
            },
        )
      }
    }
  }
}

@Composable
internal fun SoftKeyboardAccessoryBar(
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
  onSwitchToPcKeyboard: (() -> Unit)? = null,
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
            if (onSwitchToPcKeyboard != null) {
              ImeBarChip(
                label = "电脑键盘",
                selected = false,
                textColor = LocalLdqPalette.current.controlledAccent,
                borderColor = LocalLdqPalette.current.controlledAccent.copy(alpha = 0.55f),
                onClick = onSwitchToPcKeyboard,
              )
            }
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
      PortForwardRuleEditorContent(
        existingRule = existingRule,
        existingRules = existingRules,
        showHeaderTitle = true,
        compactLabels = false,
        onSaveRule = { savedRule, _ -> onSave(savedRule) },
        onCancel = onDismiss,
        modifier = Modifier
          .padding(16.dp)
          .verticalScroll(rememberScrollState()),
      )
    }
  }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun CustomShortcutEditorDialog(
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

internal fun touchpadGestureGuideGroups(
  isMacOsHost: Boolean = false,
  isWindowsNativeTouchMode: Boolean = false,
  supportsWindowsNativePinch: Boolean = false,
  threeFingerDragEnabled: Boolean = false,
  windowsNativeTouchGesturesEnabled: Boolean = true,
): List<TouchpadGestureGuideGroup> {
  if (isWindowsNativeTouchMode) {
    return buildList {
      add(
        TouchpadGestureGuideGroup(
          title = "单指操作",
          items = listOf(
            TouchpadGestureGuideItem("轻点", "左键点击"),
            TouchpadGestureGuideItem("滑动", "触屏滚动"),
            TouchpadGestureGuideItem("长按", "鼠标右键、选词或者拖动窗口"),
          ),
        ),
      )
      add(
        TouchpadGestureGuideGroup(
          title = "双指操作",
          items = if (windowsNativeTouchGesturesEnabled) {
            listOf(
              TouchpadGestureGuideItem("轻点", "在触点位置立即触发鼠标右键"),
              TouchpadGestureGuideItem("平行滑动", "鼠标滚轮滚动（兼容 IDEA、TUI 等不支持触控滚动的软件）"),
              TouchpadGestureGuideItem("捏合 / 张开", "在浏览器、图片、PDF、画布中无级缩放"),
            )
          } else {
            listOf(
              TouchpadGestureGuideItem("捏合 / 张开", "在浏览器、图片、PDF、画布中无级缩放"),
              TouchpadGestureGuideItem("旋转", "在支持的应用中旋转画布"),
            )
          },
        ),
      )
      if (windowsNativeTouchGesturesEnabled) {
        add(
          TouchpadGestureGuideGroup(
            title = "三指系统手势",
            items = listOf(
              TouchpadGestureGuideItem("轻点", "打开 Windows 搜索（Win + S）"),
              TouchpadGestureGuideItem("上滑", "打开任务视图（Win + Tab）"),
              TouchpadGestureGuideItem("下滑", "显示桌面（Win + D）"),
              TouchpadGestureGuideItem("左滑 / 右滑", "切换窗口（Alt + Tab）"),
            ),
          ),
        )
        add(
          TouchpadGestureGuideGroup(
            title = "四指系统手势",
            items = listOf(
              TouchpadGestureGuideItem("轻点", "打开通知（Win + N）"),
              TouchpadGestureGuideItem("上滑 / 下滑", "任务视图 / 显示桌面"),
              TouchpadGestureGuideItem("左滑 / 右滑", "切换虚拟桌面（Ctrl + Win + → / ←）"),
            ),
          ),
        )
      } else {
        add(
          TouchpadGestureGuideGroup(
            title = "多指原样透传",
            items = listOf(
              TouchpadGestureGuideItem("三指及以上", "Windows 原生多点触控"),
            ),
          ),
        )
      }
    }
  }

  return listOf(
    TouchpadGestureGuideGroup(
      title = "单指操作",
      items = listOf(
        TouchpadGestureGuideItem("滑动", "移动鼠标指针"),
        TouchpadGestureGuideItem("轻点", "点击鼠标左键"),
        TouchpadGestureGuideItem("长按后滑动 / 双击按住滑动", "按住左键拖拽窗口或框选文字"),
      ),
    ),
    TouchpadGestureGuideGroup(
      title = "双指操作",
      items = listOf(
        TouchpadGestureGuideItem("轻点", "点击鼠标右键"),
        TouchpadGestureGuideItem("滑动", "鼠标滚轮滚动"),
        TouchpadGestureGuideItem(
          "捏合 / 张开",
          if (supportsWindowsNativePinch) {
            "无极缩放"
          } else {
            "缩放内容（Ctrl + 滚轮）"
          },
        ),
      ),
    ),
    TouchpadGestureGuideGroup(
      title = "三指操作",
      items = when {
        threeFingerDragEnabled -> listOf(
          TouchpadGestureGuideItem("轻点", "点击鼠标中键"),
          TouchpadGestureGuideItem("滑动", "按住左键拖拽窗口或框选文字"),
        )
        isMacOsHost -> listOf(
          TouchpadGestureGuideItem("轻点", "点击鼠标中键"),
          TouchpadGestureGuideItem("上滑", "打开调度中心（Control + ↑）"),
          TouchpadGestureGuideItem("下滑", "显示应用窗口（Control + ↓）"),
          TouchpadGestureGuideItem("左滑 / 右滑", "切换应用（Cmd + Tab）"),
        )
        else -> listOf(
          TouchpadGestureGuideItem("轻点", "点击鼠标中键"),
          TouchpadGestureGuideItem("上滑", "打开任务视图（Win + Tab）"),
          TouchpadGestureGuideItem("下滑", "显示桌面（Win + D）"),
          TouchpadGestureGuideItem("左滑 / 右滑", "切换窗口（Alt + Tab）"),
        )
      },
    ),
    TouchpadGestureGuideGroup(
      title = "四指操作",
      items = if (isMacOsHost) {
        listOf(
          TouchpadGestureGuideItem("轻点", "打开聚焦搜索（Cmd + Space）"),
          TouchpadGestureGuideItem("上滑 / 下滑", "调度中心 / 应用窗口（Control + ↑ / ↓）"),
          TouchpadGestureGuideItem("左滑 / 右滑", "切换桌面（Control + → / ←）"),
        )
      } else {
        listOf(
          TouchpadGestureGuideItem("轻点", "打开通知（Win + N）"),
          TouchpadGestureGuideItem("上滑 / 下滑", "任务视图 / 显示桌面（Win + Tab / Win + D）"),
          TouchpadGestureGuideItem("左滑 / 右滑", "切换桌面（Ctrl + Win + → / ←）"),
        )
      },
    ),
  )
}

@Composable
internal fun TouchpadGestureGuideDialog(
  isMacOsHost: Boolean = false,
  isWindowsNativeTouchMode: Boolean = false,
  supportsWindowsNativePinch: Boolean = false,
  threeFingerDragEnabled: Boolean = false,
  windowsNativeTouchGesturesEnabled: Boolean = true,
  customTitle: String? = null,
  customGroups: List<TouchpadGestureGuideGroup>? = null,
  onDismiss: () -> Unit,
) {
  val groups = remember(
    isMacOsHost,
    isWindowsNativeTouchMode,
    supportsWindowsNativePinch,
    threeFingerDragEnabled,
    windowsNativeTouchGesturesEnabled,
    customGroups,
  ) {
    customGroups ?: touchpadGestureGuideGroups(
      isMacOsHost = isMacOsHost,
      isWindowsNativeTouchMode = isWindowsNativeTouchMode,
      supportsWindowsNativePinch = supportsWindowsNativePinch,
      threeFingerDragEnabled = threeFingerDragEnabled,
      windowsNativeTouchGesturesEnabled = windowsNativeTouchGesturesEnabled,
    )
  }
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
            text = customTitle ?: if (isWindowsNativeTouchMode) "Windows 原生触屏手势指南" else "全屏触控板手势操作指南",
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
  val chipShape = RoundedCornerShape(7.dp)
  Surface(
    modifier = Modifier
      .height(28.dp)
      .clip(chipShape)
      .clickable(enabled = enabled, onClick = onClick),
    shape = chipShape,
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
internal const val RELEASED_POINTER_PROMPT_DELAY_MS = 450L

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

internal fun canSwitchSessionInPlaceOnNewIntent(
  extendRequested: Boolean,
  currentIsExtend: Boolean,
): Boolean = !extendRequested && !currentIsExtend

/** Determines whether a new Intent delivered to singleTask RemoteSessionActivity targets a different or ended session. */
internal fun shouldRecreateSessionOnNewIntent(
  resumeActive: Boolean,
  extendRequested: Boolean,
  currentIsExtend: Boolean,
  requestedProfileId: String?,
  currentProfileId: String,
  requestedSessionId: String? = null,
  currentSessionId: String = currentProfileId,
  sessionEndedOrError: Boolean,
): Boolean {
  if (resumeActive && !extendRequested) {
    return !requestedSessionId.isNullOrBlank() && requestedSessionId != currentSessionId
  }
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
