package com.ldq.rdp.input

import android.view.KeyCharacterMap
import android.view.KeyEvent
import com.ldq.rdp.rdp.CaretFocusState

/**
 * Snapshot of hardware modifier keys currently physically held down from the on-screen accessory bar.
 */
data class SoftKeyboardHeldModifiers(
  val ctrl: Boolean = false,
  val alt: Boolean = false,
  val shift: Boolean = false,
  val win: Boolean = false,
) {
  fun hasAny(): Boolean = ctrl || alt || shift || win

  fun hasShortcutModifier(): Boolean = ctrl || alt || win
}

object AccessoryKeyTiming {
  /** Brief grace period letting horizontal scroll swipes on chips win before key-down commits. */
  const val HOLD_COMMIT_DELAY_MS = 65L

  /** Initial hold delay from finger press before typematic auto-repeat begins. */
  const val REPEAT_INITIAL_DELAY_MS = 350L

  /** Typematic auto-repeat interval while holding a repeatable key (~20 keys/sec). */
  const val REPEAT_INTERVAL_MS = 50L
}

sealed interface AccessoryKeyAction {
  /** Single hardware key matching physical keyboard semantics (tap = Down+Up, hold = Down...Up). */
  data class HardwareKey(
    val scancode: RdpScancode,
    val repeatable: Boolean = !WindowsScancodeMap.isModifier(scancode) &&
      scancode.code != 0x3A && // CapsLock: hold should not strobe lock state
      !(scancode.extended && scancode.code == 0x37), // PrtSc: single capture per press
  ) : AccessoryKeyAction

  /** Text / symbol shortcut chip ("-", "/", "~/", etc.) supporting repeat on hold. */
  data class TextShortcut(val text: String) : AccessoryKeyAction

  /** Multi-key combo preset ("Ctrl+C", "Alt+Tab", etc.): held while pressed without repeat spam. */
  data class KeyChord(val keyCodes: List<Int>) : AccessoryKeyAction

  companion object {
    fun fromCustomShortcut(item: CustomShortcutItem): AccessoryKeyAction? = when {
      item.comboKeys.size == 1 ->
        WindowsScancodeMap.fromAndroidKeyCode(item.comboKeys[0])?.let { HardwareKey(it) }
      item.comboKeys.size > 1 -> KeyChord(item.comboKeys)
      item.text.isNotEmpty() -> TextShortcut(item.text)
      else -> null
    }
  }
}

/**
 * Thread-safe, reference-counted multi-touch state machine for the on-screen keyboard accessory bar.
 * Supports true physical key semantics: quick taps emit an atomic Down+Up press, holds keep keys
 * depressed for multi-finger chords (and typematic repeat on repeatable keys), and any pending
 * modifier touch is flushed before concurrent keys, IME input, or desktop clicks.
 */
