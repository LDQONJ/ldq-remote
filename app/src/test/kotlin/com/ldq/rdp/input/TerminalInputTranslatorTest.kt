package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.rdp.RdpMouseButton
import java.nio.charset.StandardCharsets
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test

class TerminalInputTranslatorTest {

  @Test
  fun lettersShiftAndCapsLockTranslateCleanly() {
    val tr = TerminalScancodeTranslator()
    assertEquals("a", tr.onKeyEvent(KeyEvent.KEYCODE_A, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("", tr.onKeyEvent(KeyEvent.KEYCODE_A, isDown = false).toString(StandardCharsets.UTF_8))

    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = true)
    assertEquals("A", tr.onKeyEvent(KeyEvent.KEYCODE_A, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("!", tr.onKeyEvent(KeyEvent.KEYCODE_1, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("~", tr.onKeyEvent(KeyEvent.KEYCODE_GRAVE, isDown = true).toString(StandardCharsets.UTF_8))
    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = false)

    // CapsLock only affects letters
    tr.onKeyEvent(KeyEvent.KEYCODE_CAPS_LOCK, isDown = true)
    tr.onKeyEvent(KeyEvent.KEYCODE_CAPS_LOCK, isDown = false)
    assertEquals("B", tr.onKeyEvent(KeyEvent.KEYCODE_B, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("1", tr.onKeyEvent(KeyEvent.KEYCODE_1, isDown = true).toString(StandardCharsets.UTF_8))
  }

  @Test
  fun ctrlAndAltChordsProduceExactVtSequences() {
    val tr = TerminalScancodeTranslator()
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = true)
    assertArrayEquals(byteArrayOf(0x03), tr.onKeyEvent(KeyEvent.KEYCODE_C, isDown = true))
    assertArrayEquals(byteArrayOf(0x1B), tr.onKeyEvent(KeyEvent.KEYCODE_LEFT_BRACKET, isDown = true))
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = false)

    tr.onKeyEvent(KeyEvent.KEYCODE_ALT_LEFT, isDown = true)
    assertEquals("\u001Bf", tr.onKeyEvent(KeyEvent.KEYCODE_F, isDown = true).toString(StandardCharsets.UTF_8))
    assertArrayEquals(byteArrayOf(0x1B, 0x7F), tr.onKeyEvent(KeyEvent.KEYCODE_DEL, isDown = true))
    tr.onKeyEvent(KeyEvent.KEYCODE_ALT_LEFT, isDown = false)

    // Ctrl+Shift+Tab or Shift+Tab
    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = true)
    assertEquals("\u001B[Z", tr.onKeyEvent(KeyEvent.KEYCODE_TAB, isDown = true).toString(StandardCharsets.UTF_8))
    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = false)
  }

  @Test
  fun navigationAndFunctionKeysHonorModifiersAndDecckm() {
    val tr = TerminalScancodeTranslator()
    assertEquals("\u001B[A", tr.onKeyEvent(KeyEvent.KEYCODE_DPAD_UP, isDown = true).toString(StandardCharsets.UTF_8))
    tr.applicationCursorKeys = true
    assertEquals("\u001BOA", tr.onKeyEvent(KeyEvent.KEYCODE_DPAD_UP, isDown = true).toString(StandardCharsets.UTF_8))
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = true)
    assertEquals("\u001B[1;5C", tr.onKeyEvent(KeyEvent.KEYCODE_DPAD_RIGHT, isDown = true).toString(StandardCharsets.UTF_8))
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = false)

    tr.applicationCursorKeys = false
    assertEquals("\u001BOP", tr.onKeyEvent(KeyEvent.KEYCODE_F1, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("\u001B[24~", tr.onKeyEvent(KeyEvent.KEYCODE_F12, isDown = true).toString(StandardCharsets.UTF_8))
    assertEquals("\u001B[3~", tr.onKeyEvent(KeyEvent.KEYCODE_FORWARD_DEL, isDown = true).toString(StandardCharsets.UTF_8))
  }

  @Test
  fun imeHeldModifiersConvertCommittedAsciiToControlBytes() {
    val heldCtrl = SoftKeyboardHeldModifiers(ctrl = true)
    assertArrayEquals(
      byteArrayOf(0x03),
      TerminalScancodeTranslator.applyHeldModifiers("c".toByteArray(StandardCharsets.UTF_8), heldCtrl),
    )
    val heldAlt = SoftKeyboardHeldModifiers(alt = true)
    assertEquals(
      "\u001Bb",
      TerminalScancodeTranslator.applyHeldModifiers("b".toByteArray(StandardCharsets.UTF_8), heldAlt)
        .toString(StandardCharsets.UTF_8),
    )
    assertArrayEquals(
      byteArrayOf(0x1B, 0x7F),
      TerminalScancodeTranslator.applyHeldModifiers(byteArrayOf(0x7F), heldAlt, win32InputMode = false),
    )
    assertEquals(
      "\u001B[8;14;8;1;2;1_\u001B[8;14;8;0;2;1_",
      TerminalScancodeTranslator.applyHeldModifiers(byteArrayOf(0x7F), heldAlt, win32InputMode = true)
        .toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[8;14;127;1;10;1_\u001B[8;14;127;0;10;1_",
      TerminalScancodeTranslator.applyHeldModifiers(
        byteArrayOf(0x7F),
        SoftKeyboardHeldModifiers(ctrl = true, alt = true),
        win32InputMode = true,
      ).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[221;27;93;1;2;1_\u001B[221;27;93;0;2;1_",
      TerminalScancodeTranslator.applyHeldModifiers("]".toByteArray(StandardCharsets.UTF_8), heldAlt, win32InputMode = true)
        .toString(StandardCharsets.UTF_8),
    )
  }

  @Test
  fun win32InputModeEncodesAltBackspaceAndVtIntroducersLosslessly() {
    val tr = TerminalScancodeTranslator()
    tr.win32InputMode = true

    // Esc & Ctrl+[
    assertEquals(
      "\u001B[27;1;27;1;0;1_\u001B[27;1;27;0;0;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_ESCAPE, isDown = true).toString(StandardCharsets.UTF_8),
    )
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = true)
    assertEquals(
      "\u001B[27;1;27;1;0;1_\u001B[27;1;27;0;0;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_LEFT_BRACKET, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[13;28;10;1;8;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_ENTER, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[9;15;9;1;8;1_\u001B[9;15;9;0;8;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_TAB, isDown = true).toString(StandardCharsets.UTF_8),
    )
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = false)

    // Alt+Backspace, Ctrl+Alt+Backspace, Shift+Alt+Backspace, Shift+Backspace
    tr.onKeyEvent(KeyEvent.KEYCODE_ALT_LEFT, isDown = true)
    assertEquals(
      "\u001B[8;14;8;1;2;1_\u001B[8;14;8;0;2;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_DEL, isDown = true).toString(StandardCharsets.UTF_8),
    )
    // Alt+[ and Alt+]
    assertEquals(
      "\u001B[219;26;91;1;2;1_\u001B[219;26;91;0;2;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_LEFT_BRACKET, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[221;27;93;1;2;1_\u001B[221;27;93;0;2;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_RIGHT_BRACKET, isDown = true).toString(StandardCharsets.UTF_8),
    )
    // Non-introducer Alt+f stays ESC+f
    assertEquals(
      "\u001Bf",
      tr.onKeyEvent(KeyEvent.KEYCODE_F, isDown = true).toString(StandardCharsets.UTF_8),
    )

    // Shift+Alt+O/P/X/^/_ and Shift+Alt+Backspace
    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = true)
    assertEquals(
      "\u001B[8;14;8;1;18;1_\u001B[8;14;8;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_DEL, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[79;24;79;1;18;1_\u001B[79;24;79;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_O, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[80;25;80;1;18;1_\u001B[80;25;80;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_P, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[88;45;88;1;18;1_\u001B[88;45;88;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_X, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[54;7;94;1;18;1_\u001B[54;7;94;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_6, isDown = true).toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[189;12;95;1;18;1_\u001B[189;12;95;0;18;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_MINUS, isDown = true).toString(StandardCharsets.UTF_8),
    )
    tr.onKeyEvent(KeyEvent.KEYCODE_SHIFT_LEFT, isDown = false)

    // Ctrl+Alt+Backspace
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = true)
    assertEquals(
      "\u001B[8;14;127;1;10;1_\u001B[8;14;127;0;10;1_",
      tr.onKeyEvent(KeyEvent.KEYCODE_DEL, isDown = true).toString(StandardCharsets.UTF_8),
    )
    tr.onKeyEvent(KeyEvent.KEYCODE_CTRL_LEFT, isDown = false)
    tr.onKeyEvent(KeyEvent.KEYCODE_ALT_LEFT, isDown = false)

    // Plain Backspace stays 0x7F
    assertArrayEquals(byteArrayOf(0x7F), tr.onKeyEvent(KeyEvent.KEYCODE_DEL, isDown = true))
  }

  @Test
  fun numpadRespectsNumLockOverride() {
    val tr = TerminalScancodeTranslator()
    assertEquals(
      "7",
      tr.onKeyEvent(KeyEvent.KEYCODE_NUMPAD_7, isDown = true, numLockOverride = true)
        .toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[H",
      tr.onKeyEvent(KeyEvent.KEYCODE_NUMPAD_7, isDown = true, numLockOverride = false)
        .toString(StandardCharsets.UTF_8),
    )
  }

  @Test
  fun mouseEncoderProducesSgrAndX10Packets() {
    assertEquals(
      "\u001B[<0;12;5M",
      TerminalMouseEncoder.encodeButton(RdpMouseButton.LEFT, isDown = true, 12, 5, sgrEncoding = true)
        .toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[<2;12;5m",
      TerminalMouseEncoder.encodeButton(RdpMouseButton.RIGHT, isDown = false, 12, 5, sgrEncoding = true)
        .toString(StandardCharsets.UTF_8),
    )
    assertEquals(
      "\u001B[<64;3;4M",
      TerminalMouseEncoder.encodeWheel(scrollUp = true, 3, 4, sgrEncoding = true)
        .toString(StandardCharsets.UTF_8),
    )
    assertArrayEquals(
      byteArrayOf(0x1B, '['.code.toByte(), 'M'.code.toByte(), 32, 33, 34),
      TerminalMouseEncoder.encodeButton(RdpMouseButton.LEFT, isDown = true, 1, 2, sgrEncoding = false),
    )
  }

  @Test
  fun bridgeSinkInterceptsAltTabAndTypedPhysicalKeys() {
    val tr = TerminalScancodeTranslator()
    val emittedBytes = mutableListOf<String>()
    val altTabEvents = mutableListOf<Boolean>()
    val sink = object : RdpInputSessionBridge.InputSink {
      override fun sendKey(scancode: RdpScancode, isDown: Boolean) {
        val bytes = tr.onScancodeEvent(scancode, isDown)
        if (bytes.isNotEmpty()) {
          emittedBytes.add(bytes.toString(StandardCharsets.UTF_8))
        }
      }

      override fun handlesAltTab(): Boolean = true

      override fun onAltTab(reverse: Boolean): Boolean {
        altTabEvents.add(reverse)
        return true
      }
    }

    RdpInputSessionBridge.attachSink(
      sink = sink,
      interceptKeys = true,
      isWindowFocused = { true },
      onEmergencyRelease = {},
    )
    RdpInputSessionBridge.updateWindowFocus(true)
    try {
      // Physical typing: 'a'
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_DOWN),
        sourceTag = "A11y",
      )
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_UP),
        sourceTag = "A11y",
      )
      assertEquals(listOf("a"), emittedBytes)

      // Alt + Tab switches tab forward without emitting '\t'
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          KeyEvent.KEYCODE_ALT_LEFT,
          KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON,
        ),
        sourceTag = "A11y",
      )
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          KeyEvent.KEYCODE_TAB,
          KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON,
        ),
        sourceTag = "A11y",
      )
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          KeyEvent.KEYCODE_TAB,
          KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON,
        ),
        sourceTag = "A11y",
      )
      // Alt + Shift + Tab switches tab backward
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          KeyEvent.KEYCODE_TAB,
          KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON or KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON,
        ),
        sourceTag = "A11y",
      )
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP),
        sourceTag = "A11y",
      )
      assertEquals(listOf(false, true), altTabEvents)
      assertEquals(listOf("a"), emittedBytes)
    } finally {
      RdpInputSessionBridge.detachSink(sink)
    }
  }
}
