package com.ldq.rdp.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LdqColorPalette
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary

internal sealed interface MarkdownBlock {
  data class Heading(val level: Int, val inlines: List<MarkdownInline>) : MarkdownBlock
  data class Paragraph(val inlines: List<MarkdownInline>) : MarkdownBlock
  data class BulletItem(
    val indentLevel: Int,
    val checked: Boolean?,
    val inlines: List<MarkdownInline>,
  ) : MarkdownBlock

  data class OrderedItem(
    val indentLevel: Int,
    val number: String,
    val inlines: List<MarkdownInline>,
  ) : MarkdownBlock

  data class Blockquote(val lines: List<List<MarkdownInline>>) : MarkdownBlock
  data class CodeBlock(val language: String, val code: String) : MarkdownBlock
  data object ThematicBreak : MarkdownBlock
}

internal sealed interface MarkdownInline {
  data class Text(val value: String) : MarkdownInline
  data class Strong(val children: List<MarkdownInline>) : MarkdownInline
  data class Emphasis(val children: List<MarkdownInline>) : MarkdownInline
  data class Strikethrough(val children: List<MarkdownInline>) : MarkdownInline
  data class Code(val value: String) : MarkdownInline
  data class Link(val children: List<MarkdownInline>, val url: String) : MarkdownInline
}

private val HTML_COMMENT_REGEX = Regex("<!--[\\s\\S]*?-->")
private val HEADING_REGEX = Regex("^(#{1,6})\\s+(.+?)\\s*#*$")
private val THEMATIC_BREAK_REGEX = Regex("^(\\*{3,}|-{3,}|_{3,})\\s*$")
private val FENCE_OPEN_REGEX = Regex("^\\s{0,3}(`{3,}|~{3,})(.*)$")
private val TASK_BULLET_REGEX = Regex("^(\\s*)[-*+]\\s+\\[([ xX])]\\s+(.*)$")
private val BULLET_REGEX = Regex("^(\\s*)[-*+]\\s+(.*)$")
private val ORDERED_REGEX = Regex("^(\\s*)(\\d+)[.)]\\s+(.*)$")
private val QUOTE_REGEX = Regex("^\\s*>\\s?(.*)$")

internal fun sanitizeExternalReleaseUrl(rawUrl: String): String? {
  val trimmed = rawUrl.trim()
  if (trimmed.isEmpty()) return null
  val lower = trimmed.lowercase()
  return if (lower.startsWith("https://") || lower.startsWith("http://")) trimmed else null
}

