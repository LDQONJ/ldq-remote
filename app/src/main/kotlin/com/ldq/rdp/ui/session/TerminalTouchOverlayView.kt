package com.ldq.rdp.ui.session

import android.annotation.SuppressLint
import android.content.Context
import android.os.SystemClock
import android.util.Log
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.MotionEvent
import android.view.PointerIcon
import android.view.View
import android.view.ViewConfiguration
import androidx.compose.ui.geometry.Rect
import com.ldq.rdp.input.PhysicalTouchpadController
import com.ldq.rdp.input.PhysicalTouchpadGeometry
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.CursorVisualState
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Full-screen mouse, pointer-capture, and touchpad overlay covering the entire terminal window
 * (including Top Tab Bar, Floating Buttons, and Control Panel):
 * - When a physical mouse is connected and "沉浸式鼠标" is enabled, captures the pointer across
 *   the entire screen so there is zero Android OS cursor anywhere, moving seamlessly between the
 *   terminal canvas, Top Tab Bar (`+`, `×`, `▾`, tabs), Floating Buttons, and Control Panel.
 * - Clicks/drags/scrolls over the terminal canvas translate into xterm CSS coordinates (for TUI
 *   mouse tracking, text drag-selection, wheel scrolling, and right-click copy/paste).
 * - Clicks/drags/scrolls over native Compose UI chrome (tabs, buttons, control panel) are cleanly
 *   dispatched to the underlying Compose hierarchy while keeping the captured cursor intact.
 * - Finger touches inside the terminal canvas pass straight to [com.termux.view.TerminalView] in improved
 *   Android native touch mode (`DIRECT_TOUCH`) or drive [VirtualTouchpadController] in
 *   `FULLSCREEN_TOUCHPAD` mode; finger touches over UI chrome pass directly to Compose.
 */
