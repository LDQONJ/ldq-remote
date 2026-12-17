package com.ldq.rdp.host

import android.content.Context
import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.LayerDrawable
import android.graphics.drawable.RippleDrawable
import android.inputmethodservice.InputMethodService
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.text.TextUtils
import android.util.Log
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.view.inputmethod.CursorAnchorInfo
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.LinearLayout
import android.widget.TextView
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

data class HostCaretSnapshot(
  val valid: Boolean,
  val x: Float = 0f,
  val y: Float = 0f,
  val height: Float = 0f,
)

/**
 * Built-in standard Android [InputMethodService] for LDQ remote host mode.
 *
 * When selected as the active input method on the controlled Android device, remote keyboard
 * characters, backspace, Enter, navigation keys, and Ctrl shortcuts are delivered directly into the
 * target app's active [InputConnection] without requiring Root, ADB, or protected Accessibility node
 * access (e.g. WeChat on Android 14+).
 */
class AndroidHostImeService : InputMethodService() {

  private var lastUiNightMode: Int = Configuration.UI_MODE_NIGHT_UNDEFINED
  private var inputRootView: View? = null
  private var bottomSpacerView: View? = null
  private var controllerImeBadgeView: TextView? = null
  private var controllerImeBadgeNight: Boolean = true
  private val delayedCaretRecheck = Runnable {
    runCatching {
      currentInputConnection?.requestCursorUpdates(InputConnection.CURSOR_UPDATE_IMMEDIATE)
    }
  }

  override fun onCreate() {
    super.onCreate()
    activeInstance = this
  }

  override fun onDestroy() {
    mainHandler.removeCallbacks(delayedCaretRecheck)
    inputRootView = null
    bottomSpacerView = null
    controllerImeBadgeView = null
    if (activeInstance === this) {
      activeInstance = null
      updateInputViewShown(false)
    }
    super.onDestroy()
  }

  override fun onEvaluateFullscreenMode(): Boolean = false

  override fun onEvaluateInputViewShown(): Boolean = true

  override fun onWindowShown() {
    super.onWindowShown()
    updateInputViewShown(true)
    val isNight = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
    syncWindowNavigationBar(isNight)
    updateBottomSpacerHeight()
    applyControllerImeState(controllerImeState)
    requestCaretUpdatesNow(withDelayedRecheck = true)
  }

  override fun onWindowHidden() {
    super.onWindowHidden()
    updateInputViewShown(false)
  }

  override fun onStartInput(attribute: EditorInfo?, restarting: Boolean) {
    super.onStartInput(attribute, restarting)
    requestCaretUpdatesNow(withDelayedRecheck = true)
  }

  override fun onStartInputView(editorInfo: EditorInfo?, restarting: Boolean) {
    super.onStartInputView(editorInfo, restarting)
    updateInputViewShown(true)
    applyControllerImeState(controllerImeState)
    requestCaretUpdatesNow(withDelayedRecheck = true)
  }

  override fun onFinishInput() {
    mainHandler.removeCallbacks(delayedCaretRecheck)
    super.onFinishInput()
    updateInputViewShown(false)
    lastValidCaretAtMs = 0L
    caretListener?.invoke(HostCaretSnapshot(valid = false))
  }

  override fun onFinishInputView(finishingInput: Boolean) {
    mainHandler.removeCallbacks(delayedCaretRecheck)
    super.onFinishInputView(finishingInput)
    updateInputViewShown(false)
    lastValidCaretAtMs = 0L
    caretListener?.invoke(HostCaretSnapshot(valid = false))
  }

  private fun requestCaretUpdatesNow(withDelayedRecheck: Boolean) {
    runCatching {
      currentInputConnection?.requestCursorUpdates(
        InputConnection.CURSOR_UPDATE_IMMEDIATE or InputConnection.CURSOR_UPDATE_MONITOR,
      )
    }
    if (withDelayedRecheck) {
      mainHandler.removeCallbacks(delayedCaretRecheck)
      mainHandler.postDelayed(delayedCaretRecheck, 260L)
    }
  }

