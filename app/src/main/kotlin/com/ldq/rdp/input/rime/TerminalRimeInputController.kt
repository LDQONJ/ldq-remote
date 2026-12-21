package com.ldq.rdp.input.rime

import com.ldq.rdp.input.RdpScancode
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

data class RimeCandidateItem(
  val index: Int,
  val label: String,
  val text: String,
  val comment: String,
  val isHighlighted: Boolean,
)

data class TerminalRimeUiState(
  val ready: Boolean = false,
  val loading: Boolean = false,
  val loadError: String? = null,
  val chineseMode: Boolean = false,
  val asciiPunct: Boolean = false,
  val schemaId: String = RimeSchemaCatalog.DEFAULT_SCHEMA_ID,
  val preedit: String = "",
  val rawInput: String = "",
  val cursorPos: Int = 0,
  val pageNo: Int = 0,
  val pageSize: Int = 9,
  val isLastPage: Boolean = true,
  val candidates: List<RimeCandidateItem> = emptyList(),
) {
  val isComposing: Boolean get() = preedit.isNotEmpty() || rawInput.isNotEmpty() || candidates.isNotEmpty()
}

sealed interface RimeKeyResult {
  /** Pass key directly through to TerminalScancodeTranslator. */
  data object PassThrough : RimeKeyResult

  /** Key was handled by Rime; emit [commitText] (if non-empty) as UTF-8 to the terminal. */
  data class Consumed(val commitText: String? = null) : RimeKeyResult
}

/**
 * Pure-Kotlin state machine implementing Windows-PC-style Chinese/English switching and
 * Rime key routing for physical keyboards in the remote terminal.
 */
