package com.ldq.rdp.input

import android.view.KeyEvent

/**
 * Maps Android physical [KeyEvent] keycodes to both Windows PS/2 Set-1 scancodes and Windows
 * Virtual Key codes (with FreeRDP's [VK_EXT_KEY] flag for extended keys).
 * Hardware device keys (volume, power, media) are intentionally omitted so the OS retains them.
 */
data class RdpScancode(
  val code: Int,
  val extended: Boolean = false,
  val vkCode: Int,
  val label: String,
)

object WindowsScancodeMap {
  const val VK_EXT_KEY = 0x0100

  const val VK_CANCEL = 0x03
  const val VK_PAUSE = 0x13
  const val VK_LWIN = 0x5B
  const val VK_RWIN = 0x5C
  const val VK_LSHIFT = 0xA0
  const val VK_RSHIFT = 0xA1
  const val VK_LCONTROL = 0xA2
  const val VK_RCONTROL = 0xA3
  const val VK_LMENU = 0xA4
  const val VK_RMENU = 0xA5
  const val VK_DELETE = 0x2E
  const val VK_TAB = 0x09
  const val VK_ESCAPE = 0x1B

  val CTRL_BREAK_SCANCODE = RdpScancode(
    code = 0x46,
    extended = true,
    vkCode = VK_CANCEL or VK_EXT_KEY,
    label = "Break",
  )

  val PAUSE_SCANCODE = RdpScancode(
    code = 0x45,
    extended = false,
    vkCode = VK_PAUSE,
    label = "Pause",
  )

