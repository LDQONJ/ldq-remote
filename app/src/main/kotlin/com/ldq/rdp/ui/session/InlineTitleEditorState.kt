package com.ldq.rdp.ui.session

import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.input.rime.RimeKeysym

internal sealed interface InlineTitleKeyAction {
  data object Ignored : InlineTitleKeyAction
  data object Handled : InlineTitleKeyAction
  data object Commit : InlineTitleKeyAction
  data object Cancel : InlineTitleKeyAction
  data class Copy(val text: String) : InlineTitleKeyAction
  data class Cut(val text: String) : InlineTitleKeyAction
  data object RequestPaste : InlineTitleKeyAction
}

/**
 * Pure-Kotlin single-line text editor state machine used for inline tab title renaming
 * under the unified hardware-keyboard / Rime / VirtualPcKeyboard pipeline so pointer capture
 * and full keyboard interception never have to be torn down during renaming.
 */
internal class InlineTitleEditorState(initialText: String = "") {
  var text: String = sanitizeSingleLine(initialText)
    private set
  var cursor: Int = text.length
    private set
  var anchor: Int = text.length
    private set

  val selectionStart: Int get() = minOf(cursor, anchor)
  val selectionEnd: Int get() = maxOf(cursor, anchor)
  val hasSelection: Boolean get() = cursor != anchor

  fun reset(initialText: String, selectAll: Boolean = true) {
    text = sanitizeSingleLine(initialText)
    if (selectAll) {
      anchor = 0
      cursor = text.length
    } else {
      anchor = text.length
      cursor = text.length
    }
  }

  fun syncFromExternal(externalText: String) {
    val cleaned = sanitizeSingleLine(externalText)
    if (cleaned == text) return
    text = cleaned
    cursor = cursor.coerceIn(0, text.length)
    anchor = anchor.coerceIn(0, text.length)
  }

  fun clear() {
    text = ""
    cursor = 0
    anchor = 0
  }

  fun selectAll() {
    anchor = 0
    cursor = text.length
  }

  fun selectedText(): String =
    if (!hasSelection) "" else text.substring(selectionStart, selectionEnd)

  fun setCursor(index: Int, extendSelection: Boolean = false) {
    val clamped = snapToCodePointBoundary(index.coerceIn(0, text.length))
    cursor = clamped
    if (!extendSelection) {
      anchor = clamped
    }
  }

  fun selectWordAt(index: Int) {
    if (text.isEmpty()) {
      anchor = 0
      cursor = 0
      return
    }
    val safeIdx = snapToCodePointBoundary(index.coerceIn(0, text.length))
    val range = wordRangeAt(safeIdx)
    anchor = range.first
    cursor = range.second
  }

  fun insertText(raw: String) {
    val cleaned = sanitizeSingleLine(raw)
    if (cleaned.isEmpty() && !hasSelection) return
    val start = selectionStart
    val end = selectionEnd
    text = buildString(text.length - (end - start) + cleaned.length) {
      append(text, 0, start)
      append(cleaned)
      append(text, end, text.length)
    }
    val nextCursor = start + cleaned.length
    cursor = nextCursor
    anchor = nextCursor
  }

  fun moveLeft(byWord: Boolean = false, extendSelection: Boolean = false) {
    if (!extendSelection && hasSelection && !byWord) {
      setCursor(selectionStart, extendSelection = false)
      return
    }
    val next = if (byWord) prevWordBoundary(cursor) else prevCodePointIndex(cursor)
    setCursor(next, extendSelection = extendSelection)
  }

  fun moveRight(byWord: Boolean = false, extendSelection: Boolean = false) {
    if (!extendSelection && hasSelection && !byWord) {
      setCursor(selectionEnd, extendSelection = false)
      return
    }
    val next = if (byWord) nextWordBoundary(cursor) else nextCodePointIndex(cursor)
    setCursor(next, extendSelection = extendSelection)
  }

  fun moveHome(extendSelection: Boolean = false) {
    setCursor(0, extendSelection = extendSelection)
  }

  fun moveEnd(extendSelection: Boolean = false) {
    setCursor(text.length, extendSelection = extendSelection)
  }

  fun backspace(byWord: Boolean = false) {
    if (hasSelection) {
      deleteSelection()
      return
    }
    if (cursor <= 0) return
    val start = if (byWord) prevWordBoundary(cursor) else prevCodePointIndex(cursor)
    deleteRange(start, cursor)
  }

  fun deleteForward(byWord: Boolean = false) {
    if (hasSelection) {
      deleteSelection()
      return
    }
    if (cursor >= text.length) return
    val end = if (byWord) nextWordBoundary(cursor) else nextCodePointIndex(cursor)
    deleteRange(cursor, end)
  }

  fun cut(): String {
    if (!hasSelection) return ""
    val removed = selectedText()
    deleteSelection()
    return removed
  }

