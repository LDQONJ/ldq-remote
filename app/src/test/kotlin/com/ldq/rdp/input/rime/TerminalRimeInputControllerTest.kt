package com.ldq.rdp.input.rime

import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.ui.session.formatInlinePreedit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TerminalRimeInputControllerTest {
  private class FakeRimeEngine : RimeEngineApi {
    var nextSession = 1L
    var currentSchema = RimeSchemaCatalog.DEFAULT_SCHEMA_ID
    val options = mutableMapOf<String, Boolean>()
    val processedKeys = mutableListOf<Pair<Int, Int>>()
    var pendingCommit: String? = null
    var rawInput: String = ""
    var preedit: String = ""
    var candidates: Array<String> = emptyArray()
    var clearCount = 0

    override fun initialize(
      sharedDataDir: String,
      userDataDir: String,
      prebuiltDataDir: String,
      stagingDir: String,
      fullCheck: Boolean,
    ): Boolean = true

    override fun createSession(): Long = nextSession++
    override fun destroySession(sessionId: Long) = Unit

    override fun processKey(sessionId: Long, keycode: Int, mask: Int): Boolean {
      processedKeys += keycode to mask
      if ((mask and RimeKeysym.CONTROL_MASK) != 0) {
        return false
      }
      when (keycode) {
        in 'a'.code..'z'.code, in 'A'.code..'Z'.code -> {
          rawInput += keycode.toChar()
          preedit = rawInput
          candidates = arrayOf("哈基米", "哈吉", "哈")
          return true
        }
        RimeKeysym.SPACE -> {
          if (rawInput.isNotEmpty()) {
            pendingCommit = candidates.firstOrNull() ?: rawInput
            rawInput = ""
            preedit = ""
            candidates = emptyArray()
            return true
          }
          return false
        }
        RimeKeysym.RETURN -> {
          if (rawInput.isNotEmpty()) {
            pendingCommit = rawInput
            rawInput = ""
            preedit = ""
            candidates = emptyArray()
            return true
          }
          return false
        }
        RimeKeysym.ESCAPE -> {
          if (rawInput.isNotEmpty()) {
            rawInput = ""
            preedit = ""
            candidates = emptyArray()
            return true
          }
          return false
        }
        '-'.code, '='.code, RimeKeysym.PAGE_UP, RimeKeysym.PAGE_DOWN -> {
          return rawInput.isNotEmpty()
        }
        ','.code -> {
          if (options["ascii_punct"] == true) return false
          pendingCommit = "，"
          return true
        }
      }
      return false
    }

    override fun selectCandidateOnCurrentPage(sessionId: Long, index: Int): Boolean {
      if (index !in candidates.indices) return false
      pendingCommit = candidates[index]
      rawInput = ""
      preedit = ""
      candidates = emptyArray()
      return true
    }

    override fun commitComposition(sessionId: Long): Boolean {
      if (rawInput.isEmpty()) return false
      pendingCommit = rawInput
      rawInput = ""
      preedit = ""
      candidates = emptyArray()
      return true
    }

    override fun clearComposition(sessionId: Long) {
      clearCount++
      rawInput = ""
      preedit = ""
      candidates = emptyArray()
    }

    override fun consumeCommit(sessionId: Long): String? {
      val c = pendingCommit
      pendingCommit = null
      return c
    }

    override fun getContext(sessionId: Long): NativeRimeContext? {
      if (rawInput.isEmpty() && candidates.isEmpty()) return null
      return NativeRimeContext(
        preedit = preedit,
        rawInput = rawInput,
        cursorPos = rawInput.length,
        selStart = 0,
        selEnd = rawInput.length,
        pageSize = 9,
        pageNo = 0,
        highlightedIndex = 0,
        isLastPage = true,
        candidateTexts = candidates,
        candidateComments = Array(candidates.size) { "" },
        selectLabels = Array(candidates.size) { (it + 1).toString() },
      )
    }

    override fun selectSchema(sessionId: Long, schemaId: String): Boolean {
      currentSchema = schemaId
      return true
    }

    override fun getCurrentSchemaId(sessionId: Long): String = currentSchema
    override fun setOption(sessionId: Long, option: String, value: Boolean) { options[option] = value }
    override fun getOption(sessionId: Long, option: String): Boolean = options[option] == true
  }

  private fun sc(code: Int, vk: Int = 0, label: String = "") =
    RdpScancode(code = code, extended = false, vkCode = vk, label = label)

  private val lShift = sc(0x2A, vk = 0xA0, label = "LShift")
  private val lCtrl = sc(0x1D, vk = 0xA2, label = "LCtrl")
  private val lAlt = sc(0x38, vk = 0xA4, label = "LAlt")
  private val space = sc(0x39, vk = 0x20, label = "Space")
  private val dot = sc(0x34, vk = 0xBE, label = ".")
  private val comma = sc(0x33, vk = 0xBC, label = ",")
  private val keyA = sc(0x1E, vk = 0x41, label = "A")
  private val keyC = sc(0x2E, vk = 0x43, label = "C")
  private val keyH = sc(0x23, vk = 0x48, label = "H")
  private val keyTab = sc(0x0F, vk = 0x09, label = "Tab")
  private val keyEnter = sc(0x1C, vk = 0x0D, label = "Enter")
  private val keyEsc = sc(0x01, vk = 0x1B, label = "Esc")
  private val keyCapsLock = sc(0x3A, vk = 0x14, label = "CapsLock")

  @Test
  fun `single shift tap toggles chinese and english without breaking shift chords`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    assertTrue(ctrl.attachInitializedEngine(initialChineseMode = false))
    assertFalse(ctrl.uiState.value.chineseMode)

    // Single tap Shift -> Chinese
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(lShift, true))
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(lShift, false))
    assertTrue(ctrl.uiState.value.chineseMode)

    // Shift+A must NOT toggle mode back to English
    ctrl.onScancodeEvent(lShift, true)
    ctrl.onScancodeEvent(keyA, true)
    ctrl.onScancodeEvent(keyA, false)
    ctrl.onScancodeEvent(lShift, false)
    assertTrue(ctrl.uiState.value.chineseMode)
  }

  @Test
  fun `ctrl space toggles mode and commits raw pinyin while composing`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)

    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyH, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyA, true))
    assertTrue(ctrl.uiState.value.isComposing)

    ctrl.onScancodeEvent(lCtrl, true)
    val res = ctrl.onScancodeEvent(space, true)
    ctrl.onScancodeEvent(lCtrl, false)

    assertEquals(RimeKeyResult.Consumed("ha"), res)
    assertFalse(ctrl.uiState.value.chineseMode)
    assertFalse(ctrl.uiState.value.isComposing)
  }

  @Test
  fun `ctrl dot toggles ascii punctuation`() {
    val engine = FakeRimeEngine()
    val modes = mutableListOf<Pair<Boolean, Boolean>>()
    val ctrl = TerminalRimeInputController(engine, onModeChanged = { zh, ap -> modes += zh to ap })
    ctrl.attachInitializedEngine(initialChineseMode = true, initialAsciiPunct = false)

    // Chinese punctuation mode handles comma
    assertEquals(RimeKeyResult.Consumed("，"), ctrl.onScancodeEvent(comma, true))

    // Ctrl+. -> asciiPunct = true
    ctrl.onScancodeEvent(lCtrl, true)
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(dot, true))
    ctrl.onScancodeEvent(lCtrl, false)
    assertTrue(ctrl.uiState.value.asciiPunct)
    assertEquals(true to true, modes.last())

    // Now comma passes straight through to terminal
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(comma, true))
  }

  @Test
  fun `terminal shortcuts bypass rime cleanly`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)

    // Ctrl+C passes through when not composing
    ctrl.onScancodeEvent(lCtrl, true)
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyC, true))
    ctrl.onScancodeEvent(lCtrl, false)

    // Alt+Tab passes through
    ctrl.onScancodeEvent(lAlt, true)
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyTab, true))
    ctrl.onScancodeEvent(lAlt, false)

    // Esc passes through when not composing
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyEsc, true))
    assertTrue(engine.processedKeys.isEmpty())
  }

  @Test
  fun `composing supports space commit enter raw commit and esc cancel`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)

    ctrl.onScancodeEvent(keyH, true)
    assertEquals(RimeKeyResult.Consumed("哈基米"), ctrl.onScancodeEvent(space, true))
    assertFalse(ctrl.uiState.value.isComposing)

    ctrl.onScancodeEvent(keyH, true)
    ctrl.onScancodeEvent(keyA, true)
    assertEquals(RimeKeyResult.Consumed("ha"), ctrl.onScancodeEvent(keyEnter, true))
    assertFalse(ctrl.uiState.value.isComposing)

    ctrl.onScancodeEvent(keyH, true)
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyEsc, true))
    assertFalse(ctrl.uiState.value.isComposing)
    assertNull(engine.pendingCommit)
  }

  @Test
  fun `inline preedit formats syllable separators as apostrophes without shifting utf8 length`() {
    assertEquals("ha'ji'mi", formatInlinePreedit("ha ji mi", "hajimi"))
    assertEquals("哈基米 de", formatInlinePreedit("哈基米 de", "hajimide"))
    assertEquals("hajimi", formatInlinePreedit("", "hajimi"))
    assertEquals("", formatInlinePreedit("", ""))
    assertEquals(
      "ha ji mi".toByteArray(Charsets.UTF_8).size,
      formatInlinePreedit("ha ji mi", "hajimi").toByteArray(Charsets.UTF_8).size,
    )
  }

  @Test
  fun `capslock while composing appends inline uppercase letters without lock mask`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)

    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyH, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyA, true))
    assertTrue(ctrl.uiState.value.isComposing)

    // Pressing CapsLock keeps composition alive and syncs CapsLock via PassThrough
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyCapsLock, true))
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyCapsLock, false))
    assertTrue(ctrl.uiState.value.isComposing)

    // Next letters append as uppercase inside the active composition without LOCK_MASK
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyH, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyA, true))
    assertEquals("haHA", ctrl.uiState.value.preedit)
    assertEquals('H'.code, engine.processedKeys[2].first)
    assertEquals(0, engine.processedKeys[2].second and RimeKeysym.LOCK_MASK)
    assertEquals('A'.code, engine.processedKeys[3].first)
    assertEquals(0, engine.processedKeys[3].second and RimeKeysym.LOCK_MASK)

    // After committing, CapsLock ON passes uppercase straight through to the terminal
    assertEquals(RimeKeyResult.Consumed("哈基米"), ctrl.onScancodeEvent(space, true))
    assertFalse(ctrl.uiState.value.isComposing)
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyH, true))
    assertFalse(ctrl.uiState.value.isComposing)

    // Turning CapsLock back off lets Chinese composition resume
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyCapsLock, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyH, true))
    assertTrue(ctrl.uiState.value.isComposing)
  }

  @Test
  fun `ctrl chords are swallowed while composing and pass through after composition ends`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)

    val keyD = sc(0x20, vk = 0x44, label = "D")
    val keyZ = sc(0x2C, vk = 0x5A, label = "Z")

    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyH, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyA, true))
    assertTrue(ctrl.uiState.value.isComposing)

    ctrl.onScancodeEvent(lCtrl, true)
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyC, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyD, true))
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyZ, true))
    ctrl.onScancodeEvent(lCtrl, false)
    assertTrue(ctrl.uiState.value.isComposing)
    assertEquals("ha", ctrl.uiState.value.preedit)

    // After closing composition, Ctrl+C passes straight through to the terminal
    assertEquals(RimeKeyResult.Consumed(null), ctrl.onScancodeEvent(keyEsc, true))
    assertFalse(ctrl.uiState.value.isComposing)
    ctrl.onScancodeEvent(lCtrl, true)
    assertEquals(RimeKeyResult.PassThrough, ctrl.onScancodeEvent(keyC, true))
    ctrl.onScancodeEvent(lCtrl, false)
  }

  @Test
  fun `numLockOverride controls numpad keysym sent to rime while composing`() {
    val engine = FakeRimeEngine()
    val ctrl = TerminalRimeInputController(engine)
    ctrl.attachInitializedEngine(initialChineseMode = true)
    val kp1 = sc(0x4F, vk = 0x61, label = "Num1")

    ctrl.onScancodeEvent(keyH, true)
    engine.processedKeys.clear()
    ctrl.onScancodeEvent(kp1, true, numLockOverride = true)
    assertEquals(RimeKeysym.KP_0 + 1, engine.processedKeys.last().first)

    engine.processedKeys.clear()
    ctrl.onScancodeEvent(kp1, true, numLockOverride = false)
    assertEquals(RimeKeysym.END, engine.processedKeys.last().first)
  }
}