  private val mapping: Map<Int, RdpScancode> = mapOf(
    KeyEvent.KEYCODE_ESCAPE to RdpScancode(0x01, vkCode = VK_ESCAPE, label = "Esc"),
    KeyEvent.KEYCODE_1 to RdpScancode(0x02, vkCode = 0x31, label = "1"),
    KeyEvent.KEYCODE_2 to RdpScancode(0x03, vkCode = 0x32, label = "2"),
    KeyEvent.KEYCODE_3 to RdpScancode(0x04, vkCode = 0x33, label = "3"),
    KeyEvent.KEYCODE_4 to RdpScancode(0x05, vkCode = 0x34, label = "4"),
    KeyEvent.KEYCODE_5 to RdpScancode(0x06, vkCode = 0x35, label = "5"),
    KeyEvent.KEYCODE_6 to RdpScancode(0x07, vkCode = 0x36, label = "6"),
    KeyEvent.KEYCODE_7 to RdpScancode(0x08, vkCode = 0x37, label = "7"),
    KeyEvent.KEYCODE_8 to RdpScancode(0x09, vkCode = 0x38, label = "8"),
    KeyEvent.KEYCODE_9 to RdpScancode(0x0A, vkCode = 0x39, label = "9"),
    KeyEvent.KEYCODE_0 to RdpScancode(0x0B, vkCode = 0x30, label = "0"),
    KeyEvent.KEYCODE_MINUS to RdpScancode(0x0C, vkCode = 0xBD, label = "-"),
    KeyEvent.KEYCODE_EQUALS to RdpScancode(0x0D, vkCode = 0xBB, label = "="),
    KeyEvent.KEYCODE_DEL to RdpScancode(0x0E, vkCode = 0x08, label = "Backspace"),
    KeyEvent.KEYCODE_TAB to RdpScancode(0x0F, vkCode = VK_TAB, label = "Tab"),
    KeyEvent.KEYCODE_Q to RdpScancode(0x10, vkCode = 0x51, label = "Q"),
    KeyEvent.KEYCODE_W to RdpScancode(0x11, vkCode = 0x57, label = "W"),
    KeyEvent.KEYCODE_E to RdpScancode(0x12, vkCode = 0x45, label = "E"),
    KeyEvent.KEYCODE_R to RdpScancode(0x13, vkCode = 0x52, label = "R"),
    KeyEvent.KEYCODE_T to RdpScancode(0x14, vkCode = 0x54, label = "T"),
    KeyEvent.KEYCODE_Y to RdpScancode(0x15, vkCode = 0x59, label = "Y"),
    KeyEvent.KEYCODE_U to RdpScancode(0x16, vkCode = 0x55, label = "U"),
    KeyEvent.KEYCODE_I to RdpScancode(0x17, vkCode = 0x49, label = "I"),
    KeyEvent.KEYCODE_O to RdpScancode(0x18, vkCode = 0x4F, label = "O"),
    KeyEvent.KEYCODE_P to RdpScancode(0x19, vkCode = 0x50, label = "P"),
    KeyEvent.KEYCODE_LEFT_BRACKET to RdpScancode(0x1A, vkCode = 0xDB, label = "["),
    KeyEvent.KEYCODE_RIGHT_BRACKET to RdpScancode(0x1B, vkCode = 0xDD, label = "]"),
    KeyEvent.KEYCODE_ENTER to RdpScancode(0x1C, vkCode = 0x0D, label = "Enter"),
    KeyEvent.KEYCODE_CTRL_LEFT to RdpScancode(0x1D, vkCode = VK_LCONTROL, label = "LCtrl"),
    KeyEvent.KEYCODE_A to RdpScancode(0x1E, vkCode = 0x41, label = "A"),
    KeyEvent.KEYCODE_S to RdpScancode(0x1F, vkCode = 0x53, label = "S"),
    KeyEvent.KEYCODE_D to RdpScancode(0x20, vkCode = 0x44, label = "D"),
    KeyEvent.KEYCODE_F to RdpScancode(0x21, vkCode = 0x46, label = "F"),
    KeyEvent.KEYCODE_G to RdpScancode(0x22, vkCode = 0x47, label = "G"),
    KeyEvent.KEYCODE_H to RdpScancode(0x23, vkCode = 0x48, label = "H"),
    KeyEvent.KEYCODE_J to RdpScancode(0x24, vkCode = 0x4A, label = "J"),
    KeyEvent.KEYCODE_K to RdpScancode(0x25, vkCode = 0x4B, label = "K"),
    KeyEvent.KEYCODE_L to RdpScancode(0x26, vkCode = 0x4C, label = "L"),
    KeyEvent.KEYCODE_SEMICOLON to RdpScancode(0x27, vkCode = 0xBA, label = ";"),
    KeyEvent.KEYCODE_APOSTROPHE to RdpScancode(0x28, vkCode = 0xDE, label = "'"),
    KeyEvent.KEYCODE_GRAVE to RdpScancode(0x29, vkCode = 0xC0, label = "`"),
    KeyEvent.KEYCODE_SHIFT_LEFT to RdpScancode(0x2A, vkCode = VK_LSHIFT, label = "LShift"),
    KeyEvent.KEYCODE_BACKSLASH to RdpScancode(0x2B, vkCode = 0xDC, label = "\\"),
    KeyEvent.KEYCODE_Z to RdpScancode(0x2C, vkCode = 0x5A, label = "Z"),
    KeyEvent.KEYCODE_X to RdpScancode(0x2D, vkCode = 0x58, label = "X"),
    KeyEvent.KEYCODE_C to RdpScancode(0x2E, vkCode = 0x43, label = "C"),
    KeyEvent.KEYCODE_V to RdpScancode(0x2F, vkCode = 0x56, label = "V"),
    KeyEvent.KEYCODE_B to RdpScancode(0x30, vkCode = 0x42, label = "B"),
    KeyEvent.KEYCODE_N to RdpScancode(0x31, vkCode = 0x4E, label = "N"),
    KeyEvent.KEYCODE_M to RdpScancode(0x32, vkCode = 0x4D, label = "M"),
    KeyEvent.KEYCODE_COMMA to RdpScancode(0x33, vkCode = 0xBC, label = ","),
    KeyEvent.KEYCODE_PERIOD to RdpScancode(0x34, vkCode = 0xBE, label = "."),
    KeyEvent.KEYCODE_SLASH to RdpScancode(0x35, vkCode = 0xBF, label = "/"),
    KeyEvent.KEYCODE_SHIFT_RIGHT to RdpScancode(0x36, vkCode = VK_RSHIFT, label = "RShift"),
    KeyEvent.KEYCODE_NUMPAD_MULTIPLY to RdpScancode(0x37, vkCode = 0x6A, label = "Num*"),
    KeyEvent.KEYCODE_ALT_LEFT to RdpScancode(0x38, vkCode = VK_LMENU, label = "LAlt"),
    KeyEvent.KEYCODE_SPACE to RdpScancode(0x39, vkCode = 0x20, label = "Space"),
    KeyEvent.KEYCODE_CAPS_LOCK to RdpScancode(0x3A, vkCode = 0x14, label = "CapsLock"),
    KeyEvent.KEYCODE_F1 to RdpScancode(0x3B, vkCode = 0x70, label = "F1"),
    KeyEvent.KEYCODE_F2 to RdpScancode(0x3C, vkCode = 0x71, label = "F2"),
    KeyEvent.KEYCODE_F3 to RdpScancode(0x3D, vkCode = 0x72, label = "F3"),
    KeyEvent.KEYCODE_F4 to RdpScancode(0x3E, vkCode = 0x73, label = "F4"),
    KeyEvent.KEYCODE_F5 to RdpScancode(0x3F, vkCode = 0x74, label = "F5"),
    KeyEvent.KEYCODE_F6 to RdpScancode(0x40, vkCode = 0x75, label = "F6"),
    KeyEvent.KEYCODE_F7 to RdpScancode(0x41, vkCode = 0x76, label = "F7"),
    KeyEvent.KEYCODE_F8 to RdpScancode(0x42, vkCode = 0x77, label = "F8"),
    KeyEvent.KEYCODE_F9 to RdpScancode(0x43, vkCode = 0x78, label = "F9"),
    KeyEvent.KEYCODE_F10 to RdpScancode(0x44, vkCode = 0x79, label = "F10"),
    KeyEvent.KEYCODE_NUM_LOCK to RdpScancode(0x45, vkCode = 0x90, label = "NumLock"),
    KeyEvent.KEYCODE_SCROLL_LOCK to RdpScancode(0x46, vkCode = 0x91, label = "ScrollLock"),
    KeyEvent.KEYCODE_NUMPAD_7 to RdpScancode(0x47, vkCode = 0x67, label = "Num7"),
    KeyEvent.KEYCODE_NUMPAD_8 to RdpScancode(0x48, vkCode = 0x68, label = "Num8"),
    KeyEvent.KEYCODE_NUMPAD_9 to RdpScancode(0x49, vkCode = 0x69, label = "Num9"),
    KeyEvent.KEYCODE_NUMPAD_SUBTRACT to RdpScancode(0x4A, vkCode = 0x6D, label = "Num-"),
    KeyEvent.KEYCODE_NUMPAD_4 to RdpScancode(0x4B, vkCode = 0x64, label = "Num4"),
    KeyEvent.KEYCODE_NUMPAD_5 to RdpScancode(0x4C, vkCode = 0x65, label = "Num5"),
    KeyEvent.KEYCODE_NUMPAD_6 to RdpScancode(0x4D, vkCode = 0x66, label = "Num6"),
    KeyEvent.KEYCODE_NUMPAD_ADD to RdpScancode(0x4E, vkCode = 0x6B, label = "Num+"),
    KeyEvent.KEYCODE_NUMPAD_1 to RdpScancode(0x4F, vkCode = 0x61, label = "Num1"),
    KeyEvent.KEYCODE_NUMPAD_2 to RdpScancode(0x50, vkCode = 0x62, label = "Num2"),
    KeyEvent.KEYCODE_NUMPAD_3 to RdpScancode(0x51, vkCode = 0x63, label = "Num3"),
    KeyEvent.KEYCODE_NUMPAD_0 to RdpScancode(0x52, vkCode = 0x60, label = "Num0"),
    KeyEvent.KEYCODE_NUMPAD_DOT to RdpScancode(0x53, vkCode = 0x6E, label = "Num."),
    KeyEvent.KEYCODE_F11 to RdpScancode(0x57, vkCode = 0x7A, label = "F11"),
    KeyEvent.KEYCODE_F12 to RdpScancode(0x58, vkCode = 0x7B, label = "F12"),
    KeyEvent.KEYCODE_NUMPAD_EQUALS to RdpScancode(0x59, vkCode = 0x92, label = "Num="),

    // Extended keys (0xE0 scancode prefix / VK_EXT_KEY for FreeRDP GetVirtualScanCodeFromVirtualKeyCode)
    KeyEvent.KEYCODE_NUMPAD_ENTER to RdpScancode(0x1C, extended = true, vkCode = 0x0D or VK_EXT_KEY, label = "NumEnter"),
    KeyEvent.KEYCODE_CTRL_RIGHT to RdpScancode(0x1D, extended = true, vkCode = VK_RCONTROL or VK_EXT_KEY, label = "RCtrl"),
    KeyEvent.KEYCODE_NUMPAD_DIVIDE to RdpScancode(0x35, extended = true, vkCode = 0x6F or VK_EXT_KEY, label = "Num/"),
    KeyEvent.KEYCODE_SYSRQ to RdpScancode(0x37, extended = true, vkCode = 0x2C or VK_EXT_KEY, label = "PrtSc"),
    KeyEvent.KEYCODE_ALT_RIGHT to RdpScancode(0x38, extended = true, vkCode = VK_RMENU or VK_EXT_KEY, label = "RAlt"),
    KeyEvent.KEYCODE_MOVE_HOME to RdpScancode(0x47, extended = true, vkCode = 0x24 or VK_EXT_KEY, label = "Home"),
    KeyEvent.KEYCODE_DPAD_UP to RdpScancode(0x48, extended = true, vkCode = 0x26 or VK_EXT_KEY, label = "Up"),
    KeyEvent.KEYCODE_PAGE_UP to RdpScancode(0x49, extended = true, vkCode = 0x21 or VK_EXT_KEY, label = "PgUp"),
    KeyEvent.KEYCODE_DPAD_LEFT to RdpScancode(0x4B, extended = true, vkCode = 0x25 or VK_EXT_KEY, label = "Left"),
    KeyEvent.KEYCODE_DPAD_RIGHT to RdpScancode(0x4D, extended = true, vkCode = 0x27 or VK_EXT_KEY, label = "Right"),
    KeyEvent.KEYCODE_MOVE_END to RdpScancode(0x4F, extended = true, vkCode = 0x23 or VK_EXT_KEY, label = "End"),
    KeyEvent.KEYCODE_DPAD_DOWN to RdpScancode(0x50, extended = true, vkCode = 0x28 or VK_EXT_KEY, label = "Down"),
    KeyEvent.KEYCODE_PAGE_DOWN to RdpScancode(0x51, extended = true, vkCode = 0x22 or VK_EXT_KEY, label = "PgDn"),
    KeyEvent.KEYCODE_INSERT to RdpScancode(0x52, extended = true, vkCode = 0x2D or VK_EXT_KEY, label = "Insert"),
    KeyEvent.KEYCODE_FORWARD_DEL to RdpScancode(0x53, extended = true, vkCode = VK_DELETE or VK_EXT_KEY, label = "Delete"),
    KeyEvent.KEYCODE_META_LEFT to RdpScancode(0x5B, extended = true, vkCode = VK_LWIN or VK_EXT_KEY, label = "LWin"),
    KeyEvent.KEYCODE_META_RIGHT to RdpScancode(0x5C, extended = true, vkCode = VK_RWIN or VK_EXT_KEY, label = "RWin"),
    KeyEvent.KEYCODE_MENU to RdpScancode(0x5D, extended = true, vkCode = 0x5D or VK_EXT_KEY, label = "Apps"),
  )

