package com.ldq.rdp.ui.session

import android.animation.Animator
import android.animation.AnimatorListenerAdapter
import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Outline
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.PorterDuff
import android.graphics.RectF
import android.graphics.SurfaceTexture
import android.graphics.Typeface
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.Selection
import android.text.TextUtils
import android.util.DisplayMetrics
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.Surface
import android.view.TextureView
import android.view.VelocityTracker
import android.view.View
import android.view.ViewConfiguration
import android.view.ViewOutlineProvider
import android.view.WindowInsets
import android.view.WindowManager
import android.view.animation.DecelerateInterpolator
import android.view.animation.OvershootInterpolator
import android.view.animation.PathInterpolator
import android.view.inputmethod.BaseInputConnection
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.ComposeView
import androidx.compose.ui.platform.ViewCompositionStrategy
import androidx.compose.ui.unit.dp
import androidx.core.graphics.createBitmap
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.ViewModelStoreOwner
import androidx.lifecycle.setViewTreeLifecycleOwner
import androidx.lifecycle.setViewTreeViewModelStoreOwner
import androidx.savedstate.SavedStateRegistry
import androidx.savedstate.SavedStateRegistryController
import androidx.savedstate.SavedStateRegistryOwner
import androidx.savedstate.setViewTreeSavedStateRegistryOwner
import com.ldq.rdp.R
import com.ldq.rdp.input.AndroidBottomNavSwipeHelper
import com.ldq.rdp.input.AndroidEdgeGestureDetector
import com.ldq.rdp.input.DirectTouchBoundsFilter
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.SoftKeyboardDispatcher
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.FloatingOverlayHandle
import com.ldq.rdp.rdp.FloatingWindowGeometry
import com.ldq.rdp.rdp.FloatingWindowGeometry.DockEdge
import com.ldq.rdp.rdp.FloatingWindowGeometry.ResizeCorner
import com.ldq.rdp.rdp.RdpEngine
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import kotlinx.coroutines.delay
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.min
import kotlin.math.roundToInt

/**
 * Interactive Android system-freeform style floating popup window for Android-to-Android control.
 *
 * Design:
 * - Slim dark top handle bar (`16dp`) featuring a centered accent pill handle (matches system freeform chrome).
 * - Dragging the handle bar moves the popup or snaps it to the left/right edge.
 * - Snapping to left/right edge proportionally shrinks the live window AND tucks it off-screen leaving a
 *   `28dp` edge sliver with a subtle chevron pill, matching [FloatingSessionOverlay]; tap or pull inward to pop open.
 * - Tapping the handle bar opens the shared Jetpack Compose [RemoteSessionControlPanelCard] beside the window.
 * - Dragging any of the four corners resizes the window smoothly while locking remote aspect ratio; quick taps
 *   on bottom corners pass cleanly through to the remote canvas.
 */
