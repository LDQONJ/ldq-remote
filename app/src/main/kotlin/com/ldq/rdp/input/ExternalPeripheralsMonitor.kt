package com.ldq.rdp.input

import android.content.Context
import android.hardware.input.InputManager
import android.hardware.usb.UsbManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.view.InputDevice
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

enum class PeripheralTransport(val label: String) {
  USB("有线 / USB"),
  UNSPECIFIED(""),
}

data class ConnectedPeripheral(
  val id: Int,
  val name: String,
  val isKeyboard: Boolean,
  val isMouse: Boolean,
  val transport: PeripheralTransport,
)

data class ConnectedPeripheralsSnapshot(
  val keyboards: List<ConnectedPeripheral> = emptyList(),
  val mice: List<ConnectedPeripheral> = emptyList(),
)

internal data class InputDeviceSnapshot(
  val id: Int,
  val name: String,
  val sources: Int,
  val keyboardType: Int,
  val isVirtual: Boolean,
  val isExternal: Boolean?,
  val vendorId: Int,
  val productId: Int,
  val isMatchedUsbDevice: Boolean,
)

internal object ExternalPeripheralsDetector {
  private val legacyInternalDeviceNameMarkers = listOf(
    "virtual",
    "gpio",
    "qpnp",
    "pmic",
    "pwrkey",
    "uinput",
    "qwerty",
    "fingerprint",
    "goodix",
    "fpc1020",
  )

  fun classify(snapshots: List<InputDeviceSnapshot>): ConnectedPeripheralsSnapshot {
    val peripherals = snapshots.mapNotNull { dev ->
      val cleanName = dev.name.trim()
      if (dev.isVirtual || cleanName.isEmpty()) return@mapNotNull null

      val isExternalDevice = when (dev.isExternal) {
        true -> true
        false -> false
        null -> !looksLikeLegacyInternalDevice(cleanName, dev.vendorId, dev.productId)
      }
      if (!isExternalDevice) return@mapNotNull null

      val isKeyboard = (dev.sources and InputDevice.SOURCE_KEYBOARD) == InputDevice.SOURCE_KEYBOARD &&
        dev.keyboardType == InputDevice.KEYBOARD_TYPE_ALPHABETIC
      val isMouse = (dev.sources and InputDevice.SOURCE_MOUSE) == InputDevice.SOURCE_MOUSE ||
        (dev.sources and InputDevice.SOURCE_MOUSE_RELATIVE) == InputDevice.SOURCE_MOUSE_RELATIVE ||
        (dev.sources and InputDevice.SOURCE_TRACKBALL) == InputDevice.SOURCE_TRACKBALL ||
        (dev.sources and InputDevice.SOURCE_TOUCHPAD) == InputDevice.SOURCE_TOUCHPAD
      if (!isKeyboard && !isMouse) return@mapNotNull null

      val transport = if (dev.isMatchedUsbDevice) {
        PeripheralTransport.USB
      } else {
        PeripheralTransport.UNSPECIFIED
      }

      ConnectedPeripheral(
        id = dev.id,
        name = cleanName,
        isKeyboard = isKeyboard,
        isMouse = isMouse,
        transport = transport,
      )
    }

    return ConnectedPeripheralsSnapshot(
      keyboards = peripherals
        .filter { it.isKeyboard }
        .distinctBy { it.name to it.transport },
      mice = peripherals
        .filter { it.isMouse }
        .distinctBy { it.name to it.transport },
    )
  }

  private fun looksLikeLegacyInternalDevice(name: String, vendorId: Int, productId: Int): Boolean {
    if (vendorId > 0 && productId > 0) return false
    val lower = name.lowercase()
    return legacyInternalDeviceNameMarkers.any { marker -> lower.contains(marker) }
  }
}

fun queryConnectedPeripherals(context: Context): ConnectedPeripheralsSnapshot {
  val usbVidPids: Set<Pair<Int, Int>> = runCatching {
    val usbManager = context.getSystemService(Context.USB_SERVICE) as? UsbManager
    usbManager?.deviceList?.values?.mapTo(HashSet()) { it.vendorId to it.productId } ?: emptySet()
  }.getOrDefault(emptySet())

  val inputManager = context.getSystemService(Context.INPUT_SERVICE) as? InputManager
  val ids = inputManager?.inputDeviceIds ?: InputDevice.getDeviceIds()
  val snapshots = buildList(ids.size) {
    for (id in ids) {
      val dev = inputManager?.getInputDevice(id) ?: InputDevice.getDevice(id) ?: continue
      val externalFlag = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) dev.isExternal else null
      add(
        InputDeviceSnapshot(
          id = dev.id,
          name = dev.name.orEmpty(),
          sources = dev.sources,
          keyboardType = dev.keyboardType,
          isVirtual = dev.isVirtual,
          isExternal = externalFlag,
          vendorId = dev.vendorId,
          productId = dev.productId,
          isMatchedUsbDevice = dev.vendorId > 0 && dev.productId > 0 && usbVidPids.contains(dev.vendorId to dev.productId),
        )
      )
    }
  }
  return ExternalPeripheralsDetector.classify(snapshots)
}

@Volatile
private var cachedPeripheralsSnapshot: ConnectedPeripheralsSnapshot? = null

@Composable
fun rememberConnectedPeripherals(): State<ConnectedPeripheralsSnapshot> {
  val context = LocalContext.current
  val state = remember(context) {
    mutableStateOf(cachedPeripheralsSnapshot ?: ConnectedPeripheralsSnapshot())
  }
  val inputManager = remember(context) {
    context.getSystemService(Context.INPUT_SERVICE) as? InputManager
  }

  LaunchedEffect(context) {
    val fresh = withContext(Dispatchers.IO) {
      queryConnectedPeripherals(context)
    }
    cachedPeripheralsSnapshot = fresh
    state.value = fresh
  }

  DisposableEffect(context, inputManager) {
    if (inputManager == null) {
      return@DisposableEffect onDispose {}
    }
    val listener = object : InputManager.InputDeviceListener {
      private fun refresh() {
        val fresh = queryConnectedPeripherals(context)
        cachedPeripheralsSnapshot = fresh
        state.value = fresh
      }

      override fun onInputDeviceAdded(deviceId: Int) = refresh()

      override fun onInputDeviceRemoved(deviceId: Int) = refresh()

      override fun onInputDeviceChanged(deviceId: Int) = refresh()
    }
    inputManager.registerInputDeviceListener(listener, Handler(Looper.getMainLooper()))
    onDispose {
      inputManager.unregisterInputDeviceListener(listener)
    }
  }

  return state
}
