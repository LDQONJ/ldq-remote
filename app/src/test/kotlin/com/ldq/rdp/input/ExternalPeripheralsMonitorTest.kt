package com.ldq.rdp.input

import android.view.InputDevice
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ExternalPeripheralsMonitorTest {

  @Test
  fun ignoresVirtualGpioTouchscreenAndConsumerNodes() {
    val snapshots = listOf(
      InputDeviceSnapshot(
        id = -1,
        name = "Virtual",
        sources = InputDevice.SOURCE_KEYBOARD,
        keyboardType = InputDevice.KEYBOARD_TYPE_ALPHABETIC,
        isVirtual = true,
        isExternal = false,
        vendorId = 0,
        productId = 0,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 2,
        name = "gpio-keys",
        sources = InputDevice.SOURCE_KEYBOARD,
        keyboardType = InputDevice.KEYBOARD_TYPE_NON_ALPHABETIC,
        isVirtual = false,
        isExternal = false,
        vendorId = 0,
        productId = 0,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 3,
        name = "fts_ts",
        sources = InputDevice.SOURCE_TOUCHSCREEN,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = false,
        vendorId = 0,
        productId = 0,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 4,
        name = "Logitech USB Consumer Control",
        sources = InputDevice.SOURCE_KEYBOARD,
        keyboardType = InputDevice.KEYBOARD_TYPE_NON_ALPHABETIC,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x046d,
        productId = 0xc52b,
        isMatchedUsbDevice = true,
      ),
    )

    val result = ExternalPeripheralsDetector.classify(snapshots)
    assertTrue(result.keyboards.isEmpty())
    assertTrue(result.mice.isEmpty())
  }

  @Test
  fun classifiesUsbAndBluetoothKeyboardsAndMiceAndDeduplicates() {
    val snapshots = listOf(
      InputDeviceSnapshot(
        id = 10,
        name = "HHKB-Hybrid Keyboard",
        sources = InputDevice.SOURCE_KEYBOARD,
        keyboardType = InputDevice.KEYBOARD_TYPE_ALPHABETIC,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x0853,
        productId = 0x0100,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 11,
        name = "Logitech USB Receiver",
        sources = InputDevice.SOURCE_KEYBOARD or InputDevice.SOURCE_MOUSE,
        keyboardType = InputDevice.KEYBOARD_TYPE_ALPHABETIC,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x046d,
        productId = 0xc52b,
        isMatchedUsbDevice = true,
      ),
      InputDeviceSnapshot(
        id = 12,
        name = "Logitech USB Receiver",
        sources = InputDevice.SOURCE_MOUSE,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x046d,
        productId = 0xc52b,
        isMatchedUsbDevice = true,
      ),
      InputDeviceSnapshot(
        id = 13,
        name = "MX Master 3S",
        sources = InputDevice.SOURCE_MOUSE,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x046d,
        productId = 0xb034,
        isMatchedUsbDevice = false,
      ),
    )

    val result = ExternalPeripheralsDetector.classify(snapshots)
    assertEquals(2, result.keyboards.size)
    assertEquals("HHKB-Hybrid Keyboard", result.keyboards[0].name)
    assertEquals(PeripheralTransport.UNSPECIFIED, result.keyboards[0].transport)
    assertEquals("", result.keyboards[0].transport.label)
    assertEquals("Logitech USB Receiver", result.keyboards[1].name)
    assertEquals(PeripheralTransport.USB, result.keyboards[1].transport)

    assertEquals(2, result.mice.size)
    assertEquals("Logitech USB Receiver", result.mice[0].name)
    assertEquals(PeripheralTransport.USB, result.mice[0].transport)
    assertEquals("MX Master 3S", result.mice[1].name)
    assertEquals(PeripheralTransport.UNSPECIFIED, result.mice[1].transport)
  }

  @Test
  fun legacyApiWithoutExternalFlagIgnoresQwertyAndDetectsExternalHid() {
    val snapshots = listOf(
      InputDeviceSnapshot(
        id = 1,
        name = "qwerty2",
        sources = InputDevice.SOURCE_KEYBOARD,
        keyboardType = InputDevice.KEYBOARD_TYPE_ALPHABETIC,
        isVirtual = false,
        isExternal = null,
        vendorId = 0,
        productId = 0,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 5,
        name = "BT Mini Mouse",
        sources = InputDevice.SOURCE_MOUSE_RELATIVE,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = null,
        vendorId = 0x1234,
        productId = 0x5678,
        isMatchedUsbDevice = false,
      ),
    )

    val result = ExternalPeripheralsDetector.classify(snapshots)
    assertTrue(result.keyboards.isEmpty())
    assertEquals(1, result.mice.size)
    assertEquals("BT Mini Mouse", result.mice.single().name)
  }

  @Test
  fun classifiesExternalKeyboardTouchpadAsPointerPeripheralAndIgnoresInternalTouchpad() {
    val snapshots = listOf(
      InputDeviceSnapshot(
        id = 20,
        name = "Lenovo Keyboard Pack Touchpad",
        sources = InputDevice.SOURCE_TOUCHPAD,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = true,
        vendorId = 0x17ef,
        productId = 0x6100,
        isMatchedUsbDevice = false,
      ),
      InputDeviceSnapshot(
        id = 21,
        name = "internal-touchpad-sensor",
        sources = InputDevice.SOURCE_TOUCHPAD,
        keyboardType = InputDevice.KEYBOARD_TYPE_NONE,
        isVirtual = false,
        isExternal = false,
        vendorId = 0,
        productId = 0,
        isMatchedUsbDevice = false,
      ),
    )

    val result = ExternalPeripheralsDetector.classify(snapshots)
    assertTrue(result.keyboards.isEmpty())
    assertEquals(1, result.mice.size)
    assertEquals("Lenovo Keyboard Pack Touchpad", result.mice.single().name)
  }
}