class AccessoryKeyController(
  private val sendKey: (RdpScancode, Boolean) -> Unit,
  private val sendText: (String) -> Unit,
  private val onCtrlAltDel: (() -> Unit)? = null,
  private val onHeldModifiersChanged: (SoftKeyboardHeldModifiers) -> Unit = {},
) {
  private data class ScancodeIdentity(
    val code: Int,
    val extended: Boolean,
  )

  private data class CounterEntry(
    val scancode: RdpScancode,
    var count: Int,
  )

  private data class PendingEntry(
    val token: Long,
    val action: AccessoryKeyAction,
    val isModifier: Boolean,
    val onCommitted: (() -> Unit)?,
  )

  private sealed interface ActiveExecution {
    data class Hardware(val scancode: RdpScancode, val repeatable: Boolean) : ActiveExecution
    data class Text(val text: String) : ActiveExecution
    data class ScancodeList(
      val heldScancodes: List<RdpScancode>,
      val repeatScancode: RdpScancode?,
      val repeatable: Boolean,
    ) : ActiveExecution
  }

  private data class ActiveEntry(
    val token: Long,
    val execution: ActiveExecution,
  )

  private sealed interface ActionOp {
    data class Key(val scancode: RdpScancode, val isDown: Boolean) : ActionOp
    data class Text(val text: String) : ActionOp
    data object CtrlAltDel : ActionOp
  }

  private val lock = Any()
  private var nextTokenId = 1L
  private val pending = LinkedHashMap<Long, PendingEntry>()
  private val active = LinkedHashMap<Long, ActiveEntry>()
  private val heldCounts = LinkedHashMap<ScancodeIdentity, CounterEntry>()
  private var lastReportedModifiers = SoftKeyboardHeldModifiers()

  fun currentHeldModifiers(): SoftKeyboardHeldModifiers = synchronized(lock) {
    lastReportedModifiers
  }

  fun beginPending(
    action: AccessoryKeyAction,
    onCommitted: (() -> Unit)? = null,
  ): Long = synchronized(lock) {
    val token = nextTokenId++
    val isModifier = action is AccessoryKeyAction.HardwareKey && WindowsScancodeMap.isModifier(action.scancode)
    pending[token] = PendingEntry(
      token = token,
      action = action,
      isModifier = isModifier,
      onCommitted = onCommitted,
    )
    token
  }

  fun isTokenCommitted(token: Long): Boolean = synchronized(lock) {
    active.containsKey(token)
  }

  fun cancelPending(token: Long): Boolean = synchronized(lock) {
    pending.remove(token) != null
  }

  /**
   * Promotes a pending press into an active held press (emitting Down events).
   * Returns true if the token is now actively held, false if canceled or consumed by Ctrl+Alt+Del.
   */
  fun commitHold(token: Long): Boolean {
    val ops = ArrayList<ActionOp>(6)
    val callbacks = ArrayList<() -> Unit>(2)
    var updatedModifiers: SoftKeyboardHeldModifiers? = null
    var isHeldNow = false

    synchronized(lock) {
      if (active.containsKey(token)) {
        return true
      }
      val entry = pending.remove(token) ?: return false
      if (!entry.isModifier) {
        flushPendingModifiersLocked(excludeToken = token, ops = ops, callbacks = callbacks)
      }
      isHeldNow = executeHoldLocked(entry, ops)
      if (entry.onCommitted != null) {
        callbacks.add(entry.onCommitted)
      }
      updatedModifiers = consumeModifierChangeLocked()
    }

    dispatchOutsideLock(ops, callbacks, updatedModifiers)
    return isHeldNow
  }

  /**
   * Emits a typematic repeat event if [token] is still active and repeatable.
   */
  fun repeatTick(token: Long): Boolean {
    val ops = ArrayList<ActionOp>(1)
    synchronized(lock) {
      val entry = active[token] ?: return false
      when (val exec = entry.execution) {
        is ActiveExecution.Hardware -> {
          if (!exec.repeatable) return false
          ops.add(ActionOp.Key(exec.scancode, true))
        }
        is ActiveExecution.ScancodeList -> {
          if (!exec.repeatable || exec.repeatScancode == null) return false
          ops.add(ActionOp.Key(exec.repeatScancode, true))
        }
        is ActiveExecution.Text -> {
          ops.add(ActionOp.Text(exec.text))
        }
      }
    }
    dispatchOutsideLock(ops, emptyList(), null)
    return true
  }

  /**
   * Ends an active press (sending Up for held scancodes) or, if still pending (quick tap),
   * fires a complete atomic Down+Up tap.
   */
  fun completeReleaseOrTap(token: Long) {
    val ops = ArrayList<ActionOp>(6)
    val callbacks = ArrayList<() -> Unit>(2)
    var updatedModifiers: SoftKeyboardHeldModifiers? = null

    synchronized(lock) {
      val activeEntry = active.remove(token)
      if (activeEntry != null) {
        releaseExecutionLocked(activeEntry.execution, ops)
      } else {
        val pendingEntry = pending.remove(token) ?: return
        if (!pendingEntry.isModifier) {
          flushPendingModifiersLocked(excludeToken = token, ops = ops, callbacks = callbacks)
        }
        executeTapLocked(pendingEntry.action, ops)
        if (pendingEntry.onCommitted != null) {
          callbacks.add(pendingEntry.onCommitted)
        }
      }
      updatedModifiers = consumeModifierChangeLocked()
    }

    dispatchOutsideLock(ops, callbacks, updatedModifiers)
  }

  /**
   * Immediately commits any pending modifier touches (Ctrl/Alt/Win/Shift) so concurrent fast
   * multi-finger combinations (key taps, IME input, or desktop clicks) see those modifiers down.
   */
  fun flushPendingModifiers(excludeToken: Long = -1L) {
    val ops = ArrayList<ActionOp>(4)
    val callbacks = ArrayList<() -> Unit>(2)
    var updatedModifiers: SoftKeyboardHeldModifiers? = null

    synchronized(lock) {
      flushPendingModifiersLocked(excludeToken = excludeToken, ops = ops, callbacks = callbacks)
      updatedModifiers = consumeModifierChangeLocked()
    }

    dispatchOutsideLock(ops, callbacks, updatedModifiers)
  }

  /**
   * Cancels all pending presses and releases every currently held scancode (lifecycle / IME hide guard).
   */
  fun releaseAll() {
    val ops = ArrayList<ActionOp>(8)
    var updatedModifiers: SoftKeyboardHeldModifiers? = null

    synchronized(lock) {
      pending.clear()
      val entries = active.values.toList().asReversed()
      active.clear()
      for (entry in entries) {
        releaseExecutionLocked(entry.execution, ops)
      }
      if (heldCounts.isNotEmpty()) {
        for (counter in heldCounts.values.toList().asReversed()) {
          if (counter.count > 0) {
            ops.add(ActionOp.Key(counter.scancode, false))
          }
        }
        heldCounts.clear()
      }
      updatedModifiers = consumeModifierChangeLocked()
    }

    dispatchOutsideLock(ops, emptyList(), updatedModifiers)
  }

  private fun flushPendingModifiersLocked(
    excludeToken: Long,
    ops: MutableList<ActionOp>,
    callbacks: MutableList<() -> Unit>,
  ) {
    val modEntries = pending.values.filter { it.isModifier && it.token != excludeToken }
    for (entry in modEntries) {
      pending.remove(entry.token)
      executeHoldLocked(entry, ops)
      if (entry.onCommitted != null) {
        callbacks.add(entry.onCommitted)
      }
    }
  }

  private fun executeHoldLocked(entry: PendingEntry, ops: MutableList<ActionOp>): Boolean {
    when (val action = entry.action) {
      is AccessoryKeyAction.HardwareKey -> {
        if (shouldTriggerCtrlAltDelLocked(action.scancode)) {
          releaseAllLocked(ops)
          ops.add(ActionOp.CtrlAltDel)
          return false
        }
        acquireScancodeLocked(action.scancode, ops)
        active[entry.token] = ActiveEntry(
          token = entry.token,
          execution = ActiveExecution.Hardware(action.scancode, action.repeatable),
        )
        return true
      }

      is AccessoryKeyAction.KeyChord -> {
        val chord = action.keyCodes.mapNotNull { WindowsScancodeMap.fromAndroidKeyCode(it) }
        if (chord.isEmpty()) return false
        chord.forEach { acquireScancodeLocked(it, ops) }
        active[entry.token] = ActiveEntry(
          token = entry.token,
          execution = ActiveExecution.ScancodeList(
            heldScancodes = chord,
            repeatScancode = null,
            repeatable = false,
          ),
        )
        return true
      }

      is AccessoryKeyAction.TextShortcut -> {
        val heldNow = computeHeldModifiersLocked()
        if (heldNow.hasAny() && action.text.length == 1) {
          val stroke = WindowsScancodeMap.fromCharForCombo(action.text[0])
          if (stroke != null) {
            val needTempShift = stroke.needShift && !heldNow.shift
            val keys = buildList(2) {
              if (needTempShift) {
                WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)?.let(::add)
              }
              add(stroke.scancode)
            }
            keys.forEach { acquireScancodeLocked(it, ops) }
            active[entry.token] = ActiveEntry(
              token = entry.token,
              execution = ActiveExecution.ScancodeList(
                heldScancodes = keys,
                repeatScancode = stroke.scancode,
                repeatable = true,
              ),
            )
            return true
          }
        }
        ops.add(ActionOp.Text(action.text))
        active[entry.token] = ActiveEntry(
          token = entry.token,
          execution = ActiveExecution.Text(action.text),
        )
        return true
      }
    }
  }

  private fun executeTapLocked(action: AccessoryKeyAction, ops: MutableList<ActionOp>) {
    when (action) {
      is AccessoryKeyAction.HardwareKey -> {
        if (shouldTriggerCtrlAltDelLocked(action.scancode)) {
          releaseAllLocked(ops)
          ops.add(ActionOp.CtrlAltDel)
          return
        }
        acquireScancodeLocked(action.scancode, ops)
        releaseScancodeLocked(action.scancode, ops)
      }

      is AccessoryKeyAction.KeyChord -> {
        val chord = action.keyCodes.mapNotNull { WindowsScancodeMap.fromAndroidKeyCode(it) }
        if (chord.isEmpty()) return
        chord.forEach { acquireScancodeLocked(it, ops) }
        chord.asReversed().forEach { releaseScancodeLocked(it, ops) }
      }

      is AccessoryKeyAction.TextShortcut -> {
        val heldNow = computeHeldModifiersLocked()
        if (heldNow.hasAny() && action.text.length == 1) {
          val stroke = WindowsScancodeMap.fromCharForCombo(action.text[0])
          if (stroke != null) {
            val needTempShift = stroke.needShift && !heldNow.shift
            val keys = buildList(2) {
              if (needTempShift) {
                WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)?.let(::add)
              }
              add(stroke.scancode)
            }
            keys.forEach { acquireScancodeLocked(it, ops) }
            keys.asReversed().forEach { releaseScancodeLocked(it, ops) }
            return
          }
        }
        ops.add(ActionOp.Text(action.text))
      }
    }
  }

  private fun releaseExecutionLocked(exec: ActiveExecution, ops: MutableList<ActionOp>) {
    when (exec) {
      is ActiveExecution.Hardware -> releaseScancodeLocked(exec.scancode, ops)
      is ActiveExecution.ScancodeList -> exec.heldScancodes.asReversed().forEach { releaseScancodeLocked(it, ops) }
      is ActiveExecution.Text -> Unit
    }
  }

  private fun releaseAllLocked(ops: MutableList<ActionOp>) {
    pending.clear()
    val entries = active.values.toList().asReversed()
    active.clear()
    for (entry in entries) {
      releaseExecutionLocked(entry.execution, ops)
    }
    if (heldCounts.isNotEmpty()) {
      for (counter in heldCounts.values.toList().asReversed()) {
        if (counter.count > 0) {
          ops.add(ActionOp.Key(counter.scancode, false))
        }
      }
      heldCounts.clear()
    }
  }

  private fun shouldTriggerCtrlAltDelLocked(scancode: RdpScancode): Boolean {
    if (onCtrlAltDel == null) return false
    if (!(scancode.extended && scancode.code == 0x53)) return false
    val held = computeHeldModifiersLocked()
    return held.ctrl && held.alt && !held.shift && !held.win
  }

  private fun acquireScancodeLocked(scancode: RdpScancode, ops: MutableList<ActionOp>) {
    val id = ScancodeIdentity(scancode.code, scancode.extended)
    val counter = heldCounts[id]
    if (counter == null) {
      heldCounts[id] = CounterEntry(scancode, 1)
      ops.add(ActionOp.Key(scancode, true))
    } else {
      counter.count += 1
    }
  }

  private fun releaseScancodeLocked(scancode: RdpScancode, ops: MutableList<ActionOp>) {
    val id = ScancodeIdentity(scancode.code, scancode.extended)
    val counter = heldCounts[id] ?: return
    counter.count -= 1
    if (counter.count <= 0) {
      heldCounts.remove(id)
      ops.add(ActionOp.Key(counter.scancode, false))
    }
  }

  private fun computeHeldModifiersLocked(): SoftKeyboardHeldModifiers {
    var ctrl = false
    var alt = false
    var shift = false
    var win = false
    for (id in heldCounts.keys) {
      when (id.code) {
        0x1D -> ctrl = true
        0x38 -> alt = true
        0x2A, 0x36 -> shift = true
        0x5B, 0x5C -> win = true
      }
    }
    return SoftKeyboardHeldModifiers(ctrl = ctrl, alt = alt, shift = shift, win = win)
  }

  private fun consumeModifierChangeLocked(): SoftKeyboardHeldModifiers? {
    val next = computeHeldModifiersLocked()
    if (next == lastReportedModifiers) return null
    lastReportedModifiers = next
    return next
  }

  private fun dispatchOutsideLock(
    ops: List<ActionOp>,
    callbacks: List<() -> Unit>,
    updatedModifiers: SoftKeyboardHeldModifiers?,
  ) {
    if (updatedModifiers != null) {
      onHeldModifiersChanged(updatedModifiers)
    }
    for (cb in callbacks) {
      cb()
    }
    for (op in ops) {
      when (op) {
        is ActionOp.Key -> sendKey(op.scancode, op.isDown)
        is ActionOp.Text -> sendText(op.text)
        ActionOp.CtrlAltDel -> onCtrlAltDel?.invoke()
      }
    }
  }
}

