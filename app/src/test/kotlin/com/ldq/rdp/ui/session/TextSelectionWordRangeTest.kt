package com.ldq.rdp.ui.session

import com.termux.terminal.WcWidth
import com.termux.view.textselection.TextSelectionCursorController
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test

class TextSelectionWordRangeTest {

  private class FakeGrid(
    private val cols: Int,
    lines: List<String>,
    private val wrappedRows: Set<Int> = emptySet(),
  ) : TextSelectionCursorController.CellGrid {
    private val rows = lines.size
    private val codePoints = Array(rows) { IntArray(cols) { ' '.code } }
    private val wideLead = Array(rows) { BooleanArray(cols) }

    init {
      lines.forEachIndexed { r, text ->
        var c = 0
        var i = 0
        while (i < text.length && c < cols) {
          val cp = text.codePointAt(i)
          val w = WcWidth.width(cp).coerceAtLeast(1)
          codePoints[r][c] = cp
          if (w == 2 && c + 1 < cols) {
            wideLead[r][c] = true
            codePoints[r][c + 1] = 0
          }
          c += w
          i += Character.charCount(cp)
        }
      }
    }

    override fun getMinRow(): Int = 0
    override fun getMaxRow(): Int = rows - 1
    override fun getColumns(): Int = cols

    override fun snapColumn(row: Int, col: Int, endInclusive: Boolean): Int {
      val c = col.coerceIn(0, cols - 1)
      return if (endInclusive) {
        if (c < cols - 1 && wideLead[row][c]) c + 1 else c
      } else {
        if (c > 0 && wideLead[row][c - 1]) c - 1 else c
      }
    }

    override fun getCodePoint(row: Int, col: Int): Int {
      val start = snapColumn(row, col, false)
      return codePoints[row][start]
    }

    override fun isLineWrapped(row: Int): Boolean = row in wrappedRows

    fun text(range: IntArray): String {
      val sb = StringBuilder()
      for (r in range[1]..range[3]) {
        val x1 = if (r == range[1]) range[0] else 0
        val x2 = if (r == range[3]) range[2] else cols - 1
        var c = x1
        while (c <= x2) {
          val cp = codePoints[r][c]
          if (cp != 0) sb.appendCodePoint(cp)
          c += if (wideLead[r][c]) 2 else 1
        }
      }
      return sb.toString()
    }
  }

