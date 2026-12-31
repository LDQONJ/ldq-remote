package com.ldq.rdp.ui.session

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
import android.provider.Settings
import android.text.TextUtils
import android.util.DisplayMetrics
import android.util.TypedValue
import android.view.GestureDetector
import android.view.Gravity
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
import android.widget.FrameLayout
import android.widget.ImageButton
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.graphics.createBitmap
import com.ldq.rdp.rdp.FloatingOverlayHandle
import com.ldq.rdp.rdp.FloatingWindowGeometry
import com.ldq.rdp.rdp.FloatingWindowGeometry.DockEdge
import com.ldq.rdp.rdp.RdpEngine
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Draggable, double-tap-resizable, edge-dockable Picture-in-Picture style floating overlay
 * window displaying the live remote stream over the Android desktop and other apps.
 *
 * Interactions:
 * - Single tap (floating): temporarily show Close / Mute / Fullscreen buttons & host title (3s).
 * - Single tap (edge-docked): smoothly spring pop-out back onto screen.
 * - Double tap: toggle between compact and expanded floating sizes.
 * - Drag to left/right edge: snap-hide most of the window off-screen leaving a pullable peek tab;
 *   drag vertically along the edge or pull inward toward center to reveal full floating view.
 */
class FloatingSessionOverlay(
  private val context: Context,
  private val onCloseSession: () -> Unit,
  private val onToggleMute: () -> Unit,
  private val onReturnFullscreen: () -> Unit,
  private val onReconnect: () -> Unit = {},
  private val onFocusChanged: (Boolean) -> Unit = {},
) : FloatingOverlayHandle {
  private val appContext = context.applicationContext
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private val density = appContext.resources.displayMetrics.density

  private var rootView: FrameLayout? = null
  private var outerBgDrawable: GradientDrawable? = null
  private var layoutParams: WindowManager.LayoutParams? = null
  private var textureView: TextureView? = null
  private var transitionCoverView: ImageView? = null
  private var controlsOverlay: FrameLayout? = null
  private var edgeHandleView: ImageView? = null
  private var statusOverlay: LinearLayout? = null
  private var statusOverlayText: TextView? = null
  private var statusReconnectBtn: TextView? = null
  private var muteButton: ImageButton? = null
  private var hostLabelView: TextView? = null
  private var positionAnimator: ValueAnimator? = null
  private var undockedWidth: Int = 0
  private var undockedHeight: Int = 0
  private var undockedCenterY: Int = 0
  private var isTabCollapsed: Boolean = false
  private var connectionStatusVisible: Boolean = false
  private var connectionStatusText: String = ""
  private var connectionCanReconnect: Boolean = false
  private var connectionConnecting: Boolean = false

  private var boundEngine: RdpEngine? = null
  private var boundSurface: Surface? = null
  private var pendingTransitionCover: Bitmap? = null
  @Volatile private var awaitingFirstLiveFrame: Boolean = false
  @Volatile private var hasRenderedLiveFrame: Boolean = false
  private var coverRetryCount: Int = 0
  private var remoteWidth: Int = 1920
  private var remoteHeight: Int = 1080
  private var isLargeSize: Boolean = false
  private var controlsVisible: Boolean = false
  private var isMuted: Boolean = false
  private var isMuteLocked: Boolean = false
  private var isWindowFocused: Boolean = true
  private var dockEdge: DockEdge = DockEdge.NONE

  override var isShowing: Boolean = false
    private set

  private val autoHideRunnable = Runnable {
    setControlsVisible(false)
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
      // Keep the static transition cover visible instead of revealing a pure black TextureView
      // while waiting for the first live decoded frame; request recovery keyframes periodically.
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
    val p = layoutParams ?: return null
    if (!isShowing) return null
    return FloatingWindowGeometry.WindowBounds(x = p.x, y = p.y, width = p.width, height = p.height)
  }

  override fun currentUndockedWindowBounds(): FloatingWindowGeometry.WindowBounds? {
    if (dockEdge != DockEdge.NONE || isTabCollapsed) return null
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
    this.isMuted = muted
    this.isMuteLocked = muteLocked

    if (isShowing && rootView != null) {
      mainHandler.removeCallbacks(handoffHideRunnable)
      setOverlayLayerAlpha(alpha = 1f, touchable = true)
      boundEngine = engine
      hostLabelView?.text = hostTitle
      updateMuteLocked(muteLocked)
      updateMuted(muted)
      attachSurfaceIfReady()
      return
    }

    boundEngine = engine
    hasRenderedLiveFrame = false
    coverRetryCount = 0
    val validSnapshot = initialSnapshot?.takeIf { !it.isRecycled }
    pendingTransitionCover = validSnapshot
    awaitingFirstLiveFrame = validSnapshot != null
    dockEdge = DockEdge.NONE
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val (winW, winH) = FloatingWindowGeometry.computeWindowSize(
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      density = density,
      remoteWidth = this.remoteWidth,
      remoteHeight = this.remoteHeight,
      large = isLargeSize,
    )
    val margin = dp(12)
    val fallbackDefaultX = (screenW - winW - margin).coerceAtLeast(margin)
    val fallbackDefaultY = dp(48).coerceIn(
      topInset.coerceAtLeast(margin),
      (screenH - winH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(topInset.coerceAtLeast(margin)),
    )
    val (defaultX, defaultY) = FloatingWindowGeometry.computePreferredAnchorPosition(
      preferredBounds = preferredBounds,
      fallbackDefaultX = fallbackDefaultX,
      fallbackDefaultY = fallbackDefaultY,
      winWidth = winW,
      winHeight = winH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = margin,
    )
    val (initialX, initialY) = FloatingWindowGeometry.computeStaggeredFloatingPosition(
      defaultX = defaultX,
      defaultY = defaultY,
      winWidth = winW,
      winHeight = winH,
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      topInsetPx = topInset,
      bottomInsetPx = bottomInset,
      marginPx = margin,
      density = density,
      occupiedBounds = occupiedBounds,
    )

    val params = WindowManager.LayoutParams(
      winW,
      winH,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_WATCH_OUTSIDE_TOUCH or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.TRANSLUCENT,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = initialX
      y = initialY
      windowAnimations = 0
    }

    val container = buildOverlayViews(hostTitle)
    wireGestures(container, params)

    rootView = container
    layoutParams = params
    params.alpha = 1f
    windowManager.addView(container, params)
    isShowing = true
    setControlsVisible(false)
    refreshFocusBorder()
    updateMuteLocked(muteLocked)
    updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
    scheduleCoverTimeout()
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

  /**
   * Disables touch immediately and schedules SurfaceFlinger-level alpha=0 hiding on the next
   * frame so the floating window disappears synchronously as [RemoteSessionActivity] comes forward
   * without running a stalling HWUI root-view alpha animation.
   */
  override fun prepareForFullscreenLaunch() {
    if (!isShowing) return
    mainHandler.removeCallbacks(autoHideRunnable)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    positionAnimator?.cancel()
    positionAnimator = null
    setControlsVisible(false)
    setOverlayLayerAlpha(alpha = 1f, touchable = false)
    mainHandler.postDelayed(handoffHideRunnable, FULLSCREEN_HANDOFF_HIDE_DELAY_MS)
  }

  /**
   * Immediately hides the floating overlay via SurfaceFlinger layer alpha while keeping the
   * TextureView Surface alive until [RemoteSessionActivity] binds its SurfaceView.
   */
  override fun hideImmediatelyForFullscreenHandoff() {
    if (!isShowing) return
    mainHandler.removeCallbacks(autoHideRunnable)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    positionAnimator?.cancel()
    positionAnimator = null
    setControlsVisible(false)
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

  override fun setVisualFocus(focused: Boolean) {
    if (isWindowFocused == focused) return
    isWindowFocused = focused
    refreshFocusBorder()
  }

  private fun refreshFocusBorder() {
    if (isTabCollapsed) return
    val strokeW = dp(1)
    val color = if (controlsVisible || dockEdge != DockEdge.NONE) {
      Color.argb(77, 255, 255, 255)
    } else {
      Color.argb(46, 255, 255, 255)
    }
    outerBgDrawable?.setStroke(strokeW, color)
  }

  private fun applyCardOrTabShape(tabEdge: DockEdge?) {
    val root = rootView ?: return
    val bg = outerBgDrawable ?: return
    if (tabEdge == null || tabEdge == DockEdge.NONE) {
      val r = dpF(10f)
      bg.cornerRadius = r
      bg.setColor(Color.rgb(10, 10, 12))
      bg.setStroke(dp(1), if (controlsVisible) Color.argb(77, 255, 255, 255) else Color.argb(46, 255, 255, 255))
      root.outlineProvider = object : ViewOutlineProvider() {
        override fun getOutline(view: View, outline: Outline) {
          if (view.width > 0 && view.height > 0) {
            outline.setRoundRect(0, 0, view.width, view.height, r)
          }
        }
      }
      root.invalidateOutline()
      return
    }
    val r = dpF(12f)
    bg.cornerRadii = if (tabEdge == DockEdge.LEFT) {
      floatArrayOf(0f, 0f, r, r, r, r, 0f, 0f)
    } else {
      floatArrayOf(r, r, 0f, 0f, 0f, 0f, r, r)
    }
    bg.setColor(Color.argb(224, 16, 16, 20))
    bg.setStroke(dp(1), Color.argb(72, 255, 255, 255))
    root.outlineProvider = ViewOutlineProvider.BACKGROUND
    root.invalidateOutline()
  }

  override fun updateMuteLocked(locked: Boolean) {
    isMuteLocked = locked
    muteButton?.alpha = if (locked) 0.45f else 1f
    muteButton?.contentDescription = if (locked) "RDP 模式强制播放" else "静音"
  }

  override fun updateMuted(muted: Boolean) {
    isMuted = muted
    muteButton?.setImageDrawable(createSpeakerDrawable(muted))
    if (controlsVisible) {
      scheduleAutoHide()
    }
  }

  override fun updateHostLabel(title: String) {
    hostLabelView?.text = title
  }

  override fun updateRemoteAspect(width: Int, height: Int) {
    if (width <= 0 || height <= 0) return
    remoteWidth = width
    remoteHeight = height
    if (!isShowing) return
    mainHandler.post { applyCurrentSizeAndClamp() }
  }

  override fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean) {
    val msg = statusText?.trim().orEmpty()
    val visible = connecting || canReconnect || msg.isNotEmpty()
    connectionConnecting = connecting
    connectionStatusText = msg
    connectionCanReconnect = canReconnect
    connectionStatusVisible = visible
    mainHandler.post {
      if (visible && (canReconnect || msg.isNotEmpty()) && dockEdge != DockEdge.NONE) {
        revealIfDocked()
      }
      refreshStatusOverlay()
    }
  }

  private fun refreshStatusOverlay() {
    val overlay = statusOverlay ?: return
    if (!connectionStatusVisible || isTabCollapsed) {
      overlay.visibility = View.GONE
      return
    }
    statusOverlayText?.text = connectionStatusText.ifBlank {
      if (connectionConnecting) "正在连接…" else "连接已中断"
    }
    statusReconnectBtn?.visibility = if (connectionCanReconnect) View.VISIBLE else View.GONE
    overlay.visibility = View.VISIBLE
  }

  override fun updateAndroidHostToggles(keepUnlocked: Boolean, dimScreen: Boolean) = Unit

  override fun revealIfDocked() {
    if (dockEdge != DockEdge.NONE) {
      popOutFromDock()
    }
  }

  override fun dismiss() {
    mainHandler.removeCallbacks(autoHideRunnable)
    mainHandler.removeCallbacks(coverTimeoutRunnable)
    mainHandler.removeCallbacks(handoffHideRunnable)
    positionAnimator?.cancel()
    positionAnimator = null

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
    layoutParams = null
    textureView = null
    controlsOverlay = null
    edgeHandleView = null
    statusOverlay = null
    statusOverlayText = null
    statusReconnectBtn = null
    muteButton = null
    hostLabelView = null
    isShowing = false
    controlsVisible = false
    dockEdge = DockEdge.NONE
    isTabCollapsed = false
    connectionStatusVisible = false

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

  private fun buildOverlayViews(hostTitle: String): FrameLayout {
    val cornerRadiusPx = dpF(10f)
    val roundedOutlineProvider = object : ViewOutlineProvider() {
      override fun getOutline(view: View, outline: Outline) {
        if (view.width > 0 && view.height > 0) {
          outline.setRoundRect(0, 0, view.width, view.height, cornerRadiusPx)
        }
      }
    }

    val outer = object : FrameLayout(appContext) {
      override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
        when (ev.actionMasked) {
          MotionEvent.ACTION_DOWN -> {
            setVisualFocus(true)
            onFocusChanged(true)
          }
          MotionEvent.ACTION_OUTSIDE -> {
            setVisualFocus(false)
            onFocusChanged(false)
            if (controlsVisible) {
              setControlsVisible(false)
            }
            return false
          }
        }
        return super.dispatchTouchEvent(ev)
      }

      override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        post { applyCurrentSizeAndClamp() }
      }
    }.apply {
      val bg = GradientDrawable().apply {
        setColor(Color.rgb(10, 10, 12))
        cornerRadius = cornerRadiusPx
        setStroke(dp(1), Color.argb(46, 255, 255, 255))
      }
      outerBgDrawable = bg
      background = bg
      outlineProvider = roundedOutlineProvider
      clipToOutline = true
      elevation = dpF(10f)
    }

    val tv = TextureView(appContext).apply {
      outlineProvider = roundedOutlineProvider
      clipToOutline = true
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
    outer.addView(
      tv,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    val initialCover = pendingTransitionCover?.takeIf { !it.isRecycled }
    val coverView = ImageView(appContext).apply {
      outlineProvider = roundedOutlineProvider
      clipToOutline = true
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
    outer.addView(
      coverView,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    val scrim = FrameLayout(appContext).apply {
      setBackgroundColor(Color.argb(92, 0, 0, 0))
      visibility = View.GONE
    }
    controlsOverlay = scrim

    val btnSize = dp(38)
    val btnMargin = dp(8)

    val closeBtn = createOverlayIconButton(createCloseDrawable(), "关闭小窗并断开") {
      onCloseSession()
    }
    scrim.addView(
      closeBtn,
      FrameLayout.LayoutParams(btnSize, btnSize, Gravity.TOP or Gravity.START).apply {
        setMargins(btnMargin, btnMargin, 0, 0)
      },
    )

    val rightRow = LinearLayout(appContext).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
    }

    val muteBtn = createOverlayIconButton(createSpeakerDrawable(isMuted), "静音") {
      onToggleMute()
      scheduleAutoHide()
    }
    muteButton = muteBtn
    rightRow.addView(muteBtn, LinearLayout.LayoutParams(btnSize, btnSize))

    val fsBtn = createOverlayIconButton(createFullscreenDrawable(), "回到全屏") {
      onReturnFullscreen()
    }
    rightRow.addView(
      fsBtn,
      LinearLayout.LayoutParams(btnSize, btnSize).apply {
        marginStart = dp(6)
      },
    )

    scrim.addView(
      rightRow,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.WRAP_CONTENT,
        FrameLayout.LayoutParams.WRAP_CONTENT,
        Gravity.TOP or Gravity.END,
      ).apply {
        setMargins(0, btnMargin, btnMargin, 0)
      },
    )

    val hostTv = TextView(appContext).apply {
      text = hostTitle
      setTextColor(Color.rgb(250, 250, 250))
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
      typeface = Typeface.DEFAULT_BOLD
      maxLines = 1
      ellipsize = TextUtils.TruncateAt.END
      setShadowLayer(4f, 0f, 1f, Color.argb(200, 0, 0, 0))
    }
    hostLabelView = hostTv
    scrim.addView(
      hostTv,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.WRAP_CONTENT,
        FrameLayout.LayoutParams.WRAP_CONTENT,
        Gravity.BOTTOM or Gravity.START,
      ).apply {
        setMargins(dp(10), 0, dp(10), dp(8))
      },
    )

    outer.addView(
      scrim,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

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
      setOnClickListener { onReconnect() }
      visibility = View.GONE
    }
    statusReconnectBtn = reconnectTv
    statusBox.addView(
      reconnectTv,
      LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply {
        topMargin = dp(8)
      },
    )
    outer.addView(
      statusBox,
      FrameLayout.LayoutParams(
        FrameLayout.LayoutParams.MATCH_PARENT,
        FrameLayout.LayoutParams.MATCH_PARENT,
      ),
    )

    // Uniform 28×84dp exposed dock tab (shown when docked or dragging past left/right edge).
    val edgeHandle = ImageView(appContext).apply {
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      visibility = View.GONE
    }
    edgeHandleView = edgeHandle
    outer.addView(
      edgeHandle,
      FrameLayout.LayoutParams(
        FloatingWindowGeometry.defaultPeekWidthPx(density),
        FloatingWindowGeometry.defaultPeekHeightPx(density),
        Gravity.START or Gravity.CENTER_VERTICAL,
      ),
    )

    return outer
  }

  private fun createOverlayIconButton(
    icon: Drawable,
    desc: String,
    onClick: () -> Unit,
  ): ImageButton {
    return ImageButton(appContext).apply {
      background = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(Color.argb(90, 10, 10, 12))
      }
      setImageDrawable(icon)
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      setPadding(dp(7), dp(7), dp(7), dp(7))
      contentDescription = desc
      setOnClickListener { onClick() }
    }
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

  @SuppressLint("ClickableViewAccessibility")
  private fun wireGestures(root: FrameLayout, params: WindowManager.LayoutParams) {
    val touchSlop = ViewConfiguration.get(appContext).scaledTouchSlop
    var downRawX = 0f
    var downRawY = 0f
    var startX = 0
    var startY = 0
    var dragging = false
    var velocityTracker: VelocityTracker? = null

    val gestureDetector = GestureDetector(
      appContext,
      object : GestureDetector.SimpleOnGestureListener() {
        override fun onDown(e: MotionEvent): Boolean = true

        override fun onSingleTapConfirmed(e: MotionEvent): Boolean {
          if (dockEdge != DockEdge.NONE) {
            popOutFromDock()
          } else {
            setControlsVisible(!controlsVisible)
          }
          return true
        }

        override fun onDoubleTap(e: MotionEvent): Boolean {
          if (dockEdge != DockEdge.NONE) {
            popOutFromDock()
            return true
          }
          isLargeSize = !isLargeSize
          applyCurrentSizeAndClamp()
          return true
        }
      },
    )

    root.setOnTouchListener { _, event ->
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          root.animate().cancel()
          root.alpha = 1f
          root.scaleX = 1f
          root.scaleY = 1f
          positionAnimator?.cancel()
          positionAnimator = null
          velocityTracker?.recycle()
          velocityTracker = VelocityTracker.obtain().apply { addMovement(event) }

          downRawX = event.rawX
          downRawY = event.rawY
          startX = params.x
          startY = params.y
          dragging = false
          gestureDetector.onTouchEvent(event)
          true
        }
        MotionEvent.ACTION_MOVE -> {
          velocityTracker?.addMovement(event)
          val dx = event.rawX - downRawX
          val dy = event.rawY - downRawY
          if (!dragging && hypot(dx.toDouble(), dy.toDouble()) > touchSlop) {
            dragging = true
            if (controlsVisible) {
              setControlsVisible(false)
            }
          }
          if (dragging) {
            val (screenW, screenH) = currentScreenSizePx()
            val (topInset, bottomInset) = currentVerticalInsetsPx()
            val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
            val margin = dp(12)
            val (nx, ny) = FloatingWindowGeometry.clampDragPosition(
              x = (startX + dx).roundToInt(),
              y = (startY + dy).roundToInt(),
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
            updateDragEdgeHint(nx, params.width, screenW)
            true
          } else {
            gestureDetector.onTouchEvent(event)
          }
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          val vt = velocityTracker
          velocityTracker = null
          var vx = 0f
          if (vt != null) {
            vt.addMovement(event)
            vt.computeCurrentVelocity(1000)
            vx = vt.xVelocity
            vt.recycle()
          }
          val wasDragging = dragging
          dragging = false
          if (wasDragging) {
            settleAfterDrag(vx)
            true
          } else {
            gestureDetector.onTouchEvent(event)
          }
        }
        else -> gestureDetector.onTouchEvent(event)
      }
    }
  }

  private fun updateDragEdgeHint(curX: Int, winW: Int, screenW: Int) {
    val threshold = (winW * 0.24f).roundToInt()
    when {
      curX <= -threshold -> updateEdgeHandleVisual(DockEdge.LEFT, previewAlpha = 0.78f)
      curX + winW >= screenW + threshold -> updateEdgeHandleVisual(DockEdge.RIGHT, previewAlpha = 0.78f)
      dockEdge != DockEdge.NONE -> updateEdgeHandleVisual(dockEdge, previewAlpha = 0.45f)
      else -> updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
    }
  }

  private fun settleAfterDrag(velocityX: Float) {
    val params = layoutParams ?: return
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
    val margin = dp(12)

    val prevDock = dockEdge
    val decision = FloatingWindowGeometry.decideReleaseTarget(
      currentX = params.x,
      currentY = params.y,
      velocityX = velocityX,
      wasDocked = prevDock,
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

    dockEdge = decision.dockEdge
    if (decision.dockEdge != DockEdge.NONE) {
      if (prevDock == DockEdge.NONE) {
        undockedWidth = params.width
        undockedHeight = params.height
      }
      val midY = params.y + params.height / 2
      undockedCenterY = midY
      val (dockW, dockH) = FloatingWindowGeometry.computeDockedWindowSize(
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        density = density,
        curWidth = undockedWidth,
        curHeight = undockedHeight,
        peekWidthPx = peekW,
      )
      val targetX = FloatingWindowGeometry.dockedX(decision.dockEdge, dockW, screenW, peekW)
      val minY = topInset.coerceAtLeast(margin)
      val maxY = (screenH - dockH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
      val targetY = (midY - dockH / 2).coerceIn(minY, maxY)
      isTabCollapsed = false
      controlsOverlay?.visibility = View.GONE
      controlsVisible = false
      refreshFocusBorder()
      updateEdgeHandleVisual(decision.dockEdge, previewAlpha = 1f)
      animateWindowBounds(
        targetX = targetX,
        targetY = targetY,
        targetW = dockW,
        targetH = dockH,
        useSpringPop = false,
      )
      return
    }
    val poppingOut = prevDock != DockEdge.NONE
    updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
    if (poppingOut) {
      val (rw, rh) = if (undockedWidth > 0 && undockedHeight > 0) {
        undockedWidth to undockedHeight
      } else {
        FloatingWindowGeometry.computeWindowSize(screenW, screenH, density, remoteWidth, remoteHeight, isLargeSize)
      }
      val midY = params.y + params.height / 2
      val minX = margin
      val maxX = (screenW - rw - margin).coerceAtLeast(minX)
      val minY = topInset.coerceAtLeast(margin)
      val maxY = (screenH - rh - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
      animateWindowBounds(
        targetX = decision.targetX.coerceIn(minX, maxX),
        targetY = (midY - rh / 2).coerceIn(minY, maxY),
        targetW = rw,
        targetH = rh,
        useSpringPop = true,
      )
      return
    }
    animateWindowBounds(
      targetX = decision.targetX,
      targetY = decision.targetY,
      targetW = params.width,
      targetH = params.height,
      useSpringPop = false,
    )
  }

  private fun popOutFromDock() {
    val params = layoutParams ?: return
    val prevEdge = dockEdge
    if (prevEdge == DockEdge.NONE) return
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val margin = dp(12)
    val (targetW, targetH) = if (undockedWidth > 0 && undockedHeight > 0) {
      undockedWidth to undockedHeight
    } else {
      FloatingWindowGeometry.computeWindowSize(screenW, screenH, density, remoteWidth, remoteHeight, isLargeSize)
    }
    val midY = params.y + params.height / 2
    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - targetH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val targetY = (midY - targetH / 2).coerceIn(minY, maxY)
    val targetX = if (prevEdge == DockEdge.RIGHT) {
      (screenW - targetW - margin).coerceAtLeast(margin)
    } else {
      margin
    }
    isTabCollapsed = false
    dockEdge = DockEdge.NONE
    textureView?.visibility = View.VISIBLE
    applyCardOrTabShape(null)
    refreshStatusOverlay()
    updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
    animateWindowBounds(
      targetX = targetX,
      targetY = targetY,
      targetW = targetW,
      targetH = targetH,
      useSpringPop = true,
    )
  }

  private fun animateWindowBounds(
    targetX: Int,
    targetY: Int,
    targetW: Int,
    targetH: Int,
    useSpringPop: Boolean,
    onEnd: (() -> Unit)? = null,
  ) {
    val root = rootView ?: return
    val params = layoutParams ?: return
    positionAnimator?.cancel()

    val startX = params.x
    val startY = params.y
    val startW = params.width
    val startH = params.height
    if (startX == targetX && startY == targetY && startW == targetW && startH == targetH) {
      onEnd?.invoke()
      return
    }

    positionAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
      duration = if (useSpringPop) 300L else 260L
      interpolator = android.view.animation.LinearInterpolator()
      addUpdateListener { anim ->
        val t = (anim.animatedValue as Float).coerceIn(0f, 1f)
        val inv = 1f - t
        val cubicOut = 1f - inv * inv * inv
        val easeX = if (useSpringPop) {
          val s = 0.60f
          val u = t - 1f
          u * u * ((s + 1f) * u + s) + 1f
        } else {
          cubicOut
        }
        params.x = (startX + (targetX - startX) * easeX).roundToInt()
        params.y = (startY + (targetY - startY) * cubicOut).roundToInt()
        params.width = (startW + (targetW - startW) * cubicOut).roundToInt().coerceAtLeast(1)
        params.height = (startH + (targetH - startH) * cubicOut).roundToInt().coerceAtLeast(1)
        if (root.isAttachedToWindow) {
          runCatching { windowManager.updateViewLayout(root, params) }
        }
      }
      if (onEnd != null) {
        addListener(object : android.animation.AnimatorListenerAdapter() {
          private var canceled = false
          override fun onAnimationCancel(animation: android.animation.Animator) {
            canceled = true
          }
          override fun onAnimationEnd(animation: android.animation.Animator) {
            if (!canceled) onEnd()
          }
        })
      }
      start()
    }
  }

  private fun applyCurrentSizeAndClamp() {
    val root = rootView ?: return
    val params = layoutParams ?: return
    positionAnimator?.cancel()

    val oldCenterX = params.x + params.width / 2
    val oldCenterY = params.y + params.height / 2

    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val peekW = FloatingWindowGeometry.defaultPeekWidthPx(density)
    val margin = dp(12)

    val (newW, newH) = FloatingWindowGeometry.computeWindowSize(
      screenWidthPx = screenW,
      screenHeightPx = screenH,
      density = density,
      remoteWidth = remoteWidth,
      remoteHeight = remoteHeight,
      large = isLargeSize,
    )
    undockedWidth = newW
    undockedHeight = newH

    if (dockEdge != DockEdge.NONE) {
      val (dockW, dockH) = FloatingWindowGeometry.computeDockedWindowSize(
        screenWidthPx = screenW,
        screenHeightPx = screenH,
        density = density,
        curWidth = newW,
        curHeight = newH,
        peekWidthPx = peekW,
      )
      val minY = topInset.coerceAtLeast(margin)
      val maxY = (screenH - dockH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
      params.x = FloatingWindowGeometry.dockedX(dockEdge, dockW, screenW, peekW)
      params.y = (oldCenterY - dockH / 2).coerceIn(minY, maxY)
      params.width = dockW
      params.height = dockH
      if (root.isAttachedToWindow) {
        runCatching { windowManager.updateViewLayout(root, params) }
      }
      return
    }

    params.width = newW
    params.height = newH

    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - newH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val (clampedX, newClampedY) = FloatingWindowGeometry.clampPosition(
      x = oldCenterX - newW / 2,
      y = oldCenterY - newH / 2,
      winWidth = newW,
      winHeight = newH,
      screenWidth = screenW,
      screenHeight = screenH,
      marginPx = dp(8),
    )
    params.x = clampedX
    params.y = newClampedY.coerceIn(minY, maxY)

    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
  }

  private fun updateEdgeHandleVisual(edge: DockEdge, previewAlpha: Float, fullTab: Boolean = false) {
    _unused(fullTab)
    val handle = edgeHandleView ?: return
    if (edge == DockEdge.NONE || previewAlpha <= 0f) {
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
    if (edge == DockEdge.LEFT) {
      lp.gravity = Gravity.END or Gravity.CENTER_VERTICAL
      lp.marginStart = 0
      lp.marginEnd = dp(5)
    } else {
      lp.gravity = Gravity.START or Gravity.CENTER_VERTICAL
      lp.marginStart = dp(5)
      lp.marginEnd = 0
    }
    handle.layoutParams = lp
    handle.setImageDrawable(createEdgeChevronDrawable(pointingRight = edge == DockEdge.LEFT))
    handle.alpha = previewAlpha
    handle.visibility = View.VISIBLE
  }

  private fun _unused(@Suppress("UNUSED_PARAMETER") flag: Boolean) = Unit

  private fun setControlsVisible(visible: Boolean) {
    controlsVisible = visible
    mainHandler.removeCallbacks(autoHideRunnable)
    controlsOverlay?.visibility = if (visible && !isTabCollapsed) View.VISIBLE else View.GONE
    refreshFocusBorder()
    if (visible && !isTabCollapsed) {
      scheduleAutoHide()
    }
  }

  private fun scheduleAutoHide() {
    mainHandler.removeCallbacks(autoHideRunnable)
    mainHandler.postDelayed(autoHideRunnable, AUTO_HIDE_DELAY_MS)
  }

  private fun currentScreenSizePx(): Pair<Int, Int> = queryRealScreenSizePx(windowManager)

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

  private fun createEdgeChevronDrawable(pointingRight: Boolean): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.10f)
    // Vertical grip bar + inward chevron inside the 18x56 capsule.
    val cx = s * 0.50f
    val tipOffset = if (pointingRight) s * 0.14f else -s * 0.14f
    val baseOffset = -tipOffset
    canvas.drawLine(cx + baseOffset, s * 0.30f, cx + tipOffset, s * 0.50f, p)
    canvas.drawLine(cx + tipOffset, s * 0.50f, cx + baseOffset, s * 0.70f, p)
  }

  private fun createCloseDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.11f)
    val pad = s * 0.24f
    canvas.drawLine(pad, pad, s - pad, s - pad, p)
    canvas.drawLine(s - pad, pad, pad, s - pad, p)
  }

  private fun createSpeakerDrawable(muted: Boolean): Drawable = drawIcon { canvas, s ->
    val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      color = Color.rgb(250, 250, 250)
      style = Paint.Style.FILL
    }
    val cone = Path().apply {
      moveTo(s * 0.16f, s * 0.39f)
      lineTo(s * 0.33f, s * 0.39f)
      lineTo(s * 0.54f, s * 0.21f)
      lineTo(s * 0.54f, s * 0.79f)
      lineTo(s * 0.33f, s * 0.61f)
      lineTo(s * 0.16f, s * 0.61f)
      close()
    }
    canvas.drawPath(cone, fill)

    val wave = strokePaint(s * 0.085f)
    if (muted) {
      canvas.drawLine(s * 0.64f, s * 0.37f, s * 0.86f, s * 0.63f, wave)
      canvas.drawLine(s * 0.86f, s * 0.37f, s * 0.64f, s * 0.63f, wave)
    } else {
      canvas.drawArc(RectF(s * 0.44f, s * 0.34f, s * 0.71f, s * 0.66f), -50f, 100f, false, wave)
      canvas.drawArc(RectF(s * 0.44f, s * 0.22f, s * 0.85f, s * 0.78f), -52f, 104f, false, wave)
    }
  }

  private fun createFullscreenDrawable(): Drawable = drawIcon { canvas, s ->
    val p = strokePaint(s * 0.09f)
    val rect = RectF(s * 0.14f, s * 0.20f, s * 0.86f, s * 0.74f)
    canvas.drawRoundRect(rect, s * 0.08f, s * 0.08f, p)
    val pipFill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
      color = Color.rgb(250, 250, 250)
      style = Paint.Style.FILL
    }
    canvas.drawRoundRect(
      RectF(s * 0.50f, s * 0.46f, s * 0.90f, s * 0.84f),
      s * 0.07f,
      s * 0.07f,
      pipFill,
    )
    canvas.drawLine(s * 0.27f, s * 0.33f, s * 0.45f, s * 0.50f, p)
    canvas.drawLine(s * 0.27f, s * 0.33f, s * 0.40f, s * 0.33f, p)
    canvas.drawLine(s * 0.27f, s * 0.33f, s * 0.27f, s * 0.46f, p)
  }

  private fun strokePaint(width: Float): Paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
    color = Color.rgb(250, 250, 250)
    style = Paint.Style.STROKE
    strokeWidth = width
    strokeCap = Paint.Cap.ROUND
    strokeJoin = Paint.Join.ROUND
  }

  private fun drawIcon(block: (Canvas, Float) -> Unit): Drawable {
    val px = dp(24).coerceAtLeast(36)
    val bmp: Bitmap = createBitmap(px, px)
    val canvas = Canvas(bmp)
    block(canvas, px.toFloat())
    return BitmapDrawable(appContext.resources, bmp)
  }

  companion object {
    private const val AUTO_HIDE_DELAY_MS = 3000L
    private const val FULLSCREEN_HANDOFF_HIDE_DELAY_MS = 16L
    private const val TRANSITION_COVER_FADE_MS = 45L
    private const val TRANSITION_COVER_TIMEOUT_MS = 800L
    private const val COVER_IDR_RETRY_INTERVAL_MS = 1000L
    private const val MAX_COVER_IDR_RETRIES = 10
  }
}

