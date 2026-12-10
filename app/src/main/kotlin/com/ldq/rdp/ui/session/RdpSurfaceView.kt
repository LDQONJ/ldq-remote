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
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.VirtualTouchpadController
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
  @Volatile private var macOsHostMode: Boolean = false
  private val edgeGestureDetector = AndroidEdgeGestureDetector()
  private val touchBoundsFilter = DirectTouchBoundsFilter()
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

  fun isUserReleasedCapture(): Boolean = userReleasedPointerCapture

  fun updateTouchConfig(mode: TouchInputMode, naturalScroll: Boolean) {
    touchpadController.updateConfig(
      mode = mode,
      naturalScroll = naturalScroll,
      density = resources.displayMetrics.density,
    )
  }

  fun setMacOsHost(enabled: Boolean) {
    macOsHostMode = enabled
  }

  fun setViewOnlyMode(enabled: Boolean) {
    if (viewOnlyMode != enabled) {
      viewOnlyMode = enabled
      if (enabled) {
        touchpadController.reset()
        edgeGestureDetector.reset()
        touchBoundsFilter.reset()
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
      touchpadController.reset()
      edgeGestureDetector.reset()
      touchBoundsFilter.reset()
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
    touchpadController.reset()
    engine.detachSurface(holder.surface)
  }

  override fun onDetachedFromWindow() {
    touchpadController.reset()
    super.onDetachedFromWindow()
  }

  override fun onWindowFocusChanged(hasWindowFocus: Boolean) {
    super.onWindowFocusChanged(hasWindowFocus)
    if (!hasWindowFocus) {
      suppressReleasedMouseAction = false
      pendingMouseRecapture = false
      pendingTouchRecapture = false
      touchpadController.reset()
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

  override fun onCapturedPointer(view: View, event: MotionEvent): Boolean {
    if (viewOnlyMode) return true
    onPointerInputSourceChanged(false)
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

  override fun onGenericMotionEvent(event: MotionEvent): Boolean {
    if (viewOnlyMode) return true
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
    if (event.actionMasked == MotionEvent.ACTION_DOWN && isPointInOverlay(event.x, event.y)) {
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
    }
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