/**
 * Routes soft-keyboard / IME input while honoring hardware modifiers currently physically held
 * via [AccessoryKeyController] (without auto-clearing held modifiers until the finger lifts).
 */
class SoftKeyboardDispatcher(
  private val sendKey: (RdpScancode, Boolean) -> Unit,
  private val sendText: (String) -> Unit,
  private val beforeDispatch: () -> Unit = {},
  private val heldModifiersProvider: () -> SoftKeyboardHeldModifiers = { SoftKeyboardHeldModifiers() },
) {
  fun dispatchCommittedText(
    text: String,
    heldOverride: SoftKeyboardHeldModifiers? = null,
  ) {
    if (text.isEmpty()) return
    beforeDispatch()
    val held = heldOverride ?: heldModifiersProvider()
    if (!held.hasAny()) {
      sendText(text)
      return
    }

    if (text.length == 1) {
      val stroke = WindowsScancodeMap.fromCharForCombo(text[0])
      if (stroke != null) {
        val needTempShift = stroke.needShift && !held.shift
        val tempShift = if (needTempShift) {
          WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)
        } else {
          null
        }
        tempShift?.let { sendKey(it, true) }
        sendKey(stroke.scancode, true)
        sendKey(stroke.scancode, false)
        tempShift?.let { sendKey(it, false) }
        return
      }
    }

    sendText(text)
  }

  fun dispatchDeleteBackward(count: Int) {
    val safeCount = count.coerceIn(0, 64)
    if (safeCount <= 0) return
    beforeDispatch()
    val bs = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DEL) ?: return
    repeat(safeCount) {
      sendKey(bs, true)
      sendKey(bs, false)
    }
  }

  fun dispatchKeyTap(scancode: RdpScancode) {
    beforeDispatch()
    sendKey(scancode, true)
    sendKey(scancode, false)
  }

  /**
   * Handles soft-keyboard / IME KeyEvents routed via View callbacks.
   * Returns `true` if handled and forwarded to the remote desktop.
   */
  fun dispatchImeKeyEvent(
    keyCode: Int,
    isDown: Boolean,
    unicodeChar: Int,
    heldOverride: SoftKeyboardHeldModifiers? = null,
  ): Boolean {
    val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode)
    if (sc != null && !WindowsScancodeMap.isModifier(sc)) {
      beforeDispatch()
      sendKey(sc, isDown)
      return true
    }

    if (isDown && unicodeChar > 0 && (unicodeChar and KeyCharacterMap.COMBINING_ACCENT) == 0) {
      val chars = String(Character.toChars(unicodeChar))
      dispatchCommittedText(chars, heldOverride = heldOverride)
      return true
    }
    return false
  }
}