internal fun parseReleaseNotesMarkdown(markdown: String): List<MarkdownBlock> {
  if (markdown.isBlank()) return emptyList()
  val normalized = stripHtmlCommentsOutsideCodeFences(
    markdown.replace("\r\n", "\n").replace('\r', '\n')
  )
  val lines = normalized.split('\n')
  val blocks = mutableListOf<MarkdownBlock>()
  var i = 0

  while (i < lines.size) {
    val line = lines[i]
    val trimmed = line.trim()
    if (trimmed.isEmpty()) {
      i++
      continue
    }

    val fenceMatch = FENCE_OPEN_REGEX.matchEntire(line)
    if (fenceMatch != null) {
      val fence = fenceMatch.groupValues[1]
      val fenceChar = fence[0]
      val lang = fenceMatch.groupValues[2].trim()
      val codeLines = mutableListOf<String>()
      i++
      while (i < lines.size) {
        val candidate = lines[i].trim()
        if (candidate.length >= fence.length && candidate.all { it == fenceChar }) {
          i++
          break
        }
        codeLines.add(lines[i])
        i++
      }
      blocks.add(MarkdownBlock.CodeBlock(language = lang, code = codeLines.joinToString("\n")))
      continue
    }

    val headingMatch = HEADING_REGEX.matchEntire(trimmed)
    if (headingMatch != null) {
      blocks.add(
        MarkdownBlock.Heading(
          level = headingMatch.groupValues[1].length.coerceIn(1, 6),
          inlines = parseInlineMarkdown(headingMatch.groupValues[2].trim()),
        )
      )
      i++
      continue
    }

    if (THEMATIC_BREAK_REGEX.matches(trimmed)) {
      blocks.add(MarkdownBlock.ThematicBreak)
      i++
      continue
    }

    val quoteMatch = QUOTE_REGEX.matchEntire(line)
    if (quoteMatch != null) {
      val quoteLines = mutableListOf<List<MarkdownInline>>()
      while (i < lines.size) {
        val qm = QUOTE_REGEX.matchEntire(lines[i]) ?: break
        quoteLines.add(parseInlineMarkdown(qm.groupValues[1].trimEnd()))
        i++
      }
      blocks.add(MarkdownBlock.Blockquote(lines = quoteLines))
      continue
    }

    val taskMatch = TASK_BULLET_REGEX.matchEntire(line)
    if (taskMatch != null) {
      val indent = (taskMatch.groupValues[1].length / 2).coerceIn(0, 4)
      val checked = taskMatch.groupValues[2].equals("x", ignoreCase = true)
      blocks.add(
        MarkdownBlock.BulletItem(
          indentLevel = indent,
          checked = checked,
          inlines = parseInlineMarkdown(taskMatch.groupValues[3].trim()),
        )
      )
      i++
      continue
    }

    val bulletMatch = BULLET_REGEX.matchEntire(line)
    if (bulletMatch != null) {
      val indent = (bulletMatch.groupValues[1].length / 2).coerceIn(0, 4)
      blocks.add(
        MarkdownBlock.BulletItem(
          indentLevel = indent,
          checked = null,
          inlines = parseInlineMarkdown(bulletMatch.groupValues[2].trim()),
        )
      )
      i++
      continue
    }

    val orderedMatch = ORDERED_REGEX.matchEntire(line)
    if (orderedMatch != null) {
      val indent = (orderedMatch.groupValues[1].length / 2).coerceIn(0, 4)
      blocks.add(
        MarkdownBlock.OrderedItem(
          indentLevel = indent,
          number = orderedMatch.groupValues[2],
          inlines = parseInlineMarkdown(orderedMatch.groupValues[3].trim()),
        )
      )
      i++
      continue
    }

    val paraLines = mutableListOf<String>()
    while (i < lines.size) {
      val cur = lines[i]
      val curTrimmed = cur.trim()
      if (curTrimmed.isEmpty() || isBlockStarter(cur, curTrimmed)) {
        break
      }
      paraLines.add(curTrimmed)
      i++
    }
    if (paraLines.isNotEmpty()) {
      blocks.add(MarkdownBlock.Paragraph(inlines = parseInlineMarkdown(paraLines.joinToString("\n"))))
    } else {
      i++
    }
  }
  return blocks
}

private fun stripHtmlCommentsOutsideCodeFences(input: String): String {
  val lines = input.split('\n')
  val out = StringBuilder(input.length)
  val plainBuf = StringBuilder()
  var activeFenceChar = '\u0000'
  var activeFenceLen = 0

  fun flushPlain() {
    if (plainBuf.isNotEmpty()) {
      out.append(HTML_COMMENT_REGEX.replace(plainBuf.toString(), ""))
      plainBuf.clear()
    }
  }

  for ((idx, line) in lines.withIndex()) {
    if (activeFenceChar == '\u0000') {
      val fm = FENCE_OPEN_REGEX.matchEntire(line)
      if (fm != null) {
        flushPlain()
        activeFenceChar = fm.groupValues[1][0]
        activeFenceLen = fm.groupValues[1].length
        out.append(line)
        if (idx < lines.lastIndex) out.append('\n')
        continue
      }
      plainBuf.append(line)
      if (idx < lines.lastIndex) plainBuf.append('\n')
    } else {
      out.append(line)
      if (idx < lines.lastIndex) out.append('\n')
      val trimmed = line.trim()
      if (trimmed.length >= activeFenceLen && trimmed.all { it == activeFenceChar }) {
        activeFenceChar = '\u0000'
        activeFenceLen = 0
      }
    }
  }
  flushPlain()
  return out.toString()
}

private fun isBlockStarter(rawLine: String, trimmedLine: String): Boolean =
  FENCE_OPEN_REGEX.matches(rawLine) ||
    HEADING_REGEX.matches(trimmedLine) ||
    THEMATIC_BREAK_REGEX.matches(trimmedLine) ||
    QUOTE_REGEX.matches(rawLine) ||
    TASK_BULLET_REGEX.matches(rawLine) ||
    BULLET_REGEX.matches(rawLine) ||
    ORDERED_REGEX.matches(rawLine)

