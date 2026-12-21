package com.ldq.rdp.input.rime

import com.ldq.rdp.input.RdpScancode

/**
 * Pure-Kotlin translator mapping Windows-compatible PC Set-1 scancodes (emitted by
 * [com.ldq.rdp.input.RdpInputSessionBridge]) into X11 keysyms and Rime modifier masks.
 */
object RimeKeysym {
  const val SHIFT_MASK = 1 shl 0
  const val LOCK_MASK = 1 shl 1
  const val CONTROL_MASK = 1 shl 2
  const val ALT_MASK = 1 shl 3
  const val RELEASE_MASK = 1 shl 30

  const val BACKSPACE = 0xFF08
  const val TAB = 0xFF09
  const val RETURN = 0xFF0D
  const val ESCAPE = 0xFF1B
  const val HOME = 0xFF50
  const val LEFT = 0xFF51
  const val UP = 0xFF52
  const val RIGHT = 0xFF53
  const val DOWN = 0xFF54
  const val PAGE_UP = 0xFF55
  const val PAGE_DOWN = 0xFF56
  const val END = 0xFF57
  const val DELETE = 0xFFFF

  const val KP_ENTER = 0xFF8D
  const val KP_MULTIPLY = 0xFFAA
  const val KP_ADD = 0xFFAB
  const val KP_SUBTRACT = 0xFFAD
  const val KP_DECIMAL = 0xFFAE
  const val KP_DIVIDE = 0xFFAF
  const val KP_0 = 0xFFB0

  const val SPACE = 0x0020

  fun buildMask(shift: Boolean = false, caps: Boolean = false, ctrl: Boolean = false, alt: Boolean = false, release: Boolean = false): Int {
    var mask = 0
    if (shift) mask = mask or SHIFT_MASK
    if (caps) mask = mask or LOCK_MASK
    if (ctrl) mask = mask or CONTROL_MASK
    if (alt) mask = mask or ALT_MASK
    if (release) mask = mask or RELEASE_MASK
    return mask
  }

