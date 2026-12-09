package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.ui.session.PcKeyboardLayoutVariant
import com.ldq.rdp.ui.session.resolvePcKeyboardLayoutVariant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VirtualPcKeyboardControllerTest {
  private data class SentKeyEvent(
    val code: Int,
    val extended: Boolean,
    val isDown: Boolean,
    val numLockOn: Boolean? = null,
  )

  private class FakeClock(var nowMs: Long = 1_000L) {
    fun advance(ms: Long) {
      nowMs += ms
    }
  }

  private fun hw(keyCode: Int): PcKeyTarget =
    PcKeyTarget.hardware(WindowsScancodeMap.fromAndroidKeyCode(keyCode)!!)

  @Test
  fun emitsZeroLatencyDownRepeatTicksAndBalancedUpForRegularKeys() {
    val sent = mutableListOf<SentKeyEvent>()
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num -> sent.add(SentKeyEvent(sc.code, sc.extended, down, num)) },
    )

    val wToken = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_W))
    assertEquals(listOf(SentKeyEvent(0x11, false, true)), sent)
    assertTrue(controller.currentState().isPressed(0x11))

    assertTrue(controller.onKeyRepeatTick(wToken))
    assertTrue(controller.onKeyRepeatTick(wToken))
    assertEquals(3, sent.size)
    assertTrue(sent.all { it.isDown && it.code == 0x11 })

    controller.onKeyPointerUp(wToken)
    assertFalse(controller.currentState().isPressed(0x11))
    assertEquals(SentKeyEvent(0x11, false, false), sent.last())

    // Lock / PrtSc / Pause keys do not emit repeat ticks when held.
    sent.clear()
    val capsToken = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CAPS_LOCK))
    assertFalse(controller.onKeyRepeatTick(capsToken))
    controller.onKeyPointerUp(capsToken)
    assertEquals(listOf(SentKeyEvent(0x3A, false, true), SentKeyEvent(0x3A, false, false)), sent)
  }

  @Test
  fun oneShotAndDoubleTapLockModifierTransitionsAndRolloverWorkCleanly() {
    val clock = FakeClock(1_000L)
    val sent = mutableListOf<SentKeyEvent>()
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num -> sent.add(SentKeyEvent(sc.code, sc.extended, down, num)) },
      clockMs = { clock.nowMs },
    )

    // 1. Quick tap (<300ms) Shift -> enters ONE_SHOT, keeping Shift down on remote.
    val s1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    clock.advance(80L)
    controller.onKeyPointerUp(s1)
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x2A))
    assertTrue(controller.currentState().isShiftEffective)
    assertEquals(listOf(SentKeyEvent(0x2A, false, true)), sent)

    // 2. Fast rollover typing: H down -> e down -> H up -> e up releases Shift BEFORE 'e' down.
    sent.clear()
    val hTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_H))
    val eTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_E))
    controller.onKeyPointerUp(hTok)
    controller.onKeyPointerUp(eTok)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x2A))
    assertFalse(controller.currentState().isShiftEffective)
    assertEquals(
      listOf(
        SentKeyEvent(0x23, false, true),  // H down (while Shift still down)
        SentKeyEvent(0x2A, false, false), // LShift up BEFORE e down
        SentKeyEvent(0x12, false, true),  // e down
        SentKeyEvent(0x23, false, false), // H up
        SentKeyEvent(0x12, false, false), // e up
      ),
      sent,
    )

    // 3. Rapid double-tap (<350ms) Alt -> promotes to LOCKED, stays active across multiple Tab taps.
    sent.clear()
    val a1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(a1)
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x38))

    clock.advance(120L)
    val a2 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(a2)
    assertEquals(PcModifierLatchState.LOCKED, controller.currentState().modifierState(0x38))

    val t1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_TAB))
    controller.onKeyPointerUp(t1)
    val t2 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_TAB))
    controller.onKeyPointerUp(t2)
    assertEquals(PcModifierLatchState.LOCKED, controller.currentState().modifierState(0x38))

    // Next tap on Alt unlocks back to IDLE and sends Alt Up.
    clock.advance(100L)
    val a3 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(50L)
    controller.onKeyPointerUp(a3)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x38))
    assertEquals(
      listOf(
        SentKeyEvent(0x38, false, true),  // LAlt down
        SentKeyEvent(0x0F, false, true),  // Tab down
        SentKeyEvent(0x0F, false, false), // Tab up
        SentKeyEvent(0x0F, false, true),  // Tab down
        SentKeyEvent(0x0F, false, false), // Tab up
        SentKeyEvent(0x38, false, false), // LAlt up on unlock
      ),
      sent,
    )

    // 4. Slow second tap (>=350ms) cancels ONE_SHOT back to IDLE instead of locking.
    sent.clear()
    val c1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(c1)
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x1D))

    clock.advance(400L)
    val c2 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(c2)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(listOf(SentKeyEvent(0x1D, false, true), SentKeyEvent(0x1D, false, false)), sent)
  }

  @Test
  fun physicalHoldChordsAndLongModifierHoldsReleaseWithoutSticking() {
    val clock = FakeClock(2_000L)
    val sent = mutableListOf<SentKeyEvent>()
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num -> sent.add(SentKeyEvent(sc.code, sc.extended, down, num)) },
      clockMs = { clock.nowMs },
    )

    // Two-finger physical chord even within 80ms releases Ctrl cleanly without entering ONE_SHOT.
    val ctrlTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(30L)
    val cTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_C))
    clock.advance(30L)
    controller.onKeyPointerUp(cTok)
    clock.advance(20L)
    controller.onKeyPointerUp(ctrlTok)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(
      listOf(
        SentKeyEvent(0x1D, false, true),
        SentKeyEvent(0x2E, false, true),
        SentKeyEvent(0x2E, false, false),
        SentKeyEvent(0x1D, false, false),
      ),
      sent,
    )

    // Long bare physical hold (>=300ms) releases cleanly without entering ONE_SHOT.
    sent.clear()
    val winTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_META_LEFT))
    clock.advance(360L)
    controller.onKeyPointerUp(winTok)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x5B, true))
    assertEquals(
      listOf(
        SentKeyEvent(0x5B, true, true),
        SentKeyEvent(0x5B, true, false),
      ),
      sent,
    )

    // Sequential multi-modifier ONE_SHOT (Ctrl + Shift + Esc) retains both until Esc finishes.
    sent.clear()
    val sCtrl = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(50L)
    controller.onKeyPointerUp(sCtrl)
    val sShift = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    clock.advance(50L)
    controller.onKeyPointerUp(sShift)
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x2A))

    val escTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ESCAPE))
    controller.onKeyPointerUp(escTok)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x2A))
    assertEquals(
      listOf(
        SentKeyEvent(0x1D, false, true),
        SentKeyEvent(0x2A, false, true),
        SentKeyEvent(0x01, false, true),
        SentKeyEvent(0x01, false, false),
        SentKeyEvent(0x1D, false, false),
        SentKeyEvent(0x2A, false, false),
      ),
      sent,
    )
  }

  @Test
  fun triggersCtrlAltDelPauseBreakNumLockSyncPointerChordsAndReleaseAll() {
    val clock = FakeClock(3_000L)
    val sent = mutableListOf<SentKeyEvent>()
    val sentVks = mutableListOf<Pair<Int, Boolean>>()
    var cadCount = 0
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num ->
        sent.add(SentKeyEvent(sc.code, sc.extended, down, num))
        sentVks.add(sc.vkCode to down)
      },
      onCtrlAltDel = { cadCount++ },
      clockMs = { clock.nowMs },
    )

    // Pause/Break without Ctrl sends PAUSE_SCANCODE, and with Ctrl active sends CTRL_BREAK_SCANCODE.
    val pauseTok = controller.onKeyPointerDown(PcKeyTarget.pauseBreak())
    controller.onKeyPointerUp(pauseTok)
    assertEquals(
      listOf(
        SentKeyEvent(0x45, false, true, null),
        SentKeyEvent(0x45, false, false, null),
      ),
      sent,
    )
    assertEquals(
      listOf(WindowsScancodeMap.VK_PAUSE to true, WindowsScancodeMap.VK_PAUSE to false),
      sentVks,
    )
    assertTrue(controller.currentState().numLockOn) // Pause must never toggle NumLock LED.

    sent.clear()
    sentVks.clear()
    val ctrlTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    val breakTok = controller.onKeyPointerDown(PcKeyTarget.pauseBreak())
    controller.onKeyPointerUp(breakTok)
    controller.onKeyPointerUp(ctrlTok)
    assertTrue(sent.any { it.code == 0x46 && it.extended && it.isDown })
    assertTrue((WindowsScancodeMap.VK_CANCEL or WindowsScancodeMap.VK_EXT_KEY) to true in sentVks)

    // Ctrl (one-shot) + Alt (one-shot) + Delete -> invokes onCtrlAltDel and clears modifiers.
    sent.clear()
    val c1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(40L)
    controller.onKeyPointerUp(c1)
    val a1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(40L)
    controller.onKeyPointerUp(a1)
    val delTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_FORWARD_DEL))
    assertEquals(-1L, delTok)
    assertEquals(1, cadCount)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x38))

    // Pointer button consumes ONE_SHOT modifier on button UP without disturbing LOCKED modifier.
    sent.clear()
    val cOne = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    clock.advance(40L)
    controller.onKeyPointerUp(cOne)
    val sLock1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    clock.advance(40L)
    controller.onKeyPointerUp(sLock1)
    clock.advance(60L)
    val sLock2 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    clock.advance(40L)
    controller.onKeyPointerUp(sLock2)
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.LOCKED, controller.currentState().modifierState(0x2A))

    controller.onPointerButtonDown()
    assertEquals(PcModifierLatchState.ONE_SHOT, controller.currentState().modifierState(0x1D))
    controller.onPointerButtonUp()
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.LOCKED, controller.currentState().modifierState(0x2A))

    // NumLock toggle updates numLockOn and passes numLockOn to numpad digit keys.
    sent.clear()
    assertTrue(controller.currentState().numLockOn)
    val n7Down = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_NUMPAD_7))
    assertEquals(true, sent.last().numLockOn)
    controller.onKeyPointerUp(n7Down)

    val numTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_NUM_LOCK))
    controller.onKeyPointerUp(numTok)
    assertFalse(controller.currentState().numLockOn)
    val n7Off = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_NUMPAD_7))
    assertEquals(false, sent.last().numLockOn)
    controller.onKeyPointerUp(n7Off)

    // releaseAll releases all held + locked scancodes cleanly with balanced KeyUp events.
    val aHold = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_A))
    assertTrue(aHold > 0L)
    sent.clear()
    controller.releaseAll()
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x2A))
    assertFalse(controller.currentState().isPressed(0x1E))
    assertEquals(setOf(0x2A, 0x1E), sent.filter { !it.isDown }.map { it.code }.toSet())
    assertTrue(sent.all { !it.isDown })
  }

  @Test
  fun resolvesTargetModePanPhaseAndPortraitExpandedVariants() {
    assertEquals(
      ActiveScreenKeyboardMode.SYSTEM_IME,
      resolveTargetScreenKeyboardMode(isAndroidHost = true, preferred = PreferredScreenKeyboard.PC),
    )
    assertEquals(
      ActiveScreenKeyboardMode.PC_KEYBOARD,
      resolveTargetScreenKeyboardMode(isAndroidHost = false, preferred = PreferredScreenKeyboard.PC),
    )
    assertEquals(
      ActiveScreenKeyboardMode.SYSTEM_IME,
      resolveTargetScreenKeyboardMode(isAndroidHost = false, preferred = PreferredScreenKeyboard.SYSTEM),
    )
    assertEquals(PreferredScreenKeyboard.SYSTEM, PreferredScreenKeyboard.fromStorage(null))
    assertEquals(PreferredScreenKeyboard.PC, PreferredScreenKeyboard.fromStorage("pc"))

    val idleIme = ImeViewportPanCalculator.resolveImeInsetsPhase(0f, 0f, 0f, 0f, 0f)
    val pcPhase = resolveEffectiveKeyboardPanPhase(
      imePhase = idleIme,
      imeVisible = false,
      imeAccessoryBarHeightPx = 120f,
      pcKeyboardEngaged = true,
      pcKeyboardHeightPx = 840f,
      pcKeyboardRevealProgress = 0.5f,
    )
    assertEquals(840f, pcPhase.fullBottomPx, 0.01f)
    assertEquals(0f, pcPhase.extraBarHeightPx, 0.01f)
    assertEquals(0.5f, pcPhase.progress, 0.01f)
    assertTrue(pcPhase.isOpening)
    assertFalse(pcPhase.isClosing)
    assertTrue(pcPhase.isAnimating)
    assertTrue(pcPhase.isVisible)

    assertEquals(
      PcKeyboardLayoutVariant.PORTRAIT_COMPACT_PAGED,
      resolvePcKeyboardLayoutVariant(availableWidthDp = 390f, portraitExpanded = false),
    )
    assertEquals(
      PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK,
      resolvePcKeyboardLayoutVariant(availableWidthDp = 390f, portraitExpanded = true),
    )
    assertEquals(
      PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK,
      resolvePcKeyboardLayoutVariant(availableWidthDp = 760f, portraitExpanded = false),
    )
    assertEquals(
      PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD,
      resolvePcKeyboardLayoutVariant(availableWidthDp = 1024f, portraitExpanded = false),
    )
  }
}