/**
 * Short-lived overlay window used during Floating -> Fullscreen transitions to bridge the
 * cross-task Android StartingWindow with the exact cropped desktop snapshot.
 *
 * Intentionally omits [WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE] while keeping
 * [WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE] so Android 12+ does not clamp overlay opacity to
 * `maximumObscuringOpacityForTouch` (0.80f), yet [RemoteSessionActivity] still acquires window focus
 * immediately; safety-guarded by focus/pause/watchdog/1200ms auto-dismiss.
 */
class FullscreenTransitionBridgeOverlay(context: Context) {
  private val appContext = context.applicationContext
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private var bridgeView: FrameLayout? = null
  private var bridgeImageView: ImageView? = null

  private val safetyDismissRunnable = Runnable {
    dismiss()
  }

  val isShowing: Boolean
    get() = bridgeView != null

  fun show(
    snapshot: Bitmap,
    remoteWidth: Int,
    remoteHeight: Int,
    targetPortrait: Boolean,
  ): Boolean {
    if (snapshot.isRecycled || !Settings.canDrawOverlays(appContext)) {
      return false
    }
    val (screenW, screenH) = queryRealScreenSizePx(windowManager)
    if ((screenW >= screenH) == targetPortrait) {
      return false
    }
    dismiss()

    val (fitW, fitH) = computeFittedViewportSizePx(
      containerWidthPx = screenW,
      containerHeightPx = screenH,
      remoteWidth = remoteWidth,
      remoteHeight = remoteHeight,
    )
    val root = FrameLayout(appContext).apply {
      setBackgroundColor(Color.BLACK)
    }
    val iv = ImageView(appContext).apply {
      scaleType = ImageView.ScaleType.FIT_XY
      setImageBitmap(snapshot)
    }
    root.addView(
      iv,
      FrameLayout.LayoutParams(fitW, fitH, Gravity.CENTER),
    )

    val params = WindowManager.LayoutParams(
      screenW,
      screenH,
      WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
      WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
        WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN or
        WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS or
        WindowManager.LayoutParams.FLAG_HARDWARE_ACCELERATED,
      PixelFormat.OPAQUE,
    ).apply {
      gravity = Gravity.TOP or Gravity.START
      x = 0
      y = 0
      alpha = 1f
      windowAnimations = 0
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
        layoutInDisplayCutoutMode =
          WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
      }
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
        fitInsetsTypes = 0
      }
    }

    return runCatching {
      windowManager.addView(root, params)
      bridgeView = root
      bridgeImageView = iv
      mainHandler.removeCallbacks(safetyDismissRunnable)
      mainHandler.postDelayed(safetyDismissRunnable, BRIDGE_SAFETY_TIMEOUT_MS)
      true
    }.getOrElse {
      iv.setImageDrawable(null)
      false
    }
  }

  fun dismiss() {
    mainHandler.removeCallbacks(safetyDismissRunnable)
    val view = bridgeView
    val iv = bridgeImageView
    bridgeView = null
    bridgeImageView = null
    iv?.setImageDrawable(null)
    if (view != null && view.isAttachedToWindow) {
      runCatching { windowManager.removeViewImmediate(view) }
    }
  }

  companion object {
    private const val BRIDGE_SAFETY_TIMEOUT_MS = 1200L
  }
}

