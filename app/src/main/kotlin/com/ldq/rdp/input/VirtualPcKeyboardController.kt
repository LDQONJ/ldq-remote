package com.ldq.rdp.input

/**
 * User-selected on-screen keyboard option in "键鼠与触控" settings when controlling a desktop host.
 */
enum class PreferredScreenKeyboard(val storageValue: String) {
  SYSTEM("system"),
  PC("pc"),
  ;

  companion object {
    fun fromStorage(raw: String?): PreferredScreenKeyboard =
      entries.firstOrNull { it.storageValue == raw } ?: SYSTEM
  }
}

/**
 * Active on-screen keyboard mode inside a remote session.
 */
enum class ActiveScreenKeyboardMode {
  NONE,
  SYSTEM_IME,
  PC_KEYBOARD,
}

fun resolveTargetScreenKeyboardMode(
  isAndroidHost: Boolean,
  preferred: PreferredScreenKeyboard,
): ActiveScreenKeyboardMode {
  if (isAndroidHost) return ActiveScreenKeyboardMode.SYSTEM_IME
  return when (preferred) {
    PreferredScreenKeyboard.SYSTEM -> ActiveScreenKeyboardMode.SYSTEM_IME
    PreferredScreenKeyboard.PC -> ActiveScreenKeyboardMode.PC_KEYBOARD
  }
}

data class EffectiveKeyboardPanPhase(
  val fullBottomPx: Float,
  val extraBarHeightPx: Float,
  val progress: Float,
  val isOpening: Boolean,
  val isClosing: Boolean,
  val isAnimating: Boolean,
  val isVisible: Boolean,
)

/**
 * Unifies system IME window-inset phase and built-in PC keyboard slide phase so both reuse
 * [ImeViewportPanCalculator] to pan the focused remote input area above whichever keyboard is open.
 */
fun resolveEffectiveKeyboardPanPhase(
  imePhase: ImeViewportPanCalculator.ImeInsetsPhase,
  imeVisible: Boolean,
  imeAccessoryBarHeightPx: Float,
  pcKeyboardEngaged: Boolean,
  pcKeyboardHeightPx: Float,
  pcKeyboardRevealProgress: Float,
): EffectiveKeyboardPanPhase {
  if (imeVisible || imePhase.isOpening || imePhase.isClosing) {
    return EffectiveKeyboardPanPhase(
      fullBottomPx = imePhase.fullImeHeightPx.coerceAtLeast(0f),
      extraBarHeightPx = imeAccessoryBarHeightPx.coerceAtLeast(0f),
      progress = imePhase.progress.coerceIn(0f, 1f),
      isOpening = imePhase.isOpening,
      isClosing = imePhase.isClosing,
      isAnimating = imePhase.isAnimating,
      isVisible = imeVisible,
    )
  }
  val clampedProgress = pcKeyboardRevealProgress.coerceIn(0f, 1f)
  if (pcKeyboardEngaged || clampedProgress > 0.001f) {
    val closing = !pcKeyboardEngaged && clampedProgress > 0.001f
    val animating = (pcKeyboardEngaged && clampedProgress < 0.999f) || closing
    return EffectiveKeyboardPanPhase(
      fullBottomPx = pcKeyboardHeightPx.coerceAtLeast(0f),
      extraBarHeightPx = 0f,
      progress = clampedProgress,
      isOpening = pcKeyboardEngaged,
      isClosing = closing,
      isAnimating = animating,
      isVisible = pcKeyboardEngaged && clampedProgress > 0.001f,
    )
  }
  return EffectiveKeyboardPanPhase(
    fullBottomPx = 0f,
    extraBarHeightPx = 0f,
    progress = 0f,
    isOpening = false,
    isClosing = false,
    isAnimating = false,
    isVisible = false,
  )
}

enum class PcModifierLatchState {
  IDLE,
  HELD,
  ONE_SHOT,
  LOCKED,
}

data class ScancodeId(
  val code: Int,
  val extended: Boolean = false,
)

