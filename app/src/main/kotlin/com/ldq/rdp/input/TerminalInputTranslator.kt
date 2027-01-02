package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.rdp.RdpMouseButton
import java.nio.charset.StandardCharsets

/**
 * Stateful translator converting physical/virtual PC keyboard scancode press & release events
 * (including held modifier chords and CapsLock/NumLock state) into VT100/xterm terminal byte
 * sequences suitable for ConPTY and remote POSIX shells.
 */
class TerminalScancodeTranslator {
  private val lock = Any()

  private var leftCtrlHeld = false
  private var rightCtrlHeld = false
  private var leftShiftHeld = false
  private var rightShiftHeld = false
  private var leftAltHeld = false
  private var rightAltHeld = false
  private var leftWinHeld = false
  private var rightWinHeld = false
  private var capsLockOn = false
  private var numLockOn = true

  @Volatile
  var applicationCursorKeys: Boolean = false

  @Volatile
  var win32InputMode: Boolean = false

  fun resetModifiers() {
    synchronized(lock) {
      leftCtrlHeld = false
      rightCtrlHeld = false
      leftShiftHeld = false
      rightShiftHeld = false
      leftAltHeld = false
      rightAltHeld = false
      leftWinHeld = false
      rightWinHeld = false
    }
  }

  fun currentModifiers(): SoftKeyboardHeldModifiers = synchronized(lock) {
    SoftKeyboardHeldModifiers(
      ctrl = leftCtrlHeld || rightCtrlHeld,
      alt = leftAltHeld || rightAltHeld,
      shift = leftShiftHeld || rightShiftHeld,
      win = leftWinHeld || rightWinHeld,
    )
  }

  fun isCapsLockOn(): Boolean = synchronized(lock) { capsLockOn }

  fun isNumLockOn(): Boolean = synchronized(lock) { numLockOn }