/**
 * Pure geometry helper computing how far the remote desktop canvas should translate upward when
 * a docked soft keyboard is visible, keeping the active cursor comfortably above the IME bar
 * without pushing the top of an upper-screen input field off screen.
 */
object ImeViewportPanCalculator {
  data class ViewportRect(
    val leftPx: Float,
    val topPx: Float,
    val widthPx: Float,
    val heightPx: Float,
  )

  data class FocusAnchor(
    val y: Int,
    val desktopHeight: Int,
  )

  /** Hold the last valid remote text caret briefly to absorb transient Electron/IME probe dropouts. */
  const val CARET_INVALID_GRACE_HOLD_MS = 750L

  fun resolveEffectiveCaretState(
    liveCaret: CaretFocusState,
    heldCaret: CaretFocusState?,
    keyboardEngaged: Boolean,
  ): CaretFocusState {
    if (!keyboardEngaged) return liveCaret
    if (liveCaret.valid && liveCaret.desktopHeight > 0) {
      return liveCaret
    }
    val retained = heldCaret
    if (retained != null && retained.valid && retained.desktopHeight > 0) {
      return retained
    }
    return liveCaret
  }

  fun resolveFocusAnchor(
    caretValid: Boolean,
    caretY: Int,
    caretDesktopHeight: Int,
    cursorY: Int,
    cursorDesktopHeight: Int,
    fallbackCursorY: Int,
    remoteHeight: Int,
  ): FocusAnchor {
    if (caretValid && caretDesktopHeight > 0) {
      return FocusAnchor(
        y = caretY.coerceIn(0, caretDesktopHeight - 1),
        desktopHeight = caretDesktopHeight,
      )
    }
    if (cursorDesktopHeight > 0) {
      return FocusAnchor(
        y = cursorY.coerceIn(0, cursorDesktopHeight - 1),
        desktopHeight = cursorDesktopHeight,
      )
    }
    val safeRemoteH = remoteHeight.coerceAtLeast(1)
    return FocusAnchor(
      y = fallbackCursorY.coerceIn(0, safeRemoteH - 1),
      desktopHeight = safeRemoteH,
    )
  }

