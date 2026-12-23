package com.ldq.rdp.ui.session

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Rect
import android.os.Build
import android.os.SystemClock
import android.text.Editable
import android.text.InputType
import android.text.Selection
import android.util.Log
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View
import android.view.inputmethod.BaseInputConnection
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import com.ldq.rdp.input.AndroidEdgeGestureDetector
import com.ldq.rdp.input.DirectTouchBoundsFilter
import com.ldq.rdp.input.PhysicalTouchpadController
import com.ldq.rdp.input.PhysicalTouchpadGeometry
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.input.SynthesizedTouchPinchSession
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.input.WindowsNativeStylusController
import com.ldq.rdp.input.WindowsNativeTouchGestureRouter
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.RdpEngine
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.roundToInt

/**
 * Full-screen remote desktop canvas supporting both:
 * 1) Captured / generic hardware mouse input via [View.OnCapturedPointerListener]
 * 2) Multi-touch Virtual Precision Touchpad & direct-touch routing via [VirtualTouchpadController]
 */
@SuppressLint("ViewConstructor")
class RdpSurfaceView(
  context: Context,
  private val engine: RdpEngine,
  private val pointerController: PointerCaptureController,
  private var pointerCaptureEnabled: Boolean,
  initialTouchInputMode: TouchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
  initialNaturalScroll: Boolean = true,
  initialThreeFingerDrag: Boolean = false,
  initialPointerAcceleration: Boolean = false,
  private val onCaptureStateChanged: (Boolean) -> Unit,
  private val isOverlayPointBlocked: (Float, Float) -> Boolean = { _, _ -> false },
  private val onImeCommitText: (String) -> Unit = {},
  private val onImeComposingChanged: (String) -> Unit = {},
  private val onImeDeleteBackward: (Int) -> Unit = {},
  private val onImeKeyEvent: (keyCode: Int, isDown: Boolean, unicodeChar: Int) -> Boolean = { _, _, _ -> false },
  private val onImeActionEnter: () -> Unit = {},
  private val onBeforePointerInteraction: () -> Unit = {},
  private val onPointerButtonChanged: (isDown: Boolean) -> Unit = {},
  private val onSurfaceAttached: () -> Unit = {},
  private val onPointerInputSourceChanged: (isDirectTouch: Boolean) -> Unit = {},
  private val onAndroidEdgeNavAction: (Int) -> Unit = {},
  private val shouldAllowSurfaceAttach: () -> Boolean = { true },
) : SurfaceView(context), SurfaceHolder.Callback, View.OnCapturedPointerListener {

  @Volatile private var viewOnlyMode: Boolean = false
  @Volatile private var tabletMultiTouchEnabled: Boolean = false
  @Volatile private var androidEdgeGesturesEnabled: Boolean = false
  @Volatile private var windowsNativeTouchGesturesEnabled: Boolean = false
  @Volatile private var windowsStreamNativePinchEnabled: Boolean = false
  @Volatile private var macOsHostMode: Boolean = false
  private val edgeGestureDetector = AndroidEdgeGestureDetector()
  private val touchBoundsFilter = DirectTouchBoundsFilter()
  private val synthesizedPinchSession = SynthesizedTouchPinchSession()
  private val windowsStylusController = WindowsNativeStylusController()
  private var appSwitcherModifierHeld: RdpScancode? = null

  private val windowsNativeTouchTickRunnable = object : Runnable {
    override fun run() {
      windowsNativeTouchRouter.onTick(SystemClock.uptimeMillis())
    }
  }

  private val windowsNativeTouchRouter: WindowsNativeTouchGestureRouter = WindowsNativeTouchGestureRouter(
    sink = object : WindowsNativeTouchGestureRouter.GestureSink {
      override fun emitNativeTouchFrame(
        action: WindowsNativeTouchGestureRouter.Action,
        actionIndex: Int,
        pointers: List<WindowsNativeTouchGestureRouter.PointerSample>,
      ) {
        if (viewOnlyMode || pointers.isEmpty()) return
        val actionMasked = when (action) {
          WindowsNativeTouchGestureRouter.Action.DOWN -> DirectTouchBoundsFilter.ACTION_DOWN
          WindowsNativeTouchGestureRouter.Action.POINTER_DOWN -> DirectTouchBoundsFilter.ACTION_POINTER_DOWN
          WindowsNativeTouchGestureRouter.Action.MOVE -> DirectTouchBoundsFilter.ACTION_MOVE
          WindowsNativeTouchGestureRouter.Action.POINTER_UP -> DirectTouchBoundsFilter.ACTION_POINTER_UP
          WindowsNativeTouchGestureRouter.Action.UP -> DirectTouchBoundsFilter.ACTION_UP
          WindowsNativeTouchGestureRouter.Action.CANCEL -> DirectTouchBoundsFilter.ACTION_CANCEL
        }
        val rawPointers = pointers.map { DirectTouchBoundsFilter.RawPointer(it.id, it.xPx, it.yPx) }
        val contacts = touchBoundsFilter.filterFrame(
          actionMasked = actionMasked,
          actionIndex = actionIndex.coerceIn(0, (rawPointers.size - 1).coerceAtLeast(0)),
          pointers = rawPointers,
          viewW = width,
          viewH = height,
          desktopW = pointerController.desktopWidth,
          desktopH = pointerController.desktopHeight,
        )
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
      }

      override fun cancelActiveNativeContacts() {
        val cancelContacts = touchBoundsFilter.cancelAllActiveContacts(
          viewW = width,
          viewH = height,
          desktopW = pointerController.desktopWidth,
          desktopH = pointerController.desktopHeight,
        )
        if (cancelContacts.isNotEmpty()) {
          engine.sendTouchFrame(cancelContacts)
        }
      }

      override fun triggerRightClickAt(viewXPx: Float, viewYPx: Float) {
        if (viewOnlyMode) return
        onBeforePointerInteraction()
        val (rx, ry) = pointerController.moveAbsolute(viewXPx, viewYPx, width, height)
        engine.sendPointerMove(rx, ry)
        dispatchPointerButtonWithKeyboardSync(RdpMouseButton.RIGHT, isDown = true, x = rx, y = ry)
        dispatchPointerButtonWithKeyboardSync(RdpMouseButton.RIGHT, isDown = false, x = rx, y = ry)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 双指轻点 -> 鼠标右键")
      }

      override fun emitWheelScrollAt(viewXPx: Float, viewYPx: Float, deltaX: Float, deltaY: Float) {
        if (viewOnlyMode) return
        onBeforePointerInteraction()
        val (rx, ry) = pointerController.moveAbsolute(viewXPx, viewYPx, width, height)
        engine.sendPointerMove(rx, ry)
        engine.sendPointerScroll(deltaX, deltaY, rx, ry)
      }

      override fun onSystemGesture(gesture: WindowsNativeTouchGestureRouter.SystemGesture) {
        if (viewOnlyMode) return
        dispatchWindowsNativeGesture(gesture)
      }

      override fun onAppSwitcherBegin(forward: Boolean) {
        if (viewOnlyMode) return
        beginAppSwitcher(forward = forward, sourceTag = "WIN_TOUCH")
      }

      override fun onAppSwitcherStep(forward: Boolean) {
        if (viewOnlyMode) return
        stepAppSwitcher(forward = forward)
      }

      override fun onAppSwitcherEnd(cancel: Boolean) {
        endAppSwitcher(cancel = cancel)
      }

      override fun onHaptic() {
        performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
      }

      override fun scheduleTick(delayMs: Long) {
        removeCallbacks(windowsNativeTouchTickRunnable)
        postDelayed(windowsNativeTouchTickRunnable, delayMs.coerceAtLeast(1L))
      }

      override fun cancelTick() {
        removeCallbacks(windowsNativeTouchTickRunnable)
      }
    },
    gesturesEnabled = false,
    naturalScroll = initialNaturalScroll,
    density = resources.displayMetrics.density,
  )
  private var imeInputEnabled: Boolean = false
  private var virtualPcKeyboardActive: Boolean = false
  private val anyOnScreenKeyboardActive: Boolean
    get() = imeInputEnabled || virtualPcKeyboardActive
  private val imeEditable: Editable = Editable.Factory.getInstance().newEditable("")
  private var imeBatchDepth: Int = 0

  private val touchpadTickRunnable = object : Runnable {
    override fun run() {
      touchpadController.onTick(SystemClock.uptimeMillis())
    }
  }

  private val physicalTouchpadTickRunnable = object : Runnable {
    override fun run() {
      physicalTouchpadController.onTick(SystemClock.uptimeMillis())
    }
  }

  private val physicalTouchpadController: PhysicalTouchpadController = PhysicalTouchpadController(
    pointerController = pointerController,
    sink = object : VirtualTouchpadController.ActionSink {
      override fun moveCursor(x: Int, y: Int) {
        if (viewOnlyMode) return
        engine.sendPointerMove(x, y)
      }

      override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
        if (viewOnlyMode) return
        if (isDown) onBeforePointerInteraction()
        dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
      }

      override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
        if (viewOnlyMode) return
        onBeforePointerInteraction()
        engine.sendPointerScroll(deltaX, deltaY, x, y)
      }

      override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
        if (viewOnlyMode) return
        dispatchRemoteShortcut(shortcut)
      }

      override fun appSwitcherBegin(forward: Boolean) {
        if (viewOnlyMode) return
        beginAppSwitcher(forward = forward, sourceTag = "PHYS_TOUCHPAD")
      }

      override fun appSwitcherStep(forward: Boolean) {
        if (viewOnlyMode) return
        stepAppSwitcher(forward = forward)
      }

      override fun appSwitcherEnd(cancel: Boolean) {
        endAppSwitcher(cancel = cancel)
      }

      override fun nativePinchBegin(centerX: Int, centerY: Int): Boolean {
        if (viewOnlyMode || !windowsStreamNativePinchEnabled) return false
        val contacts = synthesizedPinchSession.begin(
          cursorX = centerX,
          cursorY = centerY,
          desktopWidth = pointerController.desktopWidth,
          desktopHeight = pointerController.desktopHeight,
        )
        if (contacts.isEmpty()) return false
        onBeforePointerInteraction()
        engine.sendTouchFrame(contacts)
        return true
      }

      override fun nativePinchUpdate(scaleFactor: Float) {
        if (viewOnlyMode) return
        val contacts = synthesizedPinchSession.update(scaleFactor)
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
      }

      override fun nativePinchEnd(cancel: Boolean) {
        val contacts = synthesizedPinchSession.end(cancel)
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
      }

      override fun haptic(cue: VirtualTouchpadController.HapticCue) = Unit

      override fun scheduleTick(delayMs: Long) {
        removeCallbacks(physicalTouchpadTickRunnable)
        postDelayed(physicalTouchpadTickRunnable, delayMs.coerceAtLeast(1L))
      }

      override fun cancelTick() {
        removeCallbacks(physicalTouchpadTickRunnable)
      }
    },
    naturalScroll = initialNaturalScroll,
    threeFingerDrag = initialThreeFingerDrag,
    pointerAcceleration = initialPointerAcceleration,
  )

  private var cachedPhysicalTouchpadDeviceId: Int = Int.MIN_VALUE
  private var cachedPhysicalTouchpadSource: Int = 0
  private var cachedPhysicalTouchpadGeometry: PhysicalTouchpadGeometry = PhysicalTouchpadGeometry()

  private val touchpadController: VirtualTouchpadController = VirtualTouchpadController(
    pointerController = pointerController,
    sink = object : VirtualTouchpadController.ActionSink {
      override fun moveCursor(x: Int, y: Int) {
        if (viewOnlyMode) return
        engine.sendPointerMove(x, y)
      }

      override fun mouseButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
        if (viewOnlyMode) return
        if (isDown) onBeforePointerInteraction()
        dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
      }

      override fun scroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
        if (viewOnlyMode) return
        onBeforePointerInteraction()
        engine.sendPointerScroll(deltaX, deltaY, x, y)
      }

      override fun triggerShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
        if (viewOnlyMode) return
        dispatchRemoteShortcut(shortcut)
      }

      override fun appSwitcherBegin(forward: Boolean) {
        if (viewOnlyMode) return
        beginAppSwitcher(forward = forward, sourceTag = "TOUCHPAD")
      }

      override fun appSwitcherStep(forward: Boolean) {
        if (viewOnlyMode) return
        stepAppSwitcher(forward = forward)
      }

      override fun appSwitcherEnd(cancel: Boolean) {
        endAppSwitcher(cancel = cancel)
      }

      override fun nativePinchBegin(centerX: Int, centerY: Int): Boolean {
        if (viewOnlyMode || !windowsStreamNativePinchEnabled) return false
        val contacts = synthesizedPinchSession.begin(
          cursorX = centerX,
          cursorY = centerY,
          desktopWidth = pointerController.desktopWidth,
          desktopHeight = pointerController.desktopHeight,
        )
        if (contacts.isEmpty()) return false
        onBeforePointerInteraction()
        engine.sendTouchFrame(contacts)
        return true
      }

      override fun nativePinchUpdate(scaleFactor: Float) {
        if (viewOnlyMode) return
        val contacts = synthesizedPinchSession.update(scaleFactor)
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
      }

      override fun nativePinchEnd(cancel: Boolean) {
        val contacts = synthesizedPinchSession.end(cancel)
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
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
        removeCallbacks(touchpadTickRunnable)
        postDelayed(touchpadTickRunnable, delayMs.coerceAtLeast(1L))
      }

      override fun cancelTick() {
        removeCallbacks(touchpadTickRunnable)
      }
    },
    touchInputMode = initialTouchInputMode,
    naturalScroll = initialNaturalScroll,
    density = resources.displayMetrics.density,
    threeFingerDrag = initialThreeFingerDrag,
    pointerAcceleration = initialPointerAcceleration,
  )

  init {
    isFocusable = true
    isFocusableInTouchMode = true
    holder.addCallback(this)
    setOnCapturedPointerListener(this)
  }

  fun setPointerCaptureEnabled(enabled: Boolean) {
    if (pointerCaptureEnabled == enabled) return
    pointerCaptureEnabled = enabled
    userReleasedPointerCapture = false
    Log.i(
      "LdqPointer",
      "setPointerCaptureEnabled=$enabled hasWindowFocus=${hasWindowFocus()} overlaySuspended=$captureSuspendedByOverlay",
    )
    if (enabled && hasWindowFocus() && !captureSuspendedByOverlay && !anyOnScreenKeyboardActive && !viewOnlyMode) {
      requestFocus()
      requestPointerCapture()
    } else if (!enabled && hasPointerCapture()) {
      releasePointerCapture()
    }
  }

  private fun clearPendingRecaptureState() {
    pendingMouseRecapture = false
    pendingTouchRecapture = false
    suppressReleasedMouseAction = false
  }

  fun setCaptureSuspendedByOverlay(suspended: Boolean) {
    if (captureSuspendedByOverlay == suspended) return
    captureSuspendedByOverlay = suspended
    Log.i("LdqPointer", "setCaptureSuspendedByOverlay=$suspended hasCapture=${hasPointerCapture()}")
    if (suspended) {
      clearPendingRecaptureState()
      windowsStylusController.cancelIfActive()?.let { engine.sendPenEvent(it) }
      if (hasPointerCapture()) {
        releasePointerCapture()
      }
    } else {
      post { requestPointerCaptureIfEligible("overlay_closed") }
    }
  }

  fun requestPointerCaptureIfEligible(reason: String = "eligible") {
    if (
      pointerCaptureEnabled &&
      hasWindowFocus() &&
      !userReleasedPointerCapture &&
      !captureSuspendedByOverlay &&
      !anyOnScreenKeyboardActive &&
      !viewOnlyMode &&
      !hasPointerCapture()
    ) {
      Log.i("LdqPointer", "requestPointerCaptureIfEligible($reason)")
      requestFocus()
      requestPointerCapture()
    }
  }

  fun requestPointerCaptureByUser(reason: String = "user", allowDuringOverlay: Boolean = false) {
    if (viewOnlyMode) return
    if (captureSuspendedByOverlay && !allowDuringOverlay) {
      clearPendingRecaptureState()
      Log.i("LdqPointer", "Skip requestPointerCaptureByUser($reason): overlay suspended")
      return
    }
    userReleasedPointerCapture = false
    if (allowDuringOverlay) {
      captureSuspendedByOverlay = false
    }
    Log.i(
      "LdqPointer",
      "requestPointerCaptureByUser($reason) enabled=$pointerCaptureEnabled hasWindowFocus=${hasWindowFocus()}",
    )
    if (pointerCaptureEnabled && hasWindowFocus() && !anyOnScreenKeyboardActive && !viewOnlyMode) {
      requestFocus()
      post {
        if (
          pointerCaptureEnabled &&
          hasWindowFocus() &&
          !anyOnScreenKeyboardActive &&
          !viewOnlyMode &&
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

  fun releasePointerCaptureByUser(reason: String = "user") {
    userReleasedPointerCapture = true
    Log.i("LdqPointer", "releasePointerCaptureByUser($reason) hasCapture=${hasPointerCapture()}")
    if (hasPointerCapture()) {
      releasePointerCapture()
    }
  }

  fun releasePointerCaptureForTransition(reason: String = "transition") {
    clearPendingRecaptureState()
    if (hasPointerCapture()) {
      Log.i("LdqPointer", "releasePointerCaptureForTransition($reason)")
      releasePointerCapture()
    }
  }

  fun isUserReleasedCapture(): Boolean = userReleasedPointerCapture

  fun updateTouchConfig(
    mode: TouchInputMode,
    naturalScroll: Boolean,
    threeFingerDrag: Boolean = touchpadController.threeFingerDrag,
    pointerAcceleration: Boolean = touchpadController.pointerAcceleration,
  ) {
    touchpadController.updateConfig(
      mode = mode,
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
    windowsNativeTouchRouter.updateConfig(
      gesturesEnabled = windowsNativeTouchGesturesEnabled,
      density = resources.displayMetrics.density,
      naturalScroll = naturalScroll,
    )
  }

  fun setMacOsHost(enabled: Boolean) {
    macOsHostMode = enabled
  }

  fun setWindowsNativeTouchGesturesEnabled(enabled: Boolean) {
    if (windowsNativeTouchGesturesEnabled != enabled) {
      windowsNativeTouchGesturesEnabled = enabled
      windowsNativeTouchRouter.updateConfig(
        gesturesEnabled = enabled,
        density = resources.displayMetrics.density,
        naturalScroll = touchpadController.naturalScroll,
      )
      if (!enabled) {
        endAppSwitcher(cancel = true)
      }
    }
  }

  fun setWindowsStreamNativePinchEnabled(enabled: Boolean) {
    if (windowsStreamNativePinchEnabled != enabled) {
      windowsStreamNativePinchEnabled = enabled
      if (!enabled) {
        val contacts = synthesizedPinchSession.end(cancel = true)
        if (contacts.isNotEmpty()) {
          engine.sendTouchFrame(contacts)
        }
      }
    }
  }

  fun setWindowsNativeStylusConfig(enabled: Boolean, sideButtonAsEraser: Boolean) {
    val changed = windowsStylusController.enabled != enabled ||
      windowsStylusController.sideButtonAsEraser != sideButtonAsEraser
    val cancelEv = windowsStylusController.updateConfig(
      enabled = enabled,
      sideButtonAsEraser = sideButtonAsEraser,
    )
    if (changed) {
      Log.i("LdqStylus", "config enabled=$enabled sideButtonAsEraser=$sideButtonAsEraser")
    }
    if (cancelEv != null) {
      engine.sendPenEvent(cancelEv)
    }
  }

  private fun resetAllGestureSessions(cancelNativeContacts: Boolean = true) {
    touchpadController.reset()
    physicalTouchpadController.reset()
    windowsNativeTouchRouter.reset(cancelAppSwitcher = true)
    endAppSwitcher(cancel = true)
    val pinchCancel = synthesizedPinchSession.end(cancel = true)
    if (pinchCancel.isNotEmpty()) {
      engine.sendTouchFrame(pinchCancel)
    }
    edgeGestureDetector.reset()
    if (cancelNativeContacts) {
      windowsStylusController.cancelIfActive()?.let { engine.sendPenEvent(it) }
      val activeCancel = touchBoundsFilter.cancelAllActiveContacts(
        viewW = width,
        viewH = height,
        desktopW = pointerController.desktopWidth,
        desktopH = pointerController.desktopHeight,
      )
      if (activeCancel.isNotEmpty()) {
        engine.sendTouchFrame(activeCancel)
      }
    } else {
      windowsStylusController.resetLocalState()
      touchBoundsFilter.reset()
    }
  }

  fun setViewOnlyMode(enabled: Boolean) {
    if (viewOnlyMode != enabled) {
      viewOnlyMode = enabled
      if (enabled) {
        resetAllGestureSessions(cancelNativeContacts = true)
        pendingTouchRecapture = false
        pendingMouseRecapture = false
        suppressReleasedMouseAction = false
        val x = pointerController.cursorX
        val y = pointerController.cursorY
        pointerController.resetButtons().forEach { button ->
          engine.sendPointerButton(button, isDown = false, x = x, y = y)
        }
        if (imeInputEnabled) {
          setSoftKeyboardActive(false)
        }
        virtualPcKeyboardActive = false
        if (hasPointerCapture()) {
          releasePointerCapture()
        }
      } else {
        post { requestPointerCaptureIfEligible("view_only_disabled") }
      }
    }
  }

  fun setTabletMultiTouchMode(enabled: Boolean) {
    if (tabletMultiTouchEnabled != enabled) {
      tabletMultiTouchEnabled = enabled
      resetAllGestureSessions(cancelNativeContacts = true)
      pendingTouchRecapture = false
    }
  }

  fun setAndroidEdgeGesturesEnabled(enabled: Boolean) {
    if (androidEdgeGesturesEnabled != enabled) {
      androidEdgeGesturesEnabled = enabled
      edgeGestureDetector.reset()
      touchBoundsFilter.reset()
    }
  }

  fun setVirtualPcKeyboardActive(active: Boolean) {
    virtualPcKeyboardActive = active
    if (active && hasPointerCapture()) {
      releasePointerCaptureByUser("pc_keyboard")
    }
  }

  private fun dispatchPointerButtonWithKeyboardSync(
    button: RdpMouseButton,
    isDown: Boolean,
    x: Int,
    y: Int,
  ) {
    if (isDown) {
      onPointerButtonChanged(true)
      engine.sendPointerButton(button, isDown = true, x = x, y = y)
    } else {
      engine.sendPointerButton(button, isDown = false, x = x, y = y)
      onPointerButtonChanged(false)
    }
  }

  fun setSoftKeyboardActive(active: Boolean) {
    if (active) {
      if (viewOnlyMode) return
      imeInputEnabled = true
      if (hasPointerCapture()) {
        releasePointerCaptureByUser("soft_keyboard")
      }
      isFocusable = true
      isFocusableInTouchMode = true
      requestFocus()
      onImeComposingChanged(currentComposingText())
      post {
        if (!imeInputEnabled) return@post
        requestFocus()
        val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
        imm?.restartInput(this)
        imm?.showSoftInput(this, 0)
      }
    } else {
      imeInputEnabled = false
      imeBatchDepth = 0
      imeEditable.clear()
      onImeComposingChanged("")
      val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      imm?.hideSoftInputFromWindow(windowToken, 0)
    }
  }

  fun isSoftKeyboardActive(): Boolean = imeInputEnabled

  override fun onCheckIsTextEditor(): Boolean = imeInputEnabled

  override fun onCreateInputConnection(outAttrs: EditorInfo): InputConnection {
    outAttrs.inputType = InputType.TYPE_CLASS_TEXT or
      InputType.TYPE_TEXT_FLAG_MULTI_LINE or
      InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
    outAttrs.imeOptions = EditorInfo.IME_ACTION_NONE or
      EditorInfo.IME_FLAG_NO_EXTRACT_UI or
      EditorInfo.IME_FLAG_NO_FULLSCREEN
    return RemoteInputConnection()
  }

  private fun currentComposingText(): String {
    val start = BaseInputConnection.getComposingSpanStart(imeEditable)
    val end = BaseInputConnection.getComposingSpanEnd(imeEditable)
    return if (start >= 0 && end > start && end <= imeEditable.length) {
      imeEditable.subSequence(start, end).toString()
    } else {
      ""
    }
  }

  private fun trimEditableBufferIfIdle() {
    if (imeBatchDepth > 0 || imeEditable.length <= 256) return
    val start = BaseInputConnection.getComposingSpanStart(imeEditable)
    val end = BaseInputConnection.getComposingSpanEnd(imeEditable)
    if (start >= 0 && end > start) return
    val tail = imeEditable.subSequence(imeEditable.length - 32, imeEditable.length).toString()
    imeEditable.replace(0, imeEditable.length, tail)
    Selection.setSelection(imeEditable, imeEditable.length)
  }

  private inner class RemoteInputConnection : BaseInputConnection(this@RdpSurfaceView, true) {
    override fun getEditable(): Editable = imeEditable

    override fun beginBatchEdit(): Boolean {
      imeBatchDepth++
      return super.beginBatchEdit()
    }

    override fun endBatchEdit(): Boolean {
      imeBatchDepth = (imeBatchDepth - 1).coerceAtLeast(0)
      trimEditableBufferIfIdle()
      return super.endBatchEdit()
    }

    override fun setComposingText(text: CharSequence?, newCursorPosition: Int): Boolean {
      val ok = super.setComposingText(text, newCursorPosition)
      onImeComposingChanged(currentComposingText())
      return ok
    }

    override fun commitText(text: CharSequence?, newCursorPosition: Int): Boolean {
      if (viewOnlyMode) return false
      val committed = text?.toString().orEmpty()
      val ok = super.commitText(text, newCursorPosition)
      onImeComposingChanged(currentComposingText())
      if (committed.isNotEmpty()) {
        onImeCommitText(committed)
      }
      trimEditableBufferIfIdle()
      return ok
    }

    override fun finishComposingText(): Boolean {
      if (viewOnlyMode) {
        onImeComposingChanged("")
        return false
      }
      val leftover = currentComposingText()
      val ok = super.finishComposingText()
      onImeComposingChanged("")
      if (leftover.isNotEmpty()) {
        onImeCommitText(leftover)
      }
      trimEditableBufferIfIdle()
      return ok
    }

    override fun deleteSurroundingText(beforeLength: Int, afterLength: Int): Boolean {
      if (viewOnlyMode) return false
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
      onImeComposingChanged(currentComposingText())
      if (remoteDeletes > 0) {
        onImeDeleteBackward(remoteDeletes)
      }
      return ok
    }

    override fun deleteSurroundingTextInCodePoints(beforeLength: Int, afterLength: Int): Boolean {
      return deleteSurroundingText(beforeLength, afterLength)
    }

    override fun performEditorAction(actionCode: Int): Boolean {
      if (viewOnlyMode) return false
      return when (actionCode) {
        EditorInfo.IME_ACTION_DONE,
        EditorInfo.IME_ACTION_GO,
        EditorInfo.IME_ACTION_NEXT,
        EditorInfo.IME_ACTION_SEARCH,
        EditorInfo.IME_ACTION_SEND -> {
          onImeActionEnter()
          true
        }
        else -> super.performEditorAction(actionCode)
      }
    }
  }

  override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
    if (shouldHandleVirtualImeKey(event) &&
      onImeKeyEvent(keyCode, true, event.unicodeChar)
    ) {
      return true
    }
    return super.onKeyDown(keyCode, event)
  }

  override fun onKeyUp(keyCode: Int, event: KeyEvent): Boolean {
    if (shouldHandleVirtualImeKey(event) &&
      onImeKeyEvent(keyCode, false, event.unicodeChar)
    ) {
      return true
    }
    return super.onKeyUp(keyCode, event)
  }

  @Suppress("DEPRECATION")
  override fun onKeyMultiple(keyCode: Int, repeatCount: Int, event: KeyEvent): Boolean {
    if (viewOnlyMode) return super.onKeyMultiple(keyCode, repeatCount, event)
    val chars = event.characters
    if (imeInputEnabled && keyCode == KeyEvent.KEYCODE_UNKNOWN && !chars.isNullOrEmpty()) {
      onImeCommitText(chars)
      return true
    }
    return super.onKeyMultiple(keyCode, repeatCount, event)
  }

  private fun shouldHandleVirtualImeKey(event: KeyEvent): Boolean {
    if (viewOnlyMode || !imeInputEnabled) return false
    if (event.device?.isVirtual == false) return false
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

  override fun surfaceCreated(holder: SurfaceHolder) {
    if (shouldAllowSurfaceAttach()) {
      engine.attachSurface(holder.surface, width, height)
      onSurfaceAttached()
    }
    touchpadController.updateViewportSize(width, height)
    if (pointerCaptureEnabled && hasWindowFocus() && !userReleasedPointerCapture && !captureSuspendedByOverlay && !imeInputEnabled && !viewOnlyMode) {
      post {
        requestPointerCaptureIfEligible("surface_created")
      }
    }
  }

  override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) {
    if (shouldAllowSurfaceAttach()) {
      engine.attachSurface(holder.surface, width, height)
    }
    touchpadController.updateViewportSize(width, height)
    updateSystemGestureExclusions(width, height)
  }

  override fun surfaceDestroyed(holder: SurfaceHolder) {
    resetAllGestureSessions(cancelNativeContacts = true)
    engine.detachSurface(holder.surface)
  }

  override fun onAttachedToWindow() {
    super.onAttachedToWindow()
    post { requestPointerCaptureIfEligible("attached") }
  }

  override fun onDetachedFromWindow() {
    releasePointerCaptureForTransition("detached")
    resetAllGestureSessions(cancelNativeContacts = true)
    super.onDetachedFromWindow()
  }

  override fun onWindowFocusChanged(hasWindowFocus: Boolean) {
    super.onWindowFocusChanged(hasWindowFocus)
    if (!hasWindowFocus) {
      releasePointerCaptureForTransition("window_focus_lost")
      resetAllGestureSessions(cancelNativeContacts = true)
    }
  }

  override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
    super.onSizeChanged(w, h, oldw, oldh)
    touchpadController.updateViewportSize(w, h)
    updateSystemGestureExclusions(w, h)
  }

  private val windowLocation = IntArray(2)
  private var userReleasedPointerCapture = false
  private var captureSuspendedByOverlay = false
  private var suppressReleasedMouseAction = false
  private var pendingMouseRecapture = false
  private var pendingTouchRecapture = false
  private var touchDownX = 0f
  private var touchDownY = 0f
  private val touchSlopPx = android.view.ViewConfiguration.get(context).scaledTouchSlop.toFloat()

  private fun isPointInOverlay(localX: Float, localY: Float): Boolean {
    getLocationInWindow(windowLocation)
    val windowX = windowLocation[0] + localX
    val windowY = windowLocation[1] + localY
    return isOverlayPointBlocked(windowX, windowY)
  }

  private fun beginMouseRecaptureOnPress(event: MotionEvent) {
    RdpInputSessionBridge.notifyPointerInteraction()
    val (x, y) = pointerController.moveAbsolute(event.x, event.y, width, height)
    engine.sendPointerMove(x, y)
    requestFocus()
    suppressReleasedMouseAction = true
    pendingMouseRecapture = true
  }

  private fun finishMouseRecaptureOnRelease(event: MotionEvent, reason: String) {
    suppressReleasedMouseAction = false
    if (!pendingMouseRecapture) return
    pendingMouseRecapture = false
    val (x, y) = pointerController.moveAbsolute(event.x, event.y, width, height)
    engine.sendPointerMove(x, y)
    requestPointerCaptureByUser(reason)
  }

  override fun onPointerCaptureChange(hasCapture: Boolean) {
    super.onPointerCaptureChange(hasCapture)
    Log.i("LdqPointer", "onPointerCaptureChange=$hasCapture userReleased=$userReleasedPointerCapture")
    if (hasCapture) {
      userReleasedPointerCapture = false
    }
    suppressReleasedMouseAction = false
    pendingMouseRecapture = false
    pendingTouchRecapture = false
    if (!hasCapture) {
      physicalTouchpadController.reset()
      cachedPhysicalTouchpadDeviceId = Int.MIN_VALUE
      val x = pointerController.cursorX
      val y = pointerController.cursorY
      pointerController.resetButtons().forEach { button ->
        engine.sendPointerButton(button, isDown = false, x = x, y = y)
      }
    }
    RdpInputSessionBridge.recordEvent(
      if (hasCapture) "POINTER: 已启用沉浸式鼠标" else "POINTER: 已关闭沉浸式鼠标"
    )
    onCaptureStateChanged(hasCapture)
  }

  private fun resolvePhysicalTouchpadGeometry(event: MotionEvent): PhysicalTouchpadGeometry {
    if (event.deviceId == cachedPhysicalTouchpadDeviceId && event.source == cachedPhysicalTouchpadSource) {
      return cachedPhysicalTouchpadGeometry
    }
    val geom = PhysicalTouchpadController.extractGeometry(event.device, event.source)
    cachedPhysicalTouchpadDeviceId = event.deviceId
    cachedPhysicalTouchpadSource = event.source
    cachedPhysicalTouchpadGeometry = geom
    Log.i(
      "LdqPointer",
      "Physical touchpad detected: dev=${event.device?.name} src=0x${event.source.toString(16)} " +
        "x=[${geom.minX}..${geom.maxX},res=${geom.resXUnitsPerMm}] " +
        "y=[${geom.minY}..${geom.maxY},res=${geom.resYUnitsPerMm}] " +
        "normDp=${geom.normalizedWidthDp()}x${geom.normalizedHeightDp()}",
    )
    return geom
  }

  private fun handlePhysicalTouchpadMotionEvent(event: MotionEvent) {
    val actionMasked = event.actionMasked
    if (actionMasked == MotionEvent.ACTION_SCROLL) {
      RdpInputSessionBridge.notifyPointerInteraction()
      onBeforePointerInteraction()
      val hScroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
      val vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
      physicalTouchpadController.onScroll(hScroll, vScroll)
      return
    }
    if (actionMasked == MotionEvent.ACTION_DOWN ||
      actionMasked == MotionEvent.ACTION_POINTER_DOWN ||
      actionMasked == MotionEvent.ACTION_BUTTON_PRESS
    ) {
      RdpInputSessionBridge.notifyPointerInteraction()
    }
    val geometry = resolvePhysicalTouchpadGeometry(event)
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
      geometry = geometry,
    )
  }

  override fun onCapturedPointer(view: View, event: MotionEvent): Boolean {
    if (viewOnlyMode) return true
    if (windowsStylusController.enabled && findStylusPointerIndex(event) >= 0) {
      return false
    }
    onPointerInputSourceChanged(false)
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
        engine.sendPointerMove(x, y)
      }
      MotionEvent.ACTION_DOWN,
      MotionEvent.ACTION_UP,
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> {
        if (event.actionMasked == MotionEvent.ACTION_DOWN || event.actionMasked == MotionEvent.ACTION_BUTTON_PRESS) {
          RdpInputSessionBridge.notifyPointerInteraction()
          onBeforePointerInteraction()
        }
        val (x, y) = pointerController.moveRelative(event.x, event.y)
        pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
          dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
        }
      }
      MotionEvent.ACTION_SCROLL -> {
        RdpInputSessionBridge.notifyPointerInteraction()
        onBeforePointerInteraction()
        val hScroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
        val vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
        engine.sendPointerScroll(hScroll, vScroll, pointerController.cursorX, pointerController.cursorY)
      }
    }
    return true
  }

  override fun onTrackballEvent(event: MotionEvent): Boolean {
    if (viewOnlyMode) return true
    return super.onTrackballEvent(event)
  }

  private fun isStylusToolType(toolType: Int): Boolean =
    toolType == MotionEvent.TOOL_TYPE_STYLUS || toolType == MotionEvent.TOOL_TYPE_ERASER

  private fun findStylusPointerIndex(event: MotionEvent): Int {
    if (event.pointerCount <= 0) return -1
    val actionIdx = event.actionIndex.coerceIn(0, event.pointerCount - 1)
    if (isStylusToolType(event.getToolType(actionIdx))) return actionIdx
    for (i in 0 until event.pointerCount) {
      if (isStylusToolType(event.getToolType(i))) return i
    }
    return if (
      event.isFromSource(InputDevice.SOURCE_STYLUS) &&
      !PhysicalTouchpadController.isPointerMouseOrTouchpadSource(event.source)
    ) {
      actionIdx
    } else {
      -1
    }
  }

  private fun isStylusBarrelPressed(event: MotionEvent): Boolean {
    val bs = event.buttonState
    return (bs and (MotionEvent.BUTTON_STYLUS_PRIMARY or MotionEvent.BUTTON_SECONDARY)) != 0
  }

  private fun buildStylusSample(
    event: MotionEvent,
    pointerIndex: Int,
    historyPos: Int = -1,
    xOffsetPx: Float = 0f,
    yOffsetPx: Float = 0f,
  ): WindowsNativeStylusController.StylusSample {
    val isEraser = event.getToolType(pointerIndex) == MotionEvent.TOOL_TYPE_ERASER
    val barrel = isStylusBarrelPressed(event)
    return if (historyPos >= 0) {
      WindowsNativeStylusController.StylusSample(
        xPx = event.getHistoricalX(pointerIndex, historyPos) + xOffsetPx,
        yPx = event.getHistoricalY(pointerIndex, historyPos) + yOffsetPx,
        pressure = event.getHistoricalPressure(pointerIndex, historyPos),
        tiltRad = event.getHistoricalAxisValue(MotionEvent.AXIS_TILT, pointerIndex, historyPos),
        orientationRad = event.getHistoricalOrientation(pointerIndex, historyPos),
        barrelPressed = barrel,
        isHardwareEraser = isEraser,
        eventTimeMs = event.getHistoricalEventTime(historyPos),
        isHistorical = true,
      )
    } else {
      WindowsNativeStylusController.StylusSample(
        xPx = event.getX(pointerIndex) + xOffsetPx,
        yPx = event.getY(pointerIndex) + yOffsetPx,
        pressure = event.getPressure(pointerIndex),
        tiltRad = event.getAxisValue(MotionEvent.AXIS_TILT, pointerIndex),
        orientationRad = event.getOrientation(pointerIndex),
        barrelPressed = barrel,
        isHardwareEraser = isEraser,
        eventTimeMs = event.eventTime,
        isHistorical = false,
      )
    }
  }

  private fun cancelFingerGesturesForStylus() {
    pendingTouchRecapture = false
    touchpadController.reset()
    physicalTouchpadController.reset()
    windowsNativeTouchRouter.reset(cancelAppSwitcher = true)
    endAppSwitcher(cancel = true)
    val pinchCancel = synthesizedPinchSession.end(cancel = true)
    if (pinchCancel.isNotEmpty()) {
      engine.sendTouchFrame(pinchCancel)
    }
    edgeGestureDetector.reset()
    val activeCancel = touchBoundsFilter.cancelAllActiveContacts(
      viewW = width,
      viewH = height,
      desktopW = pointerController.desktopWidth,
      desktopH = pointerController.desktopHeight,
    )
    if (activeCancel.isNotEmpty()) {
      engine.sendTouchFrame(activeCancel)
    }
  }

  /**
   * Activity-level entry point called from [RemoteSessionActivity.dispatchGenericMotionEvent] so
   * S Pen hover (`ACTION_HOVER_ENTER/MOVE/EXIT`) and hover side-button events bypass Jetpack
   * Compose's `AndroidComposeView` hover consumption while still honoring Compose overlays.
   */
  fun dispatchActivityStylusGenericMotionEvent(windowEvent: MotionEvent): Boolean {
    if (!windowsStylusController.enabled || !isAttachedToWindow || width <= 0 || height <= 0) {
      return false
    }
    val idx = findStylusPointerIndex(windowEvent)
    if (idx < 0) return false
    val action = when (windowEvent.actionMasked) {
      MotionEvent.ACTION_HOVER_ENTER -> WindowsNativeStylusController.StylusAction.HOVER_ENTER
      MotionEvent.ACTION_HOVER_MOVE,
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> WindowsNativeStylusController.StylusAction.HOVER_MOVE
      MotionEvent.ACTION_HOVER_EXIT -> WindowsNativeStylusController.StylusAction.HOVER_EXIT
      else -> return false
    }
    if (viewOnlyMode) return action != WindowsNativeStylusController.StylusAction.HOVER_EXIT
    if (captureSuspendedByOverlay) {
      windowsStylusController.cancelIfActive()?.let { engine.sendPenEvent(it) }
      return false
    }
    getLocationInWindow(windowLocation)
    val windowX = windowEvent.getX(idx)
    val windowY = windowEvent.getY(idx)
    val localX = windowX - windowLocation[0]
    val localY = windowY - windowLocation[1]
    if (action != WindowsNativeStylusController.StylusAction.HOVER_EXIT) {
      val overOverlay = isOverlayPointBlocked(windowX, windowY)
      val outsideCanvas = localX < 0f || localX >= width || localY < 0f || localY >= height
      if (overOverlay || outsideCanvas) {
        windowsStylusController.exitHoverIfHovering()?.let { engine.sendPenEvent(it) }
        return false
      }
      cancelFingerGesturesForStylus()
      onPointerInputSourceChanged(false)
    }
    val wasActive = windowsStylusController.isStylusActive()
    val sample = buildStylusSample(
      event = windowEvent,
      pointerIndex = idx,
      xOffsetPx = -windowLocation[0].toFloat(),
      yOffsetPx = -windowLocation[1].toFloat(),
    )
    windowsStylusController.onStylusEvent(
      action = action,
      sample = sample,
      viewW = width,
      viewH = height,
      desktopW = pointerController.desktopWidth,
      desktopH = pointerController.desktopHeight,
    )?.let { penEv ->
      if (!wasActive || action == WindowsNativeStylusController.StylusAction.HOVER_EXIT) {
        Log.i(
          "LdqStylus",
          "hover action=$action phase=${penEv.phase} flags=0x${penEv.flags.toString(16)} pt=(${penEv.x},${penEv.y}) tilt=(${penEv.tiltX},${penEv.tiltY})",
        )
      }
      engine.sendPenEvent(penEv)
    }
    return action != WindowsNativeStylusController.StylusAction.HOVER_EXIT
  }

  /**
   * Activity-level entry point called from [RemoteSessionActivity.dispatchGenericMotionEvent] so
   * standard-mode (`usePointerCapture == false`) mouse and system-translated touchpad hover events
   * (`ACTION_HOVER_MOVE`) bypass Jetpack Compose's `AndroidComposeView` hover consumption while
   * still honoring blocking Compose overlays.
   */
  fun dispatchActivityPointerHoverEvent(windowEvent: MotionEvent): Boolean {
    if (viewOnlyMode || pointerCaptureEnabled || hasPointerCapture() || captureSuspendedByOverlay) {
      return false
    }
    if (!isAttachedToWindow || width <= 0 || height <= 0) return false
    if (windowEvent.actionMasked != MotionEvent.ACTION_HOVER_MOVE) return false
    if (!windowEvent.isFromSource(InputDevice.SOURCE_MOUSE)) return false
    if (windowsStylusController.enabled && findStylusPointerIndex(windowEvent) >= 0) {
      return false
    }
    getLocationInWindow(windowLocation)
    val windowX = windowEvent.x
    val windowY = windowEvent.y
    val localX = windowX - windowLocation[0]
    val localY = windowY - windowLocation[1]
    if (localX < 0f || localX >= width || localY < 0f || localY >= height) {
      return false
    }
    if (isOverlayPointBlocked(windowX, windowY)) {
      return false
    }
    onPointerInputSourceChanged(false)
    val (x, y) = pointerController.moveAbsolute(localX, localY, width, height)
    engine.sendPointerMove(x, y)
    return true
  }

  private fun handleStylusHoverOrButtonEvent(event: MotionEvent): Boolean {
    if (!windowsStylusController.enabled) return false
    val idx = findStylusPointerIndex(event)
    if (idx < 0) return false
    if (viewOnlyMode) return true
    if (captureSuspendedByOverlay) {
      windowsStylusController.cancelIfActive()?.let { engine.sendPenEvent(it) }
      return false
    }
    val localX = event.getX(idx)
    val localY = event.getY(idx)
    if (event.actionMasked != MotionEvent.ACTION_HOVER_EXIT && isPointInOverlay(localX, localY)) {
      windowsStylusController.exitHoverIfHovering()?.let { engine.sendPenEvent(it) }
      return false
    }
    val action = when (event.actionMasked) {
      MotionEvent.ACTION_HOVER_ENTER -> WindowsNativeStylusController.StylusAction.HOVER_ENTER
      MotionEvent.ACTION_HOVER_MOVE,
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> WindowsNativeStylusController.StylusAction.HOVER_MOVE
      MotionEvent.ACTION_HOVER_EXIT -> WindowsNativeStylusController.StylusAction.HOVER_EXIT
      else -> return false
    }
    if (action != WindowsNativeStylusController.StylusAction.HOVER_EXIT) {
      cancelFingerGesturesForStylus()
      onPointerInputSourceChanged(false)
    }
    val wasActive = windowsStylusController.isStylusActive()
    val sample = buildStylusSample(event, idx)
    windowsStylusController.onStylusEvent(
      action = action,
      sample = sample,
      viewW = width,
      viewH = height,
      desktopW = pointerController.desktopWidth,
      desktopH = pointerController.desktopHeight,
    )?.let { penEv ->
      if (!wasActive || action == WindowsNativeStylusController.StylusAction.HOVER_EXIT) {
        Log.i(
          "LdqStylus",
          "viewHover action=$action phase=${penEv.phase} flags=0x${penEv.flags.toString(16)} pt=(${penEv.x},${penEv.y})",
        )
      }
      engine.sendPenEvent(penEv)
    }
    return true
  }

  override fun onHoverEvent(event: MotionEvent): Boolean {
    if (handleStylusHoverOrButtonEvent(event)) {
      return true
    }
    return super.onHoverEvent(event)
  }

  override fun onGenericMotionEvent(event: MotionEvent): Boolean {
    if (viewOnlyMode) return true
    if (handleStylusHoverOrButtonEvent(event)) {
      return true
    }
    if (PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(event.source)) {
      if (captureSuspendedByOverlay) {
        clearPendingRecaptureState()
        return false
      }
      onPointerInputSourceChanged(false)
      handlePhysicalTouchpadMotionEvent(event)
      return true
    }
    if (!event.isFromSource(InputDevice.SOURCE_MOUSE)) {
      return super.onGenericMotionEvent(event)
    }

    if (captureSuspendedByOverlay) {
      clearPendingRecaptureState()
      return false
    }
    onPointerInputSourceChanged(false)

    if (pointerCaptureEnabled && !hasPointerCapture()) {
      if (isPointInOverlay(event.x, event.y)) {
        if (event.actionMasked == MotionEvent.ACTION_BUTTON_PRESS) {
          Log.i("LdqPointer", "Ignore generic press over overlay (${event.x}, ${event.y})")
        }
        clearPendingRecaptureState()
        return false
      }
      when (event.actionMasked) {
        MotionEvent.ACTION_BUTTON_PRESS -> {
          RdpInputSessionBridge.notifyPointerInteraction()
          beginMouseRecaptureOnPress(event)
        }
        MotionEvent.ACTION_BUTTON_RELEASE -> {
          finishMouseRecaptureOnRelease(event, "generic_button_release")
        }
        MotionEvent.ACTION_SCROLL -> {
          RdpInputSessionBridge.notifyPointerInteraction()
        }
      }
      return true
    }

    val (x, y) = pointerController.moveAbsolute(event.x, event.y, width, height)
    when (event.actionMasked) {
      MotionEvent.ACTION_HOVER_MOVE,
      MotionEvent.ACTION_MOVE -> engine.sendPointerMove(x, y)
      MotionEvent.ACTION_BUTTON_PRESS,
      MotionEvent.ACTION_BUTTON_RELEASE -> {
        if (event.actionMasked == MotionEvent.ACTION_BUTTON_PRESS) {
          RdpInputSessionBridge.notifyPointerInteraction()
        }
        pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
          dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
        }
      }
      MotionEvent.ACTION_SCROLL -> {
        RdpInputSessionBridge.notifyPointerInteraction()
        val hScroll = event.getAxisValue(MotionEvent.AXIS_HSCROLL)
        val vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL)
        engine.sendPointerScroll(hScroll, vScroll, x, y)
      }
    }
    return true
  }

  @SuppressLint("ClickableViewAccessibility")
  override fun onTouchEvent(event: MotionEvent): Boolean {
    if (captureSuspendedByOverlay) {
      clearPendingRecaptureState()
      return false
    }
    if (event.actionMasked == MotionEvent.ACTION_DOWN &&
      !PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(event.source) &&
      isPointInOverlay(event.x, event.y)
    ) {
      clearPendingRecaptureState()
      Log.i("LdqPointer", "Ignore touch down over overlay (${event.x}, ${event.y})")
      return false
    }

    if (viewOnlyMode) {
      if (event.actionMasked == MotionEvent.ACTION_DOWN) {
        requestFocus()
      }
      return true
    }

    if (windowsStylusController.enabled) {
      val stylusIdx = findStylusPointerIndex(event)
      if (stylusIdx >= 0) {
        pendingTouchRecapture = false
        val actionMasked = event.actionMasked
        if (actionMasked == MotionEvent.ACTION_DOWN ||
          (actionMasked == MotionEvent.ACTION_POINTER_DOWN && event.actionIndex == stylusIdx)
        ) {
          parent?.requestDisallowInterceptTouchEvent(true)
          cancelFingerGesturesForStylus()
          onPointerInputSourceChanged(false)
          onBeforePointerInteraction()
          RdpInputSessionBridge.notifyPointerInteraction()
          requestFocus()
        }
        when (actionMasked) {
          MotionEvent.ACTION_DOWN,
          MotionEvent.ACTION_POINTER_DOWN -> {
            if (actionMasked == MotionEvent.ACTION_DOWN || event.actionIndex == stylusIdx) {
              val sample = buildStylusSample(event, stylusIdx)
              windowsStylusController.onStylusEvent(
                action = WindowsNativeStylusController.StylusAction.DOWN,
                sample = sample,
                viewW = width,
                viewH = height,
                desktopW = pointerController.desktopWidth,
                desktopH = pointerController.desktopHeight,
              )?.let { penEv ->
                Log.i(
                  "LdqStylus",
                  "touch DOWN tool=${event.getToolType(stylusIdx)} bs=0x${event.buttonState.toString(16)} pt=(${penEv.x},${penEv.y}) pres=${penEv.pressure} tilt=(${penEv.tiltX},${penEv.tiltY}) flags=0x${penEv.flags.toString(16)}",
                )
                engine.sendPenEvent(penEv)
              }
            }
          }
          MotionEvent.ACTION_MOVE -> {
            for (h in 0 until event.historySize) {
              val histSample = buildStylusSample(event, stylusIdx, historyPos = h)
              windowsStylusController.onStylusEvent(
                action = WindowsNativeStylusController.StylusAction.MOVE,
                sample = histSample,
                viewW = width,
                viewH = height,
                desktopW = pointerController.desktopWidth,
                desktopH = pointerController.desktopHeight,
              )?.let { engine.sendPenEvent(it) }
            }
            val curSample = buildStylusSample(event, stylusIdx)
            windowsStylusController.onStylusEvent(
              action = WindowsNativeStylusController.StylusAction.MOVE,
              sample = curSample,
              viewW = width,
              viewH = height,
              desktopW = pointerController.desktopWidth,
              desktopH = pointerController.desktopHeight,
            )?.let { engine.sendPenEvent(it) }
          }
          MotionEvent.ACTION_UP,
          MotionEvent.ACTION_POINTER_UP -> {
            if (actionMasked == MotionEvent.ACTION_UP || event.actionIndex == stylusIdx) {
              val sample = buildStylusSample(event, stylusIdx)
              windowsStylusController.onStylusEvent(
                action = WindowsNativeStylusController.StylusAction.UP,
                sample = sample,
                viewW = width,
                viewH = height,
                desktopW = pointerController.desktopWidth,
                desktopH = pointerController.desktopHeight,
              )?.let { penEv ->
                Log.i("LdqStylus", "touch UP pt=(${penEv.x},${penEv.y})")
                engine.sendPenEvent(penEv)
              }
            }
          }
          MotionEvent.ACTION_CANCEL -> {
            windowsStylusController.cancelIfActive()?.let { penEv ->
              Log.i("LdqStylus", "touch CANCEL pt=(${penEv.x},${penEv.y})")
              engine.sendPenEvent(penEv)
            }
          }
        }
        return true
      }

      if (!PhysicalTouchpadController.isPointerMouseOrTouchpadSource(event.source) &&
        windowsStylusController.shouldRejectFingerTouch(event.eventTime)
      ) {
        return true
      }
    }

    if (PhysicalTouchpadController.isRawTouchpadWithoutMouseSource(event.source)) {
      onPointerInputSourceChanged(false)
      handlePhysicalTouchpadMotionEvent(event)
      return true
    }

    if (event.actionMasked == MotionEvent.ACTION_DOWN || event.actionMasked == MotionEvent.ACTION_POINTER_DOWN) {
      onBeforePointerInteraction()
    }

    if (tabletMultiTouchEnabled && !event.isFromSource(InputDevice.SOURCE_MOUSE)) {
      pendingTouchRecapture = false
      onPointerInputSourceChanged(true)
      if (androidEdgeGesturesEnabled) {
        val actionIdx = event.actionIndex.coerceIn(0, (event.pointerCount - 1).coerceAtLeast(0))
        when (
          val edgeRes = edgeGestureDetector.onTouchFrame(
            actionMasked = event.actionMasked,
            pointerId = event.getPointerId(actionIdx),
            pointerCount = event.pointerCount,
            xPx = event.getX(actionIdx),
            yPx = event.getY(actionIdx),
            viewW = width,
            viewH = height,
            density = resources.displayMetrics.density,
            eventTimeMs = event.eventTime,
          )
        ) {
          AndroidEdgeGestureDetector.EdgeGestureResult.ConsumedBuffer -> {
            if (event.actionMasked == MotionEvent.ACTION_DOWN) {
              RdpInputSessionBridge.notifyPointerInteraction()
              requestFocus()
            }
            return true
          }
          is AndroidEdgeGestureDetector.EdgeGestureResult.TriggerNav -> {
            performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
            onAndroidEdgeNavAction(edgeRes.specialAction)
            return true
          }
          is AndroidEdgeGestureDetector.EdgeGestureResult.FlushBufferedAndPass -> {
            if (event.actionMasked != MotionEvent.ACTION_DOWN) {
              sendSynthesizedTouchDown(edgeRes.downPointerId, edgeRes.downXPx, edgeRes.downYPx)
            }
          }
          AndroidEdgeGestureDetector.EdgeGestureResult.PassThrough -> Unit
        }
      } else if (windowsNativeTouchGesturesEnabled) {
        if (event.actionMasked == MotionEvent.ACTION_DOWN) {
          RdpInputSessionBridge.notifyPointerInteraction()
          requestFocus()
        } else if (event.actionMasked == MotionEvent.ACTION_POINTER_DOWN) {
          RdpInputSessionBridge.notifyPointerInteraction()
        }
        val routerAction = when (event.actionMasked) {
          MotionEvent.ACTION_DOWN -> WindowsNativeTouchGestureRouter.Action.DOWN
          MotionEvent.ACTION_POINTER_DOWN -> WindowsNativeTouchGestureRouter.Action.POINTER_DOWN
          MotionEvent.ACTION_MOVE -> WindowsNativeTouchGestureRouter.Action.MOVE
          MotionEvent.ACTION_POINTER_UP -> WindowsNativeTouchGestureRouter.Action.POINTER_UP
          MotionEvent.ACTION_UP -> WindowsNativeTouchGestureRouter.Action.UP
          MotionEvent.ACTION_CANCEL -> WindowsNativeTouchGestureRouter.Action.CANCEL
          else -> null
        }
        if (routerAction != null) {
          val samples = ArrayList<WindowsNativeTouchGestureRouter.PointerSample>(event.pointerCount)
          for (i in 0 until event.pointerCount) {
            samples.add(
              WindowsNativeTouchGestureRouter.PointerSample(
                id = event.getPointerId(i),
                xPx = event.getX(i),
                yPx = event.getY(i),
              ),
            )
          }
          windowsNativeTouchRouter.density = resources.displayMetrics.density
          val actionIdx = event.actionIndex.coerceIn(0, (event.pointerCount - 1).coerceAtLeast(0))
          windowsNativeTouchRouter.onTouch(
            action = routerAction,
            actionIndex = actionIdx,
            eventTimeMs = event.eventTime,
            pointers = samples,
          )
        }
        return true
      }
      if (event.actionMasked == MotionEvent.ACTION_DOWN) {
        RdpInputSessionBridge.notifyPointerInteraction()
        requestFocus()
      } else if (event.actionMasked == MotionEvent.ACTION_POINTER_DOWN) {
        RdpInputSessionBridge.notifyPointerInteraction()
      }
      dispatchNativeMultiTouchFrame(event)
      return true
    }

    if (event.isFromSource(InputDevice.SOURCE_MOUSE)) {
      onPointerInputSourceChanged(false)
      if (pointerCaptureEnabled && !hasPointerCapture()) {
        if (isPointInOverlay(event.x, event.y)) {
          if (event.actionMasked == MotionEvent.ACTION_DOWN) {
            Log.i("LdqPointer", "Ignore mouse touch over overlay (${event.x}, ${event.y})")
          }
          pendingMouseRecapture = false
          suppressReleasedMouseAction = false
          return false
        }
        when (event.actionMasked) {
          MotionEvent.ACTION_DOWN -> {
            beginMouseRecaptureOnPress(event)
          }
          MotionEvent.ACTION_UP -> {
            finishMouseRecaptureOnRelease(event, "mouse_touch_up")
          }
          MotionEvent.ACTION_CANCEL -> {
            pendingMouseRecapture = false
            suppressReleasedMouseAction = false
          }
        }
        return true
      }

      val (x, y) = pointerController.moveAbsolute(event.x, event.y, width, height)
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          RdpInputSessionBridge.notifyPointerInteraction()
          requestFocus()
          pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
            dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
          }
        }
        MotionEvent.ACTION_MOVE -> {
          if (suppressReleasedMouseAction) return true
          engine.sendPointerMove(x, y)
        }
        MotionEvent.ACTION_UP,
        MotionEvent.ACTION_CANCEL -> {
          if (suppressReleasedMouseAction) {
            suppressReleasedMouseAction = false
            return true
          }
          pointerController.diffButtonChanges(event.buttonState).forEach { (button, isDown) ->
            dispatchPointerButtonWithKeyboardSync(button, isDown = isDown, x = x, y = y)
          }
        }
      }
      return true
    }

    if (pointerCaptureEnabled && !hasPointerCapture() && !anyOnScreenKeyboardActive) {
      val directTouch = touchpadController.touchInputMode == com.ldq.rdp.model.TouchInputMode.DIRECT_TOUCH
      when (event.actionMasked) {
        MotionEvent.ACTION_DOWN -> {
          RdpInputSessionBridge.notifyPointerInteraction()
          if (isPointInOverlay(event.x, event.y)) {
            Log.i("LdqPointer", "Ignore finger touch over overlay (${event.x}, ${event.y})")
            pendingTouchRecapture = false
            return false
          }
          touchDownX = event.x
          touchDownY = event.y
          pendingTouchRecapture = true
          if (directTouch) {
            requestFocus()
            return true
          }
        }
        MotionEvent.ACTION_POINTER_DOWN -> {
          RdpInputSessionBridge.notifyPointerInteraction()
          pendingTouchRecapture = false
          if (directTouch) return true
        }
        MotionEvent.ACTION_MOVE -> {
          if (pendingTouchRecapture &&
            (event.pointerCount > 1 ||
              kotlin.math.hypot((event.x - touchDownX).toDouble(), (event.y - touchDownY).toDouble()) > touchSlopPx)
          ) {
            pendingTouchRecapture = false
          }
          if (directTouch) return true
        }
        MotionEvent.ACTION_POINTER_UP -> {
          pendingTouchRecapture = false
          if (directTouch) return true
        }
        MotionEvent.ACTION_UP -> {
          val shouldRecapture = pendingTouchRecapture
          pendingTouchRecapture = false
          if (shouldRecapture) {
            touchpadController.reset()
            requestPointerCaptureByUser("finger_tap_up")
            return true
          }
          if (directTouch) return true
        }
        MotionEvent.ACTION_CANCEL -> {
          pendingTouchRecapture = false
          if (directTouch) return true
        }
      }
    } else {
      pendingTouchRecapture = false
    }

    val action = when (event.actionMasked) {
      MotionEvent.ACTION_DOWN -> {
        RdpInputSessionBridge.notifyPointerInteraction()
        requestFocus()
        VirtualTouchpadController.TouchAction.DOWN
      }
      MotionEvent.ACTION_POINTER_DOWN -> {
        RdpInputSessionBridge.notifyPointerInteraction()
        VirtualTouchpadController.TouchAction.POINTER_DOWN
      }
      MotionEvent.ACTION_MOVE -> VirtualTouchpadController.TouchAction.MOVE
      MotionEvent.ACTION_POINTER_UP -> VirtualTouchpadController.TouchAction.POINTER_UP
      MotionEvent.ACTION_UP -> VirtualTouchpadController.TouchAction.UP
      MotionEvent.ACTION_CANCEL -> VirtualTouchpadController.TouchAction.CANCEL
      else -> return true
    }

    val pointers = ArrayList<VirtualTouchpadController.TouchPoint>(event.pointerCount)
    for (i in 0 until event.pointerCount) {
      pointers.add(
        VirtualTouchpadController.TouchPoint(
          id = event.getPointerId(i),
          xPx = event.getX(i),
          yPx = event.getY(i),
        )
      )
    }
    val actionIdx = event.actionIndex.coerceIn(0, (event.pointerCount - 1).coerceAtLeast(0))
    val changedId = if (event.pointerCount > 0) event.getPointerId(actionIdx) else -1
    dispatchTouchpadFrame(action, changedId, event.eventTime, pointers)
    return true
  }

  fun setExternalPrimaryButtonHeld(held: Boolean) {
    touchpadController.externalPrimaryButtonHeld = held
  }

  fun dispatchExternalTouchpadFrame(
    action: VirtualTouchpadController.TouchAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ) {
    if (viewOnlyMode || tabletMultiTouchEnabled) return
    if (action == VirtualTouchpadController.TouchAction.DOWN) {
      RdpInputSessionBridge.notifyPointerInteraction()
      requestFocus()
    } else if (action == VirtualTouchpadController.TouchAction.POINTER_DOWN) {
      RdpInputSessionBridge.notifyPointerInteraction()
    }
    dispatchTouchpadFrame(action, changedPointerId, eventTimeMs, pointers)
  }

  private fun dispatchTouchpadFrame(
    action: VirtualTouchpadController.TouchAction,
    changedPointerId: Int,
    eventTimeMs: Long,
    pointers: List<VirtualTouchpadController.TouchPoint>,
  ) {
    onPointerInputSourceChanged(false)
    touchpadController.updateViewportSize(width, height)
    touchpadController.onTouch(
      action = action,
      changedPointerId = changedPointerId,
      eventTimeMs = eventTimeMs,
      pointers = pointers,
    )
  }

  private fun sendSynthesizedTouchDown(pointerId: Int, xPx: Float, yPx: Float) {
    touchBoundsFilter.registerSynthesizedDown(pointerId, xPx, yPx, width, height)
    val vw = width.coerceAtLeast(1).toFloat()
    val vh = height.coerceAtLeast(1).toFloat()
    val dw = pointerController.desktopWidth.coerceAtLeast(1)
    val dh = pointerController.desktopHeight.coerceAtLeast(1)
    val sx = ((xPx / vw) * dw).roundToInt().coerceIn(0, dw - 1)
    val sy = ((yPx / vh) * dh).roundToInt().coerceIn(0, dh - 1)
    engine.sendTouchFrame(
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

  fun dispatchNativeMultiTouchBypassingEdgeGesture(event: MotionEvent): Boolean {
    if (viewOnlyMode || captureSuspendedByOverlay) {
      return false
    }
    if (event.actionMasked == MotionEvent.ACTION_DOWN) {
      onBeforePointerInteraction()
      RdpInputSessionBridge.notifyPointerInteraction()
      requestFocus()
      pendingTouchRecapture = false
      if (tabletMultiTouchEnabled) {
        onPointerInputSourceChanged(true)
      }
    }
    dispatchNativeMultiTouchFrame(event)
    return true
  }

  private fun dispatchNativeMultiTouchFrame(event: MotionEvent) {
    val contacts = touchBoundsFilter.filterMotionEvent(
      event = event,
      viewW = width,
      viewH = height,
      desktopW = pointerController.desktopWidth,
      desktopH = pointerController.desktopHeight,
    )
    if (contacts.isNotEmpty()) {
      engine.sendTouchFrame(contacts)
    }
  }

  private fun dispatchRemoteShortcut(shortcut: VirtualTouchpadController.RemoteShortcut) {
    when (shortcut) {
      VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_IN,
      VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_OUT -> {
        val ctrl = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT) ?: return
        val step = if (shortcut == VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_IN) 0.5f else -0.5f
        engine.sendKey(ctrl, isDown = true)
        engine.sendPointerScroll(0f, step, pointerController.cursorX, pointerController.cursorY)
        engine.sendKey(ctrl, isDown = false)
      }

      VirtualTouchpadController.RemoteShortcut.TASK_VIEW -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_DPAD_UP)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指上滑 -> 调度中心 (Ctrl+↑)")
        } else {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_TAB)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指上滑 -> Win+Tab")
        }
      }

      VirtualTouchpadController.RemoteShortcut.SHOW_DESKTOP -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_DPAD_DOWN)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指下滑 -> 应用窗口 (Ctrl+↓)")
        } else {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_D)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指下滑 -> Win+D")
        }
      }

      VirtualTouchpadController.RemoteShortcut.ALT_TAB_NEXT -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_TAB)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指右滑 -> Cmd+Tab")
        } else {
          sendCombo(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.KEYCODE_TAB)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指右滑 -> Alt+Tab")
        }
      }

      VirtualTouchpadController.RemoteShortcut.ALT_TAB_PREV -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.KEYCODE_TAB)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指左滑 -> Cmd+Shift+Tab")
        } else {
          sendCombo(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.KEYCODE_TAB)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 三指左滑 -> Alt+Shift+Tab")
        }
      }

      VirtualTouchpadController.RemoteShortcut.VIRTUAL_DESKTOP_NEXT -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指左滑 -> 下一桌面空间 (Ctrl+→)")
        } else {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指左滑 -> 下一虚拟桌面 (Ctrl+Win+→)")
        }
      }

      VirtualTouchpadController.RemoteShortcut.VIRTUAL_DESKTOP_PREV -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_DPAD_LEFT)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指右滑 -> 上一桌面空间 (Ctrl+←)")
        } else {
          sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_DPAD_LEFT)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指右滑 -> 上一虚拟桌面 (Ctrl+Win+←)")
        }
      }

      VirtualTouchpadController.RemoteShortcut.NOTIFICATION_CENTER -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_SPACE)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指轻点 -> 聚焦搜索 (Cmd+Space)")
        } else {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_N)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 四指轻点 -> 通知中心 (Win+N)")
        }
      }

      VirtualTouchpadController.RemoteShortcut.SEARCH -> {
        if (macOsHostMode) {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_SPACE)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 搜索 (Cmd+Space)")
        } else {
          sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_S)
          RdpInputSessionBridge.recordEvent("TOUCHPAD: 搜索 (Win+S)")
        }
      }
    }
  }

  private fun dispatchWindowsNativeGesture(gesture: WindowsNativeTouchGestureRouter.SystemGesture) {
    when (gesture) {
      WindowsNativeTouchGestureRouter.SystemGesture.SEARCH -> {
        sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_S)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 三指轻点 -> 搜索 (Win+S)")
      }
      WindowsNativeTouchGestureRouter.SystemGesture.TASK_VIEW -> {
        sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_TAB)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 多指上滑 -> 任务视图 (Win+Tab)")
      }
      WindowsNativeTouchGestureRouter.SystemGesture.SHOW_DESKTOP -> {
        sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_D)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 多指下滑 -> 显示桌面 (Win+D)")
      }
      WindowsNativeTouchGestureRouter.SystemGesture.NOTIFICATION_CENTER -> {
        sendCombo(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_N)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 四指轻点 -> 通知中心 (Win+N)")
      }
      WindowsNativeTouchGestureRouter.SystemGesture.VIRTUAL_DESKTOP_NEXT -> {
        sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 四指左滑 -> 下一虚拟桌面 (Ctrl+Win+→)")
      }
      WindowsNativeTouchGestureRouter.SystemGesture.VIRTUAL_DESKTOP_PREV -> {
        sendCombo(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_DPAD_LEFT)
        RdpInputSessionBridge.recordEvent("WIN_TOUCH: 四指右滑 -> 上一虚拟桌面 (Ctrl+Win+←)")
      }
    }
  }

  private fun beginAppSwitcher(forward: Boolean, sourceTag: String) {
    if (appSwitcherModifierHeld != null) {
      endAppSwitcher(cancel = true)
    }
    val modKeyCode = if (macOsHostMode) KeyEvent.KEYCODE_META_LEFT else KeyEvent.KEYCODE_ALT_LEFT
    val mod = WindowsScancodeMap.fromAndroidKeyCode(modKeyCode) ?: return
    engine.sendKey(mod, isDown = true)
    appSwitcherModifierHeld = mod
    stepAppSwitcher(forward = forward)
    val label = if (macOsHostMode) {
      if (forward) "Cmd+Tab" else "Cmd+Shift+Tab"
    } else {
      if (forward) "Alt+Tab" else "Alt+Shift+Tab"
    }
    RdpInputSessionBridge.recordEvent("$sourceTag: 三指连续切窗 -> $label")
  }

  private fun stepAppSwitcher(forward: Boolean) {
    if (appSwitcherModifierHeld == null) return
    val tab = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_TAB) ?: return
    if (forward) {
      engine.sendKey(tab, isDown = true)
      engine.sendKey(tab, isDown = false)
    } else {
      val shift = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT) ?: return
      engine.sendKey(shift, isDown = true)
      engine.sendKey(tab, isDown = true)
      engine.sendKey(tab, isDown = false)
      engine.sendKey(shift, isDown = false)
    }
  }

  private fun endAppSwitcher(cancel: Boolean) {
    val mod = appSwitcherModifierHeld ?: return
    appSwitcherModifierHeld = null
    if (cancel) {
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ESCAPE)?.let { esc ->
        engine.sendKey(esc, isDown = true)
        engine.sendKey(esc, isDown = false)
      }
    }
    engine.sendKey(mod, isDown = false)
  }

  private fun sendCombo(vararg keyCodes: Int) {
    val scancodes = buildList(keyCodes.size) {
      for (code in keyCodes) {
        add(WindowsScancodeMap.fromAndroidKeyCode(code) ?: return)
      }
    }
    scancodes.forEach { engine.sendKey(it, isDown = true) }
    scancodes.asReversed().forEach { engine.sendKey(it, isDown = false) }
  }

  private fun updateSystemGestureExclusions(w: Int, h: Int) {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q || w <= 0 || h <= 0) return
    val edgeWidth = (48 * resources.displayMetrics.density).toInt().coerceAtMost(w / 4)
    val maxBandHeight = (180 * resources.displayMetrics.density).toInt().coerceAtMost(h)
    systemGestureExclusionRects = listOf(
      Rect(0, h - maxBandHeight, edgeWidth, h),
      Rect(w - edgeWidth, h - maxBandHeight, w, h),
    )
  }
}
