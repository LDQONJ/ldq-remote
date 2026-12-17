package com.ldq.rdp.input

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.AccessibilityServiceInfo
import android.accessibilityservice.GestureDescription
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Path
import android.graphics.Rect
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.text.TextUtils
import android.util.Log
import android.view.InputDevice
import android.view.KeyEvent
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityManager
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo
import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

data class ContinuedTouchStrokeSpec(
  val pointerId: Int,
  val prevHandle: Any?,
  val fromX: Float,
  val fromY: Float,
  val toX: Float,
  val toY: Float,
  val willContinue: Boolean,
)

data class WindowFocusSnapshot(
  val isFocused: Boolean,
  val isApplicationWindow: Boolean,
  val packageName: String?,
)

object WindowFocusEvaluator {
  fun isVisibleInputMethodWindowBounds(
    isInputMethodType: Boolean,
    left: Int,
    top: Int,
    right: Int,
    bottom: Int,
    displayWidth: Int,
    displayHeight: Int,
  ): Boolean {
    if (!isInputMethodType) return false
    if (right <= left || bottom <= top) return false
    if (displayWidth <= 0 || displayHeight <= 0) return true
    return left < displayWidth && right > 0 && top < displayHeight && bottom > 0
  }

  /**
   * Returns true only when Android's focused interactive window(s) all belong to [ownPackageName].
   * Freeform pop-up windows, IMEs, notification shades, or secure overlays cause this to return false.
   */
  fun isRdpWindowFocused(
    ownPackageName: String,
    windows: List<WindowFocusSnapshot>,
    fallbackActivePackage: String? = null,
  ): Boolean {
    val focusedWindows = windows.filter { it.isFocused }
    if (focusedWindows.isEmpty()) {
      return fallbackActivePackage == ownPackageName
    }
    return focusedWindows.all { it.isApplicationWindow && it.packageName == ownPackageName }
  }
}

/**
 * Intercepts global system keyboard shortcuts (Win, Alt+Tab, Esc, etc.) before Android's
 * window manager handles them, strictly while [com.ldq.rdp.ui.session.RemoteSessionActivity]
 * is both window-focused in-process and the top focused OS window.
 */
class RdpAccessibilityService : AccessibilityService() {

  @Volatile private var lastLoggedFocusState: Boolean? = null
  @Volatile private var lastImeWindowVisible: Boolean? = null

  override fun onServiceConnected() {
    super.onServiceConnected()
    activeInstance = this
    RdpInputSessionBridge.setAccessibilityServiceRunning(true)
    refreshRdpWindowFocus()
    AndroidHostCoordinator.refreshCapabilities(applicationContext)
  }

  override fun onAccessibilityEvent(event: AccessibilityEvent?) {
    val type = event?.eventType ?: return
    if (
      type == AccessibilityEvent.TYPE_WINDOWS_CHANGED ||
        type == AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED
    ) {
      refreshRdpWindowFocus()
    }
  }

  override fun onInterrupt() {
    RdpInputSessionBridge.releaseAllModifiers()
  }

  override fun onKeyEvent(event: KeyEvent): Boolean {
    if (!RdpInputSessionBridge.hasActiveInterceptSession()) {
      return false
    }

    // Only intercept physical/external keyboards; let soft IME and hardware volume/power pass.
    val isKeyboardSource = (event.source and InputDevice.SOURCE_KEYBOARD) != 0
    if (!isKeyboardSource) {
      return false
    }
    if (event.device?.isVirtual == true) {
      return false
    }

    // Refresh synchronously against AccessibilityManagerService so keys pressed right after
    // tapping a pop-up / freeform window never race ahead of TYPE_WINDOWS_CHANGED.
    val osFocused = refreshRdpWindowFocus()
    if (!osFocused || !RdpInputSessionBridge.shouldAccessibilityIntercept()) {
      return RdpInputSessionBridge.consumeTrackedKeyUpIfHeld(event)
    }

    return RdpInputSessionBridge.handlePhysicalKeyEvent(event, sourceTag = "A11y")
  }

  override fun onUnbind(intent: Intent?): Boolean {
    if (activeInstance === this) {
      activeInstance = null
    }
    updateImeWindowVisible(false)
    RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    RdpInputSessionBridge.updateAccessibilityWindowFocus(false)
    AndroidHostCoordinator.refreshCapabilities(applicationContext)
    return super.onUnbind(intent)
  }