  fun onKeyEvent(
    keyCode: Int,
    isDown: Boolean,
    numLockOverride: Boolean? = null,
  ): ByteArray {
    val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode) ?: return ByteArray(0)
    return onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
  }

  fun onScancodeEvent(
    scancode: RdpScancode,
    isDown: Boolean,
    numLockOverride: Boolean? = null,
  ): ByteArray {
    synchronized(lock) {
      if (numLockOverride != null) {
        numLockOn = numLockOverride
      }
      if (updateModifierStateLocked(scancode, isDown)) {
        return ByteArray(0)
      }
      if (scancode.code == 0x3A && !scancode.extended) {
        if (isDown) capsLockOn = !capsLockOn
        return ByteArray(0)
      }
      if (scancode.code == 0x45 && !scancode.extended) {
        // Pause key (when NumLock or Pause): no VT emission unless extended NumLock path below
        if (scancode.vkCode == WindowsScancodeMap.VK_PAUSE) return ByteArray(0)
        if (isDown) numLockOn = !numLockOn
        return ByteArray(0)
      }
      if (scancode.code == 0x46 && !scancode.extended) {
        // ScrollLock
        return ByteArray(0)
      }
      if (!isDown) {
        return ByteArray(0)
      }

      if (scancode.extended && scancode.code == 0x46) {
        // Ctrl+Break -> SIGINT (0x03)
        return byteArrayOf(0x03)
      }

      val ctrl = leftCtrlHeld || rightCtrlHeld
      val shift = leftShiftHeld || rightShiftHeld
      val alt = leftAltHeld || rightAltHeld
      val effectiveNumLock = numLockOverride ?: numLockOn

      val seq = translateKeyLocked(
        scancode = scancode,
        ctrl = ctrl,
        shift = shift,
        alt = alt,
        caps = capsLockOn,
        numLock = effectiveNumLock,
      ) ?: return ByteArray(0)
      return seq.toByteArray(StandardCharsets.UTF_8)
    }
  }

  /**
   * Applies physically held modifiers (e.g., Ctrl/Alt held on the accessory bar or virtual PC
   * keyboard) onto UTF-8 bytes committed by an Android system IME or direct paste.
   */
  fun applyModifiersToBytes(
    raw: ByteArray,
    extraHeld: SoftKeyboardHeldModifiers = SoftKeyboardHeldModifiers(),
  ): ByteArray {
    if (raw.isEmpty()) return raw
    val mod = synchronized(lock) {
      SoftKeyboardHeldModifiers(
        ctrl = leftCtrlHeld || rightCtrlHeld || extraHeld.ctrl,
        alt = leftAltHeld || rightAltHeld || extraHeld.alt,
        shift = leftShiftHeld || rightShiftHeld || extraHeld.shift,
        win = leftWinHeld || rightWinHeld || extraHeld.win,
      )
    }
    return applyHeldModifiers(raw, mod, win32InputMode = win32InputMode)
  }

  private fun updateModifierStateLocked(scancode: RdpScancode, isDown: Boolean): Boolean {
    when {
      scancode.code == 0x1D && !scancode.extended -> leftCtrlHeld = isDown
      scancode.code == 0x1D && scancode.extended -> rightCtrlHeld = isDown
      scancode.code == 0x2A && !scancode.extended -> leftShiftHeld = isDown
      scancode.code == 0x36 && !scancode.extended -> rightShiftHeld = isDown
      scancode.code == 0x38 && !scancode.extended -> leftAltHeld = isDown
      scancode.code == 0x38 && scancode.extended -> rightAltHeld = isDown
      scancode.code == 0x5B && scancode.extended -> leftWinHeld = isDown
      scancode.code == 0x5C && scancode.extended -> rightWinHeld = isDown
      else -> return false
    }
    return true
  }

  private fun translateKeyLocked(
    scancode: RdpScancode,
    ctrl: Boolean,
    shift: Boolean,
    alt: Boolean,
    caps: Boolean,
    numLock: Boolean,
  ): String? {
    val modParam = 1 + (if (shift) 1 else 0) + (if (alt) 2 else 0) + (if (ctrl) 4 else 0)
    val cs = win32ControlState(ctrl = ctrl, alt = alt, shift = shift)

    if (scancode.extended) {
      return when (scancode.code) {
        0x1C -> if (win32InputMode && cs != 0) {
          val uc = if (ctrl) 10 else 13
          "\u001B[13;28;$uc;1;$cs;1_"
        } else if (alt) "\u001B\r" else "\r" // NumEnter
        0x1F, 0x35 -> emitChar('/', ctrl = ctrl, alt = alt, shift = shift) // Num /
        0x48 -> encodeCursorKey('A', modParam) // Up
        0x50 -> encodeCursorKey('B', modParam) // Down
        0x4D -> encodeCursorKey('C', modParam) // Right
        0x4B -> encodeCursorKey('D', modParam) // Left
        0x47 -> encodeCursorKey('H', modParam) // Home
        0x4F -> encodeCursorKey('F', modParam) // End
        0x52 -> encodeTildeKey(2, modParam) // Insert
        0x53 -> encodeTildeKey(3, modParam) // Delete
        0x49 -> encodeTildeKey(5, modParam) // PageUp
        0x51 -> encodeTildeKey(6, modParam) // PageDown
        else -> null
      }
    }

    // Non-extended keys
    return when (scancode.code) {
      0x01 -> if (win32InputMode) {
        "\u001B[27;1;27;1;$cs;1_\u001B[27;1;27;0;$cs;1_"
      } else {
        "\u001B"
      } // Esc
      0x0E -> if (win32InputMode && (shift || alt)) {
        // Once ConPTY has seen any win32-input-mode sequence, raw ESC+DEL (\x1b\x7f) stalls
        // inside StateMachine::_EventEscape(DEL)->_ActionIgnore() until the next keystroke.
        val uc = if (ctrl) 127 else 8
        "\u001B[8;14;$uc;1;$cs;1_\u001B[8;14;$uc;0;$cs;1_"
      } else when {
        ctrl && alt -> "\u001B\u0008"
        ctrl -> "\u0008"
        alt -> "\u001B\u007F"
        else -> "\u007F"
      } // Backspace
      0x0F -> if (win32InputMode && ctrl) {
        "\u001B[9;15;9;1;$cs;1_\u001B[9;15;9;0;$cs;1_"
      } else when {
        shift -> "\u001B[Z"
        alt -> "\u001B\t"
        else -> "\t"
      } // Tab
      0x1C -> if (win32InputMode && cs != 0) {
        val uc = if (ctrl) 10 else 13
        "\u001B[13;28;$uc;1;$cs;1_"
      } else if (alt) "\u001B\r" else "\r" // Enter
      0x39 -> if (win32InputMode && shift) {
        val uc = if (ctrl) 0 else 32
        "\u001B[32;57;$uc;1;$cs;1_\u001B[32;57;$uc;0;$cs;1_"
      } else when {
        ctrl -> "\u0000"
        alt -> "\u001B "
        else -> " "
      } // Space

      // Function keys F1..F12
      0x3B -> encodeSs3OrModified('P', modParam)
      0x3C -> encodeSs3OrModified('Q', modParam)
      0x3D -> encodeSs3OrModified('R', modParam)
      0x3E -> encodeSs3OrModified('S', modParam)
      0x3F -> encodeTildeKey(15, modParam)
      0x40 -> encodeTildeKey(17, modParam)
      0x41 -> encodeTildeKey(18, modParam)
      0x42 -> encodeTildeKey(19, modParam)
      0x43 -> encodeTildeKey(20, modParam)
      0x44 -> encodeTildeKey(21, modParam)
      0x57 -> encodeTildeKey(23, modParam)
      0x58 -> encodeTildeKey(24, modParam)

      // Numpad cluster (non-extended)
      0x37 -> emitChar('*', ctrl = ctrl, alt = alt, shift = shift)
      0x4A -> emitChar('-', ctrl = ctrl, alt = alt, shift = shift)
      0x4E -> emitChar('+', ctrl = ctrl, alt = alt, shift = shift)
      0x59 -> emitChar('=', ctrl = ctrl, alt = alt, shift = shift)
      0x47 -> if (numLock) emitChar('7', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('H', modParam)
      0x48 -> if (numLock) emitChar('8', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('A', modParam)
      0x49 -> if (numLock) emitChar('9', ctrl = ctrl, alt = alt, shift = shift) else encodeTildeKey(5, modParam)
      0x4B -> if (numLock) emitChar('4', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('D', modParam)
      0x4C -> if (numLock) emitChar('5', ctrl = ctrl, alt = alt, shift = shift) else null
      0x4D -> if (numLock) emitChar('6', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('C', modParam)
      0x4F -> if (numLock) emitChar('1', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('F', modParam)
      0x50 -> if (numLock) emitChar('2', ctrl = ctrl, alt = alt, shift = shift) else encodeCursorKey('B', modParam)
      0x51 -> if (numLock) emitChar('3', ctrl = ctrl, alt = alt, shift = shift) else encodeTildeKey(6, modParam)
      0x52 -> if (numLock) emitChar('0', ctrl = ctrl, alt = alt, shift = shift) else encodeTildeKey(2, modParam)
      0x53 -> if (numLock) emitChar('.', ctrl = ctrl, alt = alt, shift = shift) else encodeTildeKey(3, modParam)

      // Letters A..Z
      in LETTER_SCANCODES -> {
        val base = LETTER_SCANCODES.getValue(scancode.code)
        if (win32InputMode && ctrl && shift && !alt) {
          val vk = base.uppercaseChar().code
          val uc = vk - 'A'.code + 1
          return "\u001B[$vk;0;$uc;1;$cs;1_\u001B[$vk;0;$uc;0;$cs;1_"
        }
        val upper = shift xor caps
        val ch = if (upper) base.uppercaseChar() else base
        emitChar(ch, ctrl = ctrl, alt = alt, shift = shift)
      }

      // Digits and punctuation
      in SYMBOL_SCANCODES -> {
        val (unshifted, shifted) = SYMBOL_SCANCODES.getValue(scancode.code)
        val ch = if (shift) shifted else unshifted
        emitChar(ch, ctrl = ctrl, alt = alt, shift = shift)
      }

      else -> null
    }
  }

  private fun encodeCursorKey(finalChar: Char, modParam: Int): String {
    if (modParam <= 1) {
      val prefix = if (applicationCursorKeys) "\u001BO" else "\u001B["
      return "$prefix$finalChar"
    }
    return "\u001B[1;$modParam$finalChar"
  }

  private fun encodeSs3OrModified(finalChar: Char, modParam: Int): String {
    return if (modParam <= 1) {
      "\u001BO$finalChar"
    } else {
      "\u001B[1;$modParam$finalChar"
    }
  }

  private fun encodeTildeKey(code: Int, modParam: Int): String {
    return if (modParam <= 1) {
      "\u001B[$code~"
    } else {
      "\u001B[$code;$modParam~"
    }
  }

  private fun emitChar(ch: Char, ctrl: Boolean, alt: Boolean, shift: Boolean = false): String {
    if (win32InputMode) {
      if (ctrl && !alt && !shift && ch == '[') {
        return "\u001B[27;1;27;1;0;1_\u001B[27;1;27;0;0;1_"
      }
      if (alt && !ctrl) {
        encodeWin32AltIntroducer(ch, shift)?.let { return it }
      }
    }
    val resolved: Char = if (ctrl) {
      ctrlCharFor(ch) ?: ch
    } else {
      ch
    }
    return if (alt) "\u001B$resolved" else resolved.toString()
  }

  companion object {
    internal fun win32ControlState(ctrl: Boolean, alt: Boolean, shift: Boolean): Int {
      var cs = 0
      if (alt) cs = cs or 0x0002
      if (ctrl) cs = cs or 0x0008
      if (shift) cs = cs or 0x0010
      return cs
    }

    internal fun encodeWin32AltIntroducer(ch: Char, shift: Boolean): String? {
      val vk: Int
      val sc: Int
      val impliedShift: Boolean
      when (ch) {
        '[' -> { vk = 0xDB; sc = 26; impliedShift = false }
        ']' -> { vk = 0xDD; sc = 27; impliedShift = false }
        'O' -> { vk = 'O'.code; sc = 24; impliedShift = true }
        'P' -> { vk = 'P'.code; sc = 25; impliedShift = true }
        'X' -> { vk = 'X'.code; sc = 45; impliedShift = true }
        '^' -> { vk = '6'.code; sc = 7; impliedShift = true }
        '_' -> { vk = 0xBD; sc = 12; impliedShift = true }
        else -> return null
      }
      val cs = win32ControlState(ctrl = false, alt = true, shift = shift || impliedShift)
      return "\u001B[$vk;$sc;${ch.code};1;$cs;1_\u001B[$vk;$sc;${ch.code};0;$cs;1_"
    }

    fun ctrlCharFor(ch: Char): Char? = when (ch) {
      in 'a'..'z' -> (ch.code - 'a'.code + 1).toChar()
      in 'A'..'Z' -> (ch.code - 'A'.code + 1).toChar()
      ' ', '@', '2' -> '\u0000'
      '[' -> '\u001B'
      '\\' -> '\u001C'
      ']' -> '\u001D'
      '^', '6' -> '\u001E'
      '_', '-' -> '\u001F'
      '?' -> '\u007F'
      else -> null
    }

    fun applyHeldModifiers(
      raw: ByteArray,
      held: SoftKeyboardHeldModifiers,
      win32InputMode: Boolean = false,
    ): ByteArray {
      if (raw.isEmpty()) return raw
      val isSingleDel = raw.size == 1 && (raw[0].toInt() and 0xFF) == 0x7F
      if (!held.ctrl && !held.alt && !(isSingleDel && held.shift && win32InputMode)) return raw
      if (raw.size == 1) {
        val byteVal = raw[0].toInt() and 0xFF
        if (byteVal == 0x7F) {
          if (win32InputMode && (held.shift || held.alt)) {
            val uc = if (held.ctrl) 127 else 8
            val cs = win32ControlState(ctrl = held.ctrl, alt = held.alt, shift = held.shift)
            return "\u001B[8;14;$uc;1;$cs;1_\u001B[8;14;$uc;0;$cs;1_".toByteArray(StandardCharsets.UTF_8)
          }
          return when {
            held.ctrl && held.alt -> byteArrayOf(0x1B, 0x08)
            held.ctrl -> byteArrayOf(0x08)
            held.alt -> byteArrayOf(0x1B, 0x7F)
            else -> raw
          }
        }
        val ch = byteVal.toChar()
        if (win32InputMode && held.alt && !held.ctrl) {
          encodeWin32AltIntroducer(ch, held.shift)?.let {
            return it.toByteArray(StandardCharsets.UTF_8)
          }
        }
        var outByte = byteVal
        if (held.ctrl) {
          val ctrlCh = ctrlCharFor(ch)
          if (ctrlCh != null) {
            outByte = ctrlCh.code
          }
        }
        if (win32InputMode && held.ctrl && !held.alt && !held.shift && outByte == 0x1B) {
          return "\u001B[27;1;27;1;0;1_\u001B[27;1;27;0;0;1_".toByteArray(StandardCharsets.UTF_8)
        }
        return if (held.alt) {
          byteArrayOf(0x1B, outByte.toByte())
        } else {
          byteArrayOf(outByte.toByte())
        }
      }
      return if (held.alt && raw[0] != 0x1B.toByte()) {
        byteArrayOf(0x1B) + raw
      } else {
        raw
      }
    }

    private val LETTER_SCANCODES: Map<Int, Char> = mapOf(
      0x10 to 'q', 0x11 to 'w', 0x12 to 'e', 0x13 to 'r', 0x14 to 't',
      0x15 to 'y', 0x16 to 'u', 0x17 to 'i', 0x18 to 'o', 0x19 to 'p',
      0x1E to 'a', 0x1F to 's', 0x20 to 'd', 0x21 to 'f', 0x22 to 'g',
      0x23 to 'h', 0x24 to 'j', 0x25 to 'k', 0x26 to 'l',
      0x2C to 'z', 0x2D to 'x', 0x2E to 'c', 0x2F to 'v', 0x30 to 'b',
      0x31 to 'n', 0x32 to 'm',
    )

    private val SYMBOL_SCANCODES: Map<Int, Pair<Char, Char>> = mapOf(
      0x02 to ('1' to '!'),
      0x03 to ('2' to '@'),
      0x04 to ('3' to '#'),
      0x05 to ('4' to '$'),
      0x06 to ('5' to '%'),
      0x07 to ('6' to '^'),
      0x08 to ('7' to '&'),
      0x09 to ('8' to '*'),
      0x0A to ('9' to '('),
      0x0B to ('0' to ')'),
      0x0C to ('-' to '_'),
      0x0D to ('=' to '+'),
      0x1A to ('[' to '{'),
      0x1B to (']' to '}'),
      0x27 to (';' to ':'),
      0x28 to ('\'' to '"'),
      0x29 to ('`' to '~'),
      0x2B to ('\\' to '|'),
      0x33 to (',' to '<'),
      0x34 to ('.' to '>'),
      0x35 to ('/' to '?'),
    )
  }
}

/**
 * Encodes terminal pointer coordinates & buttons into xterm SGR (`ESC [ < ...`) or X10 (`ESC [ M ...`)
 * byte sequences when the remote terminal application enables mouse tracking.
 */
object TerminalMouseEncoder {
  fun encodeButton(
    button: RdpMouseButton,
    isDown: Boolean,
    col1Based: Int,
    row1Based: Int,
    sgrEncoding: Boolean,
  ): ByteArray {
    val btnCode = when (button) {
      RdpMouseButton.LEFT -> 0
      RdpMouseButton.MIDDLE -> 1
      RdpMouseButton.RIGHT -> 2
      else -> return ByteArray(0)
    }
    val col = col1Based.coerceAtLeast(1)
    val row = row1Based.coerceAtLeast(1)
    if (sgrEncoding) {
      val suffix = if (isDown) 'M' else 'm'
      return "\u001B[<$btnCode;$col;${row}$suffix".toByteArray(StandardCharsets.UTF_8)
    }
    val cb = (if (isDown) btnCode else 3) + 32
    val cx = col.coerceIn(1, 223) + 32
    val cy = row.coerceIn(1, 223) + 32
    return byteArrayOf(0x1B, '['.code.toByte(), 'M'.code.toByte(), cb.toByte(), cx.toByte(), cy.toByte())
  }

  fun encodeMotion(
    heldButton: RdpMouseButton?,
    col1Based: Int,
    row1Based: Int,
    sgrEncoding: Boolean,
  ): ByteArray {
    val baseBtn = when (heldButton) {
      RdpMouseButton.LEFT -> 0
      RdpMouseButton.MIDDLE -> 1
      RdpMouseButton.RIGHT -> 2
      null -> 3
      else -> 3
    }
    val motionCode = baseBtn + 32
    val col = col1Based.coerceAtLeast(1)
    val row = row1Based.coerceAtLeast(1)
    if (sgrEncoding) {
      return "\u001B[<$motionCode;$col;${row}M".toByteArray(StandardCharsets.UTF_8)
    }
    val cx = col.coerceIn(1, 223) + 32
    val cy = row.coerceIn(1, 223) + 32
    return byteArrayOf(0x1B, '['.code.toByte(), 'M'.code.toByte(), motionCode.toByte(), cx.toByte(), cy.toByte())
  }

  fun encodeWheel(
    scrollUp: Boolean,
    col1Based: Int,
    row1Based: Int,
    sgrEncoding: Boolean,
  ): ByteArray {
    val wheelCode = if (scrollUp) 64 else 65
    val col = col1Based.coerceAtLeast(1)
    val row = row1Based.coerceAtLeast(1)
    if (sgrEncoding) {
      return "\u001B[<$wheelCode;$col;${row}M".toByteArray(StandardCharsets.UTF_8)
    }
    val cx = col.coerceIn(1, 223) + 32
    val cy = row.coerceIn(1, 223) + 32
    return byteArrayOf(0x1B, '['.code.toByte(), 'M'.code.toByte(), (wheelCode + 32).toByte(), cx.toByte(), cy.toByte())
  }
}