@SuppressLint("ViewConstructor")
internal class TerminalTouchOverlayView(
  context: Context,
  private val overlayRegistry: OverlayBoundsRegistry,
  private val viewportBoundsProvider: () -> Rect,
  private val pointerController: PointerCaptureController,
  private val cursorOverlayProvider: () -> CursorOverlayView?,
  private val cssScaleProvider: () -> Float,
  private val onPointerMoveCss: (xCss: Float, yCss: Float, heldBtnCode: Int) -> Unit,
  private val onPointerButtonCss: (button: RdpMouseButton, isDown: Boolean, xCss: Float, yCss: Float) -> Unit,
  private val onPointerWheelCss: (xCss: Float, yCss: Float, deltaLines: Int) -> Unit,
  private val onShortcutAction: (VirtualTouchpadController.RemoteShortcut) -> Unit,
  private val onCursorInputSourceChanged: (suppressedByFinger: Boolean) -> Unit,
  private val onCaptureStateChanged: (Boolean) -> Unit,
  private val isControlPanelOpenProvider: () -> Boolean = { false },
  private val onDismissControlPanel: () -> Unit = {},
) : View(context), View.OnCapturedPointerListener {

  private var touchMode: TouchInputMode = TouchInputMode.DIRECT_TOUCH
  private var pointerCaptureEnabled: Boolean = true
  private var hasPhysicalMouse: Boolean = false
  private var captureSuspendedByOverlay: Boolean = false
  private var anyOnScreenKeyboardActive: Boolean = false
  private var userReleasedPointerCapture: Boolean = false
  private var shutdownRequested: Boolean = false
  private var pendingMouseRecapture: Boolean = false
  private var suppressReleasedMouseAction: Boolean = false
  private var pendingTouchRecapture: Boolean = false
  private var touchDownX: Float = 0f
  private var touchDownY: Float = 0f
  private val touchSlopPx: Float = ViewConfiguration.get(context).scaledTouchSlop.toFloat()

  private var fingerTouchpadActive: Boolean = false
  private var viewportHeldButtonMask: Int = 0
  private var suppressDismissButtonMask: Int = 0
  private var suppressDismissFingerUntilUp: Boolean = false
  private var syntheticUiButtonActive: Boolean = false
  private var syntheticUiDownTimeMs: Long = 0L
  private var forwardingSyntheticUiTouch: Boolean = false
  private var activeRealFingerTouchDown: Boolean = false
  private var inTouchOrMotionDispatchDepth: Int = 0
  private val syntheticUiQueue = ArrayDeque<PendingSyntheticUiEvent>()
  private var syntheticUiDrainScheduled: Boolean = false
  private var scrollLineRemainder: Float = 0f

  private sealed interface PendingSyntheticUiEvent {
    data class Motion(
      val action: Int,
      val downTime: Long,
      val eventTime: Long,
      val viewX: Int,
      val viewY: Int,
      val scheduleRecaptureAfterUp: Boolean,
    ) : PendingSyntheticUiEvent

    data class Scroll(
      val hScroll: Float,
      val vScroll: Float,
      val viewX: Int,
      val viewY: Int,
    ) : PendingSyntheticUiEvent
  }

  private val drainSyntheticUiRunnable = Runnable {
    drainSyntheticUiQueue()
  }
  private val windowLocation = IntArray(2)
  private val rootLocation = IntArray(2)

  private var cachedPhysicalTouchpadDeviceId: Int = Int.MIN_VALUE
  private var cachedPhysicalTouchpadSource: Int = 0
  private var cachedPhysicalTouchpadGeometry: PhysicalTouchpadGeometry = PhysicalTouchpadGeometry()

  private val effectiveCaptureEnabled: Boolean
    get() = pointerCaptureEnabled && hasPhysicalMouse

  private val touchpadTickRunnable = Runnable {
    touchpadController.onTick(System.currentTimeMillis())
  }
  private val physicalTouchpadTickRunnable = Runnable {
    physicalTouchpadController.onTick(System.currentTimeMillis())
  }

  private fun createSink(tickRunnable: Runnable): VirtualTouchpadController.ActionSink =
    object : VirtualTouchpadController.ActionSink {
      override fun moveCursor(x: Int, y: Int) {
        handleUnifiedCursorMove(x, y)
      }

      override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
        handleUnifiedCursorButton(button, isDown, x, y)
      }

      override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
        handleUnifiedCursorScroll(deltaX, deltaY, x, y)
      }

      override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
        onShortcutAction(shortcut)
      }

      override fun haptic(cue: VirtualTouchpadController.HapticCue) {
        val feedback = when (cue) {
          VirtualTouchpadController.HapticCue.TAP_CLICK -> return
          VirtualTouchpadController.HapticCue.DRAG_LOCK -> HapticFeedbackConstants.LONG_PRESS
          VirtualTouchpadController.HapticCue.MULTI_GESTURE -> HapticFeedbackConstants.VIRTUAL_KEY
        }
        performHapticFeedback(feedback)
      }

      override fun scheduleTick(delayMs: Long) {
        removeCallbacks(tickRunnable)
        postDelayed(tickRunnable, delayMs.coerceAtLeast(1L))
      }

      override fun cancelTick() {
        removeCallbacks(tickRunnable)
      }
    }

  private val touchpadController: VirtualTouchpadController = VirtualTouchpadController(
    pointerController = pointerController,
    sink = createSink(touchpadTickRunnable),
    touchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
    naturalScroll = true,
    density = resources.displayMetrics.density,
    threeFingerDrag = false,
    pointerAcceleration = false,
  )

  private val physicalTouchpadController: PhysicalTouchpadController = PhysicalTouchpadController(
    pointerController = pointerController,
    sink = createSink(physicalTouchpadTickRunnable),
    naturalScroll = true,
    threeFingerDrag = false,
    pointerAcceleration = false,
  )

  init {
    isFocusable = true
    isFocusableInTouchMode = true
    defaultFocusHighlightEnabled = false
    setWillNotDraw(true)
    setOnCapturedPointerListener(this)
  }

  fun updateConfig(
    mode: TouchInputMode,
    naturalScroll: Boolean,
    threeFingerDrag: Boolean,
    pointerAcceleration: Boolean,
    touchpadSensitivity: Float,
    usePointerCapture: Boolean,
    physicalMouseSensitivity: Float,
    physicalMouseConnected: Boolean,
  ) {
    touchMode = mode
    hasPhysicalMouse = physicalMouseConnected
    pointerController.touchpadSensitivity = touchpadSensitivity.coerceIn(0.2f, 2.5f)
    pointerController.sensitivity = physicalMouseSensitivity.coerceIn(0.2f, 2.5f)
    touchpadController.updateConfig(
      mode = TouchInputMode.FULLSCREEN_TOUCHPAD,
      naturalScroll = naturalScroll,
      density = resources.displayMetrics.density,
      threeFingerDrag = threeFingerDrag,
      pointerAcceleration = pointerAcceleration,
    )
    physicalTouchpadController.updateConfig(
      naturalScroll = naturalScroll,
      threeFingerDrag = threeFingerDrag,
      pointerAcceleration = pointerAcceleration,
    )
    if (mode != TouchInputMode.FULLSCREEN_TOUCHPAD) {
      touchpadController.reset()
      fingerTouchpadActive = false
      removeCallbacks(touchpadTickRunnable)
    }
    setPointerCaptureEnabled(usePointerCapture)
  }

  fun setPointerCaptureEnabled(enabled: Boolean) {
    val prevEffective = effectiveCaptureEnabled
    pointerCaptureEnabled = enabled
    val nextEffective = effectiveCaptureEnabled
    if (prevEffective == nextEffective) return
    userReleasedPointerCapture = false
    if (nextEffective && hasWindowFocus() && !captureSuspendedByOverlay && !anyOnScreenKeyboardActive) {
      requestFocus()
      requestPointerCapture()
    } else if (!nextEffective && hasPointerCapture()) {
      releasePointerCapture()
    }
  }

  fun setOverlaySuspended(suspended: Boolean) {
    if (captureSuspendedByOverlay == suspended) return
    captureSuspendedByOverlay = suspended
    if (suspended) {
      clearPendingRecaptureState()
      releaseSyntheticUiIfActive()
      if (hasPointerCapture()) {
        releasePointerCapture()
      }
    } else {
      post { requestPointerCaptureIfEligible("overlay_closed") }
    }
  }

  fun setAnyOnScreenKeyboardActive(active: Boolean) {
    if (anyOnScreenKeyboardActive == active) return
    anyOnScreenKeyboardActive = active
    if (active) {
      clearPendingRecaptureState()
      releaseSyntheticUiIfActive()
      if (hasPointerCapture()) {
        releasePointerCapture()
      }
    } else if (!captureSuspendedByOverlay) {
      post { requestPointerCaptureIfEligible("keyboard_closed") }
    }
  }

  fun isUserReleasedCapture(): Boolean = userReleasedPointerCapture

  fun releasePointerCaptureByUser(reason: String = "user") {
    userReleasedPointerCapture = true
    clearPendingRecaptureState()
    releaseSyntheticUiIfActive()
    Log.i("LdqTermPointer", "releasePointerCaptureByUser($reason) hasCapture=${hasPointerCapture()}")
    if (hasPointerCapture()) {
      releasePointerCapture()
    }
  }

  fun requestPointerCaptureIfEligible(reason: String = "eligible") {
    if (
      !shutdownRequested &&
      isAttachedToWindow &&
      effectiveCaptureEnabled &&
      hasWindowFocus() &&
      !userReleasedPointerCapture &&
      !captureSuspendedByOverlay &&
      !anyOnScreenKeyboardActive &&
      !hasPointerCapture()
    ) {
      Log.i("LdqTermPointer", "requestPointerCaptureIfEligible($reason)")
      requestFocus()
      requestPointerCapture()
    }
  }

  fun requestPointerCaptureByUser(reason: String = "user") {
    if (shutdownRequested || !isAttachedToWindow || captureSuspendedByOverlay) {
      clearPendingRecaptureState()
      return
    }
    userReleasedPointerCapture = false
    if (effectiveCaptureEnabled && hasWindowFocus() && !anyOnScreenKeyboardActive) {
      requestFocus()
      post {
        if (
          !shutdownRequested &&
          isAttachedToWindow &&
          effectiveCaptureEnabled &&
          hasWindowFocus() &&
          !anyOnScreenKeyboardActive &&
          !userReleasedPointerCapture &&
          !captureSuspendedByOverlay &&
          !hasPointerCapture()
        ) {
          requestFocus()
          requestPointerCapture()
        }
      }
    }
  }

  fun shutdownBeforeDetach() {
    if (shutdownRequested && !hasPointerCapture()) return
    shutdownRequested = true
    userReleasedPointerCapture = true
    clearPendingRecaptureState()
    handler?.removeCallbacksAndMessages(null)
    syntheticUiQueue.clear()
    syntheticUiDrainScheduled = false
    removeCallbacks(touchpadTickRunnable)
    removeCallbacks(physicalTouchpadTickRunnable)
    releaseAllHeldButtonsAtCursor()
    if (hasPointerCapture()) {
      Log.i("LdqTermPointer", "shutdownBeforeDetach -> releasePointerCapture")
      releasePointerCapture()
    }
    if (hasFocus()) {
      clearFocus()
    }
  }

  private fun clearPendingRecaptureState() {
    pendingMouseRecapture = false
    suppressReleasedMouseAction = false
    pendingTouchRecapture = false
  }

  override fun onWindowFocusChanged(hasWindowFocus: Boolean) {
    super.onWindowFocusChanged(hasWindowFocus)
    if (!hasWindowFocus) {
      clearPendingRecaptureState()
      resetState()
    } else {
      post { requestPointerCaptureIfEligible("window_focus") }
    }
  }

  override fun onPointerCaptureChange(hasCapture: Boolean) {
    super.onPointerCaptureChange(hasCapture)
    Log.i("LdqTermPointer", "onPointerCaptureChange=$hasCapture")
    if (hasCapture) {
      userReleasedPointerCapture = false
      onCursorInputSourceChanged(false)
      updateCursorOverlay(pointerController.cursorX, pointerController.cursorY)
    } else {
      physicalTouchpadController.reset()
      cachedPhysicalTouchpadDeviceId = Int.MIN_VALUE
      releaseAllHeldButtonsAtCursor()
    }
    clearPendingRecaptureState()
    onCaptureStateChanged(hasCapture)
  }

  fun sendExternalMouseButton(button: RdpMouseButton, isDown: Boolean) {
    handleUnifiedCursorButton(button, isDown, pointerController.cursorX, pointerController.cursorY)
  }

  fun setExternalPrimaryButtonHeld(held: Boolean) {
    touchpadController.externalPrimaryButtonHeld = held
    val bit = buttonMaskFor(RdpMouseButton.LEFT)
    viewportHeldButtonMask = if (held) (viewportHeldButtonMask or bit) else (viewportHeldButtonMask and bit.inv())
  }

  fun dispatchExternalTouchpadFrame(
    action: VirtualTouchpadController.TouchAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ) {
    if (touchMode != TouchInputMode.FULLSCREEN_TOUCHPAD) return
    onCursorInputSourceChanged(false)
    touchpadController.updateViewportSize(width, height)
    touchpadController.onTouch(
      action = action,
      changedPointerId = changedPointerId,
      eventTimeMs = eventTimeMs,
      pointers = pointers,
    )
  }

  fun resetState() {
    touchpadController.reset()
    physicalTouchpadController.reset()
    fingerTouchpadActive = false
    activeRealFingerTouchDown = false
    suppressDismissButtonMask = 0
    suppressDismissFingerUntilUp = false
    removeCallbacks(touchpadTickRunnable)
    removeCallbacks(physicalTouchpadTickRunnable)
    releaseAllHeldButtonsAtCursor()
    scrollLineRemainder = 0f
  }

  private fun dismissControlPanelIfOpen(): Boolean {
    if (!isControlPanelOpenProvider()) return false
    onDismissControlPanel()
    return true
  }

  private fun releaseAllHeldButtonsAtCursor() {
    releaseSyntheticUiIfActive()
    val x = pointerController.cursorX
    val y = pointerController.cursorY
    val (xCss, yCss, inViewport) = windowToViewportCss(x, y)
    val resetList = pointerController.resetButtons()
    if (inViewport || viewportHeldButtonMask != 0) {
      resetList.forEach { btn ->
        onPointerButtonCss(btn, false, xCss, yCss)
      }
      if (resetList.isEmpty() && viewportHeldButtonMask != 0) {
        if ((viewportHeldButtonMask and 1) != 0) onPointerButtonCss(RdpMouseButton.LEFT, false, xCss, yCss)
        if ((viewportHeldButtonMask and 2) != 0) onPointerButtonCss(RdpMouseButton.MIDDLE, false, xCss, yCss)
        if ((viewportHeldButtonMask and 4) != 0) onPointerButtonCss(RdpMouseButton.RIGHT, false, xCss, yCss)
      }
    }
    viewportHeldButtonMask = 0
  }

  private fun releaseSyntheticUiIfActive() {
    if (!syntheticUiButtonActive) return
    syntheticUiButtonActive = false
    val x = pointerController.cursorX
    val y = pointerController.cursorY
    dispatchSyntheticUiMotionEvent(MotionEvent.ACTION_CANCEL, x, y)
  }

  override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
    super.onSizeChanged(w, h, oldw, oldh)
    if (w > 0 && h > 0) {
      pointerController.updateDesktopSize(w, h)
      touchpadController.updateViewportSize(w, h)
      updateCursorOverlay(pointerController.cursorX, pointerController.cursorY)
    }
  }

  override fun onAttachedToWindow() {
    super.onAttachedToWindow()
    shutdownRequested = false
  }

  override fun onDetachedFromWindow() {
    shutdownBeforeDetach()
    resetState()
    super.onDetachedFromWindow()
  }

  private fun currentCssScale(): Float =
    cssScaleProvider().takeIf { it > 0.1f } ?: resources.displayMetrics.density.coerceAtLeast(1f)

  private fun primaryHeldBtnCode(): Int = when {
    (viewportHeldButtonMask and 1) != 0 -> 0
    (viewportHeldButtonMask and 2) != 0 -> 1
    (viewportHeldButtonMask and 4) != 0 -> 2
    else -> -1
  }

  private fun buttonMaskFor(btn: RdpMouseButton): Int = when (btn) {
    RdpMouseButton.LEFT -> 1
    RdpMouseButton.MIDDLE -> 2
    RdpMouseButton.RIGHT -> 4
    else -> 0
  }

  private data class ViewportCssPoint(
    val xCss: Float,
    val yCss: Float,
    val inViewport: Boolean,
  )

  private fun isWindowPointInTerminalViewport(winX: Float, winY: Float): Boolean {
    val vp = viewportBoundsProvider()
    if (vp.width <= 1f || vp.height <= 1f) return false
    if (winX < vp.left || winX >= vp.right || winY < vp.top || winY >= vp.bottom) {
      return false
    }
    return !overlayRegistry.contains(winX, winY)
  }

  private fun isCursorInTerminalViewport(): Boolean {
    getLocationInWindow(windowLocation)
    return isWindowPointInTerminalViewport(
      windowLocation[0] + pointerController.cursorX.toFloat(),
      windowLocation[1] + pointerController.cursorY.toFloat(),
    )
  }

  private inline fun <T> withTouchOrMotionDispatch(block: () -> T): T {
    inTouchOrMotionDispatchDepth++
    return try {
      block()
    } finally {
      inTouchOrMotionDispatchDepth--
    }
  }

  private fun windowToViewportCss(viewX: Int, viewY: Int): ViewportCssPoint {
    getLocationInWindow(windowLocation)
    val winX = windowLocation[0] + viewX.toFloat()
    val winY = windowLocation[1] + viewY.toFloat()
    val vp = viewportBoundsProvider()
    val scale = currentCssScale()
    val inViewport = isWindowPointInTerminalViewport(winX, winY)
    val safeLeft = if (vp.width > 1f) vp.left else 0f
    val safeTop = if (vp.height > 1f) vp.top else 0f
    val xCss = ((winX - safeLeft).coerceAtLeast(0f)) / scale
    val yCss = ((winY - safeTop).coerceAtLeast(0f)) / scale
    return ViewportCssPoint(xCss, yCss, inViewport)
  }

  private fun handleUnifiedCursorMove(x: Int, y: Int) {
    updateCursorOverlay(x, y)
    if (syntheticUiButtonActive) {
      dispatchSyntheticUiMotionEvent(MotionEvent.ACTION_MOVE, x, y)
      return
    }
    val pt = windowToViewportCss(x, y)
    if (pt.inViewport || viewportHeldButtonMask != 0) {
      onPointerMoveCss(pt.xCss, pt.yCss, primaryHeldBtnCode())
    }
  }

  private fun handleUnifiedCursorButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
    updateCursorOverlay(x, y)
    val bit = buttonMaskFor(button)
    if (!isDown && (suppressDismissButtonMask and bit) != 0) {
      suppressDismissButtonMask = suppressDismissButtonMask and bit.inv()
      return
    }
    val pt = windowToViewportCss(x, y)
    if (isDown && !syntheticUiButtonActive && viewportHeldButtonMask == 0 && pt.inViewport && dismissControlPanelIfOpen()) {
      suppressDismissButtonMask = suppressDismissButtonMask or bit
      return
    }
    if (button == RdpMouseButton.LEFT && (syntheticUiButtonActive || (isDown && viewportHeldButtonMask == 0 && !pt.inViewport))) {
      if (isDown) {
        if (activeRealFingerTouchDown) {
          // Do not inject synthetic ACTION_DOWN into DecorView while a finger is still touching the pad,
          // otherwise ViewGroup cancels the active finger and triggers a cancel/long-press loop.
          return
        }
        syntheticUiButtonActive = true
        syntheticUiDownTimeMs = SystemClock.uptimeMillis()
        dispatchSyntheticUiMotionEvent(MotionEvent.ACTION_DOWN, x, y)
      } else if (syntheticUiButtonActive) {
        syntheticUiButtonActive = false
        dispatchSyntheticUiMotionEvent(MotionEvent.ACTION_UP, x, y, scheduleRecaptureAfterUp = true)
      }
      return
    }
    if (!pt.inViewport && viewportHeldButtonMask == 0) {
      return
    }
    if (!isDown && (viewportHeldButtonMask and bit) == 0) {
      return
    }
    viewportHeldButtonMask = if (isDown) (viewportHeldButtonMask or bit) else (viewportHeldButtonMask and bit.inv())
    onPointerButtonCss(button, isDown, pt.xCss, pt.yCss)
  }

  private fun handleUnifiedCursorScroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
    updateCursorOverlay(x, y)
    val pt = windowToViewportCss(x, y)
    if (pt.inViewport) {
      val combined = scrollLineRemainder + (-deltaY * 3.0f)
      val lines = combined.toInt()
      scrollLineRemainder = combined - lines
      if (lines != 0) {
        onPointerWheelCss(pt.xCss, pt.yCss, lines)
      }
    } else {
      dispatchSyntheticUiScrollEvent(deltaX, deltaY, x, y)
    }
  }

  private fun enqueueOrDispatchSyntheticUi(ev: PendingSyntheticUiEvent) {
    if (inTouchOrMotionDispatchDepth > 0 || syntheticUiQueue.isNotEmpty() || syntheticUiDrainScheduled) {
      // Defer outside the active ViewGroup.dispatchTouchEvent frame and drain DOWN+UP atomically in FIFO order.
      syntheticUiQueue.addLast(ev)
      if (!syntheticUiDrainScheduled) {
        syntheticUiDrainScheduled = true
        post(drainSyntheticUiRunnable)
      }
    } else {
      dispatchPendingSyntheticUiEventNow(ev)
    }
  }

  private fun drainSyntheticUiQueue() {
    syntheticUiDrainScheduled = false
    while (syntheticUiQueue.isNotEmpty()) {
      dispatchPendingSyntheticUiEventNow(syntheticUiQueue.removeFirst())
    }
  }

  private fun dispatchPendingSyntheticUiEventNow(ev: PendingSyntheticUiEvent) {
    when (ev) {
      is PendingSyntheticUiEvent.Motion -> dispatchSyntheticUiMotionEventNow(
        ev.action,
        ev.downTime,
        ev.eventTime,
        ev.viewX,
        ev.viewY,
        ev.scheduleRecaptureAfterUp,
      )
      is PendingSyntheticUiEvent.Scroll -> dispatchSyntheticUiScrollEventNow(
        ev.hScroll,
        ev.vScroll,
        ev.viewX,
        ev.viewY,
      )
    }
  }

  private fun dispatchSyntheticUiMotionEvent(
    action: Int,
    viewX: Int,
    viewY: Int,
    scheduleRecaptureAfterUp: Boolean = false,
  ) {
    val now = SystemClock.uptimeMillis()
    val downTime = if (action == MotionEvent.ACTION_DOWN) now else syntheticUiDownTimeMs
    enqueueOrDispatchSyntheticUi(
      PendingSyntheticUiEvent.Motion(action, downTime, now, viewX, viewY, scheduleRecaptureAfterUp),
    )
  }

  private fun dispatchSyntheticUiMotionEventNow(
    action: Int,
    downTime: Long,
    eventTime: Long,
    viewX: Int,
    viewY: Int,
    scheduleRecaptureAfterUp: Boolean,
  ) {
    if (!isAttachedToWindow) {
      Log.i("LdqTermPointer", "synthetic_ui_drop detached action=$action")
      return
    }
    val targetRoot = rootView ?: return
    getLocationInWindow(windowLocation)
    targetRoot.getLocationInWindow(rootLocation)
    val rx = (windowLocation[0] + viewX.toFloat()) - rootLocation[0]
    val ry = (windowLocation[1] + viewY.toFloat()) - rootLocation[1]
    val ev = MotionEvent.obtain(downTime, eventTime, action, rx, ry, 0).apply {
      source = InputDevice.SOURCE_TOUCHSCREEN
    }
    forwardingSyntheticUiTouch = true
    try {
      targetRoot.dispatchTouchEvent(ev)
    } finally {
      forwardingSyntheticUiTouch = false
      ev.recycle()
    }
    if (scheduleRecaptureAfterUp &&
      !shutdownRequested &&
      isAttachedToWindow &&
      effectiveCaptureEnabled &&
      !captureSuspendedByOverlay &&
      !anyOnScreenKeyboardActive
    ) {
      post { requestPointerCaptureIfEligible("after_ui_click") }
    }
  }

  private fun dispatchSyntheticUiScrollEvent(hScroll: Float, vScroll: Float, viewX: Int, viewY: Int) {
    if (hScroll == 0f && vScroll == 0f) return
    enqueueOrDispatchSyntheticUi(PendingSyntheticUiEvent.Scroll(hScroll, vScroll, viewX, viewY))
  }

  private fun dispatchSyntheticUiScrollEventNow(hScroll: Float, vScroll: Float, viewX: Int, viewY: Int) {
    if (!isAttachedToWindow) return
    val targetRoot = rootView ?: return
    getLocationInWindow(windowLocation)
    targetRoot.getLocationInWindow(rootLocation)
    val rx = (windowLocation[0] + viewX.toFloat()) - rootLocation[0]
    val ry = (windowLocation[1] + viewY.toFloat()) - rootLocation[1]
    val now = SystemClock.uptimeMillis()
    val props = arrayOf(
      MotionEvent.PointerProperties().apply {
        id = 0
        toolType = MotionEvent.TOOL_TYPE_MOUSE
      },
    )
    val coords = arrayOf(
      MotionEvent.PointerCoords().apply {
        x = rx
        y = ry
        setAxisValue(MotionEvent.AXIS_VSCROLL, vScroll)
        setAxisValue(MotionEvent.AXIS_HSCROLL, hScroll)
      },
    )
    val ev = MotionEvent.obtain(
      now,
      now,
      MotionEvent.ACTION_SCROLL,
      1,
      props,
      coords,
      0,
      0,
      1f,
      1f,
      0,
      0,
      InputDevice.SOURCE_MOUSE,
      0,
    )
    forwardingSyntheticUiTouch = true
    try {
      targetRoot.dispatchGenericMotionEvent(ev)
    } finally {
      forwardingSyntheticUiTouch = false
      ev.recycle()
    }
  }

  private fun updateCursorOverlay(x: Int, y: Int) {
    val overlay = cursorOverlayProvider() ?: return
    val w = width.coerceAtLeast(1)
    val h = height.coerceAtLeast(1)
    overlay.updateCursor(
      CursorVisualState(
        visible = true,
        x = x.coerceIn(0, w - 1),
        y = y.coerceIn(0, h - 1),
        desktopWidth = w,
        desktopHeight = h,
        captureWidth = w,
        captureHeight = h,
      ),
    )
  }

  private fun isMousePointerEvent(event: MotionEvent): Boolean {
    if (event.isFromSource(InputDevice.SOURCE_MOUSE)) return true
    for (i in 0 until event.pointerCount) {
      if (event.getToolType(i) == MotionEvent.TOOL_TYPE_MOUSE) return true
    }
    return false
  }

  fun shouldHideSystemPointerOver(windowX: Float, windowY: Float): Boolean {
    if (shutdownRequested || !isAttachedToWindow || width <= 0 || height <= 0 || captureSuspendedByOverlay || userReleasedPointerCapture) {
      return false
    }
    getLocationInWindow(windowLocation)
    val lx = windowX - windowLocation[0]
    val ly = windowY - windowLocation[1]
    return lx in 0f..width.toFloat() && ly in 0f..height.toFloat()
  }

  override fun onResolvePointerIcon(event: MotionEvent, pointerIndex: Int): PointerIcon? {
    if (!shutdownRequested && isAttachedToWindow && isMousePointerEvent(event) && !captureSuspendedByOverlay && !userReleasedPointerCapture) {
      return PointerIcon.getSystemIcon(context, PointerIcon.TYPE_NULL)
    }
    return super.onResolvePointerIcon(event, pointerIndex)
  }

  private fun resolvePhysicalTouchpadGeometry(event: MotionEvent): PhysicalTouchpadGeometry {
    if (event.deviceId == cachedPhysicalTouchpadDeviceId && event.source == cachedPhysicalTouchpadSource) {
      return cachedPhysicalTouchpadGeometry
    }
    val geom = PhysicalTouchpadController.extractGeometry(event.device, event.source)
    cachedPhysicalTouchpadDeviceId = event.deviceId
    cachedPhysicalTouchpadSource = event.source
    cachedPhysicalTouchpadGeometry = geom
    return geom
  }

  private fun handlePhysicalTouchpadMotionEvent(event: MotionEvent) {
    val actionMasked = event.actionMasked
    if (actionMasked == MotionEvent.ACTION_SCROLL) {
      physicalTouchpadController.onScroll(
        event.getAxisValue(MotionEvent.AXIS_HSCROLL),
        event.getAxisValue(MotionEvent.AXIS_VSCROLL),
      )
      return
    }
    val geom = resolvePhysicalTouchpadGeometry(event)
    val count = event.pointerCount
    val pointers = ArrayList<VirtualTouchpadController.TouchPoint>(count)
    for (i in 0 until count) {
      pointers.add(
        VirtualTouchpadController.TouchPoint(
          id = event.getPointerId(i),
          xPx = event.getX(i),
          yPx = event.getY(i),
        ),
      )
    }
    val changedId = if (count > 0) {
      val actionIdx = event.actionIndex.coerceIn(0, count - 1)
      event.getPointerId(actionIdx)
    } else {
      -1
    }
    physicalTouchpadController.onEvent(
      action = PhysicalTouchpadController.mapMotionAction(actionMasked),
      changedPointerId = changedId,
      eventTimeMs = event.eventTime,
      buttonState = event.buttonState,
      rawPointers = pointers,
      geometry = geom,
    )
  }

  override fun onCapturedPointer(view: View, event: MotionEvent): Boolean {
    onCursorInputSourceChanged(false)
    if (PhysicalTouchpadController.isCapturedPhysicalTouchpadSource(event.source)) {
      handlePhysicalTouchpadMotionEvent(event)
      return true
    }
    when (event.actionMasked) {
      MotionEvent.ACTION_MOVE,
      MotionEvent.ACTION_HOVER_MOVE -> {
        var dx = 0f
        var dy = 0f
        for (h in 0 until event.historySize) {
          dx += event.getHistoricalX(h)
          dy += event.getHistoricalY(h)
        }
        dx += event.x
        dy += event.y
        val (x, y) = pointerController.moveRelative(dx, dy)
        handleUnifiedCursorMove(x, y)
      }
      MotionEvent.ACTION_DOWN,
      MotionEvent.ACTION_UP,
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> {
        val (x, y) = pointerController.moveRelative(event.x, event.y)
        updateCursorOverlay(x, y)
        pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
          handleUnifiedCursorButton(button, isDown, x, y)
        }
      }
      MotionEvent.ACTION_SCROLL -> {
        val hScroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
        val vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
        handleUnifiedCursorScroll(hScroll, vScroll, pointerController.cursorX, pointerController.cursorY)
      }
    }
    return true
  }

  /**
   * Activity-level entry point invoked from [MainActivity.dispatchGenericMotionEvent] so mouse
   * hover (`ACTION_HOVER_MOVE`), buttons, and scroll bypass Compose's `AndroidComposeView`
   * hover consumption across the full screen.
   */
  fun dispatchActivityGenericMotionEvent(windowEvent: MotionEvent): Boolean =
    withTouchOrMotionDispatch { dispatchActivityGenericMotionEventInternal(windowEvent) }

  private fun dispatchActivityGenericMotionEventInternal(windowEvent: MotionEvent): Boolean {
    if (forwardingSyntheticUiTouch || !isAttachedToWindow || width <= 0 || height <= 0 || captureSuspendedByOverlay) {
      return false
    }
    if (hasPointerCapture() || !isMousePointerEvent(windowEvent)) {
      return false
    }
    getLocationInWindow(windowLocation)
    val localX = windowEvent.x - windowLocation[0]
    val localY = windowEvent.y - windowLocation[1]
    if (localX < 0f || localX >= width || localY < 0f || localY >= height) {
      return false
    }

    onCursorInputSourceChanged(false)
    if (effectiveCaptureEnabled && !userReleasedPointerCapture && !anyOnScreenKeyboardActive) {
      requestPointerCaptureIfEligible("activity_hover")
    }
    if (effectiveCaptureEnabled && userReleasedPointerCapture) {
      return when (windowEvent.actionMasked) {
        MotionEvent.ACTION_BUTTON_PRESS -> {
          if (isWindowPointInTerminalViewport(windowEvent.x, windowEvent.y)) {
            if (dismissControlPanelIfOpen()) {
              suppressReleasedMouseAction = true
              return true
            }
            beginMouseRecaptureOnPress(localX, localY)
            true
          } else {
            false
          }
        }
        MotionEvent.ACTION_BUTTON_RELEASE -> {
          if (suppressReleasedMouseAction && !pendingMouseRecapture) {
            suppressReleasedMouseAction = false
            true
          } else if (pendingMouseRecapture) {
            finishMouseRecaptureOnRelease(localX, localY, "activity_generic_release")
            true
          } else {
            false
          }
        }
        else -> false
      }
    }

    val (x, y) = pointerController.moveAbsolute(localX, localY, width, height)
    val inViewport = isWindowPointInTerminalViewport(windowEvent.x, windowEvent.y)
    when (windowEvent.actionMasked) {
      MotionEvent.ACTION_HOVER_ENTER,
      MotionEvent.ACTION_HOVER_MOVE,
      MotionEvent.ACTION_MOVE -> {
        handleUnifiedCursorMove(x, y)
        // Over terminal viewport: consume to avoid WebView/Compose interference;
        // Over Compose tabs/buttons: return false so Compose highlights & handles UI hover natively.
        return inViewport
      }
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> {
        if (!inViewport && viewportHeldButtonMask == 0) {
          return false
        }
        updateCursorOverlay(x, y)
        pointerController.diffButtonChanges(windowEvent.buttonState).forEach { (button, isDown) ->
          handleUnifiedCursorButton(button, isDown, x, y)
        }
        return true
      }
      MotionEvent.ACTION_SCROLL -> {
        if (!inViewport) {
          return false
        }
        val hScroll = windowEvent.getAxisValue(MotionEvent.AXIS_HSCROLL)
        val vScroll = windowEvent.getAxisValue(MotionEvent.AXIS_VSCROLL)
        handleUnifiedCursorScroll(hScroll, vScroll, x, y)
        return true
      }
      MotionEvent.ACTION_HOVER_EXIT -> return false
    }
    return false
  }

  private fun beginMouseRecaptureOnPress(localX: Float, localY: Float) {
    val (x, y) = pointerController.moveAbsolute(localX, localY, width.coerceAtLeast(1), height.coerceAtLeast(1))
    updateCursorOverlay(x, y)
    requestFocus()
    suppressReleasedMouseAction = true
    pendingMouseRecapture = true
  }

  private fun finishMouseRecaptureOnRelease(localX: Float, localY: Float, reason: String) {
    suppressReleasedMouseAction = false
    if (!pendingMouseRecapture) return
    pendingMouseRecapture = false
    val (x, y) = pointerController.moveAbsolute(localX, localY, width.coerceAtLeast(1), height.coerceAtLeast(1))
    updateCursorOverlay(x, y)
    requestPointerCaptureByUser(reason)
  }

  override fun onGenericMotionEvent(event: MotionEvent): Boolean =
    withTouchOrMotionDispatch { onGenericMotionEventInternal(event) }

  private fun onGenericMotionEventInternal(event: MotionEvent): Boolean {
    if (forwardingSyntheticUiTouch) return false
    if (PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(event.source)) {
      if (captureSuspendedByOverlay) {
        clearPendingRecaptureState()
        return false
      }
      onCursorInputSourceChanged(false)
      handlePhysicalTouchpadMotionEvent(event)
      return true
    }
    if (!isMousePointerEvent(event) || captureSuspendedByOverlay) {
      return super.onGenericMotionEvent(event)
    }
    getLocationInWindow(windowLocation)
    val inViewport = isWindowPointInTerminalViewport(windowLocation[0] + event.x, windowLocation[1] + event.y)
    onCursorInputSourceChanged(false)
    if (effectiveCaptureEnabled && !hasPointerCapture() && userReleasedPointerCapture) {
      if (!inViewport && !pendingMouseRecapture && !suppressReleasedMouseAction) return false
      when (event.actionMasked) {
        MotionEvent.ACTION_BUTTON_PRESS -> {
          if (dismissControlPanelIfOpen()) {
            suppressReleasedMouseAction = true
          } else {
            beginMouseRecaptureOnPress(event.x, event.y)
          }
        }
        MotionEvent.ACTION_BUTTON_RELEASE -> {
          if (suppressReleasedMouseAction && !pendingMouseRecapture) {
            suppressReleasedMouseAction = false
          } else {
            finishMouseRecaptureOnRelease(event.x, event.y, "generic_release")
          }
        }
        MotionEvent.ACTION_SCROLL -> Unit
      }
      return true
    }
    val (x, y) = pointerController.moveAbsolute(event.x, event.y, width.coerceAtLeast(1), height.coerceAtLeast(1))
    when (event.actionMasked) {
      MotionEvent.ACTION_HOVER_ENTER,
      MotionEvent.ACTION_HOVER_MOVE,
      MotionEvent.ACTION_MOVE -> {
        handleUnifiedCursorMove(x, y)
        return inViewport
      }
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> {
        if (!inViewport && viewportHeldButtonMask == 0) return false
        updateCursorOverlay(x, y)
        pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
          handleUnifiedCursorButton(button, isDown, x, y)
        }
        return true
      }
      MotionEvent.ACTION_SCROLL -> {
        if (!inViewport) return false
        val hScroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
        val vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
        handleUnifiedCursorScroll(hScroll, vScroll, x, y)
        return true
      }
    }
    return super.onGenericMotionEvent(event)
  }

  @SuppressLint("ClickableViewAccessibility")
  override fun onTouchEvent(event: MotionEvent): Boolean =
    withTouchOrMotionDispatch { onTouchEventInternal(event) }

  private fun onTouchEventInternal(event: MotionEvent): Boolean {
    if (forwardingSyntheticUiTouch || captureSuspendedByOverlay) {
      if (forwardingSyntheticUiTouch && event.actionMasked == MotionEvent.ACTION_CANCEL) {
        Log.w("LdqTermPointer", "finger_cancelled_by_synthetic")
        fingerTouchpadActive = false
        activeRealFingerTouchDown = false
        suppressDismissFingerUntilUp = false
        pendingTouchRecapture = false
        touchpadController.cancelCurrentGesture()
      }
      clearPendingRecaptureState()
      return false
    }

    if (PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(event.source)) {
      onCursorInputSourceChanged(false)
      handlePhysicalTouchpadMotionEvent(event)
      return true
    }

    getLocationInWindow(windowLocation)
    val firstWinX = windowLocation[0] + event.x
    val firstWinY = windowLocation[1] + event.y
    val inViewport = isWindowPointInTerminalViewport(firstWinX, firstWinY)

    if (isMousePointerEvent(event)) {
      if (!inViewport && !pendingMouseRecapture && !suppressReleasedMouseAction && viewportHeldButtonMask == 0) {
        return false
      }
      onCursorInputSourceChanged(false)
      if (effectiveCaptureEnabled && !hasPointerCapture()) {
        when (event.actionMasked) {
          MotionEvent.ACTION_DOWN -> {
            if (dismissControlPanelIfOpen()) {
              suppressReleasedMouseAction = true
            } else {
              beginMouseRecaptureOnPress(event.x, event.y)
            }
          }
          MotionEvent.ACTION_UP -> {
            if (suppressReleasedMouseAction && !pendingMouseRecapture) {
              suppressReleasedMouseAction = false
            } else {
              finishMouseRecaptureOnRelease(event.x, event.y, "mouse_touch_up")
            }
          }
          MotionEvent.ACTION_CANCEL -> {
            pendingMouseRecapture = false
            suppressReleasedMouseAction = false
          }
        }
        return true
      }
      val (x, y) = pointerController.moveAbsolute(event.x, event.y, width.coerceAtLeast(1), height.coerceAtLeast(1))
      updateCursorOverlay(x, y)
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN,
        MotionEvent.ACTION_BUTTON_PRESS,
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_BUTTON_RELEASE,
        MotionEvent.ACTION_CANCEL -> {
          if (suppressReleasedMouseAction &&
            (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL)
          ) {
            suppressReleasedMouseAction = false
            return true
          }
          pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
            handleUnifiedCursorButton(button, isDown, x, y)
          }
        }
        MotionEvent.ACTION_MOVE -> {
          if (suppressReleasedMouseAction) return true
          handleUnifiedCursorMove(x, y)
        }
      }
      return true
    }

    // Finger touch:
    // Any touch starting on Compose UI chrome (Top Tab Bar, Floating Buttons, Control Panel, Pill)
    // falls cleanly through to Compose unless an active touchpad drag is in progress.
    if (suppressDismissFingerUntilUp) {
      if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) {
        suppressDismissFingerUntilUp = false
      }
      return true
    }
    if (event.actionMasked == MotionEvent.ACTION_DOWN && !inViewport) {
      fingerTouchpadActive = false
      return false
    }
    if (event.actionMasked == MotionEvent.ACTION_DOWN && inViewport && dismissControlPanelIfOpen()) {
      fingerTouchpadActive = false
      pendingTouchRecapture = false
      suppressDismissFingerUntilUp = true
      return true
    }

    if (touchMode != TouchInputMode.FULLSCREEN_TOUCHPAD) {
      if (effectiveCaptureEnabled && !hasPointerCapture() && !anyOnScreenKeyboardActive && userReleasedPointerCapture && inViewport) {
        when (event.actionMasked) {
          MotionEvent.ACTION_DOWN -> {
            touchDownX = event.x
            touchDownY = event.y
            pendingTouchRecapture = true
            return true
          }
          MotionEvent.ACTION_MOVE -> {
            if (pendingTouchRecapture &&
              (event.pointerCount > 1 || hypot((event.x - touchDownX).toDouble(), (event.y - touchDownY).toDouble()) > touchSlopPx)
            ) {
              pendingTouchRecapture = false
            }
            return true
          }
          MotionEvent.ACTION_UP -> {
            val recapture = pendingTouchRecapture
            pendingTouchRecapture = false
            if (recapture) {
              requestPointerCaptureByUser("finger_tap_up")
            }
            return true
          }
          MotionEvent.ACTION_CANCEL -> {
            pendingTouchRecapture = false
            return true
          }
        }
      }
      if (event.actionMasked == MotionEvent.ACTION_DOWN) {
        onCursorInputSourceChanged(true)
      }
      return false
    }

    // Fullscreen touchpad finger handling
    if (event.actionMasked == MotionEvent.ACTION_DOWN) {
      if (syntheticUiButtonActive && touchpadController.isIdle && syntheticUiQueue.isEmpty()) {
        Log.w("LdqTermPointer", "clear_stale_synthetic_ui_flag")
        syntheticUiButtonActive = false
      }
      activeRealFingerTouchDown = true
      fingerTouchpadActive = true
    }
    if (!fingerTouchpadActive) {
      if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) {
        activeRealFingerTouchDown = false
      }
      return false
    }
    onCursorInputSourceChanged(false)
    if (effectiveCaptureEnabled && userReleasedPointerCapture && !hasPointerCapture() && !anyOnScreenKeyboardActive && isCursorInTerminalViewport()) {
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          touchDownX = event.x
          touchDownY = event.y
          pendingTouchRecapture = true
        }
        MotionEvent.ACTION_POINTER_DOWN -> pendingTouchRecapture = false
        MotionEvent.ACTION_MOVE -> {
          if (pendingTouchRecapture &&
            (event.pointerCount > 1 || hypot((event.x - touchDownX).toDouble(), (event.y - touchDownY).toDouble()) > touchSlopPx)
          ) {
            pendingTouchRecapture = false
          }
        }
        MotionEvent.ACTION_POINTER_UP, MotionEvent.ACTION_CANCEL -> pendingTouchRecapture = false
        MotionEvent.ACTION_UP -> {
          val recapture = pendingTouchRecapture
          pendingTouchRecapture = false
          if (recapture) {
            fingerTouchpadActive = false
            activeRealFingerTouchDown = false
            touchpadController.reset()
            requestPointerCaptureByUser("finger_tap_up")
            return true
          }
        }
      }
    }

    val action = when (event.actionMasked) {
      MotionEvent.ACTION_DOWN -> VirtualTouchpadController.TouchAction.DOWN
      MotionEvent.ACTION_POINTER_DOWN -> VirtualTouchpadController.TouchAction.POINTER_DOWN
      MotionEvent.ACTION_MOVE -> VirtualTouchpadController.TouchAction.MOVE
      MotionEvent.ACTION_POINTER_UP -> VirtualTouchpadController.TouchAction.POINTER_UP
      MotionEvent.ACTION_UP -> VirtualTouchpadController.TouchAction.UP
      MotionEvent.ACTION_CANCEL -> VirtualTouchpadController.TouchAction.CANCEL
      else -> return true
    }
    if (action == VirtualTouchpadController.TouchAction.UP || action == VirtualTouchpadController.TouchAction.CANCEL) {
      activeRealFingerTouchDown = false
      fingerTouchpadActive = false
    }

    val pointers = ArrayList<VirtualTouchpadController.TouchPoint>(event.pointerCount)
    for (i in 0 until event.pointerCount) {
      pointers.add(
        VirtualTouchpadController.TouchPoint(
          id = event.getPointerId(i),
          xPx = event.getX(i),
          yPx = event.getY(i),
        ),
      )
    }
    val actionIdx = event.actionIndex.coerceIn(0, (event.pointerCount - 1).coerceAtLeast(0))
    val changedId = if (event.pointerCount > 0) event.getPointerId(actionIdx) else -1
    touchpadController.updateViewportSize(width, height)
    touchpadController.onTouch(
      action = action,
      changedPointerId = changedId,
      eventTimeMs = event.eventTime,
      pointers = pointers,
    )
    return true
  }
}
