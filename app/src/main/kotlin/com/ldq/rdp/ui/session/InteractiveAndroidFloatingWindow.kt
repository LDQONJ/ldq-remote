package com.ldq.rdp.ui.session

import android.animation.Animator
import android.animation.AnimatorListenerAdapter
import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Outline
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.RectF
import android.graphics.SurfaceTexture
import android.graphics.Typeface
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Handler
import android.os.Looper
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
import android.view.inputmethod.BaseInputConnection
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.FrameLayout
import android.widget.ImageButton
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.graphics.createBitmap
import com.ldq.rdp.input.AndroidEdgeGestureDetector
import com.ldq.rdp.input.DirectTouchBoundsFilter
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.SoftKeyboardDispatcher
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.FloatingOverlayHandle
import com.ldq.rdp.rdp.FloatingWindowGeometry
import com.ldq.rdp.rdp.FloatingWindowGeometry.DockEdge
import com.ldq.rdp.rdp.RdpEngine
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Interactive PiP-style Android host phone/tablet popup window designed for large-screen controllers.
 *
 * Features:
 * - Slim top drag/title bar with Keep-Unlocked, Dim-Screen, Keyboard, Mute, Fullscreen, and Close controls
 * - Live direct multi-touch video canvas with edge gesture support and external mouse passthrough
 * - Dynamic IME focus switching (yields focus back to underlying tablet apps when hidden or tapped outside)
 * - Slim bottom Android navigation bar (Back, Home, Recents, Notifications) + aspect-locked corner resize grip
 * - Compact edge dock pill (`34dp x 92dp`) on left/right screen edge that shrinks cleanly without destroying
 *   [TextureView]'s decoding Surface and smoothly restores its previous expanded size on tap or inward pull.
 */
