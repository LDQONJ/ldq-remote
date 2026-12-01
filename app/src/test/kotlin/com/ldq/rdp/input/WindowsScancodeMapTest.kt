package com.ldq.rdp.input

import android.view.KeyEvent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class WindowsScancodeMapTest {
  @Test
  fun mapsWinAltTabAndEscAsWindowsScancodesAndVirtualKeys() {
    val leftWin = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)
    assertNotNull(leftWin)
    assertEquals(0x5B, leftWin?.code)
    assertTrue(leftWin?.extended == true)
    assertEquals(WindowsScancodeMap.VK_LWIN or WindowsScancodeMap.VK_EXT_KEY, leftWin?.vkCode)

    val leftAlt = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)
    assertEquals(0x38, leftAlt?.code)
    assertFalse(leftAlt?.extended == true)
    assertEquals(WindowsScancodeMap.VK_LMENU, leftAlt?.vkCode)

    val tab = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_TAB)
    assertEquals(0x0F, tab?.code)
    assertEquals(WindowsScancodeMap.VK_TAB, tab?.vkCode)

    val esc = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ESCAPE)
    assertEquals(0x01, esc?.code)
    assertEquals(WindowsScancodeMap.VK_ESCAPE, esc?.vkCode)
  }

  @Test
  fun leavesHardwareVolumeKeysUnmappedForOs() {
    assertNull(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_VOLUME_UP))
    assertNull(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_VOLUME_DOWN))
    assertNull(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_POWER))
  }

  @Test
  fun mapsNumpadEqualsAndCtrlBreakCleanly() {
    val numEquals = WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_NUMPAD_EQUALS)
    assertEquals(0x59, numEquals?.code)

    val ctrlBreak = WindowsScancodeMap.fromAndroidKeyEvent(KeyEvent.KEYCODE_BREAK, isCtrlPressed = true)
    assertEquals(0x46, ctrlBreak?.code)
    assertTrue(ctrlBreak?.extended == true)

    assertNull(WindowsScancodeMap.fromAndroidKeyEvent(KeyEvent.KEYCODE_BREAK, isCtrlPressed = false))
  }
}