fun RdpScancode.toScancodeId(): ScancodeId = ScancodeId(code = code, extended = extended)

enum class PcKeyActionKind {
  HARDWARE,
  PAUSE_BREAK,
  CTRL_ALT_DEL,
}

data class PcKeyTarget(
  val scancode: RdpScancode?,
  val kind: PcKeyActionKind = PcKeyActionKind.HARDWARE,
  val repeatable: Boolean = false,
) {
  companion object {
    fun hardware(scancode: RdpScancode): PcKeyTarget {
      val nonRepeatable = WindowsScancodeMap.isModifier(scancode) ||
        WindowsScancodeMap.isLockKey(scancode) ||
        (scancode.extended && scancode.code == 0x37) // PrtSc
      return PcKeyTarget(
        scancode = scancode,
        kind = PcKeyActionKind.HARDWARE,
        repeatable = !nonRepeatable,
      )
    }

    fun pauseBreak(): PcKeyTarget = PcKeyTarget(
      scancode = WindowsScancodeMap.PAUSE_SCANCODE,
      kind = PcKeyActionKind.PAUSE_BREAK,
      repeatable = false,
    )

    fun ctrlAltDel(): PcKeyTarget = PcKeyTarget(
      scancode = null,
      kind = PcKeyActionKind.CTRL_ALT_DEL,
      repeatable = false,
    )
  }
}

data class PcKeyboardVisualState(
  val pressedKeys: Set<ScancodeId> = emptySet(),
  val modifierStates: Map<ScancodeId, PcModifierLatchState> = emptyMap(),
  val capsLockOn: Boolean = false,
  val numLockOn: Boolean = true,
  val scrollLockOn: Boolean = false,
) {
  val isShiftEffective: Boolean
    get() = modifierState(0x2A, false) != PcModifierLatchState.IDLE ||
      modifierState(0x36, false) != PcModifierLatchState.IDLE

  fun modifierState(code: Int, extended: Boolean = false): PcModifierLatchState =
    modifierStates[ScancodeId(code, extended)] ?: PcModifierLatchState.IDLE

  fun isPressed(code: Int, extended: Boolean = false): Boolean =
    ScancodeId(code, extended) in pressedKeys
}

object PcKeyboardTiming {
  const val MODIFIER_TAP_MAX_MS = 300L
  const val MODIFIER_DOUBLE_TAP_WINDOW_MS = 350L
  const val REPEAT_INITIAL_DELAY_MS = 350L
  const val REPEAT_INTERVAL_MS = 50L
}

/**
 * Thread-safe, reference-counted multi-touch state machine for the built-in virtual PC keyboard.
 *
 * Emits hardware scancodes immediately on touch-down (0ms latency), supports true physical
 * multi-finger holds alongside one-shot and double-tap-locked sticky modifiers, and ensures all
 * depressed or latched scancodes are cleanly released on pointer cancel or lifecycle changes.
 */
