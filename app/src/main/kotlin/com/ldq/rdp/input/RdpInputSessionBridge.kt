package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.rdp.RdpEngine
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Coordinates foreground RDP session state between [com.ldq.rdp.ui.session.RemoteSessionActivity],
 * [RdpAccessibilityService], and the active [RdpEngine].
 */
object RdpInputSessionBridge {
  private const val MAX_LOG_ENTRIES = 24

  internal data class PhysicalKeyInput(
    val keyCode: Int,
    val action: Int,
    val repeatCount: Int = 0,
    val metaState: Int = 0,
    val deviceId: Int = 0,
    val isCanceled: Boolean = false,
  )

  private enum class ModifierFamily(
    val maskAll: Int,
    val maskLeft: Int,
    val maskRight: Int,
    val leftKeyCode: Int,
    val rightKeyCode: Int,
    val keyCodes: Set<Int>,
  ) {
    CTRL(
      maskAll = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or KeyEvent.META_CTRL_RIGHT_ON,
      maskLeft = KeyEvent.META_CTRL_LEFT_ON,
      maskRight = KeyEvent.META_CTRL_RIGHT_ON,
      leftKeyCode = KeyEvent.KEYCODE_CTRL_LEFT,
      rightKeyCode = KeyEvent.KEYCODE_CTRL_RIGHT,
      keyCodes = setOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_CTRL_RIGHT),
    ),
    ALT(
      maskAll = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON or KeyEvent.META_ALT_RIGHT_ON,
      maskLeft = KeyEvent.META_ALT_LEFT_ON,
      maskRight = KeyEvent.META_ALT_RIGHT_ON,
      leftKeyCode = KeyEvent.KEYCODE_ALT_LEFT,
      rightKeyCode = KeyEvent.KEYCODE_ALT_RIGHT,
      keyCodes = setOf(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.KEYCODE_ALT_RIGHT),
    ),
    SHIFT(
      maskAll = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON or KeyEvent.META_SHIFT_RIGHT_ON,
      maskLeft = KeyEvent.META_SHIFT_LEFT_ON,
      maskRight = KeyEvent.META_SHIFT_RIGHT_ON,
      leftKeyCode = KeyEvent.KEYCODE_SHIFT_LEFT,
      rightKeyCode = KeyEvent.KEYCODE_SHIFT_RIGHT,
      keyCodes = setOf(KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.KEYCODE_SHIFT_RIGHT),
    ),
    META(
      maskAll = KeyEvent.META_META_ON or KeyEvent.META_META_LEFT_ON or KeyEvent.META_META_RIGHT_ON,
      maskLeft = KeyEvent.META_META_LEFT_ON,
      maskRight = KeyEvent.META_META_RIGHT_ON,
      leftKeyCode = KeyEvent.KEYCODE_META_LEFT,
      rightKeyCode = KeyEvent.KEYCODE_META_RIGHT,
      keyCodes = setOf(KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_META_RIGHT),
    ),
    ;

    fun isPressed(metaState: Int): Boolean = (metaState and maskAll) != 0