  override fun onDestroy() {
    if (activeInstance === this) {
      activeInstance = null
    }
    updateImeWindowVisible(false)
    RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    RdpInputSessionBridge.updateAccessibilityWindowFocus(false)
    AndroidHostCoordinator.refreshCapabilities(applicationContext)
    super.onDestroy()
  }

  private fun updateImeWindowVisible(visible: Boolean) {
    imeWindowVisible = visible
    if (lastImeWindowVisible != visible) {
      lastImeWindowVisible = visible
      imeVisibilityListener?.invoke(visible)
    }
  }

  private fun queryDefaultDisplayBounds(): Pair<Int, Int> {
    val dm = resources.displayMetrics
    val display = (getSystemService(Context.DISPLAY_SERVICE) as? android.hardware.display.DisplayManager)
      ?.getDisplay(android.view.Display.DEFAULT_DISPLAY)
    if (display != null) {
      val real = android.util.DisplayMetrics()
      @Suppress("DEPRECATION")
      display.getRealMetrics(real)
      if (real.widthPixels > 0 && real.heightPixels > 0) {
        return real.widthPixels to real.heightPixels
      }
    }
    return dm.widthPixels to dm.heightPixels
  }

  private fun refreshRdpWindowFocus(): Boolean {
    val (snapshots, imeVisible) = runCatching { captureWindowSnapshotsAndIme() }
      .getOrElse { emptyList<WindowFocusSnapshot>() to false }
    updateImeWindowVisible(imeVisible)
    val fallbackPkg = if (snapshots.none { it.isFocused }) {
      readRootPackageName(runCatching { rootInActiveWindow }.getOrNull())
    } else {
      null
    }
    val focusedRdp = WindowFocusEvaluator.isRdpWindowFocused(
      ownPackageName = packageName,
      windows = snapshots,
      fallbackActivePackage = fallbackPkg,
    )
    RdpInputSessionBridge.updateAccessibilityWindowFocus(focusedRdp)
    if (lastLoggedFocusState != focusedRdp) {
      lastLoggedFocusState = focusedRdp
      val focusedSummary = snapshots
        .filter { it.isFocused }
        .joinToString { "${it.packageName ?: "<null>"}(app=${it.isApplicationWindow})" }
      Log.i("RdpA11yFocus", "focusedRdp=$focusedRdp focused=[$focusedSummary] fallback=$fallbackPkg")
    }
    return focusedRdp
  }

  private fun captureWindowSnapshotsAndIme(): Pair<List<WindowFocusSnapshot>, Boolean> {
    val currentWindows = windows ?: return emptyList<WindowFocusSnapshot>() to false
    val (dispW, dispH) = queryDefaultDisplayBounds()
    val bounds = Rect()
    var imeVisible = false
    val activeFallbackPkg by lazy(LazyThreadSafetyMode.NONE) {
      readRootPackageName(runCatching { rootInActiveWindow }.getOrNull())
    }
    val snapshots = currentWindows.map { win ->
      val focused = win.isFocused
      val isApp = win.type == AccessibilityWindowInfo.TYPE_APPLICATION
      val isActive = win.isActive
      if (!imeVisible && win.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD) {
        win.getBoundsInScreen(bounds)
        if (WindowFocusEvaluator.isVisibleInputMethodWindowBounds(
            isInputMethodType = true,
            left = bounds.left,
            top = bounds.top,
            right = bounds.right,
            bottom = bounds.bottom,
            displayWidth = dispW,
            displayHeight = dispH,
          )
        ) {
          imeVisible = true
        }
      }
      val pkg = if (focused) {
        readRootPackageName(runCatching { win.root }.getOrNull())
          ?: if (isApp && isActive) activeFallbackPkg else null
      } else {
        null
      }
      recycleWindowIfNeeded(win)
      WindowFocusSnapshot(
        isFocused = focused,
        isApplicationWindow = isApp,
        packageName = pkg,
      )
    }
    return snapshots to imeVisible
  }