class VirtualPcKeyboardController(
  private val sendKey: (RdpScancode, Boolean, Boolean?) -> Unit,
  private val onCtrlAltDel: (() -> Unit)? = null,
  private val clockMs: () -> Long = { System.currentTimeMillis() },
  private val onStateChanged: (PcKeyboardVisualState) -> Unit = {},
) {
  private enum class LatchedMode {
    NONE,
    ONE_SHOT,
    LOCKED,
  }

  private data class CounterEntry(
    val scancode: RdpScancode,
    var count: Int,
  )

  private data class ModifierSlot(
    val scancode: RdpScancode,
    var latched: LatchedMode = LatchedMode.NONE,
    var lastOneShotReleaseMs: Long = Long.MIN_VALUE,
    var oneShotPendingRelease: Boolean = false,
    var latchedHoldAcquired: Boolean = false,
  )

  private data class ActiveTouch(
    val token: Long,
    val id: ScancodeId,
    val scancode: RdpScancode,
    val isModifier: Boolean,
    val repeatable: Boolean,
    val downMs: Long,
    val priorLatch: LatchedMode,
    var usedInChord: Boolean = false,
    var holdAcquired: Boolean = false,
  )

  private sealed interface ActionOp {
    data class Key(
      val scancode: RdpScancode,
      val isDown: Boolean,
      val numLockOn: Boolean? = null,
    ) : ActionOp

    data object CtrlAltDel : ActionOp
  }

  private val lock = Any()
  private var nextTokenId = 1L
  private val activeTouches = LinkedHashMap<Long, ActiveTouch>()
  private val heldCounts = LinkedHashMap<ScancodeId, CounterEntry>()
  private val modifierSlots = LinkedHashMap<ScancodeId, ModifierSlot>()

  private var capsLockOn: Boolean = false
  private var numLockOn: Boolean = true
  private var scrollLockOn: Boolean = false
  private var lastPublishedState: PcKeyboardVisualState = PcKeyboardVisualState()

  fun currentState(): PcKeyboardVisualState = synchronized(lock) {
    lastPublishedState
  }

  /**
   * Handles finger down on a PC keycap with 0ms delay.
   * Returns a touch token to pass to [onKeyRepeatTick] and [onKeyPointerUp], or `-1L` when
   * handled atomically (e.g., Ctrl+Alt+Del).
   */
  fun onKeyPointerDown(target: PcKeyTarget): Long {
    val ops = ArrayList<ActionOp>(6)
    var updatedState: PcKeyboardVisualState? = null
    var token = -1L
    val now = clockMs()

    synchronized(lock) {
      when (target.kind) {
        PcKeyActionKind.CTRL_ALT_DEL -> {
          releaseAllLocked(ops)
          if (onCtrlAltDel != null) {
            ops.add(ActionOp.CtrlAltDel)
          }
          updatedState = publishStateIfChangedLocked()
          return@synchronized
        }

        PcKeyActionKind.PAUSE_BREAK,
        PcKeyActionKind.HARDWARE -> {
          val resolved = if (target.kind == PcKeyActionKind.PAUSE_BREAK) {
            if (isModifierFamilyActiveLocked(0x1D)) {
              WindowsScancodeMap.CTRL_BREAK_SCANCODE
            } else {
              WindowsScancodeMap.PAUSE_SCANCODE
            }
          } else {
            target.scancode
          } ?: return@synchronized

          if (shouldTriggerCtrlAltDelLocked(resolved)) {
            releaseAllLocked(ops)
            ops.add(ActionOp.CtrlAltDel)
            updatedState = publishStateIfChangedLocked()
            return@synchronized
          }

          val isMod = target.kind == PcKeyActionKind.HARDWARE && WindowsScancodeMap.isModifier(resolved)
          val id = resolved.toScancodeId()

          // Flush previously consumed one-shot modifiers before pressing the next key (rollover protection).
          flushPendingOneShotModifiersLocked(ops)

          if (isMod) {
            val slot = modifierSlots.getOrPut(id) { ModifierSlot(scancode = resolved) }
            val priorLatch = slot.latched
            acquireScancodeLocked(resolved, ops, numLockOverride = null)
            token = nextTokenId++
            activeTouches[token] = ActiveTouch(
              token = token,
              id = id,
              scancode = resolved,
              isModifier = true,
              repeatable = false,
              downMs = now,
              priorLatch = priorLatch,
              usedInChord = false,
              holdAcquired = true,
            )
          } else {
            for (touch in activeTouches.values) {
              if (touch.isModifier) {
                touch.usedInChord = true
              }
            }
            if (
              target.kind == PcKeyActionKind.HARDWARE &&
              WindowsScancodeMap.isLockKey(resolved) &&
              !isModifierFamilyActiveLocked(0x1D, 0x38, 0x5B, 0x5C)
            ) {
              toggleLockStateLocked(resolved)
            }
            val numLockArg = numLockParamForLocked(resolved)
            acquireScancodeLocked(resolved, ops, numLockOverride = numLockArg)
            for ((modId, slot) in modifierSlots) {
              if (slot.latched == LatchedMode.ONE_SHOT && !hasActiveFingerOnModifierLocked(modId)) {
                slot.oneShotPendingRelease = true
              }
            }
            token = nextTokenId++
            activeTouches[token] = ActiveTouch(
              token = token,
              id = id,
              scancode = resolved,
              isModifier = false,
              repeatable = target.repeatable,
              downMs = now,
              priorLatch = LatchedMode.NONE,
              usedInChord = false,
              holdAcquired = true,
            )
          }
          updatedState = publishStateIfChangedLocked()
        }
      }
    }

    dispatchOutsideLock(ops, updatedState)
    return token
  }

  /**
   * Emits a typematic repeat KeyDown if [token] is still physically held and repeatable.
   */
  fun onKeyRepeatTick(token: Long): Boolean {
    if (token <= 0L) return false
    val ops = ArrayList<ActionOp>(1)
    synchronized(lock) {
      val touch = activeTouches[token] ?: return false
      if (!touch.repeatable) return false
      ops.add(ActionOp.Key(touch.scancode, isDown = true, numLockOn = numLockParamForLocked(touch.scancode)))
    }
    dispatchOutsideLock(ops, updatedState = null)
    return true
  }

  /**
   * Ends the touch identified by [token], releasing non-modifier scancodes and updating modifier
   * one-shot / locked latches.
   */
  fun onKeyPointerUp(token: Long, canceled: Boolean = false) {
    if (token <= 0L) return
    val ops = ArrayList<ActionOp>(6)
    var updatedState: PcKeyboardVisualState? = null
    val now = clockMs()

    synchronized(lock) {
      val touch = activeTouches.remove(token) ?: return@synchronized
      if (touch.isModifier) {
        val slot = modifierSlots.getOrPut(touch.id) { ModifierSlot(scancode = touch.scancode) }
        val durationMs = (now - touch.downMs).coerceAtLeast(0L)
        if (canceled) {
          releaseModifierLatchLocked(slot, ops)
          if (touch.holdAcquired) {
            releaseScancodeLocked(touch.scancode, ops)
          }
        } else {
          when (touch.priorLatch) {
            LatchedMode.NONE -> {
              if (!touch.usedInChord && durationMs <= PcKeyboardTiming.MODIFIER_TAP_MAX_MS) {
                slot.latched = LatchedMode.ONE_SHOT
                slot.lastOneShotReleaseMs = now
                slot.oneShotPendingRelease = false
                if (!slot.latchedHoldAcquired) {
                  acquireScancodeLocked(slot.scancode, ops, numLockOverride = null)
                  slot.latchedHoldAcquired = true
                }
              } else {
                slot.lastOneShotReleaseMs = Long.MIN_VALUE
                slot.oneShotPendingRelease = false
              }
              if (touch.holdAcquired) {
                releaseScancodeLocked(touch.scancode, ops)
              }
            }

            LatchedMode.ONE_SHOT -> {
              val withinDoubleTapWindow =
                slot.lastOneShotReleaseMs != Long.MIN_VALUE &&
                  (now - slot.lastOneShotReleaseMs) <= PcKeyboardTiming.MODIFIER_DOUBLE_TAP_WINDOW_MS
              if (!touch.usedInChord && withinDoubleTapWindow && durationMs <= PcKeyboardTiming.MODIFIER_TAP_MAX_MS) {
                slot.latched = LatchedMode.LOCKED
                slot.oneShotPendingRelease = false
                slot.lastOneShotReleaseMs = Long.MIN_VALUE
                if (!slot.latchedHoldAcquired) {
                  acquireScancodeLocked(slot.scancode, ops, numLockOverride = null)
                  slot.latchedHoldAcquired = true
                }
              } else {
                releaseModifierLatchLocked(slot, ops)
              }
              if (touch.holdAcquired) {
                releaseScancodeLocked(touch.scancode, ops)
              }
            }

            LatchedMode.LOCKED -> {
              if (!touch.usedInChord) {
                releaseModifierLatchLocked(slot, ops)
              }
              if (touch.holdAcquired) {
                releaseScancodeLocked(touch.scancode, ops)
              }
            }
          }
        }
      } else {
        if (touch.holdAcquired) {
          releaseScancodeLocked(touch.scancode, ops)
        }
        flushPendingOneShotModifiersLocked(ops)
      }
      updatedState = publishStateIfChangedLocked()
    }

    dispatchOutsideLock(ops, updatedState)
  }

  /**
   * Called when a remote pointer button is pressed (touchpad click, direct touch tap, or mouse button).
   * Flushes any already-pending one-shots and arms currently active one-shot modifiers for release
   * when the pointer button is lifted, while turning concurrently held finger modifiers into chords.
   */
  fun onPointerButtonDown() {
    val ops = ArrayList<ActionOp>(4)
    var updatedState: PcKeyboardVisualState? = null
    synchronized(lock) {
      for (touch in activeTouches.values) {
        if (touch.isModifier) {
          touch.usedInChord = true
        }
      }
      flushPendingOneShotModifiersLocked(ops)
      for ((modId, slot) in modifierSlots) {
        if (slot.latched == LatchedMode.ONE_SHOT && !hasActiveFingerOnModifierLocked(modId)) {
          slot.oneShotPendingRelease = true
        }
      }
      updatedState = publishStateIfChangedLocked()
    }
    dispatchOutsideLock(ops, updatedState)
  }

  /**
   * Called when a remote pointer button is released, clearing any one-shot modifiers consumed by that click.
   */
  fun onPointerButtonUp() {
    val ops = ArrayList<ActionOp>(4)
    var updatedState: PcKeyboardVisualState? = null
    synchronized(lock) {
      flushPendingOneShotModifiersLocked(ops)
      updatedState = publishStateIfChangedLocked()
    }
    dispatchOutsideLock(ops, updatedState)
  }

  /**
   * Releases all held touches, one-shot/locked modifiers, and residual scancode holds.
   */
  fun releaseAll() {
    val ops = ArrayList<ActionOp>(8)
    var updatedState: PcKeyboardVisualState? = null
    synchronized(lock) {
      releaseAllLocked(ops)
      updatedState = publishStateIfChangedLocked()
    }
    dispatchOutsideLock(ops, updatedState)
  }

  private fun releaseAllLocked(ops: MutableList<ActionOp>) {
    val touchesReversed = activeTouches.values.toList().asReversed()
    activeTouches.clear()
    for (touch in touchesReversed) {
      if (touch.holdAcquired) {
        releaseScancodeLocked(touch.scancode, ops)
      }
    }
    for (slot in modifierSlots.values.toList().asReversed()) {
      releaseModifierLatchLocked(slot, ops)
    }
    if (heldCounts.isNotEmpty()) {
      for (counter in heldCounts.values.toList().asReversed()) {
        if (counter.count > 0) {
          ops.add(ActionOp.Key(counter.scancode, isDown = false))
        }
      }
      heldCounts.clear()
    }
  }

  private fun flushPendingOneShotModifiersLocked(ops: MutableList<ActionOp>) {
    for (slot in modifierSlots.values) {
      if (slot.latched == LatchedMode.ONE_SHOT && slot.oneShotPendingRelease) {
        releaseModifierLatchLocked(slot, ops)
      }
    }
  }

  private fun releaseModifierLatchLocked(slot: ModifierSlot, ops: MutableList<ActionOp>) {
    slot.latched = LatchedMode.NONE
    slot.lastOneShotReleaseMs = Long.MIN_VALUE
    slot.oneShotPendingRelease = false
    if (slot.latchedHoldAcquired) {
      slot.latchedHoldAcquired = false
      releaseScancodeLocked(slot.scancode, ops)
    }
  }

  private fun hasActiveFingerOnModifierLocked(id: ScancodeId): Boolean =
    activeTouches.values.any { it.isModifier && it.id == id }

  private fun isModifierFamilyActiveLocked(vararg scancodeCodes: Int): Boolean {
    for (id in heldCounts.keys) {
      if (id.code in scancodeCodes && (heldCounts[id]?.count ?: 0) > 0) {
        return true
      }
    }
    return false
  }

  private fun shouldTriggerCtrlAltDelLocked(scancode: RdpScancode): Boolean {
    if (onCtrlAltDel == null) return false
    if (!(scancode.extended && scancode.code == 0x53)) return false
    val ctrl = isModifierFamilyActiveLocked(0x1D)
    val alt = isModifierFamilyActiveLocked(0x38)
    val shift = isModifierFamilyActiveLocked(0x2A, 0x36)
    val win = isModifierFamilyActiveLocked(0x5B, 0x5C)
    return ctrl && alt && !shift && !win
  }

  private fun toggleLockStateLocked(scancode: RdpScancode) {
    if (scancode.extended) return
    when (scancode.code) {
      0x3A -> capsLockOn = !capsLockOn
      0x45 -> if (scancode.vkCode != WindowsScancodeMap.VK_PAUSE) numLockOn = !numLockOn
      0x46 -> scrollLockOn = !scrollLockOn
    }
  }

  private fun numLockParamForLocked(scancode: RdpScancode): Boolean? =
    if (WindowsScancodeMap.isNumpadDigitOrDecimal(scancode)) numLockOn else null

  private fun acquireScancodeLocked(
    scancode: RdpScancode,
    ops: MutableList<ActionOp>,
    numLockOverride: Boolean?,
  ) {
    val id = scancode.toScancodeId()
    val counter = heldCounts[id]
    if (counter == null) {
      heldCounts[id] = CounterEntry(scancode, 1)
      ops.add(ActionOp.Key(scancode, isDown = true, numLockOn = numLockOverride))
    } else {
      counter.count += 1
    }
  }

  private fun releaseScancodeLocked(scancode: RdpScancode, ops: MutableList<ActionOp>) {
    val id = scancode.toScancodeId()
    val counter = heldCounts[id] ?: return
    counter.count -= 1
    if (counter.count <= 0) {
      heldCounts.remove(id)
      ops.add(ActionOp.Key(counter.scancode, isDown = false))
    }
  }

  private fun computeVisualStateLocked(): PcKeyboardVisualState {
    val pressed = LinkedHashSet<ScancodeId>(activeTouches.size)
    for (touch in activeTouches.values) {
      pressed.add(touch.id)
    }
    val modStates = LinkedHashMap<ScancodeId, PcModifierLatchState>()
    for ((id, slot) in modifierSlots) {
      val state = when (slot.latched) {
        LatchedMode.LOCKED -> PcModifierLatchState.LOCKED
        LatchedMode.ONE_SHOT -> PcModifierLatchState.ONE_SHOT
        LatchedMode.NONE -> {
          if ((heldCounts[id]?.count ?: 0) > 0) PcModifierLatchState.HELD else PcModifierLatchState.IDLE
        }
      }
      if (state != PcModifierLatchState.IDLE) {
        modStates[id] = state
      }
    }
    for ((id, counter) in heldCounts) {
      if (counter.count > 0 && WindowsScancodeMap.isModifier(counter.scancode) && id !in modStates) {
        modStates[id] = PcModifierLatchState.HELD
      }
    }
    return PcKeyboardVisualState(
      pressedKeys = pressed,
      modifierStates = modStates,
      capsLockOn = capsLockOn,
      numLockOn = numLockOn,
      scrollLockOn = scrollLockOn,
    )
  }

  private fun publishStateIfChangedLocked(): PcKeyboardVisualState? {
    val next = computeVisualStateLocked()
    if (next == lastPublishedState) return null
    lastPublishedState = next
    return next
  }

  private fun dispatchOutsideLock(
    ops: List<ActionOp>,
    updatedState: PcKeyboardVisualState?,
  ) {
    if (updatedState != null) {
      onStateChanged(updatedState)
    }
    for (op in ops) {
      when (op) {
        is ActionOp.Key -> sendKey(op.scancode, op.isDown, op.numLockOn)
        ActionOp.CtrlAltDel -> onCtrlAltDel?.invoke()
      }
    }
  }
}