  private fun queryCurrentDisplayBounds(): Pair<Int, Int> {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val bounds = runCatching { window?.window?.windowManager?.currentWindowMetrics?.bounds }.getOrNull()
      if (bounds != null && bounds.width() > 0 && bounds.height() > 0) {
        return bounds.width() to bounds.height()
      }
    }
    val dm = resources.displayMetrics
    return dm.widthPixels to dm.heightPixels
  }

  override fun onUpdateCursorAnchorInfo(cursorAnchorInfo: CursorAnchorInfo?) {
    if (cursorAnchorInfo == null) return
    val matrix = cursorAnchorInfo.matrix
    var rawX = cursorAnchorInfo.insertionMarkerHorizontal
    var rawTop = cursorAnchorInfo.insertionMarkerTop
    var rawBottom = cursorAnchorInfo.insertionMarkerBottom
    var hasMarker = rawX.isFinite() && rawTop.isFinite() && rawBottom.isFinite()

    if (!hasMarker && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
      val editorBounds = cursorAnchorInfo.editorBoundsInfo?.editorBounds
      if (editorBounds != null && !editorBounds.isEmpty) {
        rawX = editorBounds.left
        rawTop = editorBounds.top
        rawBottom = editorBounds.bottom
        hasMarker = rawX.isFinite() && rawTop.isFinite() && rawBottom.isFinite()
      }
    }
    if (!hasMarker) return

    val pts = floatArrayOf(rawX, rawTop, rawX, rawBottom)
    matrix.mapPoints(pts)
    val (dispW, dispH) = queryCurrentDisplayBounds()
    val snap = sanitizeCaretSnapshot(pts[0], pts[1], pts[3], dispW, dispH) ?: return
    lastValidCaretAtMs = SystemClock.uptimeMillis()
    caretListener?.invoke(snap)
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    val nightMask = newConfig.uiMode and Configuration.UI_MODE_NIGHT_MASK
    if (nightMask != lastUiNightMode) {
      lastUiNightMode = nightMask
      setInputView(onCreateInputView())
    }
  }

  private fun resolveCurrentBottomInsetPx(density: Float, childInsets: WindowInsets? = null): Int {
    val isGestureNav = runCatching {
      Settings.Secure.getInt(contentResolver, "navigation_mode", 0) == 2
    }.getOrDefault(false)

    val isLandscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
    val navBarDimenPx = runCatching {
      val name = if (isLandscape) "navigation_bar_height_landscape" else "navigation_bar_height"
      var resId = resources.getIdentifier(name, "dimen", "android")
      if (resId == 0 && isLandscape) {
        resId = resources.getIdentifier("navigation_bar_height", "dimen", "android")
      }
      if (resId != 0) resources.getDimensionPixelSize(resId) else 0
    }.getOrDefault(0)

    val metricsInsets = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      runCatching { window?.window?.windowManager?.currentWindowMetrics?.windowInsets }.getOrNull()
    } else {
      null
    }
    val decorRootInsets = runCatching { window?.window?.decorView?.rootWindowInsets }.getOrNull()
    val insetSources = listOfNotNull(metricsInsets, decorRootInsets, childInsets)

    var navBottom = 0
    var gestureBottom = 0
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      for (src in insetSources) {
        navBottom = maxOf(navBottom, src.getInsetsIgnoringVisibility(WindowInsets.Type.navigationBars()).bottom)
        gestureBottom = maxOf(gestureBottom, src.getInsets(WindowInsets.Type.mandatorySystemGestures()).bottom)
      }
    } else {
      @Suppress("DEPRECATION")
      for (src in insetSources) {
        navBottom = maxOf(navBottom, src.stableInsetBottom)
      }
    }

    var systemExternalLiftPx = 0
    val root = inputRootView
    if (root != null && root.isLaidOut && root.height > 0) {
      val (_, displayHeightPx) = queryCurrentDisplayBounds()
      val loc = IntArray(2)
      root.getLocationOnScreen(loc)
      val rootBottom = loc[1] + root.height
      if (displayHeightPx > 0 && rootBottom in 1..displayHeightPx) {
        systemExternalLiftPx = (displayHeightPx - rootBottom).coerceAtLeast(0)
      }
    }

    return computeImeBottomInsetPx(
      navBottom,
      gestureBottom,
      navBarDimenPx,
      isGestureNav,
      systemExternalLiftPx,
      density,
    )
  }

  private fun updateBottomSpacerHeight(childInsets: WindowInsets? = null) {
    val spacer = bottomSpacerView ?: return
    val desiredHeight = resolveCurrentBottomInsetPx(resources.displayMetrics.density, childInsets)
    val lp = spacer.layoutParams ?: return
    if (lp.height != desiredHeight) {
      lp.height = desiredHeight
      spacer.layoutParams = lp
      spacer.requestLayout()
    }
  }

  private fun syncWindowNavigationBar(isNight: Boolean) {
    val win = window?.window ?: return
    val surfaceColor = Color.parseColor(if (isNight) "#151820" else "#F5F7FB")
    @Suppress("DEPRECATION")
    win.navigationBarColor = surfaceColor
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
      win.isNavigationBarContrastEnforced = false
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      win.insetsController?.setSystemBarsAppearance(
        if (isNight) 0 else WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS,
        WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS,
      )
    }
  }

  override fun onCreateInputView(): View {
    val density = resources.displayMetrics.density
    fun dp(v: Int): Int = (v * density + 0.5f).toInt()
    val nightMask = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK
    lastUiNightMode = nightMask
    val isNight = nightMask == Configuration.UI_MODE_NIGHT_YES

    val surfaceColor = Color.parseColor(if (isNight) "#151820" else "#F5F7FB")
    val hairlineColor = Color.parseColor(if (isNight) "#272C38" else "#E2E7F0")
    val titleColor = Color.parseColor(if (isNight) "#F3F4F6" else "#111827")
    val statusDotColor = Color.parseColor(if (isNight) "#22C55E" else "#16A34A")
    val pillFillColor = Color.parseColor(if (isNight) "#232836" else "#E8ECF4")
    val pillStrokeColor = Color.parseColor(if (isNight) "#333A4C" else "#D3DBE8")
    val pillRippleColor = Color.parseColor(if (isNight) "#3B4256" else "#CFD8E6")
    val pillTextColor = Color.parseColor(if (isNight) "#E5E7EB" else "#1F2937")

    syncWindowNavigationBar(isNight)

    val cornerR = 14f * density
    val topRadii = floatArrayOf(cornerR, cornerR, cornerR, cornerR, 0f, 0f, 0f, 0f)
    val sheetBorder = GradientDrawable().apply {
      setColor(hairlineColor)
      cornerRadii = topRadii
    }
    val sheetFill = GradientDrawable().apply {
      setColor(surfaceColor)
      cornerRadii = topRadii
    }
    val sheetBg = LayerDrawable(arrayOf(sheetBorder, sheetFill)).apply {
      setLayerInset(1, 0, maxOf(1, (1f * density).toInt()), 0, 0)
    }

    val root = LinearLayout(this).apply {
      orientation = LinearLayout.VERTICAL
      background = sheetBg
      layoutParams = ViewGroup.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
      )
    }

    val toolbarRow = LinearLayout(this).apply {
      orientation = LinearLayout.HORIZONTAL
      gravity = Gravity.CENTER_VERTICAL
      setPadding(dp(14), dp(9), dp(14), dp(9))
      minimumHeight = dp(46)
      layoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
      )
    }

    val statusDot = View(this).apply {
      background = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(statusDotColor)
      }
      layoutParams = LinearLayout.LayoutParams(dp(7), dp(7)).apply {
        marginEnd = dp(8)
      }
    }

    val statusText = TextView(this).apply {
      text = "LDQ远程输入法"
      setTextColor(titleColor)
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
      typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
      maxLines = 1
      ellipsize = TextUtils.TruncateAt.END
      layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f).apply {
        marginEnd = dp(10)
      }
    }

    fun makeActionButton(label: String, onClick: () -> Unit): TextView =
      TextView(this).apply {
        val pillRadius = 999f * density
        text = label
        setTextColor(pillTextColor)
        setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
        typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
        gravity = Gravity.CENTER
        isClickable = true
        isFocusable = true
        setPadding(dp(12), dp(6), dp(12), dp(6))
        val content = GradientDrawable().apply {
          setColor(pillFillColor)
          cornerRadius = pillRadius
          setStroke(maxOf(1, dp(1)), pillStrokeColor)
        }
        val mask = GradientDrawable().apply {
          setColor(Color.WHITE)
          cornerRadius = pillRadius
        }
        background = RippleDrawable(ColorStateList.valueOf(pillRippleColor), content, mask)
        setOnClickListener { onClick() }
      }

    val badgeView = TextView(this).apply {
      setTextSize(TypedValue.COMPLEX_UNIT_SP, 11.5f)
      typeface = Typeface.create("sans-serif-medium", Typeface.BOLD)
      gravity = Gravity.CENTER
      isClickable = true
      isFocusable = true
      setPadding(dp(9), dp(4), dp(9), dp(4))
      layoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.WRAP_CONTENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
      ).apply {
        marginEnd = dp(8)
      }
      setOnClickListener { v ->
        v.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
        val target = DirectStreamProtocol.resolveImeToggleTargetMode(controllerImeState.mode)
        imeToggleListener?.invoke(target)
      }
      visibility = View.GONE
    }
    controllerImeBadgeView = badgeView
    controllerImeBadgeNight = isNight

    val switchBtn = makeActionButton("切换键盘") {
      val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      imm?.showInputMethodPicker()
    }.apply {
      layoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.WRAP_CONTENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
      ).apply {
        marginEnd = dp(8)
      }
    }

    val hideBtn = makeActionButton("收起") {
      requestHideSelf(0)
    }.apply {
      layoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.WRAP_CONTENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
      )
    }

    toolbarRow.addView(statusDot)
    toolbarRow.addView(statusText)
    toolbarRow.addView(badgeView)
    toolbarRow.addView(switchBtn)
    toolbarRow.addView(hideBtn)

    val bottomSpacer = View(this).apply {
      layoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        resolveCurrentBottomInsetPx(density),
      )
    }
    inputRootView = root
    bottomSpacerView = bottomSpacer
    applyControllerImeState(controllerImeState)

    root.addView(toolbarRow)
    root.addView(bottomSpacer)

    root.setOnApplyWindowInsetsListener { _, insets ->
      updateBottomSpacerHeight(insets)
      insets
    }
    root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
      root.post { updateBottomSpacerHeight() }
    }
    root.addOnAttachStateChangeListener(
      object : View.OnAttachStateChangeListener {
        override fun onViewAttachedToWindow(v: View) {
          v.requestApplyInsets()
          updateBottomSpacerHeight()
        }

        override fun onViewDetachedFromWindow(v: View) = Unit
      },
    )

    return root
  }

  private fun applyControllerImeState(state: DirectStreamProtocol.HostImeState) {
    val badge = controllerImeBadgeView ?: return
    val label = resolveControllerImeBadgeLabel(state)
    if (label == null) {
      badge.visibility = View.GONE
      return
    }
    val density = resources.displayMetrics.density
    val isNight = controllerImeBadgeNight
    val isChinese = state.mode == DirectStreamProtocol.HostImeInputMode.CHINESE
    val fillColor = when {
      isChinese && isNight -> Color.parseColor("#1A3426")
      isChinese && !isNight -> Color.parseColor("#DCFCE7")
      !isChinese && isNight -> Color.parseColor("#232836")
      else -> Color.parseColor("#E8ECF4")
    }
    val strokeColor = when {
      isChinese && isNight -> Color.parseColor("#22C55E")
      isChinese && !isNight -> Color.parseColor("#16A34A")
      !isChinese && isNight -> Color.parseColor("#333A4C")
      else -> Color.parseColor("#D3DBE8")
    }
    val textColor = when {
      isChinese && isNight -> Color.parseColor("#4ADE80")
      isChinese && !isNight -> Color.parseColor("#15803D")
      !isChinese && isNight -> Color.parseColor("#E5E7EB")
      else -> Color.parseColor("#1F2937")
    }
    val rippleColor = when {
      isChinese && isNight -> Color.parseColor("#2A5940")
      isChinese && !isNight -> Color.parseColor("#BBF7D0")
      !isChinese && isNight -> Color.parseColor("#3B4256")
      else -> Color.parseColor("#CFD8E6")
    }
    val cornerRadius = 6f * density
    val content = GradientDrawable().apply {
      setColor(fillColor)
      this.cornerRadius = cornerRadius
      setStroke(maxOf(1, (1f * density + 0.5f).toInt()), strokeColor)
    }
    val mask = GradientDrawable().apply {
      setColor(Color.WHITE)
      this.cornerRadius = cornerRadius
    }
    badge.text = label
    badge.setTextColor(textColor)
    badge.background = RippleDrawable(ColorStateList.valueOf(rippleColor), content, mask)
    badge.visibility = View.VISIBLE
  }

  companion object {
    private const val IME_MASK_ACTION = 0xFF
    private const val IME_FLAG_NO_ENTER_ACTION = 0x40000000
    private const val IME_ACTION_GO = 2
    private const val IME_ACTION_SEARCH = 3
    private const val IME_ACTION_SEND = 4
    private const val IME_ACTION_NEXT = 5
    private const val IME_ACTION_DONE = 6

    @Volatile
    private var activeInstance: AndroidHostImeService? = null

    @Volatile
    private var caretListener: ((HostCaretSnapshot) -> Unit)? = null

    @Volatile
    private var imeToggleListener: ((DirectStreamProtocol.HostImeInputMode) -> Unit)? = null

    @Volatile
    private var imeVisibilityListener: ((Boolean) -> Unit)? = null

    @Volatile
    private var inputViewShownFlag: Boolean = false

    @Volatile
    private var lastValidCaretAtMs: Long = 0L

    @Volatile
    private var controllerImeState: DirectStreamProtocol.HostImeState = DirectStreamProtocol.HostImeState()

    private val mainHandler by lazy(LazyThreadSafetyMode.SYNCHRONIZED) {
      Handler(Looper.getMainLooper())
    }

    internal fun resolveControllerImeBadgeLabel(state: DirectStreamProtocol.HostImeState): String? =
      when (state.mode) {
        DirectStreamProtocol.HostImeInputMode.CHINESE -> "中"
        DirectStreamProtocol.HostImeInputMode.ENGLISH -> "英"
        DirectStreamProtocol.HostImeInputMode.UNKNOWN -> null
      }

    fun updateControllerImeState(state: DirectStreamProtocol.HostImeState) {
      controllerImeState = state
      mainHandler.post {
        activeInstance?.applyControllerImeState(state)
      }
    }

    fun setCaretListener(listener: ((HostCaretSnapshot) -> Unit)?) {
      caretListener = listener
    }

    fun setImeToggleRequestListener(listener: ((DirectStreamProtocol.HostImeInputMode) -> Unit)?) {
      imeToggleListener = listener
    }

    fun isInputViewShownNow(): Boolean = inputViewShownFlag

    fun setImeVisibilityListener(listener: ((Boolean) -> Unit)?) {
      imeVisibilityListener = listener
    }

    private fun updateInputViewShown(shown: Boolean) {
      if (inputViewShownFlag != shown) {
        inputViewShownFlag = shown
        imeVisibilityListener?.invoke(shown)
      }
    }

    fun showInputMethodPickerFromIme(): Boolean {
      val svc = activeInstance ?: return false
      if (!isImeSelected(svc)) return false
      return runSyncOnMain {
        val imm = svc.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
          ?: return@runSyncOnMain false
        imm.showInputMethodPicker()
        true
      }
    }

    fun hasRecentValidCaret(withinMs: Long = 600L): Boolean {
      val last = lastValidCaretAtMs
      if (last <= 0L) return false
      val delta = SystemClock.uptimeMillis() - last
      return delta in 0L..withinMs
    }

    internal fun sanitizeCaretSnapshot(
      x: Float,
      topY: Float,
      bottomY: Float,
      dispW: Int,
      dispH: Int,
    ): HostCaretSnapshot? {
      if (dispW <= 0 || dispH <= 0) return null
      if (!x.isFinite() || !topY.isFinite() || !bottomY.isFinite()) return null
      val clampedX = x.coerceIn(0f, dispW.toFloat())
      val clampedTop = topY.coerceIn(0f, (dispH - 1).coerceAtLeast(0).toFloat())
      val rawHeight = bottomY - topY
      val maxH = (dispH * 0.25f).coerceAtLeast(48f)
      val clampedHeight = rawHeight.coerceIn(24f, maxH)
      return HostCaretSnapshot(valid = true, x = clampedX, y = clampedTop, height = clampedHeight)
    }

    internal fun computeImeBottomInsetPx(
      navBarInsetPx: Int,
      mandatoryGestureInsetPx: Int,
      navBarDimenPx: Int,
      isGestureNav: Boolean,
      systemExternalLiftPx: Int,
      density: Float,
    ): Int {
      val safeDensity = density.coerceAtLeast(1f)
      val compactMinPx = (6f * safeDensity + 0.5f).toInt()
      val gestureFallbackPx = (48f * safeDensity + 0.5f).toInt()
      val maxChinPx = (72f * safeDensity + 0.5f).toInt()
      val systemBottom = maxOf(navBarInsetPx.coerceAtLeast(0), mandatoryGestureInsetPx.coerceAtLeast(0))
      val desiredTotal = if (isGestureNav) {
        val chin = if (navBarDimenPx > 0) navBarDimenPx else gestureFallbackPx
        maxOf(systemBottom, chin).coerceAtMost(maxChinPx)
      } else {
        if (systemBottom > 0) systemBottom.coerceAtMost(maxChinPx) else 0
      }
      if (desiredTotal <= 0) return compactMinPx
      val remaining = desiredTotal - systemExternalLiftPx.coerceAtLeast(0)
      return maxOf(remaining, compactMinPx)
    }

    internal fun matchesImeComponentId(
      rawId: String?,
      packageName: String,
      serviceClassName: String,
    ): Boolean {
      val clean = rawId?.trim().orEmpty()
      if (clean.isEmpty() || packageName.isBlank() || serviceClassName.isBlank()) return false
      val slashIdx = clean.indexOf('/')
      if (slashIdx <= 0 || slashIdx >= clean.length - 1) return false
      val pkg = clean.substring(0, slashIdx)
      if (pkg != packageName) return false
      val cls = clean.substring(slashIdx + 1)
      if (cls == serviceClassName) return true
      val prefix = "$packageName."
      return serviceClassName.startsWith(prefix) && cls == serviceClassName.substring(packageName.length)
    }

    internal fun resolveImeEnterAction(imeOptions: Int): Int? {
      if ((imeOptions and IME_FLAG_NO_ENTER_ACTION) != 0) return null
      return when (val action = imeOptions and IME_MASK_ACTION) {
        IME_ACTION_GO,
        IME_ACTION_SEARCH,
        IME_ACTION_SEND,
        IME_ACTION_NEXT,
        IME_ACTION_DONE,
        -> action
        else -> null
      }
    }

    fun isImeEnabled(context: Context): Boolean {
      val pkg = context.packageName
      val cls = AndroidHostImeService::class.java.name
      val imm = context.applicationContext.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      val fromImm = runCatching {
        imm?.enabledInputMethodList?.any { info -> matchesImeComponentId(info.id, pkg, cls) } == true
      }.getOrNull()
      if (fromImm == true) return true

      val rawEnabled = runCatching {
        Settings.Secure.getString(context.contentResolver, Settings.Secure.ENABLED_INPUT_METHODS)
      }.getOrNull().orEmpty()
      if (rawEnabled.isBlank()) return fromImm == true
      return rawEnabled.split(':').any { entry -> matchesImeComponentId(entry, pkg, cls) }
    }

    internal fun resolveRestoreTargetImeId(
      preferredImeId: String?,
      enabledImeIds: List<String>,
      packageName: String,
      serviceClassName: String,
    ): String? {
      val cleanPreferred = preferredImeId?.trim().orEmpty()
      if (cleanPreferred.isNotEmpty() && !matchesImeComponentId(cleanPreferred, packageName, serviceClassName)) {
        val matched = enabledImeIds.firstOrNull { it.trim() == cleanPreferred }
        if (matched != null) return matched.trim()
        if (enabledImeIds.isEmpty()) return cleanPreferred
      }
      return enabledImeIds
        .map { it.trim() }
        .firstOrNull { it.isNotEmpty() && !matchesImeComponentId(it, packageName, serviceClassName) }
    }

    fun recordCurrentNonLdqImeIfApplicable(context: Context) {
      val current = runCatching {
        Settings.Secure.getString(context.contentResolver, Settings.Secure.DEFAULT_INPUT_METHOD)
      }.getOrNull()?.trim().orEmpty()
      if (current.isNotEmpty() &&
        !matchesImeComponentId(current, context.packageName, AndroidHostImeService::class.java.name)
      ) {
        AndroidHostPreferences.saveLastNonLdqImeId(context, current)
      }
    }

    fun isImeSelected(context: Context): Boolean {
      val current = runCatching {
        Settings.Secure.getString(context.contentResolver, Settings.Secure.DEFAULT_INPUT_METHOD)
      }.getOrNull()
      return matchesImeComponentId(current, context.packageName, AndroidHostImeService::class.java.name)
    }

    fun restorePreviousInputMethod(context: Context): Boolean {
      if (!isImeSelected(context)) return false
      val svc = activeInstance ?: return false

      val appCtx = context.applicationContext
      val imm = appCtx.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      val fromImm = runCatching {
        imm?.enabledInputMethodList?.mapNotNull { it.id }.orEmpty()
      }.getOrDefault(emptyList())
      val enabledIds = if (fromImm.isNotEmpty()) {
        fromImm
      } else {
        runCatching {
          Settings.Secure.getString(appCtx.contentResolver, Settings.Secure.ENABLED_INPUT_METHODS)
            .orEmpty()
            .split(':')
        }.getOrDefault(emptyList())
      }
      val savedId = AndroidHostPreferences.loadLastNonLdqImeId(appCtx)
      val fallbackId = resolveRestoreTargetImeId(
        preferredImeId = savedId,
        enabledImeIds = enabledIds,
        packageName = appCtx.packageName,
        serviceClassName = AndroidHostImeService::class.java.name,
      )

      return runSyncOnMain {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
          val switchedPrev = runCatching { svc.switchToPreviousInputMethod() }.getOrDefault(false)
          if (switchedPrev) {
            Log.i("AndroidHostIme", "Restored previous IME via switchToPreviousInputMethod")
            return@runSyncOnMain true
          }
        }
        if (fallbackId != null) {
          val switchedExplicit = runCatching {
            svc.switchInputMethod(fallbackId)
            true
          }.getOrDefault(false)
          if (switchedExplicit) {
            Log.i("AndroidHostIme", "Restored previous IME via switchInputMethod($fallbackId)")
            return@runSyncOnMain true
          }
        }
        false
      }
    }

    fun commitText(text: String): Boolean {
      val svc = activeInstance ?: return false
      if (text.isEmpty()) return true
      return runSyncOnMain {
        val ic = svc.currentInputConnection ?: return@runSyncOnMain false
        ic.commitText(text, 1)
      }
    }

    fun performBackspace(): Boolean {
      val svc = activeInstance ?: return false
      return runSyncOnMain {
        val ic = svc.currentInputConnection ?: return@runSyncOnMain false
        val selected = runCatching { ic.getSelectedText(0) }.getOrNull()
        if (!selected.isNullOrEmpty() && ic.commitText("", 1)) {
          return@runSyncOnMain true
        }
        sendKeyDownUp(ic, KeyEvent.KEYCODE_DEL, 0) || ic.deleteSurroundingText(1, 0)
      }
    }

    fun performImeEnter(): Boolean {
      val svc = activeInstance ?: return false
      return runSyncOnMain {
        val ic = svc.currentInputConnection ?: return@runSyncOnMain false
        val action = resolveImeEnterAction(svc.currentInputEditorInfo?.imeOptions ?: 0)
        if (action != null && ic.performEditorAction(action)) {
          return@runSyncOnMain true
        }
        sendKeyDownUp(ic, KeyEvent.KEYCODE_ENTER, 0)
      }
    }

    fun performKeyCode(keyCode: Int, metaState: Int = 0): Boolean {
      val svc = activeInstance ?: return false
      return runSyncOnMain {
        val ic = svc.currentInputConnection ?: return@runSyncOnMain false
        sendKeyDownUp(ic, keyCode, metaState)
      }
    }

    fun performContextMenuAction(actionId: Int): Boolean {
      val svc = activeInstance ?: return false
      return runSyncOnMain {
        val ic = svc.currentInputConnection ?: return@runSyncOnMain false
        ic.performContextMenuAction(actionId)
      }
    }

    private fun sendKeyDownUp(ic: InputConnection, keyCode: Int, metaState: Int): Boolean {
      val now = SystemClock.uptimeMillis()
      val down = KeyEvent(now, now, KeyEvent.ACTION_DOWN, keyCode, 0, metaState)
      val up = KeyEvent(now, now, KeyEvent.ACTION_UP, keyCode, 0, metaState)
      return ic.sendKeyEvent(down) && ic.sendKeyEvent(up)
    }

    private fun runSyncOnMain(block: () -> Boolean): Boolean {
      if (Looper.myLooper() == Looper.getMainLooper()) {
        return runCatching { block() }.getOrDefault(false)
      }
      var result = false
      val latch = CountDownLatch(1)
      mainHandler.post {
        try {
          result = runCatching { block() }.getOrDefault(false)
        } finally {
          latch.countDown()
        }
      }
      latch.await(200L, TimeUnit.MILLISECONDS)
      return result
    }
  }
}