  /**
   * Maps a Set-1 scancode + Shift/CapsLock/NumLock state to an X11 keysym, or 0 if unmapped.
   */
  fun scancodeToKeysym(
    sc: RdpScancode,
    shift: Boolean,
    capsLock: Boolean = false,
    numLock: Boolean = true,
  ): Int {
    if (sc.extended) {
      return when (sc.code) {
        0x1C -> KP_ENTER
        0x35 -> KP_DIVIDE
        0x47 -> HOME
        0x48 -> UP
        0x49 -> PAGE_UP
        0x4B -> LEFT
        0x4D -> RIGHT
        0x4F -> END
        0x50 -> DOWN
        0x51 -> PAGE_DOWN
        0x53 -> DELETE
        else -> 0
      }
    }

    val letterUpper = shift xor capsLock
    return when (sc.code) {
      // Letters
      0x1E -> if (letterUpper) 'A'.code else 'a'.code
      0x30 -> if (letterUpper) 'B'.code else 'b'.code
      0x2E -> if (letterUpper) 'C'.code else 'c'.code
      0x20 -> if (letterUpper) 'D'.code else 'd'.code
      0x12 -> if (letterUpper) 'E'.code else 'e'.code
      0x21 -> if (letterUpper) 'F'.code else 'f'.code
      0x22 -> if (letterUpper) 'G'.code else 'g'.code
      0x23 -> if (letterUpper) 'H'.code else 'h'.code
      0x17 -> if (letterUpper) 'I'.code else 'i'.code
      0x24 -> if (letterUpper) 'J'.code else 'j'.code
      0x25 -> if (letterUpper) 'K'.code else 'k'.code
      0x26 -> if (letterUpper) 'L'.code else 'l'.code
      0x32 -> if (letterUpper) 'M'.code else 'm'.code
      0x31 -> if (letterUpper) 'N'.code else 'n'.code
      0x18 -> if (letterUpper) 'O'.code else 'o'.code
      0x19 -> if (letterUpper) 'P'.code else 'p'.code
      0x10 -> if (letterUpper) 'Q'.code else 'q'.code
      0x13 -> if (letterUpper) 'R'.code else 'r'.code
      0x1F -> if (letterUpper) 'S'.code else 's'.code
      0x14 -> if (letterUpper) 'T'.code else 't'.code
      0x16 -> if (letterUpper) 'U'.code else 'u'.code
      0x2F -> if (letterUpper) 'V'.code else 'v'.code
      0x11 -> if (letterUpper) 'W'.code else 'w'.code
      0x2D -> if (letterUpper) 'X'.code else 'x'.code
      0x15 -> if (letterUpper) 'Y'.code else 'y'.code
      0x2C -> if (letterUpper) 'Z'.code else 'z'.code

      // Digits & shifted symbols
      0x02 -> if (shift) '!'.code else '1'.code
      0x03 -> if (shift) '@'.code else '2'.code
      0x04 -> if (shift) '#'.code else '3'.code
      0x05 -> if (shift) '$'.code else '4'.code
      0x06 -> if (shift) '%'.code else '5'.code
      0x07 -> if (shift) '^'.code else '6'.code
      0x08 -> if (shift) '&'.code else '7'.code
      0x09 -> if (shift) '*'.code else '8'.code
      0x0A -> if (shift) '('.code else '9'.code
      0x0B -> if (shift) ')'.code else '0'.code

      // Punctuation
      0x29 -> if (shift) '~'.code else '`'.code
      0x0C -> if (shift) '_'.code else '-'.code
      0x0D -> if (shift) '+'.code else '='.code
      0x1A -> if (shift) '{'.code else '['.code
      0x1B -> if (shift) '}'.code else ']'.code
      0x2B -> if (shift) '|'.code else '\\'.code
      0x27 -> if (shift) ':'.code else ';'.code
      0x28 -> if (shift) '"'.code else '\''.code
      0x33 -> if (shift) '<'.code else ','.code
      0x34 -> if (shift) '>'.code else '.'.code
      0x35 -> if (shift) '?'.code else '/'.code

      // Controls
      0x01 -> ESCAPE
      0x0E -> BACKSPACE
      0x0F -> TAB
      0x1C -> RETURN
      0x39 -> SPACE

      // Numpad
      0x37 -> KP_MULTIPLY
      0x4A -> KP_SUBTRACT
      0x4E -> KP_ADD
      0x47 -> if (numLock) KP_0 + 7 else HOME
      0x48 -> if (numLock) KP_0 + 8 else UP
      0x49 -> if (numLock) KP_0 + 9 else PAGE_UP
      0x4B -> if (numLock) KP_0 + 4 else LEFT
      0x4C -> if (numLock) KP_0 + 5 else 0
      0x4D -> if (numLock) KP_0 + 6 else RIGHT
      0x4F -> if (numLock) KP_0 + 1 else END
      0x50 -> if (numLock) KP_0 + 2 else DOWN
      0x51 -> if (numLock) KP_0 + 3 else PAGE_DOWN
      0x52 -> if (numLock) KP_0 else 0
      0x53 -> if (numLock) KP_DECIMAL else DELETE
      else -> 0
    }
  }

  fun isLetterScancode(sc: RdpScancode): Boolean {
    if (sc.extended) return false
    return when (sc.code) {
      0x1E, 0x30, 0x2E, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32,
      0x31, 0x18, 0x19, 0x10, 0x13, 0x1F, 0x14, 0x16, 0x2F, 0x11, 0x2D, 0x15, 0x2C -> true
      else -> false
    }
  }

  fun isPunctuationScancode(sc: RdpScancode): Boolean {
    if (sc.extended) return false
    return when (sc.code) {
      0x29, 0x0C, 0x0D, 0x1A, 0x1B, 0x2B, 0x27, 0x28, 0x33, 0x34, 0x35 -> true
      else -> false
    }
  }

  fun isShiftedDigitPunctuation(sc: RdpScancode, shift: Boolean): Boolean {
    if (sc.extended || !shift) return false
    return sc.code in 0x02..0x0B
  }

  fun isShiftScancode(sc: RdpScancode): Boolean =
    !sc.extended && (sc.code == 0x2A || sc.code == 0x36)

  fun isCtrlScancode(sc: RdpScancode): Boolean = sc.code == 0x1D

  fun isAltScancode(sc: RdpScancode): Boolean = sc.code == 0x38

  fun isMetaScancode(sc: RdpScancode): Boolean =
    sc.extended && (sc.code == 0x5B || sc.code == 0x5C)

  fun isCapsLockScancode(sc: RdpScancode): Boolean = !sc.extended && sc.code == 0x3A
}