class TerminalRimeInputController(
  private val engine: RimeEngineApi,
  private val onModeChanged: ((chineseMode: Boolean, asciiPunct: Boolean) -> Unit)? = null,
  private val onCommitAsync: ((String) -> Unit)? = null,
) {
  private val lock = Any()
  private val _uiState = MutableStateFlow(TerminalRimeUiState())
  val uiState: StateFlow<TerminalRimeUiState> = _uiState.asStateFlow()

  private var sessionId: Long = 0L
  private var leftCtrl = false
  private var rightCtrl = false
  private var leftShift = false
  private var rightShift = false
  private var leftAlt = false
  private var rightAlt = false
  private var leftMeta = false
  private var rightMeta = false
  private var capsLock = false
  private var numLock = true
  private var shiftTapArmed = false

  @Volatile
  var enabled: Boolean = true

  fun markLoading(loading: Boolean, error: String? = null) {
    synchronized(lock) {
      _uiState.value = _uiState.value.copy(loading = loading, loadError = error)
    }
  }

  fun attachInitializedEngine(
    initialSchemaId: String = RimeSchemaCatalog.DEFAULT_SCHEMA_ID,
    initialChineseMode: Boolean = false,
    initialAsciiPunct: Boolean = false,
  ): Boolean {
    synchronized(lock) {
      if (sessionId == 0L) {
        sessionId = engine.createSession()
      }
      if (sessionId == 0L) {
        _uiState.value = _uiState.value.copy(ready = false, loading = false, loadError = "无法创建 Rime 会话")
        return false
      }
      val targetSchema = RimeSchemaCatalog.findOrDefault(initialSchemaId).id
      engine.selectSchema(sessionId, targetSchema)
      // Keep Rime itself out of ascii_mode; this controller explicitly routes English vs Chinese.
      engine.setOption(sessionId, "ascii_mode", false)
      engine.setOption(sessionId, "full_shape", false)
      engine.setOption(sessionId, "ascii_punct", initialAsciiPunct)
      _uiState.value = TerminalRimeUiState(
        ready = true,
        loading = false,
        loadError = null,
        chineseMode = initialChineseMode,
        asciiPunct = initialAsciiPunct,
        schemaId = targetSchema,
      )
      return true
    }
  }

  fun release() {
    synchronized(lock) {
      if (sessionId != 0L) {
        engine.destroySession(sessionId)
        sessionId = 0L
      }
      resetModifiersLocked()
      _uiState.value = TerminalRimeUiState()
    }
  }

  fun resetModifiersAndCancelComposition() {
    synchronized(lock) {
      resetModifiersLocked()
      if (sessionId != 0L) {
        engine.clearComposition(sessionId)
      }
      refreshContextLocked()
    }
  }

  /** Called when the user switches terminal tabs or focus leaves the terminal. */
  fun cancelComposition() {
    synchronized(lock) {
      shiftTapArmed = false
      if (sessionId != 0L) {
        engine.clearComposition(sessionId)
      }
      refreshContextLocked()
    }
  }

  fun selectSchema(schemaId: String): Boolean {
    val target = RimeSchemaCatalog.findOrDefault(schemaId).id
    synchronized(lock) {
      if (sessionId == 0L) {
        _uiState.value = _uiState.value.copy(schemaId = target)
        return false
      }
      engine.clearComposition(sessionId)
      val ok = engine.selectSchema(sessionId, target)
      engine.setOption(sessionId, "ascii_mode", false)
      engine.setOption(sessionId, "full_shape", false)
      engine.setOption(sessionId, "ascii_punct", _uiState.value.asciiPunct)
      _uiState.value = _uiState.value.copy(schemaId = if (ok) target else _uiState.value.schemaId)
      refreshContextLocked()
      return ok
    }
  }

  fun toggleChineseMode(): String? {
    val committed: String?
    val nextChinese: Boolean
    val asciiPunct: Boolean
    synchronized(lock) {
      committed = toggleChineseModeLocked()
      nextChinese = _uiState.value.chineseMode
      asciiPunct = _uiState.value.asciiPunct
    }
    onModeChanged?.invoke(nextChinese, asciiPunct)
    if (!committed.isNullOrEmpty()) {
      onCommitAsync?.invoke(committed)
    }
    return committed
  }

  fun setChineseMode(chinese: Boolean) {
    val committed: String?
    val asciiPunct: Boolean
    synchronized(lock) {
      if (_uiState.value.chineseMode == chinese) return
      committed = if (!chinese) commitRawInputAndClearLocked() else null
      _uiState.value = _uiState.value.copy(chineseMode = chinese)
      refreshContextLocked()
      asciiPunct = _uiState.value.asciiPunct
    }
    onModeChanged?.invoke(chinese, asciiPunct)
    if (!committed.isNullOrEmpty()) {
      onCommitAsync?.invoke(committed)
    }
  }

  fun setAsciiPunct(asciiPunct: Boolean) {
    val chineseMode: Boolean
    synchronized(lock) {
      if (sessionId != 0L) {
        engine.setOption(sessionId, "ascii_punct", asciiPunct)
      }
      _uiState.value = _uiState.value.copy(asciiPunct = asciiPunct)
      chineseMode = _uiState.value.chineseMode
    }
    onModeChanged?.invoke(chineseMode, asciiPunct)
  }

  fun selectCandidate(indexOnPage: Int) {
    val committed: String?
    synchronized(lock) {
      if (sessionId == 0L || indexOnPage < 0) return
      if (!engine.selectCandidateOnCurrentPage(sessionId, indexOnPage)) return
      committed = engine.consumeCommit(sessionId)
      refreshContextLocked()
    }
    if (!committed.isNullOrEmpty()) {
      onCommitAsync?.invoke(committed)
    }
  }

  fun prevPage() {
    synchronized(lock) {
      if (sessionId == 0L || !_uiState.value.isComposing) return
      engine.processKey(sessionId, RimeKeysym.PAGE_UP, 0)
      refreshContextLocked()
    }
  }

  fun nextPage() {
    synchronized(lock) {
      if (sessionId == 0L || !_uiState.value.isComposing) return
      engine.processKey(sessionId, RimeKeysym.PAGE_DOWN, 0)
      refreshContextLocked()
    }
  }

  /**
   * Handles a physical keyboard scancode event.
   * Modifier events always return [RimeKeyResult.PassThrough] so the caller keeps
   * `TerminalScancodeTranslator` synchronized with held physical modifiers.
   */
  fun onScancodeEvent(
    sc: RdpScancode,
    isDown: Boolean,
    numLockOverride: Boolean? = null,
  ): RimeKeyResult {
    var modeChangedEvent: Pair<Boolean, Boolean>? = null
    val result: RimeKeyResult = synchronized(lock) {
      if (numLockOverride != null) {
        numLock = numLockOverride
      }
      if (RimeKeysym.isShiftScancode(sc)) {
        val isLeft = sc.code == 0x2A
        val prevCtrl = leftCtrl || rightCtrl
        val prevAlt = leftAlt || rightAlt
        val prevMeta = leftMeta || rightMeta
        val otherShiftHeld = if (isLeft) rightShift else leftShift
        val alreadyThisShift = if (isLeft) leftShift else rightShift

        if (isLeft) leftShift = isDown else rightShift = isDown

        if (enabled && _uiState.value.ready) {
          if (isDown) {
            if (!alreadyThisShift && !otherShiftHeld && !prevCtrl && !prevAlt && !prevMeta) {
              shiftTapArmed = true
            } else {
              shiftTapArmed = false
            }
          } else {
            val shouldToggle = shiftTapArmed && !otherShiftHeld && !prevCtrl && !prevAlt && !prevMeta
            shiftTapArmed = false
            if (shouldToggle) {
              val committed = toggleChineseModeLocked()
              modeChangedEvent = _uiState.value.chineseMode to _uiState.value.asciiPunct
              if (!committed.isNullOrEmpty()) {
                return@synchronized RimeKeyResult.Consumed(committed)
              }
            }
          }
        } else {
          shiftTapArmed = false
        }
        return@synchronized RimeKeyResult.PassThrough
      }

      if (RimeKeysym.isCtrlScancode(sc)) {
        if (sc.extended) rightCtrl = isDown else leftCtrl = isDown
        if (isDown) shiftTapArmed = false
        return@synchronized RimeKeyResult.PassThrough
      }
      if (RimeKeysym.isAltScancode(sc)) {
        if (sc.extended) rightAlt = isDown else leftAlt = isDown
        if (isDown) shiftTapArmed = false
        return@synchronized RimeKeyResult.PassThrough
      }
      if (RimeKeysym.isMetaScancode(sc)) {
        if (sc.code == 0x5B) leftMeta = isDown else rightMeta = isDown
        if (isDown) shiftTapArmed = false
        return@synchronized RimeKeyResult.PassThrough
      }
      if (RimeKeysym.isCapsLockScancode(sc)) {
        if (isDown) {
          capsLock = !capsLock
          shiftTapArmed = false
        }
        return@synchronized RimeKeyResult.PassThrough
      }
      if (!sc.extended && sc.code == 0x45 && sc.vkCode != 0x13) { // NumLock (not Pause)
        if (isDown) {
          numLock = !numLock
          shiftTapArmed = false
        }
        return@synchronized RimeKeyResult.PassThrough
      }

      if (isDown) {
        shiftTapArmed = false
      }

      if (!enabled || !_uiState.value.ready || sessionId == 0L) {
        return@synchronized RimeKeyResult.PassThrough
      }

      val ctrl = leftCtrl || rightCtrl
      val alt = leftAlt || rightAlt
      val meta = leftMeta || rightMeta
      val shift = leftShift || rightShift

      if (!isDown) {
        return@synchronized RimeKeyResult.PassThrough
      }

      // Ctrl+Space: toggle Chinese/English (matches Windows IME behavior)
      if (ctrl && !alt && !meta && !shift && !sc.extended && sc.code == 0x39) {
        val committed = toggleChineseModeLocked()
        modeChangedEvent = _uiState.value.chineseMode to _uiState.value.asciiPunct
        return@synchronized RimeKeyResult.Consumed(committed)
      }

      // Ctrl+. : toggle Chinese/English punctuation
      if (ctrl && !alt && !meta && !shift && !sc.extended && sc.code == 0x34) {
        val nextPunct = !_uiState.value.asciiPunct
        engine.setOption(sessionId, "ascii_punct", nextPunct)
        _uiState.value = _uiState.value.copy(asciiPunct = nextPunct)
        modeChangedEvent = _uiState.value.chineseMode to nextPunct
        return@synchronized RimeKeyResult.Consumed(null)
      }

      // English mode: zero-latency direct passthrough to terminal
      if (!_uiState.value.chineseMode) {
        return@synchronized RimeKeyResult.PassThrough
      }

      // Alt/Meta chords always bypass Rime (e.g., Alt+Tab, Win+*)
      if (alt || meta) {
        return@synchronized RimeKeyResult.PassThrough
      }

      val composing = _uiState.value.isComposing

      // Ctrl chords bypass Rime when not composing (Ctrl+C, Ctrl+D, Ctrl+R, etc.)
      if (ctrl && !composing) {
        return@synchronized RimeKeyResult.PassThrough
      }

      // CapsLock ON while not composing: emit direct uppercase ASCII (Windows good_old_caps_lock)
      if (capsLock && !composing && RimeKeysym.isLetterScancode(sc)) {
        return@synchronized RimeKeyResult.PassThrough
      }

      // When not composing, only route letters and punctuation into Rime; digits/enter/space/arrows/F-keys go straight to terminal.
      if (!composing) {
        val isRimeStartKey = RimeKeysym.isLetterScancode(sc) ||
          RimeKeysym.isPunctuationScancode(sc) ||
          RimeKeysym.isShiftedDigitPunctuation(sc, shift)
        if (!isRimeStartKey) {
          return@synchronized RimeKeyResult.PassThrough
        }
        // In English-punctuation mode, punctuation bypasses Rime directly unless it's '`'/'v' already bypassed.
        if (_uiState.value.asciiPunct && (RimeKeysym.isPunctuationScancode(sc) || RimeKeysym.isShiftedDigitPunctuation(sc, shift))) {
          return@synchronized RimeKeyResult.PassThrough
        }
      }

      val keysym = RimeKeysym.scancodeToKeysym(sc, shift = shift, capsLock = capsLock, numLock = numLock)
      if (keysym == 0) {
        return@synchronized if (composing && ctrl) RimeKeyResult.Consumed(null) else RimeKeyResult.PassThrough
      }
      // capsLock is already applied to keysym; omitting LOCK_MASK prevents librime's
      // ascii_composer::ProcessCapsLock from rejecting uppercase letters mid-composition,
      // matching Microsoft Pinyin inline mixed-case input (e.g. ha'ji'mi'HAJIMI -> 哈基米HAJIMI).
      val mask = RimeKeysym.buildMask(shift = shift, caps = false, ctrl = ctrl, alt = false)
      val handled = engine.processKey(sessionId, keysym, mask)
      val committed = engine.consumeCommit(sessionId)
      refreshContextLocked()

      if (handled || !committed.isNullOrEmpty()) {
        RimeKeyResult.Consumed(committed)
      } else if (composing && ctrl) {
        // Block unhandled Ctrl chords (Ctrl+C, Ctrl+D, Ctrl+Z, etc.) while candidate bar is open,
        // matching Microsoft Pinyin so ^C does not jump the terminal prompt mid-composition.
        RimeKeyResult.Consumed(null)
      } else {
        RimeKeyResult.PassThrough
      }
    }

    modeChangedEvent?.let { (zh, ap) ->
      onModeChanged?.invoke(zh, ap)
    }
    return result
  }

  private fun toggleChineseModeLocked(): String? {
    val cur = _uiState.value
    val nextChinese = !cur.chineseMode
    val committed = if (!nextChinese && cur.isComposing) {
      commitRawInputAndClearLocked()
    } else {
      null
    }
    _uiState.value = cur.copy(chineseMode = nextChinese)
    refreshContextLocked()
    return committed
  }

  private fun commitRawInputAndClearLocked(): String? {
    if (sessionId == 0L) return null
    val raw = engine.getContext(sessionId)?.rawInput?.takeIf { it.isNotEmpty() }
      ?: _uiState.value.rawInput.takeIf { it.isNotEmpty() }
    engine.clearComposition(sessionId)
    return raw
  }

  private fun refreshContextLocked() {
    val prev = _uiState.value
    if (sessionId == 0L) {
      _uiState.value = prev.copy(
        preedit = "",
        rawInput = "",
        cursorPos = 0,
        pageNo = 0,
        isLastPage = true,
        candidates = emptyList(),
      )
      return
    }
    val ctx = engine.getContext(sessionId)
    if (ctx == null) {
      _uiState.value = prev.copy(
        preedit = "",
        rawInput = "",
        cursorPos = 0,
        pageNo = 0,
        isLastPage = true,
        candidates = emptyList(),
      )
      return
    }
    val count = ctx.candidateTexts.size
    val items = ArrayList<RimeCandidateItem>(count)
    for (i in 0 until count) {
      items.add(
        RimeCandidateItem(
          index = i,
          label = ctx.selectLabels.getOrNull(i).orEmpty().ifEmpty { ((i + 1) % 10).toString() },
          text = ctx.candidateTexts[i],
          comment = ctx.candidateComments.getOrNull(i).orEmpty(),
          isHighlighted = i == ctx.highlightedIndex,
        ),
      )
    }
    _uiState.value = prev.copy(
      preedit = ctx.preedit,
      rawInput = ctx.rawInput,
      cursorPos = ctx.cursorPos,
      pageNo = ctx.pageNo,
      pageSize = if (ctx.pageSize > 0) ctx.pageSize else prev.pageSize,
      isLastPage = ctx.isLastPage,
      candidates = items,
    )
  }

  private fun resetModifiersLocked() {
    leftCtrl = false
    rightCtrl = false
    leftShift = false
    rightShift = false
    leftAlt = false
    rightAlt = false
    leftMeta = false
    rightMeta = false
    shiftTapArmed = false
  }
}
