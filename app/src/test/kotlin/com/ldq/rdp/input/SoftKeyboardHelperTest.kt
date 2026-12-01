package com.ldq.rdp.input

import android.view.KeyEvent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SoftKeyboardHelperTest {
  @Test
  fun sendsPlainUnicodeTextDirectlyWhenNoStickyModifierIsArmed() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    val next = dispatcher.dispatchCommittedText("你好世界abc123", SoftKeyboardStickyModifiers())
    assertFalse(next.hasAny())
    assertTrue(sentKeys.isEmpty())
    assertEquals(listOf("你好世界abc123"), sentTexts)
  }

  @Test
  fun convertsStickyModifierPlusAsciiCharIntoScancodeComboAndAutoReleases() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    val armed = SoftKeyboardStickyModifiers(ctrl = true)
    val next = dispatcher.dispatchCommittedText("c", armed)
    assertFalse(next.hasAny())
    assertTrue(sentTexts.isEmpty())
    assertEquals(
      listOf(
        0x1D to true,  // LCtrl down
        0x2E to true,  // C down
        0x2E to false, // C up
        0x1D to false, // LCtrl up
      ),
      sentKeys,
    )

    // Ctrl+Shift+Z with uppercase 'Z' or Shift modifier should include LShift cleanly.
    sentKeys.clear()
    val armedCtrlShift = SoftKeyboardStickyModifiers(ctrl = true, shift = true)
    dispatcher.dispatchCommittedText("z", armedCtrlShift)
    assertEquals(
      listOf(
        0x1D to true,  // LCtrl down
        0x2A to true,  // LShift down
        0x2C to true,  // Z down
        0x2C to false, // Z up
        0x2A to false, // LShift up
        0x1D to false, // LCtrl up
      ),
      sentKeys,
    )
  }

  @Test
  fun wrapsStickyModifiersAroundVirtualKeyDownUpEventsCleanly() {
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = {},
    )

    val (downHandled, afterDown) = dispatcher.dispatchImeKeyEvent(
      keyCode = KeyEvent.KEYCODE_TAB,
      isDown = true,
      unicodeChar = 0,
      sticky = SoftKeyboardStickyModifiers(alt = true),
    )
    assertTrue(downHandled)
    assertTrue(afterDown.alt)

    val (upHandled, afterUp) = dispatcher.dispatchImeKeyEvent(
      keyCode = KeyEvent.KEYCODE_TAB,
      isDown = false,
      unicodeChar = 0,
      sticky = afterDown,
    )
    assertTrue(upHandled)
    assertFalse(afterUp.hasAny())
    assertEquals(
      listOf(
        0x38 to true,  // LAlt down
        0x0F to true,  // Tab down
        0x0F to false, // Tab up
        0x38 to false, // LAlt up
      ),
      sentKeys,
    )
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

    // Dispatcher sends symbol text directly, combines sticky Ctrl + '/', and fires symmetric key-chords
    val sentKeys = mutableListOf<Pair<Int, Boolean>>()
    val sentTexts = mutableListOf<String>()
    val dispatcher = SoftKeyboardDispatcher(
      sendKey = { sc, down -> sentKeys.add(sc.code to down) },
      sendText = { txt -> sentTexts.add(txt) },
    )

    val slash = defaults[1]
    assertEquals(
      SoftKeyboardStickyModifiers(),
      dispatcher.dispatchShortcut(slash, SoftKeyboardStickyModifiers()),
    )
    assertEquals(listOf("/"), sentTexts)

    sentKeys.clear()
    val afterCombo = dispatcher.dispatchShortcut(slash, SoftKeyboardStickyModifiers(ctrl = true))
    assertFalse(afterCombo.hasAny())
    assertEquals(
      listOf(
        0x1D to true,  // LCtrl down
        0x35 to true,  // '/' down
        0x35 to false, // '/' up
        0x1D to false, // LCtrl up
      ),
      sentKeys,
    )

    sentKeys.clear()
    dispatcher.dispatchShortcut(ctrlC, SoftKeyboardStickyModifiers())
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
}
