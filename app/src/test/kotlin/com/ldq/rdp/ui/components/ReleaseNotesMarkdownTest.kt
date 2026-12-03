package com.ldq.rdp.ui.components

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ReleaseNotesMarkdownTest {
  @Test
  fun parsesGithubReleaseMarkdownConstructs() {
    val md = """
      <!-- internal release note comment -->
      ## LDQ Remote v0.1.5
      
      ### 主要更新
      - **多中继并发配对修复**：解决 `已被使用` 误报
      - [x] 修复 `ldq_remote_streamer` 蛇形命名不被误拆为斜体
      - [ ] 待办验证项目 ~~旧行为~~
      1. 第一步：查看 [发布页](https://github.com/LDQONJ/ldq-remote/releases/tag/windows-v0.1.5)
      
      > 注意：请勿点击非安全协议 [XSS](javascript:alert(1))
      
      ---
      
      ```powershell
      tscon 1 /dest:console
      ```
    """.trimIndent()

    val blocks = parseReleaseNotesMarkdown(md)
    assertEquals(9, blocks.size)

    val h2 = blocks[0] as MarkdownBlock.Heading
    assertEquals(2, h2.level)
    assertEquals(listOf(MarkdownInline.Text("LDQ Remote v0.1.5")), h2.inlines)

    val h3 = blocks[1] as MarkdownBlock.Heading
    assertEquals(3, h3.level)

    val bullet = blocks[2] as MarkdownBlock.BulletItem
    assertNull(bullet.checked)
    assertTrue(bullet.inlines.any { it is MarkdownInline.Strong })
    assertTrue(bullet.inlines.any { it == MarkdownInline.Code("已被使用") })

    val checkedTask = blocks[3] as MarkdownBlock.BulletItem
    assertEquals(true, checkedTask.checked)
    assertEquals(
      listOf(
        MarkdownInline.Text("修复 "),
        MarkdownInline.Code("ldq_remote_streamer"),
        MarkdownInline.Text(" 蛇形命名不被误拆为斜体"),
      ),
      checkedTask.inlines,
    )

    val uncheckedTask = blocks[4] as MarkdownBlock.BulletItem
    assertEquals(false, uncheckedTask.checked)
    assertTrue(uncheckedTask.inlines.any { it is MarkdownInline.Strikethrough })

    val ordered = blocks[5] as MarkdownBlock.OrderedItem
    assertEquals("1", ordered.number)
    assertTrue(
      ordered.inlines.any {
        it is MarkdownInline.Link &&
          it.url == "https://github.com/LDQONJ/ldq-remote/releases/tag/windows-v0.1.5"
      }
    )

    val quote = blocks[6] as MarkdownBlock.Blockquote
    assertEquals(1, quote.lines.size)
    // Unsafe javascript: scheme must not become a Link span.
    assertTrue(quote.lines[0].none { it is MarkdownInline.Link })

    assertEquals(MarkdownBlock.ThematicBreak, blocks[7])

    val codeBlock = blocks[8] as MarkdownBlock.CodeBlock
    assertEquals("powershell", codeBlock.language)
    assertEquals("tscon 1 /dest:console", codeBlock.code)
  }

  @Test
  fun snakeCaseIdentifiersAreNotTreatedAsItalics() {
    val inlines = parseInlineMarkdown("更新 windows_v0_1_5 与 _斜体文字_ 以及 `a_b_c`")
    assertEquals(
      listOf(
        MarkdownInline.Text("更新 windows_v0_1_5 与 "),
        MarkdownInline.Emphasis(listOf(MarkdownInline.Text("斜体文字"))),
        MarkdownInline.Text(" 以及 "),
        MarkdownInline.Code("a_b_c"),
      ),
      inlines,
    )
  }
}