  private fun computeVisibleBottomY(
    containerHeightPx: Float,
    imeBottomPx: Float,
    pcBarHeightPx: Float,
    topSafePx: Float,
  ): Float {
    val safeTop = topSafePx.coerceAtLeast(0f)
    return (containerHeightPx - imeBottomPx - pcBarHeightPx.coerceAtLeast(0f))
      .coerceAtLeast(safeTop + 24f)
  }

  fun computeMaxPanPx(
    containerHeightPx: Float,
    desktopRectTopPx: Float,
    desktopRectHeightPx: Float,
    imeBottomPx: Float,
    pcBarHeightPx: Float,
    topSafePx: Float,
  ): Float {
    if (imeBottomPx <= 0f || containerHeightPx <= 0f || desktopRectHeightPx <= 0f) {
      return 0f
    }
    val visibleBottomY = computeVisibleBottomY(
      containerHeightPx = containerHeightPx,
      imeBottomPx = imeBottomPx,
      pcBarHeightPx = pcBarHeightPx,
      topSafePx = topSafePx,
    )
    return (desktopRectTopPx + desktopRectHeightPx - visibleBottomY).coerceAtLeast(0f)
  }

  fun applyManualPanStep(
    autoPanPx: Float,
    currentManualDeltaPx: Float,
    deltaStepPx: Float,
    maxPanPx: Float,
  ): Float {
    if (maxPanPx <= 0f) return 0f
    val clampedAuto = autoPanPx.coerceIn(0f, maxPanPx)
    val targetTotal = (clampedAuto + currentManualDeltaPx + deltaStepPx).coerceIn(0f, maxPanPx)
    return targetTotal - clampedAuto
  }

  fun computeDesktopViewportRect(
    containerWidthPx: Float,
    containerHeightPx: Float,
    desktopWidth: Int,
    desktopHeight: Int,
  ): ViewportRect {
    val cw = containerWidthPx.coerceAtLeast(1f)
    val ch = containerHeightPx.coerceAtLeast(1f)
    val viewAspect = cw / ch
    val desktopAspect = desktopWidth.coerceAtLeast(1).toFloat() / desktopHeight.coerceAtLeast(1).toFloat()
    return if (desktopAspect >= viewAspect) {
      val fittedH = cw / desktopAspect
      ViewportRect(
        leftPx = 0f,
        topPx = (ch - fittedH) * 0.5f,
        widthPx = cw,
        heightPx = fittedH,
      )
    } else {
      val fittedW = ch * desktopAspect
      ViewportRect(
        leftPx = (cw - fittedW) * 0.5f,
        topPx = 0f,
        widthPx = fittedW,
        heightPx = ch,
      )
    }
  }

