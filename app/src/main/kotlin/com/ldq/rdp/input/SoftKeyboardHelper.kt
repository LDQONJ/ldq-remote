package com.ldq.rdp.input

import android.view.KeyCharacterMap
import android.view.KeyEvent

/**
 * Sticky modifier state and text/scancode dispatch logic for the on-screen PC keyboard accessory bar.
 * When a Windows shortcut modifier (Ctrl/Alt/Win) is armed, printable ASCII characters are converted
 * to PS/2 scancode key-combos so shortcuts like Ctrl+C / Ctrl+V / Alt+F4 work reliably.
 */
data class SoftKeyboardStickyModifiers(
  val ctrl: Boolean = false,
  val alt: Boolean = false,
  val shift: Boolean = false,
  val win: Boolean = false,
) {
  fun hasAny(): Boolean = ctrl || alt || shift || win

  fun hasShortcutModifier(): Boolean = ctrl || alt || win

  fun toggleCtrl(): SoftKeyboardStickyModifiers = copy(ctrl = !ctrl)

  fun toggleAlt(): SoftKeyboardStickyModifiers = copy(alt = !alt)

  fun toggleShift(): SoftKeyboardStickyModifiers = copy(shift = !shift)

  fun toggleWin(): SoftKeyboardStickyModifiers = copy(win = !win)

  fun activeScancodes(extraShift: Boolean = false): List<RdpScancode> = buildList(4) {
    if (ctrl) WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)?.let(::add)
    if (alt) WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)?.let(::add)
    if (win) WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)?.let(::add)
    if (shift || extraShift) {
      WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)?.let(::add)
    }
  }
}

class SoftKeyboardDispatcher(
  private val sendKey: (RdpScancode, Boolean) -> Unit,
  private val sendText: (String) -> Unit,
) {
  private val activeDownModifiers = mutableListOf<RdpScancode>()
  private var modifiersWerePressedForKey = false

  fun dispatchCommittedText(
    text: String,
    sticky: SoftKeyboardStickyModifiers,
  ): SoftKeyboardStickyModifiers {
    if (text.isEmpty()) return sticky
    if (!sticky.hasAny()) {
      sendText(text)
      return sticky
    }

    if (text.length == 1) {
      val stroke = WindowsScancodeMap.fromCharForCombo(text[0])
      if (stroke != null) {
        val mods = sticky.activeScancodes(extraShift = stroke.needShift)
        mods.forEach { sendKey(it, true) }
        sendKey(stroke.scancode, true)
        sendKey(stroke.scancode, false)
        mods.asReversed().forEach { sendKey(it, false) }
        return SoftKeyboardStickyModifiers()
      }
    }

    // Multi-char or non-ASCII text while Shift was armed: send raw text and consume sticky mods.
    sendText(text)
    return SoftKeyboardStickyModifiers()
  }

  fun dispatchDeleteBackward(
    count: Int,
    sticky: SoftKeyboardStickyModifiers,
  ): SoftKeyboardStickyModifiers {
    val safeCount = count.coerceIn(0, 64)
    if (safeCount <= 0) return sticky
    val bs = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DEL) ?: return sticky
    val mods = sticky.activeScancodes()
    mods.forEach { sendKey(it, true) }
    repeat(safeCount) {
      sendKey(bs, true)
      sendKey(bs, false)
    }
    mods.asReversed().forEach { sendKey(it, false) }
    return if (mods.isEmpty()) sticky else SoftKeyboardStickyModifiers()
  }

  fun dispatchKeyTap(
    scancode: RdpScancode,
    sticky: SoftKeyboardStickyModifiers,
  ): SoftKeyboardStickyModifiers {
    val mods = sticky.activeScancodes()
    mods.forEach { sendKey(it, true) }
    sendKey(scancode, true)
    sendKey(scancode, false)
    mods.asReversed().forEach { sendKey(it, false) }
    return if (mods.isEmpty()) sticky else SoftKeyboardStickyModifiers()
  }

  fun dispatchKeyChord(
    keyCodes: List<Int>,
    sticky: SoftKeyboardStickyModifiers,
  ): SoftKeyboardStickyModifiers {
    val chord = keyCodes.mapNotNull { WindowsScancodeMap.fromAndroidKeyCode(it) }
    if (chord.isEmpty()) return sticky
    val stickyMods = sticky.activeScancodes()
    val stickyCodes = stickyMods.map { it.code }.toSet()
    val filteredChord = chord.filter { !(WindowsScancodeMap.isModifier(it) && it.code in stickyCodes) }
    if (filteredChord.isEmpty()) return sticky

    stickyMods.forEach { sendKey(it, true) }
    filteredChord.forEach { sendKey(it, true) }
    filteredChord.asReversed().forEach { sendKey(it, false) }
    stickyMods.asReversed().forEach { sendKey(it, false) }
    return if (stickyMods.isEmpty()) sticky else SoftKeyboardStickyModifiers()
  }

  fun dispatchShortcut(
    item: CustomShortcutItem,
    sticky: SoftKeyboardStickyModifiers,
  ): SoftKeyboardStickyModifiers = when {
    item.comboKeys.isNotEmpty() -> dispatchKeyChord(item.comboKeys, sticky)
    item.text.isNotEmpty() -> dispatchCommittedText(item.text, sticky)
    else -> sticky
  }

  /**
   * Handles soft-keyboard / IME KeyEvents routed via View callbacks.
   * Returns `Pair(handled, updatedStickyModifiers)`.
   */
  fun dispatchImeKeyEvent(
    keyCode: Int,
    isDown: Boolean,
    unicodeChar: Int,
    sticky: SoftKeyboardStickyModifiers,
  ): Pair<Boolean, SoftKeyboardStickyModifiers> {
    val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode)
    if (sc != null && !WindowsScancodeMap.isModifier(sc)) {
      if (isDown) {
        releaseDanglingModifiers()
        val mods = sticky.activeScancodes()
        if (mods.isNotEmpty()) {
          mods.forEach { sendKey(it, true) }
          activeDownModifiers.addAll(mods)
          modifiersWerePressedForKey = true
        }
        sendKey(sc, true)
        return true to sticky
      } else {
        sendKey(sc, false)
        val updated = if (modifiersWerePressedForKey) {
          releaseDanglingModifiers()
          SoftKeyboardStickyModifiers()
        } else {
          sticky
        }
        return true to updated
      }
    }

    if (isDown && unicodeChar > 0 && (unicodeChar and KeyCharacterMap.COMBINING_ACCENT) == 0) {
      val chars = String(Character.toChars(unicodeChar))
      val nextSticky = dispatchCommittedText(chars, sticky)
      return true to nextSticky
    }
    return false to sticky
  }

  fun releaseDanglingModifiers() {
    if (activeDownModifiers.isNotEmpty()) {
      activeDownModifiers.asReversed().forEach { sendKey(it, false) }
      activeDownModifiers.clear()
    }
    modifiersWerePressedForKey = false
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

  private val presetsById: Map<String, CustomShortcutItem> =
    presetGroups.flatMap { it.items }.associateBy { it.id }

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