  @Test
  fun classifyCodePointMatchesWindowsTerminalDelimiters() {
    assertEquals(0, TextSelectionCursorController.classifyCodePoint(' '.code))
    assertEquals(0, TextSelectionCursorController.classifyCodePoint('\t'.code))
    assertEquals(0, TextSelectionCursorController.classifyCodePoint('\u3000'.code))

    assertEquals(1, TextSelectionCursorController.classifyCodePoint('-'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('/'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('\\'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('.'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint(':'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('│'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('─'.code))
    assertEquals(1, TextSelectionCursorController.classifyCodePoint('，'.code))

    assertEquals(2, TextSelectionCursorController.classifyCodePoint('a'.code))
    assertEquals(2, TextSelectionCursorController.classifyCodePoint('9'.code))
    assertEquals(2, TextSelectionCursorController.classifyCodePoint('_'.code))
    assertEquals(2, TextSelectionCursorController.classifyCodePoint('管'.code))
  }

  @Test
  fun resolveWordRangeSplitsPathHyphenAndKeepsUnderscore() {
    val grid = FakeGrid(40, listOf("D:\\00.Dev\\my_project\\ldq-rdp"))

    assertEquals("my_project", grid.text(TextSelectionCursorController.resolveWordRange(grid, 12, 0)))
    assertEquals("ldq", grid.text(TextSelectionCursorController.resolveWordRange(grid, 22, 0)))
    assertEquals("rdp", grid.text(TextSelectionCursorController.resolveWordRange(grid, 26, 0)))
    assertEquals(":\\", grid.text(TextSelectionCursorController.resolveWordRange(grid, 1, 0)))
    assertEquals("00", grid.text(TextSelectionCursorController.resolveWordRange(grid, 4, 0)))
  }

  @Test
  fun resolveWordRangeHandlesWideCjkCharsAndDelimiters() {
    val grid = FakeGrid(40, listOf("管理员:PowerShell│输出，完成"))

    // '管' occupies cols 0..1, '理' cols 2..3, '员' cols 4..5, ':' col 6
    val adminRange = TextSelectionCursorController.resolveWordRange(grid, 3, 0)
    assertArrayEquals(intArrayOf(0, 0, 5, 0), adminRange)
    assertEquals("管理员", grid.text(adminRange))

    assertEquals("PowerShell", grid.text(TextSelectionCursorController.resolveWordRange(grid, 9, 0)))
    assertEquals("│", grid.text(TextSelectionCursorController.resolveWordRange(grid, 17, 0)))
    assertEquals("输出", grid.text(TextSelectionCursorController.resolveWordRange(grid, 19, 0)))
  }

  @Test
  fun resolveWordRangeAndLogicalLineFollowSoftWraps() {
    val grid = FakeGrid(
      cols = 10,
      lines = listOf(
        "echo super",
        "longword!!",
        "next line ",
      ),
      wrappedRows = setOf(0),
    )

    val wordRange = TextSelectionCursorController.resolveWordRange(grid, 2, 1)
    assertArrayEquals(intArrayOf(5, 0, 7, 1), wordRange)
    assertEquals("superlongword", grid.text(wordRange))

    val lineRange = TextSelectionCursorController.resolveLogicalLineRange(grid, 0)
    assertArrayEquals(intArrayOf(0, 0, 9, 1), lineRange)
    assertEquals("echo superlongword!!", grid.text(lineRange))
  }

  @Test
  fun unionRangesExpandsBothDirections() {
    val out = IntArray(4)
    TextSelectionCursorController.unionRanges(intArrayOf(5, 1, 8, 1), intArrayOf(12, 1, 16, 2), out)
    assertArrayEquals(intArrayOf(5, 1, 16, 2), out)

    TextSelectionCursorController.unionRanges(intArrayOf(5, 1, 8, 1), intArrayOf(2, 0, 4, 1), out)
    assertArrayEquals(intArrayOf(2, 0, 8, 1), out)
  }

  @Test
  fun resolveHandleDragRangeSwapsBothDirectionsOnSingleAndMultiRow() {
    val grid = FakeGrid(10, listOf("ABCDEFGH  ", "0123456789", "abcdefghij"))

    // Initially "C" (col 2..2, boundaries [2, 3]) selected. Drag START handle right past anchor 3 to 5 -> selects "DE", swapped=1.
    val leftCross = TextSelectionCursorController.resolveHandleDragRange(grid, 5, 0, 3, 0, true)
    assertArrayEquals(intArrayOf(3, 0, 4, 0, 1), leftCross)
    assertEquals("DE", grid.text(leftCross))

    // Now the same handle has end role (wasStartRole=false) with anchor 3. Drag back left past 3 to 1 -> selects "BC", swapped=1.
    val swapBack = TextSelectionCursorController.resolveHandleDragRange(grid, 1, 0, 3, 0, false)
    assertArrayEquals(intArrayOf(1, 0, 2, 0, 1), swapBack)
    assertEquals("BC", grid.text(swapBack))

    // Cross-row: drag END handle up from row 2 to (col 2, row 1) past anchor (col 5, row 2) -> swapped=1.
    val upCross = TextSelectionCursorController.resolveHandleDragRange(grid, 2, 1, 5, 2, false)
    assertArrayEquals(intArrayOf(2, 1, 4, 2, 1), upCross)
    assertEquals("23456789abcde", grid.text(upCross))

    // Cross-row: drag START handle down from row 0 to (col 3, row 2) past anchor (col 4, row 1) -> swapped=1.
    val downCross = TextSelectionCursorController.resolveHandleDragRange(grid, 3, 2, 4, 1, true)
    assertArrayEquals(intArrayOf(4, 1, 2, 2, 1), downCross)
    assertEquals("456789abc", grid.text(downCross))
  }

  @Test
  fun resolveHandleDragRangeHandlesExactAnchorAndWideCjkChars() {
    val grid = FakeGrid(12, listOf("ab哈cd"))

    // '哈' occupies cols 2..3 (boundaries [2, 4]).
    // Drag END handle left onto exact anchor 2 -> keeps '哈', no swap.
    val atStartAnchor = TextSelectionCursorController.resolveHandleDragRange(grid, 2, 0, 2, 0, false)
    assertArrayEquals(intArrayOf(2, 0, 3, 0, 0), atStartAnchor)
    assertEquals("哈", grid.text(atStartAnchor))

    // Drag END handle left past '哈' to boundary 0 -> selects "ab", swapped=1.
    val pastLeft = TextSelectionCursorController.resolveHandleDragRange(grid, 0, 0, 2, 0, false)
    assertArrayEquals(intArrayOf(0, 0, 1, 0, 1), pastLeft)
    assertEquals("ab", grid.text(pastLeft))

    // Drag START handle right onto exact anchor 4 -> keeps '哈', no swap.
    val atEndAnchor = TextSelectionCursorController.resolveHandleDragRange(grid, 4, 0, 4, 0, true)
    assertArrayEquals(intArrayOf(2, 0, 3, 0, 0), atEndAnchor)
    assertEquals("哈", grid.text(atEndAnchor))

    // Drag START handle right past '哈' to boundary 6 -> selects "cd", swapped=1.
    val pastRight = TextSelectionCursorController.resolveHandleDragRange(grid, 6, 0, 4, 0, true)
    assertArrayEquals(intArrayOf(4, 0, 5, 0, 1), pastRight)
    assertEquals("cd", grid.text(pastRight))
  }
}
