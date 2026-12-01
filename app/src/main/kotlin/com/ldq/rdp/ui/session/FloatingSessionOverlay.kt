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
import com.ldq.rdp.rdp.FloatingWindowGeometry
import com.ldq.rdp.rdp.FloatingWindowGeometry.DockEdge
import com.ldq.rdp.rdp.RdpEngine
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
) {
  private val appContext = context.applicationContext
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private val density = appContext.resources.displayMetrics.density

  private var rootView: FrameLayout? = null
  private var layoutParams: WindowManager.LayoutParams? = null
  private var textureView: TextureView? = null
  private var controlsOverlay: FrameLayout? = null
  private var edgeHandleView: ImageView? = null
  private var muteButton: ImageButton? = null
  private var hostLabelView: TextView? = null
  private var positionAnimator: ValueAnimator? = null

  private var boundEngine: RdpEngine? = null
  private var boundSurface: Surface? = null
  private var remoteWidth: Int = 1920
  private var remoteHeight: Int = 1080
  private var isLargeSize: Boolean = false
  private var controlsVisible: Boolean = false
  private var isMuted: Boolean = false
  private var dockEdge: DockEdge = DockEdge.NONE

  var isShowing: Boolean = false
    private set

  private val autoHideRunnable = Runnable {
    setControlsVisible(false)
  }

  @SuppressLint("ClickableViewAccessibility")
  fun show(
    engine: RdpEngine,
    hostTitle: String,
    remoteWidth: Int,
    remoteHeight: Int,
    muted: Boolean,
  ) {
    this.remoteWidth = remoteWidth.coerceAtLeast(1)
    this.remoteHeight = remoteHeight.coerceAtLeast(1)
    this.isMuted = muted

    if (isShowing && rootView != null) {
      boundEngine = engine
      hostLabelView?.text = hostTitle
      updateMuted(muted)
      attachSurfaceIfReady()
      return
    }

    boundEngine = engine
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
    val initialX = (screenW - winW - margin).coerceAtLeast(margin)
    val initialY = dp(48).coerceIn(
      topInset.coerceAtLeast(margin),
      (screenH - winH - bottomInset.coerceAtLeast(margin)).coerceAtLeast(topInset.coerceAtLeast(margin)),
    )

    val params = WindowManager.LayoutParams(
      winW,
      winH,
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
    }

    val container = buildOverlayViews(hostTitle)
    wireGestures(container, params)

    rootView = container
    layoutParams = params
    windowManager.addView(container, params)
    isShowing = true
    setControlsVisible(false)
    updateEdgeHandleVisual(DockEdge.NONE, previewAlpha = 0f)
  }

  fun updateMuted(muted: Boolean) {
    isMuted = muted
    muteButton?.setImageDrawable(createSpeakerDrawable(muted))
    if (controlsVisible) {
      scheduleAutoHide()
    }
  }

  fun updateHostLabel(title: String) {
    hostLabelView?.text = title
  }

  fun updateRemoteAspect(width: Int, height: Int) {
    if (width <= 0 || height <= 0) return
    remoteWidth = width
    remoteHeight = height
    if (!isShowing) return
    mainHandler.post { applyCurrentSizeAndClamp() }
  }

  fun dismiss() {
    mainHandler.removeCallbacks(autoHideRunnable)
    positionAnimator?.cancel()
    positionAnimator = null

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
      override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        post { applyCurrentSizeAndClamp() }
      }
    }.apply {
      background = GradientDrawable().apply {
        setColor(Color.BLACK)
        cornerRadius = cornerRadiusPx
      }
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

        override fun onSurfaceTextureUpdated(st: SurfaceTexture) = Unit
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
  }
}