    fun preferredKeyCode(metaState: Int): Int {
      return if ((metaState and maskRight) != 0 && (metaState and maskLeft) == 0) {
        rightKeyCode
      } else {
        leftKeyCode
      }
    }
  }

  private val lock = Any()
  private var activeEngine: RdpEngine? = null
  private var sessionInForeground: Boolean = false
  private var sessionHasFocus: Boolean = false
  private var accessibilityWindowFocused: Boolean = true
  private var interceptSystemKeys: Boolean = true
  private var viewOnlyMode: Boolean = false
  private var windowFocusChecker: (() -> Boolean)? = null
  private var onEmergencyReleaseCallback: (() -> Unit)? = null
  private val heldKeys = linkedMapOf<Int, RdpScancode>()
  private val heldKeyDeviceIds = mutableMapOf<Int, Int>()
  private val syntheticModifiers = mutableSetOf<Int>()
  private val suppressedUpKeys = mutableSetOf<Int>()
  private var pendingCtrlAltRelease = false

  private val _accessibilityServiceRunning = MutableStateFlow(false)
  val accessibilityServiceRunning: StateFlow<Boolean> = _accessibilityServiceRunning.asStateFlow()

  private val _accessibilityBypassed = MutableStateFlow(false)
  val accessibilityBypassed: StateFlow<Boolean> = _accessibilityBypassed.asStateFlow()

  private val _recentInputEvents = MutableStateFlow<List<String>>(emptyList())
  val recentInputEvents: StateFlow<List<String>> = _recentInputEvents.asStateFlow()

  fun setAccessibilityServiceRunning(running: Boolean) {
    _accessibilityServiceRunning.value = running
    if (!running) {
      _accessibilityBypassed.value = false
    }
  }

  fun attachSession(
    engine: RdpEngine,
    interceptKeys: Boolean,
    isWindowFocused: () -> Boolean = { true },
    onEmergencyRelease: () -> Unit,
  ) {
    val prevEngine: RdpEngine?
    val prevKeysToRelease: List<RdpScancode>
    synchronized(lock) {
      if (activeEngine != null && activeEngine !== engine && heldKeys.isNotEmpty()) {
        prevEngine = activeEngine
        prevKeysToRelease = heldKeys.values.toList()
        heldKeys.clear()
        heldKeyDeviceIds.clear()
        syntheticModifiers.clear()
        suppressedUpKeys.clear()
      } else {
        prevEngine = null
        prevKeysToRelease = emptyList()
      }
      activeEngine = engine
      interceptSystemKeys = interceptKeys
      viewOnlyMode = false
      sessionInForeground = true
      accessibilityWindowFocused = true
      windowFocusChecker = isWindowFocused
      onEmergencyReleaseCallback = onEmergencyRelease
      _accessibilityBypassed.value = false
    }
    if (prevEngine != null && prevKeysToRelease.isNotEmpty()) {
      prevKeysToRelease.reversed().forEach { scancode ->
        prevEngine.sendKey(scancode, isDown = false)
      }
      recordEvent("SESSION_SWITCH -> 释放按键: ${prevKeysToRelease.joinToString { it.label }}")
    }
  }

  fun updateWindowFocus(hasFocus: Boolean) {
    val toRelease: List<RdpScancode>
    val engine: RdpEngine?
    synchronized(lock) {
      sessionHasFocus = hasFocus
      if (!hasFocus) {
        pendingCtrlAltRelease = false
      }
      if (!hasFocus && heldKeys.isNotEmpty()) {
        toRelease = heldKeys.values.toList()
        heldKeys.clear()
        heldKeyDeviceIds.clear()
        syntheticModifiers.clear()
        suppressedUpKeys.clear()
        engine = activeEngine
      } else {
        toRelease = emptyList()
        engine = null
      }
    }
    if (engine != null && toRelease.isNotEmpty()) {
      toRelease.reversed().forEach { scancode ->
        engine.sendKey(scancode, isDown = false)
      }
      recordEvent("FOCUS_LOST -> 释放按键: ${toRelease.joinToString { it.label }}")
    }
  }

  fun updateAccessibilityWindowFocus(focusedOnRdp: Boolean) {
    val toRelease: List<RdpScancode>
    val engine: RdpEngine?
    synchronized(lock) {
      accessibilityWindowFocused = focusedOnRdp
      if (!focusedOnRdp) {
        pendingCtrlAltRelease = false
      }
      if (!focusedOnRdp && heldKeys.isNotEmpty()) {
        toRelease = heldKeys.values.toList()
        heldKeys.clear()
        heldKeyDeviceIds.clear()
        syntheticModifiers.clear()
        suppressedUpKeys.clear()
        engine = activeEngine
      } else {
        toRelease = emptyList()
        engine = null
      }
    }
    if (engine != null && toRelease.isNotEmpty()) {
      toRelease.reversed().forEach { scancode ->
        engine.sendKey(scancode, isDown = false)
      }
      recordEvent("A11Y_FOCUS_LOST -> 释放按键: ${toRelease.joinToString { it.label }}")
    }
  }

  fun setInterceptSystemKeys(enabled: Boolean) {
    synchronized(lock) {
      interceptSystemKeys = enabled
      if (!enabled) {
        _accessibilityBypassed.value = false
      }
    }
  }

  fun setViewOnlyMode(enabled: Boolean) {
    val toRelease: List<RdpScancode>
    val engine: RdpEngine?
    synchronized(lock) {
      if (viewOnlyMode == enabled) return
      viewOnlyMode = enabled
      if (enabled) {
        pendingCtrlAltRelease = false
        _accessibilityBypassed.value = false
        if (heldKeys.isNotEmpty()) {
          toRelease = heldKeys.values.toList()
          heldKeys.clear()
          heldKeyDeviceIds.clear()
          syntheticModifiers.clear()
          suppressedUpKeys.clear()
          engine = activeEngine
        } else {
          toRelease = emptyList()
          engine = null
        }
      } else {
        toRelease = emptyList()
        engine = null
      }
    }
    if (engine != null && toRelease.isNotEmpty()) {
      toRelease.reversed().forEach { scancode ->
        engine.sendKey(scancode, isDown = false)
      }
      recordEvent("VIEW_ONLY -> 释放按键: ${toRelease.joinToString { it.label }}")
    }
  }

  fun isViewOnlyMode(): Boolean {
    synchronized(lock) {
      return viewOnlyMode
    }
  }

  fun detachSession(engine: RdpEngine) {
    releaseAllModifiers()
    synchronized(lock) {
      if (activeEngine === engine) {
        activeEngine = null
        sessionInForeground = false
        sessionHasFocus = false
        accessibilityWindowFocused = false
        viewOnlyMode = false
        windowFocusChecker = null
        onEmergencyReleaseCallback = null
        heldKeyDeviceIds.clear()
        syntheticModifiers.clear()
        suppressedUpKeys.clear()
        pendingCtrlAltRelease = false
        _accessibilityBypassed.value = false
      }
    }
  }

  fun notifyPointerInteraction() {
    synchronized(lock) {
      pendingCtrlAltRelease = false
    }
  }

  fun hasActiveInterceptSession(): Boolean {
    synchronized(lock) {
      return activeEngine != null && sessionInForeground && interceptSystemKeys && !viewOnlyMode
    }
  }

  fun shouldAccessibilityIntercept(): Boolean {
    val checker: (() -> Boolean)?
    synchronized(lock) {
      if (activeEngine == null || !sessionInForeground || !sessionHasFocus || !interceptSystemKeys || viewOnlyMode) {
        return false
      }
      if (!accessibilityWindowFocused) {
        return false
      }
      checker = windowFocusChecker
    }
    return checker?.invoke() ?: true
  }

  fun consumeTrackedKeyUpIfHeld(event: KeyEvent): Boolean {
    return consumeTrackedKeyUpIfHeld(
      PhysicalKeyInput(
        keyCode = event.keyCode,
        action = event.action,
        repeatCount = event.repeatCount,
        metaState = event.metaState,
        deviceId = event.deviceId,
        isCanceled = (event.flags and KeyEvent.FLAG_CANCELED) != 0,
      ),
    )
  }

  internal fun consumeTrackedKeyUpIfHeld(input: PhysicalKeyInput): Boolean {
    if (input.action != KeyEvent.ACTION_UP) return false
    val suppressed: Boolean
    val scancode: RdpScancode?
    val engine: RdpEngine?
    synchronized(lock) {
      pendingCtrlAltRelease = false
      suppressed = suppressedUpKeys.remove(input.keyCode)
      scancode = if (suppressed) null else heldKeys.remove(input.keyCode)
      heldKeyDeviceIds.remove(input.keyCode)
      syntheticModifiers.remove(input.keyCode)
      engine = activeEngine
    }
    if (suppressed) return true
    if (scancode == null || engine == null) return false
    engine.sendKey(scancode, isDown = false)
    return true
  }

  fun handlePhysicalKeyEvent(event: KeyEvent, sourceTag: String): Boolean {
    return handlePhysicalKeyEvent(
      input = PhysicalKeyInput(
        keyCode = event.keyCode,
        action = event.action,
        repeatCount = event.repeatCount,
        metaState = event.metaState,
        deviceId = event.deviceId,
        isCanceled = (event.flags and KeyEvent.FLAG_CANCELED) != 0,
      ),
      sourceTag = sourceTag,
    )
  }

  internal fun handlePhysicalKeyEvent(input: PhysicalKeyInput, sourceTag: String): Boolean {
    val engine: RdpEngine?
    val releaseCallback: (() -> Unit)?
    val checker: (() -> Boolean)?
    synchronized(lock) {
      if (!sessionInForeground || !sessionHasFocus || viewOnlyMode) return false
      engine = activeEngine
      releaseCallback = onEmergencyReleaseCallback
      checker = windowFocusChecker
    }
    if (engine == null) return false
    if (checker != null && !checker.invoke()) return false

    if (sourceTag == "A11y") {
      _accessibilityBypassed.value = false
    }

    if (input.action == KeyEvent.ACTION_UP) {
      val ctrlAltTriggered: Boolean
      val ctrlAltReleaseList: List<RdpScancode>
      synchronized(lock) {
        val isCtrlOrAltKey =
          input.keyCode in ModifierFamily.CTRL.keyCodes ||
            input.keyCode in ModifierFamily.ALT.keyCodes
        if (!input.isCanceled && pendingCtrlAltRelease && isCtrlOrAltKey) {
          pendingCtrlAltRelease = false
          ctrlAltTriggered = true
          ctrlAltReleaseList = heldKeys.values.toList()
          heldKeys.keys
            .filter { it != input.keyCode }
            .forEach { suppressedUpKeys.add(it) }
          heldKeys.clear()
          heldKeyDeviceIds.clear()
          syntheticModifiers.clear()
        } else {
          if (input.isCanceled || !isCtrlOrAltKey) {
            pendingCtrlAltRelease = false
          }
          ctrlAltTriggered = false
          ctrlAltReleaseList = emptyList()
        }
      }
      if (ctrlAltTriggered) {
        ctrlAltReleaseList.reversed().forEach { scancode ->
          engine.sendKey(scancode, isDown = false)
        }
        recordEvent("[$sourceTag] Ctrl+Alt -> 释放鼠标捕获")
        releaseCallback?.invoke()
        return true
      }

      val wasSuppressed = synchronized(lock) { suppressedUpKeys.remove(input.keyCode) }
      if (wasSuppressed) {
        return true
      }
      val releaseList: List<RdpScancode>
      val scancode: RdpScancode
      synchronized(lock) {
        val resolved = heldKeys.remove(input.keyCode)
          ?: WindowsScancodeMap.fromAndroidKeyEvent(input.keyCode, isCtrlEffectivelyPressedLocked(input.metaState))
          ?: return false
        scancode = resolved
        heldKeyDeviceIds.remove(input.keyCode)
        syntheticModifiers.remove(input.keyCode)
        releaseList = if (!WindowsScancodeMap.isModifier(scancode)) {
          collectClearedSyntheticModifiersLocked(input.metaState)
        } else {
          emptyList()
        }
      }
      recordKeyEvent(sourceTag, input.metaState, scancode, isDown = false)
      engine.sendKey(scancode, isDown = false)
      releaseList.forEach { mod -> engine.sendKey(mod, isDown = false) }
      return true
    }

    if (input.action != KeyEvent.ACTION_DOWN) {
      val known = synchronized(lock) { heldKeys[input.keyCode] }
        ?: WindowsScancodeMap.fromAndroidKeyEvent(input.keyCode, isCtrlEffectivelyPressedLocked(input.metaState))
      return known != null
    }

    val ctrlDownNow: Boolean
    val altDownNow: Boolean
    val shiftDownNow: Boolean
    val metaDownNow: Boolean
    val staleToRelease: List<RdpScancode>
    val targetIsCtrlOrAlt =
      input.keyCode in ModifierFamily.CTRL.keyCodes ||
        input.keyCode in ModifierFamily.ALT.keyCodes
    synchronized(lock) {
      val targetFamily = ModifierFamily.entries.firstOrNull { input.keyCode in it.keyCodes }
      // Even on modifier key presses, sweep stale synthetic or same-device modifiers from other
      // families so a dropped Ctrl/Alt UP never falsely arms Ctrl+Alt pointer release.
      staleToRelease = collectStaleModifiersLocked(
        metaState = input.metaState,
        deviceId = input.deviceId,
        excludeFamily = targetFamily,
      )
      ctrlDownNow = ModifierFamily.CTRL.isPressed(input.metaState) ||
        ModifierFamily.CTRL.keyCodes.any { it in heldKeys }
      altDownNow = ModifierFamily.ALT.isPressed(input.metaState) ||
        ModifierFamily.ALT.keyCodes.any { it in heldKeys }
      shiftDownNow = ModifierFamily.SHIFT.isPressed(input.metaState) ||
        ModifierFamily.SHIFT.keyCodes.any { it in heldKeys }
      metaDownNow = ModifierFamily.META.isPressed(input.metaState) ||
        ModifierFamily.META.keyCodes.any { it in heldKeys }
      if (!targetIsCtrlOrAlt || shiftDownNow || metaDownNow) {
        pendingCtrlAltRelease = false
      } else if (input.repeatCount == 0 && ctrlDownNow && altDownNow) {
        val hasOtherHeldKeys = heldKeys.keys.any {
          it !in ModifierFamily.CTRL.keyCodes && it !in ModifierFamily.ALT.keyCodes
        }
        pendingCtrlAltRelease = !hasOtherHeldKeys
      }
    }
    staleToRelease.forEach { stale -> engine.sendKey(stale, isDown = false) }

    // Emergency local escape chord: Ctrl + Alt + Shift + Backspace releases pointer capture
    if (
      input.keyCode == KeyEvent.KEYCODE_DEL &&
      ctrlDownNow &&
      altDownNow &&
      shiftDownNow &&
      !metaDownNow
    ) {
      if (input.repeatCount == 0) {
        synchronized(lock) { suppressedUpKeys.add(input.keyCode) }
        releaseAllModifiers()
        recordEvent("[$sourceTag] Ctrl+Alt+Shift+Backspace -> 释放鼠标捕获")
        releaseCallback?.invoke()
      }
      return true
    }

    // Privileged SAS chord: Ctrl + Alt + Delete must bypass Windows SendInput and invoke SendSAS
    if (
      input.keyCode == KeyEvent.KEYCODE_FORWARD_DEL &&
      ctrlDownNow &&
      altDownNow &&
      !shiftDownNow &&
      !metaDownNow
    ) {
      if (input.repeatCount == 0) {
        synchronized(lock) { suppressedUpKeys.add(input.keyCode) }
        releaseAllModifiers()
        recordEvent("[$sourceTag] Ctrl+Alt+Delete -> 发送特权 SAS (Ctrl+Alt+Del)")
        engine.sendCtrlAltDel()
      }
      return true
    }

    val scancode = WindowsScancodeMap.fromAndroidKeyEvent(input.keyCode, ctrlDownNow) ?: return false

    if (sourceTag == "Activity" && input.deviceId > 0 && !input.isCanceled) {
      val bypassed = synchronized(lock) {
        _accessibilityServiceRunning.value &&
          interceptSystemKeys &&
          sessionInForeground &&
          sessionHasFocus &&
          accessibilityWindowFocused &&
          !_accessibilityBypassed.value
      }
      if (bypassed) {
        _accessibilityBypassed.value = true
        recordEvent("[WARN] 按键绕过无障碍拦截 (系统 InputFilter 未生效；若用过三星多重控制，需重开全部无障碍服务或重启)")
      }
    }

    val modsToPress: List<RdpScancode>
    var skipSelfPress = false
    synchronized(lock) {
      modsToPress = if (!WindowsScancodeMap.isModifier(scancode)) {
        collectMissingModifiersLocked(input.metaState, input.deviceId)
      } else {
        // Physical press promotes any prior synthesized modifier of the same keyCode without duplicate DOWN.
        if (syntheticModifiers.remove(input.keyCode) && input.keyCode in heldKeys) {
          skipSelfPress = true
        }
        emptyList()
      }
      heldKeys[input.keyCode] = scancode
      heldKeyDeviceIds[input.keyCode] = input.deviceId
    }

    modsToPress.forEach { mod -> engine.sendKey(mod, isDown = true) }
    recordKeyEvent(sourceTag, input.metaState, scancode, isDown = true)
    if (!skipSelfPress) {
      engine.sendKey(scancode, isDown = true)
    }
    return true
  }

  private fun isCtrlEffectivelyPressedLocked(metaState: Int): Boolean {
    return ModifierFamily.CTRL.isPressed(metaState) ||
      ModifierFamily.CTRL.keyCodes.any { it in heldKeys }
  }

  private fun collectStaleModifiersLocked(
    metaState: Int,
    deviceId: Int,
    excludeFamily: ModifierFamily? = null,
  ): List<RdpScancode> {
    val released = mutableListOf<RdpScancode>()
    for (family in ModifierFamily.entries) {
      if (family == excludeFamily || family.isPressed(metaState)) continue
      for (modKeyCode in family.keyCodes) {
        val isSynthetic = modKeyCode in syntheticModifiers
        val samePhysicalDevice = deviceId > 0 && heldKeyDeviceIds[modKeyCode] == deviceId
        if (isSynthetic || samePhysicalDevice) {
          heldKeys.remove(modKeyCode)?.let { released.add(it) }
          heldKeyDeviceIds.remove(modKeyCode)
          syntheticModifiers.remove(modKeyCode)
        }
      }
    }
    return released
  }

  private fun collectClearedSyntheticModifiersLocked(metaState: Int): List<RdpScancode> {
    if (syntheticModifiers.isEmpty()) return emptyList()
    val released = mutableListOf<RdpScancode>()
    for (family in ModifierFamily.entries) {
      if (family.isPressed(metaState)) continue
      for (modKeyCode in family.keyCodes) {
        if (syntheticModifiers.remove(modKeyCode)) {
          heldKeys.remove(modKeyCode)?.let { released.add(it) }
          heldKeyDeviceIds.remove(modKeyCode)
        }
      }
    }
    return released
  }

  private fun collectMissingModifiersLocked(metaState: Int, deviceId: Int): List<RdpScancode> {
    val pressed = mutableListOf<RdpScancode>()
    for (family in ModifierFamily.entries) {
      if (!family.isPressed(metaState)) continue
      if (family.keyCodes.any { it in heldKeys }) continue
      val modKeyCode = family.preferredKeyCode(metaState)
      val modScancode = WindowsScancodeMap.fromAndroidKeyCode(modKeyCode) ?: continue
      heldKeys[modKeyCode] = modScancode
      heldKeyDeviceIds[modKeyCode] = deviceId
      syntheticModifiers.add(modKeyCode)
      pressed.add(modScancode)
    }
    return pressed
  }

  private fun recordKeyEvent(sourceTag: String, metaState: Int, scancode: RdpScancode, isDown: Boolean) {
    val modPrefix = buildString {
      if (ModifierFamily.CTRL.isPressed(metaState) && scancode.code != 0x1D) append("Ctrl+")
      if (ModifierFamily.ALT.isPressed(metaState) && scancode.code != 0x38) append("Alt+")
      if (ModifierFamily.SHIFT.isPressed(metaState) && scancode.code != 0x2A && scancode.code != 0x36) append("Shift+")
      if (ModifierFamily.META.isPressed(metaState) && scancode.code != 0x5B && scancode.code != 0x5C) append("Win+")
    }
    val actionLabel = if (isDown) "DOWN" else "UP"
    val extSuffix = if (scancode.extended) " E0" else ""
    recordEvent(
      "[$sourceTag] $modPrefix${scancode.label} ($actionLabel, 0x${scancode.code.toString(16).uppercase()}$extSuffix)"
    )
  }

  fun releaseAllModifiers() {
    val toRelease: List<RdpScancode>
    val engine: RdpEngine?
    synchronized(lock) {
      toRelease = heldKeys.values.toList()
      heldKeys.clear()
      heldKeyDeviceIds.clear()
      syntheticModifiers.clear()
      pendingCtrlAltRelease = false
      engine = activeEngine
    }
    if (engine != null) {
      toRelease.reversed().forEach { scancode ->
        engine.sendKey(scancode, isDown = false)
      }
    }
  }

  fun recordEvent(line: String) {
    synchronized(lock) {
      val updated = (listOf(line) + _recentInputEvents.value).take(MAX_LOG_ENTRIES)
      _recentInputEvents.value = updated
    }
  }
}