  fun computeTargetPanPx(
    containerHeightPx: Float,
    desktopRectTopPx: Float,
    desktopRectHeightPx: Float,
    cursorY: Int,
    desktopHeight: Int,
    imeBottomPx: Float,
    pcBarHeightPx: Float,
    currentPanPx: Float,
    clearancePx: Float,
    topSafePx: Float,
    forceRecenter: Boolean = false,
  ): Float {
    if (imeBottomPx <= 0f || containerHeightPx <= 0f || desktopRectHeightPx <= 0f) {
      return 0f
    }

    val safeTop = topSafePx.coerceAtLeast(0f)
    val visibleBottomY = computeVisibleBottomY(
      containerHeightPx = containerHeightPx,
      imeBottomPx = imeBottomPx,
      pcBarHeightPx = pcBarHeightPx,
      topSafePx = topSafePx,
    )
    val maxPan = (desktopRectTopPx + desktopRectHeightPx - visibleBottomY).coerceAtLeast(0f)
    if (maxPan <= 0f) {
      return 0f
    }

    val safeDesktopH = desktopHeight.coerceAtLeast(1)
    val clampedCursorY = cursorY.coerceIn(0, safeDesktopH - 1)
    val cursorScreenY = desktopRectTopPx + (clampedCursorY.toFloat() / safeDesktopH.toFloat()) * desktopRectHeightPx
    val preferredMaxCursorY = (visibleBottomY - clearancePx.coerceAtLeast(0f)).coerceAtLeast(safeTop + 8f)

    if (forceRecenter || currentPanPx <= 0.5f) {
      if (cursorScreenY <= preferredMaxCursorY) {
        return 0f
      }
      return (cursorScreenY - preferredMaxCursorY).coerceIn(0f, maxPan)
    }

    val boundedCurrent = currentPanPx.coerceIn(0f, maxPan)
    val visualCursorY = cursorScreenY - boundedCurrent
    val followBottomThreshold = (visibleBottomY - (clearancePx * 0.45f)).coerceAtLeast(safeTop + 8f)
    return when {
      visualCursorY > followBottomThreshold -> (cursorScreenY - preferredMaxCursorY).coerceIn(0f, maxPan)
      visualCursorY < safeTop -> (cursorScreenY - safeTop).coerceIn(0f, maxPan)
      else -> boundedCurrent
    }
  }

  data class ImeInsetsPhase(
    val fullImeHeightPx: Float,
    val progress: Float,
    val isOpening: Boolean,
    val isClosing: Boolean,
    val isAnimating: Boolean,
  )

  /**
   * Resolves the effective full IME height and normalized [0, 1] slide progress from live
   * window-inset animation values so desktop panning stays 1:1 locked to the system keyboard
   * without deadzone pauses or restarting easing tweens on every inset frame.
   */
  fun resolveImeInsetsPhase(
    imeBottomPx: Float,
    imeTargetBottomPx: Float,
    imeSourceBottomPx: Float,
    rememberedOpenImeHeightPx: Float,
    prevImeBottomPx: Float,
  ): ImeInsetsPhase {
    val cur = imeBottomPx.coerceAtLeast(0f)
    val target = imeTargetBottomPx.coerceAtLeast(0f)
    val source = imeSourceBottomPx.coerceAtLeast(0f)
    val remembered = rememberedOpenImeHeightPx.coerceAtLeast(0f)
    val prev = prevImeBottomPx.coerceAtLeast(0f)

    if (target > 0f) {
      val full = maxOf(target, cur)
      val animating = cur < full - 1f || kotlin.math.abs(source - target) > 1f
      return ImeInsetsPhase(
        fullImeHeightPx = full,
        progress = if (full > 0f) (cur / full).coerceIn(0f, 1f) else 0f,
        isOpening = true,
        isClosing = false,
        isAnimating = animating,
      )
    }

    if (cur > 0f) {
      if (source > 0f) {
        val full = maxOf(source, remembered, cur)
        return ImeInsetsPhase(
          fullImeHeightPx = full,
          progress = if (full > 0f) (cur / full).coerceIn(0f, 1f) else 0f,
          isOpening = false,
          isClosing = true,
          isAnimating = true,
        )
      }
      if (remembered > 0f && cur < maxOf(remembered, prev) - 1f) {
        val full = maxOf(remembered, prev, cur)
        return ImeInsetsPhase(
          fullImeHeightPx = full,
          progress = if (full > 0f) (cur / full).coerceIn(0f, 1f) else 0f,
          isOpening = false,
          isClosing = true,
          isAnimating = true,
        )
      }
      // Targetless IME inset updates (e.g., OEMs without imeAnimationTarget): keep panning continuous.
      return ImeInsetsPhase(
        fullImeHeightPx = cur,
        progress = 1f,
        isOpening = true,
        isClosing = false,
        isAnimating = kotlin.math.abs(cur - prev) > 1f,
      )
    }

    return ImeInsetsPhase(
      fullImeHeightPx = 0f,
      progress = 0f,
      isOpening = false,
      isClosing = false,
      isAnimating = false,
    )
  }
}

data class CustomShortcutItem(
  val id: String,
  val label: String,
  val text: String = "",
  val comboKeys: List<Int> = emptyList(),
)

data class ShortcutPresetGroup(
  val title: String,
  val items: List<CustomShortcutItem>,
)

/**
 * Built-in catalog and dependency-free persistence codec for user-customizable
 * soft-keyboard accessory bar symbols, snippets, and key-chord shortcuts.
 */
object CustomShortcutCatalog {
  private fun symbol(sym: String): CustomShortcutItem =
    CustomShortcutItem(id = "sym:$sym", label = sym, text = sym)

  private fun snippet(text: String, label: String = text): CustomShortcutItem =
    CustomShortcutItem(id = "txt:$text", label = label, text = text)

  private fun combo(id: String, label: String, vararg keyCodes: Int): CustomShortcutItem =
    CustomShortcutItem(id = "key:$id", label = label, comboKeys = keyCodes.toList())