internal fun parseInlineMarkdown(text: String): List<MarkdownInline> {
  val result = mutableListOf<MarkdownInline>()
  val buf = StringBuilder()
  var i = 0

  fun flushText() {
    if (buf.isNotEmpty()) {
      result.add(MarkdownInline.Text(buf.toString()))
      buf.clear()
    }
  }

  while (i < text.length) {
    val ch = text[i]

    // Escaped markdown punctuation.
    if (ch == '\\' && i + 1 < text.length && isEscapablePunctuation(text[i + 1])) {
      buf.append(text[i + 1])
      i += 2
      continue
    }

    // Inline code span (`...` or ``...``).
    if (ch == '`') {
      var ticks = 0
      while (i + ticks < text.length && text[i + ticks] == '`') ticks++
      val closeMarker = "`".repeat(ticks)
      val closeIdx = text.indexOf(closeMarker, startIndex = i + ticks)
      if (closeIdx > i + ticks) {
        val codeContent = text.substring(i + ticks, closeIdx).trim()
        flushText()
        result.add(MarkdownInline.Code(codeContent))
        i = closeIdx + ticks
        continue
      }
    }

    // Markdown link [label](url).
    if (ch == '[') {
      val parsedLink = tryParseMarkdownLink(text, i)
      if (parsedLink != null) {
        val (labelRaw, urlRaw, nextIdx) = parsedLink
        val safeUrl = sanitizeExternalReleaseUrl(urlRaw)
        if (safeUrl != null) {
          flushText()
          result.add(MarkdownInline.Link(children = parseInlineMarkdown(labelRaw), url = safeUrl))
          i = nextIdx
          continue
        }
      }
    }

    // Autolink <https://...>
    if (ch == '<') {
      val closeAngle = text.indexOf('>', startIndex = i + 1)
      if (closeAngle > i + 1 && !text.substring(i + 1, closeAngle).contains(' ')) {
        val candidate = text.substring(i + 1, closeAngle)
        val safeUrl = sanitizeExternalReleaseUrl(candidate)
        if (safeUrl != null) {
          flushText()
          result.add(MarkdownInline.Link(children = listOf(MarkdownInline.Text(safeUrl)), url = safeUrl))
          i = closeAngle + 1
          continue
        }
      }
    }

    // Bare http(s):// URL autolink.
    if (text.startsWith("https://", i, ignoreCase = true) || text.startsWith("http://", i, ignoreCase = true)) {
      val prevIsIdent = i > 0 && text[i - 1].isLetterOrDigit()
      if (!prevIsIdent) {
        val (url, endIdx) = scanBareUrl(text, i)
        val safeUrl = sanitizeExternalReleaseUrl(url)
        if (safeUrl != null) {
          flushText()
          result.add(MarkdownInline.Link(children = listOf(MarkdownInline.Text(safeUrl)), url = safeUrl))
          i = endIdx
          continue
        }
      }
    }

    // Strikethrough ~~...~~
    if (ch == '~' && i + 1 < text.length && text[i + 1] == '~') {
      val closeIdx = text.indexOf("~~", startIndex = i + 2)
      if (closeIdx > i + 2) {
        flushText()
        result.add(MarkdownInline.Strikethrough(parseInlineMarkdown(text.substring(i + 2, closeIdx))))
        i = closeIdx + 2
        continue
      }
    }

    // Bold (**...** or __...__)
    if ((ch == '*' || ch == '_') && i + 1 < text.length && text[i + 1] == ch) {
      val delim = "$ch$ch"
      val canOpen = ch == '*' || (i == 0 || !text[i - 1].isWordChar())
      if (canOpen) {
        val closeIdx = findClosingDelimiter(text, i + 2, delim, wordBoundaryCheck = (ch == '_'))
        if (closeIdx > i + 2) {
          flushText()
          result.add(MarkdownInline.Strong(parseInlineMarkdown(text.substring(i + 2, closeIdx))))
          i = closeIdx + 2
          continue
        }
      }
    }

    // Emphasis (*...* or _..._), avoiding accidental splitting inside snake_case words.
    if (ch == '*' || ch == '_') {
      val delim = ch.toString()
      val canOpen = (i + 1 < text.length && !text[i + 1].isWhitespace()) &&
        (ch == '*' || i == 0 || !text[i - 1].isWordChar())
      if (canOpen) {
        val closeIdx = findClosingDelimiter(text, i + 1, delim, wordBoundaryCheck = (ch == '_'))
        if (closeIdx > i + 1 && !text[closeIdx - 1].isWhitespace()) {
          flushText()
          result.add(MarkdownInline.Emphasis(parseInlineMarkdown(text.substring(i + 1, closeIdx))))
          i = closeIdx + 1
          continue
        }
      }
    }

    buf.append(ch)
    i++
  }

  flushText()
  return result
}

