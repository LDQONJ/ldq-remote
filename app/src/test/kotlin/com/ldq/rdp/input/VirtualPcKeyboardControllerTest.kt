package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.ui.session.CompactPortraitLeadAction
import com.ldq.rdp.ui.session.PcDualSymbolCapLayout
import com.ldq.rdp.ui.session.PcKeyboardExpandedTab
import com.ldq.rdp.ui.session.PcKeyboardLayoutVariant
import com.ldq.rdp.ui.session.PcKeyboardPortraitTab
import com.ldq.rdp.ui.session.resolveCompactPortraitLeadSpec
import com.ldq.rdp.ui.session.resolveExpandedPortraitLeadSpec
import com.ldq.rdp.ui.session.resolvePcDualSymbolCapLayout
import com.ldq.rdp.ui.session.resolvePcKeyboardLayoutVariant
import com.ldq.rdp.ui.session.resolvePcKeyboardSizing
import com.ldq.rdp.ui.session.resolveRemoteImeBadgeLabel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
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
  fun modifiersReleaseImmediatelyOnTapWithoutStickyOneShotOrDoubleTapLatch() {
    val clock = FakeClock(1_000L)
    val sent = mutableListOf<SentKeyEvent>()
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num -> sent.add(SentKeyEvent(sc.code, sc.extended, down, num)) },
      clockMs = { clock.nowMs },
    )

    // 1. Quick tap (<300ms) Shift sends immediate Down and immediate Up on release (no ONE_SHOT).
    val s1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x2A))
    assertTrue(controller.currentState().isShiftEffective)
    clock.advance(80L)
    controller.onKeyPointerUp(s1)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x2A))
    assertFalse(controller.currentState().isShiftEffective)
    assertEquals(
      listOf(
        SentKeyEvent(0x2A, false, true),
        SentKeyEvent(0x2A, false, false),
      ),
      sent,
    )

    // 2. Subsequent regular keys do not receive a sticky Shift modifier.
    sent.clear()
    val hTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_H))
    controller.onKeyPointerUp(hTok)
    assertEquals(
      listOf(
        SentKeyEvent(0x23, false, true),
        SentKeyEvent(0x23, false, false),
      ),
      sent,
    )

    // 3. Rapid double-tap Alt does NOT lock; each tap produces an independent Down+Up.
    sent.clear()
    val a1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(a1)
    clock.advance(100L)
    val a2 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    clock.advance(60L)
    controller.onKeyPointerUp(a2)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x38))
    assertEquals(
      listOf(
        SentKeyEvent(0x38, false, true),
        SentKeyEvent(0x38, false, false),
        SentKeyEvent(0x38, false, true),
        SentKeyEvent(0x38, false, false),
      ),
      sent,
    )

    // 4. Single tap on Win or Ctrl is just a clean single press.
    sent.clear()
    val w1 = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_META_LEFT))
    clock.advance(50L)
    controller.onKeyPointerUp(w1)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x5B, true))
    assertEquals(
      listOf(
        SentKeyEvent(0x5B, true, true),
        SentKeyEvent(0x5B, true, false),
      ),
      sent,
    )
  }

  @Test
  fun simultaneousMultiFingerModifierHoldsProducePhysicalChordsAndReleaseCleanly() {
    val clock = FakeClock(2_000L)
    val sent = mutableListOf<SentKeyEvent>()
    val controller = VirtualPcKeyboardController(
      sendKey = { sc, down, num -> sent.add(SentKeyEvent(sc.code, sc.extended, down, num)) },
      clockMs = { clock.nowMs },
    )

    // Hold Ctrl + tap C -> physical Ctrl+C chord.
    val ctrlTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x1D))
    clock.advance(30L)
    val cTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_C))
    clock.advance(30L)
    controller.onKeyPointerUp(cTok)
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x1D))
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

    // Hold Ctrl + Shift + tap Esc -> physical Ctrl+Shift+Esc chord until released.
    sent.clear()
    val hCtrl = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    val hShift = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x2A))

    val escTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ESCAPE))
    controller.onKeyPointerUp(escTok)
    controller.onKeyPointerUp(hShift)
    controller.onKeyPointerUp(hCtrl)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x2A))
    assertEquals(
      listOf(
        SentKeyEvent(0x1D, false, true),
        SentKeyEvent(0x2A, false, true),
        SentKeyEvent(0x01, false, true),
        SentKeyEvent(0x01, false, false),
        SentKeyEvent(0x2A, false, false),
        SentKeyEvent(0x1D, false, false),
      ),
      sent,
    )
  }

  @Test
  fun triggersCtrlAltDelPauseBreakLockTogglesPointerChordsAndReleaseAll() {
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

    // Pause/Break without Ctrl sends PAUSE_SCANCODE, and with Ctrl held sends CTRL_BREAK_SCANCODE.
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

    // Simultaneously holding Ctrl + Alt + pressing Delete -> invokes onCtrlAltDel and clears modifiers.
    sent.clear()
    val cHold = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    val aHold = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_ALT_LEFT))
    val delTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_FORWARD_DEL))
    assertEquals(-1L, delTok)
    assertEquals(1, cadCount)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x38))
    controller.onKeyPointerUp(aHold)
    controller.onKeyPointerUp(cHold)

    // Holding physical Ctrl across pointer click keeps Ctrl HELD until finger lifts.
    sent.clear()
    val cClick = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CTRL_LEFT))
    controller.onPointerButtonDown()
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x1D))
    controller.onPointerButtonUp()
    assertEquals(PcModifierLatchState.HELD, controller.currentState().modifierState(0x1D))
    controller.onKeyPointerUp(cClick)
    assertEquals(PcModifierLatchState.IDLE, controller.currentState().modifierState(0x1D))

    // Lock keys (CapsLock, NumLock, ScrollLock) retain their toggle behavior.
    assertFalse(controller.currentState().capsLockOn)
    val capsTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_CAPS_LOCK))
    controller.onKeyPointerUp(capsTok)
    assertTrue(controller.currentState().capsLockOn)

    assertFalse(controller.currentState().scrollLockOn)
    val scrTok = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SCROLL_LOCK))
    controller.onKeyPointerUp(scrTok)
    assertTrue(controller.currentState().scrollLockOn)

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

    // releaseAll releases all held modifiers and keys cleanly with balanced KeyUp events.
    val sHold = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_SHIFT_LEFT))
    val aKeyHold = controller.onKeyPointerDown(hw(KeyEvent.KEYCODE_A))
    assertTrue(sHold > 0L && aKeyHold > 0L)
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

    assertEquals(
      PcDualSymbolCapLayout.CENTER_WITH_TOP_END_SUB,
      resolvePcDualSymbolCapLayout(rowHeightDp = 27f, compactHorizontal = false, isDigitKey = false),
    )
    assertEquals(
      PcDualSymbolCapLayout.CENTER_WITH_TOP_END_SUB,
      resolvePcDualSymbolCapLayout(rowHeightDp = 30f, compactHorizontal = false, isDigitKey = false),
    )
    assertEquals(
      PcDualSymbolCapLayout.STACKED_COLUMN,
      resolvePcDualSymbolCapLayout(rowHeightDp = 44f, compactHorizontal = false, isDigitKey = false),
    )
    assertEquals(
      PcDualSymbolCapLayout.CENTER_WITH_TOP_END_SUB,
      resolvePcDualSymbolCapLayout(rowHeightDp = 44f, compactHorizontal = false, isDigitKey = true),
    )

    // Phone portrait expanded keeps compact row heights unchanged.
    val phonePortraitExpanded = resolvePcKeyboardSizing(
      availWidthDp = 382f,
      screenHeightDp = 844,
      smallestScreenWidthDp = 390,
      layoutVariant = PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK,
      includeTopUtilityStrip = true,
    )
    assertFalse(phonePortraitExpanded.isTabletSized)
    assertEquals(32f, phonePortraitExpanded.fRowHeight, 0.01f)
    assertEquals(36f, phonePortraitExpanded.mainRowHeight, 0.01f)

    // Phone landscape stays short so it doesn't cover the remote viewport.
    val phoneLandscape = resolvePcKeyboardSizing(
      availWidthDp = 832f,
      screenHeightDp = 390,
      smallestScreenWidthDp = 390,
      layoutVariant = PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK,
      includeTopUtilityStrip = false,
    )
    assertFalse(phoneLandscape.isTabletSized)
    assertEquals(24f, phoneLandscape.fRowHeight, 0.01f)
    assertEquals(27f, phoneLandscape.mainRowHeight, 0.01f)

    // 11"-12.4" tablet in landscape (e.g. 2800x1752 @ ~2.125 density) rises to ~45% height.
    val tabletLandscape = resolvePcKeyboardSizing(
      availWidthDp = 1302f,
      screenHeightDp = 825,
      smallestScreenWidthDp = 825,
      layoutVariant = PcKeyboardLayoutVariant.FULL_WIDE_WITH_SIDE_NUMPAD,
      includeTopUtilityStrip = false,
    )
    assertTrue(tabletLandscape.isTabletSized)
    assertTrue(tabletLandscape.mainRowHeight >= 50f)
    assertTrue(tabletLandscape.fRowHeight >= 38f)
    val tabletLandscapeTotal = tabletLandscape.ansiTotalHeightDp(includeTopUtilityStrip = false)
    assertEquals(825f * 0.45f, tabletLandscapeTotal, 4f)

    // Same tablet in portrait scales up to ~34% height (~440-460dp) instead of 284dp.
    val tabletPortrait = resolvePcKeyboardSizing(
      availWidthDp = 809f,
      screenHeightDp = 1318,
      smallestScreenWidthDp = 825,
      layoutVariant = PcKeyboardLayoutVariant.FULL_SINGLE_BLOCK,
      includeTopUtilityStrip = false,
    )
    assertTrue(tabletPortrait.isTabletSized)
    assertTrue(tabletPortrait.mainRowHeight >= 60f)
    assertTrue(tabletPortrait.fRowHeight >= 46f)
    val tabletPortraitTotal = tabletPortrait.ansiTotalHeightDp(includeTopUtilityStrip = false)
    assertEquals(1318f * 0.34f, tabletPortraitTotal, 5f)
    // Nav/Numpad tab height matches Main tab body height closely so switching tabs avoids viewport jump.
    val mainBodyHeight = tabletPortrait.ansiMainBodyHeightDp(includeTopUtilityStrip = false)
    val navBodyHeight = tabletPortrait.navNumpadRowHeight * 5f + tabletPortrait.rowGap * 4f
    assertTrue(kotlin.math.abs(mainBodyHeight - navBodyHeight) <= 15f)
  }

  @Test
  fun compactPortraitLeadButtonMergesFullAndMainTabsAndImeBadgeMapsCleanly() {
    val onMain = resolveCompactPortraitLeadSpec(PcKeyboardPortraitTab.MAIN)
    assertEquals("全键盘", onMain.label)
    assertEquals(CompactPortraitLeadAction.EXPAND_FULL, onMain.action)

    for (subTab in listOf(
      PcKeyboardPortraitTab.SYMBOLS,
      PcKeyboardPortraitTab.FUNCTION,
      PcKeyboardPortraitTab.NUMPAD,
    )) {
      val onSub = resolveCompactPortraitLeadSpec(subTab)
      assertEquals("主键盘", onSub.label)
      assertEquals(CompactPortraitLeadAction.RETURN_MAIN, onSub.action)
    }

    val onExpandedMain = resolveExpandedPortraitLeadSpec(PcKeyboardExpandedTab.MAIN)
    assertEquals("小键盘", onExpandedMain.label)
    assertEquals(CompactPortraitLeadAction.COLLAPSE_COMPACT, onExpandedMain.action)

    val onExpandedNav = resolveExpandedPortraitLeadSpec(PcKeyboardExpandedTab.NAV_NUMPAD)
    assertEquals("主键盘", onExpandedNav.label)
    assertEquals(CompactPortraitLeadAction.RETURN_MAIN, onExpandedNav.action)

    assertEquals("中", resolveRemoteImeBadgeLabel(DirectStreamProtocol.HostImeInputMode.CHINESE))
    assertEquals("英", resolveRemoteImeBadgeLabel(DirectStreamProtocol.HostImeInputMode.ENGLISH))
    assertNull(resolveRemoteImeBadgeLabel(DirectStreamProtocol.HostImeInputMode.UNKNOWN))
  }
}