  private val modifierScancodes: Set<Int> = setOf(
    0x1D, // Ctrl
    0x2A, // LShift
    0x36, // RShift
    0x38, // Alt
    0x5B, // LWin
    0x5C, // RWin
  )

  fun fromAndroidKeyCode(keyCode: Int): RdpScancode? = mapping[keyCode]

  fun fromAndroidKeyEvent(keyCode: Int, isCtrlPressed: Boolean): RdpScancode? {
    if (keyCode == KeyEvent.KEYCODE_BREAK && isCtrlPressed) {
      return CTRL_BREAK_SCANCODE
    }
    return mapping[keyCode]
  }

  fun isModifier(scancode: RdpScancode): Boolean = scancode.code in modifierScancodes

  private val numpadDigitOrDecimalScancodes: Set<Int> = setOf(
    0x47, 0x48, 0x49, // Num 7, 8, 9
    0x4B, 0x4C, 0x4D, // Num 4, 5, 6
    0x4F, 0x50, 0x51, // Num 1, 2, 3
    0x52, 0x53,       // Num 0, .
  )

  fun isNumpadDigitOrDecimal(scancode: RdpScancode): Boolean =
    !scancode.extended && scancode.code in numpadDigitOrDecimalScancodes

  fun isLockKey(scancode: RdpScancode): Boolean =
    !scancode.extended && (
      scancode.code == 0x3A ||
        (scancode.code == 0x45 && scancode.vkCode != VK_PAUSE) ||
        scancode.code == 0x46
      )