class InteractiveAndroidFloatingWindow(
  private val context: Context,
  private val session: RemoteSessionCoordinator.ActiveSession,
  private val onCloseSession: () -> Unit,
  private val onToggleMute: () -> Unit,
  private val onReturnFullscreen: () -> Unit,
  private val onToggleKeepUnlocked: (Boolean) -> Unit,
  private val onToggleDimScreen: (Boolean) -> Unit,
  private val onReconnect: () -> Unit,
  private val onFocusChanged: (Boolean) -> Unit = {},
) : FloatingOverlayHandle {
  private val sessionId: String get() = session.sessionId
  private val appContext = context.applicationContext
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val uiPrefs = appContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  private val mainHandler = Handler(Looper.getMainLooper())
  private val density = appContext.resources.displayMetrics.density

  private val edgeGestureDetector = AndroidEdgeGestureDetector()
  private val touchBoundsFilter = DirectTouchBoundsFilter()
  private val pointerController = PointerCaptureController(desktopWidth = 1080, desktopHeight = 2400)
  private val softKeyboardDispatcher = SoftKeyboardDispatcher(
    sendKey = { sc, isDown -> boundEngine?.sendKey(sc, isDown) },
    sendText = { text -> boundEngine?.sendText(text) },
  )

  private var rootView: FrameLayout? = null
  private var popupCardView: FrameLayout? = null
  private var outerBgDrawable: GradientDrawable? = null
  private var layoutParams: WindowManager.LayoutParams? = null
  private var currentBleedPx: Int = 0
  private var contentColumn: LinearLayout? = null
  private var handleBar: FrameLayout? = null
  private var handlePillView: View? = null
  private var handlePillDrawable: GradientDrawable? = null
  private var bottomNavBar: LinearLayout? = null
  private val bottomNavIconViews = ArrayList<ImageView>(3)
  private val bottomNavHighlightViews = ArrayList<View>(3)
  private var bottomNavPressedIdx: Int = -1
  private var bottomNavEnabled: Boolean = false
  private var edgeHandleView: ImageView? = null
  private var videoHost: FrameLayout? = null
  private var textureView: TextureView? = null
  private var transitionCoverView: ImageView? = null
  private var imeProxyView: PopupImeProxyView? = null
  private var statusOverlay: LinearLayout? = null
  private var statusOverlayText: TextView? = null
  private var statusReconnectBtn: TextView? = null
  private var boundsAnimator: ValueAnimator? = null
  private var cornerMorphAnimator: ValueAnimator? = null
  private var cornerMorphBitmap: Bitmap? = null
  private var cornerMorphGeneration: Int = 0
  private var resizePreviewView: ResizePreviewOverlayView? = null
  private var resizePreviewParams: WindowManager.LayoutParams? = null
  private var fadingResizePreviewView: ResizePreviewOverlayView? = null

  // Pre-warmed, kept-alive side control panel hosting the shared Compose RemoteSessionControlPanelCard.
  private var controlPanelView: PanelOverlayContainer? = null
  private var controlPanelParams: WindowManager.LayoutParams? = null
  private var controlPanelLifecycleOwner: OverlayComposeLifecycleOwner? = null
  private var controlPanelCardWidthPx: Int = 0
  private var controlPanelMaxHeightPx: Int = 0
  private var lastPanelOutsideDismissMs: Long = 0L
  private val panelExpandedState = mutableStateOf(false)
  private val panelOpenEpochState = mutableIntStateOf(0)
  private val panelPivotXFractionState = mutableFloatStateOf(0.5f)
  private val panelPivotYFractionState = mutableFloatStateOf(0.0f)
  private val panelWidthDpState = mutableFloatStateOf(280f)
  private val panelMaxHeightDpState = mutableFloatStateOf(480f)
  private val prewarmPanelRunnable = Runnable {
    if (isShowing && controlPanelView == null && !panelExpandedState.value) {
      ensureControlPanelMounted(initiallyHidden = true)
    }
  }

  private var boundEngine: RdpEngine? = null
  private var boundSurface: Surface? = null
  private var pendingTransitionCover: Bitmap? = null
  @Volatile private var awaitingFirstLiveFrame: Boolean = false
  @Volatile private var hasRenderedLiveFrame: Boolean = false
  private var coverRetryCount: Int = 0

  private var currentHostTitle: String = "手机"
  private var remoteWidth: Int = 1080
  private var remoteHeight: Int = 2400
  private var expandedWidth: Int = 0
  private var expandedHeight: Int = 0
  private var lastExpandedX: Int = 0
  private var lastExpandedY: Int = 0

  private var isMuted: Boolean = false
  private var keepUnlockedActive: Boolean = false
  private var dimScreenActive: Boolean = false
  private var imeFocused: Boolean = false
  private val imeFocusedState = mutableStateOf(false)
  private val showStatsHudState = mutableStateOf(false)
  private var connectionStatusVisible: Boolean = false
  private var connectionIsActive: Boolean = false
  private var connectionCanReconnect: Boolean = false
  private var connectionStatusText: String = ""
  private var dockEdge: DockEdge = DockEdge.NONE
  private var previewDockEdge: DockEdge = DockEdge.NONE
  private var isDraggingHandle: Boolean = false
  private var isResizingCorner: Boolean = false
  private var isPopupFocused: Boolean = true
  private var lastRootTouchDownMs: Long = 0L

  override var isShowing: Boolean = false
    private set

  private val outsideFocusCheckRunnable = Runnable {
    if (!panelExpandedState.value && (SystemClock.uptimeMillis() - lastRootTouchDownMs) > 80L) {
      setPopupFocused(false)
    }
  }

  private val coverTimeoutRunnable: Runnable = object : Runnable {
    override fun run() {
      if (!isShowing || hasRenderedLiveFrame) {
        if (awaitingFirstLiveFrame) {
          awaitingFirstLiveFrame = false
          fadeOutTransitionCover()
        }
        return
      }
      if (coverRetryCount < MAX_COVER_IDR_RETRIES) {
        coverRetryCount += 1
        runCatching { boundEngine?.requestKeyFrame() }
        mainHandler.postDelayed(this, COVER_IDR_RETRY_INTERVAL_MS)
      } else {
        awaitingFirstLiveFrame = false
        fadeOutTransitionCover()
      }
    }
  }

  private val handoffHideRunnable = Runnable {
    setOverlayLayerAlpha(alpha = 0f, touchable = false)
  }

  override fun currentWindowBounds(): FloatingWindowGeometry.WindowBounds? {
    if (!isShowing || layoutParams == null) return null
    return currentVisualBounds()
  }

  override fun currentUndockedWindowBounds(): FloatingWindowGeometry.WindowBounds? {
    if (dockEdge != DockEdge.NONE) return null
    return currentWindowBounds()
  }

  @SuppressLint("ClickableViewAccessibility")
  override fun show(
    engine: RdpEngine,
    hostTitle: String,
    remoteWidth: Int,
    remoteHeight: Int,
    muted: Boolean,
    muteLocked: Boolean,
    initialSnapshot: Bitmap?,
    occupiedBounds: List<FloatingWindowGeometry.WindowBounds>,
    preferredBounds: FloatingWindowGeometry.WindowBounds?,
  ) {
    this.remoteWidth = remoteWidth.coerceAtLeast(1)
    this.remoteHeight = remoteHeight.coerceAtLeast(1)
    this.currentHostTitle = hostTitle.ifBlank { "远端设备" }
    pointerController.updateDesktopSize(this.remoteWidth, this.remoteHeight)
    this.isMuted = muted

    if (isShowing && rootView != null) {
      mainHandler.removeCallbacks(handoffHideRunnable)
      setOverlayLayerAlpha(alpha = 1f, touchable = true)
      boundEngine = engine
      updateMuted(muted)
      val prevBottomNav = bottomNavEnabled
      bottomNavEnabled = readBottomNavEnabledPref()
      syncDockedChromeVisibility()
      refreshBottomNavVisualState()
      if (prevBottomNav != bottomNavEnabled) {
        applyExpandedSizeForCurrentScreen()
      }
      setPopupFocused(true, notifyCoordinator = false)
      refreshHandlePillVisual()
      attachSurfaceIfReady()
      if (controlPanelView == null) {
        mainHandler.removeCallbacks(prewarmPanelRunnable)
        mainHandler.postDelayed(prewarmPanelRunnable, PREWARM_PANEL_DELAY_MS)
      }
      return
    }

    boundEngine = engine
    hasRenderedLiveFrame = false
    coverRetryCount = 0
    val validSnapshot = initialSnapshot?.takeIf { !it.isRecycled }
    pendingTransitionCover = validSnapshot
    awaitingFirstLiveFrame = validSnapshot != null
    dockEdge = DockEdge.NONE
    previewDockEdge = DockEdge.NONE
    isDraggingHandle = false
    isResizingCorner = false
    isPopupFocused = session.isFocusedFlow.value
    bottomNavEnabled = readBottomNavEnabledPref()

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = currentExpandedChromeHeightPx()
    val prefFrac = uiPrefs.getFloat(PREF_POPUP_HEIGHT_FRACTION, DEFAULT_HEIGHT_FRACTION)
    val popupSize = FloatingWindowGeometry.computeAndroidPopupSize(
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      density = density,
      remoteWidth = this.remoteWidth,
      remoteHeight = this.remoteHeight,
      chromeHeightPx = chromePx,
      preferredHeightFraction = prefFrac,
    )
    expandedWidth = popupSize.windowWidth
    expandedHeight = popupSize.windowHeight

    val bleed = dp(OUTER_GESTURE_BLEED_DP)
    currentBleedPx = bleed
    val margin = dp(16)
    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - expandedHeight - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val fallbackDefaultX = (screenW - expandedWidth - dp(24)).coerceAtLeast(margin)
    val fallbackDefaultY = ((screenH - expandedHeight) / 2).coerceIn(minY, maxY)
    val (defaultX, defaultY) = FloatingWindowGeometry.computePreferredAnchorPosition(
      preferredBounds = preferredBounds,
      fallbackDefaultX = fallbackDefaultX,
      fallbackDefaultY = fallbackDefaultY,
      winWidth = expandedWidth,
      winHeight = expandedHeight,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = margin,
    )
    val (initialX, initialY) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = defaultX,
      defaultY = defaultY,
      winWidth = expandedWidth,
      winHeight = expandedHeight,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = margin,
      density = density,
      occupiedBounds = occupiedBounds,
    )
    lastExpandedX = initialX
    lastExpandedY = initialY

    val params = WindowManager.LayoutParams(
      expandedWidth + bleed * 2,
      expandedHeight + bleed * 2,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = initialX - bleed
      y = initialY - bleed
      softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_NOTHING
      windowAnimations = 0
    }

    val container = buildViews(params)
    wireVideoInteractions()

    rootView = container
    layoutParams = params
    params.alpha = 1f
    windowManager.addView(container, params)
    isShowing = true
    applyOuterShape()
    refreshHandlePillVisual()
    refreshEdgeHandleVisual()
    refreshStatusOverlay()
    mainHandler.removeCallbacks(prewarmPanelRunnable)
    mainHandler.postDelayed(prewarmPanelRunnable, PREWARM_PANEL_DELAY_MS)
    if (awaitingFirstLiveFrame) {
      scheduleCoverTimeout()
    }
  }

  override fun updateTransitionCover(snapshot: Bitmap?) {
    if (snapshot == null || snapshot.isRecycled || !isShowing || hasRenderedLiveFrame) return
    val cover = transitionCoverView ?: return
    if (awaitingFirstLiveFrame && cover.drawable != null) return
    pendingTransitionCover = snapshot
    awaitingFirstLiveFrame = true
    coverRetryCount = 0
    cover.animate().cancel()
    cover.setImageBitmap(snapshot)
    cover.alpha = 1f
    cover.visibility = View.VISIBLE
    scheduleCoverTimeout()
  }

  override fun prepareForFullscreenLaunch() {
    if (!isShowing) return
    mainHandler.removeCallbacks(prewarmPanelRunnable)
    mainHandler.removeCallbacks(outsideFocusCheckRunnable)
    dismissResizePreview(animateFade = false)
    hideControlPanelImmediately()
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    syncDockedChromeVisibility()
    boundsAnimator?.cancel()
    boundsAnimator = null
    setOverlayLayerAlpha(alpha = 1f, touchable = false)
    mainHandler.postDelayed(handoffHideRunnable, FULLSCREEN_HANDOFF_HIDE_DELAY_MS)
  }

  override fun hideImmediatelyForFullscreenHandoff() {
    if (!isShowing) return
    mainHandler.removeCallbacks(prewarmPanelRunnable)
    mainHandler.removeCallbacks(outsideFocusCheckRunnable)
    dismissResizePreview(animateFade = false)
    hideControlPanelImmediately()
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    syncDockedChromeVisibility()
    boundsAnimator?.cancel()
    boundsAnimator = null
    setOverlayLayerAlpha(alpha = 0f, touchable = false)
  }

  override fun cancelFullscreenLaunch() {
    if (!isShowing) return
    mainHandler.removeCallbacks(handoffHideRunnable)
    setOverlayLayerAlpha(alpha = 1f, touchable = true)
  }

  private fun setOverlayLayerAlpha(alpha: Float, touchable: Boolean) {
    val root = rootView ?: return
    val params = layoutParams ?: return
    params.alpha = alpha.coerceIn(0f, 1f)
    params.flags = if (touchable) {
      params.flags and WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE.inv()
    } else {
      params.flags or WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE
    }
    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
  }

  override fun captureSnapshot(): Bitmap? {
    if (!isShowing) return null
    val tv = textureView
    if (hasRenderedLiveFrame) {
      captureCroppedTextureSnapshot(tv, remoteWidth, remoteHeight)?.let { return it }
    }
    val coverBmp = pendingTransitionCover ?: (transitionCoverView?.drawable as? BitmapDrawable)?.bitmap
    if (coverBmp != null && !coverBmp.isRecycled) {
      return coverBmp
    }
    return captureCroppedTextureSnapshot(tv, remoteWidth, remoteHeight)
  }

  override fun updateMuted(muted: Boolean) {
    isMuted = muted
  }

  override fun updateHostLabel(title: String) {
    currentHostTitle = title.ifBlank { "远端设备" }
  }

  override fun updateRemoteAspect(width: Int, height: Int) {
    if (width <= 0 || height <= 0) return
    val prevAspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
    val nextAspect = width.toFloat() / height.toFloat()
    val aspectChanged = kotlin.math.abs(nextAspect - prevAspect) / prevAspect.coerceAtLeast(0.01f) >= 0.015f
    remoteWidth = width
    remoteHeight = height
    pointerController.updateDesktopSize(width, height)
    if (!isShowing || !aspectChanged) return
    mainHandler.post { applyExpandedSizeForCurrentScreen() }
  }

  override fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean) {
    connectionStatusVisible = connecting || !statusText.isNullOrBlank() || canReconnect
    connectionIsActive = !connecting && statusText.isNullOrBlank() && !canReconnect
    connectionCanReconnect = canReconnect
    connectionStatusText = statusText.orEmpty()
    mainHandler.post {
      refreshHandlePillVisual()
      refreshStatusOverlay()
    }
  }

  override fun updateAndroidHostToggles(keepUnlocked: Boolean, dimScreen: Boolean) {
    keepUnlockedActive = keepUnlocked
    dimScreenActive = dimScreen
  }

  override fun revealIfDocked() {
    mainHandler.post {
      if (isShowing && dockEdge != DockEdge.NONE) {
        popOutFromDock()
      }
    }
  }

  override fun dismiss() {
    mainHandler.removeCallbacks(prewarmPanelRunnable)
    mainHandler.removeCallbacks(outsideFocusCheckRunnable)
    dismissResizePreview(animateFade = false)
    destroyControlPanel()
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    syncDockedChromeVisibility()
    boundsAnimator?.cancel()
    boundsAnimator = null

    rootView?.animate()?.cancel()
    transitionCoverView?.animate()?.cancel()
    transitionCoverView?.setImageDrawable(null)
    transitionCoverView = null
    pendingTransitionCover = null
    awaitingFirstLiveFrame = false
    hasRenderedLiveFrame = false
    coverRetryCount = 0

    val view = rootView
    rootView = null
    popupCardView = null
    outerBgDrawable = null
    layoutParams = null
    currentBleedPx = 0
    contentColumn = null
    handleBar = null
    handlePillView = null
    handlePillDrawable = null
    bottomNavBar = null
    bottomNavIconViews.clear()
    bottomNavHighlightViews.clear()
    bottomNavPressedIdx = -1
    bottomNavEnabled = false
    edgeHandleView = null
    videoHost = null
    textureView = null
    imeProxyView = null
    statusOverlay = null
    statusOverlayText = null
    statusReconnectBtn = null
    isShowing = false
    dockEdge = DockEdge.NONE
    previewDockEdge = DockEdge.NONE
    isDraggingHandle = false
    isResizingCorner = false
    isPopupFocused = true
    edgeGestureDetector.reset()
    touchBoundsFilter.reset()

    val s = boundSurface
    boundSurface = null
    val eng = boundEngine
    boundEngine = null

    if (s != null) {
      runCatching { eng?.detachSurface(s) }
      runCatching { s.release() }
    }
    if (view != null && view.isAttachedToWindow) {
      runCatching { windowManager.removeViewImmediate(view) }
    }
  }

  private fun buildViews(params: WindowManager.LayoutParams): FrameLayout {
    val bgDrawable = GradientDrawable().apply {
      setColor(Color.rgb(0x16, 0x18, 0x1E))
      setStroke(dp(1), Color.argb(64, 255, 255, 255))
      cornerRadius = dpF(OUTER_CORNER_DP)
    }
    outerBgDrawable = bgDrawable

    val outer = FreeformRootLayout(appContext, params).apply {
      background = null
    }

    val card = FrameLayout(appContext).apply {
      background = bgDrawable
      outlineProvider = object : ViewOutlineProvider() {
        override fun getOutline(view: View, outline: Outline) {
          if (view.width > 0 && view.height > 0) {
            outline.setRoundRect(0, 0, view.width, view.height, dpF(OUTER_CORNER_DP))
          }
        }
      }
      clipToOutline = true
      elevation = 0f
    }
    popupCardView = card

    val col = LinearLayout(appContext).apply {
      orientation = LinearLayout.VERTICAL
    }
    contentColumn = col

    val handle = buildHandleBar()
    handleBar = handle
    col.addView(handle, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(HANDLE_BAR_DP)))

    val videoContainer = buildVideoArea()
    videoHost = videoContainer
    col.addView(
      videoContainer,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f),
    )

    val navBar = buildBottomNavBar()
    bottomNavBar = navBar
    navBar.visibility = if (bottomNavEnabled && dockEdge == DockEdge.NONE) View.VISIBLE else View.GONE
    col.addView(
      navBar,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(BOTTOM_NAV_BAR_DP)),
    )

    card.addView(
      col,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    // Uniform 28×84dp exposed dock tab (shown when tucked off-screen or dragging past edge).
    val edgeHandle = ImageView(appContext).apply {
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      visibility = View.GONE
    }
    edgeHandleView = edgeHandle
    card.addView(
      edgeHandle,
      FrameLayout.LayoutParams(
        FloatingWindowGeometry.defaultPeekWidthPx(density),
        FloatingWindowGeometry.defaultPeekHeightPx(density),
        Gravity.START or Gravity.CENTER_VERTICAL,
      ),
    )

    outer.addView(
      card,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ).apply {
        setMargins(currentBleedPx, currentBleedPx, currentBleedPx, currentBleedPx)
      },
    )

    return outer
  }

  private fun buildHandleBar(): FrameLayout {
    val bar = FrameLayout(appContext).apply {
      setBackgroundColor(Color.rgb(0x28, 0x2A, 0x2F))
    }

    val pillBg = GradientDrawable().apply {
      shape = GradientDrawable.RECTANGLE
      cornerRadius = dpF(3f)
      setColor(COLOR_PILL_IDLE)
    }
    handlePillDrawable = pillBg

    val pill = View(appContext).apply {
      background = pillBg
    }
    handlePillView = pill
    bar.addView(
      pill,
      FrameLayout.LayoutParams(dp(HANDLE_PILL_WIDTH_DP), dp(HANDLE_PILL_HEIGHT_DP)).apply {
        gravity = Gravity.CENTER
      },
    )
    return bar
  }

  private fun readBottomNavEnabledPref(): Boolean =
    uiPrefs.getBoolean(PREF_ANDROID_BOTTOM_NAV_ENABLED, false)

  private fun currentExpandedChromeHeightPx(): Int =
    dp(HANDLE_BAR_DP) + if (bottomNavEnabled) dp(BOTTOM_NAV_BAR_DP) else 0

  private fun buildBottomNavBar(): LinearLayout {
    bottomNavIconViews.clear()
    bottomNavHighlightViews.clear()
    bottomNavPressedIdx = -1
    val wrapper = LinearLayout(appContext).apply {
      orientation = LinearLayout.VERTICAL
      setBackgroundColor(Color.rgb(0x16, 0x18, 0x1E))
    }
    val topDivider = View(appContext).apply {
      setBackgroundColor(Color.argb(30, 255, 255, 255))
    }
    wrapper.addView(
      topDivider,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(1).coerceAtLeast(1)),
    )
    val bar = LinearLayout(appContext).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
    }
    wrapper.addView(
      bar,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f),
    )
    val navItems = listOf(
      R.drawable.ic_android_nav_recents to "最近任务",
      R.drawable.ic_android_nav_home to "返回桌面",
      R.drawable.ic_android_nav_back to "返回",
    )
    val iconSizePx = dp(16)
    navItems.forEach { (iconRes, label) ->
      val highlightView = View(appContext).apply {
        background = GradientDrawable().apply {
          cornerRadius = dpF(8f)
          setColor(Color.argb(40, 255, 255, 255))
        }
        alpha = 0f
      }
      bottomNavHighlightViews.add(highlightView)
      val iconView = ImageView(appContext).apply {
        setImageResource(iconRes)
        scaleType = ImageView.ScaleType.FIT_CENTER
        setColorFilter(Color.rgb(0xE5, 0xE7, 0xEB), PorterDuff.Mode.SRC_IN)
      }
      bottomNavIconViews.add(iconView)
      val tab = FrameLayout(appContext).apply {
        contentDescription = label
        addView(
          highlightView,
          FrameLayout.LayoutParams(
            FrameLayout.LayoutParams.MATCH_PARENT,
            FrameLayout.LayoutParams.MATCH_PARENT,
          ).apply {
            setMargins(dp(6), dp(3), dp(6), dp(3))
          },
        )
        addView(iconView, FrameLayout.LayoutParams(iconSizePx, iconSizePx, Gravity.CENTER))
      }
      bar.addView(tab, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.MATCH_PARENT, 1f))
    }
    wireBottomNavTouchInteractions(bar)
    refreshBottomNavVisualState()
    return wrapper
  }

  @SuppressLint("ClickableViewAccessibility")
  private fun wireBottomNavTouchInteractions(bar: LinearLayout) {
    val touchSlop = ViewConfiguration.get(appContext).scaledTouchSlop.toFloat()
    var activePointerId = -1
    var downX = 0f
    var downY = 0f
    var downTimeMs = 0L
    var downIdx = -1
    var handedOff = false
    var cancelledClick = false
    var lastX = 0f
    var lastY = 0f

    fun dispatchCanvasSwipeEvent(action: Int, eventTimeMs: Long, xPx: Float, yPx: Float) {
      val video = videoHost ?: return
      val vw = video.width
      val vh = video.height
      if (vw <= 0 || vh <= 0 || dockEdge != DockEdge.NONE || session.isViewOnlyFlow.value) return
      if (panelExpandedState.value) {
        dismissControlPanel()
      }
      val (mappedX, mappedY) = if (action == MotionEvent.ACTION_DOWN) {
        AndroidBottomNavSwipeHelper.computeCanvasStartPoint(downX, vw, vh)
      } else {
        AndroidBottomNavSwipeHelper.computeCanvasDragPoint(downY, xPx, yPx, vw, vh)
      }
      val ev = MotionEvent.obtain(downTimeMs, eventTimeMs.coerceAtLeast(downTimeMs), action, mappedX, mappedY, 0).apply {
        source = InputDevice.SOURCE_TOUCHSCREEN
      }
      try {
        dispatchVideoTouchFrame(ev, vw, vh)
      } finally {
        ev.recycle()
      }
    }

    bar.setOnTouchListener { v, event ->
      if (dockEdge != DockEdge.NONE || session.isViewOnlyFlow.value) {
        setBottomNavTabPressedVisual(-1)
        return@setOnTouchListener false
      }
      val barW = v.width.coerceAtLeast(1).toFloat()
      val barH = v.height.coerceAtLeast(1).toFloat()

      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          activePointerId = event.getPointerId(0)
          downX = event.x
          downY = event.y
          lastX = event.x
          lastY = event.y
          downTimeMs = event.eventTime
          downIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(downX, barW)
          handedOff = false
          cancelledClick = false
          setBottomNavTabPressedVisual(downIdx)
          true
        }

        MotionEvent.ACTION_POINTER_DOWN -> {
          if (handedOff) {
            dispatchCanvasSwipeEvent(MotionEvent.ACTION_CANCEL, event.eventTime, lastX, lastY)
            handedOff = false
          }
          setBottomNavTabPressedVisual(-1)
          cancelledClick = true
          activePointerId = -1
          true
        }

        MotionEvent.ACTION_MOVE -> {
          if (activePointerId == -1) return@setOnTouchListener true
          val pIdx = event.findPointerIndex(activePointerId)
          if (pIdx < 0) return@setOnTouchListener true
          val curX = event.getX(pIdx)
          val curY = event.getY(pIdx)
          lastX = curX
          lastY = curY
          if (!handedOff) {
            if (curY < 0f) {
              setBottomNavTabPressedVisual(-1)
              cancelledClick = true
              handedOff = true
              dispatchCanvasSwipeEvent(MotionEvent.ACTION_DOWN, downTimeMs, downX, downY)
              dispatchCanvasSwipeEvent(MotionEvent.ACTION_MOVE, event.eventTime, curX, curY)
            } else {
              val curIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(curX, barW)
              if (curIdx != downIdx || curY > barH || abs(curX - downX) > touchSlop) {
                setBottomNavTabPressedVisual(-1)
                cancelledClick = true
              }
            }
          } else {
            dispatchCanvasSwipeEvent(MotionEvent.ACTION_MOVE, event.eventTime, curX, curY)
          }
          true
        }

        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          val wasActive = activePointerId != -1
          val pIdx = if (wasActive) event.findPointerIndex(activePointerId) else -1
          val curX = if (pIdx >= 0) event.getX(pIdx) else lastX
          val curY = if (pIdx >= 0) event.getY(pIdx) else lastY
          setBottomNavTabPressedVisual(-1)
          if (handedOff) {
            val mappedAction = if (event.actionMasked == MotionEvent.ACTION_CANCEL) {
              MotionEvent.ACTION_CANCEL
            } else {
              MotionEvent.ACTION_UP
            }
            dispatchCanvasSwipeEvent(mappedAction, event.eventTime, curX, curY)
          } else if (wasActive && event.actionMasked == MotionEvent.ACTION_UP && !cancelledClick && downIdx >= 0) {
            val curIdx = AndroidBottomNavSwipeHelper.resolveTabIndex(curX, barW)
            val inBounds = curY in 0f..barH && curIdx == downIdx
            if (inBounds && hypot(curX - downX, curY - downY) <= touchSlop * 1.5f) {
              triggerBottomNavAction(AndroidBottomNavSwipeHelper.actionForTabIndex(downIdx))
            }
          }
          handedOff = false
          cancelledClick = false
          activePointerId = -1
          downIdx = -1
          true
        }

        else -> false
      }
    }
  }

  private fun setBottomNavTabPressedVisual(targetIdx: Int) {
    if (bottomNavPressedIdx == targetIdx) return
    val prevIdx = bottomNavPressedIdx
    bottomNavPressedIdx = targetIdx
    if (prevIdx in bottomNavIconViews.indices) {
      bottomNavHighlightViews[prevIdx].animate().cancel()
      bottomNavHighlightViews[prevIdx].animate().alpha(0f).setDuration(140L).start()
      bottomNavIconViews[prevIdx].animate().cancel()
      bottomNavIconViews[prevIdx].animate().scaleX(1f).scaleY(1f).setDuration(140L).start()
      bottomNavIconViews[prevIdx].setColorFilter(Color.rgb(0xE5, 0xE7, 0xEB), PorterDuff.Mode.SRC_IN)
    }
    if (targetIdx in bottomNavIconViews.indices && !session.isViewOnlyFlow.value) {
      bottomNavHighlightViews[targetIdx].animate().cancel()
      bottomNavHighlightViews[targetIdx].animate().alpha(1f).setDuration(45L).start()
      bottomNavIconViews[targetIdx].animate().cancel()
      bottomNavIconViews[targetIdx].animate().scaleX(0.88f).scaleY(0.88f).setDuration(45L).start()
      bottomNavIconViews[targetIdx].setColorFilter(Color.WHITE, PorterDuff.Mode.SRC_IN)
    }
  }

  private fun triggerBottomNavAction(action: Int) {
    if (dockEdge != DockEdge.NONE) return
    if (panelExpandedState.value) {
      dismissControlPanel()
    }
    if (session.isViewOnlyFlow.value) return
    performHapticFeedbackSafe()
    RemoteSessionCoordinator.sendAndroidNavAction(sessionId, action)
  }

  private fun resolveBottomNavActionAtCardX(cardX: Float, cardWidthPx: Int): Int =
    AndroidBottomNavSwipeHelper.actionForTabIndex(
      AndroidBottomNavSwipeHelper.resolveTabIndex(cardX, cardWidthPx.toFloat()),
    )

  private fun isCardYInBottomNavBar(cardY: Float): Boolean {
    val nav = bottomNavBar ?: return false
    if (nav.visibility != View.VISIBLE) return false
    val vh = videoHost?.height ?: return false
    val navTop = dpF(HANDLE_BAR_DP.toFloat()) + vh
    return cardY >= navTop
  }

  private fun refreshBottomNavVisualState() {
    val alphaVal = if (session.isViewOnlyFlow.value) 0.36f else 0.94f
    bottomNavIconViews.forEach { it.alpha = alphaVal }
  }

  private fun refreshBottomNavFromPrefs() {
    val nextEnabled = readBottomNavEnabledPref()
    if (bottomNavEnabled == nextEnabled) return
    bottomNavEnabled = nextEnabled
    syncDockedChromeVisibility()
    applyExpandedSizeForCurrentScreen()
  }

  private fun buildVideoArea(): FrameLayout {
    val host = FrameLayout(appContext).apply {
      setBackgroundColor(Color.BLACK)
    }

    val tv = TextureView(appContext).apply {
      surfaceTextureListener = object : TextureView.SurfaceTextureListener {
        override fun onSurfaceTextureAvailable(st: SurfaceTexture, width: Int, height: Int) {
          val old = boundSurface
          val next = Surface(st)
          boundSurface = next
          boundEngine?.attachSurface(next, width, height)
          if (old != null && old !== next) {
            runCatching { old.release() }
          }
        }

        override fun onSurfaceTextureSizeChanged(st: SurfaceTexture, width: Int, height: Int) {
          val s = boundSurface ?: return
          boundEngine?.attachSurface(s, width, height)
        }

        override fun onSurfaceTextureDestroyed(st: SurfaceTexture): Boolean {
          val s = boundSurface
          boundSurface = null
          if (s != null) {
            runCatching { boundEngine?.detachSurface(s) }
            runCatching { s.release() }
          }
          return true
        }

        override fun onSurfaceTextureUpdated(st: SurfaceTexture) {
          hasRenderedLiveFrame = true
          if (awaitingFirstLiveFrame) {
            awaitingFirstLiveFrame = false
            fadeOutTransitionCover()
          }
        }
      }
    }
    textureView = tv
    host.addView(
      tv,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    val initialCover = pendingTransitionCover?.takeIf { !it.isRecycled }
    val coverView = ImageView(appContext).apply {
      scaleType = ImageView.ScaleType.FIT_XY
      if (initialCover != null) {
        setImageBitmap(initialCover)
        alpha = 1f
        visibility = View.VISIBLE
      } else {
        visibility = View.GONE
      }
    }
    transitionCoverView = coverView
    host.addView(
      coverView,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    val imeProxy = PopupImeProxyView(appContext)
    imeProxyView = imeProxy
    host.addView(imeProxy, FrameLayout.LayoutParams(1, 1))

    val statusBox = LinearLayout(appContext).apply {
      orientation = LinearLayout.VERTICAL
      gravity = Gravity.CENTER
      setBackgroundColor(Color.argb(188, 13, 15, 21))
      setPadding(dp(12), dp(12), dp(12), dp(12))
      visibility = View.GONE
    }
    statusOverlay = statusBox

    val statusTv = TextView(appContext).apply {
      setTextColor(Color.rgb(0xEC, 0xEF, 0xF5))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
      gravity = Gravity.CENTER
    }
    statusOverlayText = statusTv
    statusBox.addView(statusTv, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT))

    val reconnectTv = TextView(appContext).apply {
      text = "重新连接"
      setTextColor(Color.rgb(0x11, 0x13, 0x19))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 11.5f)
      typeface = Typeface.DEFAULT_BOLD
      setPadding(dp(12), dp(5), dp(12), dp(5))
      background = GradientDrawable().apply {
        setColor(Color.rgb(0xF5, 0xF7, 0xFB))
        cornerRadius = dpF(999f)
      }
      setOnClickListener {
        performHapticFeedbackSafe()
        onReconnect()
      }
      visibility = View.GONE
    }
    statusReconnectBtn = reconnectTv
    statusBox.addView(
      reconnectTv,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply {
        topMargin = dp(8)
      },
    )

    host.addView(
      statusBox,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    return host
  }

  private inner class FreeformRootLayout(
    context: Context,
    private val params: WindowManager.LayoutParams,
  ) : FrameLayout(context) {
    private val touchSlop = ViewConfiguration.get(context).scaledTouchSlop.toFloat()
    private var mode = InteractionMode.IDLE
    private var activeCorner: ResizeCorner? = null
    private var downRawX = 0f
    private var downRawY = 0f
    private var downLocalX = 0f
    private var downLocalY = 0f
    private var startBounds = FloatingWindowGeometry.WindowBounds(0, 0, 0, 0)
    private var pendingResizeTarget: FloatingWindowGeometry.WindowBounds? = null
    private var velocityTracker: VelocityTracker? = null
    private var suppressHandleTap = false

    override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
      when (ev.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          lastRootTouchDownMs = SystemClock.uptimeMillis()
          mainHandler.removeCallbacks(outsideFocusCheckRunnable)
          setPopupFocused(true)
        }
        MotionEvent.ACTION_OUTSIDE -> {
          if (imeFocused) {
            setImeFocused(false)
          }
          if (panelExpandedState.value) {
            mainHandler.removeCallbacks(outsideFocusCheckRunnable)
            mainHandler.post(outsideFocusCheckRunnable)
          } else {
            setPopupFocused(false)
          }
          return false
        }
      }
      return super.dispatchTouchEvent(ev)
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
      super.onConfigurationChanged(newConfig)
      post { applyExpandedSizeForCurrentScreen() }
    }

    override fun onInterceptTouchEvent(ev: MotionEvent): Boolean {
      if (ev.actionMasked == MotionEvent.ACTION_DOWN && ev.pointerCount == 1) {
        if (dockEdge != DockEdge.NONE) {
          // While tucked against a screen edge, the entire visible sliver acts as a handle:
          // tap to spring open, pull inward to pop open, or drag vertically along the edge.
          beginGestureCapture(ev, corner = null)
          return true
        }
        val b = currentBleedPx.toFloat()
        val cardW = (width - currentBleedPx * 2).coerceAtLeast(1)
        val cardH = (height - currentBleedPx * 2).coerceAtLeast(1)
        val cx = ev.x - b
        val cy = ev.y - b
        val handleHitH = maxOf(dpF(HANDLE_BAR_DP.toFloat()), dpF(HANDLE_TOUCH_MIN_DP))
        val corner = detectCornerAt(cx, cy, cardW, cardH, handleHitH)
        if (corner != null) {
          beginGestureCapture(ev, corner = corner)
          return true
        }
        if (cy >= -dpF(TOP_OUTSIDE_GUARD_DP) && cy <= handleHitH) {
          beginGestureCapture(ev, corner = null)
          return true
        }
        if (cx < 0f || cx >= cardW || cy < 0f || cy >= cardH) {
          if (isCardYInBottomNavBar(cy)) {
            return false
          }
          syncDockedChromeVisibility()
    boundsAnimator?.cancel()
          boundsAnimator = null
          if (dockEdge == DockEdge.NONE && currentBleedPx == 0) {
            setRootBleedPx(dp(OUTER_GESTURE_BLEED_DP))
            applyOuterShape()
          }
          dismissResizePreview(animateFade = false)
          pendingResizeTarget = null
          mode = InteractionMode.OUTSIDE_BEZEL_TOUCH
          activeCorner = null
          forwardOutsideTouchToVideo(ev)
          return true
        }
      }
      return false
    }

    private fun beginGestureCapture(ev: MotionEvent, corner: ResizeCorner?) {
      syncDockedChromeVisibility()
      boundsAnimator?.cancel()
      boundsAnimator = null
      if (dockEdge == DockEdge.NONE && currentBleedPx == 0) {
        setRootBleedPx(dp(OUTER_GESTURE_BLEED_DP))
        applyOuterShape()
      }
      dismissResizePreview(animateFade = false)
      pendingResizeTarget = null
      velocityTracker?.recycle()
      velocityTracker = VelocityTracker.obtain().apply { addMovement(ev) }
      downRawX = ev.rawX
      downRawY = ev.rawY
      downLocalX = ev.x
      downLocalY = ev.y
      startBounds = currentVisualBounds()
      suppressHandleTap = (SystemClock.uptimeMillis() - lastPanelOutsideDismissMs) < 180L
      if (corner != null) {
        activeCorner = corner
        mode = InteractionMode.CORNER_PENDING
        val cardY = downLocalY - currentBleedPx
        if ((corner == ResizeCorner.BOTTOM_LEFT || corner == ResizeCorner.BOTTOM_RIGHT) &&
          isCardYInBottomNavBar(cardY) &&
          !session.isViewOnlyFlow.value
        ) {
          val cardW = (popupCardView?.width ?: (width - currentBleedPx * 2)).coerceAtLeast(1)
          setBottomNavTabPressedVisual(
            AndroidBottomNavSwipeHelper.resolveTabIndex(downLocalX - currentBleedPx, cardW.toFloat()),
          )
        }
      } else {
        activeCorner = null
        mode = InteractionMode.HANDLE_PENDING
      }
    }

    @SuppressLint("ClickableViewAccessibility")
    override fun onTouchEvent(event: MotionEvent): Boolean {
      when (mode) {
        InteractionMode.IDLE -> return super.onTouchEvent(event)

        InteractionMode.CORNER_PENDING -> {
          val corner = activeCorner ?: return false
          when (event.actionMasked) {
            MotionEvent.ACTION_POINTER_DOWN -> {
              setBottomNavTabPressedVisual(-1)
              if ((corner == ResizeCorner.BOTTOM_LEFT || corner == ResizeCorner.BOTTOM_RIGHT) &&
                !isCardYInBottomNavBar(downLocalY - currentBleedPx)
              ) {
                forwardPendingCornerDownToVideo()
              }
              resetGesture()
              return false
            }
            MotionEvent.ACTION_MOVE -> {
              val dx = event.rawX - downRawX
              val dy = event.rawY - downRawY
              if (hypot(dx.toDouble(), dy.toDouble()) > touchSlop) {
                setBottomNavTabPressedVisual(-1)
                mode = InteractionMode.CORNER_RESIZE
                isResizingCorner = true
                dismissControlPanel()
                dockEdge = DockEdge.NONE
                refreshEdgeHandleVisual()
                refreshHandlePillVisual()
                performHapticFeedbackSafe()
                applyCornerResizePreview(corner, dx, dy)
              }
              return true
            }
            MotionEvent.ACTION_UP -> {
              setBottomNavTabPressedVisual(-1)
              if (corner == ResizeCorner.TOP_LEFT || corner == ResizeCorner.TOP_RIGHT) {
                if (!suppressHandleTap) {
                  performHapticFeedbackSafe()
                  toggleControlPanel()
                }
              } else {
                val cardX = downLocalX - currentBleedPx
                val cardY = downLocalY - currentBleedPx
                if (isCardYInBottomNavBar(cardY)) {
                  val cardW = (popupCardView?.width ?: (width - currentBleedPx * 2)).coerceAtLeast(1)
                  triggerBottomNavAction(resolveBottomNavActionAtCardX(cardX, cardW))
                } else {
                  replayCornerTapToVideo()
                }
              }
              resetGesture()
              return true
            }
            MotionEvent.ACTION_CANCEL -> {
              setBottomNavTabPressedVisual(-1)
              resetGesture()
              return true
            }
            else -> return true
          }
        }

        InteractionMode.CORNER_RESIZE -> {
          val corner = activeCorner ?: return false
          when (event.actionMasked) {
            MotionEvent.ACTION_MOVE -> {
              applyCornerResizePreview(corner, event.rawX - downRawX, event.rawY - downRawY)
              return true
            }
            MotionEvent.ACTION_UP,
            MotionEvent.ACTION_CANCEL -> {
              isResizingCorner = false
              refreshHandlePillVisual()
              val target = pendingResizeTarget
              pendingResizeTarget = null
              if (target != null) {
                val (_, screenH) = currentScreenSizePx()
                val frac = (target.height.toFloat() / screenH.coerceAtLeast(1).toFloat()).coerceIn(0.38f, 0.90f)
                uiPrefs.edit().putFloat(PREF_POPUP_HEIGHT_FRACTION, frac).apply()
                val currentVis = currentVisualBounds()
                expandedWidth = target.width
                expandedHeight = target.height
                lastExpandedX = target.x
                lastExpandedY = target.y
                if (target.x == currentVis.x && target.y == currentVis.y) {
                  dismissResizePreview(animateFade = true)
                  animateWindowBounds(
                    targetX = target.x,
                    targetY = target.y,
                    targetW = target.width,
                    targetH = target.height,
                    useSpring = false,
                    durationMs = 230L,
                    useEaseOut = true,
                    onEnd = { applyOuterShape() },
                  )
                } else {
                  startCornerMorphTransition(startVis = currentVis, target = target)
                }
              } else {
                dismissResizePreview(animateFade = false)
              }
              resetGesture()
              return true
            }
            else -> return true
          }
        }

        InteractionMode.HANDLE_PENDING -> {
          velocityTracker?.addMovement(event)
          when (event.actionMasked) {
            MotionEvent.ACTION_MOVE -> {
              val dx = event.rawX - downRawX
              val dy = event.rawY - downRawY
              if (hypot(dx.toDouble(), dy.toDouble()) > touchSlop) {
                mode = InteractionMode.HANDLE_DRAG
                isDraggingHandle = true
                dismissControlPanel()
                refreshHandlePillVisual()
                applyHandleMove(dx, dy)
              }
              return true
            }
            MotionEvent.ACTION_UP -> {
              performHapticFeedbackSafe()
              if (dockEdge != DockEdge.NONE) {
                popOutFromDock()
              } else if (!suppressHandleTap) {
                toggleControlPanel()
              }
              resetGesture()
              return true
            }
            MotionEvent.ACTION_CANCEL -> {
              resetGesture()
              return true
            }
            else -> return true
          }
        }

        InteractionMode.HANDLE_DRAG -> {
          velocityTracker?.addMovement(event)
          when (event.actionMasked) {
            MotionEvent.ACTION_MOVE -> {
              applyHandleMove(event.rawX - downRawX, event.rawY - downRawY)
              return true
            }
            MotionEvent.ACTION_UP,
            MotionEvent.ACTION_CANCEL -> {
              val vt = velocityTracker
              velocityTracker = null
              var vx = 0f
              if (vt != null) {
                vt.computeCurrentVelocity(1000)
                vx = vt.xVelocity
                vt.recycle()
              }
              isDraggingHandle = false
              previewDockEdge = DockEdge.NONE
              refreshHandlePillVisual()
              refreshEdgeHandleVisual()
              settleAfterHandleDrag(vx)
              resetGesture()
              return true
            }
            else -> return true
          }
        }

        InteractionMode.OUTSIDE_BEZEL_TOUCH -> {
          forwardOutsideTouchToVideo(event)
          if ((event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) &&
            event.pointerCount <= 1
          ) {
            resetGesture()
          }
          return true
        }
      }
    }

    private fun detectCornerAt(
      x: Float,
      y: Float,
      w: Int,
      h: Int,
      handleHitH: Float,
    ): ResizeCorner? {
      val cornerHitX = min(dpF(CORNER_HIT_DP), w * 0.24f)
      val cornerBottomH = min(dpF(CORNER_HIT_DP), h * 0.26f)
      val isLeft = x <= cornerHitX
      val isRight = x >= w - cornerHitX
      if (!isLeft && !isRight) return null
      if (y <= handleHitH) {
        return if (isLeft) ResizeCorner.TOP_LEFT else ResizeCorner.TOP_RIGHT
      }
      if (y >= h - cornerBottomH) {
        return if (isLeft) ResizeCorner.BOTTOM_LEFT else ResizeCorner.BOTTOM_RIGHT
      }
      return null
    }

    private fun applyHandleMove(dx: Float, dy: Float) {
      val (screenW, screenH) = currentScreenSizePx()
      val (topInset, bottomInset) = currentVerticalInsetsPx()
      val margin = dp(12)
      val peekDuringDrag = FloatingWindowGeometry.defaultPeekWidthPx(density)
      val visW = startBounds.width
      val visH = startBounds.height
      val (nx, ny) = FloatingWindowGeometry.clampDragPosition(
        x = (startBounds.x + dx).roundToInt(),
        y = (startBounds.y + dy).roundToInt(),
        winWidth = visW,
        winHeight = visH,
        screenWidth = screenW,
        screenHeight = screenH,
        peekWidthPx = peekDuringDrag,
        topInsetPx = topInset.coerceAtLeast(margin),
        bottomInsetPx = bottomInset.coerceAtLeast(margin),
      )
      val b = currentBleedPx
      params.x = nx - b
      params.y = ny - b
      if (isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(this, params) }
      }
      val nextPreview = if (dockEdge == DockEdge.NONE) {
        FloatingWindowGeometry.detectPreviewDockEdge(nx, visW, screenW, density)
      } else {
        DockEdge.NONE
      }
      if (nextPreview != previewDockEdge) {
        previewDockEdge = nextPreview
        if (nextPreview != DockEdge.NONE) {
          performHapticFeedbackSafe()
        }
        refreshHandlePillVisual()
        refreshEdgeHandleVisual()
      }
    }

    private fun applyCornerResizePreview(corner: ResizeCorner, dx: Float, dy: Float) {
      val (screenW, screenH) = currentScreenSizePx()
      val (topInset, bottomInset) = currentVerticalInsetsPx()
      val next = FloatingWindowGeometry.computeCornerResizedBounds(
        corner = corner,
        startBounds = startBounds,
        deltaXPx = dx,
        deltaYPx = dy,
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        topInsetPx = topInset,
        bottomInsetPx = bottomInset,
        density = density,
        remoteWidth = remoteWidth,
        remoteHeight = remoteHeight,
        chromeHeightPx = currentExpandedChromeHeightPx(),
        marginPx = dp(12),
      )
      pendingResizeTarget = next
      showOrUpdateResizePreview(next)
    }

    private fun forwardPendingCornerDownToVideo() {
      val v = videoHost ?: return
      val vw = v.width.coerceAtLeast(1)
      val vh = v.height.coerceAtLeast(1)
      val cardX = downLocalX - currentBleedPx
      val videoY = downLocalY - currentBleedPx - dpF(HANDLE_BAR_DP.toFloat())
      if (cardX < 0f || cardX >= vw || videoY < 0f || videoY >= vh) return
      sendSynthesizedTouchDown(0, cardX, videoY, vw, vh)
    }

    private fun replayCornerTapToVideo() {
      val v = videoHost ?: return
      val vw = v.width.coerceAtLeast(1)
      val vh = v.height.coerceAtLeast(1)
      val vx = downLocalX - currentBleedPx
      val vy = downLocalY - currentBleedPx - dpF(HANDLE_BAR_DP.toFloat())
      if (vx < 0f || vx >= vw || vy < 0f || vy >= vh) return
      sendSynthesizedTouchDown(0, vx, vy, vw, vh)
      val dw = remoteWidth.coerceAtLeast(1)
      val dh = remoteHeight.coerceAtLeast(1)
      val sx = ((vx / vw) * dw).roundToInt().coerceIn(0, dw - 1)
      val sy = ((vy / vh) * dh).roundToInt().coerceIn(0, dh - 1)
      mainHandler.postDelayed({
        boundEngine?.sendTouchFrame(
          listOf(
            DirectStreamProtocol.TouchContact(
              id = 0,
              phase = DirectStreamProtocol.TOUCH_PHASE_UP,
              x = sx,
              y = sy,
            ),
          ),
        )
        touchBoundsFilter.reset()
      }, 14L)
    }

    private fun forwardOutsideTouchToVideo(event: MotionEvent) {
      if (session.isViewOnlyFlow.value) return
      val v = videoHost ?: return
      val vw = v.width.coerceAtLeast(1)
      val vh = v.height.coerceAtLeast(1)
      val offsetX = -currentBleedPx.toFloat()
      val offsetY = -(currentBleedPx + dpF(HANDLE_BAR_DP.toFloat()))
      val shifted = MotionEvent.obtain(event)
      shifted.offsetLocation(offsetX, offsetY)
      try {
        if (panelExpandedState.value) {
          dismissControlPanel()
        }
        dispatchVideoTouchFrame(shifted, vw, vh)
      } finally {
        shifted.recycle()
      }
    }

    private fun resetGesture() {
      mode = InteractionMode.IDLE
      activeCorner = null
      isDraggingHandle = false
      isResizingCorner = false
      previewDockEdge = DockEdge.NONE
      velocityTracker?.recycle()
      velocityTracker = null
    }
  }

  private enum class InteractionMode {
    IDLE,
    HANDLE_PENDING,
    HANDLE_DRAG,
    CORNER_PENDING,
    CORNER_RESIZE,
    OUTSIDE_BEZEL_TOUCH,
  }

  @SuppressLint("ClickableViewAccessibility")
  private fun wireVideoInteractions() {
    val video = videoHost ?: return
    video.setOnTouchListener { v, event ->
      handleVideoTouchEvent(v, event)
    }

    video.setOnGenericMotionListener { v, event ->
      if (dockEdge != DockEdge.NONE || session.isViewOnlyFlow.value) {
        return@setOnGenericMotionListener false
      }
      if (!event.isFromSource(InputDevice.SOURCE_MOUSE)) {
        return@setOnGenericMotionListener false
      }
      val (rx, ry) = pointerController.moveAbsolute(event.x, event.y, v.width.coerceAtLeast(1), v.height.coerceAtLeast(1))
      when (event.actionMasked) {
        MotionEvent.ACTION_HOVER_MOVE,
        MotionEvent.ACTION_MOVE -> boundEngine?.sendPointerMove(rx, ry)
        MotionEvent.ACTION_BUTTON_PRESS,
        MotionEvent.ACTION_BUTTON_RELEASE -> {
          pointerController.diffButtonChanges(event.buttonState).forEach { (btn, down) ->
            boundEngine?.sendPointerButton(btn, isDown = down, x = rx, y = ry)
          }
        }
        MotionEvent.ACTION_SCROLL -> {
          val hx = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
          val vy = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
          boundEngine?.sendPointerScroll(hx, vy, rx, ry)
        }
      }
      true
    }
  }

  private fun handleVideoTouchEvent(v: View, event: MotionEvent): Boolean {
    if (dockEdge != DockEdge.NONE) {
      return false
    }
    if (panelExpandedState.value) {
      dismissControlPanel()
    }
    if (session.isViewOnlyFlow.value) {
      return true
    }
    if (event.isFromSource(InputDevice.SOURCE_MOUSE)) {
      val (rx, ry) = pointerController.moveAbsolute(event.x, event.y, v.width.coerceAtLeast(1), v.height.coerceAtLeast(1))
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          pointerController.diffButtonChanges(event.buttonState).forEach { (btn, down) ->
            boundEngine?.sendPointerButton(btn, isDown = down, x = rx, y = ry)
          }
        }
        MotionEvent.ACTION_MOVE -> {
          boundEngine?.sendPointerMove(rx, ry)
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          pointerController.diffButtonChanges(event.buttonState).forEach { (btn, down) ->
            boundEngine?.sendPointerButton(btn, isDown = down, x = rx, y = ry)
          }
        }
      }
      return true
    }

    val edgeEnabled = uiPrefs.getBoolean("android_host_edge_gestures_enabled", true)
    if (edgeEnabled) {
      val actionIdx = event.actionIndex.coerceIn(0, (event.pointerCount - 1).coerceAtLeast(0))
      when (
        val edgeRes = edgeGestureDetector.onTouchFrame(
          actionMasked = event.actionMasked,
          pointerId = event.getPointerId(actionIdx),
          pointerCount = event.pointerCount,
          xPx = event.getX(actionIdx),
          yPx = event.getY(actionIdx),
          viewW = v.width,
          viewH = v.height,
          density = density,
          eventTimeMs = event.eventTime,
        )
      ) {
        AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer -> return true
        is AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav -> {
          performHapticFeedbackSafe()
          boundEngine?.sendSpecialAction(edgeRes.specialAction)
          return true
        }
        is AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass -> {
          if (event.actionMasked != MotionEvent.ACTION_DOWN) {
            sendSynthesizedTouchDown(edgeRes.downPointerId, edgeRes.downXPx, edgeRes.downYPx, v.width, v.height)
          }
        }
        AndroidEdgeGestureDetector.EdgeGestureResult.PassThrough -> Unit
      }
    }

    dispatchVideoTouchFrame(event, v.width, v.height)
    return true
  }

  private fun currentVisualBounds(): FloatingWindowGeometry.WindowBounds {
    val p = layoutParams ?: return FloatingWindowGeometry.WindowBounds(0, 0, 0, 0)
    val b = currentBleedPx
    return FloatingWindowGeometry.WindowBounds(
      x = p.x + b,
      y = p.y + b,
      width = (p.width - b * 2).coerceAtLeast(1),
      height = (p.height - b * 2).coerceAtLeast(1),
    )
  }

  private fun setRootBleedPx(nextBleedPx: Int) {
    val safeNext = nextBleedPx.coerceAtLeast(0)
    if (currentBleedPx == safeNext) return
    val card = popupCardView ?: return
    val root = rootView ?: return
    val params = layoutParams ?: return
    val vis = currentVisualBounds()
    currentBleedPx = safeNext
    (card.layoutParams as? FrameLayout.LayoutParams)?.let { lp ->
      lp.setMargins(safeNext, safeNext, safeNext, safeNext)
      card.layoutParams = lp
    }
    params.x = vis.x - safeNext
    params.y = vis.y - safeNext
    params.width = vis.width + safeNext * 2
    params.height = vis.height + safeNext * 2
    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
  }

  private fun settleAfterHandleDrag(velocityX: Float) {
    if (layoutParams == null) return
    val vis = currentVisualBounds()
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val margin = dp(12)
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)

    val decision = FloatingWindowGeometry.decideAndroidPopupReleaseTarget(
      currentX = vis.x,
      currentY = vis.y,
      velocityX = velocityX,
      wasDocked = dockEdge,
      winWidth = vis.width,
      winHeight = vis.height,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = topInset.coerceAtLeast(margin),
      bottomInsetPx = bottomInset.coerceAtLeast(margin),
      density = density,
    )

    if (decision.dockEdge != DockEdge.NONE) {
      dockToEdgeMiniature(decision.dockEdge, anchorCenterY = decision.targetY + vis.height / 2)
      return
    }

    if (dockEdge != DockEdge.NONE) {
      val clampedCenterY = decision.targetY + vis.height / 2
      popOutFromDock(overrideX = decision.targetX, overrideCenterY = clampedCenterY)
      return
    }

    lastExpandedX = decision.targetX
    lastExpandedY = decision.targetY
    animateWindowBounds(
      targetX = decision.targetX,
      targetY = decision.targetY,
      targetW = expandedWidth,
      targetH = expandedHeight,
      useSpring = false,
    )
  }

  private fun dockToEdgeMiniature(edge: DockEdge, anchorCenterY: Int) {
    if (layoutParams == null) return
    dismissResizePreview(animateFade = false)
    setImeFocused(false)
    edgeGestureDetector.reset()
    touchBoundsFilter.reset()
    val vis = currentVisualBounds()
    if (dockEdge == DockEdge.NONE) {
      expandedWidth = vis.width
      expandedHeight = vis.height
      lastExpandedX = vis.x
      lastExpandedY = vis.y
    }

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
    val (dockW, dockH) = FloatingWindowGeometry.computeDockedWindowSize(
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      density = density,
      curWidth = expandedWidth,
      curHeight = expandedHeight,
      peekWidthPx = peekW,
    )
    val margin = dp(12)
    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - dockH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val dockX = FloatingWindowGeometry.dockedX(edge, dockW, screenW, peekW)
    val dockY = (anchorCenterY - dockH / 2).coerceIn(minY, maxY)

    dockEdge = edge
    syncDockedChromeVisibility()
    setRootBleedPx(0)
    applyOuterShape()
    refreshHandlePillVisual()
    refreshEdgeHandleVisual()
    refreshStatusOverlay()
    animateWindowBounds(
      targetX = dockX,
      targetY = dockY,
      targetW = dockW,
      targetH = dockH,
      useSpring = false,
      durationMs = 260L,
      useEaseOut = true,
    )
  }

  private fun popOutFromDock(overrideX: Int? = null, overrideCenterY: Int? = null) {
    if (layoutParams == null) return
    val prevEdge = dockEdge
    if (prevEdge == DockEdge.NONE) return
    val vis = currentVisualBounds()

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = currentExpandedChromeHeightPx()
    if (expandedWidth <= 0 || expandedHeight <= 0) {
      val prefFrac = uiPrefs.getFloat(PREF_POPUP_HEIGHT_FRACTION, DEFAULT_HEIGHT_FRACTION)
      val popupSize = FloatingWindowGeometry.computeAndroidPopupSize(
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        density = density,
        remoteWidth = remoteWidth,
        remoteHeight = remoteHeight,
        chromeHeightPx = chromePx,
        preferredHeightFraction = prefFrac,
      )
      expandedWidth = popupSize.windowWidth
      expandedHeight = popupSize.windowHeight
    }

    val centerY = overrideCenterY ?: (vis.y + vis.height / 2)
    val restored = FloatingWindowGeometry.computeRestoredBoundsFromDock(
      edge = prevEdge,
      pillCenterY = centerY,
      expandedWidth = expandedWidth,
      expandedHeight = expandedHeight,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = dp(16),
    )

    val margin = dp(12)
    val minX = margin
    val maxX = (screenW - expandedWidth - margin).coerceAtLeast(minX)
    val targetX = overrideX?.coerceIn(minX, maxX) ?: restored.x

    dockEdge = DockEdge.NONE
    syncDockedChromeVisibility()
    applyOuterShape()
    // Apply outer touch bleed before starting the ease-out transition so settled bounds never jump in onEnd.
    setRootBleedPx(dp(OUTER_GESTURE_BLEED_DP))
    refreshHandlePillVisual()
    refreshEdgeHandleVisual()
    refreshStatusOverlay()

    lastExpandedX = targetX
    lastExpandedY = restored.y
    animateWindowBounds(
      targetX = targetX,
      targetY = restored.y,
      targetW = restored.width,
      targetH = restored.height,
      useSpring = false,
      durationMs = 230L,
      useEaseOut = true,
      onEnd = { applyOuterShape() },
    )
  }

  private fun applyExpandedSizeForCurrentScreen() {
    val root = rootView ?: return
    val params = layoutParams ?: return
    dismissResizePreview(animateFade = false)
    val vis = currentVisualBounds()
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = currentExpandedChromeHeightPx()
    val prefFrac = uiPrefs.getFloat(PREF_POPUP_HEIGHT_FRACTION, DEFAULT_HEIGHT_FRACTION)
    val popupSize = FloatingWindowGeometry.computeAndroidPopupSize(
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      density = density,
      remoteWidth = remoteWidth,
      remoteHeight = remoteHeight,
      chromeHeightPx = chromePx,
      preferredHeightFraction = prefFrac,
    )
    expandedWidth = popupSize.windowWidth
    expandedHeight = popupSize.windowHeight

    if (dockEdge != DockEdge.NONE) {
      syncDockedChromeVisibility()
      val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
      val (dockW, dockH) = FloatingWindowGeometry.computeDockedWindowSize(
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        density = density,
        curWidth = expandedWidth,
        curHeight = expandedHeight,
        peekWidthPx = peekW,
      )
      val margin = dp(12)
      val minY = topInset.coerceAtLeast(margin)
      val maxY = (screenH - dockH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
      setRootBleedPx(0)
      params.x = FloatingWindowGeometry.dockedX(dockEdge, dockW, screenW, peekW)
      params.y = (vis.y + vis.height / 2 - dockH / 2).coerceIn(minY, maxY)
      params.width = dockW
      params.height = dockH
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
      repositionControlPanelIfOpen()
      return
    }

    syncDockedChromeVisibility()
    boundsAnimator?.cancel()
    boundsAnimator = null
    val margin = dp(12)
    val centerX = vis.x + vis.width / 2
    val centerY = vis.y + vis.height / 2
    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - expandedHeight - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val (clampedX, clampedY) = FloatingWindowGeometry.clampPosition(
      x = centerX - expandedWidth / 2,
      y = centerY - expandedHeight / 2,
      winWidth = expandedWidth,
      winHeight = expandedHeight,
      screenWidth = screenW,
      screenHeight = screenH,
      marginPx = margin,
    )
    val finalX = clampedX
    val finalY = clampedY.coerceIn(minY, maxY)
    val b = currentBleedPx
    params.width = expandedWidth + b * 2
    params.height = expandedHeight + b * 2
    params.x = finalX - b
    params.y = finalY - b
    lastExpandedX = finalX
    lastExpandedY = finalY
    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
    applyOuterShape()
    repositionControlPanelIfOpen()
  }

  private fun toggleControlPanel() {
    if (panelExpandedState.value) {
      dismissControlPanel()
    } else {
      showControlPanel()
    }
  }

  private data class PanelWindowPlacement(
    val winX: Int,
    val winY: Int,
    val pivotXFraction: Float,
    val pivotYFraction: Float,
  )

  private fun computePanelWindowGeometry(
    anchorVisual: FloatingWindowGeometry.WindowBounds,
    screenW: Int,
    screenH: Int,
    topInset: Int,
    bottomInset: Int,
    panelCardW: Int,
    measuredWindowHeightPx: Int,
  ): PanelWindowPlacement {
    val padPx = dp(PANEL_ANIM_PAD_DP)
    val approxCardH = (measuredWindowHeightPx - padPx * 2).coerceAtLeast(dp(200))
    val handleBarH = dp(HANDLE_BAR_DP)
    val cardBounds = FloatingWindowGeometry.computeHandleAnchoredControlPanelBounds(
      anchorWinBounds = anchorVisual,
      handleBarHeightPx = handleBarH,
      panelWidth = panelCardW,
      panelHeight = approxCardH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      gapPx = dp(4),
      marginPx = dp(12),
    )
    val totalWindowW = panelCardW + padPx * 2
    val maxWinX = (screenW - totalWindowW).coerceAtLeast(0)
    val winX = (cardBounds.x - padPx).coerceIn(0, maxWinX)
    val winY = (cardBounds.y - padPx).coerceAtLeast(0)
    val anchorCenterX = anchorVisual.x + anchorVisual.width * 0.5f
    val pivotX = ((anchorCenterX - cardBounds.x) / cardBounds.width.coerceAtLeast(1).toFloat())
      .coerceIn(0.06f, 0.94f)
    val handleBottomY = anchorVisual.y + handleBarH.toFloat()
    val pivotY = if (cardBounds.y >= handleBottomY - 1f) {
      0.0f
    } else {
      val handleCenterY = anchorVisual.y + handleBarH * 0.5f
      ((handleCenterY - cardBounds.y) / cardBounds.height.coerceAtLeast(1).toFloat())
        .coerceIn(0.0f, 0.92f)
    }
    return PanelWindowPlacement(
      winX = winX,
      winY = winY,
      pivotXFraction = pivotX,
      pivotYFraction = pivotY,
    )
  }

  private fun ensureControlPanelMounted(initiallyHidden: Boolean): PanelOverlayContainer? {
    controlPanelView?.let { existing ->
      if (existing.isAttachedToWindow) return existing
      destroyControlPanel()
    }
    if (layoutParams == null || !isShowing) return null
    val anchorVisual = currentVisualBounds()

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val padPx = dp(PANEL_ANIM_PAD_DP)
    val panelWidthDp = ((screenW / density) * 0.72f).coerceIn(256f, 316f)
    val desiredCardW = (panelWidthDp * density).roundToInt()
      .coerceAtMost((screenW - dp(24)).coerceAtLeast(dp(200)))
    val usableScreenH = (screenH - topInset - bottomInset - dp(24)).coerceAtLeast(dp(200))
    val panelMaxHeightDp = (usableScreenH / density).coerceIn(200f, 560f)
    val maxMeasureH = (panelMaxHeightDp * density).roundToInt()
    controlPanelCardWidthPx = desiredCardW
    controlPanelMaxHeightPx = maxMeasureH
    panelWidthDpState.floatValue = desiredCardW / density
    panelMaxHeightDpState.floatValue = panelMaxHeightDp

    val owner = OverlayComposeLifecycleOwner().apply { onCreate() }
    controlPanelLifecycleOwner = owner

    val composeView = ComposeView(appContext).apply {
      background = null
      elevation = 0f
      setViewCompositionStrategy(ViewCompositionStrategy.DisposeOnDetachedFromWindow)
      setContent {
        LdqRemoteTheme {
          val panelExpanded by panelExpandedState
          val panelOpenEpoch by panelOpenEpochState
          val pivotXFraction by panelPivotXFractionState
          val pivotYFraction by panelPivotYFractionState
          val panelWidthDpCur by panelWidthDpState
          val panelMaxHeightDpCur by panelMaxHeightDpState
          val revealAnim = remember { Animatable(0f) }
          var closingAnim by remember { mutableStateOf(false) }

          LaunchedEffect(panelExpanded, panelOpenEpoch) {
            if (panelExpanded) {
              closingAnim = false
              revealAnim.animateTo(
                targetValue = 1f,
                animationSpec = spring(
                  dampingRatio = 0.74f,
                  stiffness = 480f,
                  visibilityThreshold = 0.002f,
                ),
              )
            } else if (revealAnim.value > 0f) {
              closingAnim = true
              revealAnim.animateTo(
                targetValue = 0f,
                animationSpec = tween(
                  durationMillis = 185,
                  easing = FastOutSlowInEasing,
                ),
              )
              closingAnim = false
              hideControlPanelAfterCloseAnimation()
            } else {
              closingAnim = false
            }
          }

          val currentProfile by session.profileFlow.collectAsState()
          val resolvedSessionState by session.engine.sessionState.collectAsState()
          val resolvedStats by session.engine.connectionStats.collectAsState()
          val isConnected = resolvedSessionState is RdpSessionState.Connected
          val muted by session.isMutedFlow.collectAsState()
          val muteLocked by session.muteLockedFlow.collectAsState()
          val viewOnly by session.isViewOnlyFlow.collectAsState()
          val keepUnlocked by session.androidKeepUnlockedFlow.collectAsState()
          val dimScreen by session.androidDimScreenFlow.collectAsState()
          val a11yRunning by RdpInputSessionBridge.accessibilityServiceRunning.collectAsState()
          val a11yBypassed by RdpInputSessionBridge.accessibilityBypassed.collectAsState()
          val multiControlEnabled = remember { RdpAccessibilityService.isSamsungMultiControlEnabled(appContext) }
          val softKbActive by imeFocusedState
          val showStatsHud by showStatsHudState
          val isPortrait = appContext.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT

          var elapsedSeconds by remember { mutableLongStateOf(0L) }
          var networkLabel by remember { mutableStateOf(resolveActiveNetworkLabel(appContext)) }
          LaunchedEffect(isConnected, panelExpanded) {
            if (!isConnected) {
              elapsedSeconds = 0L
              return@LaunchedEffect
            }
            networkLabel = resolveActiveNetworkLabel(appContext)
            if (!panelExpanded) return@LaunchedEffect
            while (true) {
              delay(1000L)
              networkLabel = resolveActiveNetworkLabel(appContext)
              elapsedSeconds += 1L
            }
          }

          val dockTransform = resolveControlPanelDockTransform(revealAnim.value, closing = closingAnim)
          Box(
            modifier = Modifier
              .padding(PANEL_ANIM_PAD_DP.dp)
              .graphicsLayer {
                transformOrigin = TransformOrigin(
                  pivotFractionX = pivotXFraction,
                  pivotFractionY = pivotYFraction,
                )
                scaleX = dockTransform.scaleX
                scaleY = dockTransform.scaleY
                alpha = dockTransform.alpha
              },
          ) {
            RemoteSessionControlPanelCard(
              profile = currentProfile,
              sessionState = resolvedSessionState,
              stats = resolvedStats,
              elapsedSeconds = elapsedSeconds,
              networkLabel = networkLabel,
              a11yEnabled = a11yRunning,
              a11yBypassed = a11yBypassed,
              multiControlEnabled = multiControlEnabled,
              isConnected = isConnected,
              isMuted = muted,
              muteLocked = muteLocked,
              viewOnly = viewOnly,
              isPortraitOrientation = isPortrait,
              hasOverlayPermission = true,
              softKeyboardActive = softKbActive,
              imeVisible = softKbActive,
              showStatsHud = showStatsHud,
              onToggleStatsHud = { showStatsHudState.value = it },
              androidKeepUnlocked = keepUnlocked,
              androidDimScreen = dimScreen,
              panelWidth = panelWidthDpCur.dp,
              panelMaxHeight = panelMaxHeightDpCur.dp,
              isInteractive = panelExpanded,
              isFloatingPopupMode = true,
              openResetToken = panelOpenEpoch,
              onDismissPanel = { dismissControlPanel() },
              onDisconnect = {
                hideControlPanelImmediately()
                onCloseSession()
              },
              onToggleMute = { onToggleMute() },
              onAudioVolumeLiveChange = { vol ->
                RemoteSessionCoordinator.setAudioVolumeLive(sessionId, vol)
              },
              onToggleMuteWhenUnfocused = { enabled ->
                RemoteSessionCoordinator.setMuteWhenUnfocused(appContext, sessionId, enabled)
              },
              onToggleRedirectClipboard = { enabled ->
                RemoteSessionCoordinator.setRedirectClipboard(appContext, sessionId, enabled)
              },
              onToggleViewOnly = {
                RemoteSessionCoordinator.toggleViewOnly(sessionId)
                refreshBottomNavVisualState()
              },
              onToggleSoftKeyboard = { enable -> setImeFocused(enable) },
              onEnterOrExitFloating = {
                hideControlPanelImmediately()
                onReturnFullscreen()
              },
              onToggleScreenOrientation = {},
              onSendWinKey = {
                if (!session.isViewOnlyFlow.value) {
                  boundEngine?.sendWinKeyTap()
                }
              },
              onSendCtrlAltDel = {
                if (!session.isViewOnlyFlow.value) {
                  boundEngine?.sendCtrlAltDel()
                }
              },
              onSendAndroidNav = { action ->
                RemoteSessionCoordinator.sendAndroidNavAction(sessionId, action)
              },
              onToggleAndroidKeepUnlocked = { enabled -> onToggleKeepUnlocked(enabled) },
              onToggleAndroidDimScreen = { enabled -> onToggleDimScreen(enabled) },
              onSyncClipboard = {
                RemoteSessionCoordinator.syncClipboardToRemote(appContext, sessionId)
              },
              onApplySettings = { updated, reconnectNow ->
                RemoteSessionCoordinator.applyProfileSettings(appContext, sessionId, updated, reconnectNow)
              },
              displayList = (boundEngine as? com.ldq.rdp.rdp.SwitchableRdpEngine)?.displayList?.collectAsState()?.value
                ?: com.ldq.rdp.rdp.DirectStreamProtocol.HostDisplayListState(),
              encoderList = (boundEngine as? com.ldq.rdp.rdp.SwitchableRdpEngine)?.encoderList?.collectAsState()?.value
                ?: com.ldq.rdp.rdp.DirectStreamProtocol.HostEncoderListState(),
              onSelectDisplay = { displayId ->
                RemoteSessionCoordinator.selectDirectStreamDisplay(appContext, sessionId, displayId)
              },
              onSwitchTransportMode = { targetMode ->
                RemoteSessionCoordinator.switchTransportMode(appContext, sessionId, targetMode)
              },
              onReconnect = {
                RemoteSessionCoordinator.reconnectSession(sessionId)
              },
              onOpenFileTransfer = {
                hideControlPanelImmediately()
                runCatching {
                  appContext.startActivity(
                    FloatingFileTransferActivity.createIntent(appContext, sessionId),
                  )
                }
              },
              onOpenPortForwardDialog = null,
              onOpenAccessibilityGuide = {
                hideControlPanelImmediately()
                RemoteSessionCoordinator.launchFullscreenFromFloating(
                  appContext,
                  sessionId,
                  RemoteSessionCoordinator.PendingFullscreenModal.ACCESSIBILITY_GUIDE,
                )
              },
              onOpenAccessibilitySettings = {
                hideControlPanelImmediately()
                runCatching {
                  appContext.startActivity(
                    Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                  )
                }
              },
              onOpenTouchpadGestureGuide = {
                hideControlPanelImmediately()
                RemoteSessionCoordinator.launchFullscreenFromFloating(
                  appContext,
                  sessionId,
                  RemoteSessionCoordinator.PendingFullscreenModal.TOUCHPAD_GUIDE,
                )
              },
              onAndroidNavPrefsChanged = { refreshBottomNavFromPrefs() },
              onLocalTextInputFocusChanged = {},
            )
          }
        }
      }
    }

    val totalWindowW = desiredCardW + padPx * 2
    val initialEstimatedWinH = dp(420).coerceAtMost(maxMeasureH) + padPx * 2
    val placement = computePanelWindowGeometry(
      anchorVisual = anchorVisual,
      screenW = screenW,
      screenH = screenH,
      topInset = topInset,
      bottomInset = bottomInset,
      panelCardW = desiredCardW,
      measuredWindowHeightPx = initialEstimatedWinH,
    )
    panelPivotXFractionState.floatValue = placement.pivotXFraction
    panelPivotYFractionState.floatValue = placement.pivotYFraction

    val panelContainer = PanelOverlayContainer(appContext).apply {
      background = null
      elevation = 0f
      clipChildren = false
      clipToPadding = false
      visibility = if (initiallyHidden) View.INVISIBLE else View.VISIBLE
      setViewTreeLifecycleOwner(owner)
      setViewTreeViewModelStoreOwner(owner)
      setViewTreeSavedStateRegistryOwner(owner)
      addView(
        composeView,
        FrameLayout.LayoutParams(totalWindowW, FrameLayout.LayoutParams.WRAP_CONTENT),
      )
      addOnLayoutChangeListener { _, _, top, _, bottom, _, oldTop, _, oldBottom ->
        if (panelExpandedState.value && (bottom - top) != (oldBottom - oldTop)) {
          repositionControlPanelIfOpen()
        }
      }
    }

    val flags = if (initiallyHidden) {
      PANEL_FLAGS_HIDDEN
    } else {
      PANEL_FLAGS_VISIBLE
    }
    val pParams = WindowManager.LayoutParams(
      totalWindowW,
      WindowManager.LayoutParams.WRAP_CONTENT,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      flags,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = placement.winX
      y = placement.winY
      @Suppress("DEPRECATION")
      softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
    }

    controlPanelView = panelContainer
    controlPanelParams = pParams
    windowManager.addView(panelContainer, pParams)
    owner.onResume()
    return panelContainer
  }

  private fun showControlPanel() {
    if (layoutParams == null || !isShowing) return
    val anchorVisual = currentVisualBounds()
    mainHandler.removeCallbacks(prewarmPanelRunnable)
    mainHandler.removeCallbacks(outsideFocusCheckRunnable)
    setPopupFocused(true)
    setImeFocused(false)

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val panelWidthDp = ((screenW / density) * 0.72f).coerceIn(256f, 316f)
    val desiredCardW = (panelWidthDp * density).roundToInt()
      .coerceAtMost((screenW - dp(24)).coerceAtLeast(dp(200)))
    val usableScreenH = (screenH - topInset - bottomInset - dp(24)).coerceAtLeast(dp(200))
    val panelMaxHeightDp = (usableScreenH / density).coerceIn(200f, 560f)
    controlPanelCardWidthPx = desiredCardW
    controlPanelMaxHeightPx = (panelMaxHeightDp * density).roundToInt()
    panelWidthDpState.floatValue = desiredCardW / density
    panelMaxHeightDpState.floatValue = panelMaxHeightDp

    val container = ensureControlPanelMounted(initiallyHidden = false) ?: return
    val pParams = controlPanelParams ?: return
    val padPx = dp(PANEL_ANIM_PAD_DP)
    val measuredWinH = container.height.takeIf { it > padPx * 2 }
      ?: (dp(420).coerceAtMost(controlPanelMaxHeightPx) + padPx * 2)
    val placement = computePanelWindowGeometry(
      anchorVisual = anchorVisual,
      screenW = screenW,
      screenH = screenH,
      topInset = topInset,
      bottomInset = bottomInset,
      panelCardW = desiredCardW,
      measuredWindowHeightPx = measuredWinH,
    )
    panelPivotXFractionState.floatValue = placement.pivotXFraction
    panelPivotYFractionState.floatValue = placement.pivotYFraction

    pParams.width = desiredCardW + padPx * 2
    pParams.x = placement.winX
    pParams.y = placement.winY
    pParams.flags = PANEL_FLAGS_VISIBLE
    container.visibility = View.VISIBLE
    if (container.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(container, pParams) }
    }

    panelOpenEpochState.intValue += 1
    panelExpandedState.value = true
    refreshBottomNavVisualState()
    refreshHandlePillVisual()
  }

  private fun repositionControlPanelIfOpen() {
    val panel = controlPanelView ?: return
    val pParams = controlPanelParams ?: return
    if (layoutParams == null || !panel.isAttachedToWindow || !panelExpandedState.value) return
    val anchorVisual = currentVisualBounds()

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val padPx = dp(PANEL_ANIM_PAD_DP)
    val cardW = controlPanelCardWidthPx.coerceAtLeast(dp(200))
    val measuredWinH = panel.height.takeIf { it > padPx * 2 }
      ?: (dp(420).coerceAtMost(controlPanelMaxHeightPx.coerceAtLeast(dp(200))) + padPx * 2)
    val placement = computePanelWindowGeometry(
      anchorVisual = anchorVisual,
      screenW = screenW,
      screenH = screenH,
      topInset = topInset,
      bottomInset = bottomInset,
      panelCardW = cardW,
      measuredWindowHeightPx = measuredWinH,
    )
    panelPivotXFractionState.floatValue = placement.pivotXFraction
    panelPivotYFractionState.floatValue = placement.pivotYFraction
    if (pParams.x != placement.winX || pParams.y != placement.winY) {
      pParams.x = placement.winX
      pParams.y = placement.winY
      runCatching { windowManager.updateViewLayout(panel, pParams) }
    }
  }

  private fun dismissControlPanel() {
    if (!panelExpandedState.value) return
    panelExpandedState.value = false
    // Release focus & outside-touch interception immediately while the closing spring/tween plays.
    val panel = controlPanelView
    val pParams = controlPanelParams
    if (panel != null && pParams != null && panel.isAttachedToWindow) {
      pParams.flags = PANEL_FLAGS_HIDDEN
      runCatching { windowManager.updateViewLayout(panel, pParams) }
    }
    refreshHandlePillVisual()
  }

  private fun hideControlPanelAfterCloseAnimation() {
    if (panelExpandedState.value) return
    val panel = controlPanelView ?: return
    val pParams = controlPanelParams ?: return
    pParams.flags = PANEL_FLAGS_HIDDEN
    panel.visibility = View.INVISIBLE
    if (panel.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(panel, pParams) }
    }
  }

  private fun hideControlPanelImmediately() {
    panelExpandedState.value = false
    val panel = controlPanelView
    val pParams = controlPanelParams
    if (panel != null && pParams != null) {
      pParams.flags = PANEL_FLAGS_HIDDEN
      panel.visibility = View.INVISIBLE
      if (panel.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(panel, pParams) }
      }
    }
    refreshHandlePillVisual()
  }

  private fun destroyControlPanel() {
    panelExpandedState.value = false
    val panel = controlPanelView ?: return
    val owner = controlPanelLifecycleOwner
    controlPanelView = null
    controlPanelParams = null
    controlPanelLifecycleOwner = null
    panel.animate().cancel()
    if (panel.isAttachedToWindow) {
      runCatching { windowManager.removeViewImmediate(panel) }
    }
    owner?.onDestroy()
    refreshHandlePillVisual()
  }

  private inner class PanelOverlayContainer(context: Context) : FrameLayout(context) {
    override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
      if (ev.actionMasked == MotionEvent.ACTION_OUTSIDE && panelExpandedState.value) {
        lastPanelOutsideDismissMs = SystemClock.uptimeMillis()
        dismissControlPanel()
        mainHandler.removeCallbacks(outsideFocusCheckRunnable)
        mainHandler.post(outsideFocusCheckRunnable)
        return false
      }
      return super.dispatchTouchEvent(ev)
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
      if (panelExpandedState.value && event.keyCode == KeyEvent.KEYCODE_BACK && event.action == KeyEvent.ACTION_UP) {
        dismissControlPanel()
        return true
      }
      return super.dispatchKeyEvent(event)
    }
  }

  private class OverlayComposeLifecycleOwner :
    LifecycleOwner,
    ViewModelStoreOwner,
    SavedStateRegistryOwner {
    private val lifecycleRegistry = LifecycleRegistry(this)
    private val store = ViewModelStore()
    private val savedStateController = SavedStateRegistryController.create(this)

    override val lifecycle: Lifecycle
      get() = lifecycleRegistry

    override val viewModelStore: ViewModelStore
      get() = store

    override val savedStateRegistry: SavedStateRegistry
      get() = savedStateController.savedStateRegistry

    fun onCreate() {
      savedStateController.performRestore(null)
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_CREATE)
    }

    fun onResume() {
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_START)
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME)
    }

    fun onDestroy() {
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE)
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_STOP)
      lifecycleRegistry.handleLifecycleEvent(Lifecycle.Event.ON_DESTROY)
      store.clear()
    }
  }

  override fun setVisualFocus(focused: Boolean) {
    if (isPopupFocused == focused) return
    isPopupFocused = focused
    refreshHandlePillVisual()
  }

  private fun setPopupFocused(focused: Boolean, notifyCoordinator: Boolean = true) {
    val changed = isPopupFocused != focused
    isPopupFocused = focused
    if (changed) {
      refreshHandlePillVisual()
    }
    if (notifyCoordinator) {
      onFocusChanged(focused)
    }
  }

  private fun refreshHandlePillVisual() {
    val pillBg = handlePillDrawable ?: return
    val color = when {
      previewDockEdge != DockEdge.NONE -> COLOR_PILL_DOCK_PRIMED
      isResizingCorner -> COLOR_PILL_UNFOCUSED
      (controlPanelView != null && panelExpandedState.value) || isDraggingHandle -> COLOR_PILL_ACTIVE
      connectionCanReconnect -> Color.rgb(0xEF, 0x44, 0x44)
      connectionStatusVisible && !connectionIsActive -> Color.rgb(0xF5, 0x9E, 0x0B)
      !isPopupFocused -> COLOR_PILL_UNFOCUSED
      else -> COLOR_PILL_IDLE
    }
    pillBg.setColor(color)
  }

  private fun syncDockedChromeVisibility() {
    val isDocked = dockEdge != DockEdge.NONE
    contentColumn?.visibility = View.VISIBLE
    handleBar?.visibility = if (isDocked) View.GONE else View.VISIBLE
    bottomNavBar?.visibility = if (!isDocked && bottomNavEnabled) View.VISIBLE else View.GONE
  }

  private fun refreshEdgeHandleVisual() {
    val handle = edgeHandleView ?: return
    val activeEdge = when {
      previewDockEdge != DockEdge.NONE -> previewDockEdge
      dockEdge != DockEdge.NONE -> dockEdge
      else -> DockEdge.NONE
    }
    if (activeEdge == DockEdge.NONE) {
      handle.visibility = View.GONE
      return
    }
    val lp = (handle.layoutParams as? FrameLayout.LayoutParams) ?: return
    lp.width = dp(18)
    lp.height = dp(56)
    handle.background = GradientDrawable().apply {
      cornerRadius = dpF(9f)
      setColor(Color.argb(200, 16, 16, 20))
      setStroke(dp(1), Color.argb(77, 255, 255, 255))
    }
    if (activeEdge == DockEdge.LEFT) {
      lp.gravity = Gravity.END or Gravity.CENTER_VERTICAL
      lp.marginStart = 0
      lp.marginEnd = dp(5)
    } else {
      lp.gravity = Gravity.START or Gravity.CENTER_VERTICAL
      lp.marginStart = dp(5)
      lp.marginEnd = 0
    }
    handle.layoutParams = lp
    handle.setImageDrawable(createEdgeChevronDrawable(pointingRight = activeEdge == DockEdge.LEFT))
    handle.alpha = if (dockEdge != DockEdge.NONE) 1f else 0.78f
    handle.visibility = View.VISIBLE
  }

  private inner class ResizePreviewOverlayView(context: Context) : View(context) {
    private var targetBounds: FloatingWindowGeometry.WindowBounds? = null
    private var morphCardBounds: RectF? = null
    private var morphBitmap: Bitmap? = null
    private var morphPillColor: Int = COLOR_PILL_IDLE
    private var previewFadeAlpha: Float = 1f
    private var onMorphFrameZeroDrawn: (() -> Unit)? = null

    private val rectF = RectF()
    private val cardRectF = RectF()
    private val handleRectF = RectF()
    private val pillRectF = RectF()
    private val videoRectF = RectF()
    private val navRectF = RectF()
    private val clipPath = Path()
    private val cardClipPath = Path()
    private val screenLoc = IntArray(2)
    private val strokePx = dpF(2.6f).coerceAtLeast(2f)
    private val hairlineStrokePx = dpF(1f).coerceAtLeast(1f)
    private val cornerRadiusPx = dpF(OUTER_CORNER_DP)
    private val handleBarHeightPx = dpF(HANDLE_BAR_DP.toFloat())
    private val bottomNavBarHeightPx = dpF(BOTTOM_NAV_BAR_DP.toFloat())
    private val handlePillWidthPx = dpF(HANDLE_PILL_WIDTH_DP.toFloat())
    private val handlePillHeightPx = dpF(HANDLE_PILL_HEIGHT_DP.toFloat())
    private val handlePillCornerPx = dpF(3f)

    private val shadowPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.argb(255, 20, 22, 26)
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
        setShadowLayer(dpF(9f), 0f, dpF(2f), Color.argb(44, 0, 0, 0))
      }
    }
    private val fillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.argb(38, 0, 0, 0)
    }
    private val strokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.STROKE
      strokeWidth = strokePx
      color = Color.argb(216, 94, 98, 104)
    }
    private val cardBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.rgb(0x16, 0x18, 0x1E)
    }
    private val handleBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.rgb(0x28, 0x2A, 0x2F)
    }
    private val handlePillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = COLOR_PILL_IDLE
    }
    private val videoBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.BLACK
    }
    private val bottomNavBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.FILL
      color = Color.rgb(0x16, 0x18, 0x1E)
    }
    private val bitmapPaint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
    private val cardStrokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      style = Paint.Style.STROKE
      strokeWidth = hairlineStrokePx
      color = Color.argb(64, 255, 255, 255)
    }

    fun updateTarget(bounds: FloatingWindowGeometry.WindowBounds) {
      targetBounds = bounds
      morphCardBounds = null
      morphBitmap = null
      previewFadeAlpha = 1f
      onMorphFrameZeroDrawn = null
      invalidate()
    }

    fun startMorph(
      startBounds: FloatingWindowGeometry.WindowBounds,
      target: FloatingWindowGeometry.WindowBounds,
      bitmap: Bitmap?,
      pillColor: Int,
      onFrameZero: () -> Unit,
    ) {
      targetBounds = target
      morphBitmap = bitmap
      morphPillColor = pillColor
      previewFadeAlpha = 1f
      onMorphFrameZeroDrawn = onFrameZero
      val card = morphCardBounds ?: RectF().also { morphCardBounds = it }
      card.set(
        startBounds.x.toFloat(),
        startBounds.y.toFloat(),
        (startBounds.x + startBounds.width).toFloat(),
        (startBounds.y + startBounds.height).toFloat(),
      )
      invalidate()
    }

    fun updateMorphFrame(left: Float, top: Float, right: Float, bottom: Float, previewAlpha: Float) {
      val card = morphCardBounds ?: RectF().also { morphCardBounds = it }
      card.set(left, top, right, bottom)
      previewFadeAlpha = previewAlpha.coerceIn(0f, 1f)
      invalidate()
    }

    override fun onDraw(canvas: Canvas) {
      getLocationOnScreen(screenLoc)
      val ox = -screenLoc[0].toFloat()
      val oy = -screenLoc[1].toFloat()

      val b = targetBounds
      val fade = previewFadeAlpha
      if (b != null && b.width > 0 && b.height > 0 && fade > 0.01f) {
        rectF.set(b.x + ox, b.y + oy, b.x + ox + b.width, b.y + oy + b.height)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
          shadowPaint.setShadowLayer(dpF(9f), 0f, dpF(2f), Color.argb((44 * fade).roundToInt(), 0, 0, 0))
          clipPath.reset()
          clipPath.addRoundRect(rectF, cornerRadiusPx, cornerRadiusPx, Path.Direction.CW)
          val save = canvas.save()
          canvas.clipOutPath(clipPath)
          canvas.drawRoundRect(rectF, cornerRadiusPx, cornerRadiusPx, shadowPaint)
          canvas.restoreToCount(save)
        }
        fillPaint.alpha = (38 * fade).roundToInt()
        canvas.drawRoundRect(rectF, cornerRadiusPx, cornerRadiusPx, fillPaint)

        val inset = strokePx * 0.5f
        rectF.inset(inset, inset)
        val strokeRadius = (cornerRadiusPx - inset).coerceAtLeast(1f)
        strokePaint.alpha = (216 * fade).roundToInt()
        canvas.drawRoundRect(rectF, strokeRadius, strokeRadius, strokePaint)
      }

      val card = morphCardBounds
      if (card != null && card.width() > 0f && card.height() > 0f) {
        cardRectF.set(card.left + ox, card.top + oy, card.right + ox, card.bottom + oy)
        val save = canvas.save()
        cardClipPath.reset()
        cardClipPath.addRoundRect(cardRectF, cornerRadiusPx, cornerRadiusPx, Path.Direction.CW)
        canvas.clipPath(cardClipPath)

        canvas.drawRect(cardRectF, cardBgPaint)

        val barBottom = (cardRectF.top + handleBarHeightPx).coerceAtMost(cardRectF.bottom)
        handleRectF.set(cardRectF.left, cardRectF.top, cardRectF.right, barBottom)
        canvas.drawRect(handleRectF, handleBgPaint)

        val pillW = min(handlePillWidthPx, (handleRectF.width() * 0.6f).coerceAtLeast(1f))
        val pillH = min(handlePillHeightPx, handleRectF.height())
        val pillL = handleRectF.centerX() - pillW * 0.5f
        val pillT = handleRectF.centerY() - pillH * 0.5f
        pillRectF.set(pillL, pillT, pillL + pillW, pillT + pillH)
        handlePillPaint.color = morphPillColor
        canvas.drawRoundRect(pillRectF, handlePillCornerPx, handlePillCornerPx, handlePillPaint)

        val activeBottomNavH = if (bottomNavEnabled) bottomNavBarHeightPx else 0f
        val videoBottom = (cardRectF.bottom - activeBottomNavH).coerceAtLeast(barBottom)
        if (barBottom < videoBottom) {
          videoRectF.set(cardRectF.left, barBottom, cardRectF.right, videoBottom)
          val bmp = morphBitmap?.takeIf { !it.isRecycled }
          if (bmp != null) {
            canvas.drawBitmap(bmp, null, videoRectF, bitmapPaint)
          } else {
            canvas.drawRect(videoRectF, videoBgPaint)
          }
        }
        if (activeBottomNavH > 0f && videoBottom < cardRectF.bottom) {
          navRectF.set(cardRectF.left, videoBottom, cardRectF.right, cardRectF.bottom)
          canvas.drawRect(navRectF, bottomNavBgPaint)
        }
        canvas.restoreToCount(save)

        val borderInset = hairlineStrokePx * 0.5f
        cardRectF.inset(borderInset, borderInset)
        canvas.drawRoundRect(
          cardRectF,
          (cornerRadiusPx - borderInset).coerceAtLeast(1f),
          (cornerRadiusPx - borderInset).coerceAtLeast(1f),
          cardStrokePaint,
        )
      }

      val frameZeroCb = onMorphFrameZeroDrawn
      if (frameZeroCb != null) {
        onMorphFrameZeroDrawn = null
        postOnAnimation { frameZeroCb() }
      }
    }
  }

  private fun cancelActiveCornerMorph() {
    cornerMorphGeneration++
    val anim = cornerMorphAnimator
    cornerMorphAnimator = null
    anim?.cancel()
    rootView?.visibility = View.VISIBLE
    popupCardView?.alpha = 1f
    rootView?.alpha = 1f
    val bmp = cornerMorphBitmap
    cornerMorphBitmap = null
    if (bmp != null && !bmp.isRecycled) {
      bmp.recycle()
    }
  }

  private fun setResizePreviewTouchableDuringMorph(preview: ResizePreviewOverlayView, touchable: Boolean) {
    val p = resizePreviewParams ?: return
    val targetFlags = if (touchable) {
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED
    } else {
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED
    }
    if (p.flags != targetFlags) {
      p.flags = targetFlags
      if (preview.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(preview, p) }
      }
    }
  }

  private fun startCornerMorphTransition(
    startVis: FloatingWindowGeometry.WindowBounds,
    target: FloatingWindowGeometry.WindowBounds,
  ) {
    // Morph anchored-opposite corner resizes on the static full-screen canvas so WindowManager setPosition never races buffer relayouts.
    cancelActiveCornerMorph()
    val morphGen = ++cornerMorphGeneration
    fadingResizePreviewView?.let { fading ->
      fadingResizePreviewView = null
      fading.animate().cancel()
      if (fading.isAttachedToWindow) {
        runCatching { windowManager.removeViewImmediate(fading) }
      }
    }

    val existing = resizePreviewView
    val preview = if (existing != null && existing.isAttachedToWindow) {
      existing.animate().cancel()
      existing.alpha = 1f
      existing
    } else {
      showOrUpdateResizePreview(target)
      resizePreviewView ?: run {
        animateWindowBounds(
          targetX = target.x,
          targetY = target.y,
          targetW = target.width,
          targetH = target.height,
          useSpring = false,
          durationMs = 230L,
          useEaseOut = true,
          onEnd = { applyOuterShape() },
        )
        return
      }
    }
    // Remove FLAG_NOT_TOUCHABLE temporarily during morph so Android 12+ does not cap overlay alpha to 0.8f.
    setResizePreviewTouchableDuringMorph(preview, touchable = true)

    val tv = textureView
    val videoSnap = if (tv != null && tv.isAvailable && tv.width > 0 && tv.height > 0 && !connectionStatusVisible) {
      runCatching { tv.getBitmap() }.getOrNull()
    } else {
      null
    }
    cornerMorphBitmap = videoSnap
    val pillColor = handlePillDrawable?.color?.defaultColor ?: COLOR_PILL_IDLE

    var rootMovedToTarget = false
    fun moveRootOnceToTarget() {
      if (rootMovedToTarget) return
      rootMovedToTarget = true
      val r = rootView ?: return
      val p = layoutParams ?: return
      val b = currentBleedPx
      p.x = target.x - b
      p.y = target.y - b
      p.width = target.width + b * 2
      p.height = target.height + b * 2
      popupCardView?.alpha = 0f
      // Relayout once while invisible so WindowManager snaps frame without starting MoveAnimationSpec leash.
      r.visibility = View.INVISIBLE
      if (r.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(r, p) }
      }
      applyOuterShape()
      r.postOnAnimation {
        if (cornerMorphGeneration != morphGen) return@postOnAnimation
        r.postOnAnimation {
          if (cornerMorphGeneration != morphGen) return@postOnAnimation
          r.visibility = View.VISIBLE
          applyOuterShape()
        }
      }
    }

    val startL = startVis.x.toFloat()
    val startT = startVis.y.toFloat()
    val startR = (startVis.x + startVis.width).toFloat()
    val startB = (startVis.y + startVis.height).toFloat()
    val targetL = target.x.toFloat()
    val targetT = target.y.toFloat()
    val targetR = (target.x + target.width).toFloat()
    val targetB = (target.y + target.height).toFloat()

    preview.startMorph(
      startBounds = startVis,
      target = target,
      bitmap = videoSnap,
      pillColor = pillColor,
      onFrameZero = {
        if (resizePreviewView === preview) {
          moveRootOnceToTarget()
        }
      },
    )

    cornerMorphAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
      duration = 230L
      interpolator = PathInterpolator(0.22f, 1f, 0.36f, 1f)
      var cancelled = false
      addUpdateListener { anim ->
        if (resizePreviewView !== preview) return@addUpdateListener
        val f = anim.animatedValue as Float
        val l = startL + (targetL - startL) * f
        val t = startT + (targetT - startT) * f
        val rEdge = startR + (targetR - startR) * f
        val bEdge = startB + (targetB - startB) * f
        val fade = (1f - (f / 0.60f)).coerceIn(0f, 1f)
        preview.updateMorphFrame(l, t, rEdge, bEdge, fade)
      }
      addListener(
        object : AnimatorListenerAdapter() {
          override fun onAnimationCancel(animation: Animator) {
            cancelled = true
          }

          override fun onAnimationEnd(animation: Animator) {
            if (cancelled) return
            if (cornerMorphAnimator === animation) {
              cornerMorphAnimator = null
            }
            moveRootOnceToTarget()
            rootView?.visibility = View.VISIBLE
            popupCardView?.alpha = 1f
            applyOuterShape()
            preview.postOnAnimation {
              if (resizePreviewView === preview) {
                resizePreviewView = null
                resizePreviewParams = null
              }
              if (preview.isAttachedToWindow) {
                runCatching { windowManager.removeViewImmediate(preview) }
              }
              val bmp = cornerMorphBitmap
              cornerMorphBitmap = null
              if (bmp != null && !bmp.isRecycled) {
                bmp.recycle()
              }
            }
          }
        },
      )
      start()
    }
  }

  @SuppressLint("ClickableViewAccessibility")
  private fun showOrUpdateResizePreview(target: FloatingWindowGeometry.WindowBounds) {
    fadingResizePreviewView?.let { fading ->
      fadingResizePreviewView = null
      fading.animate().cancel()
      if (fading.isAttachedToWindow) {
        runCatching { windowManager.removeViewImmediate(fading) }
      }
    }
    val existing = resizePreviewView
    if (existing != null && existing.isAttachedToWindow) {
      existing.animate().cancel()
      existing.alpha = 1f
      setResizePreviewTouchableDuringMorph(existing, touchable = false)
      existing.updateTarget(target)
      return
    }
    if (existing != null) {
      resizePreviewView = null
      resizePreviewParams = null
    }

    // Draw the resize outline on a static screen-sized overlay so WindowManager surface resizing never stretches strokes or clips shadows.
    val (screenW, screenH) = currentScreenSizePx()
    val view = ResizePreviewOverlayView(appContext).apply {
      updateTarget(target)
      setOnTouchListener { _, ev ->
        if (ev.actionMasked == MotionEvent.ACTION_DOWN) {
          dismissResizePreview(animateFade = false)
        }
        false
      }
    }
    val pParams = WindowManager.LayoutParams(
      screenW,
      screenH,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = 0
      y = 0
      windowAnimations = 0
    }
    resizePreviewView = view
    resizePreviewParams = pParams
    windowManager.addView(view, pParams)
  }

  private fun dismissResizePreview(animateFade: Boolean) {
    if (!animateFade) {
      cancelActiveCornerMorph()
      fadingResizePreviewView?.let { fading ->
        fadingResizePreviewView = null
        fading.animate().cancel()
        if (fading.isAttachedToWindow) {
          runCatching { windowManager.removeViewImmediate(fading) }
        }
      }
    }
    val preview = resizePreviewView ?: return
    resizePreviewView = null
    resizePreviewParams = null
    preview.animate().cancel()
    if (!animateFade) {
      if (preview.isAttachedToWindow) {
        runCatching { windowManager.removeViewImmediate(preview) }
      }
      return
    }
    fadingResizePreviewView = preview
    preview.animate()
      .alpha(0f)
      .setDuration(140L)
      .withEndAction {
        if (fadingResizePreviewView === preview) {
          fadingResizePreviewView = null
        }
        if (preview.isAttachedToWindow) {
          runCatching { windowManager.removeViewImmediate(preview) }
        }
      }
      .start()
  }

  private fun animateWindowBounds(
    targetX: Int,
    targetY: Int,
    targetW: Int,
    targetH: Int,
    useSpring: Boolean,
    durationMs: Long = if (useSpring) 260L else 220L,
    useEaseOut: Boolean = false,
    onProgress: ((Float) -> Unit)? = null,
    onEnd: (() -> Unit)? = null,
  ) {
    val root = rootView ?: return
    val params = layoutParams ?: return
    syncDockedChromeVisibility()
    cancelActiveCornerMorph()
    boundsAnimator?.cancel()

    val b = currentBleedPx
    val winTargetX = targetX - b
    val winTargetY = targetY - b
    val winTargetW = targetW + b * 2
    val winTargetH = targetH + b * 2

    val startX = params.x
    val startY = params.y
    val startW = params.width
    val startH = params.height
    if (startX == winTargetX && startY == winTargetY && startW == winTargetW && startH == winTargetH) {
      onEnd?.invoke()
      return
    }

    boundsAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
      duration = durationMs
      interpolator = when {
        useSpring -> OvershootInterpolator(0.55f)
        useEaseOut -> PathInterpolator(0.22f, 1f, 0.36f, 1f)
        else -> DecelerateInterpolator(2.1f)
      }
      addUpdateListener { anim ->
        val f = anim.animatedValue as Float
        params.x = (startX + (winTargetX - startX) * f).roundToInt()
        params.y = (startY + (winTargetY - startY) * f).roundToInt()
        params.width = (startW + (winTargetW - startW) * f).roundToInt().coerceAtLeast(1)
        params.height = (startH + (winTargetH - startH) * f).roundToInt().coerceAtLeast(1)
        onProgress?.invoke(f.coerceIn(0f, 1f))
        if (root.isAttachedToWindow) {
          runCatching { windowManager.updateViewLayout(root, params) }
        }
      }
      addListener(
        object : AnimatorListenerAdapter() {
          override fun onAnimationEnd(animation: Animator) {
            onEnd?.invoke()
          }
        },
      )
      start()
    }
  }

  private fun setImeFocused(enable: Boolean) {
    if (imeFocused == enable) return
    val root = rootView ?: return
    val params = layoutParams ?: return
    val proxy = imeProxyView ?: return
    val imm = appContext.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager

    imeFocused = enable
    imeFocusedState.value = enable
    if (enable) {
      params.flags = (params.flags and WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE.inv()) or
        WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL or
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
      proxy.isFocusable = true
      proxy.isFocusableInTouchMode = true
      proxy.post {
        if (!imeFocused) return@post
        proxy.requestFocus()
        imm?.restartInput(proxy)
        imm?.showSoftInput(proxy, InputMethodManager.SHOW_IMPLICIT)
      }
    } else {
      proxy.clearImeState()
      proxy.isFocusable = false
      proxy.isFocusableInTouchMode = false
      imm?.hideSoftInputFromWindow(proxy.windowToken, 0)
      params.flags = params.flags or
        WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
    }
  }

  private fun dispatchVideoTouchFrame(event: MotionEvent, vwPx: Int, vhPx: Int) {
    val contacts = touchBoundsFilter.filterMotionEvent(
      event = event,
      viewW = vwPx,
      viewH = vhPx,
      desktopW = remoteWidth,
      desktopH = remoteHeight,
    )
    if (contacts.isNotEmpty()) {
      boundEngine?.sendTouchFrame(contacts)
    }
  }

  private fun sendSynthesizedTouchDown(pointerId: Int, xPx: Float, yPx: Float, vwPx: Int, vhPx: Int) {
    touchBoundsFilter.registerSynthesizedDown(pointerId, xPx, yPx, vwPx, vhPx)
    val vw = vwPx.coerceAtLeast(1).toFloat()
    val vh = vhPx.coerceAtLeast(1).toFloat()
    val dw = remoteWidth.coerceAtLeast(1)
    val dh = remoteHeight.coerceAtLeast(1)
    val sx = ((xPx / vw) * dw).roundToInt().coerceIn(0, dw - 1)
    val sy = ((yPx / vh) * dh).roundToInt().coerceIn(0, dh - 1)
    boundEngine?.sendTouchFrame(
      listOf(
        DirectStreamProtocol.TouchContact(
          id = pointerId and 0xFF,
          phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
          x = sx,
          y = sy,
        ),
      ),
    )
  }

  private fun applyOuterShape() {
    val card = popupCardView ?: return
    val bg = outerBgDrawable
    val r = dpF(OUTER_CORNER_DP)
    bg?.cornerRadius = r
    bg?.setColor(Color.rgb(0x16, 0x18, 0x1E))
    bg?.setStroke(dp(1), Color.argb(64, 255, 255, 255))
    card.outlineProvider = object : ViewOutlineProvider() {
      override fun getOutline(view: View, outline: Outline) {
        if (view.width > 0 && view.height > 0) {
          outline.setRoundRect(0, 0, view.width, view.height, r)
        }
      }
    }
    card.invalidateOutline()
  }

  private fun refreshStatusOverlay() {
    val overlay = statusOverlay ?: return
    if (!connectionStatusVisible || dockEdge != DockEdge.NONE) {
      overlay.visibility = View.GONE
      return
    }
    statusOverlayText?.text = connectionStatusText.ifBlank { "正在连接…" }
    statusReconnectBtn?.visibility = if (connectionCanReconnect) View.VISIBLE else View.GONE
    overlay.visibility = View.VISIBLE
  }

  private fun attachSurfaceIfReady() {
    val tv = textureView ?: return
    if (tv.isAvailable && boundSurface == null) {
      val s = Surface(tv.surfaceTexture)
      boundSurface = s
      boundEngine?.attachSurface(s, tv.width, tv.height)
    } else if (boundSurface != null) {
      boundEngine?.attachSurface(boundSurface, tv.width, tv.height)
    }
  }

  private fun scheduleCoverTimeout() {
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.postDelayed(coverTimeoutRunnable, TRANSITION_COVER_TIMEOUT_MS)
  }

  private fun fadeOutTransitionCover() {
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    val cover = transitionCoverView ?: run {
      pendingTransitionCover = null
      return
    }
    pendingTransitionCover = null
    if (cover.visibility != View.VISIBLE) return
    cover.animate().cancel()
    cover.animate()
      .alpha(0f)
      .setDuration(TRANSITION_COVER_FADE_MS)
      .withEndAction {
        if (transitionCoverView === cover) {
          cover.visibility = View.GONE
          cover.setImageDrawable(null)
        }
      }
      .start()
  }

  private fun performHapticFeedbackSafe() {
    rootView?.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
  }

  private inner class PopupImeProxyView(context: Context) : View(context) {
    private val imeEditable: Editable = Editable.Factory.getInstance().newEditable("")
    private var batchDepth: Int = 0

    init {
      isFocusable = false
      isFocusableInTouchMode = false
    }

    fun clearImeState() {
      batchDepth = 0
      imeEditable.clear()
    }

    override fun onCheckIsTextEditor(): Boolean = imeFocused

    override fun onCreateInputConnection(outAttrs: EditorInfo): InputConnection {
      outAttrs.inputType = InputType.TYPE_CLASS_TEXT or
        InputType.TYPE_TEXT_FLAG_MULTI_LINE or
        InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
      outAttrs.imeOptions = EditorInfo.IME_ACTION_NONE or
        EditorInfo.IME_FLAG_NO_EXTRACT_UI or
        EditorInfo.IME_FLAG_NO_FULLSCREEN
      return PopupInputConnection()
    }

    override fun onKeyPreIme(keyCode: Int, event: KeyEvent): Boolean {
      if (imeFocused && keyCode == KeyEvent.KEYCODE_BACK && event.action == KeyEvent.ACTION_UP) {
        setImeFocused(false)
        return false
      }
      return super.onKeyPreIme(keyCode, event)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
      if (imeFocused && shouldForwardKey(event) &&
        softKeyboardDispatcher.dispatchImeKeyEvent(keyCode, true, event.unicodeChar)
      ) {
        return true
      }
      return super.onKeyDown(keyCode, event)
    }

    override fun onKeyUp(keyCode: Int, event: KeyEvent): Boolean {
      if (imeFocused && shouldForwardKey(event) &&
        softKeyboardDispatcher.dispatchImeKeyEvent(keyCode, false, event.unicodeChar)
      ) {
        return true
      }
      return super.onKeyUp(keyCode, event)
    }

    @Suppress("DEPRECATION")
    override fun onKeyMultiple(keyCode: Int, repeatCount: Int, event: KeyEvent): Boolean {
      val chars = event.characters
      if (imeFocused && keyCode == KeyEvent.KEYCODE_UNKNOWN && !chars.isNullOrEmpty()) {
        softKeyboardDispatcher.dispatchCommittedText(chars)
        return true
      }
      return super.onKeyMultiple(keyCode, repeatCount, event)
    }

    private fun shouldForwardKey(event: KeyEvent): Boolean {
      return when (event.keyCode) {
        KeyEvent.KEYCODE_BACK,
        KeyEvent.KEYCODE_HOME,
        KeyEvent.KEYCODE_MENU,
        KeyEvent.KEYCODE_POWER,
        KeyEvent.KEYCODE_VOLUME_UP,
        KeyEvent.KEYCODE_VOLUME_DOWN,
        KeyEvent.KEYCODE_VOLUME_MUTE -> false
        else -> true
      }
    }

    private inner class PopupInputConnection : BaseInputConnection(this@PopupImeProxyView, true) {
      override fun getEditable(): Editable = imeEditable

      override fun beginBatchEdit(): Boolean {
        batchDepth++
        return super.beginBatchEdit()
      }

      override fun endBatchEdit(): Boolean {
        batchDepth = (batchDepth - 1).coerceAtLeast(0)
        trimEditableIfIdle()
        return super.endBatchEdit()
      }

      override fun commitText(text: CharSequence?, newCursorPosition: Int): Boolean {
        val committed = text?.toString().orEmpty()
        val ok = super.commitText(text, newCursorPosition)
        if (committed.isNotEmpty()) {
          softKeyboardDispatcher.dispatchCommittedText(committed)
        }
        trimEditableIfIdle()
        return ok
      }

      override fun finishComposingText(): Boolean {
        val start = BaseInputConnection.getComposingSpanStart(imeEditable)
        val end = BaseInputConnection.getComposingSpanEnd(imeEditable)
        val leftover = if (start >= 0 && end > start && end <= imeEditable.length) {
          imeEditable.subSequence(start, end).toString()
        } else {
          ""
        }
        val ok = super.finishComposingText()
        if (leftover.isNotEmpty()) {
          softKeyboardDispatcher.dispatchCommittedText(leftover)
        }
        trimEditableIfIdle()
        return ok
      }

      override fun deleteSurroundingText(beforeLength: Int, afterLength: Int): Boolean {
        val compStart = BaseInputConnection.getComposingSpanStart(imeEditable)
        val compEnd = BaseInputConnection.getComposingSpanEnd(imeEditable)
        val selEnd = Selection.getSelectionEnd(imeEditable).coerceAtLeast(0)
        val composingBefore = if (compStart >= 0 && compEnd > compStart && selEnd > compStart) {
          (selEnd - compStart).coerceAtLeast(0)
        } else {
          0
        }
        val remoteDeletes = (beforeLength - composingBefore).coerceAtLeast(0)
        val ok = super.deleteSurroundingText(beforeLength, afterLength)
        if (remoteDeletes > 0) {
          softKeyboardDispatcher.dispatchDeleteBackward(remoteDeletes)
        }
        return ok
      }

      override fun deleteSurroundingTextInCodePoints(beforeLength: Int, afterLength: Int): Boolean =
        deleteSurroundingText(beforeLength, afterLength)

      override fun performEditorAction(actionCode: Int): Boolean {
        return when (actionCode) {
          EditorInfo.IME_ACTION_DONE,
          EditorInfo.IME_ACTION_GO,
          EditorInfo.IME_ACTION_NEXT,
          EditorInfo.IME_ACTION_SEARCH,
          EditorInfo.IME_ACTION_SEND -> {
            WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ENTER)?.let { sc ->
              softKeyboardDispatcher.dispatchKeyTap(sc)
            }
            true
          }
          else -> super.performEditorAction(actionCode)
        }
      }

      private fun trimEditableIfIdle() {
        if (batchDepth > 0 || imeEditable.length <= 256) return
        val start = BaseInputConnection.getComposingSpanStart(imeEditable)
        val end = BaseInputConnection.getComposingSpanEnd(imeEditable)
        if (start >= 0 && end > start) return
        val tail = imeEditable.subSequence(imeEditable.length - 32, imeEditable.length).toString()
        imeEditable.replace(0, imeEditable.length, tail)
        Selection.setSelection(imeEditable, imeEditable.length)
      }
    }
  }

  private fun currentScreenSizePx(): Pair<Int, Int> {
    return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val bounds = windowManager.currentWindowMetrics.bounds
      bounds.width() to bounds.height()
    } else {
      val dm = DisplayMetrics()
      @Suppress("DEPRECATION")
      windowManager.defaultDisplay.getRealMetrics(dm)
      dm.widthPixels to dm.heightPixels
    }
  }

  private fun currentVerticalInsetsPx(): Pair<Int, Int> {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val insets = windowManager.currentWindowMetrics.windowInsets
        .getInsetsIgnoringVisibility(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
      return insets.top to insets.bottom
    }
    val res = appContext.resources
    val statusId = res.getIdentifier("status_bar_height", "dimen", "android")
    val navId = res.getIdentifier("navigation_bar_height", "dimen", "android")
    val top = if (statusId > 0) res.getDimensionPixelSize(statusId) else dp(24)
    val bottom = if (navId > 0) res.getDimensionPixelSize(navId) else dp(24)
    return top to bottom
  }

  private fun dp(v: Int): Int = (v * density).roundToInt()

  private fun dpF(v: Float): Float = v * density

  private fun createEdgeChevronDrawable(pointingRight: Boolean): Drawable {
    val px = dp(14).coerceAtLeast(24)
    val bmp = createBitmap(px, px)
    val canvas = Canvas(bmp)
    val p = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      color = Color.rgb(236, 240, 246)
      style = Paint.Style.STROKE
      strokeWidth = px * 0.12f
      strokeCap = Paint.Cap.ROUND
      strokeJoin = Paint.Join.ROUND
    }
    val s = px.toFloat()
    val path = Path().apply {
      if (pointingRight) {
        moveTo(s * 0.36f, s * 0.22f)
        lineTo(s * 0.68f, s * 0.50f)
        lineTo(s * 0.36f, s * 0.78f)
      } else {
        moveTo(s * 0.64f, s * 0.22f)
        lineTo(s * 0.32f, s * 0.50f)
        lineTo(s * 0.64f, s * 0.78f)
      }
    }
    canvas.drawPath(path, p)
    return BitmapDrawable(appContext.resources, bmp)
  }

  companion object {
    private const val HANDLE_BAR_DP = 16
    private const val BOTTOM_NAV_BAR_DP = 36
    private const val HANDLE_TOUCH_MIN_DP = 22f
    private const val HANDLE_PILL_WIDTH_DP = 38
    private const val HANDLE_PILL_HEIGHT_DP = 3
    private const val CORNER_HIT_DP = 24f
    private const val OUTER_CORNER_DP = 14f
    private const val OUTER_GESTURE_BLEED_DP = 14
    private const val TOP_OUTSIDE_GUARD_DP = 2f
    private const val DOCKED_SCALE_FACTOR = 0.32f
    private const val PREF_POPUP_HEIGHT_FRACTION = "android_popup_height_fraction"
    private const val PREF_ANDROID_BOTTOM_NAV_ENABLED = "android_host_bottom_nav_enabled"
    private const val DEFAULT_HEIGHT_FRACTION = 0.74f
    private const val FULLSCREEN_HANDOFF_HIDE_DELAY_MS = 16L
    private const val PREWARM_PANEL_DELAY_MS = 140L
    private const val PANEL_ANIM_PAD_DP = 6
    private const val TRANSITION_COVER_FADE_MS = 45L
    private const val TRANSITION_COVER_TIMEOUT_MS = 800L
    private const val COVER_IDR_RETRY_INTERVAL_MS = 1000L
    private const val MAX_COVER_IDR_RETRIES = 10

    private const val PANEL_FLAGS_VISIBLE =
      WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL or
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED

    private const val PANEL_FLAGS_HIDDEN =
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED

    private val COLOR_PILL_IDLE = Color.rgb(0x7D, 0xA7, 0xF0)
    private val COLOR_PILL_ACTIVE = Color.rgb(0xA8, 0xCB, 0xFF)
    private val COLOR_PILL_UNFOCUSED = Color.rgb(0x75, 0x7A, 0x85)
    private val COLOR_PILL_DOCK_PRIMED = Color.rgb(0x38, 0xBD, 0xF8)
  }
}

internal fun DirectTouchBoundsFilter.filterMotionEvent(
  event: MotionEvent,
  viewW: Int,
  viewH: Int,
  desktopW: Int,
  desktopH: Int,
): List<DirectStreamProtocol.TouchContact> {
  val count = event.pointerCount.coerceAtMost(DirectStreamProtocol.MAX_TOUCH_CONTACTS)
  if (count <= 0) return emptyList()
  val pointers = ArrayList<DirectTouchBoundsFilter.RawPointer>(count)
  for (i in 0 until count) {
    pointers.add(
      DirectTouchBoundsFilter.RawPointer(
        id = event.getPointerId(i),
        xPx = event.getX(i),
        yPx = event.getY(i),
      ),
    )
  }
  return filterFrame(
    actionMasked = event.actionMasked,
    actionIndex = event.actionIndex,
    pointers = pointers,
    viewW = viewW,
    viewH = viewH,
    desktopW = desktopW,
    desktopH = desktopH,
  )
}
