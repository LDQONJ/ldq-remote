package com.ldq.rdp.input

import android.accessibilityservice.AccessibilityService
import android.content.ComponentName
import android.content.Context
import android.os.Build
import android.provider.Settings
import android.text.TextUtils
import android.util.Log
import android.view.InputDevice
import android.view.KeyEvent
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo

data class WindowFocusSnapshot(
  val isFocused: Boolean,
  val isApplicationWindow: Boolean,
  val packageName: String?,
)

object WindowFocusEvaluator {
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

  override fun onServiceConnected() {
    super.onServiceConnected()
    RdpInputSessionBridge.setAccessibilityServiceRunning(true)
    refreshRdpWindowFocus()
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

  override fun onDestroy() {
    RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    RdpInputSessionBridge.updateAccessibilityWindowFocus(false)
    super.onDestroy()
  }

  private fun refreshRdpWindowFocus(): Boolean {
    val snapshots = runCatching { captureWindowSnapshots() }.getOrElse { emptyList() }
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

  private fun captureWindowSnapshots(): List<WindowFocusSnapshot> {
    val currentWindows = windows ?: return emptyList()
    val activeFallbackPkg by lazy(LazyThreadSafetyMode.NONE) {
      readRootPackageName(runCatching { rootInActiveWindow }.getOrNull())
    }
    return currentWindows.map { win ->
      val focused = win.isFocused
      val isApp = win.type == AccessibilityWindowInfo.TYPE_APPLICATION
      val isActive = win.isActive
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
    fun isServiceEnabled(context: Context): Boolean {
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

    fun isSamsungMultiControlEnabled(context: Context): Boolean {
      return runCatching {
        Settings.System.getInt(context.contentResolver, "multi_control_enabled", 0) == 1
      }.getOrDefault(false)
    }
  }
}