class InteractiveAndroidFloatingWindow(
  private val context: Context,
  private val onCloseSession: () -> Unit,
  private val onToggleMute: () -> Unit,
  private val onReturnFullscreen: () -> Unit,
  private val onToggleKeepUnlocked: (Boolean) -> Unit,
  private val onToggleDimScreen: (Boolean) -> Unit,
  private val onReconnect: () -> Unit,
) : FloatingOverlayHandle {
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
  private var outerBgDrawable: GradientDrawable? = null
  private var layoutParams: WindowManager.LayoutParams? = null
  private var contentColumn: LinearLayout? = null
  private var topBar: LinearLayout? = null
  private var bottomBar: LinearLayout? = null
  private var videoHost: FrameLayout? = null
  private var textureView: TextureView? = null
  private var transitionCoverView: ImageView? = null
  private var imeProxyView: PopupImeProxyView? = null
  private var statusDotView: View? = null
  private var hostLabelView: TextView? = null
  private var keepUnlockedBtn: ImageButton? = null
  private var dimScreenBtn: ImageButton? = null
  private var keyboardBtn: ImageButton? = null
  private var muteBtn: ImageButton? = null
  private var statusOverlay: LinearLayout? = null
  private var statusOverlayText: TextView? = null
  private var statusReconnectBtn: TextView? = null
  private var dockPillView: LinearLayout? = null
  private var dockDotView: View? = null
  private var dockArrowView: TextView? = null
  private var boundsAnimator: ValueAnimator? = null

  private var boundEngine: RdpEngine? = null
  private var boundSurface: Surface? = null
  private var pendingTransitionCover: Bitmap? = null
  @Volatile private var awaitingFirstLiveFrame: Boolean = false
  @Volatile private var hasRenderedLiveFrame: Boolean = false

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
  private var connectionStatusVisible: Boolean = false
  private var connectionIsActive: Boolean = false
  private var connectionCanReconnect: Boolean = false
  private var connectionStatusText: String = ""
  private var dockEdge: DockEdge = DockEdge.NONE

  override var isShowing: Boolean = false
    private set

  private val coverTimeoutRunnable = Runnable {
    if (awaitingFirstLiveFrame) {
      awaitingFirstLiveFrame = false
      fadeOutTransitionCover()
    }
  }

  private val handoffHideRunnable = Runnable {
    setOverlayLayerAlpha(alpha = 0f, touchable = false)
  }

  @SuppressLint("ClickableViewAccessibility")
  override fun show(
    engine: RdpEngine,
    hostTitle: String,
    remoteWidth: Int,
    remoteHeight: Int,
    muted: Boolean,
    initialSnapshot: Bitmap?,
  ) {
    this.remoteWidth = remoteWidth.coerceAtLeast(1)
    this.remoteHeight = remoteHeight.coerceAtLeast(1)
    pointerController.updateDesktopSize(this.remoteWidth, this.remoteHeight)
    this.isMuted = muted

    if (isShowing && rootView != null) {
      mainHandler.removeCallbacks(handoffHideRunnable)
      setOverlayLayerAlpha(alpha = 1f, touchable = true)
      boundEngine = engine
      hostLabelView?.text = hostTitle
      updateMuted(muted)
      attachSurfaceIfReady()
      return
    }

    boundEngine = engine
    hasRenderedLiveFrame = false
    val validSnapshot = initialSnapshot?.takeIf { !it.isRecycled }
    pendingTransitionCover = validSnapshot
    awaitingFirstLiveFrame = validSnapshot != null
    dockEdge = DockEdge.NONE

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = dp(CHROME_HEIGHT_DP)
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

    val margin = dp(16)
    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - expandedHeight - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val initialX = (screenW - expandedWidth - dp(24)).coerceAtLeast(margin)
    val initialY = ((screenH - expandedHeight) / 2).coerceIn(minY, maxY)
    lastExpandedX = initialX
    lastExpandedY = initialY

    val params = WindowManager.LayoutParams(
      expandedWidth,
      expandedHeight,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = initialX
      y = initialY
      softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_NOTHING
    }

    val container = buildViews(hostTitle)
    wireWindowInteractions(container, params)

    rootView = container
    layoutParams = params
    params.alpha = 1f
    windowManager.addView(container, params)
    isShowing = true
    applyOuterShape(dockedEdge = DockEdge.NONE)
    refreshToolbarVisuals()
    refreshStatusOverlay()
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
    cover.animate().cancel()
    cover.setImageBitmap(snapshot)
    cover.alpha = 1f
    cover.visibility = View.VISIBLE
    scheduleCoverTimeout()
  }

  override fun prepareForFullscreenLaunch() {
    if (!isShowing) return
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    boundsAnimator?.cancel()
    boundsAnimator = null
    setOverlayLayerAlpha(alpha = 1f, touchable = false)
    mainHandler.postDelayed(handoffHideRunnable, FULLSCREEN_HANDOFF_HIDE_DELAY_MS)
  }

  override fun hideImmediatelyForFullscreenHandoff() {
    if (!isShowing) return
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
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
    if (!isShowing || dockEdge != DockEdge.NONE) return null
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
    muteBtn?.setImageDrawable(createSpeakerDrawable(muted))
  }

  override fun updateHostLabel(title: String) {
    hostLabelView?.text = title
  }

  override fun updateRemoteAspect(width: Int, height: Int) {
    if (width <= 0 || height <= 0) return
    remoteWidth = width
    remoteHeight = height
    pointerController.updateDesktopSize(width, height)
    if (!isShowing) return
    mainHandler.post { applyExpandedSizeForCurrentScreen() }
  }

  override fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean) {
    connectionStatusVisible = connecting || !statusText.isNullOrBlank() || canReconnect
    connectionIsActive = !connecting && statusText.isNullOrBlank() && !canReconnect
    connectionCanReconnect = canReconnect
    connectionStatusText = statusText.orEmpty()
    mainHandler.post { refreshStatusOverlay() }
  }

  override fun updateAndroidHostToggles(keepUnlocked: Boolean, dimScreen: Boolean) {
    keepUnlockedActive = keepUnlocked
    dimScreenActive = dimScreen
    mainHandler.post { refreshToolbarVisuals() }
  }

  override fun revealIfDocked() {
    mainHandler.post {
      if (isShowing && dockEdge != DockEdge.NONE) {
        popOutFromDock()
      }
    }
  }

  override fun dismiss() {
    setImeFocused(false)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    boundsAnimator?.cancel()
    boundsAnimator = null

    rootView?.animate()?.cancel()
    transitionCoverView?.animate()?.cancel()
    transitionCoverView?.setImageDrawable(null)
    transitionCoverView = null
    pendingTransitionCover = null
    awaitingFirstLiveFrame = false
    hasRenderedLiveFrame = false

    val view = rootView
    rootView = null
    outerBgDrawable = null
    layoutParams = null
    contentColumn = null
    topBar = null
    bottomBar = null
    videoHost = null
    textureView = null
    imeProxyView = null
    statusDotView = null
    hostLabelView = null
    keepUnlockedBtn = null
    dimScreenBtn = null
    keyboardBtn = null
    muteBtn = null
    statusOverlay = null
    statusOverlayText = null
    statusReconnectBtn = null
    dockPillView = null
    dockDotView = null
    dockArrowView = null
    isShowing = false
    dockEdge = DockEdge.NONE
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

  private fun buildViews(hostTitle: String): FrameLayout {
    val bgDrawable = GradientDrawable().apply {
      setColor(Color.rgb(0x14, 0x16, 0x1D))
      setStroke(dp(1), Color.argb(56, 255, 255, 255))
      cornerRadius = dpF(OUTER_CORNER_DP)
    }
    outerBgDrawable = bgDrawable

    val outer = object : FrameLayout(appContext) {
      override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
        if (ev.actionMasked == MotionEvent.ACTION_OUTSIDE && imeFocused) {
          setImeFocused(false)
          return false
        }
        return super.dispatchTouchEvent(ev)
      }

      override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        post { applyExpandedSizeForCurrentScreen() }
      }
    }.apply {
      background = bgDrawable
      outlineProvider = object : ViewOutlineProvider() {
        override fun getOutline(view: View, outline: Outline) {
          if (view.width > 0 && view.height > 0) {
            outline.setRoundRect(0, 0, view.width, view.height, dpF(OUTER_CORNER_DP))
          }
        }
      }
      clipToOutline = true
      elevation = dpF(14f)
    }

    val col = LinearLayout(appContext).apply {
      orientation = LinearLayout.VERTICAL
    }
    contentColumn = col

    val top = buildTopBar(hostTitle)
    topBar = top
    col.addView(top, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(TOP_BAR_DP)))

    val videoContainer = buildVideoArea()
    videoHost = videoContainer
    col.addView(
      videoContainer,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f),
    )

    val bottom = buildBottomBar()
    bottomBar = bottom
    col.addView(bottom, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(BOTTOM_BAR_DP)))

    outer.addView(
      col,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    val pill = buildDockPillView()
    dockPillView = pill
    outer.addView(
      pill,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    return outer
  }

  private fun buildTopBar(hostTitle: String): LinearLayout {
    val bar = LinearLayout(appContext).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
      setBackgroundColor(Color.rgb(0x18, 0x1A, 0x22))
      setPadding(dp(10), 0, dp(6), 0)
    }

    val dot = View(appContext).apply {
      background = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(Color.rgb(0xF5, 0x9E, 0x0B))
      }
    }
    statusDotView = dot
    bar.addView(
      dot,
      LinearLayout.LayoutParams(dp(7), dp(7)).apply {
        marginEnd = dp(6)
      },
    )

    val label = TextView(appContext).apply {
      text = hostTitle
      setTextColor(Color.rgb(0xF4, 0xF6, 0xFA))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
      typeface = Typeface.DEFAULT_BOLD
      maxLines = 1
      ellipsize = TextUtils.TruncateAt.END
    }
    hostLabelView = label
    bar.addView(
      label,
      LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
        marginEnd = dp(4)
      },
    )

    val btnSz = dp(26)
    val btnGap = dp(2)

    val keepBtn = createBarIconButton(createKeepUnlockedDrawable(), "保持被控端解锁") {
      performHapticFeedbackSafe()
      onToggleKeepUnlocked(!keepUnlockedActive)
    }
    keepUnlockedBtn = keepBtn
    bar.addView(keepBtn, LinearLayout.LayoutParams(btnSz, btnSz).apply { marginEnd = btnGap })

    val dimBtn = createBarIconButton(createDimBrightnessDrawable(), "降低被控端亮度") {
      performHapticFeedbackSafe()
      onToggleDimScreen(!dimScreenActive)
    }
    dimScreenBtn = dimBtn
    bar.addView(dimBtn, LinearLayout.LayoutParams(btnSz, btnSz).apply { marginEnd = btnGap })

    val kbBtn = createBarIconButton(createKeyboardDrawable(), "切换输入法键盘") {
      performHapticFeedbackSafe()
      setImeFocused(!imeFocused)
    }
    keyboardBtn = kbBtn
    bar.addView(kbBtn, LinearLayout.LayoutParams(btnSz, btnSz).apply { marginEnd = btnGap })

    val mBtn = createBarIconButton(createSpeakerDrawable(isMuted), "静音") {
      performHapticFeedbackSafe()
      onToggleMute()
    }
    muteBtn = mBtn
    bar.addView(mBtn, LinearLayout.LayoutParams(btnSz, btnSz).apply { marginEnd = btnGap })

    val fsBtn = createBarIconButton(createFullscreenDrawable(), "切回全屏") {
      performHapticFeedbackSafe()
      onReturnFullscreen()
    }
    bar.addView(fsBtn, LinearLayout.LayoutParams(btnSz, btnSz).apply { marginEnd = btnGap })

    val closeBtn = createBarIconButton(createCloseDrawable(), "断开并关闭弹窗") {
      performHapticFeedbackSafe()
      onCloseSession()
    }
    bar.addView(closeBtn, LinearLayout.LayoutParams(btnSz, btnSz))

    return bar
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
      setPadding(dp(16), dp(16), dp(16), dp(16))
      visibility = View.GONE
    }
    statusOverlay = statusBox

    val statusTv = TextView(appContext).apply {
      setTextColor(Color.rgb(0xEC, 0xEF, 0xF5))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 12.5f)
      gravity = Gravity.CENTER
    }
    statusOverlayText = statusTv
    statusBox.addView(statusTv, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT))

    val reconnectTv = TextView(appContext).apply {
      text = "重新连接"
      setTextColor(Color.rgb(0x11, 0x13, 0x19))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
      typeface = Typeface.DEFAULT_BOLD
      setPadding(dp(14), dp(6), dp(14), dp(6))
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
        topMargin = dp(10)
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

  private fun buildBottomBar(): LinearLayout {
    val bar = LinearLayout(appContext).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
      setBackgroundColor(Color.rgb(0x18, 0x1A, 0x22))
      setPadding(dp(6), 0, dp(2), 0)
    }

    val navRow = LinearLayout(appContext).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
    }
    val navItems = listOf(
      Triple("返回", DirectStreamProtocol.SPECIAL_ANDROID_BACK, createNavBackDrawable()),
      Triple("桌面", DirectStreamProtocol.SPECIAL_ANDROID_HOME, createNavHomeDrawable()),
      Triple("多任务", DirectStreamProtocol.SPECIAL_ANDROID_RECENTS, createNavRecentsDrawable()),
      Triple("通知栏", DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS, createNavNotificationsDrawable()),
    )
    navItems.forEach { (desc, action, drawable) ->
      val btn = createBarIconButton(drawable, desc) {
        performHapticFeedbackSafe()
        boundEngine?.sendSpecialAction(action)
      }
      navRow.addView(btn, LinearLayout.LayoutParams(0, dp(28), 1f))
    }
    bar.addView(navRow, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.MATCH_PARENT, 1f))

    val grip = ImageView(appContext).apply {
      setImageDrawable(createResizeGripDrawable())
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      contentDescription = "拖拽调整弹窗大小"
      tag = RESIZE_GRIP_TAG
    }
    bar.addView(grip, LinearLayout.LayoutParams(dp(30), LinearLayout.LayoutParams.MATCH_PARENT))

    return bar
  }

  private fun buildDockPillView(): LinearLayout {
    val pill = LinearLayout(appContext).apply {
      orientation = LinearLayout.VERTICAL
      gravity = Gravity.CENTER
      setBackgroundColor(Color.argb(232, 22, 25, 34))
      setPadding(dp(4), dp(8), dp(4), dp(8))
      visibility = View.GONE
    }

    val dot = View(appContext).apply {
      background = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(Color.rgb(0x22, 0xC5, 0x5E))
      }
    }
    dockDotView = dot
    pill.addView(
      dot,
      LinearLayout.LayoutParams(dp(6), dp(6)).apply {
        bottomMargin = dp(4)
      },
    )

    val arrow = TextView(appContext).apply {
      text = "‹"
      setTextColor(Color.rgb(0xF4, 0xF6, 0xFA))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f)
      typeface = Typeface.DEFAULT_BOLD
      gravity = Gravity.CENTER
    }
    dockArrowView = arrow
    pill.addView(arrow, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT))

    val hint = TextView(appContext).apply {
      text = "手机"
      setTextColor(Color.rgb(0xB4, 0xB9, 0xC4))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 9.5f)
      gravity = Gravity.CENTER
    }
    pill.addView(
      hint,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply {
        topMargin = dp(2)
      },
    )

    return pill
  }

  @SuppressLint("ClickableViewAccessibility")
  private fun wireWindowInteractions(root: FrameLayout, params: WindowManager.LayoutParams) {
    val touchSlop = ViewConfiguration.get(appContext).scaledTouchSlop

    // 1. Video area direct multi-touch + edge gestures + external mouse handling.
    val video = videoHost
    video?.setOnTouchListener { v, event ->
      if (dockEdge != DockEdge.NONE) return@setOnTouchListener false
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
        return@setOnTouchListener true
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
          AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer -> return@setOnTouchListener true
          is AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav -> {
            performHapticFeedbackSafe()
            boundEngine?.sendSpecialAction(edgeRes.specialAction)
            return@setOnTouchListener true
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
      true
    }

    video?.setOnGenericMotionListener { v, event ->
      if (dockEdge != DockEdge.NONE || !event.isFromSource(InputDevice.SOURCE_MOUSE)) {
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

    // 2. Top bar drag to reposition or drag off left/right screen edge to compact-dock.
    var topDownRawX = 0f
    var topDownRawY = 0f
    var topStartX = 0
    var topStartY = 0
    var topDragging = false
    var topVelocity: VelocityTracker? = null

    topBar?.setOnTouchListener { _, event ->
      if (dockEdge != DockEdge.NONE) return@setOnTouchListener false
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          boundsAnimator?.cancel()
          boundsAnimator = null
          topVelocity?.recycle()
          topVelocity = VelocityTracker.obtain().apply { addMovement(event) }
          topDownRawX = event.rawX
          topDownRawY = event.rawY
          topStartX = params.x
          topStartY = params.y
          topDragging = false
          true
        }
        MotionEvent.ACTION_MOVE -> {
          topVelocity?.addMovement(event)
          val dx = event.rawX - topDownRawX
          val dy = event.rawY - topDownRawY
          if (!topDragging && hypot(dx.toDouble(), dy.toDouble()) > touchSlop) {
            topDragging = true
          }
          if (topDragging) {
            val (screenW, screenH) = currentScreenSizePx()
            val (topInset, bottomInset) = currentVerticalInsetsPx()
            val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
            val margin = dp(12)
            val (nx, ny) = FloatingWindowGeometry.clampDragPosition(
              x = (topStartX + dx).roundToInt(),
              y = (topStartY + dy).roundToInt(),
              winWidth = params.width,
              winHeight = params.height,
              screenWidth = screenW,
              screenHeight = screenH,
              peekWidthPx = peekW,
              topInsetPx = topInset.coerceAtLeast(margin),
              bottomInsetPx = bottomInset.coerceAtLeast(margin),
            )
            params.x = nx
            params.y = ny
            if (root.isAttachedToWindow) {
              runCatching { windowManager.updateViewLayout(root, params) }
            }
          }
          true
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          val vt = topVelocity
          topVelocity = null
          var vx = 0f
          if (vt != null) {
            vt.addMovement(event)
            vt.computeCurrentVelocity(1000)
            vx = vt.xVelocity
            vt.recycle()
          }
          if (topDragging) {
            topDragging = false
            settleAfterExpandedDrag(vx)
          }
          true
        }
        else -> false
      }
    }

    // 3. Resize grip on bottom-right corner.
    var resizeDownRawX = 0f
    var resizeDownRawY = 0f
    var resizeStartVideoW = 0
    val gripView = bottomBar?.findViewWithTag<View>(RESIZE_GRIP_TAG)
    gripView?.setOnTouchListener { _, event ->
      if (dockEdge != DockEdge.NONE) return@setOnTouchListener false
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          boundsAnimator?.cancel()
          boundsAnimator = null
          resizeDownRawX = event.rawX
          resizeDownRawY = event.rawY
          resizeStartVideoW = params.width
          true
        }
        MotionEvent.ACTION_MOVE -> {
          val dx = event.rawX - resizeDownRawX
          val dy = event.rawY - resizeDownRawY
          val (screenW, screenH) = currentScreenSizePx()
          val (topInset, bottomInset) = currentVerticalInsetsPx()
          val chromePx = dp(CHROME_HEIGHT_DP)
          val nextSize = FloatingWindowGeometry.computeResizedPopupSize(
            startVideoWidthPx = resizeStartVideoW,
            deltaXPx = dx,
            deltaYPx = dy,
            screenWidthPx = screenW,
            screenHeightPx = screenH,
            density = density,
            remoteWidth = remoteWidth,
            remoteHeight = remoteHeight,
            chromeHeightPx = chromePx,
          )
          expandedWidth = nextSize.windowWidth
          expandedHeight = nextSize.windowHeight
          val margin = dp(12)
          val minY = topInset.coerceAtLeast(margin)
          val maxY = (screenH - expandedHeight - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
          val (clampedX, _) = FloatingWindowGeometry.clampPosition(
            x = params.x,
            y = params.y,
            winWidth = expandedWidth,
            winHeight = expandedHeight,
            screenWidth = screenW,
            screenHeight = screenH,
            marginPx = margin,
          )
          params.width = expandedWidth
          params.height = expandedHeight
          params.x = clampedX
          params.y = params.y.coerceIn(minY, maxY)
          lastExpandedX = params.x
          lastExpandedY = params.y
          if (root.isAttachedToWindow) {
            runCatching { windowManager.updateViewLayout(root, params) }
          }
          true
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          val (_, screenH) = currentScreenSizePx()
          val frac = (params.height.toFloat() / screenH.coerceAtLeast(1).toFloat()).coerceIn(0.38f, 0.90f)
          uiPrefs.edit().putFloat(PREF_POPUP_HEIGHT_FRACTION, frac).apply()
          true
        }
        else -> false
      }
    }

    // 4. Compact dock pill: tap restores full window size, vertical slide repositions along edge, inward pull pops out.
    var pillDownRawX = 0f
    var pillDownRawY = 0f
    var pillStartX = 0
    var pillStartY = 0
    var pillDragging = false
    var pillVelocity: VelocityTracker? = null

    dockPillView?.setOnTouchListener { _, event ->
      if (dockEdge == DockEdge.NONE) return@setOnTouchListener false
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          boundsAnimator?.cancel()
          boundsAnimator = null
          pillVelocity?.recycle()
          pillVelocity = VelocityTracker.obtain().apply { addMovement(event) }
          pillDownRawX = event.rawX
          pillDownRawY = event.rawY
          pillStartX = params.x
          pillStartY = params.y
          pillDragging = false
          true
        }
        MotionEvent.ACTION_MOVE -> {
          pillVelocity?.addMovement(event)
          val dx = event.rawX - pillDownRawX
          val dy = event.rawY - pillDownRawY
          if (!pillDragging && hypot(dx.toDouble(), dy.toDouble()) > touchSlop) {
            pillDragging = true
          }
          if (pillDragging) {
            val (screenW, screenH) = currentScreenSizePx()
            val (topInset, bottomInset) = currentVerticalInsetsPx()
            val marginY = dp(12)
            val minY = topInset.coerceAtLeast(marginY)
            val maxY = (screenH - params.height - bottomInset.coerceAtLeast(marginY)).coerceAtLeast(minY)
            params.y = (pillStartY + dy).roundToInt().coerceIn(minY, maxY)
            val pullOffset = if (dockEdge == DockEdge.LEFT) dx.coerceIn(0f, dpF(56f)) else dx.coerceIn(-dpF(56f), 0f)
            val baseX = if (dockEdge == DockEdge.LEFT) 0 else (screenW - params.width).coerceAtLeast(0)
            params.x = (baseX + pullOffset).roundToInt()
            if (root.isAttachedToWindow) {
              runCatching { windowManager.updateViewLayout(root, params) }
            }
          }
          true
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          val vt = pillVelocity
          pillVelocity = null
          var vx = 0f
          if (vt != null) {
            vt.addMovement(event)
            vt.computeCurrentVelocity(1000)
            vx = vt.xVelocity
            vt.recycle()
          }
          val dx = event.rawX - pillDownRawX
          val inwardPx = if (dockEdge == DockEdge.LEFT) dx else -dx
          val inwardVel = if (dockEdge == DockEdge.LEFT) vx else -vx
          val pullThreshold = dpF(34f)
          val velThreshold = 450f * density
          if (!pillDragging || inwardPx >= pullThreshold || inwardVel >= velThreshold) {
            popOutFromDock()
          } else {
            val (screenW, _) = currentScreenSizePx()
            val restX = if (dockEdge == DockEdge.LEFT) 0 else (screenW - params.width).coerceAtLeast(0)
            animateWindowBounds(
              targetX = restX,
              targetY = params.y,
              targetW = params.width,
              targetH = params.height,
              useSpring = false,
            )
          }
          pillDragging = false
          true
        }
        else -> false
      }
    }
  }

  private fun settleAfterExpandedDrag(velocityX: Float) {
    val params = layoutParams ?: return
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
    val margin = dp(12)

    val decision = FloatingWindowGeometry.decideReleaseTarget(
      currentX = params.x,
      currentY = params.y,
      velocityX = velocityX,
      wasDocked = DockEdge.NONE,
      winWidth = params.width,
      winHeight = params.height,
      screenWidth = screenW,
      screenHeight = screenH,
      peekWidthPx = peekW,
      marginPx = margin,
      topInsetPx = topInset.coerceAtLeast(margin),
      bottomInsetPx = bottomInset.coerceAtLeast(margin),
      density = density,
    )

    if (decision.dockEdge != DockEdge.NONE) {
      shrinkToCompactDock(decision.dockEdge, anchorCenterY = params.y + params.height / 2)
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

  private fun shrinkToCompactDock(edge: DockEdge, anchorCenterY: Int) {
    val params = layoutParams ?: return
    setImeFocused(false)
    edgeGestureDetector.reset()
    touchBoundsFilter.reset()
    expandedWidth = params.width
    expandedHeight = params.height
    lastExpandedX = params.x
    lastExpandedY = params.y

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val dockBounds = FloatingWindowGeometry.computeCompactDockBounds(
      edge = edge,
      anchorCenterY = anchorCenterY,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      density = density,
    )

    dockEdge = edge
    topBar?.visibility = View.GONE
    bottomBar?.visibility = View.GONE
    statusOverlay?.visibility = View.GONE
    dockArrowView?.text = if (edge == DockEdge.LEFT) "›" else "‹"
    applyOuterShape(dockedEdge = edge)

    val pill = dockPillView
    pill?.alpha = 0f
    pill?.visibility = View.VISIBLE

    animateWindowBounds(
      targetX = dockBounds.x,
      targetY = dockBounds.y,
      targetW = dockBounds.width,
      targetH = dockBounds.height,
      useSpring = false,
      onProgress = { f -> pill?.alpha = f },
      onEnd = { pill?.alpha = 1f },
    )
  }

  private fun popOutFromDock() {
    val params = layoutParams ?: return
    val prevEdge = dockEdge
    if (prevEdge == DockEdge.NONE) return

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = dp(CHROME_HEIGHT_DP)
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

    val restored = FloatingWindowGeometry.computeRestoredBoundsFromDock(
      edge = prevEdge,
      pillCenterY = params.y + params.height / 2,
      expandedWidth = expandedWidth,
      expandedHeight = expandedHeight,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = dp(16),
    )

    dockEdge = DockEdge.NONE
    dockPillView?.visibility = View.GONE
    topBar?.visibility = View.VISIBLE
    bottomBar?.visibility = View.VISIBLE
    applyOuterShape(dockedEdge = DockEdge.NONE)
    refreshStatusOverlay()

    lastExpandedX = restored.x
    lastExpandedY = restored.y
    animateWindowBounds(
      targetX = restored.x,
      targetY = restored.y,
      targetW = restored.width,
      targetH = restored.height,
      useSpring = true,
    )
  }

  private fun applyExpandedSizeForCurrentScreen() {
    val root = rootView ?: return
    val params = layoutParams ?: return
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val chromePx = dp(CHROME_HEIGHT_DP)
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
      val dockBounds = FloatingWindowGeometry.computeCompactDockBounds(
        edge = dockEdge,
        anchorCenterY = params.y + params.height / 2,
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        topInsetPx = topInset,
        bottomInsetPx = bottomInset,
        density = density,
      )
      params.x = dockBounds.x
      params.y = dockBounds.y
      params.width = dockBounds.width
      params.height = dockBounds.height
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
      return
    }

    boundsAnimator?.cancel()
    boundsAnimator = null
    val margin = dp(12)
    val centerX = params.x + params.width / 2
    val centerY = params.y + params.height / 2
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
    params.width = expandedWidth
    params.height = expandedHeight
    params.x = clampedX
    params.y = clampedY.coerceIn(minY, maxY)
    lastExpandedX = params.x
    lastExpandedY = params.y
    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
  }

  private fun animateWindowBounds(
    targetX: Int,
    targetY: Int,
    targetW: Int,
    targetH: Int,
    useSpring: Boolean,
    onProgress: ((Float) -> Unit)? = null,
    onEnd: (() -> Unit)? = null,
  ) {
    val root = rootView ?: return
    val params = layoutParams ?: return
    boundsAnimator?.cancel()

    val startX = params.x
    val startY = params.y
    val startW = params.width
    val startH = params.height
    if (startX == targetX && startY == targetY && startW == targetW && startH == targetH) {
      onEnd?.invoke()
      return
    }

    boundsAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
      duration = if (useSpring) 260L else 220L
      interpolator = if (useSpring) {
        OvershootInterpolator(0.55f)
      } else {
        DecelerateInterpolator(2.1f)
      }
      addUpdateListener { anim ->
        val f = anim.animatedValue as Float
        params.x = (startX + (targetX - startX) * f).roundToInt()
        params.y = (startY + (targetY - startY) * f).roundToInt()
        params.width = (startW + (targetW - startW) * f).roundToInt().coerceAtLeast(1)
        params.height = (startH + (targetH - startH) * f).roundToInt().coerceAtLeast(1)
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
      params.flags = (params.flags or WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE) and
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH.inv()
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
    }
    refreshToolbarVisuals()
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

  private fun applyOuterShape(dockedEdge: DockEdge) {
    val root = rootView ?: return
    val r = dpF(OUTER_CORNER_DP)
    val pillR = dpF(16f)
    val radii = when (dockedEdge) {
      DockEdge.LEFT -> floatArrayOf(0f, 0f, pillR, pillR, pillR, pillR, 0f, 0f)
      DockEdge.RIGHT -> floatArrayOf(pillR, pillR, 0f, 0f, 0f, 0f, pillR, pillR)
      DockEdge.NONE -> floatArrayOf(r, r, r, r, r, r, r, r)
    }
    outerBgDrawable?.cornerRadii = radii
    root.outlineProvider = object : ViewOutlineProvider() {
      override fun getOutline(view: View, outline: Outline) {
        if (view.width <= 0 || view.height <= 0) return
        when (dockedEdge) {
          DockEdge.LEFT -> outline.setRoundRect(-pillR.roundToInt(), 0, view.width, view.height, pillR)
          DockEdge.RIGHT -> outline.setRoundRect(0, 0, view.width + pillR.roundToInt(), view.height, pillR)
          DockEdge.NONE -> outline.setRoundRect(0, 0, view.width, view.height, r)
        }
      }
    }
    root.invalidateOutline()
  }

  private fun refreshToolbarVisuals() {
    styleToggleIconButton(keepUnlockedBtn, keepUnlockedActive, Color.rgb(0x22, 0xC5, 0x5E))
    styleToggleIconButton(dimScreenBtn, dimScreenActive, Color.rgb(0xF5, 0x9E, 0x0B))
    styleToggleIconButton(keyboardBtn, imeFocused, Color.rgb(0x38, 0xBD, 0xF8))
  }

  private fun styleToggleIconButton(btn: ImageButton?, active: Boolean, activeColor: Int) {
    val b = btn ?: return
    val bg = b.background as? GradientDrawable ?: return
    if (active) {
      bg.setColor(Color.argb(66, Color.red(activeColor), Color.green(activeColor), Color.blue(activeColor)))
      b.setColorFilter(activeColor)
    } else {
      bg.setColor(Color.TRANSPARENT)
      b.clearColorFilter()
    }
  }

  private fun refreshStatusOverlay() {
    val dotBg = statusDotView?.background as? GradientDrawable
    val dotColor = when {
      connectionIsActive -> Color.rgb(0x22, 0xC5, 0x5E)
      connectionCanReconnect -> Color.rgb(0xEF, 0x44, 0x44)
      else -> Color.rgb(0xF5, 0x9E, 0x0B)
    }
    dotBg?.setColor(dotColor)
    (dockDotView?.background as? GradientDrawable)?.setColor(dotColor)

    val overlay = statusOverlay ?: return
    if (dockEdge != DockEdge.NONE || !connectionStatusVisible) {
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

  private fun createBarIconButton(
    icon: Drawable,
    desc: String,
    onClick: () -> Unit,
  ): ImageButton {
    return ImageButton(appContext).apply {
      background = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(Color.TRANSPARENT)
      }
      setImageDrawable(icon)
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      setPadding(dp(5), dp(5), dp(5), dp(5))
      contentDescription = desc
      setOnClickListener { onClick() }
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

  private fun createKeepUnlockedDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    canvas.drawRoundRect(
      RectF(s * 0.22f, s * 0.44f, s * 0.78f, s * 0.84f),
      s * 0.10f,
      s * 0.10f,
      p,
    )
    val shackle = Path().apply {
      moveTo(s * 0.34f, s * 0.44f)
      lineTo(s * 0.34f, s * 0.29f)
      arcTo(RectF(s * 0.34f, s * 0.15f, s * 0.68f, s * 0.43f), 180f, 150f, false)
    }
    canvas.drawPath(shackle, p)
  }

  private fun createDimBrightnessDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    val arc = Path().apply {
      addArc(RectF(s * 0.28f, s * 0.22f, s * 0.78f, s * 0.78f), 45f, 235f)
    }
    canvas.drawPath(arc, p)
    canvas.drawCircle(s * 0.48f, s * 0.50f, s * 0.18f, p)
  }

  private fun createKeyboardDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    canvas.drawRoundRect(RectF(s * 0.12f, s * 0.24f, s * 0.88f, s * 0.76f), s * 0.09f, s * 0.09f, p)
    canvas.drawLine(s * 0.25f, s * 0.42f, s * 0.40f, s * 0.42f, p)
    canvas.drawLine(s * 0.52f, s * 0.42f, s * 0.75f, s * 0.42f, p)
    canvas.drawLine(s * 0.30f, s * 0.60f, s * 0.70f, s * 0.60f, p)
  }

  private fun createSpeakerDrawable(muted: Boolean): Drawable = drawIcon { canvas, s ->
    val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      color = Color.rgb(236, 240, 246)
      style = Paint.Style.FILL
    }
    val cone = Path().apply {
      moveTo(s * 0.16f, s * 0.40f)
      lineTo(s * 0.32f, s * 0.40f)
      lineTo(s * 0.52f, s * 0.22f)
      lineTo(s * 0.52f, s * 0.78f)
      lineTo(s * 0.32f, s * 0.60f)
      lineTo(s * 0.16f, s * 0.60f)
      close()
    }
    canvas.drawPath(cone, fill)
    val wave = strokePaint(s * 0.085f)
    if (muted) {
      canvas.drawLine(s * 0.63f, s * 0.38f, s * 0.85f, s * 0.62f, wave)
      canvas.drawLine(s * 0.85f, s * 0.38f, s * 0.63f, s * 0.62f, wave)
    } else {
      canvas.drawArc(RectF(s * 0.46f, s * 0.35f, s * 0.71f, s * 0.65f), -48f, 96f, false, wave)
      canvas.drawArc(RectF(s * 0.46f, s * 0.23f, s * 0.84f, s * 0.77f), -50f, 100f, false, wave)
    }
  }

  private fun createFullscreenDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.09f)
    // Top-left & bottom-right expand corners
    canvas.drawLine(s * 0.18f, s * 0.18f, s * 0.40f, s * 0.18f, p)
    canvas.drawLine(s * 0.18f, s * 0.18f, s * 0.18f, s * 0.40f, p)
    canvas.drawLine(s * 0.82f, s * 0.82f, s * 0.60f, s * 0.82f, p)
    canvas.drawLine(s * 0.82f, s * 0.82f, s * 0.82f, s * 0.60f, p)
    canvas.drawLine(s * 0.18f, s * 0.18f, s * 0.42f, s * 0.42f, p)
    canvas.drawLine(s * 0.82f, s * 0.82f, s * 0.58f, s * 0.58f, p)
  }

  private fun createCloseDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.10f)
    val pad = s * 0.25f
    canvas.drawLine(pad, pad, s - pad, s - pad, p)
    canvas.drawLine(s - pad, pad, pad, s - pad, p)
  }

  private fun createNavBackDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    val path = Path().apply {
      moveTo(s * 0.66f, s * 0.22f)
      lineTo(s * 0.28f, s * 0.50f)
      lineTo(s * 0.66f, s * 0.78f)
      close()
    }
    canvas.drawPath(path, p)
  }

  private fun createNavHomeDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    canvas.drawCircle(s * 0.50f, s * 0.50f, s * 0.26f, p)
  }

  private fun createNavRecentsDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    canvas.drawRoundRect(
      RectF(s * 0.25f, s * 0.25f, s * 0.75f, s * 0.75f),
      s * 0.08f,
      s * 0.08f,
      p,
    )
  }

  private fun createNavNotificationsDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f)
    canvas.drawLine(s * 0.20f, s * 0.28f, s * 0.80f, s * 0.28f, p)
    canvas.drawLine(s * 0.28f, s * 0.50f, s * 0.72f, s * 0.50f, p)
    canvas.drawLine(s * 0.38f, s * 0.72f, s * 0.62f, s * 0.72f, p)
  }

  private fun createResizeGripDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.085f, color = Color.argb(180, 190, 198, 212))
    canvas.drawLine(s * 0.34f, s * 0.78f, s * 0.78f, s * 0.34f, p)
    canvas.drawLine(s * 0.56f, s * 0.78f, s * 0.78f, s * 0.56f, p)
  }

  private fun strokePaint(width: Float, color: Int = Color.rgb(236, 240, 246)): Paint =
    Paint(Paint.ANTI_ALIAS_FLAG).apply {
      this.color = color
      style = Paint.Style.STROKE
      strokeWidth = width
      strokeCap = Paint.Cap.ROUND
      strokeJoin = Paint.Join.ROUND
    }

  private fun drawIcon(block: (Canvas, Float) -> Unit): Drawable {
    val px = dp(20).coerceAtLeast(32)
    val bmp: Bitmap = createBitmap(px, px)
    val canvas = Canvas(bmp)
    block(canvas, px.toFloat())
    return BitmapDrawable(appContext.resources, bmp)
  }

  companion object {
    private const val TOP_BAR_DP = 34
    private const val BOTTOM_BAR_DP = 34
    private const val CHROME_HEIGHT_DP = TOP_BAR_DP + BOTTOM_BAR_DP
    private const val OUTER_CORNER_DP = 18f
    private const val PREF_POPUP_HEIGHT_FRACTION = "android_popup_height_fraction"
    private const val DEFAULT_HEIGHT_FRACTION = 0.74f
    private const val RESIZE_GRIP_TAG = "popup_resize_grip"
    private const val FULLSCREEN_HANDOFF_HIDE_DELAY_MS = 16L
    private const val TRANSITION_COVER_FADE_MS = 45L
    private const val TRANSITION_COVER_TIMEOUT_MS = 800L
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