  val presetGroups: List<ShortcutPresetGroup> = listOf(
    ShortcutPresetGroup(
      title = "常用符号",
      items = listOf(
        "-", "/", "\\", "_", "|", "~", ".", ":", ";", "=", "+", "*",
        "&", "?", "!", "@", "#", "$", "%", "^", "\"", "'", "`",
        "(", ")", "[", "]", "{", "}", "<", ">",
      ).map(::symbol),
    ),
    ShortcutPresetGroup(
      title = "常用片段",
      items = listOf(
        snippet("~/"),
        snippet("../"),
        snippet("./"),
        snippet("--"),
        snippet("->"),
        snippet("=>"),
        snippet("&&"),
        snippet("||"),
      ),
    ),
    ShortcutPresetGroup(
      title = "功能键与组合键",
      items = listOf(
        combo("home", "Home", KeyEvent.KEYCODE_MOVE_HOME),
        combo("end", "End", KeyEvent.KEYCODE_MOVE_END),
        combo("pgup", "PgUp", KeyEvent.KEYCODE_PAGE_UP),
        combo("pgdn", "PgDn", KeyEvent.KEYCODE_PAGE_DOWN),
        combo("ins", "Ins", KeyEvent.KEYCODE_INSERT),
        combo("prtsc", "PrtSc", KeyEvent.KEYCODE_SYSRQ),
        combo("caps", "Caps", KeyEvent.KEYCODE_CAPS_LOCK),
        combo("f1", "F1", KeyEvent.KEYCODE_F1),
        combo("f2", "F2", KeyEvent.KEYCODE_F2),
        combo("f3", "F3", KeyEvent.KEYCODE_F3),
        combo("f4", "F4", KeyEvent.KEYCODE_F4),
        combo("f5", "F5", KeyEvent.KEYCODE_F5),
        combo("f6", "F6", KeyEvent.KEYCODE_F6),
        combo("f7", "F7", KeyEvent.KEYCODE_F7),
        combo("f8", "F8", KeyEvent.KEYCODE_F8),
        combo("f9", "F9", KeyEvent.KEYCODE_F9),
        combo("f10", "F10", KeyEvent.KEYCODE_F10),
        combo("f11", "F11", KeyEvent.KEYCODE_F11),
        combo("f12", "F12", KeyEvent.KEYCODE_F12),
        combo("ctrl_c", "Ctrl+C", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_C),
        combo("ctrl_v", "Ctrl+V", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_V),
        combo("ctrl_x", "Ctrl+X", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_X),
        combo("ctrl_a", "Ctrl+A", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_A),
        combo("ctrl_z", "Ctrl+Z", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_Z),
        combo("ctrl_s", "Ctrl+S", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_S),
        combo("ctrl_w", "Ctrl+W", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_W),
        combo("ctrl_f", "Ctrl+F", KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_F),
        combo("alt_tab", "Alt+Tab", KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.KEYCODE_TAB),
        combo("alt_f4", "Alt+F4", KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.KEYCODE_F4),
        combo("win_d", "Win+D", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_D),
        combo(
          "ctrl_shift_esc",
          "任务管理器",
          KeyEvent.KEYCODE_CTRL_LEFT,
          KeyEvent.KEYCODE_SHIFT_LEFT,
          KeyEvent.KEYCODE_ESCAPE,
        ),
      ),
    ),
  )

  private val macComboGroup: ShortcutPresetGroup = ShortcutPresetGroup(
    title = "功能键与组合键（macOS）",
    items = listOf(
      combo("home", "Home", KeyEvent.KEYCODE_MOVE_HOME),
      combo("end", "End", KeyEvent.KEYCODE_MOVE_END),
      combo("pgup", "PgUp", KeyEvent.KEYCODE_PAGE_UP),
      combo("pgdn", "PgDn", KeyEvent.KEYCODE_PAGE_DOWN),
      combo("caps", "Caps", KeyEvent.KEYCODE_CAPS_LOCK),
      combo("f1", "F1", KeyEvent.KEYCODE_F1),
      combo("f2", "F2", KeyEvent.KEYCODE_F2),
      combo("f3", "F3", KeyEvent.KEYCODE_F3),
      combo("f4", "F4", KeyEvent.KEYCODE_F4),
      combo("f5", "F5", KeyEvent.KEYCODE_F5),
      combo("f6", "F6", KeyEvent.KEYCODE_F6),
      combo("f7", "F7", KeyEvent.KEYCODE_F7),
      combo("f8", "F8", KeyEvent.KEYCODE_F8),
      combo("f9", "F9", KeyEvent.KEYCODE_F9),
      combo("f10", "F10", KeyEvent.KEYCODE_F10),
      combo("f11", "F11", KeyEvent.KEYCODE_F11),
      combo("f12", "F12", KeyEvent.KEYCODE_F12),
      combo("cmd_c", "Cmd+C", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_C),
      combo("cmd_v", "Cmd+V", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_V),
      combo("cmd_x", "Cmd+X", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_X),
      combo("cmd_a", "Cmd+A", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_A),
      combo("cmd_z", "Cmd+Z", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_Z),
      combo("cmd_s", "Cmd+S", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_S),
      combo("cmd_w", "Cmd+W", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_W),
      combo("cmd_f", "Cmd+F", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_F),
      combo("cmd_tab", "Cmd+Tab", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_TAB),
      combo("cmd_q", "Cmd+Q", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_Q),
      combo("cmd_space", "聚焦搜索", KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_SPACE),
      combo(
        "opt_cmd_esc",
        "强制退出",
        KeyEvent.KEYCODE_ALT_LEFT,
        KeyEvent.KEYCODE_META_LEFT,
        KeyEvent.KEYCODE_ESCAPE,
      ),
    ),
  )

