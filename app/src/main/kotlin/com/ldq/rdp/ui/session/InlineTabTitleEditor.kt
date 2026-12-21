package com.ldq.rdp.ui.session

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlin.math.hypot
import kotlin.math.roundToInt

/**
 * Pure-Compose single-line inline tab title editor driven by [InlineTitleEditorState].
 * Works identically under hardware keyboard interception, Rime composition, VirtualPcKeyboard,
 * captured immersive mouse, and finger touch without creating an Android EditText or releasing
 * pointer capture.
 */
@Composable
internal fun InlineTabTitleEditor(
  text: String,
  cursor: Int,
  anchor: Int,
  preeditDisplay: String,
  preeditCursorUtf8Bytes: Int,
  textColor: Color,
  selectionColor: Color,
  caretColor: Color,
  onSetCursor: (index: Int, extendSelection: Boolean) -> Unit,
  onSelectWordAt: (index: Int) -> Unit,
  onSelectAll: () -> Unit,
  onCancelCompositionIfActive: () -> Unit,
  onCursorWindowAnchorChanged: (leftWinPx: Int, topWinPx: Int, bottomWinPx: Int) -> Unit,
  modifier: Modifier = Modifier,
) {
  val density = LocalDensity.current
  val viewConfig = LocalViewConfiguration.current
  val scrollState = rememberScrollState()

  val selStart = minOf(cursor, anchor).coerceIn(0, text.length)
  val selEnd = maxOf(cursor, anchor).coerceIn(0, text.length)
  val hasSelection = selStart != selEnd
  val isComposing = preeditDisplay.isNotEmpty()

  // Display text inserts the active Rime preedit directly at cursor (replacing selection visually).
  val preeditStartInDisplay = selStart
  val preeditEndInDisplay = selStart + preeditDisplay.length
  val displayText = if (isComposing) {
    buildString(text.length - (selEnd - selStart) + preeditDisplay.length) {
      append(text, 0, selStart)
      append(preeditDisplay)
      append(text, selEnd, text.length)
    }
  } else {
    text
  }

  val preeditCursorCharOffset = remember(preeditDisplay, preeditCursorUtf8Bytes) {
    if (preeditDisplay.isEmpty()) 0 else utf8ByteOffsetToCharIndex(preeditDisplay, preeditCursorUtf8Bytes)
  }
  val displayCaretOffset = if (isComposing) {
    (preeditStartInDisplay + preeditCursorCharOffset).coerceIn(0, displayText.length)
  } else {
    cursor.coerceIn(0, displayText.length)
  }

  var textLayout by remember { mutableStateOf<TextLayoutResult?>(null) }
  var containerWinBounds by remember { mutableStateOf(Rect.Zero) }
  var viewportWidthPx by remember { mutableIntStateOf(0) }
  var caretVisible by remember { mutableStateOf(true) }

  // Reset caret blink to visible whenever text, cursor, selection, or preedit changes.
  LaunchedEffect(text, cursor, anchor, preeditDisplay, preeditCursorCharOffset) {
    caretVisible = true
    while (true) {
      delay(530L)
      caretVisible = !caretVisible
    }
  }

  // Keep caret horizontally visible while typing or navigating long titles.
  LaunchedEffect(displayCaretOffset, displayText, textLayout, viewportWidthPx) {
    val layout = textLayout ?: return@LaunchedEffect
    if (viewportWidthPx <= 0) return@LaunchedEffect
    val caretX = computeCaretX(layout, displayText.length, displayCaretOffset)
    val padPx = with(density) { 8.dp.toPx() }
    val curScroll = scrollState.value.toFloat()
    val targetScroll = when {
      caretX < curScroll + padPx -> (caretX - padPx).coerceAtLeast(0f)
      caretX > curScroll + viewportWidthPx - padPx -> (caretX - viewportWidthPx + padPx).coerceAtLeast(0f)
      else -> curScroll
    }
    if (kotlin.math.abs(targetScroll - curScroll) > 1f) {
      scrollState.scrollTo(targetScroll.roundToInt().coerceIn(0, scrollState.maxValue))
    }
  }

  // Report live cursor window anchor so the Rime candidate bar tucks cleanly beneath the inline preedit.
  val latestAnchorCallback by rememberUpdatedState(onCursorWindowAnchorChanged)
  LaunchedEffect(containerWinBounds, textLayout, displayCaretOffset, displayText.length, scrollState.value) {
    if (containerWinBounds.width <= 1f || containerWinBounds.height <= 1f) return@LaunchedEffect
    val layout = textLayout
    val localCaretX = if (layout != null) {
      computeCaretX(layout, displayText.length, displayCaretOffset) - scrollState.value
    } else {
      0f
    }
    val winX = (containerWinBounds.left + localCaretX)
      .coerceIn(containerWinBounds.left, containerWinBounds.right)
      .roundToInt()
    latestAnchorCallback(winX, containerWinBounds.top.roundToInt(), containerWinBounds.bottom.roundToInt())
  }

  val latestIsComposing by rememberUpdatedState(isComposing)
  val latestTextLayout by rememberUpdatedState(textLayout)
  val latestTextLen by rememberUpdatedState(text.length)
  val latestSetCursor by rememberUpdatedState(onSetCursor)
  val latestSelectWordAt by rememberUpdatedState(onSelectWordAt)
  val latestSelectAll by rememberUpdatedState(onSelectAll)
  val latestCancelComposition by rememberUpdatedState(onCancelCompositionIfActive)
  val latestScrollState by rememberUpdatedState(scrollState)

  var lastDownTimeMs by remember { mutableLongStateOf(0L) }
  var lastDownPos by remember { mutableStateOf(Offset.Zero) }
  var clickCount by remember { mutableIntStateOf(0) }

  val caretWidthPx = with(density) { 1.5.dp.toPx() }
  val dashEffect = remember(density) {
    val dash = with(density) { 3.dp.toPx() }
    val gap = with(density) { 2.dp.toPx() }
    PathEffect.dashPathEffect(floatArrayOf(dash, gap), 0f)
  }
  val dashStrokePx = with(density) { 1.2.dp.toPx() }

  Box(
    modifier = modifier
      .fillMaxHeight()
      .clipToBounds()
      .onGloballyPositioned { coords ->
        if (coords.isAttached) {
          containerWinBounds = coords.boundsInWindow()
          viewportWidthPx = coords.size.width
        }
      }
      .pointerInput(Unit) {
        val doubleTapTimeoutMs = viewConfig.doubleTapTimeoutMillis
        val touchSlop = viewConfig.touchSlop
        awaitEachGesture {
          val down = awaitFirstDown(requireUnconsumed = false)
          down.consume()
          if (latestIsComposing) {
            latestCancelComposition()
          }
          val nowMs = down.uptimeMillis
          val dist = hypot((down.position.x - lastDownPos.x).toDouble(), (down.position.y - lastDownPos.y).toDouble())
          clickCount = if (nowMs - lastDownTimeMs <= doubleTapTimeoutMs && dist <= touchSlop * 2.5f) {
            (clickCount % 3) + 1
          } else {
            1
          }
          lastDownTimeMs = nowMs
          lastDownPos = down.position

          fun offsetForLocalX(localX: Float): Int {
            val layout = latestTextLayout ?: return 0
            val contentX = (localX + latestScrollState.value).coerceAtLeast(0f)
            val y = (layout.size.height / 2f).coerceAtLeast(0f)
            return layout.getOffsetForPosition(Offset(contentX, y)).coerceIn(0, latestTextLen)
          }

          val downOffset = offsetForLocalX(down.position.x)
          when (clickCount) {
            1 -> latestSetCursor(downOffset, false)
            2 -> latestSelectWordAt(downOffset)
            else -> latestSelectAll()
          }

          var dragged = false
          val pointerId = down.id
          while (true) {
            val event = awaitPointerEvent()
            val change = event.changes.firstOrNull { it.id == pointerId } ?: break
            change.consume()
            if (!change.pressed) break
            val moveDist = hypot(
              (change.position.x - down.position.x).toDouble(),
              (change.position.y - down.position.y).toDouble(),
            )
            if (dragged || moveDist > touchSlop * 0.5f) {
              dragged = true
              val dragOffset = offsetForLocalX(change.position.x)
              latestSetCursor(dragOffset, true)
            }
          }
          if (dragged) {
            clickCount = 0
          }
        }
      },
    contentAlignment = Alignment.CenterStart,
  ) {
    Box(
      modifier = Modifier
        .horizontalScroll(scrollState)
        .padding(end = 4.dp),
      contentAlignment = Alignment.CenterStart,
    ) {
      Text(
        text = displayText,
        color = textColor,
        style = TextStyle(
          fontSize = 12.sp,
          lineHeight = 16.sp,
        ),
        maxLines = 1,
        softWrap = false,
        onTextLayout = { textLayout = it },
        modifier = Modifier.drawWithContent {
          val layout = textLayout
          if (layout != null && !isComposing && hasSelection && displayText.isNotEmpty()) {
            val x0 = computeCaretX(layout, displayText.length, selStart)
            val x1 = computeCaretX(layout, displayText.length, selEnd)
            val left = minOf(x0, x1)
            val right = maxOf(x0, x1)
            if (right > left) {
              val top = (size.height - layout.size.height) * 0.5f
              drawRect(
                color = selectionColor,
                topLeft = Offset(left, top.coerceAtLeast(0f)),
                size = androidx.compose.ui.geometry.Size(right - left, layout.size.height.toFloat()),
              )
            }
          }

          drawContent()

          if (layout != null && isComposing && preeditEndInDisplay > preeditStartInDisplay) {
            val x0 = computeCaretX(layout, displayText.length, preeditStartInDisplay)
            val x1 = computeCaretX(layout, displayText.length, preeditEndInDisplay)
            val y = ((size.height + layout.size.height) * 0.5f).coerceAtMost(size.height - 0.5f)
            drawLine(
              color = textColor.copy(alpha = 0.72f),
              start = Offset(x0, y),
              end = Offset(x1, y),
              strokeWidth = dashStrokePx,
              pathEffect = dashEffect,
            )
          }

          if (caretVisible) {
            val caretX = if (layout != null) {
              computeCaretX(layout, displayText.length, displayCaretOffset)
            } else {
              0f
            }
            val lineH = (layout?.size?.height?.toFloat() ?: size.height).coerceAtMost(size.height)
            val top = ((size.height - lineH) * 0.5f).coerceAtLeast(0f)
            drawLine(
              color = caretColor,
              start = Offset(caretX, top),
              end = Offset(caretX, top + lineH),
              strokeWidth = caretWidthPx,
            )
          }
        },
      )
    }
  }
}

private fun computeCaretX(layout: TextLayoutResult, textLength: Int, offset: Int): Float {
  if (textLength <= 0) return 0f
  val clamped = offset.coerceIn(0, textLength)
  return if (clamped < textLength) {
    layout.getBoundingBox(clamped).left
  } else {
    layout.getBoundingBox(textLength - 1).right
  }
}

private fun utf8ByteOffsetToCharIndex(text: String, utf8ByteOffset: Int): Int {
  if (utf8ByteOffset <= 0) return 0
  var bytes = 0
  var i = 0
  while (i < text.length && bytes < utf8ByteOffset) {
    val cp = text.codePointAt(i)
    bytes += when {
      cp <= 0x7F -> 1
      cp <= 0x7FF -> 2
      cp <= 0xFFFF -> 3
      else -> 4
    }
    i += Character.charCount(cp)
  }
  return i.coerceIn(0, text.length)
}