  data class CharKeyStroke(
    val scancode: RdpScancode,
    val needShift: Boolean = false,
  )

  private val shiftedSymbolToKeyCode: Map<Char, Int> = mapOf(
    '!' to KeyEvent.KEYCODE_1,
    '@' to KeyEvent.KEYCODE_2,
    '#' to KeyEvent.KEYCODE_3,
    '$' to KeyEvent.KEYCODE_4,
    '%' to KeyEvent.KEYCODE_5,
    '^' to KeyEvent.KEYCODE_6,
    '&' to KeyEvent.KEYCODE_7,
    '*' to KeyEvent.KEYCODE_8,
    '(' to KeyEvent.KEYCODE_9,
    ')' to KeyEvent.KEYCODE_0,
    '_' to KeyEvent.KEYCODE_MINUS,
    '+' to KeyEvent.KEYCODE_EQUALS,
    '{' to KeyEvent.KEYCODE_LEFT_BRACKET,
    '}' to KeyEvent.KEYCODE_RIGHT_BRACKET,
    '|' to KeyEvent.KEYCODE_BACKSLASH,
    ':' to KeyEvent.KEYCODE_SEMICOLON,
    '"' to KeyEvent.KEYCODE_APOSTROPHE,
    '~' to KeyEvent.KEYCODE_GRAVE,
    '<' to KeyEvent.KEYCODE_COMMA,
    '>' to KeyEvent.KEYCODE_PERIOD,
    '?' to KeyEvent.KEYCODE_SLASH,
  )