  fun presetGroupsForHost(isMacOsHost: Boolean): List<ShortcutPresetGroup> =
    if (!isMacOsHost) {
      presetGroups
    } else {
      presetGroups.dropLast(1) + macComboGroup
    }

  private val presetsById: Map<String, CustomShortcutItem> =
    (presetGroups.flatMap { it.items } + macComboGroup.items).associateBy { it.id }

  fun defaultShortcuts(): List<CustomShortcutItem> = listOf(
    symbol("-"),
    symbol("/"),
    symbol("_"),
    symbol("|"),
    symbol("~"),
  )

  fun toggleItem(current: List<CustomShortcutItem>, target: CustomShortcutItem): List<CustomShortcutItem> {
    val existingIdx = current.indexOfFirst { it.id == target.id }
    return if (existingIdx >= 0) {
      current.filterIndexed { idx, _ -> idx != existingIdx }
    } else {
      current + target
    }
  }

  fun removeItem(current: List<CustomShortcutItem>, id: String): List<CustomShortcutItem> =
    current.filterNot { it.id == id }

  fun createCustomTextItem(rawText: String, rawLabel: String = ""): CustomShortcutItem? {
    if (rawText.isEmpty()) return null
    val bytesHex = rawText.toByteArray(Charsets.UTF_8).joinToString("") { b ->
      "%02x".format(b.toInt() and 0xFF)
    }
    val id = presetsById.values.firstOrNull { it.comboKeys.isEmpty() && it.text == rawText }?.id
      ?: "custom:$bytesHex"
    val resolvedLabel = rawLabel.trim().ifEmpty {
      rawText.trim().ifEmpty { "空格" }
    }.take(14)
    return CustomShortcutItem(
      id = id,
      label = resolvedLabel,
      text = rawText,
    )
  }

  fun encode(items: List<CustomShortcutItem>): String =
    items.joinToString("\n") { item ->
      if (item.comboKeys.isNotEmpty()) {
        val keysStr = item.comboKeys.joinToString(",")
        "K|${percentEncode(item.id)}|${percentEncode(item.label)}|$keysStr"
      } else {
        "T|${percentEncode(item.id)}|${percentEncode(item.label)}|${percentEncode(item.text)}"
      }
    }

  fun decode(raw: String?): List<CustomShortcutItem> {
    if (raw == null) return defaultShortcuts()
    if (raw.isEmpty()) return emptyList()
    val seen = HashSet<String>()
    val out = mutableListOf<CustomShortcutItem>()
    for (line in raw.split('\n')) {
      if (line.isBlank()) continue
      val parts = line.split('|')
      if (parts.size < 4) continue
      val kind = parts[0]
      val id = percentDecode(parts[1])
      val label = percentDecode(parts[2])
      if (id.isEmpty() || label.isEmpty() || !seen.add(id)) continue
      when (kind) {
        "T" -> {
          val text = percentDecode(parts[3])
          if (text.isNotEmpty()) {
            out += CustomShortcutItem(id = id, label = label, text = text)
          }
        }
        "K" -> {
          val keys = parts[3].split(',').mapNotNull { it.toIntOrNull() }
          if (keys.isNotEmpty()) {
            out += CustomShortcutItem(id = id, label = label, comboKeys = keys)
          }
        }
      }
    }
    return out
  }

  private fun percentEncode(input: String): String {
    val bytes = input.toByteArray(Charsets.UTF_8)
    val sb = StringBuilder(bytes.size * 2)
    for (b in bytes) {
      val v = b.toInt() and 0xFF
      val ch = v.toChar()
      if ((ch in 'a'..'z') || (ch in 'A'..'Z') || (ch in '0'..'9') || ch == '-' || ch == '_' || ch == '.') {
        sb.append(ch)
      } else {
        sb.append('%')
        sb.append("0123456789ABCDEF"[v ushr 4])
        sb.append("0123456789ABCDEF"[v and 0x0F])
      }
    }
    return sb.toString()
  }

  private fun percentDecode(input: String): String {
    var bytes = ByteArray(input.length.coerceAtLeast(16))
    var outLen = 0
    var i = 0
    fun appendByte(b: Byte) {
      if (outLen >= bytes.size) {
        bytes = bytes.copyOf(bytes.size * 2 + 8)
      }
      bytes[outLen++] = b
    }
    while (i < input.length) {
      val ch = input[i]
      if (ch == '%' && i + 2 < input.length) {
        val hi = Character.digit(input[i + 1], 16)
        val lo = Character.digit(input[i + 2], 16)
        if (hi >= 0 && lo >= 0) {
          appendByte(((hi shl 4) or lo).toByte())
          i += 3
          continue
        }
      }
      for (cb in ch.toString().toByteArray(Charsets.UTF_8)) {
        appendByte(cb)
      }
      i++
    }
    return String(bytes, 0, outLen, Charsets.UTF_8)
  }
}
