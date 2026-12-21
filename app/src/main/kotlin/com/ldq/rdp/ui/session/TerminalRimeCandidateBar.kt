package com.ldq.rdp.ui.session

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.ldq.rdp.input.rime.TerminalRimeUiState

private val SYLLABLE_SPACE_REGEX = Regex("(?<=[A-Za-z;]) (?=[A-Za-z;])")

/**
 * Formats Rime's space-delimited pinyin preedit into apostrophe-delimited inline display
 * (`ha ji mi` -> `ha'ji'mi`). Both characters are 1 ASCII byte, so Rime's UTF-8 cursorPos stays exact.
 */
internal fun formatInlinePreedit(preedit: String, rawInput: String): String {
  val base = preedit.ifEmpty { rawInput }
  if (base.isEmpty()) return ""
  return SYLLABLE_SPACE_REGEX.replace(base, "'")
}

/**
 * Compact single-row floating candidate bar tucked tightly beneath (or above near the bottom edge)
 * the live terminal inline preedit text.
 */
@Composable
internal fun TerminalRimeCandidateOverlay(
  state: TerminalRimeUiState,
  cursorLeftPx: Int,
  cursorTopPx: Int,
  cursorBottomPx: Int,
  viewportWidthPx: Int,
  viewportHeightPx: Int,
  bottomOverlapPx: Int,
  backgroundArgb: Int,
  foregroundArgb: Int,
  accentArgb: Int,
  isDarkTheme: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  onSelectCandidate: (Int) -> Unit,
  onPrevPage: () -> Unit,
  onNextPage: () -> Unit,
  modifier: Modifier = Modifier,
) {
  if (!state.isComposing || state.candidates.isEmpty() || viewportWidthPx <= 0 || viewportHeightPx <= 0) {
    return
  }

  val density = LocalDensity.current
  val gapPx = with(density) { 2.dp.roundToPx() }
  val edgeMarginPx = with(density) { 8.dp.roundToPx() }
  val maxCardWidthDp = with(density) {
    ((viewportWidthPx - edgeMarginPx * 2).coerceAtLeast(120)).toDp().coerceAtMost(720.dp)
  }

  var cardWidthPx by remember { mutableIntStateOf(0) }
  var cardHeightPx by remember { mutableIntStateOf(0) }

  val baseBg = Color(backgroundArgb)
  val cardBg = if (isDarkTheme) {
    Color(
      red = (baseBg.red * 0.78f + 0.14f).coerceIn(0f, 1f),
      green = (baseBg.green * 0.78f + 0.14f).coerceIn(0f, 1f),
      blue = (baseBg.blue * 0.78f + 0.15f).coerceIn(0f, 1f),
      alpha = 0.96f,
    )
  } else {
    Color(0xFFFCFCFD)
  }
  val textPrimary = Color(foregroundArgb)
  val textMuted = textPrimary.copy(alpha = if (isDarkTheme) 0.56f else 0.48f)
  val accent = Color(accentArgb)
  val highlightBg = textPrimary.copy(alpha = if (isDarkTheme) 0.11f else 0.065f)
  val borderColor = textPrimary.copy(alpha = if (isDarkTheme) 0.16f else 0.12f)
  val dividerColor = textPrimary.copy(alpha = if (isDarkTheme) 0.14f else 0.10f)

  val usableBottomPx = (viewportHeightPx - bottomOverlapPx - edgeMarginPx).coerceAtLeast(edgeMarginPx + 36)
  val preferredBelowY = cursorBottomPx + gapPx
  val yPx = if (cardHeightPx > 0 && preferredBelowY + cardHeightPx > usableBottomPx) {
    (cursorTopPx - gapPx - cardHeightPx).coerceAtLeast(edgeMarginPx)
  } else {
    preferredBelowY.coerceIn(edgeMarginPx, (usableBottomPx - cardHeightPx).coerceAtLeast(edgeMarginPx))
  }
  val maxLeftPx = (viewportWidthPx - cardWidthPx - edgeMarginPx).coerceAtLeast(edgeMarginPx)
  val xPx = cursorLeftPx.coerceIn(edgeMarginPx, maxLeftPx)

  val showPager = state.pageNo > 0 || !state.isLastPage

  Box(modifier = modifier.fillMaxSize()) {
    Surface(
      modifier = Modifier
        .offset { IntOffset(xPx, yPx) }
        .onSizeChanged { sz ->
          cardWidthPx = sz.width
          cardHeightPx = sz.height
        }
        .registerBlockingOverlay(overlayRegistry, "rime_candidates")
        .widthIn(max = maxCardWidthDp),
      shape = RoundedCornerShape(8.dp),
      color = cardBg,
      border = BorderStroke(0.8.dp, borderColor),
      shadowElevation = 6.dp,
    ) {
      Row(
        modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Row(
          modifier = Modifier
            .weight(1f, fill = false)
            .horizontalScroll(rememberScrollState()),
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(2.dp),
        ) {
          state.candidates.forEach { cand ->
            Row(
              modifier = Modifier
                .clip(RoundedCornerShape(5.dp))
                .background(if (cand.isHighlighted) highlightBg else Color.Transparent)
                .clickable { onSelectCandidate(cand.index) }
                .padding(
                  start = if (cand.isHighlighted) 3.dp else 7.dp,
                  end = 8.dp,
                  top = 4.dp,
                  bottom = 4.dp,
                ),
              verticalAlignment = Alignment.CenterVertically,
            ) {
              if (cand.isHighlighted) {
                Box(
                  modifier = Modifier
                    .padding(end = 5.dp)
                    .width(2.5.dp)
                    .height(14.dp)
                    .background(accent, RoundedCornerShape(2.dp)),
                )
              }
              Text(
                text = cand.label,
                color = if (cand.isHighlighted) textPrimary.copy(alpha = 0.88f) else textMuted,
                fontSize = 13.sp,
                lineHeight = 16.sp,
                fontWeight = FontWeight.Normal,
                modifier = Modifier.padding(end = 3.dp),
              )
              Text(
                text = cand.text,
                color = textPrimary,
                fontSize = 14.sp,
                lineHeight = 17.sp,
                fontWeight = if (cand.isHighlighted) FontWeight.Medium else FontWeight.Normal,
                maxLines = 1,
              )
              if (cand.comment.isNotEmpty()) {
                Text(
                  text = cand.comment,
                  color = textMuted,
                  fontSize = 10.sp,
                  lineHeight = 12.sp,
                  maxLines = 1,
                  modifier = Modifier.padding(start = 3.dp),
                )
              }
            }
          }
        }

        if (showPager) {
          Box(
            modifier = Modifier
              .padding(horizontal = 4.dp)
              .width(0.8.dp)
              .height(16.dp)
              .background(dividerColor),
          )
          TrianglePageButton(
            directionLeft = true,
            enabled = state.pageNo > 0,
            color = if (state.pageNo > 0) textPrimary.copy(alpha = 0.85f) else textMuted.copy(alpha = 0.35f),
            onClick = onPrevPage,
          )
          TrianglePageButton(
            directionLeft = false,
            enabled = !state.isLastPage,
            color = if (!state.isLastPage) textPrimary.copy(alpha = 0.85f) else textMuted.copy(alpha = 0.35f),
            onClick = onNextPage,
          )
        }
      }
    }
  }
}

@Composable
private fun TrianglePageButton(
  directionLeft: Boolean,
  enabled: Boolean,
  color: Color,
  onClick: () -> Unit,
) {
  Box(
    modifier = Modifier
      .size(width = 18.dp, height = 22.dp)
      .clip(RoundedCornerShape(4.dp))
      .clickable(enabled = enabled, onClick = onClick),
    contentAlignment = Alignment.Center,
  ) {
    Canvas(modifier = Modifier.size(7.dp)) {
      val w = size.width
      val h = size.height
      val path = Path().apply {
        if (directionLeft) {
          moveTo(w * 0.82f, h * 0.08f)
          lineTo(w * 0.14f, h * 0.50f)
          lineTo(w * 0.82f, h * 0.92f)
        } else {
          moveTo(w * 0.18f, h * 0.08f)
          lineTo(w * 0.86f, h * 0.50f)
          lineTo(w * 0.18f, h * 0.92f)
        }
        close()
      }
      drawPath(path = path, color = color)
    }
  }
}
