package com.ldq.rdp.ui.session

import com.ldq.rdp.input.RdpScancode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class InlineTitleEditorStateTest {

  private fun sc(code: Int, extended: Boolean = false) = RdpScancode(code = code, extended = extended, vkCode = 0, label = "test")

  @Test
  fun resetSelectAllAndInsertReplacesAndSanitizesNewlines() {
    val state = InlineTitleEditorState()
    state.reset("PowerShell", selectAll = true)
    assertTrue(state.hasSelection)
    assertEquals("PowerShell", state.selectedText())

    state.insertText("终端\r\n标题")
    assertEquals("终端标题", state.text)
    assertFalse(state.hasSelection)
    assertEquals(4, state.cursor)
  }

  @Test
  fun codePointNavigationAndBackspaceRespectEmojiSurrogatePairs() {
    val state = InlineTitleEditorState()
    state.reset("a😀b", selectAll = false)
    assertEquals(4, state.cursor)

    state.moveLeft()
    assertEquals(3, state.cursor)
    state.moveLeft()
    assertEquals(1, state.cursor)

    state.backspace()
    assertEquals("😀b", state.text)
    assertEquals(0, state.cursor)

    state.deleteForward()
    assertEquals("b", state.text)
    assertEquals(0, state.cursor)
  }

  @Test
  fun shiftAndCtrlWordSelectionNavigationAndDeletion() {
    val state = InlineTitleEditorState()
    state.reset("pwsh-admin_01 test", selectAll = false)

    // Ctrl+Left jumps over "test"
    state.handleScancode(sc(0x4B, extended = true), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals(14, state.cursor)

    // Ctrl+Shift+Left from before "test" selects "admin_01 " (standard Windows word-jump behavior)
    state.handleScancode(sc(0x4B, extended = true), isDown = true, shift = true, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals("admin_01 ", state.selectedText())

    // Ctrl+C emits Copy action
    val copy = state.handleScancode(sc(0x2E), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals(InlineTitleKeyAction.Copy("admin_01 "), copy)

    // Ctrl+X emits Cut action and removes selection
    val cut = state.handleScancode(sc(0x2D), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals(InlineTitleKeyAction.Cut("admin_01 "), cut)
    assertEquals("pwsh-test", state.text)

    // Ctrl+Backspace deletes "-"
    state.handleScancode(sc(0x0E), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals("pwshtest", state.text)
  }

  @Test
  fun wordSelectMatchesDelimiterRulesForCjkAndPaths() {
    val state = InlineTitleEditorState()
    state.reset("管理员:my_shell/v2", selectAll = false)

    state.selectWordAt(1)
    assertEquals("管理员", state.selectedText())

    state.selectWordAt(6)
    assertEquals("my_shell", state.selectedText())

    state.selectWordAt(3)
    assertEquals(":", state.selectedText())
  }

  @Test
  fun enterCommitsEscCancelsCtrlAAndCtrlVWork() {
    val state = InlineTitleEditorState()
    state.reset("tab1", selectAll = false)

    assertEquals(
      InlineTitleKeyAction.Commit,
      state.handleScancode(sc(0x1C), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true),
    )
    assertEquals(
      InlineTitleKeyAction.Cancel,
      state.handleScancode(sc(0x01), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true),
    )
    assertEquals(
      InlineTitleKeyAction.RequestPaste,
      state.handleScancode(sc(0x2F), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true),
    )
    state.handleScancode(sc(0x1E), isDown = true, shift = false, ctrl = true, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals("tab1", state.selectedText())

    // Shift+A inserts uppercase 'A', replacing selection
    state.handleScancode(sc(0x1E), isDown = true, shift = true, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals("A", state.text)
  }

  @Test
  fun numpadAndCapsLockInputAndTabIgnored() {
    val state = InlineTitleEditorState()
    state.reset("", selectAll = false)

    state.handleScancode(sc(0x1E), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = true, numLock = true)
    state.handleScancode(sc(0x47), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true) // KP_7
    state.handleScancode(sc(0x4E), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true) // KP_ADD
    assertEquals("A7+", state.text)

    val tabRes = state.handleScancode(sc(0x0F), isDown = true, shift = false, ctrl = false, alt = false, meta = false, capsLock = false, numLock = true)
    assertEquals(InlineTitleKeyAction.Ignored, tabRes)
    assertEquals("A7+", state.text)
  }
}
