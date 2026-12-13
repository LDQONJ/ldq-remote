package com.ldq.rdp.input

import android.view.KeyEvent
import com.ldq.rdp.rdp.CaretFocusState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SoftKeyboardHelperTest {
  @Test
  fun sendsPlainUnicodeTextDirectlyWhenNoModifierIsHeld() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    dispatcher.dispatchCommittedText("你好世界abc123", heldOverride = SoftKeyboardHeldModifiers())
    assertTrue(sentKeys.isEmpty())
    assertEquals(listOf("你好世界abc123"), sentTexts)
  }

  @Test
  fun convertsHeldModifierPlusImeAsciiCharWithoutReleasingHeldModifier() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    // Physical Ctrl is already held down on Windows; IME 'c' sends C Down/Up while keeping Ctrl down.
    dispatcher.dispatchCommittedText("c", heldOverride = SoftKeyboardHeldModifiers(ctrl = true))
    assertTrue(sentTexts.isEmpty())
    assertEquals(
      listOf(
        0x2E to true,  // C down
        0x2E to false, // C up
      ),
      sentKeys,
    )

    // Holding Ctrl (without Shift) + uppercase 'Z' temporarily wraps LShift without duplicating Ctrl.
    sentKeys.clear()
    dispatcher.dispatchCommittedText("Z", heldOverride = SoftKeyboardHeldModifiers(ctrl = true))
    assertEquals(
      listOf(
        0x2A to true,  // temp LShift down
        0x2C to true,  // Z down
        0x2C to false, // Z up
        0x2A to false, // temp LShift up
      ),
      sentKeys,
    )

    // If Shift is ALREADY physically held alongside Ctrl, no duplicate LShift down/up is emitted.
    sentKeys.clear()
    dispatcher.dispatchCommittedText("Z", heldOverride = SoftKeyboardHeldModifiers(ctrl = true, shift = true))
    assertEquals(
      listOf(
        0x2C to true,  // Z down
        0x2C to false, // Z up
      ),
      sentKeys,
    )
  }

  @Test
  fun routesVirtualKeyDownUpThroughHeldModifiersCleanly() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = {},
    )

    assertTrue(
      dispatcher.dispatchImeKeyEvent(
        keyCode = KeyEvent.KEYCODE_TAB,
        isDown = true,
        unicodeChar = 0,
        heldOverride = SoftKeyboardHeldModifiers(alt = true),
      ),
    )
    assertTrue(
      dispatcher.dispatchImeKeyEvent(
        keyCode = KeyEvent.KEYCODE_TAB,
        isDown = false,
        unicodeChar = 0,
        heldOverride = SoftKeyboardHeldModifiers(alt = true),
      ),
    )
    assertEquals(
      listOf(
        0x0F to true,  // Tab down (while Alt remains held on remote)
        0x0F to false, // Tab up
      ),
      sentKeys,
    )
  }

  @Test
  fun quickTapAndLongHoldSendPhysicalKeySemanticsForModifiersAndArrows() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val heldStates = mutableListOf<SoftKeyboardHeldModifiers>()
    var haptics = 0
    val controller = AccessoryKeyController(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = {},
      onHeldModifiersChanged = { heldStates.add(it) },
    )

    // 1. Quick tap Win (<65ms) sends atomic LWin Down+Up directly (opens Start Menu; zero sticky).
    val winTap = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_META_LEFT)!!),
    ) { haptics++ }
    controller.completeReleaseOrTap(winTap)
    assertFalse(controller.currentHeldModifiers().hasAny())
    assertEquals(listOf(0x5B to true, 0x5B to false), sentKeys)
    assertEquals(1, haptics)

    // 2. Quick tap Ctrl also emits single Down+Up cleanly (no sticky toggle).
    sentKeys.clear()
    val ctrlTap = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)!!),
    ) { haptics++ }
    controller.completeReleaseOrTap(ctrlTap)
    assertFalse(controller.currentHeldModifiers().hasAny())
    assertEquals(listOf(0x1D to true, 0x1D to false), sentKeys)
    assertEquals(2, haptics)

    // 3. Long hold on Left Arrow keeps key depressed and repeats on ticks until lifted.
    sentKeys.clear()
    val leftAction = AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_DPAD_LEFT)!!)
    val leftHold = controller.beginPending(leftAction) { haptics++ }
    assertTrue(controller.commitHold(leftHold))
    assertTrue(controller.repeatTick(leftHold))
    assertTrue(controller.repeatTick(leftHold))
    controller.completeReleaseOrTap(leftHold)
    assertEquals(
      listOf(
        0x4B to true,  // initial Down
        0x4B to true,  // repeat 1
        0x4B to true,  // repeat 2
        0x4B to false, // release Up
      ),
      sentKeys,
    )
    assertEquals(3, haptics)

    // 4. Modifier hold stays depressed without repeating; CapsLock/PrtSc also do not strobe on hold.
    sentKeys.clear()
    val altHold = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)!!),
    )
    assertTrue(controller.commitHold(altHold))
    assertTrue(controller.currentHeldModifiers().alt)
    assertFalse(controller.repeatTick(altHold))
    controller.completeReleaseOrTap(altHold)
    assertFalse(controller.currentHeldModifiers().hasAny())
    assertEquals(listOf(0x38 to true, 0x38 to false), sentKeys)

    val capsAction = AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CAPS_LOCK)!!)
    assertFalse(capsAction.repeatable)

    // 5. Horizontal scroll swipe cancels pending key with zero sent packets and zero haptics.
    sentKeys.clear()
    val hapticsBeforeScroll = haptics
    val scrolled = controller.beginPending(leftAction) { haptics++ }
    assertTrue(controller.cancelPending(scrolled))
    assertTrue(sentKeys.isEmpty())
    assertEquals(hapticsBeforeScroll, haptics)
  }

  @Test
  fun supportsMultiFingerCombosFastFlushRefCountingAndCtrlAltDel() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    var sasCount = 0
    val controller = AccessoryKeyController(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { sentTexts.add(it) },
      onCtrlAltDel = { sasCount++ },
    )
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { sentTexts.add(it) },
      beforeDispatch = { controller.flushPendingModifiers() },
      heldModifiersProvider = { controller.currentHeldModifiers() },
    )

    // 1. Hold Alt + tap Tab twice + lift Alt -> stays Down across both Tabs cleanly.
    val alt = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)!!),
    )
    assertTrue(controller.commitHold(alt))
    val tabSc = AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_TAB)!!)
    controller.completeReleaseOrTap(controller.beginPending(tabSc))
    controller.completeReleaseOrTap(controller.beginPending(tabSc))
    controller.completeReleaseOrTap(alt)
    assertEquals(
      listOf(
        0x38 to true,  // LAlt down
        0x0F to true,  // Tab 1 down
        0x0F to false, // Tab 1 up
        0x0F to true,  // Tab 2 down
        0x0F to false, // Tab 2 up
        0x38 to false, // LAlt up
      ),
      sentKeys,
    )

    // 2. Fast two-finger Ctrl + IME 'c' (<65ms) flushes pending Ctrl before C, keeping Ctrl held until lifted.
    sentKeys.clear()
    val fastCtrl = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)!!),
    )
    dispatcher.dispatchCommittedText("c")
    assertTrue(controller.currentHeldModifiers().ctrl)
    // Tapping Ctrl+C chord preset while Ctrl is ALREADY held does not double-press or prematurely release LCtrl.
    val ctrlCCustom = CustomShortcutCatalog.presetGroups.flatMap { it.items }.first { it.label == "Ctrl+C" }
    controller.completeReleaseOrTap(controller.beginPending(AccessoryKeyAction.fromCustomShortcut(ctrlCCustom)!!))
    assertTrue(controller.currentHeldModifiers().ctrl)
    controller.completeReleaseOrTap(fastCtrl)
    assertFalse(controller.currentHeldModifiers().ctrl)
    assertEquals(
      listOf(
        0x1D to true,  // flushed LCtrl down
        0x2E to true,  // IME C down
        0x2E to false, // IME C up
        0x2E to true,  // chord C down (LCtrl already held via refcount)
        0x2E to false, // chord C up (LCtrl stays down!)
        0x1D to false, // finger lifted -> LCtrl up
      ),
      sentKeys,
    )

    // 3. Holding Ctrl + Alt and tapping Del triggers privileged SAS and releases modifiers cleanly.
    sentKeys.clear()
    val holdCtrl = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)!!),
    )
    val holdAlt = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_ALT_LEFT)!!),
    )
    controller.commitHold(holdCtrl)
    controller.commitHold(holdAlt)
    val delAction = AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_FORWARD_DEL)!!)
    controller.completeReleaseOrTap(controller.beginPending(delAction))
    assertEquals(1, sasCount)
    assertFalse(controller.currentHeldModifiers().hasAny())
    assertEquals(
      listOf(
        0x1D to true,
        0x38 to true,
        0x38 to false,
        0x1D to false,
      ),
      sentKeys,
    )

    // 4. releaseAll releases every currently held key cleanly.
    sentKeys.clear()
    val holdShift = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_SHIFT_LEFT)!!),
    )
    controller.commitHold(holdShift)
    assertTrue(controller.currentHeldModifiers().shift)
    controller.releaseAll()
    assertFalse(controller.currentHeldModifiers().hasAny())
    assertEquals(listOf(0x2A to true, 0x2A to false), sentKeys)
  }

  @Test
  fun computesViewportPanOnlyWhenCursorIsCoveredByDockedKeyboard() {
    val rect = ImeViewportPanCalculator.computeDesktopViewportRect(
      containerWidthPx = 2400f,
      containerHeightPx = 1080f,
      desktopWidth = 3088,
      desktopHeight = 1440,
    )
    // Desktop matches close aspect: fitted height <= 1080
    assertTrue(rect.widthPx <= 2400f + 1f)
    assertTrue(rect.heightPx <= 1080f + 1f)

    // 1. IME closed or floating (imeBottomPx = 0) -> no pan
    assertEquals(
      0f,
      ImeViewportPanCalculator.computeTargetPanPx(
        containerHeightPx = 1080f,
        desktopRectTopPx = 0f,
        desktopRectHeightPx = 1080f,
        cursorY = 1350,
        desktopHeight = 1440,
        imeBottomPx = 0f,
        pcBarHeightPx = 0f,
        currentPanPx = 0f,
        clearancePx = 60f,
        topSafePx = 24f,
        forceRecenter = true,
      ),
      0.01f,
    )

    // 2. Cursor near top (browser URL bar at y = 100/1440 = 75px) above keyboard (visibleBottom = 1080-500-80 = 500px) -> 0 pan!
    assertEquals(
      0f,
      ImeViewportPanCalculator.computeTargetPanPx(
        containerHeightPx = 1080f,
        desktopRectTopPx = 0f,
        desktopRectHeightPx = 1080f,
        cursorY = 100,
        desktopHeight = 1440,
        imeBottomPx = 500f,
        pcBarHeightPx = 80f,
        currentPanPx = 0f,
        clearancePx = 60f,
        topSafePx = 24f,
        forceRecenter = true,
      ),
      0.01f,
    )

    // 3. Cursor near bottom (chat box at y = 1300/1440 -> 975px) covered by IME (visibleBottom = 500px, clearance = 60px -> target = 440px)
    // Desired pan = 975 - 440 = 535px; maxPan = 1080 - 500 = 580px -> 535px!
    val bottomPan = ImeViewportPanCalculator.computeTargetPanPx(
      containerHeightPx = 1080f,
      desktopRectTopPx = 0f,
      desktopRectHeightPx = 1080f,
      cursorY = 1300,
      desktopHeight = 1440,
      imeBottomPx = 500f,
      pcBarHeightPx = 80f,
      currentPanPx = 0f,
      clearancePx = 60f,
      topSafePx = 24f,
      forceRecenter = true,
    )
    assertEquals(535f, bottomPan, 1.0f)

    // 4. Small mouse nudge keeping cursor inside comfortable visible region -> steady pan (no dizzy jitter)
    val steadyPan = ImeViewportPanCalculator.computeTargetPanPx(
      containerHeightPx = 1080f,
      desktopRectTopPx = 0f,
      desktopRectHeightPx = 1080f,
      cursorY = 1100, // screenY = 825 -> visual = 825 - 535 = 290 (comfortably inside [24, 473])
      desktopHeight = 1440,
      imeBottomPx = 500f,
      pcBarHeightPx = 80f,
      currentPanPx = bottomPan,
      clearancePx = 60f,
      topSafePx = 24f,
      forceRecenter = false,
    )
    assertEquals(bottomPan, steadyPan, 0.01f)
  }

  @Test
  fun prefersRemoteCaretAnchorOverHigherMouseCursorAndClampsManualPan() {
    // User hovered mouse at y = 1260 while terminal caret prompt is near bottom y = 1610 on 2800x1752 desktop.
    val caretAnchor = ImeViewportPanCalculator.resolveFocusAnchor(
      caretValid = true,
      caretY = 1610,
      caretDesktopHeight = 1752,
      cursorY = 1260,
      cursorDesktopHeight = 1752,
      fallbackCursorY = 900,
      remoteHeight = 1752,
    )
    assertEquals(1610, caretAnchor.y)
    assertEquals(1752, caretAnchor.desktopHeight)

    // When caret tracking is unavailable (e.g. desktop wallpaper or custom game), falls back cleanly to cursor Y.
    val cursorFallback = ImeViewportPanCalculator.resolveFocusAnchor(
      caretValid = false,
      caretY = 0,
      caretDesktopHeight = 1752,
      cursorY = 1260,
      cursorDesktopHeight = 1752,
      fallbackCursorY = 900,
      remoteHeight = 1752,
    )
    assertEquals(1260, cursorFallback.y)

    val maxPan = ImeViewportPanCalculator.computeMaxPanPx(
      containerHeightPx = 1752f,
      desktopRectTopPx = 0f,
      desktopRectHeightPx = 1752f,
      imeBottomPx = 620f,
      pcBarHeightPx = 80f,
      topSafePx = 24f,
    )
    assertEquals(700f, maxPan, 0.5f)

    // Manual pan up from autoPan = 450f in 160f steps stops cleanly at maxPan (700f) without overshoot.
    val step1 = ImeViewportPanCalculator.applyManualPanStep(450f, 0f, 160f, maxPan)
    assertEquals(160f, step1, 0.1f)
    val step2 = ImeViewportPanCalculator.applyManualPanStep(450f, step1, 160f, maxPan)
    assertEquals(250f, step2, 0.1f) // 450 + 250 = 700 (clamped)
    val stepDown = ImeViewportPanCalculator.applyManualPanStep(450f, step2, -160f, maxPan)
    assertEquals(90f, stepDown, 0.1f) // 700 - 160 = 540 -> immediately lowers without wasted taps!
    val clampBottom = ImeViewportPanCalculator.applyManualPanStep(450f, stepDown, -800f, maxPan)
    assertEquals(-450f, clampBottom, 0.1f) // 450 - 450 = 0
  }

  @Test
  fun retainsLastValidCaretDuringBriefInvalidWindowWhileKeyboardEngaged() {
    val validCaret = CaretFocusState(valid = true, x = 420, y = 1520, height = 24, desktopHeight = 1752)
    val transientInvalid = CaretFocusState(valid = false, x = 0, y = 0, height = 0, desktopHeight = 1752)

    // Brief valid->false dropout holds the previous editor caret so viewport does not drop down to mouse Y=120.
    val held = ImeViewportPanCalculator.resolveEffectiveCaretState(
      liveCaret = transientInvalid,
      heldCaret = validCaret,
      keyboardEngaged = true,
    )
    assertEquals(validCaret, held)

    val anchorWhileHeld = ImeViewportPanCalculator.resolveFocusAnchor(
      caretValid = held.valid,
      caretY = held.y,
      caretDesktopHeight = held.desktopHeight,
      cursorY = 120,
      cursorDesktopHeight = 1752,
      fallbackCursorY = 120,
      remoteHeight = 1752,
    )
    assertEquals(1520, anchorWhileHeld.y)

    // Once grace expires (heldCaret = null) or keyboard closes, mouse cursor fallback resumes cleanly.
    val expired = ImeViewportPanCalculator.resolveEffectiveCaretState(
      liveCaret = transientInvalid,
      heldCaret = null,
      keyboardEngaged = true,
    )
    assertFalse(expired.valid)

    val closed = ImeViewportPanCalculator.resolveEffectiveCaretState(
      liveCaret = transientInvalid,
      heldCaret = validCaret,
      keyboardEngaged = false,
    )
    assertFalse(closed.valid)
  }

  @Test
  fun persistsAndDispatchesCustomShortcutSymbolsAndKeyChordsCleanly() {
    // null pref yields default symbols (-, /, _, |, ~); empty string stays empty
    val defaults = CustomShortcutCatalog.decode(null)
    assertEquals(listOf("-", "/", "_", "|", "~"), defaults.map { it.label })
    assertTrue(CustomShortcutCatalog.decode("").isEmpty())

    // Round-trip encode/decode preserves custom delimiters (|, %, /, -) and multi-key combos
    val customSnippet = CustomShortcutCatalog.createCustomTextItem("| grep %s")!!
    val ctrlC = CustomShortcutCatalog.presetGroups
      .flatMap { it.items }
      .first { it.label == "Ctrl+C" }
    val withCustom = listOf(defaults.first(), customSnippet, ctrlC)
    val decoded = CustomShortcutCatalog.decode(CustomShortcutCatalog.encode(withCustom))
    assertEquals(3, decoded.size)
    assertEquals("-", decoded[0].text)
    assertEquals("| grep %s", decoded[1].text)
    assertEquals(listOf(KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_C), decoded[2].comboKeys)

    // Controller sends symbol text directly on tap/hold, converts Ctrl+'/' to scancode combo,
    // and runs combo presets without repeating multi-key chords on hold.
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val controller = AccessoryKeyController(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    val slash = defaults[1]
    val slashAction = AccessoryKeyAction.fromCustomShortcut(slash)!!
    controller.completeReleaseOrTap(controller.beginPending(slashAction))
    assertEquals(listOf("/"), sentTexts)

    // Holding '-' repeats text output cleanly while held.
    sentTexts.clear()
    val dashAction = AccessoryKeyAction.fromCustomShortcut(defaults[0])!!
    val dashHold = controller.beginPending(dashAction)
    assertTrue(controller.commitHold(dashHold))
    assertTrue(controller.repeatTick(dashHold))
    controller.completeReleaseOrTap(dashHold)
    assertEquals(listOf("-", "-"), sentTexts)

    // Holding Ctrl + tapping '/' emits scancode '/' while keeping Ctrl depressed until release.
    sentKeys.clear()
    val holdCtrl = controller.beginPending(
      AccessoryKeyAction.HardwareKey(WindowsScancodeMap.fromAndroidKeyCode(KeyEvent.KEYCODE_CTRL_LEFT)!!),
    )
    controller.commitHold(holdCtrl)
    controller.completeReleaseOrTap(controller.beginPending(slashAction))
    controller.completeReleaseOrTap(holdCtrl)
    assertEquals(
      listOf(
        0x1D to true,  // LCtrl down
        0x35 to true,  // '/' down
        0x35 to false, // '/' up
        0x1D to false, // LCtrl up
      ),
      sentKeys,
    )

    // Single-key preset F5 becomes repeatable HardwareKey; multi-key preset Ctrl+C does NOT auto-repeat on hold.
    val f5 = CustomShortcutCatalog.presetGroups.flatMap { it.items }.first { it.label == "F5" }
    assertTrue((AccessoryKeyAction.fromCustomShortcut(f5) as AccessoryKeyAction.HardwareKey).repeatable)

    sentKeys.clear()
    val chordHold = controller.beginPending(AccessoryKeyAction.fromCustomShortcut(ctrlC)!!)
    assertTrue(controller.commitHold(chordHold))
    assertFalse(controller.repeatTick(chordHold))
    controller.completeReleaseOrTap(chordHold)
    assertEquals(
      listOf(
        0x1D to true,  // LCtrl down
        0x2E to true,  // C down
        0x2E to false, // C up
        0x1D to false, // LCtrl up
      ),
      sentKeys,
    )
  }

  @Test
  fun resolvesImeInsetsPhaseForSmoothMonotonicOpenAndCloseWithoutHitch() {
    val restingPan = ImeViewportPanCalculator.computeTargetPanPx(
      containerHeightPx = 1080f,
      desktopRectTopPx = 0f,
      desktopRectHeightPx = 1080f,
      cursorY = 1300,
      desktopHeight = 1440,
      imeBottomPx = 600f,
      pcBarHeightPx = 120f,
      currentPanPx = 0f,
      clearancePx = 192f,
      topSafePx = 36f,
      forceRecenter = true,
    )
    assertTrue(restingPan > 400f)

    // 1. OS-animated open (target = 600f, source = 0f, imeBottom grows frame-by-frame)
    val openFrames = listOf(0f, 45f, 120f, 230f, 360f, 490f, 575f, 600f)
    var prev = 0f
    var lastPan = -1f
    for (cur in openFrames) {
      val phase = ImeViewportPanCalculator.resolveImeInsetsPhase(
        imeBottomPx = cur,
        imeTargetBottomPx = 600f,
        imeSourceBottomPx = 0f,
        rememberedOpenImeHeightPx = if (prev > 0f) 600f else 0f,
        prevImeBottomPx = prev,
      )
      assertTrue(phase.isOpening)
      assertFalse(phase.isClosing)
      assertEquals(600f, phase.fullImeHeightPx, 0.01f)
      val framePan = restingPan * phase.progress
      assertTrue("Expected strictly smooth progress on frame cur=$cur: prev=$lastPan next=$framePan", framePan > lastPan)
      lastPan = framePan
      prev = cur
    }
    assertEquals(restingPan, lastPan, 0.01f)

    // 2. Settled open (source == target == imeBottom == 600f) -> animation finished
    val settled = ImeViewportPanCalculator.resolveImeInsetsPhase(
      imeBottomPx = 600f,
      imeTargetBottomPx = 600f,
      imeSourceBottomPx = 600f,
      rememberedOpenImeHeightPx = 600f,
      prevImeBottomPx = 600f,
    )
    assertTrue(settled.isOpening)
    assertFalse(settled.isAnimating)
    assertEquals(1f, settled.progress, 0.001f)

    // 3. OS-animated close (target = 0f, source = 600f, imeBottom drops frame-by-frame)
    val closeFrames = listOf(600f, 520f, 390f, 240f, 100f, 0f)
    var closePrev = 600f
    var lastClosePan = restingPan + 1f
    for (cur in closeFrames) {
      val phase = ImeViewportPanCalculator.resolveImeInsetsPhase(
        imeBottomPx = cur,
        imeTargetBottomPx = 0f,
        imeSourceBottomPx = if (cur > 0f) 600f else 0f,
        rememberedOpenImeHeightPx = 600f,
        prevImeBottomPx = closePrev,
      )
      if (cur > 0f) {
        assertTrue(phase.isClosing)
        assertTrue(phase.isAnimating)
      } else {
        assertFalse(phase.isClosing)
      }
      val framePan = restingPan * phase.progress
      assertTrue("Expected smooth descent on close cur=$cur: prev=$lastClosePan next=$framePan", framePan < lastClosePan)
      lastClosePan = framePan
      closePrev = cur
    }
    assertEquals(0f, lastClosePan, 0.01f)

    // 4. Targetless OEM fallback: rising frames with remembered > 0 must NOT misclassify as closing
    val oemRising = ImeViewportPanCalculator.resolveImeInsetsPhase(
      imeBottomPx = 450f,
      imeTargetBottomPx = 0f,
      imeSourceBottomPx = 0f,
      rememberedOpenImeHeightPx = 220f,
      prevImeBottomPx = 220f,
    )
    assertTrue(oemRising.isOpening)
    assertFalse(oemRising.isClosing)
    assertTrue(oemRising.isAnimating)
    assertEquals(1f, oemRising.progress, 0.001f)
  }
}