  private val plainSymbolToKeyCode: Map<Char, Int> = mapOf(
    ' ' to KeyEvent.KEYCODE_SPACE,
    '\n' to KeyEvent.KEYCODE_ENTER,
    '\t' to KeyEvent.KEYCODE_TAB,
    '\b' to KeyEvent.KEYCODE_DEL,
    '-' to KeyEvent.KEYCODE_MINUS,
    '=' to KeyEvent.KEYCODE_EQUALS,
    '[' to KeyEvent.KEYCODE_LEFT_BRACKET,
    ']' to KeyEvent.KEYCODE_RIGHT_BRACKET,
    '\\' to KeyEvent.KEYCODE_BACKSLASH,
    ';' to KeyEvent.KEYCODE_SEMICOLON,
    '\'' to KeyEvent.KEYCODE_APOSTROPHE,
    '`' to KeyEvent.KEYCODE_GRAVE,
    ',' to KeyEvent.KEYCODE_COMMA,
    '.' to KeyEvent.KEYCODE_PERIOD,
    '/' to KeyEvent.KEYCODE_SLASH,
  )

  fun fromCharForCombo(ch: Char): CharKeyStroke? {
    return when (ch) {
      in 'a'..'z' -> {
        val sc = mapping[KeyEvent.KEYCODE_A + (ch - 'a')] ?: return null
        CharKeyStroke(sc, needShift = false)
      }
      in 'A'..'Z' -> {
        val sc = mapping[KeyEvent.KEYCODE_A + (ch - 'A')] ?: return null
        CharKeyStroke(sc, needShift = true)
      }
      in '0'..'9' -> {
        val sc = mapping[KeyEvent.KEYCODE_0 + (ch - '0')] ?: return null
        CharKeyStroke(sc, needShift = false)
      }
      else -> {
        plainSymbolToKeyCode[ch]?.let { kc ->
          mapping[kc]?.let { CharKeyStroke(it, needShift = false) }
        } ?: shiftedSymbolToKeyCode[ch]?.let { kc ->
          mapping[kc]?.let { CharKeyStroke(it, needShift = true) }
        }
      }
    }
  }
}