private fun Char.isWordChar(): Boolean = isLetterOrDigit() || this == '_'

private fun isEscapablePunctuation(ch: Char): Boolean =
  ch in "\\`*_{}[]()#+-.!~><|"

private fun findClosingDelimiter(
  text: String,
  startIdx: Int,
  delim: String,
  wordBoundaryCheck: Boolean,
): Int {
  var idx = startIdx
  while (idx <= text.length - delim.length) {
    if (text[idx] == '\\') {
      idx += 2
      continue
    }
    if (text.startsWith(delim, idx)) {
      val afterIdx = idx + delim.length
      if (!wordBoundaryCheck || afterIdx >= text.length || !text[afterIdx].isWordChar()) {
        return idx
      }
    }
    idx++
  }
  return -1
}

private fun tryParseMarkdownLink(text: String, startBracket: Int): Triple<String, String, Int>? {
  var i = startBracket + 1
  var bracketDepth = 1
  while (i < text.length && bracketDepth > 0) {
    if (text[i] == '\\') {
      i += 2
      continue
    }
    if (text[i] == '[') bracketDepth++
    else if (text[i] == ']') bracketDepth--
    i++
  }
  if (bracketDepth != 0 || i >= text.length || text[i] != '(') return null
  val closeBracket = i - 1
  val urlStart = i + 1
  var parenDepth = 1
  var j = urlStart
  while (j < text.length && parenDepth > 0) {
    if (text[j] == '\\') {
      j += 2
      continue
    }
    if (text[j] == '(') parenDepth++
    else if (text[j] == ')') parenDepth--
    j++
  }
  if (parenDepth != 0) return null
  val rawInner = text.substring(urlStart, j - 1).trim()
  // Strip optional markdown link title: (https://example.com "Title")
  val urlOnly = if (rawInner.startsWith("<") && rawInner.contains('>')) {
    rawInner.substring(1, rawInner.indexOf('>'))
  } else {
    rawInner.split(Regex("\\s+"), limit = 2).firstOrNull().orEmpty()
  }
  val label = text.substring(startBracket + 1, closeBracket)
  return Triple(label, urlOnly, j)
}

private fun scanBareUrl(text: String, startIdx: Int): Pair<String, Int> {
  var end = startIdx
  while (end < text.length && !text[end].isWhitespace() && text[end] !in "<>\"'") {
    end++
  }
  while (end > startIdx && text[end - 1] in ".,;:!?") {
    end--
  }
  if (end > startIdx && text[end - 1] == ')') {
    val sub = text.substring(startIdx, end)
    val opens = sub.count { it == '(' }
    val closes = sub.count { it == ')' }
    if (closes > opens) {
      end--
    }
  }
  return text.substring(startIdx, end) to end
}

private fun buildMarkdownAnnotatedString(
  inlines: List<MarkdownInline>,
  baseColor: Color,
  palette: LdqColorPalette,
  inlineCodeColor: Color = palette.textPrimary,
): AnnotatedString {
  val strongColor = palette.textPrimary
  val strikeColor = palette.textMuted
  val inlineCodeBg = palette.markdownInlineCodeBg
  val linkColor = palette.markdownLink
  return buildAnnotatedString {
    fun appendInlines(items: List<MarkdownInline>) {
      for (node in items) {
        when (node) {
          is MarkdownInline.Text -> append(node.value)
          is MarkdownInline.Strong -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = strongColor)) {
            appendInlines(node.children)
          }
          is MarkdownInline.Emphasis -> withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
            appendInlines(node.children)
          }
          is MarkdownInline.Strikethrough -> withStyle(SpanStyle(textDecoration = TextDecoration.LineThrough, color = strikeColor)) {
            appendInlines(node.children)
          }
          is MarkdownInline.Code -> {
            withStyle(
              SpanStyle(
                fontFamily = FontFamily.Monospace,
                color = inlineCodeColor,
                background = inlineCodeBg,
              )
            ) {
              append(" ${node.value} ")
            }
          }
          is MarkdownInline.Link -> {
            withLink(
              LinkAnnotation.Url(
                url = node.url,
                styles = TextLinkStyles(
                  style = SpanStyle(
                    color = linkColor,
                    textDecoration = TextDecoration.Underline,
                  ),
                ),
              )
            ) {
              appendInlines(node.children)
            }
          }
        }
      }
    }

    withStyle(SpanStyle(color = baseColor)) {
      appendInlines(inlines)
    }
  }
}

