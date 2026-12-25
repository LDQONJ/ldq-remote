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
  private var muteButton: ImageButton? = null
  private var hostLabelView: TextView? = null
  private var positionAnimator: ValueAnimator? = null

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
    val defaultX = (screenW - winW - margin).coerceAtLeast(margin)
    val defaultY = dp(48).coerceIn(
      topInset.coerceAtLeast(margin),
      (screenH - winH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(topInset.coerceAtLeast(margin)),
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
    val strokeW = dpF(1.5f).roundToInt().coerceAtLeast(1)
    val color = if (isWindowFocused) Color.argb(145, 59, 130, 246) else Color.argb(54, 255, 255, 255)
    outerBgDrawable?.setStroke(strokeW, color)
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

  override fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean) = Unit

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
    muteButton = null
    hostLabelView = null
    isShowing = false
    controlsVisible = false
    dockEdge = DockEdge.NONE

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
    val cornerRadiusPx = dpF(6f)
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
        setColor(Color.BLACK)
        cornerRadius = cornerRadiusPx
        setStroke(dpF(1.5f).roundToInt().coerceAtLeast(1), Color.argb(145, 59, 130, 246))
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

    // Exposed peek handle shown inside the visible sliver when tucked against left/right screen edge.
    val edgeHandle = ImageView(appContext).apply {
      background = GradientDrawable().apply {
        cornerRadius = dpF(9f)
        setColor(Color.argb(185, 16, 16, 20))
        setStroke(dp(1), Color.argb(72, 255, 255, 255))
      }
      scaleType = ImageView.ScaleType.CENTER_INSIDE
      visibility = View.GONE
    }
    edgeHandleView = edgeHandle
    outer.addView(
      edgeHandle,
      FrameLayout.LayoutParams(dp(18), dp(56), Gravity.START or Gravity.CENTER_VERTICAL),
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
            dockEdge = DockEdge.NONE
            updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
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
    updateEdgeHandleVisual(decision.dockEdge, previewAlpha = 1f)

    val poppingOut = prevDock != DockEdge.NONE && decision.dockEdge == DockEdge.NONE
    animateWindowTo(
      targetX = decision.targetX,
      targetY = decision.targetY,
      useSpringPop = poppingOut,
    )
  }

  private fun popOutFromDock() {
    val params = layoutParams ?: return
    val (screenW, screenH) = currentScreenSizePx()
    val (topInset, bottomInset) = currentVerticalInsetsPx()
    val margin = dp(12)
    val maxY = (screenH - params.height - bottomInset.coerceAtLeast(margin))
      .coerceAtLeast(topInset.coerceAtLeast(margin))
    val targetY = params.y.coerceIn(topInset.coerceAtLeast(margin), maxY)
    val targetX = if (dockEdge == DockEdge.RIGHT) {
      (screenW - params.width - margin).coerceAtLeast(margin)
    } else {
      margin
    }
    dockEdge = DockEdge.NONE
    updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
    animateWindowTo(targetX = targetX, targetY = targetY, useSpringPop = true)
  }

  private fun animateWindowTo(targetX: Int, targetY: Int, useSpringPop: Boolean) {
    val root = rootView ?: return
    val params = layoutParams ?: return
    positionAnimator?.cancel()

    val startX = params.x
    val startY = params.y
    if (startX == targetX && startY == targetY) {
      return
    }

    positionAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
      duration = if (useSpringPop) 280L else 220L
      interpolator = if (useSpringPop) {
        OvershootInterpolator(0.85f)
      } else {
        DecelerateInterpolator(2.1f)
      }
      addUpdateListener { anim ->
        val f = anim.animatedValue as Float
        params.x = (startX + (targetX - startX) * f).roundToInt()
        params.y = (startY + (targetY - startY) * f).roundToInt()
        if (root.isAttachedToWindow) {
          runCatching { windowManager.updateViewLayout(root, params) }
        }
      }
      start()
    }
  }

  private fun applyCurrentSizeAndClamp() {
    val root = rootView ?: return
    val params = layoutParams ?: return
    positionAnimator?.cancel()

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
    params.width = newW
    params.height = newH

    val minY = topInset.coerceAtLeast(margin)
    val maxY = (screenH - newH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(minY)
    val clampedY = params.y.coerceIn(minY, maxY)

    if (dockEdge != DockEdge.NONE) {
      params.x = FloatingWindowGeometry.dockedX(dockEdge, newW, screenW, peekW)
      params.y = clampedY
    } else {
      val centerX = params.x + params.width / 2
      val centerY = params.y + params.height / 2
      val (clampedX, newClampedY) = FloatingWindowGeometry.clampPosition(
        x = centerX - newW / 2,
        y = centerY - newH / 2,
        winWidth = newW,
        winHeight = newH,
        screenWidth = screenW,
        screenHeight = screenH,
        marginPx = dp(8),
      )
      params.x = clampedX
      params.y = newClampedY.coerceIn(minY, maxY)
    }

    if (root.isAttachedToWindow) {
      runCatching { windowManager.updateViewLayout(root, params) }
    }
  }

  private fun updateEdgeHandleVisual(edge: DockEdge, previewAlpha: Float) {
    val handle = edgeHandleView ?: return
    if (edge == DockEdge.NONE || previewAlpha <= 0f) {
      handle.visibility = View.GONE
      return
    }
    val lp = (handle.layoutParams as? FrameLayout.LayoutParams) ?: return
    if (edge == DockEdge.LEFT) {
      // Docked on left screen edge: the right edge sliver of the view remains on-screen.
      lp.gravity = Gravity.END or Gravity.CENTER_VERTICAL
      lp.marginStart = 0
      lp.marginEnd = dp(5)
    } else {
      // Docked on right screen edge: the left edge sliver of the view remains on-screen.
      lp.gravity = Gravity.START or Gravity.CENTER_VERTICAL
      lp.marginStart = dp(5)
      lp.marginEnd = 0
    }
    handle.layoutParams = lp
    handle.setImageDrawable(createEdgeChevronDrawable(pointingRight = edge == DockEdge.LEFT))
    handle.alpha = previewAlpha
    handle.visibility = View.VISIBLE
  }

  private fun setControlsVisible(visible: Boolean) {
    controlsVisible = visible
    mainHandler.removeCallbacks(autoHideRunnable)
    controlsOverlay?.visibility = if (visible) View.VISIBLE else View.GONE
    if (visible) {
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
      if (isOuterExcludedBandPureBlack(raw, left, top, w, h)) {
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

private fun isOuterExcludedBandPureBlack(
  bmp: Bitmap,
  left: Int,
  top: Int,
  cropW: Int,
  cropH: Int,
): Boolean {
  fun isBlack(px: Int): Boolean =
    Color.red(px) <= 8 && Color.green(px) <= 8 && Color.blue(px) <= 8

  fun sampleColumnPureBlack(x: Int): Boolean {
    val maxY = (bmp.height - 1).coerceAtLeast(0)
    val step = (bmp.height / 16).coerceAtLeast(1)
    var y = 0
    while (y <= maxY) {
      if (!isBlack(bmp.getPixel(x, y))) return false
      y += step
    }
    return isBlack(bmp.getPixel(x, maxY))
  }

  fun sampleRowPureBlack(y: Int): Boolean {
    val maxX = (bmp.width - 1).coerceAtLeast(0)
    val step = (bmp.width / 16).coerceAtLeast(1)
    var x = 0
    while (x <= maxX) {
      if (!isBlack(bmp.getPixel(x, y))) return false
      x += step
    }
    return isBlack(bmp.getPixel(maxX, y))
  }

  if (left + cropW < bmp.width) {
    val midX = ((left + cropW + bmp.width) / 2).coerceIn(left + cropW, bmp.width - 1)
    if (!sampleColumnPureBlack(midX) || !sampleColumnPureBlack(bmp.width - 1)) return false
  }
  if (top + cropH < bmp.height) {
    val midY = ((top + cropH + bmp.height) / 2).coerceIn(top + cropH, bmp.height - 1)
    if (!sampleRowPureBlack(midY) || !sampleRowPureBlack(bmp.height - 1)) return false
  }
  if (left > 0 && !sampleColumnPureBlack(0)) return false
  if (top > 0 && !sampleRowPureBlack(0)) return false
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
