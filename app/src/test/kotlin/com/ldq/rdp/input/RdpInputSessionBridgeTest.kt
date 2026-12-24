package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.rdp.CaretFocusState
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.CursorVisualState
import com.ldq.rdp.rdp.RdpEngine
import com.ldq.rdp.rdp.RdpMouseButton
import com.ldq.rdp.rdp.RdpSessionState
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class RdpInputSessionBridgeTest {

  private class RecordingEngine : RdpEngine {
    override val sessionState: StateFlow<RdpSessionState> = MutableStateFlow(RdpSessionState.Idle)
    override val connectionStats: StateFlow<ConnectionStats> = MutableStateFlow(ConnectionStats())
    override val caretState: StateFlow<CaretFocusState> = MutableStateFlow(CaretFocusState())

    val events = mutableListOf<String>()

    override fun connect(profile: ConnectionProfile) = Unit
    override fun disconnect() = Unit
    override fun attachSurface(surface: android.view.Surface?, width: Int, height: Int) = Unit
    override fun detachSurface(ownerSurface: android.view.Surface) = Unit
    override fun setCursorListener(listener: ((CursorVisualState) -> Unit)?) = Unit
    override fun setForeground(foreground: Boolean) = Unit
    override fun updateBitrateCap(targetBitrateMbps: Int, codecMode: CodecMode) = Unit

    override fun sendKey(key: RdpScancode, isDown: Boolean) {
      events.add("${if (isDown) "DOWN" else "UP"}:${key.label}")
    }

    override fun sendText(text: String) {
      events.add("TEXT:$text")
    }

    override fun sendPointerMove(x: Int, y: Int) = Unit
    override fun sendPointerButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) = Unit
    override fun sendPointerScroll(deltaX: Float, deltaY: Float, x: Int, y: Int) = Unit
    override fun syncClipboardToRemote() = Unit

    override fun sendCtrlAltDel() {
      events.add("SPECIAL:CTRL_ALT_DEL")
    }

    override fun sendWinKeyTap() {
      events.add("SPECIAL:WIN_TAP")
    }
  }

  private val attachedEngines = mutableListOf<RecordingEngine>()

  @After
  fun tearDown() {
    RdpInputSessionBridge.configureRepeatForTest()
    attachedEngines.forEach { RdpInputSessionBridge.detachSession(it) }
    attachedEngines.clear()
  }

  private fun attach(engine: RecordingEngine, onEmergencyRelease: () -> Unit = {}) {
    attachedEngines.add(engine)
    RdpInputSessionBridge.attachSession(
      engine = engine,
      interceptKeys = true,
      isWindowFocused = { true },
      onEmergencyRelease = onEmergencyRelease,
    )
    RdpInputSessionBridge.updateWindowFocus(true)
    RdpInputSessionBridge.updateAccessibilityWindowFocus(true)
  }

  @Test
  fun convertsCtrlAltDeleteIntoPrivilegedSasWithoutStuckModifiersOrStrayDeleteUp() {
    val engine = RecordingEngine()
    attach(engine)

    val ctrlMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON
    val ctrlAltMeta = ctrlMeta or KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_ALT_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlAltMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_FORWARD_DEL,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 0,
          metaState = ctrlAltMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    // Held key auto-repeat must not fire duplicate SAS
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_FORWARD_DEL,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 1,
          metaState = ctrlAltMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    // Matching Delete UP must be consumed silently without injecting an orphan Delete UP
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_FORWARD_DEL,
          action = KeyEvent.ACTION_UP,
          metaState = ctrlAltMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )

    assertEquals(
      listOf("DOWN:LCtrl", "DOWN:LAlt", "UP:LAlt", "UP:LCtrl", "SPECIAL:CTRL_ALT_DEL"),
      engine.events,
    )
  }

  @Test
  fun synthesizesMissingModifiersAndRepairsStaleSameDeviceModifiers() {
    val engine = RecordingEngine()
    attach(engine)

    // User started pressing Win before focus settled; only 'R' arrives with META_META_ON.
    val winMeta = KeyEvent.META_META_ON or KeyEvent.META_META_LEFT_ON
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_R,
          action = KeyEvent.ACTION_DOWN,
          metaState = winMeta,
          deviceId = 5,
        ),
        "A11y",
      ),
    )
    // Releasing R while Win was released cleanly releases synthesized LWin too.
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_R,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 5,
        ),
        "A11y",
      ),
    )

    // Physical Ctrl pressed, then UP dropped while focus flickered, then 'A' arrives with metaState=0.
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_RIGHT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_RIGHT_ON,
          deviceId = 5,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_DOWN,
          metaState = 0,
          deviceId = 5,
        ),
        "A11y",
      ),
    )

    assertEquals(
      listOf("DOWN:LWin", "DOWN:R", "UP:R", "UP:LWin", "DOWN:RCtrl", "UP:RCtrl", "DOWN:A"),
      engine.events,
    )
  }

  @Test
  fun keepsCtrlBreakMatchedBetweenDownAndUpEvenIfCtrlReleasesFirst() {
    val engine = RecordingEngine()
    attach(engine)

    val ctrlMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlMeta,
          deviceId = 3,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_BREAK,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlMeta,
          deviceId = 3,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 3,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_BREAK,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 3,
        ),
        "A11y",
      ),
    )

    assertEquals(
      listOf("DOWN:LCtrl", "DOWN:Break", "UP:LCtrl", "UP:Break"),
      engine.events,
    )
  }

  @Test
  fun passesThroughRegularSystemShortcutsLikeCtrlShiftEscAndAltTab() {
    val engine = RecordingEngine()
    attach(engine)

    val ctrlShiftMeta =
      KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or
        KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
          deviceId = 9,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlShiftMeta,
          deviceId = 9,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_ESCAPE,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlShiftMeta,
          deviceId = 9,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_ESCAPE,
          action = KeyEvent.ACTION_UP,
          metaState = ctrlShiftMeta,
          deviceId = 9,
        ),
        "A11y",
      ),
    )

    assertEquals(
      listOf("DOWN:LCtrl", "DOWN:LShift", "DOWN:Esc", "UP:Esc"),
      engine.events,
    )
  }

  @Test
  fun triggersEmergencyPointerReleaseOnceAndSuppressesBackspaceUp() {
    var releases = 0
    val engine = RecordingEngine()
    attach(engine) { releases += 1 }

    val chordMeta =
      KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or
        KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON or
        KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
          deviceId = 4,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_DEL,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 0,
          metaState = chordMeta,
          deviceId = 4,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_DEL,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 1,
          metaState = chordMeta,
          deviceId = 4,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_DEL,
          action = KeyEvent.ACTION_UP,
          metaState = chordMeta,
          deviceId = 4,
        ),
        "A11y",
      ),
    )

    assertEquals(1, releases)
    assertEquals(listOf("DOWN:LCtrl", "UP:LCtrl"), engine.events)
  }

  @Test
  fun `solo ctrl plus alt tap triggers release callback cleanly`() {
    val engine = RecordingEngine()
    var releases = 0
    attach(engine) { releases += 1 }
    val ctrlAltMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
          deviceId = 5,
        ),
        "Activity",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_ALT_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlAltMeta,
          deviceId = 5,
        ),
        "Activity",
      ),
    )
    assertEquals(0, releases)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_ALT_LEFT,
          action = KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
          deviceId = 5,
        ),
        "Activity",
      ),
    )
    assertEquals(1, releases)
    assertEquals(listOf("DOWN:LCtrl", "DOWN:LAlt", "UP:LAlt", "UP:LCtrl"), engine.events)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 5,
        ),
        "Activity",
      ),
    )

    assertEquals(1, releases)
    assertEquals(listOf("DOWN:LCtrl", "DOWN:LAlt", "UP:LAlt", "UP:LCtrl"), engine.events)
  }

  @Test
  fun `ctrl plus alt combo with key or pointer or shift does not trigger release`() {
    val engine = RecordingEngine()
    var releases = 0
    attach(engine) { releases += 1 }
    val ctrlAltMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON

    // Ctrl + Alt + L should forward normally and never release pointer capture.
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_CTRL_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_L, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_L, KeyEvent.ACTION_UP, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP, metaState = KeyEvent.META_CTRL_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_UP, metaState = 0, deviceId = 6),
      "Activity",
    )

    // Ctrl + Alt + pointer click should cancel pending release.
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_CTRL_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.notifyPointerInteraction()
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_UP, metaState = KeyEvent.META_ALT_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP, metaState = 0, deviceId = 6),
      "Activity",
    )

    // Ctrl + Alt + Shift without Backspace should not release either.
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_CTRL_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta or KeyEvent.META_SHIFT_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.ACTION_UP, metaState = ctrlAltMeta, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP, metaState = KeyEvent.META_CTRL_ON, deviceId = 6),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_UP, metaState = 0, deviceId = 6),
      "Activity",
    )

    assertEquals(0, releases)
    assertTrue(engine.events.contains("DOWN:L"))
    assertTrue(engine.events.contains("UP:L"))
  }

  @Test
  fun `solo alt then ctrl tap triggers release cleanly`() {
    val engine = RecordingEngine()
    var releases = 0
    attach(engine) { releases += 1 }
    val ctrlAltMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON

    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_ALT_ON, deviceId = 7),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 7),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_UP, metaState = KeyEvent.META_ALT_ON, deviceId = 7),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP, metaState = 0, deviceId = 7),
      "Activity",
    )

    assertEquals(1, releases)
    assertEquals(listOf("DOWN:LAlt", "DOWN:LCtrl", "UP:LCtrl", "UP:LAlt"), engine.events)
  }

  @Test
  fun `stale ctrl without ctrl meta is swept on alt press and does not arm pointer release`() {
    val engine = RecordingEngine()
    var releases = 0
    attach(engine) { releases += 1 }

    // Previous Ctrl press never delivered ACTION_UP.
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(
        keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
        action = KeyEvent.ACTION_DOWN,
        metaState = KeyEvent.META_CTRL_ON,
        deviceId = 7,
      ),
      "Activity",
    )

    // Subsequent Alt+Tab arrives with only ALT meta bit set; stale Ctrl must be released cleanly.
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(
        keyCode = KeyEvent.KEYCODE_ALT_LEFT,
        action = KeyEvent.ACTION_DOWN,
        metaState = KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON,
        deviceId = 7,
      ),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(
        keyCode = KeyEvent.KEYCODE_ALT_LEFT,
        action = KeyEvent.ACTION_UP,
        metaState = 0,
        deviceId = 7,
        isCanceled = true,
      ),
      "Activity",
    )

    assertEquals(0, releases)
    assertEquals(listOf("DOWN:LCtrl", "UP:LCtrl", "DOWN:LAlt", "UP:LAlt"), engine.events)
  }

  @Test
  fun `canceled ctrl alt release still unlocks remote keys without triggering pointer release`() {
    val engine = RecordingEngine()
    var releases = 0
    attach(engine) { releases += 1 }
    val ctrlAltMeta =
      KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON or KeyEvent.META_ALT_ON or KeyEvent.META_ALT_LEFT_ON

    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_CTRL_ON, deviceId = 7),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = ctrlAltMeta, deviceId = 7),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_UP, metaState = KeyEvent.META_CTRL_ON, deviceId = 7, isCanceled = true),
      "Activity",
    )
    RdpInputSessionBridge.handlePhysicalKeyEvent(
      RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.ACTION_UP, metaState = 0, deviceId = 7, isCanceled = true),
      "Activity",
    )

    assertEquals(0, releases)
    assertEquals(listOf("DOWN:LCtrl", "DOWN:LAlt", "UP:LAlt", "UP:LCtrl"), engine.events)
  }

  @Test
  fun `activity physical key while a11y enabled flags bypass until a11y handles event`() {
    val engine = RecordingEngine()
    try {
      RdpInputSessionBridge.setAccessibilityServiceRunning(true)
      attach(engine)
      assertFalse(RdpInputSessionBridge.accessibilityBypassed.value)

      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_ALT_LEFT, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_ALT_ON, deviceId = 135),
        "Activity",
      )
      assertTrue(RdpInputSessionBridge.accessibilityBypassed.value)

      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_TAB, KeyEvent.ACTION_DOWN, metaState = KeyEvent.META_ALT_ON, deviceId = 135),
        "A11y",
      )
      assertFalse(RdpInputSessionBridge.accessibilityBypassed.value)
    } finally {
      RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    }
  }

  @Test
  fun `ui overlay focus gate lets physical keyboard type locally instead of forwarding to remote desktop`() {
    val engine = RecordingEngine()
    attachedEngines.add(engine)
    var panelExpanded = false
    RdpInputSessionBridge.setAccessibilityServiceRunning(true)
    try {
      RdpInputSessionBridge.attachSession(
        engine = engine,
        interceptKeys = true,
        isWindowFocused = { !panelExpanded },
        onEmergencyRelease = {},
      )
      RdpInputSessionBridge.updateWindowFocus(true)
      RdpInputSessionBridge.updateAccessibilityWindowFocus(true)

      assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())

      // Expanding the control panel must stop both A11y and Activity interception so local TextFields receive typing.
      panelExpanded = true
      assertFalse(RdpInputSessionBridge.shouldAccessibilityIntercept())
      assertFalse(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_DOWN, deviceId = 7),
          "Activity",
        ),
      )
      assertFalse(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_UP, deviceId = 7),
          "Activity",
        ),
      )
      assertTrue(engine.events.isEmpty())
      assertFalse(RdpInputSessionBridge.accessibilityBypassed.value)

      // Collapsing the control panel resumes forwarding physical keyboard events to the remote host.
      panelExpanded = false
      assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_DOWN, deviceId = 7),
          "A11y",
        ),
      )
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_UP, deviceId = 7),
          "A11y",
        ),
      )
      assertEquals(listOf("DOWN:A", "UP:A"), engine.events)
    } finally {
      RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    }
  }

  @Test
  fun `viewOnly mode releases held keys disables interception and blocks physical keyboard events`() {
    val engine = RecordingEngine()
    attachedEngines.add(engine)
    RdpInputSessionBridge.setAccessibilityServiceRunning(true)
    try {
      attach(engine)
      assertTrue(RdpInputSessionBridge.hasActiveInterceptSession())
      assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())

      // Press a key before enabling view-only to verify held keys are released on lock.
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_DOWN, deviceId = 9),
          "A11y",
        ),
      )

      RdpInputSessionBridge.setViewOnlyMode(true)
      assertTrue(RdpInputSessionBridge.isViewOnlyMode())
      assertFalse(RdpInputSessionBridge.hasActiveInterceptSession())
      assertFalse(RdpInputSessionBridge.shouldAccessibilityIntercept())
      assertEquals(listOf("DOWN:A", "UP:A"), engine.events)

      // Subsequent physical key presses/releases must not reach the remote engine.
      assertFalse(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_A, KeyEvent.ACTION_UP, deviceId = 9),
          "Activity",
        ),
      )
      assertFalse(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_B, KeyEvent.ACTION_DOWN, deviceId = 9),
          "Activity",
        ),
      )
      assertFalse(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_B, KeyEvent.ACTION_UP, deviceId = 9),
          "Activity",
        ),
      )
      assertEquals(listOf("DOWN:A", "UP:A"), engine.events)

      // Disabling view-only restores keyboard interception and forwarding.
      RdpInputSessionBridge.setViewOnlyMode(false)
      assertFalse(RdpInputSessionBridge.isViewOnlyMode())
      assertTrue(RdpInputSessionBridge.hasActiveInterceptSession())
      assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(KeyEvent.KEYCODE_C, KeyEvent.ACTION_DOWN, deviceId = 9),
          "A11y",
        ),
      )
      assertEquals(listOf("DOWN:A", "UP:A", "DOWN:C"), engine.events)
    } finally {
      RdpInputSessionBridge.setViewOnlyMode(false)
      RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    }
  }

  @Test
  fun `switching attachSession releases held keys on prior engine before routing to new engine`() {
    val engineA = RecordingEngine()
    val engineB = RecordingEngine()
    attachedEngines.add(engineA)
    attachedEngines.add(engineB)
    RdpInputSessionBridge.setAccessibilityServiceRunning(true)
    try {
      attach(engineA)
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(
            keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
            action = KeyEvent.ACTION_DOWN,
            metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
            deviceId = 11,
          ),
          "A11y",
        ),
      )
      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(
            keyCode = KeyEvent.KEYCODE_A,
            action = KeyEvent.ACTION_DOWN,
            metaState = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON,
            deviceId = 11,
          ),
          "A11y",
        ),
      )

      attach(engineB)
      assertTrue(
        "Prior engine should release held keys on session switch: ${engineA.events}",
        engineA.events.containsAll(listOf("DOWN:LCtrl", "DOWN:A", "UP:A", "UP:LCtrl")),
      )
      assertTrue("New engine should start clean without leaked releases: ${engineB.events}", engineB.events.isEmpty())

      assertTrue(
        RdpInputSessionBridge.handlePhysicalKeyEvent(
          RdpInputSessionBridge.PhysicalKeyInput(
            keyCode = KeyEvent.KEYCODE_B,
            action = KeyEvent.ACTION_DOWN,
            deviceId = 11,
          ),
          "A11y",
        ),
      )
      assertEquals(listOf("DOWN:B"), engineB.events)
    } finally {
      RdpInputSessionBridge.setAccessibilityServiceRunning(false)
    }
  }

  private class FakeRepeatScheduler : RdpInputSessionBridge.RepeatScheduler {
    private data class ScheduledTask(
      val triggerAtMs: Long,
      val action: Runnable,
      var cancelled: Boolean = false,
    )

    private var nowMs: Long = 0L
    private val tasks = mutableListOf<ScheduledTask>()

    override fun schedule(delayMs: Long, action: Runnable): RdpInputSessionBridge.RepeatTaskHandle {
      val task = ScheduledTask(triggerAtMs = nowMs + delayMs, action = action)
      tasks.add(task)
      return object : RdpInputSessionBridge.RepeatTaskHandle {
        override fun cancel() {
          task.cancelled = true
        }
      }
    }

    fun advanceBy(deltaMs: Long) {
      val targetMs = nowMs + deltaMs
      while (true) {
        val next = tasks
          .filter { !it.cancelled && it.triggerAtMs <= targetMs }
          .minByOrNull { it.triggerAtMs }
          ?: break
        tasks.remove(next)
        nowMs = next.triggerAtMs
        next.action.run()
      }
      nowMs = targetMs
    }

    fun pendingCount(): Int = tasks.count { !it.cancelled }
  }

  @Test
  fun `synthesizes key repeat ticks for held A11y non-modifier keys until key up`() {
    val scheduler = FakeRepeatScheduler()
    RdpInputSessionBridge.configureRepeatForTest(
      scheduler = scheduler,
      a11yInitialDelayMs = 400L,
      fallbackInitialDelayMs = 650L,
      intervalMs = 50L,
    )
    val engine = RecordingEngine()
    attach(engine)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_DOWN,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(listOf("DOWN:A"), engine.events)

    scheduler.advanceBy(399L)
    assertEquals(listOf("DOWN:A"), engine.events)

    scheduler.advanceBy(1L)
    assertEquals(listOf("DOWN:A", "DOWN:A"), engine.events)

    scheduler.advanceBy(150L)
    assertEquals(listOf("DOWN:A", "DOWN:A", "DOWN:A", "DOWN:A", "DOWN:A"), engine.events)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_UP,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(0, scheduler.pendingCount())

    scheduler.advanceBy(500L)
    assertEquals(listOf("DOWN:A", "DOWN:A", "DOWN:A", "DOWN:A", "DOWN:A", "UP:A"), engine.events)
  }

  @Test
  fun `does not repeat modifier or lock keys and keeps held modifier while chord key repeats`() {
    val scheduler = FakeRepeatScheduler()
    RdpInputSessionBridge.configureRepeatForTest(
      scheduler = scheduler,
      a11yInitialDelayMs = 400L,
      fallbackInitialDelayMs = 650L,
      intervalMs = 50L,
    )
    val engine = RecordingEngine()
    attach(engine)

    val ctrlMeta = KeyEvent.META_CTRL_ON or KeyEvent.META_CTRL_LEFT_ON
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(0, scheduler.pendingCount())
    scheduler.advanceBy(1000L)
    assertEquals(listOf("DOWN:LCtrl"), engine.events)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_Z,
          action = KeyEvent.ACTION_DOWN,
          metaState = ctrlMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    scheduler.advanceBy(450L)
    assertEquals(listOf("DOWN:LCtrl", "DOWN:Z", "DOWN:Z", "DOWN:Z"), engine.events)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_Z,
          action = KeyEvent.ACTION_UP,
          metaState = ctrlMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_LEFT,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CAPS_LOCK,
          action = KeyEvent.ACTION_DOWN,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(0, scheduler.pendingCount())
  }

  @Test
  fun `native repeat events cancel software fallback without duplicate ticks`() {
    val scheduler = FakeRepeatScheduler()
    RdpInputSessionBridge.configureRepeatForTest(
      scheduler = scheduler,
      a11yInitialDelayMs = 400L,
      fallbackInitialDelayMs = 650L,
      intervalMs = 50L,
    )
    val engine = RecordingEngine()
    attach(engine)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_B,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 0,
          deviceId = 7,
        ),
        "Activity",
      ),
    )
    assertEquals(1, scheduler.pendingCount())

    scheduler.advanceBy(450L)
    assertEquals(listOf("DOWN:B"), engine.events)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_B,
          action = KeyEvent.ACTION_DOWN,
          repeatCount = 1,
          deviceId = 7,
        ),
        "Activity",
      ),
    )
    assertEquals(0, scheduler.pendingCount())

    scheduler.advanceBy(500L)
    assertEquals(listOf("DOWN:B", "DOWN:B"), engine.events)
  }

  @Test
  fun `window focus loss stops repeating and releases held key`() {
    val scheduler = FakeRepeatScheduler()
    RdpInputSessionBridge.configureRepeatForTest(
      scheduler = scheduler,
      a11yInitialDelayMs = 400L,
      fallbackInitialDelayMs = 650L,
      intervalMs = 50L,
    )
    val engine = RecordingEngine()
    attach(engine)

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_DOWN,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    scheduler.advanceBy(400L)
    assertEquals(listOf("DOWN:A", "DOWN:A"), engine.events)

    RdpInputSessionBridge.updateWindowFocus(false)
    assertEquals(0, scheduler.pendingCount())
    assertEquals(listOf("DOWN:A", "DOWN:A", "UP:A"), engine.events)

    scheduler.advanceBy(500L)
    assertEquals(listOf("DOWN:A", "DOWN:A", "UP:A"), engine.events)
  }

  @Test
  fun `stale sink focus loss and detach do not break newly attached engine intercept`() {
    val terminalEvents = mutableListOf<String>()
    val terminalSink = object : RdpInputSessionBridge.InputSink {
      override fun sendKey(scancode: com.ldq.rdp.input.RdpScancode, isDown: Boolean) {
        terminalEvents += "${if (isDown) "DOWN" else "UP"}:${scancode.label}"
      }
    }
    RdpInputSessionBridge.attachSink(
      sink = terminalSink,
      interceptKeys = true,
      isWindowFocused = { true },
      onEmergencyRelease = {},
    )
    RdpInputSessionBridge.updateWindowFocusForSink(terminalSink, true)

    val engine = RecordingEngine()
    attach(engine)
    assertTrue(RdpInputSessionBridge.isEngineAttached(engine))
    assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())

    // Simulate outgoing MainActivity / Terminal losing focus or disposing AFTER RemoteSessionActivity attached
    RdpInputSessionBridge.updateWindowFocusForSink(terminalSink, false)
    RdpInputSessionBridge.setInterceptSystemKeysForSink(terminalSink, false)
    RdpInputSessionBridge.detachSink(terminalSink)

    assertTrue(RdpInputSessionBridge.isEngineAttached(engine))
    assertTrue(RdpInputSessionBridge.hasActiveInterceptSession())
    assertTrue(RdpInputSessionBridge.shouldAccessibilityIntercept())

    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_B,
          action = KeyEvent.ACTION_DOWN,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_B,
          action = KeyEvent.ACTION_UP,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(listOf("DOWN:B", "UP:B"), engine.events)
    assertEquals(emptyList<String>(), terminalEvents)
  }

  @Test
  fun `releases synthetic left modifier when real right modifier presses or releases`() {
    val engine = RecordingEngine()
    attach(engine)

    // Case 1: 'A' arrives first with generic META_SHIFT_ON -> synthesizes LShift.
    // Then physical RShift DOWN arrives -> presses RShift first, releases stale synthetic LShift immediately.
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_SHIFT_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_RIGHT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_RIGHT_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_A,
          action = KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_RIGHT_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_RIGHT,
          action = KeyEvent.ACTION_UP,
          metaState = 0,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(
      listOf("DOWN:LShift", "DOWN:A", "DOWN:RShift", "UP:LShift", "UP:A", "UP:RShift"),
      engine.events,
    )

    // Case 2: RShift DOWN was missed; RShift UP arrives even with stale META_SHIFT_ON still set.
    engine.events.clear()
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_C,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_CTRL_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_C,
          action = KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_CTRL_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_CTRL_RIGHT,
          action = KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_CTRL_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(
      listOf("DOWN:LCtrl", "DOWN:C", "UP:C", "UP:RCtrl", "UP:LCtrl"),
      engine.events,
    )
  }

  @Test
  fun `releasing one physical shift keeps the other physical shift held`() {
    val engine = RecordingEngine()
    attach(engine)

    val shiftMeta = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON or KeyEvent.META_SHIFT_RIGHT_ON
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_LEFT,
          action = KeyEvent.ACTION_DOWN,
          metaState = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_RIGHT,
          action = KeyEvent.ACTION_DOWN,
          metaState = shiftMeta,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertTrue(
      RdpInputSessionBridge.handlePhysicalKeyEvent(
        RdpInputSessionBridge.PhysicalKeyInput(
          keyCode = KeyEvent.KEYCODE_SHIFT_RIGHT,
          action = KeyEvent.ACTION_UP,
          metaState = KeyEvent.META_SHIFT_ON or KeyEvent.META_SHIFT_LEFT_ON,
          deviceId = 7,
        ),
        "A11y",
      ),
    )
    assertEquals(listOf("DOWN:LShift", "DOWN:RShift", "UP:RShift"), engine.events)
  }
}