@Composable
fun ReleaseNotesMarkdown(
  markdown: String,
  modifier: Modifier = Modifier,
) {
  val blocks = remember(markdown) { parseReleaseNotesMarkdown(markdown) }
  if (blocks.isEmpty()) return
  val palette = LocalLdqPalette.current

  SelectionContainer {
    Column(
      modifier = modifier,
      verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
      blocks.forEach { block ->
        when (block) {
          is MarkdownBlock.Heading -> {
            val style = when (block.level) {
              1 -> MaterialTheme.typography.titleSmall.copy(fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
              2 -> MaterialTheme.typography.titleSmall.copy(fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold)
              else -> MaterialTheme.typography.bodyMedium.copy(fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold)
            }
            Text(
              text = buildMarkdownAnnotatedString(block.inlines, TextPrimary, palette),
              style = style,
              color = TextPrimary,
              modifier = Modifier.padding(top = 2.dp),
            )
          }

          is MarkdownBlock.Paragraph -> {
            Text(
              text = buildMarkdownAnnotatedString(block.inlines, TextSecondary, palette),
              style = MaterialTheme.typography.bodySmall,
              lineHeight = 18.sp,
            )
          }

          is MarkdownBlock.BulletItem -> {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(start = (block.indentLevel * 12).dp),
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              val marker = when (block.checked) {
                true -> "☑"
                false -> "☐"
                null -> "•"
              }
              val markerColor = if (block.checked == true) StatusSuccess else TextMuted
              Text(
                text = marker,
                style = MaterialTheme.typography.bodySmall,
                color = markerColor,
              )
              Text(
                text = buildMarkdownAnnotatedString(block.inlines, TextSecondary, palette),
                style = MaterialTheme.typography.bodySmall,
                lineHeight = 18.sp,
                modifier = Modifier.weight(1f),
              )
            }
          }

          is MarkdownBlock.OrderedItem -> {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .padding(start = (block.indentLevel * 12).dp),
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              Text(
                text = "${block.number}.",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
              Text(
                text = buildMarkdownAnnotatedString(block.inlines, TextSecondary, palette),
                style = MaterialTheme.typography.bodySmall,
                lineHeight = 18.sp,
                modifier = Modifier.weight(1f),
              )
            }
          }

          is MarkdownBlock.Blockquote -> {
            Row(
              modifier = Modifier
                .fillMaxWidth()
                .height(IntrinsicSize.Min),
              horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
              Box(
                modifier = Modifier
                  .width(2.5.dp)
                  .fillMaxHeight()
                  .background(BorderStrong, RoundedCornerShape(2.dp)),
              )
              Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                block.lines.forEach { quoteLine ->
                  Text(
                    text = buildMarkdownAnnotatedString(quoteLine, TextMuted, palette),
                    style = MaterialTheme.typography.bodySmall,
                    lineHeight = 17.sp,
                  )
                }
              }
            }
          }

          is MarkdownBlock.CodeBlock -> {
            Box(
              modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(8.dp))
                .background(AppBackground)
                .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
              Text(
                text = block.code,
                style = MaterialTheme.typography.bodySmall.copy(
                  fontFamily = FontFamily.Monospace,
                  fontSize = 11.5.sp,
                  lineHeight = 16.sp,
                ),
                color = TextPrimary,
              )
            }
          }

          MarkdownBlock.ThematicBreak -> {
            HorizontalDivider(
              color = HairlineBorder,
              modifier = Modifier.padding(vertical = 2.dp),
            )
          }
        }
      }
    }
  }
}