  @Suppress("DEPRECATION")
  private fun readRootPackageName(node: AccessibilityNodeInfo?): String? {
    if (node == null) return null
    return try {
      node.packageName?.toString()
    } finally {
      if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
        runCatching { node.recycle() }
      }
    }
  }

  @Suppress("DEPRECATION")
  private fun recycleWindowIfNeeded(win: AccessibilityWindowInfo) {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      runCatching { win.recycle() }
    }
  }

  companion object {
    private const val TAG_HOST_A11Y = "RdpHostA11y"

    @Volatile
    private var activeInstance: RdpAccessibilityService? = null

    @Volatile
    private var lastNoEditableLogAtMs: Long = 0L

    @Volatile
    private var imeWindowVisible: Boolean = false

    @Volatile
    private var imeVisibilityListener: ((Boolean) -> Unit)? = null

    private val mainHandler = Handler(Looper.getMainLooper())

    fun isImeWindowVisible(): Boolean = imeWindowVisible

    fun setImeVisibilityListener(listener: ((Boolean) -> Unit)?) {
      imeVisibilityListener = listener
    }

    fun startActivitySafely(intent: Intent, options: Bundle? = null): Boolean {
      val svc = activeInstance ?: return false
      return runCatching {
        if (options != null) {
          svc.startActivity(intent, options)
        } else {
          svc.startActivity(intent)
        }
        true
      }.getOrDefault(false)
    }

    fun isServiceEnabledInSettings(context: Context): Boolean {
      val a11yMasterOn = runCatching {
        Settings.Secure.getInt(
          context.contentResolver,
          Settings.Secure.ACCESSIBILITY_ENABLED,
          0,
        ) == 1
      }.getOrDefault(false)
      if (!a11yMasterOn) return false

      val expectedComponent = ComponentName(context, RdpAccessibilityService::class.java).flattenToString()
      val enabledServices = Settings.Secure.getString(
        context.contentResolver,
        Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES,
      ) ?: return false

      val splitter = TextUtils.SimpleStringSplitter(':')
      splitter.setString(enabledServices)
      while (splitter.hasNext()) {
        if (splitter.next().equals(expectedComponent, ignoreCase = true)) {
          return true
        }
      }
      return false
    }

    fun isServiceBoundInSystem(context: Context): Boolean {
      val appCtx = context.applicationContext
      val am = appCtx.getSystemService(Context.ACCESSIBILITY_SERVICE) as? AccessibilityManager ?: return false
      if (!am.isEnabled) return false
      val expected = ComponentName(appCtx, RdpAccessibilityService::class.java)
      val flat = expected.flattenToString()
      val shortFlat = expected.flattenToShortString()
      return runCatching {
        am.getEnabledAccessibilityServiceList(AccessibilityServiceInfo.FEEDBACK_ALL_MASK).any { info ->
          val si = info.resolveInfo?.serviceInfo
          (si != null && si.packageName == expected.packageName && si.name == expected.className) ||
            info.id.equals(flat, ignoreCase = true) ||
            info.id.equals(shortFlat, ignoreCase = true)
        }
      }.getOrDefault(false)
    }

    /**
     * Returns true only when accessibility is enabled in system settings AND the service is
     * actively bound (not sitting in system `Crashed services` after a background/MARs kill).
     */
    fun isServiceEnabled(context: Context): Boolean =
      isServiceEnabledInSettings(context) && (isGestureControlReady() || isServiceBoundInSystem(context))

    fun isSamsungMultiControlEnabled(context: Context): Boolean {
      return runCatching {
        Settings.System.getInt(context.contentResolver, "multi_control_enabled", 0) == 1
      }.getOrDefault(false)
    }

    fun isGestureControlReady(): Boolean = activeInstance != null

    fun performTap(x: Float, y: Float, durationMs: Long = 50L): Boolean =
      performStroke(listOf(x to y), durationMs)

    fun performStroke(
      points: List<Pair<Float, Float>>,
      durationMs: Long,
    ): Boolean {
      val svc = activeInstance ?: return false
      if (points.isEmpty()) return false
      val path = buildPath(points) ?: return false
      val safeDur = durationMs.coerceIn(25L, 2000L)
      val stroke = GestureDescription.StrokeDescription(path, 0L, safeDur)
      val gesture = GestureDescription.Builder().addStroke(stroke).build()
      return dispatchOnMain(svc, gesture)
    }

    fun startContinuedStroke(
      fromX: Float,
      fromY: Float,
      toX: Float,
      toY: Float,
      durationMs: Long,
      onDone: (completed: Boolean, stroke: GestureDescription.StrokeDescription) -> Unit,
    ): Boolean {
      val svc = activeInstance ?: return false
      val pts = if (fromX == toX && fromY == toY) listOf(fromX to fromY) else listOf(fromX to fromY, toX to toY)
      val path = buildPath(pts) ?: return false
      val stroke = GestureDescription.StrokeDescription(path, 0L, durationMs.coerceIn(10L, 400L), true)
      val gesture = GestureDescription.Builder().addStroke(stroke).build()
      return dispatchAsyncOnMain(svc, gesture) { completed ->
        onDone(completed, stroke)
      }
    }

    fun continueContinuedStroke(
      prevStroke: GestureDescription.StrokeDescription,
      fromX: Float,
      fromY: Float,
      toX: Float,
      toY: Float,
      durationMs: Long,
      willContinue: Boolean,
      onDone: (completed: Boolean, stroke: GestureDescription.StrokeDescription) -> Unit,
    ): Boolean {
      val svc = activeInstance ?: return false
      val path = buildPath(listOf(fromX to fromY, toX to toY)) ?: return false
      val nextStroke = prevStroke.continueStroke(path, 0L, durationMs.coerceIn(1L, 400L), willContinue)
      val gesture = GestureDescription.Builder().addStroke(nextStroke).build()
      return dispatchAsyncOnMain(svc, gesture) { completed ->
        onDone(completed, nextStroke)
      }
    }

    fun dispatchContinuedTouchStep(
      strokes: List<ContinuedTouchStrokeSpec>,
      durationMs: Long,
      onDone: (completed: Boolean, handles: Map<Int, Any>) -> Unit,
    ): Boolean {
      val svc = activeInstance ?: return false
      if (strokes.isEmpty()) return false
      val safeDur = durationMs.coerceIn(1L, 400L)
      val builder = GestureDescription.Builder()
      val nextHandles = LinkedHashMap<Int, Any>()
      var added = 0
      for (spec in strokes.take(10)) {
        val pts = if (spec.fromX == spec.toX && spec.fromY == spec.toY) {
          listOf(spec.fromX to spec.fromY)
        } else {
          listOf(spec.fromX to spec.fromY, spec.toX to spec.toY)
        }
        val path = buildPath(pts) ?: continue
        val stroke = runCatching {
          val prev = spec.prevHandle as? GestureDescription.StrokeDescription
          if (prev != null) {
            prev.continueStroke(path, 0L, safeDur, spec.willContinue)
          } else {
            GestureDescription.StrokeDescription(path, 0L, safeDur, spec.willContinue)
          }
        }.getOrNull() ?: continue
        builder.addStroke(stroke)
        if (spec.willContinue) {
          nextHandles[spec.pointerId] = stroke
        }
        added++
      }
      if (added == 0) return false
      val gesture = runCatching { builder.build() }.getOrNull() ?: return false
      return dispatchAsyncOnMain(svc, gesture) { completed ->
        onDone(completed, if (completed) nextHandles else emptyMap())
      }
    }

    fun performMultiTouchGesture(
      strokes: List<Pair<List<Pair<Float, Float>>, Long>>,
    ): Boolean {
      val svc = activeInstance ?: return false
      if (strokes.isEmpty()) return false
      val builder = GestureDescription.Builder()
      var added = 0
      for ((pts, dur) in strokes.take(10)) {
        val path = buildPath(pts) ?: continue
        val safeDur = dur.coerceIn(30L, 1200L)
        builder.addStroke(GestureDescription.StrokeDescription(path, 0L, safeDur))
        added++
      }
      if (added == 0) return false
      return dispatchOnMain(svc, builder.build())
    }

    fun performAndroidNavAction(action: Int): Boolean {
      val svc = activeInstance ?: return false
      val globalAction = when (action) {
        DirectStreamProtocol.SPECIAL_ANDROID_BACK -> GLOBAL_ACTION_BACK
        DirectStreamProtocol.SPECIAL_ANDROID_HOME,
        DirectStreamProtocol.SPECIAL_WIN_TAP -> GLOBAL_ACTION_HOME
        DirectStreamProtocol.SPECIAL_ANDROID_RECENTS -> GLOBAL_ACTION_RECENTS
        DirectStreamProtocol.SPECIAL_ANDROID_LOCK_SCREEN -> {
          if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) GLOBAL_ACTION_LOCK_SCREEN else return false
        }
        DirectStreamProtocol.SPECIAL_ANDROID_NOTIFICATIONS -> GLOBAL_ACTION_NOTIFICATIONS
        else -> return false
      }
      return runSyncOnMain { svc.performGlobalAction(globalAction) }
    }

    fun injectText(
      text: String,
      beforeClipboardFallback: ((String) -> Unit)? = null,
    ): Boolean {
      val svc = activeInstance ?: return false
      if (text.isEmpty()) return true
      return runSyncOnMain {
        val target = findEditableInputNode(svc)
        try {
          if (target == null) {
            logNoEditableInputOnce()
            return@runSyncOnMain false
          }
          val existingRaw = target.text?.toString().orEmpty()
          val existing = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && target.isShowingHintText) {
            ""
          } else {
            existingRaw
          }
          val selStart = target.textSelectionStart.takeIf { it in 0..existing.length } ?: existing.length
          val selEnd = target.textSelectionEnd.takeIf { it in selStart..existing.length } ?: selStart
          val updated = buildString(existing.length + text.length) {
            append(existing, 0, selStart)
            append(text)
            append(existing, selEnd, existing.length)
          }
          val args = Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, updated)
          }
          if (target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) {
            val newCursor = (selStart + text.length).coerceIn(0, updated.length)
            val selArgs = Bundle().apply {
              putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, newCursor)
              putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, newCursor)
            }
            target.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, selArgs)
            return@runSyncOnMain true
          }
          val cm = svc.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
          if (cm != null) {
            beforeClipboardFallback?.invoke(text)
            cm.setPrimaryClip(ClipData.newPlainText("remote-input", text))
            return@runSyncOnMain target.performAction(AccessibilityNodeInfo.ACTION_PASTE)
          }
          false
        } catch (t: Throwable) {
          Log.w(TAG_HOST_A11Y, "injectText failed: ${t.message}")
          false
        } finally {
          if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            runCatching { target?.recycle() }
          }
        }
      }
    }

    fun performBackspace(): Boolean {
      val svc = activeInstance ?: return false
      return runSyncOnMain {
        val target = findEditableInputNode(svc)
        try {
          if (target == null) {
            logNoEditableInputOnce()
            return@runSyncOnMain false
          }
          val existing = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && target.isShowingHintText) {
            ""
          } else {
            target.text?.toString().orEmpty()
          }
          if (existing.isEmpty()) return@runSyncOnMain false
          val selStart = target.textSelectionStart.takeIf { it in 0..existing.length } ?: existing.length
          val selEnd = target.textSelectionEnd.takeIf { it in selStart..existing.length } ?: selStart
          val (delFrom, delTo) = if (selEnd > selStart) {
            selStart to selEnd
          } else if (selStart > 0) {
            val prevOffset = Character.offsetByCodePoints(existing, selStart, -1)
            prevOffset to selStart
          } else {
            return@runSyncOnMain false
          }
          val updated = existing.removeRange(delFrom, delTo)
          val args = Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, updated)
          }
          if (!target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) {
            return@runSyncOnMain false
          }
          val selArgs = Bundle().apply {
            putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, delFrom)
            putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, delFrom)
          }
          target.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, selArgs)
          true
        } catch (t: Throwable) {
          Log.w(TAG_HOST_A11Y, "performBackspace failed: ${t.message}")
          false
        } finally {
          if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            runCatching { target?.recycle() }
          }
        }
      }
    }

    fun performImeEnter(): Boolean {
      val svc = activeInstance ?: return false
      if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return false
      return runSyncOnMain {
        val target = findEditableInputNode(svc)
        try {
          if (target == null) {
            logNoEditableInputOnce()
            return@runSyncOnMain false
          }
          target.performAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_IME_ENTER.id) == true
        } finally {
          if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            runCatching { target?.recycle() }
          }
        }
      }
    }

    fun getFocusedEditableBoundsInScreen(): Rect? {
      val svc = activeInstance ?: return null
      var bounds: Rect? = null
      runSyncOnMain {
        val target = findEditableInputNode(svc)
        try {
          if (target == null) return@runSyncOnMain false
          val r = Rect()
          target.getBoundsInScreen(r)
          if (!r.isEmpty) {
            bounds = r
            true
          } else {
            false
          }
        } finally {
          recycleNodeCompat(target)
        }
      }
      return bounds
    }

    private fun logNoEditableInputOnce() {
      val now = System.currentTimeMillis()
      if (now - lastNoEditableLogAtMs >= 5000L) {
        lastNoEditableLogAtMs = now
        Log.d(
          TAG_HOST_A11Y,
          "未获取到可编辑无障碍节点（目标应用可能开启了无障碍隐私保护，建议在系统输入法中切换到「LDQ远程输入法」）",
        )
      }
    }

    @Suppress("DEPRECATION")
    private fun recycleNodeCompat(node: AccessibilityNodeInfo?) {
      if (node != null && Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
        runCatching { node.recycle() }
      }
    }

    @Suppress("DEPRECATION")
    private fun recycleWindowCompat(win: AccessibilityWindowInfo) {
      if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
        runCatching { win.recycle() }
      }
    }

    private fun findEditableFocusInRoot(root: AccessibilityNodeInfo?): AccessibilityNodeInfo? {
      if (root == null) return null
      val focused = runCatching { root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT) }.getOrNull()
      if (focused != null && focused.isEditable) {
        return focused
      }
      recycleNodeCompat(focused)
      return null
    }

    private fun findEditableInputNode(svc: RdpAccessibilityService): AccessibilityNodeInfo? {
      val serviceFocused = runCatching { svc.findFocus(AccessibilityNodeInfo.FOCUS_INPUT) }.getOrNull()
      if (serviceFocused != null && serviceFocused.isEditable) {
        return serviceFocused
      }
      recycleNodeCompat(serviceFocused)

      val activeRoot = runCatching { svc.rootInActiveWindow }.getOrNull()
      val activeEditable = findEditableFocusInRoot(activeRoot)
      recycleNodeCompat(activeRoot)
      if (activeEditable != null) {
        return activeEditable
      }

      val winList = runCatching { svc.windows }.getOrNull().orEmpty()
      var result: AccessibilityNodeInfo? = null
      for (win in winList) {
        if (result == null && win.type == AccessibilityWindowInfo.TYPE_APPLICATION) {
          val winRoot = runCatching { win.root }.getOrNull()
          result = findEditableFocusInRoot(winRoot)
          recycleNodeCompat(winRoot)
        }
        recycleWindowCompat(win)
      }
      return result
    }

    private fun buildPath(points: List<Pair<Float, Float>>): Path? {
      if (points.isEmpty()) return null
      val path = Path()
      val first = points.first()
      val sx = first.first.coerceAtLeast(0f)
      val sy = first.second.coerceAtLeast(0f)
      path.moveTo(sx, sy)
      if (points.size == 1) {
        path.lineTo(sx, sy)
        return path
      }
      for (i in 1 until points.size) {
        val p = points[i]
        path.lineTo(p.first.coerceAtLeast(0f), p.second.coerceAtLeast(0f))
      }
      return path
    }

    private fun dispatchOnMain(svc: RdpAccessibilityService, gesture: GestureDescription): Boolean {
      return runSyncOnMain {
        runCatching { svc.dispatchGesture(gesture, null, null) }.getOrDefault(false)
      }
    }

    private fun dispatchAsyncOnMain(
      svc: RdpAccessibilityService,
      gesture: GestureDescription,
      onDone: (Boolean) -> Unit,
    ): Boolean {
      val callback = object : GestureResultCallback() {
        override fun onCompleted(gestureDescription: GestureDescription?) {
          onDone(true)
        }

        override fun onCancelled(gestureDescription: GestureDescription?) {
          onDone(false)
        }
      }
      if (Looper.myLooper() == Looper.getMainLooper()) {
        return runCatching { svc.dispatchGesture(gesture, callback, mainHandler) }.getOrDefault(false)
      }
      mainHandler.post {
        val dispatched = runCatching { svc.dispatchGesture(gesture, callback, mainHandler) }.getOrDefault(false)
        if (!dispatched) {
          onDone(false)
        }
      }
      return true
    }

    private fun runSyncOnMain(block: () -> Boolean): Boolean {
      if (Looper.myLooper() == Looper.getMainLooper()) {
        return block()
      }
      var result = false
      val latch = CountDownLatch(1)
      mainHandler.post {
        try {
          result = block()
        } finally {
          latch.countDown()
        }
      }
      latch.await(200L, TimeUnit.MILLISECONDS)
      return result
    }
  }
}