  fun handleScancode(
    sc: RdpScancode,
    isDown: Boolean,
    shift: Boolean,
    ctrl: Boolean,
    alt: Boolean,
    meta: Boolean,
    capsLock: Boolean,
    numLock: Boolean,
  ): InlineTitleKeyAction {
    if (!isDown) return InlineTitleKeyAction.Ignored
    if (alt || meta) return InlineTitleKeyAction.Ignored

    if (ctrl) {
      return when {
        sc.extended && sc.code == 0x4B -> {
          moveLeft(byWord = true, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        sc.extended && sc.code == 0x4D -> {
          moveRight(byWord = true, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        sc.extended && sc.code == 0x47 -> {
          moveHome(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        sc.extended && sc.code == 0x4F -> {
          moveEnd(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        sc.extended && sc.code == 0x53 -> {
          deleteForward(byWord = true)
          InlineTitleKeyAction.Handled
        }
        sc.extended && sc.code == 0x52 -> {
          val sel = selectedText()
          if (sel.isNotEmpty()) InlineTitleKeyAction.Copy(sel) else InlineTitleKeyAction.Handled
        }
        !sc.extended && sc.code == 0x0E -> {
          backspace(byWord = true)
          InlineTitleKeyAction.Handled
        }
        !sc.extended && sc.code == 0x1E -> { // Ctrl+A
          selectAll()
          InlineTitleKeyAction.Handled
        }
        !sc.extended && sc.code == 0x2E -> { // Ctrl+C
          val sel = selectedText()
          if (sel.isNotEmpty()) InlineTitleKeyAction.Copy(sel) else InlineTitleKeyAction.Handled
        }
        !sc.extended && sc.code == 0x2D -> { // Ctrl+X
          val removed = cut()
          if (removed.isNotEmpty()) InlineTitleKeyAction.Cut(removed) else InlineTitleKeyAction.Handled
        }
        !sc.extended && sc.code == 0x2F -> InlineTitleKeyAction.RequestPaste // Ctrl+V
        !sc.extended && sc.code == 0x1C -> InlineTitleKeyAction.Commit
        sc.extended && sc.code == 0x1C -> InlineTitleKeyAction.Commit
        !sc.extended && sc.code == 0x01 -> InlineTitleKeyAction.Cancel
        // Numpad navigation with NumLock OFF
        !sc.extended && !numLock && sc.code == 0x4B -> {
          moveLeft(byWord = true, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        !sc.extended && !numLock && sc.code == 0x4D -> {
          moveRight(byWord = true, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        !sc.extended && !numLock && sc.code == 0x47 -> {
          moveHome(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        !sc.extended && !numLock && sc.code == 0x4F -> {
          moveEnd(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        !sc.extended && !numLock && sc.code == 0x53 -> {
          deleteForward(byWord = true)
          InlineTitleKeyAction.Handled
        }
        else -> InlineTitleKeyAction.Handled
      }
    }

    if (sc.extended) {
      return when (sc.code) {
        0x1C -> InlineTitleKeyAction.Commit // Numpad Enter
        0x4B -> {
          moveLeft(byWord = false, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        0x4D -> {
          moveRight(byWord = false, extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        0x47 -> {
          moveHome(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        0x4F -> {
          moveEnd(extendSelection = shift)
          InlineTitleKeyAction.Handled
        }
        0x53 -> {
          if (shift && hasSelection) {
            InlineTitleKeyAction.Cut(cut())
          } else {
            deleteForward(byWord = false)
            InlineTitleKeyAction.Handled
          }
        }
        0x52 -> if (shift) InlineTitleKeyAction.RequestPaste else InlineTitleKeyAction.Handled
        0x35 -> {
          insertText("/")
          InlineTitleKeyAction.Handled
        }
        else -> InlineTitleKeyAction.Handled
      }
    }

    return when (sc.code) {
      0x01 -> InlineTitleKeyAction.Cancel
      0x0E -> {
        backspace(byWord = false)
        InlineTitleKeyAction.Handled
      }
      0x1C -> InlineTitleKeyAction.Commit
      0x0F -> InlineTitleKeyAction.Ignored // Tab does not insert into title
      else -> {
        val keysym = RimeKeysym.scancodeToKeysym(sc, shift = shift, capsLock = capsLock, numLock = numLock)
        val ch = keysymToPrintableText(keysym)
        if (ch != null) {
          insertText(ch)
          InlineTitleKeyAction.Handled
        } else {
          when (keysym) {
            RimeKeysym.LEFT -> {
              moveLeft(byWord = false, extendSelection = shift)
              InlineTitleKeyAction.Handled
            }
            RimeKeysym.RIGHT -> {
              moveRight(byWord = false, extendSelection = shift)
              InlineTitleKeyAction.Handled
            }
            RimeKeysym.HOME -> {
              moveHome(extendSelection = shift)
              InlineTitleKeyAction.Handled
            }
            RimeKeysym.END -> {
              moveEnd(extendSelection = shift)
              InlineTitleKeyAction.Handled
            }
            RimeKeysym.DELETE -> {
              if (shift && hasSelection) {
                InlineTitleKeyAction.Cut(cut())
              } else {
                deleteForward(byWord = false)
                InlineTitleKeyAction.Handled
              }
            }
            RimeKeysym.KP_ENTER -> InlineTitleKeyAction.Commit
            else -> InlineTitleKeyAction.Ignored
          }
        }
      }
    }
  }

  private fun deleteSelection() {
    if (!hasSelection) return
    deleteRange(selectionStart, selectionEnd)
  }

  private fun deleteRange(start: Int, end: Int) {
    if (start >= end) return
    text = buildString(text.length - (end - start)) {
      append(text, 0, start)
      append(text, end, text.length)
    }
    cursor = start
    anchor = start
  }

  private fun prevCodePointIndex(idx: Int): Int {
    if (idx <= 0) return 0
    return text.codePointBefore(idx).let { cp ->
      (idx - Character.charCount(cp)).coerceAtLeast(0)
    }
  }

  private fun nextCodePointIndex(idx: Int): Int {
    if (idx >= text.length) return text.length
    return text.codePointAt(idx).let { cp ->
      (idx + Character.charCount(cp)).coerceAtMost(text.length)
    }
  }

  private fun snapToCodePointBoundary(idx: Int): Int {
    if (idx <= 0) return 0
    if (idx >= text.length) return text.length
    return if (Character.isLowSurrogate(text[idx]) && Character.isHighSurrogate(text[idx - 1])) {
      idx - 1
    } else {
      idx
    }
  }

  private fun charClass(cp: Int): Int = when {
    cp <= 0x20 || Character.isWhitespace(cp) || cp == '\u00A0'.code || cp == '\u3000'.code -> 0
    cp in 0x2500..0x259F || (cp <= 0xFFFF && cp.toChar() in DELIMITERS) -> 1
    else -> 2
  }

  private fun prevWordBoundary(idx: Int): Int {
    var i = snapToCodePointBoundary(idx.coerceIn(0, text.length))
    while (i > 0) {
      val prev = prevCodePointIndex(i)
      if (charClass(text.codePointAt(prev)) != 0) break
      i = prev
    }
    if (i <= 0) return 0
    val targetClass = charClass(text.codePointAt(prevCodePointIndex(i)))
    while (i > 0) {
      val prev = prevCodePointIndex(i)
      if (charClass(text.codePointAt(prev)) != targetClass) break
      i = prev
    }
    return i
  }

  private fun nextWordBoundary(idx: Int): Int {
    var i = snapToCodePointBoundary(idx.coerceIn(0, text.length))
    while (i < text.length) {
      val cp = text.codePointAt(i)
      if (charClass(cp) != 0) break
      i += Character.charCount(cp)
    }
    if (i >= text.length) return text.length
    val targetClass = charClass(text.codePointAt(i))
    while (i < text.length) {
      val cp = text.codePointAt(i)
      if (charClass(cp) != targetClass) break
      i += Character.charCount(cp)
    }
    return i
  }

  private fun wordRangeAt(idx: Int): Pair<Int, Int> {
    if (text.isEmpty()) return 0 to 0
    val clamped = if (idx >= text.length) prevCodePointIndex(text.length) else snapToCodePointBoundary(idx)
    val cls = charClass(text.codePointAt(clamped))
    var start = clamped
    while (start > 0) {
      val prev = prevCodePointIndex(start)
      if (charClass(text.codePointAt(prev)) != cls) break
      start = prev
    }
    var end = nextCodePointIndex(clamped)
    while (end < text.length) {
      val cp = text.codePointAt(end)
      if (charClass(cp) != cls) break
      end += Character.charCount(cp)
    }
    return start to end
  }

  companion object {
    private const val DELIMITERS = " /\\()\"'-.,:;<>~!@#$%^&*|+=[]{}?│，。、；：“”‘’（）【】《》！？—…"

    fun sanitizeSingleLine(raw: String): String =
      if (raw.indexOf('\n') < 0 && raw.indexOf('\r') < 0) raw else raw.replace("\r", "").replace("\n", "")

    private fun keysymToPrintableText(keysym: Int): String? = when {
      keysym in 0x20..0x7E -> keysym.toChar().toString()
      keysym in RimeKeysym.KP_0..(RimeKeysym.KP_0 + 9) -> ('0' + (keysym - RimeKeysym.KP_0)).toString()
      keysym == RimeKeysym.KP_MULTIPLY -> "*"
      keysym == RimeKeysym.KP_ADD -> "+"
      keysym == RimeKeysym.KP_SUBTRACT -> "-"
      keysym == RimeKeysym.KP_DECIMAL -> "."
      keysym == RimeKeysym.KP_DIVIDE -> "/"
      else -> null
    }
  }
}