private fun queryRealScreenSizePx(windowManager: WindowManager): Pair<Int, Int> {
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

internal fun captureCroppedTextureSnapshot(
  tv: TextureView?,
  remoteWidth: Int,
  remoteHeight: Int,
): Bitmap? {
  if (tv == null || !tv.isAvailable || tv.width <= 0 || tv.height <= 0) return null
  val (snapW, snapH) = computeCompactTransitionSnapshotSize(remoteWidth, remoteHeight, maxEdgePx = 1600)
  val targetW = snapW.coerceAtLeast(tv.width).coerceAtLeast(1)
  val targetH = snapH.coerceAtLeast(tv.height).coerceAtLeast(1)
  val raw = runCatching { tv.getBitmap(targetW, targetH) }.getOrNull()
    ?: runCatching { tv.getBitmap() }.getOrNull()
    ?: return null
  val mtx = tv.surfaceTexture?.let { st ->
    FloatArray(16).also { st.getTransformMatrix(it) }
  }
  if (mtx != null) {
    val rect = computeTextureSnapshotActiveCropRect(raw.width, raw.height, mtx)
    if (rect != null) {
      val left = rect[0]
      val top = rect[1]
      val w = rect[2]
      val h = rect[3]
      if (isOuterExcludedBandDecoderPadding(raw.width, raw.height, left, top, w, h) { x, y ->
          raw.getPixel(x, y)
        }
      ) {
        val cropped = runCatching { Bitmap.createBitmap(raw, left, top, w, h) }.getOrNull()
        if (cropped != null) {
          if (cropped !== raw) raw.recycle()
          return cropped
        }
      }
    }
  }
  val edgeTrim = detectRightBottomBlackPaddingCropSize(raw.width, raw.height) { x, y ->
    val px = raw.getPixel(x, y)
    maxOf(Color.red(px), Color.green(px), Color.blue(px))
  } ?: return raw
  val cropped = runCatching { Bitmap.createBitmap(raw, 0, 0, edgeTrim.first, edgeTrim.second) }.getOrNull()
    ?: return raw
  if (cropped !== raw) {
    raw.recycle()
  }
  return cropped
}

/**
 * Verifies that every outer strip excluded by [SurfaceTexture.getTransformMatrix] looks like
 * uncropped codec alignment padding rather than real desktop content (guarding against
 * double-cropping on pipelines where [TextureView.getBitmap] already applies `texTransform`).
 *
 * Accepts:
 * 1) Pure or limited-range dark padding (e.g. NVENC / x264 zero-fill or BT.709 Y=16 black),
 * 2) Uniform constant-color padding (e.g. uninitialized YUV green/gray fill),
 * 3) Edge-replicated padding along the padding axis (e.g. macOS VideoToolbox HEVC CTU extension).
 */
internal fun isOuterExcludedBandDecoderPadding(
  width: Int,
  height: Int,
  left: Int,
  top: Int,
  cropW: Int,
  cropH: Int,
  argbAt: (x: Int, y: Int) -> Int,
): Boolean {
  if (width <= 1 || height <= 1 || left < 0 || top < 0 || cropW <= 0 || cropH <= 0) return false
  if (left + cropW > width || top + cropH > height) return false
  val hasLeft = left > 0
  val hasTop = top > 0
  val hasRight = left + cropW < width
  val hasBottom = top + cropH < height
  if (!hasLeft && !hasTop && !hasRight && !hasBottom) return false

  fun red(px: Int): Int = (px ushr 16) and 0xFF
  fun green(px: Int): Int = (px ushr 8) and 0xFF
  fun blue(px: Int): Int = px and 0xFF
  fun isDark(px: Int): Boolean = red(px) <= 20 && green(px) <= 20 && blue(px) <= 20
  fun maxChannelDiff(a: Int, b: Int): Int =
    maxOf(abs(red(a) - red(b)), abs(green(a) - green(b)), abs(blue(a) - blue(b)))
  fun sumChannelDiff(a: Int, b: Int): Int =
    abs(red(a) - red(b)) + abs(green(a) - green(b)) + abs(blue(a) - blue(b))

  fun isPaddingBand(
    bandSize: Int,
    spanStart: Int,
    spanEnd: Int,
    sampleAt: (spanCoord: Int, depthFromActiveEdge: Int) -> Int,
  ): Boolean {
    if (bandSize <= 0) return true
    val spanLen = (spanEnd - spanStart + 1).coerceAtLeast(1)
    val sampleCount = minOf(32, spanLen)
    val coords = IntArray(sampleCount) { i ->
      if (sampleCount == 1) spanStart else spanStart + (i * (spanLen - 1)) / (sampleCount - 1)
    }
    val dMid = bandSize / 2
    val dOut = bandSize - 1

    var allDark = true
    for (s in coords) {
      if (!isDark(sampleAt(s, dMid)) || !isDark(sampleAt(s, dOut))) {
        allDark = false
        break
      }
    }
    if (allDark) return true

    val refPx = sampleAt(coords[0], dOut)
    var allConstant = true
    for (s in coords) {
      if (maxChannelDiff(sampleAt(s, dMid), refPx) > 12 ||
        maxChannelDiff(sampleAt(s, dOut), refPx) > 12
      ) {
        allConstant = false
        break
      }
    }
    if (allConstant) return true

    // Edge-replicated codec padding repeats the last active line outward along the padding axis.
    // Skip depth 0 when bandSize >= 3 to tolerate 1px bilinear blending with the active edge.
    var sumErr = 0
    var closeCount = 0
    val denomPerSample: Int
    when {
      bandSize >= 3 -> {
        val dIn = 1
        val dCenter = (dIn + dOut) / 2
        denomPerSample = 6
        for (s in coords) {
          val pIn = sampleAt(s, dIn)
          val pCenter = sampleAt(s, dCenter)
          val pOut = sampleAt(s, dOut)
          val pairMax = maxOf(maxChannelDiff(pIn, pOut), maxChannelDiff(pCenter, pOut))
          sumErr += sumChannelDiff(pIn, pOut) + sumChannelDiff(pCenter, pOut)
          if (pairMax <= 18) closeCount++
        }
      }
      bandSize == 2 -> {
        denomPerSample = 6
        for (s in coords) {
          val pActive = sampleAt(s, -1)
          val pSeam = sampleAt(s, 0)
          val pOut = sampleAt(s, 1)
          val pairMax = maxOf(maxChannelDiff(pSeam, pOut), maxChannelDiff(pActive, pOut))
          sumErr += sumChannelDiff(pSeam, pOut) + sumChannelDiff(pActive, pOut)
          if (pairMax <= 18) closeCount++
        }
      }
      else -> {
        denomPerSample = 3
        for (s in coords) {
          val pActive = sampleAt(s, -1)
          val pOut = sampleAt(s, 0)
          val pairMax = maxChannelDiff(pActive, pOut)
          sumErr += sumChannelDiff(pActive, pOut)
          if (pairMax <= 18) closeCount++
        }
      }
    }
    val meanChannelErr = sumErr.toFloat() / (sampleCount * denomPerSample).toFloat()
    return meanChannelErr <= 6f && closeCount * 10 >= sampleCount * 9
  }

  val activeRight = left + cropW - 1
  val activeBottom = top + cropH - 1

  if (hasRight && !isPaddingBand(width - (left + cropW), top, activeBottom) { y, d ->
      argbAt(left + cropW + d, y)
    }
  ) {
    return false
  }
  if (hasBottom && !isPaddingBand(height - (top + cropH), left, activeRight) { x, d ->
      argbAt(x, top + cropH + d)
    }
  ) {
    return false
  }
  if (hasLeft && !isPaddingBand(left, top, activeBottom) { y, d ->
      argbAt(left - 1 - d, y)
    }
  ) {
    return false
  }
  if (hasTop && !isPaddingBand(top, left, activeRight) { x, d ->
      argbAt(x, top - 1 - d)
    }
  ) {
    return false
  }
  return true
}

internal fun computeTextureSnapshotActiveCropRect(
  bitmapWidth: Int,
  bitmapHeight: Int,
  transformMatrix: FloatArray,
): IntArray? {
  if (bitmapWidth <= 1 || bitmapHeight <= 1 || transformMatrix.size < 16) return null
  if (abs(transformMatrix[1]) > 0.01f || abs(transformMatrix[4]) > 0.01f) return null
  val m0 = transformMatrix[0]
  val m5 = transformMatrix[5]
  val widthFrac = abs(m0)
  val heightFrac = abs(m5)
  if (widthFrac !in 0.75f..1.001f || heightFrac !in 0.75f..1.001f) return null
  val leftFrac = (if (m0 >= 0f) transformMatrix[12] else transformMatrix[12] + m0).coerceIn(0f, 1f)
  val topFrac = (if (m5 >= 0f) transformMatrix[13] else transformMatrix[13] + m5).coerceIn(0f, 1f)
  val left = (leftFrac * bitmapWidth).roundToInt().coerceIn(0, bitmapWidth - 1)
  val top = (topFrac * bitmapHeight).roundToInt().coerceIn(0, bitmapHeight - 1)
  val w = (widthFrac.coerceAtMost(1f) * bitmapWidth).roundToInt().coerceIn(1, bitmapWidth - left)
  val h = (heightFrac.coerceAtMost(1f) * bitmapHeight).roundToInt().coerceIn(1, bitmapHeight - top)
  if (left == 0 && top == 0 && w == bitmapWidth && h == bitmapHeight) return null
  return intArrayOf(left, top, w, h)
}

internal fun computeFittedViewportSizePx(
  containerWidthPx: Int,
  containerHeightPx: Int,
  remoteWidth: Int,
  remoteHeight: Int,
): Pair<Int, Int> {
  val cw = containerWidthPx.coerceAtLeast(1)
  val ch = containerHeightPx.coerceAtLeast(1)
  val viewAspect = cw.toFloat() / ch.toFloat()
  val desktopAspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
  return if (desktopAspect >= viewAspect) {
    cw to (cw / desktopAspect).roundToInt().coerceIn(1, ch)
  } else {
    (ch * desktopAspect).roundToInt().coerceIn(1, cw) to ch
  }
}

internal fun detectRightBottomBlackPaddingCropSize(
  width: Int,
  height: Int,
  maxTrimFraction: Float = 0.04f,
  blackChannelThreshold: Int = 8,
  maxRgbAt: (x: Int, y: Int) -> Int,
): Pair<Int, Int>? {
  if (width <= 16 || height <= 16) return null
  val maxTrimX = (width * maxTrimFraction).roundToInt().coerceIn(1, width / 4)
  val maxTrimY = (height * maxTrimFraction).roundToInt().coerceIn(1, height / 4)
  val sampleCount = 32

  fun trimTrailingAxis(size: Int, maxTrim: Int, lineMax: (coord: Int) -> Int): Int {
    var trimmed = size
    for (coord in (size - 1) downTo (size - maxTrim)) {
      if (lineMax(coord) <= blackChannelThreshold) {
        trimmed = coord
      } else {
        return trimmed
      }
    }
    return size
  }

  val trimmedW = trimTrailingAxis(width, maxTrimX) { x ->
    var colMax = 0
    for (i in 0 until sampleCount) {
      val y = (i * (height - 1)) / (sampleCount - 1)
      colMax = maxOf(colMax, maxRgbAt(x, y))
      if (colMax > blackChannelThreshold) break
    }
    colMax
  }

  val trimmedH = trimTrailingAxis(height, maxTrimY) { y ->
    var rowMax = 0
    for (i in 0 until sampleCount) {
      val x = (i * (trimmedW - 1)) / (sampleCount - 1)
      rowMax = maxOf(rowMax, maxRgbAt(x, y))
      if (rowMax > blackChannelThreshold) break
    }
    rowMax
  }

  if (trimmedW == width && trimmedH == height) return null
  return trimmedW to trimmedH
}
