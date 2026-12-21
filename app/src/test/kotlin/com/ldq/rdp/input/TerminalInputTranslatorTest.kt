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
