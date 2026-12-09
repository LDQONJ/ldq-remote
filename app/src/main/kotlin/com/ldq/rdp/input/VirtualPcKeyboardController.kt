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
  const val REPEAT_INITIAL_DELAY_MS = 350L
  const val REPEAT_INTERVAL_MS = 50L
}

/**
 * Thread-safe, reference-counted multi-touch state machine for the built-in virtual PC keyboard.
 *
 * Modifiers behave strictly like physical hardware keys (no sticky one-shot or double-tap latching):
 * holding a modifier keeps it down for chords/clicks until released, and single taps send a clean
 * down+up press. Lock keys (Caps/Num/Scroll) still toggle their lock state indicators.
 */
class VirtualPcKeyboardController(
  private val sendKey: (RdpScancode, Boolean, Boolean?) -> Unit,
  private val onCtrlAltDel: (() -> Unit)? = null,
  @Suppress("unused") private val clockMs: () -> Long = { System.currentTimeMillis() },
  private val onStateChanged: (PcKeyboardVisualState) -> Unit = {},
) {
  private data class CounterEntry(
    val scancode: RdpScancode,
    var count: Int,
  )

  private data class ActiveTouch(
    val token: Long,
    val id: ScancodeId,
    val scancode: RdpScancode,
    val isModifier: Boolean,
    val repeatable: Boolean,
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

          if (!isMod &&
            target.kind == PcKeyActionKind.HARDWARE &&
            WindowsScancodeMap.isLockKey(resolved) &&
            !isModifierFamilyActiveLocked(0x1D, 0x38, 0x5B, 0x5C)
          ) {
            toggleLockStateLocked(resolved)
          }

          val numLockArg = if (isMod) null else numLockParamForLocked(resolved)
          acquireScancodeLocked(resolved, ops, numLockOverride = numLockArg)
          token = nextTokenId++
          activeTouches[token] = ActiveTouch(
            token = token,
            id = id,
            scancode = resolved,
            isModifier = isMod,
            repeatable = if (isMod) false else target.repeatable,
            holdAcquired = true,
          )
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
   * Ends the touch identified by [token], immediately releasing its scancode.
   */
  fun onKeyPointerUp(token: Long, @Suppress("UNUSED_PARAMETER") canceled: Boolean = false) {
    if (token <= 0L) return
    val ops = ArrayList<ActionOp>(4)
    var updatedState: PcKeyboardVisualState? = null

    synchronized(lock) {
      val touch = activeTouches.remove(token) ?: return@synchronized
      if (touch.holdAcquired) {
        releaseScancodeLocked(touch.scancode, ops)
      }
      updatedState = publishStateIfChangedLocked()
    }

    dispatchOutsideLock(ops, updatedState)
  }

  /**
   * No-op retained for pointer-button lifecycle hooks; physically held modifiers stay held until released.
   */
  fun onPointerButtonDown() = Unit

  /**
   * No-op retained for pointer-button lifecycle hooks; physically held modifiers stay held until released.
   */
  fun onPointerButtonUp() = Unit

  /**
   * Releases all held touches and residual scancode holds.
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
    if (heldCounts.isNotEmpty()) {
      for (counter in heldCounts.values.toList().asReversed()) {
        if (counter.count > 0) {
          ops.add(ActionOp.Key(counter.scancode, isDown = false))
        }
      }
      heldCounts.clear()
    }
  }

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
    for ((id, counter) in heldCounts) {
      if (counter.count > 0 && WindowsScancodeMap.isModifier(counter.scancode)) {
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
