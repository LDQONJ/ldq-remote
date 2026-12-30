package com.ldq.rdp.ui.components

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.view.View
import android.view.ViewConfiguration
import androidx.annotation.DrawableRes
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.MutatePriority
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerId
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.changedToDown
import androidx.compose.ui.input.pointer.changedToUpIgnoreConsumed
import androidx.compose.ui.input.pointer.isPrimaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.sign
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import com.ldq.rdp.R
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary

@Composable
fun StatusDot(
  color: Color,
  modifier: Modifier = Modifier,
) {
  Box(
    modifier = modifier
      .size(7.dp)
      .clip(CircleShape)
      .background(color),
  )
}

@Composable
fun MinimalTag(
  text: String,
  modifier: Modifier = Modifier,
  textColor: Color = TextSecondary,
  leadingGlyph: MinimalGlyph? = null,
  tinted: Boolean = false,
) {
  val palette = LocalLdqPalette.current
  val containerBg = if (tinted) {
    textColor.copy(alpha = if (palette.isLight) 0.10f else 0.15f)
  } else {
    SurfaceElevated
  }
  val borderCol = if (tinted) {
    textColor.copy(alpha = if (palette.isLight) 0.30f else 0.38f)
  } else {
    HairlineBorder
  }
  Surface(
    modifier = modifier,
    shape = RoundedCornerShape(6.dp),
    color = containerBg,
    border = BorderStroke(if (tinted) 0.8.dp else 0.5.dp, borderCol),
  ) {
    val iconOnly = text.isEmpty() && leadingGlyph != null
    Row(
      modifier = Modifier.padding(
        horizontal = if (iconOnly) 5.dp else 8.dp,
        vertical = if (iconOnly) 3.dp else 3.dp,
      ),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
      if (leadingGlyph != null) {
        MinimalVectorIcon(
          glyph = leadingGlyph,
          tint = textColor,
          modifier = Modifier.size(if (iconOnly) 13.dp else 12.dp),
        )
      }
      if (text.isNotEmpty()) {
        Text(
          text = text,
          style = MaterialTheme.typography.labelSmall,
          color = textColor,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
        )
      }
    }
  }
}

@Composable
fun MinimalChip(
  label: String,
  selected: Boolean,
  onClick: () -> Unit,
  modifier: Modifier = Modifier,
  enabled: Boolean = true,
  contentPadding: PaddingValues = PaddingValues(horizontal = 11.dp, vertical = 6.dp),
) {
  val bg = if (selected) AccentWhite else SurfaceSubtle
  val fg = if (!enabled) TextMuted.copy(alpha = 0.6f) else if (selected) AccentOnWhite else TextSecondary
  val border = if (selected) AccentWhite else HairlineBorder
  Surface(
    modifier = modifier
      .clip(RoundedCornerShape(8.dp))
      .clickable(enabled = enabled, onClick = onClick),
    shape = RoundedCornerShape(8.dp),
    color = bg.copy(alpha = if (enabled) 1f else 0.55f),
    border = BorderStroke(1.dp, border),
  ) {
    Text(
      text = label,
      modifier = Modifier.padding(contentPadding),
      style = MaterialTheme.typography.labelMedium,
      fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
      color = fg,
      maxLines = 1,
      softWrap = false,
    )
  }
}

@Composable
fun SegmentedControl(
  options: List<String>,
  selectedIndex: Int,
  onSelect: (Int) -> Unit,
  modifier: Modifier = Modifier,
) {
  Surface(
    modifier = modifier,
    shape = RoundedCornerShape(10.dp),
    color = AppBackground,
    border = BorderStroke(1.dp, HairlineBorder),
  ) {
    Row(
      modifier = Modifier.padding(3.dp),
      horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
      options.forEachIndexed { idx, label ->
        val selected = idx == selectedIndex
        Surface(
          modifier = Modifier
            .weight(1f)
            .clip(RoundedCornerShape(7.dp))
            .clickable { onSelect(idx) },
          shape = RoundedCornerShape(7.dp),
          color = if (selected) SurfaceElevated else Color.Transparent,
          border = if (selected) BorderStroke(0.5.dp, BorderStrong) else null,
        ) {
          Box(
            modifier = Modifier.padding(vertical = 7.dp, horizontal = 10.dp),
            contentAlignment = Alignment.Center,
          ) {
            Text(
              text = label,
              style = MaterialTheme.typography.labelMedium,
              fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
              color = if (selected) TextPrimary else TextSecondary,
              maxLines = 1,
              softWrap = false,
            )
          }
        }
      }
    }
  }
}

@Composable
fun MinimalSectionTitle(
  text: String,
  modifier: Modifier = Modifier,
) {
  Text(
    text = text,
    modifier = modifier,
    style = MaterialTheme.typography.labelMedium,
    fontWeight = FontWeight.Medium,
    color = TextSecondary,
  )
}

@Composable
fun MinimalSwitchRow(
  title: String,
  subtitle: String? = null,
  checked: Boolean,
  enabled: Boolean = true,
  onCheckedChange: (Boolean) -> Unit,
) {
  Row(
    modifier = Modifier
      .fillMaxWidth()
      .clip(RoundedCornerShape(8.dp))
      .toggleable(
        value = checked,
        enabled = enabled,
        role = Role.Switch,
        onValueChange = onCheckedChange,
      )
      .padding(vertical = 2.dp),
    horizontalArrangement = Arrangement.SpaceBetween,
    verticalAlignment = Alignment.CenterVertically,
  ) {
    Column(
      modifier = Modifier.weight(1f),
      verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
      Text(
        text = title,
        style = MaterialTheme.typography.bodyMedium,
        color = if (enabled) TextPrimary else TextMuted,
      )
      if (!subtitle.isNullOrBlank()) {
        Text(
          text = subtitle,
          fontSize = 11.sp,
          lineHeight = 14.sp,
          color = TextMuted,
        )
      }
    }
    Spacer(modifier = Modifier.width(12.dp))
    MinimalToggleSwitch(checked = checked, enabled = enabled)
  }
}

@Composable
fun MinimalToggleSwitch(
  checked: Boolean,
  enabled: Boolean = true,
  modifier: Modifier = Modifier,
) {
  val trackWidth = 36.dp
  val trackHeight = 20.dp
  val thumbSize = 14.dp
  val inset = 3.dp
  val thumbOffset by animateDpAsState(
    targetValue = if (checked) trackWidth - thumbSize - inset else inset,
    animationSpec = tween(durationMillis = 140),
    label = "minimal_switch_thumb",
  )
  val trackColor by animateColorAsState(
    targetValue = when {
      !enabled -> SurfaceElevated
      checked -> AccentWhite
      else -> AppBackground
    },
    animationSpec = tween(durationMillis = 140),
    label = "minimal_switch_track",
  )
  val borderColor by animateColorAsState(
    targetValue = when {
      !enabled -> HairlineBorder
      checked -> AccentWhite
      else -> BorderStrong
    },
    animationSpec = tween(durationMillis = 140),
    label = "minimal_switch_border",
  )
  val thumbColor by animateColorAsState(
    targetValue = when {
      !enabled -> TextMuted
      checked -> AccentOnWhite
      else -> TextSecondary
    },
    animationSpec = tween(durationMillis = 140),
    label = "minimal_switch_thumb_color",
  )

  Box(
    modifier = modifier
      .size(width = trackWidth, height = trackHeight)
      .clip(CircleShape)
      .background(trackColor)
      .border(1.dp, borderColor, CircleShape),
    contentAlignment = Alignment.CenterStart,
  ) {
    Box(
      modifier = Modifier
        .offset(x = thumbOffset)
        .size(thumbSize)
        .clip(CircleShape)
        .background(thumbColor),
    )
  }
}

@Composable
fun MinimalSlider(
  value: Float,
  onValueChange: (Float) -> Unit,
  valueRange: ClosedFloatingPointRange<Float> = 0f..1f,
  onValueChangeFinished: (() -> Unit)? = null,
  enabled: Boolean = true,
  modifier: Modifier = Modifier,
) {
  val span = (valueRange.endInclusive - valueRange.start).coerceAtLeast(0.0001f)
  val fraction = ((value - valueRange.start) / span).coerceIn(0f, 1f)
  val liveOnValueChange = rememberUpdatedState(onValueChange)
  val liveOnFinished = rememberUpdatedState(onValueChangeFinished)
  var widthPx by remember { mutableFloatStateOf(1f) }
  var isDragging by remember { mutableStateOf(false) }

  Box(
    modifier = modifier
      .fillMaxWidth()
      .height(24.dp)
      .onSizeChanged { widthPx = it.width.toFloat().coerceAtLeast(1f) }
      .pointerInput(enabled, valueRange) {
        if (!enabled) return@pointerInput
        awaitEachGesture {
          val down = awaitFirstDown(requireUnconsumed = false)
          down.consume()
          isDragging = true
          val padPx = 7.dp.toPx()
          fun emitAt(xPx: Float) {
            val usable = (widthPx - padPx * 2f).coerceAtLeast(1f)
            val f = ((xPx - padPx) / usable).coerceIn(0f, 1f)
            liveOnValueChange.value(valueRange.start + f * span)
          }
          emitAt(down.position.x)
          while (true) {
            val event = awaitPointerEvent()
            val change = event.changes.firstOrNull { it.id == down.id } ?: event.changes.firstOrNull()
            if (change == null || !change.pressed) {
              change?.consume()
              break
            }
            emitAt(change.position.x)
            change.consume()
          }
          isDragging = false
          liveOnFinished.value?.invoke()
        }
      },
    contentAlignment = Alignment.Center,
  ) {
    val inactiveColor = BorderStrong.copy(alpha = if (enabled) 0.72f else 0.35f)
    val activeColor = if (enabled) AccentWhite else TextMuted
    val thumbHaloColor = AppBackground
    Canvas(modifier = Modifier.fillMaxWidth().height(24.dp)) {
      val padPx = 7.dp.toPx()
      val centerY = size.height / 2f
      val startX = padPx
      val endX = (size.width - padPx).coerceAtLeast(startX)
      val activeX = startX + (endX - startX) * fraction
      val trackHeightPx = 3.5.dp.toPx()

      drawLine(
        color = inactiveColor,
        start = Offset(startX, centerY),
        end = Offset(endX, centerY),
        strokeWidth = trackHeightPx,
        cap = StrokeCap.Round,
      )
      if (activeX > startX) {
        drawLine(
          color = activeColor,
          start = Offset(startX, centerY),
          end = Offset(activeX, centerY),
          strokeWidth = trackHeightPx,
          cap = StrokeCap.Round,
        )
      }
      if (isDragging) {
        drawCircle(
          color = activeColor.copy(alpha = 0.20f),
          radius = 10.dp.toPx(),
          center = Offset(activeX, centerY),
        )
      }
      drawCircle(
        color = thumbHaloColor,
        radius = 7.dp.toPx(),
        center = Offset(activeX, centerY),
      )
      drawCircle(
        color = activeColor,
        radius = 6.dp.toPx(),
        center = Offset(activeX, centerY),
      )
    }
  }
}

val LocalTextInputFocusObserver = compositionLocalOf<((Any, Boolean) -> Unit)?> { null }

@Composable
fun MinimalCompactTextField(
  value: String,
  onValueChange: (String) -> Unit,
  modifier: Modifier = Modifier,
  label: String? = null,
  placeholder: String? = null,
  supportingText: String? = null,
  visualTransformation: VisualTransformation = VisualTransformation.None,
  fontFamily: FontFamily = FontFamily.Default,
) {
  val interactionSource = remember { MutableInteractionSource() }
  val isFocused by interactionSource.collectIsFocusedAsState()
  val borderColor = if (isFocused) AccentWhite.copy(alpha = 0.72f) else HairlineBorder
  val focusObserver = LocalTextInputFocusObserver.current
  val fieldToken = remember { Any() }

  DisposableEffect(fieldToken, focusObserver) {
    onDispose {
      focusObserver?.invoke(fieldToken, false)
    }
  }

  Column(
    modifier = modifier,
    verticalArrangement = Arrangement.spacedBy(4.dp),
  ) {
    if (!label.isNullOrBlank()) {
      Text(
        text = label,
        fontSize = 11.sp,
        lineHeight = 14.sp,
        color = if (isFocused) TextPrimary else TextSecondary,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
      )
    }
    BasicTextField(
      value = value,
      onValueChange = onValueChange,
      modifier = Modifier.onFocusChanged { focusState ->
        focusObserver?.invoke(fieldToken, focusState.isFocused)
      },
      singleLine = true,
      maxLines = 1,
      interactionSource = interactionSource,
      visualTransformation = visualTransformation,
      cursorBrush = SolidColor(AccentWhite),
      textStyle = TextStyle(
        fontSize = 12.5.sp,
        lineHeight = 16.sp,
        fontFamily = fontFamily,
        color = TextPrimary,
      ),
      decorationBox = { innerTextField ->
        Box(
          modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 34.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(AppBackground)
            .border(1.dp, borderColor, RoundedCornerShape(8.dp))
            .padding(horizontal = 10.dp, vertical = 7.dp),
          contentAlignment = Alignment.CenterStart,
        ) {
          if (value.isEmpty() && !placeholder.isNullOrEmpty()) {
            Text(
              text = placeholder,
              fontSize = 12.sp,
              lineHeight = 16.sp,
              fontFamily = fontFamily,
              color = TextMuted,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
          innerTextField()
        }
      },
    )
    if (!supportingText.isNullOrBlank()) {
      Text(
        text = supportingText,
        fontSize = 10.5.sp,
        lineHeight = 13.sp,
        color = TextMuted,
      )
    }
  }
}

@Composable
fun minimalTextFieldColors() = OutlinedTextFieldDefaults.colors(
  focusedBorderColor = BorderStrong,
  unfocusedBorderColor = HairlineBorder,
  focusedLabelColor = TextSecondary,
  unfocusedLabelColor = TextMuted,
  focusedTextColor = TextPrimary,
  unfocusedTextColor = TextPrimary,
  cursorColor = AccentWhite,
  focusedContainerColor = AppBackground,
  unfocusedContainerColor = AppBackground,
)

enum class MinimalGlyph {
  POWER,
  VOLUME_ON,
  VOLUME_OFF,
  MIC_ON,
  MIC_OFF,
  KEYBOARD,
  FLOATING_WINDOW,
  MONITOR,
  EYE,
  FULLSCREEN,
  REFRESH,
  CONTROL_PANEL,
  CHEVRON_RIGHT,
  CHEVRON_DOWN,
  CHEVRON_LEFT,
  NAV_DISPLAY,
  NAV_NOTIFY,
  NAV_INPUT,
  NAV_SECURITY,
  NAV_NETWORK,
  NAV_TERMINAL,
  NAV_FILES,
  NAV_PORT_FORWARD,
  NAV_P2P,
  NAV_AUDIO,
  NAV_MORE,
  CONTROLLED,
  OS_ANDROID,
  OS_LINUX,
  OS_MACOS,
  KEY_ENTER,
  KEY_BACKSPACE,
  KEY_ARROW_UP,
  KEY_ARROW_DOWN,
  KEY_ARROW_LEFT,
  KEY_ARROW_RIGHT,
}

@Composable
fun MinimalVectorIcon(
  glyph: MinimalGlyph,
  tint: Color,
  modifier: Modifier = Modifier.size(18.dp),
) {
  val drawableRes = when (glyph) {
    MinimalGlyph.POWER -> R.drawable.ic_ctrl_power
    MinimalGlyph.VOLUME_ON -> R.drawable.ic_ctrl_volume
    MinimalGlyph.VOLUME_OFF -> R.drawable.ic_ctrl_volume_muted
    MinimalGlyph.MIC_ON -> R.drawable.ic_mic_on
    MinimalGlyph.MIC_OFF -> R.drawable.ic_mic_off
    MinimalGlyph.KEYBOARD -> R.drawable.ic_ctrl_keyboard
    MinimalGlyph.FLOATING_WINDOW -> R.drawable.ic_ctrl_pip
    MinimalGlyph.EYE -> R.drawable.ic_ctrl_view_only
    MinimalGlyph.FULLSCREEN -> R.drawable.ic_ctrl_fullscreen
    MinimalGlyph.REFRESH -> R.drawable.ic_ctrl_refresh
    MinimalGlyph.CONTROL_PANEL -> R.drawable.ic_ctrl_panel
    MinimalGlyph.NAV_DISPLAY -> R.drawable.ic_nav_display
    MinimalGlyph.NAV_NOTIFY -> R.drawable.ic_nav_notification
    MinimalGlyph.NAV_INPUT -> R.drawable.ic_nav_input
    MinimalGlyph.NAV_SECURITY -> R.drawable.ic_nav_security
    MinimalGlyph.NAV_NETWORK -> R.drawable.ic_nav_network
    MinimalGlyph.NAV_TERMINAL -> R.drawable.ic_nav_terminal
    MinimalGlyph.NAV_FILES -> R.drawable.ic_nav_files
    MinimalGlyph.NAV_PORT_FORWARD -> R.drawable.ic_nav_port_forward
    MinimalGlyph.NAV_P2P -> R.drawable.ic_nav_p2p
    MinimalGlyph.NAV_AUDIO -> R.drawable.ic_nav_audio
    MinimalGlyph.NAV_MORE -> R.drawable.ic_nav_more
    MinimalGlyph.CONTROLLED -> R.drawable.ic_controlled
    MinimalGlyph.OS_ANDROID -> R.drawable.ic_os_android
    MinimalGlyph.OS_LINUX -> R.drawable.ic_os_linux
    MinimalGlyph.OS_MACOS -> R.drawable.ic_os_macos
    MinimalGlyph.KEY_ENTER -> R.drawable.ic_key_enter
    MinimalGlyph.KEY_BACKSPACE -> R.drawable.ic_key_backspace
    MinimalGlyph.KEY_ARROW_UP -> R.drawable.ic_key_up
    MinimalGlyph.KEY_ARROW_DOWN -> R.drawable.ic_key_down
    MinimalGlyph.KEY_ARROW_LEFT -> R.drawable.ic_key_left
    MinimalGlyph.KEY_ARROW_RIGHT -> R.drawable.ic_key_right
    MinimalGlyph.MONITOR,
    MinimalGlyph.CHEVRON_RIGHT,
    MinimalGlyph.CHEVRON_DOWN,
    MinimalGlyph.CHEVRON_LEFT -> null
  }
  if (drawableRes != null) {
    Icon(
      painter = painterResource(id = drawableRes),
      contentDescription = null,
      tint = tint,
      modifier = modifier,
    )
    return
  }

  Canvas(modifier = modifier) {
    val w = size.width
    val h = size.height
    val strokePx = (minOf(w, h) * 0.078f).coerceAtLeast(1.2f.dp.toPx())
    val stroke = Stroke(width = strokePx, cap = StrokeCap.Round, join = StrokeJoin.Round)

    when (glyph) {
      MinimalGlyph.MONITOR -> {
        drawRoundRect(
          color = tint,
          topLeft = Offset(w * 0.10f, h * 0.16f),
          size = Size(w * 0.80f, h * 0.54f),
          cornerRadius = CornerRadius(w * 0.10f, w * 0.10f),
          style = stroke,
        )
        drawLine(
          color = tint,
          start = Offset(w * 0.50f, h * 0.70f),
          end = Offset(w * 0.50f, h * 0.86f),
          strokeWidth = strokePx,
          cap = StrokeCap.Round,
        )
        drawLine(
          color = tint,
          start = Offset(w * 0.30f, h * 0.86f),
          end = Offset(w * 0.70f, h * 0.86f),
          strokeWidth = strokePx,
          cap = StrokeCap.Round,
        )
      }

      MinimalGlyph.CHEVRON_RIGHT -> {
        val p = Path().apply {
          moveTo(w * 0.36f, h * 0.22f)
          lineTo(w * 0.66f, h * 0.50f)
          lineTo(w * 0.36f, h * 0.78f)
        }
        drawPath(p, color = tint, style = stroke)
      }

      MinimalGlyph.CHEVRON_LEFT -> {
        val p = Path().apply {
          moveTo(w * 0.64f, h * 0.22f)
          lineTo(w * 0.34f, h * 0.50f)
          lineTo(w * 0.64f, h * 0.78f)
        }
        drawPath(p, color = tint, style = stroke)
      }

      MinimalGlyph.CHEVRON_DOWN -> {
        val p = Path().apply {
          moveTo(w * 0.22f, h * 0.36f)
          lineTo(w * 0.50f, h * 0.66f)
          lineTo(w * 0.78f, h * 0.36f)
        }
        drawPath(p, color = tint, style = stroke)
      }

      else -> Unit
    }
  }
}

internal enum class MouseDragStartDecision {
  PENDING,
  START,
  IGNORE_VERTICAL,
}

/** Converts vertical mouse wheel scroll delta into horizontal scroll delta when vertical wheel input dominates. */
internal fun resolveMouseWheelHorizontalScrollDeltaPx(
  scrollDeltaX: Float,
  scrollDeltaY: Float,
  verticalStepPx: Float,
): Float {
  if (verticalStepPx <= 0f) return 0f
  if (abs(scrollDeltaY) <= abs(scrollDeltaX) || scrollDeltaY == 0f) return 0f
  return scrollDeltaY * verticalStepPx
}

/** Decides whether a physical mouse movement exceeds touch slop horizontally or turns vertical. */
internal fun resolveMouseHorizontalDragStart(
  totalDx: Float,
  totalDy: Float,
  touchSlop: Float,
): MouseDragStartDecision {
  val slop = touchSlop.coerceAtLeast(0f)
  val absX = abs(totalDx)
  val absY = abs(totalDy)
  if (absY > slop && absY > absX) {
    return MouseDragStartDecision.IGNORE_VERTICAL
  }
  if (absX > slop && absX >= absY) {
    return MouseDragStartDecision.START
  }
  return MouseDragStartDecision.PENDING
}

/** Subtracts the initial touch slop distance when entering mouse drag so content does not jump forward. */
internal fun consumeInitialMouseDragSlopDelta(
  totalDx: Float,
  touchSlop: Float,
): Float {
  val slop = touchSlop.coerceAtLeast(0f)
  if (abs(totalDx) <= slop) return 0f
  return totalDx - sign(totalDx) * slop
}

private fun resolveMouseWheelStepPx(
  view: View,
  density: Density,
): Float {
  val configured = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
    ViewConfiguration.get(view.context).scaledVerticalScrollFactor
  } else {
    0f
  }
  return if (configured > 0f) configured else with(density) { 64.dp.toPx() }
}

private suspend fun drainAndApplyMouseWheelHorizontalScroll(
  scrollState: ScrollState,
  wheelChannel: Channel<Float>,
) {
  while (true) {
    var pendingDelta = wheelChannel.receive()
    try {
      scrollState.scroll(MutatePriority.Default) {
        var lastFrameNanos = 0L
        while (abs(pendingDelta) > 0.5f) {
          while (true) {
            val queued = wheelChannel.tryReceive().getOrNull() ?: break
            pendingDelta += queued
          }
          val minRemaining = -scrollState.value.toFloat()
          val maxRemaining = (scrollState.maxValue - scrollState.value).toFloat()
          pendingDelta = pendingDelta.coerceIn(minRemaining, maxRemaining)
          if (abs(pendingDelta) <= 0.5f) break

          val frameFraction = withFrameNanos { frameNanos ->
            if (lastFrameNanos == 0L) {
              lastFrameNanos = frameNanos
              0.35f
            } else {
              val dtSeconds = ((frameNanos - lastFrameNanos) / 1_000_000_000f)
                .coerceIn(0.004f, 0.05f)
              lastFrameNanos = frameNanos
              (1f - exp(-20f * dtSeconds)).coerceIn(0.15f, 1f)
            }
          }
          val step = if (abs(pendingDelta) <= 2f) pendingDelta else pendingDelta * frameFraction
          val consumed = scrollBy(step)
          pendingDelta -= step
          if (consumed == 0f) break
        }
      }
    } catch (_: CancellationException) {
      currentCoroutineContext().ensureActive()
    }
  }
}

/** Enables physical mouse wheel scrolling and primary-button dragging for horizontally scrollable bars. */
@Composable
fun Modifier.mouseHorizontalScroll(
  scrollState: ScrollState,
  dragEnabled: Boolean = true,
): Modifier {
  val view = LocalView.current
  val density = LocalDensity.current
  val stepPx = remember(view, density) { resolveMouseWheelStepPx(view, density) }
  val latestDragEnabled by rememberUpdatedState(dragEnabled)

  return this.pointerInput(scrollState, stepPx) {
    val wheelChannel = Channel<Float>(Channel.UNLIMITED)
    coroutineScope {
      var wheelJob: Job? = null
      fun ensureWheelJobRunning() {
        if (wheelJob?.isActive == true) return
        wheelJob = launch {
          drainAndApplyMouseWheelHorizontalScroll(scrollState, wheelChannel)
        }
      }

      // Inspect Initial pass so overflowing horizontal bars intercept mouse wheel/drag before parent
      // vertical scrolling or child click handlers consume/trigger on the same pointer stream.
      awaitPointerEventScope {
        var activePointerId: PointerId? = null
        var startX = 0f
        var startY = 0f
        var lastX = 0f
        var dragging = false
        var ignoredVertical = false

        while (true) {
          val event = awaitPointerEvent(PointerEventPass.Initial)
          if (event.type == PointerEventType.Scroll) {
            if (scrollState.maxValue > 0 && event.changes.none { it.isConsumed }) {
              var sumX = 0f
              var sumY = 0f
              event.changes.forEach { change ->
                sumX += change.scrollDelta.x
                sumY += change.scrollDelta.y
              }
              val deltaPx = resolveMouseWheelHorizontalScrollDeltaPx(
                scrollDeltaX = sumX,
                scrollDeltaY = sumY,
                verticalStepPx = stepPx,
              )
              if (deltaPx != 0f) {
                ensureWheelJobRunning()
                wheelChannel.trySend(deltaPx)
                event.changes.forEach { it.consume() }
              }
            }
            continue
          }

          if (event.type == PointerEventType.Enter || event.type == PointerEventType.Exit) {
            continue
          }

          val currentId = activePointerId
          if (currentId == null) {
            val candidate = event.changes.firstOrNull {
              it.type == PointerType.Mouse && !it.isConsumed && it.changedToDown()
            }
            if (candidate != null && latestDragEnabled && scrollState.maxValue > 0 && event.buttons.isPrimaryPressed) {
              activePointerId = candidate.id
              startX = candidate.position.x
              startY = candidate.position.y
              lastX = startX
              dragging = false
              ignoredVertical = false
            }
            continue
          }

          if (!latestDragEnabled) {
            activePointerId = null
            dragging = false
            ignoredVertical = false
            continue
          }

          val tracked = event.changes.firstOrNull { it.id == currentId }
          if (tracked == null || !tracked.pressed || tracked.changedToUpIgnoreConsumed()) {
            if (dragging && tracked != null) {
              tracked.consume()
            }
            activePointerId = null
            dragging = false
            ignoredVertical = false
            continue
          }

          if (ignoredVertical) continue

          if (dragging) {
            val deltaX = tracked.position.x - lastX
            lastX = tracked.position.x
            if (deltaX != 0f) {
              scrollState.dispatchRawDelta(-deltaX)
            }
            tracked.consume()
          } else {
            val totalDx = tracked.position.x - startX
            val totalDy = tracked.position.y - startY
            val slop = viewConfiguration.touchSlop
            when (resolveMouseHorizontalDragStart(totalDx, totalDy, slop)) {
              MouseDragStartDecision.START -> {
                wheelJob?.cancel()
                while (wheelChannel.tryReceive().isSuccess) {
                  // Discard pending wheel momentum once a manual mouse drag takes over.
                }
                dragging = true
                val initialDrag = consumeInitialMouseDragSlopDelta(totalDx, slop)
                if (initialDrag != 0f) {
                  scrollState.dispatchRawDelta(-initialDrag)
                }
                lastX = tracked.position.x
                tracked.consume()
              }
              MouseDragStartDecision.IGNORE_VERTICAL -> {
                ignoredVertical = true
              }
              MouseDragStartDecision.PENDING -> Unit
            }
          }
        }
      }
    }
  }
}

internal fun computePanelQuickTileWidthDp(
  availableWidthDp: Float,
  tileCount: Int,
  spacingDp: Float = 6f,
  minTileWidthDp: Float = 68f,
): Float {
  if (tileCount <= 0 || availableWidthDp <= 0f) return minTileWidthDp
  val evenWidth = (availableWidthDp - spacingDp * (tileCount - 1).coerceAtLeast(0)) / tileCount
  return maxOf(evenWidth, minTileWidthDp)
}

@Composable
fun PanelQuickTileRow(
  tileCount: Int,
  modifier: Modifier = Modifier,
  spacing: Dp = 6.dp,
  minTileWidth: Dp = 68.dp,
  content: @Composable (tileModifier: Modifier) -> Unit,
) {
  BoxWithConstraints(modifier = modifier.fillMaxWidth()) {
    val tileWidth = computePanelQuickTileWidthDp(
      availableWidthDp = maxWidth.value,
      tileCount = tileCount,
      spacingDp = spacing.value,
      minTileWidthDp = minTileWidth.value,
    ).dp
    val horizontalScrollState = rememberScrollState()
    Row(
      modifier = Modifier
        .fillMaxWidth()
        .mouseHorizontalScroll(horizontalScrollState)
        .horizontalScroll(horizontalScrollState),
      horizontalArrangement = Arrangement.spacedBy(spacing),
    ) {
      content(Modifier.width(tileWidth))
    }
  }
}

@Composable
fun PanelQuickTile(
  label: String,
  glyph: MinimalGlyph = MinimalGlyph.MONITOR,
  active: Boolean = false,
  danger: Boolean = false,
  enabled: Boolean = true,
  isDragging: Boolean = false,
  onClick: () -> Unit,
  modifier: Modifier = Modifier,
  @DrawableRes iconRes: Int? = null,
  tileHeight: Dp = 62.dp,
  iconSize: Dp = 20.dp,
  verticalSpacing: Dp = 2.dp,
) {
  val baseBg = when {
    danger -> StatusDanger.copy(alpha = 0.11f)
    active -> AccentWhite
    else -> SurfaceElevated
  }
  val baseBorder = when {
    isDragging -> Color(0xFF3B82F6)
    danger -> StatusDanger.copy(alpha = 0.45f)
    active -> AccentWhite
    else -> HairlineBorder
  }
  val baseFg = when {
    isDragging && !active && !danger -> TextPrimary
    danger -> StatusDanger
    active -> AccentOnWhite
    else -> TextSecondary
  }
  val bg = if (enabled) baseBg else baseBg.copy(alpha = baseBg.alpha * 0.55f)
  val border = if (enabled || isDragging) baseBorder else baseBorder.copy(alpha = baseBorder.alpha * 0.45f)
  val fg = if (enabled) baseFg else baseFg.copy(alpha = 0.38f)
  Surface(
    modifier = modifier
      .height(tileHeight)
      .clip(RoundedCornerShape(12.dp))
      .clickable(enabled = enabled && !isDragging, onClick = onClick),
    shape = RoundedCornerShape(12.dp),
    color = bg,
    border = BorderStroke(if (isDragging) 1.5.dp else 1.dp, border),
  ) {
    Column(
      modifier = Modifier
        .fillMaxSize()
        .padding(horizontal = 4.dp, vertical = 4.dp),
      horizontalAlignment = Alignment.CenterHorizontally,
      verticalArrangement = Arrangement.spacedBy(verticalSpacing, Alignment.CenterVertically),
    ) {
      if (iconRes != null) {
        Icon(
          painter = painterResource(id = iconRes),
          contentDescription = label,
          tint = fg,
          modifier = Modifier.size(iconSize),
        )
      } else {
        MinimalVectorIcon(glyph = glyph, tint = fg, modifier = Modifier.size(iconSize))
      }
      Text(
        text = label,
        style = TextStyle(
          fontSize = 11.sp,
          lineHeight = 13.sp,
          fontWeight = if (active || danger) FontWeight.SemiBold else FontWeight.Medium,
          platformStyle = PlatformTextStyle(includeFontPadding = false),
          lineHeightStyle = LineHeightStyle(
            alignment = LineHeightStyle.Alignment.Center,
            trim = LineHeightStyle.Trim.Both,
          ),
        ),
        color = fg,
        maxLines = 1,
        softWrap = false,
        overflow = TextOverflow.Ellipsis,
      )
    }
  }
}

@Composable
fun PanelNavRow(
  title: String,
  value: String = "",
  onClick: () -> Unit,
  expanded: Boolean? = null,
  leadingGlyph: MinimalGlyph? = null,
  modifier: Modifier = Modifier,
) {
  val chevronGlyph = when (expanded) {
    true -> MinimalGlyph.CHEVRON_DOWN
    else -> MinimalGlyph.CHEVRON_RIGHT
  }
  Row(
    modifier = modifier
      .fillMaxWidth()
      .clip(RoundedCornerShape(8.dp))
      .clickable(onClick = onClick)
      .padding(horizontal = 2.dp, vertical = 10.dp),
    horizontalArrangement = Arrangement.SpaceBetween,
    verticalAlignment = Alignment.CenterVertically,
  ) {
    Row(
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
      if (leadingGlyph != null) {
        MinimalVectorIcon(
          glyph = leadingGlyph,
          tint = TextSecondary,
          modifier = Modifier.size(16.dp),
        )
      }
      Text(
        text = title,
        style = MaterialTheme.typography.bodyMedium,
        color = TextPrimary,
        maxLines = 1,
        softWrap = false,
      )
    }
    Row(
      modifier = Modifier
        .weight(1f, fill = false)
        .padding(start = 10.dp),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
      if (value.isNotBlank()) {
        Text(
          text = value,
          style = MaterialTheme.typography.labelMedium,
          color = TextSecondary,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
          modifier = Modifier.weight(1f, fill = false),
        )
      }
      MinimalVectorIcon(glyph = chevronGlyph, tint = TextMuted, modifier = Modifier.size(14.dp))
    }
  }
}

@Composable
fun DeviceMonitorBadge(
  statusColor: Color,
  modifier: Modifier = Modifier,
) {
  Box(modifier = modifier.size(40.dp)) {
    Surface(
      modifier = Modifier.size(40.dp),
      shape = RoundedCornerShape(10.dp),
      color = SurfaceElevated,
      border = BorderStroke(1.dp, HairlineBorder),
    ) {
      Box(contentAlignment = Alignment.Center) {
        MinimalVectorIcon(
          glyph = MinimalGlyph.MONITOR,
          tint = TextSecondary,
          modifier = Modifier.size(20.dp),
        )
      }
    }
    Box(
      modifier = Modifier
        .align(Alignment.BottomEnd)
        .offset(x = 2.dp, y = 2.dp)
        .size(10.dp)
        .clip(CircleShape)
        .background(statusColor)
        .border(2.dp, AppBackground, CircleShape),
    )
  }
}

@Composable
fun WindowsOsBadge(
  online: Boolean,
  modifier: Modifier = Modifier,
) {
  val palette = LocalLdqPalette.current
  val offlineBg = if (palette.isLight) Color(0x146B7280) else Color(0x14A1A1AA)
  val bg = if (online) palette.osWindowsBgOnline else offlineBg
  val fg = if (online) palette.osWindowsFgOnline else TextMuted
  Box(
    modifier = modifier
      .size(18.dp)
      .clip(RoundedCornerShape(4.dp))
      .background(bg),
    contentAlignment = Alignment.Center,
  ) {
    Canvas(modifier = Modifier.size(10.dp)) {
      val gap = size.width * 0.12f
      val cellW = (size.width - gap) / 2f
      val cellH = (size.height - gap) / 2f
      drawRect(color = fg, topLeft = Offset.Zero, size = Size(cellW, cellH))
      drawRect(color = fg, topLeft = Offset(cellW + gap, 0f), size = Size(cellW, cellH))
      drawRect(color = fg, topLeft = Offset(0f, cellH + gap), size = Size(cellW, cellH))
      drawRect(color = fg, topLeft = Offset(cellW + gap, cellH + gap), size = Size(cellW, cellH))
    }
  }
}

@Composable
fun HostOsBadge(
  hostOs: String,
  online: Boolean,
  modifier: Modifier = Modifier,
  onDarkOverlay: Boolean = false,
) {
  val norm = hostOs.trim().lowercase()
  if (norm == "linux") {
    val palette = LocalLdqPalette.current
    val bg = when {
      onDarkOverlay -> if (online) Color(0x2CF59E0B) else Color(0x1FA1A1AA)
      online -> if (palette.isLight) Color(0x1FD97706) else Color(0x29F59E0B)
      palette.isLight -> Color(0x146B7280)
      else -> Color(0x14A1A1AA)
    }
    Box(
      modifier = modifier
        .size(18.dp)
        .clip(RoundedCornerShape(4.dp))
        .background(bg),
      contentAlignment = Alignment.Center,
    ) {
      MinimalVectorIcon(
        glyph = MinimalGlyph.OS_LINUX,
        tint = Color.Unspecified,
        modifier = Modifier.size(13.dp),
      )
    }
    return
  }
  if (norm == "darwin" || norm == "android") {
    val palette = LocalLdqPalette.current
    val isAndroid = norm == "android"
    val bg = when {
      onDarkOverlay -> when {
        !online -> Color(0x1FA1A1AA)
        isAndroid -> Color(0x333DDC84)
        else -> Color(0x2CF4F4F5)
      }
      online -> if (isAndroid) palette.osAndroidBg else palette.osMacBgOnline
      palette.isLight -> Color(0x146B7280)
      else -> Color(0x14A1A1AA)
    }
    val fg = when {
      onDarkOverlay -> when {
        !online -> Color(0xFFA1A1AA)
        isAndroid -> Color(0xFF3DDC84)
        else -> Color(0xFFF4F4F5)
      }
      online -> if (isAndroid) palette.osAndroidFg else palette.osMacFgOnline
      else -> TextMuted
    }
    Box(
      modifier = modifier
        .size(18.dp)
        .clip(RoundedCornerShape(4.dp))
        .background(bg),
      contentAlignment = Alignment.Center,
    ) {
      MinimalVectorIcon(
        glyph = if (isAndroid) MinimalGlyph.OS_ANDROID else MinimalGlyph.OS_MACOS,
        tint = fg,
        modifier = Modifier.size(11.dp),
      )
    }
    return
  }
  WindowsOsBadge(online = online, modifier = modifier)
}

@Composable
fun AndroidOsBadge(
  modifier: Modifier = Modifier,
) {
  val palette = LocalLdqPalette.current
  Box(
    modifier = modifier
      .size(24.dp)
      .clip(RoundedCornerShape(6.dp))
      .background(palette.osAndroidBg),
    contentAlignment = Alignment.Center,
  ) {
    MinimalVectorIcon(
      glyph = MinimalGlyph.OS_ANDROID,
      tint = palette.osAndroidFg,
      modifier = Modifier.size(15.dp),
    )
  }
}

@Composable
fun DeviceWallpaperThumbnail(
  bitmap: androidx.compose.ui.graphics.ImageBitmap?,
  isOnline: Boolean,
  isProbed: Boolean,
  modifier: Modifier = Modifier,
  shape: Shape = RoundedCornerShape(10.dp),
  showBorder: Boolean = true,
  showOnlineBadge: Boolean = true,
  isHeadless: Boolean = false,
  headlessContentPadding: PaddingValues = PaddingValues(0.dp),
) {
  val isOffline = isProbed && !isOnline
  val matrix = androidx.compose.runtime.remember {
    androidx.compose.ui.graphics.ColorMatrix().apply { setToSaturation(0.18f) }
  }
  val offlineFilter = if (isOffline) androidx.compose.ui.graphics.ColorFilter.colorMatrix(matrix) else null

  val palette = LocalLdqPalette.current
  val styledModifier = modifier
    .clip(shape)
    .background(if (isHeadless) Color.Transparent else Color(0xFF0D1426))
    .let { base ->
      if (showBorder) {
        base.border(
          width = 1.dp,
          color = if (isOffline) {
            palette.cardOfflineBorder
          } else if (palette.isLight) {
            palette.hairlineBorder
          } else {
            Color.White.copy(alpha = 0.10f)
          },
          shape = shape,
        )
      } else {
        base
      }
    }

  BoxWithConstraints(
    modifier = styledModifier,
  ) {
    if (isHeadless) {
      androidx.compose.foundation.Image(
        painter = androidx.compose.ui.res.painterResource(id = R.drawable.ic_headless_linux_thumb),
        contentDescription = null,
        contentScale = androidx.compose.ui.layout.ContentScale.Fit,
        colorFilter = offlineFilter,
        alpha = if (isOffline) 0.52f else 1f,
        modifier = Modifier
          .matchParentSize()
          .padding(headlessContentPadding),
      )
    } else if (bitmap != null) {
      if (isPortraitWallpaper(bitmap.width, bitmap.height)) {
        val blurredBg = androidx.compose.runtime.remember(bitmap) {
          createBlurredWallpaperImageBitmap(bitmap)
        }
        val portraitRatio = bitmap.width.toFloat() / bitmap.height.toFloat()
        val fgShape = RoundedCornerShape(if (maxHeight >= 130.dp) 10.dp else 6.dp)
        androidx.compose.foundation.Image(
          bitmap = blurredBg ?: bitmap,
          contentDescription = null,
          contentScale = androidx.compose.ui.layout.ContentScale.Crop,
          filterQuality = androidx.compose.ui.graphics.FilterQuality.High,
          colorFilter = offlineFilter,
          modifier = Modifier.matchParentSize(),
        )
        Box(
          modifier = Modifier
            .matchParentSize()
            .background(Color.Black.copy(alpha = 0.12f)),
        )
        androidx.compose.foundation.Image(
          bitmap = bitmap,
          contentDescription = null,
          contentScale = androidx.compose.ui.layout.ContentScale.Fit,
          filterQuality = androidx.compose.ui.graphics.FilterQuality.High,
          colorFilter = offlineFilter,
          modifier = Modifier
            .fillMaxHeight()
            .aspectRatio(portraitRatio)
            .align(Alignment.Center)
            .drawBehind {
              val shadowW = 10.dp.toPx()
              drawRect(
                brush = androidx.compose.ui.graphics.Brush.horizontalGradient(
                  colors = listOf(Color.Transparent, Color.Black.copy(alpha = 0.34f)),
                  startX = -shadowW,
                  endX = 0f,
                ),
                topLeft = Offset(-shadowW, 0f),
                size = Size(shadowW, size.height),
              )
              drawRect(
                brush = androidx.compose.ui.graphics.Brush.horizontalGradient(
                  colors = listOf(Color.Black.copy(alpha = 0.34f), Color.Transparent),
                  startX = size.width,
                  endX = size.width + shadowW,
                ),
                topLeft = Offset(size.width, 0f),
                size = Size(shadowW, size.height),
              )
            }
            .clip(fgShape),
        )
      } else {
        androidx.compose.foundation.Image(
          bitmap = bitmap,
          contentDescription = null,
          contentScale = androidx.compose.ui.layout.ContentScale.Crop,
          filterQuality = androidx.compose.ui.graphics.FilterQuality.High,
          colorFilter = offlineFilter,
          modifier = Modifier.matchParentSize(),
        )
      }
    } else {
      Canvas(modifier = Modifier.matchParentSize()) {
        val w = size.width
        val h = size.height
        val baseStops = if (isOffline) {
          listOf(Color(0xFF141821), Color(0xFF1E2430), Color(0xFF12151C))
        } else {
          listOf(Color(0xFF0A142D), Color(0xFF132C62), Color(0xFF0A1020))
        }
        drawRect(
          brush = androidx.compose.ui.graphics.Brush.linearGradient(colors = baseStops),
        )
        drawCircle(
          color = if (isOffline) Color(0x3371717A) else Color(0x7038BDF8),
          radius = h * 0.62f,
          center = Offset(w * 0.54f, h * 0.48f),
        )
        drawCircle(
          color = if (isOffline) Color(0x2852525B) else Color(0x662563EB),
          radius = h * 0.44f,
          center = Offset(w * 0.42f, h * 0.56f),
        )
        drawCircle(
          color = if (isOffline) Color(0x2271717A) else Color(0x5093C5FD),
          radius = h * 0.28f,
          center = Offset(w * 0.56f, h * 0.52f),
        )
      }
    }

    if (isOffline && !isHeadless) {
      Box(
        modifier = Modifier
          .matchParentSize()
          .background(Color.Black.copy(alpha = 0.34f)),
      )
    }

    if (isOnline && showOnlineBadge) {
      ThumbnailStatusPill(
        text = "在线",
        dotColor = com.ldq.rdp.ui.theme.StatusSuccess,
        textColor = Color(0xFFF4F4F5),
        containerColor = Color(0xB3090B0F),
        modifier = Modifier
          .align(Alignment.TopStart)
          .padding(6.dp),
      )
    }
  }
}

@Composable
fun ThumbnailStatusPill(
  text: String,
  dotColor: Color,
  textColor: Color,
  containerColor: Color,
  modifier: Modifier = Modifier,
  dotSize: Dp = 4.5.dp,
  fontSize: TextUnit = 9.5.sp,
  lineHeight: TextUnit = 11.sp,
  horizontalPadding: Dp = 5.dp,
  verticalPadding: Dp = 1.5.dp,
  itemSpacing: Dp = 3.dp,
) {
  Surface(
    modifier = modifier,
    shape = CircleShape,
    color = containerColor,
  ) {
    Row(
      modifier = Modifier.padding(horizontal = horizontalPadding, vertical = verticalPadding),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(itemSpacing),
    ) {
      Box(
        modifier = Modifier
          .size(dotSize)
          .clip(CircleShape)
          .background(dotColor),
      )
      Text(
        text = text,
        style = TextStyle(
          fontSize = fontSize,
          lineHeight = lineHeight,
          fontWeight = FontWeight.Medium,
          color = textColor,
          platformStyle = PlatformTextStyle(includeFontPadding = false),
          lineHeightStyle = LineHeightStyle(
            alignment = LineHeightStyle.Alignment.Center,
            trim = LineHeightStyle.Trim.Both,
          ),
        ),
        maxLines = 1,
        softWrap = false,
      )
    }
  }
}

/**
 * Android 13 (API 33)+ locks AccessibilityService switches for sideloaded APKs under
 * "Restricted settings" until the user grants access from App Info (top-right menu).
 */
fun shouldShowAccessibilityRestrictedSettingsGuide(
  accessibilityEnabled: Boolean,
  sdkInt: Int = Build.VERSION.SDK_INT,
): Boolean = !accessibilityEnabled && sdkInt >= Build.VERSION_CODES.TIRAMISU

/** Opens system battery optimization exclusion settings, falling back to app details. */
fun openBatteryOptimizationSettings(
  context: Context,
  onFallback: () -> Unit,
) {
  if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
    val directIntent = Intent(
      Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS,
      Uri.parse("package:${context.packageName}"),
    )
    if (runCatching { context.startActivity(directIntent); true }.getOrDefault(false)) {
      return
    }
    val listIntent = Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)
    if (runCatching { context.startActivity(listIntent); true }.getOrDefault(false)) {
      return
    }
  }
  onFallback()
}

@Composable
fun AccessibilityPermissionGuideDialog(
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: () -> Unit,
  onDismiss: () -> Unit,
  serviceNeedsRestart: Boolean = false,
  onOpenBatteryOptimizationSettings: (() -> Unit)? = null,
) {
  AlertDialog(
    onDismissRequest = onDismiss,
    containerColor = SurfaceBase,
    titleContentColor = TextPrimary,
    textContentColor = TextPrimary,
    shape = RoundedCornerShape(16.dp),
    title = {
      Text(
        text = if (serviceNeedsRestart) {
          "重启无障碍服务（恢复远程控制）"
        } else {
          "开启无障碍服务（辅助控制与快捷键）"
        },
        style = MaterialTheme.typography.titleMedium,
        fontWeight = FontWeight.SemiBold,
      )
    },
    text = {
      Column(
        modifier = Modifier
          .heightIn(max = 460.dp)
          .verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(10.dp),
      ) {
        Text(
          text = if (serviceNeedsRestart) {
            "系统后台省电策略曾强杀应用进程，导致无障碍开关虽仍显示开启，但系统服务绑定已断开（当前仅共享，无法远控）："
          } else {
            "通过安装包手动安装时，Android 13 及以上系统会默认锁定无障碍开关（显示“由受限设置控制”），可按以下步骤开启："
          },
          style = MaterialTheme.typography.bodySmall,
          color = TextSecondary,
        )
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(10.dp),
          color = SurfaceSubtle,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
          ) {
            if (serviceNeedsRestart) {
              AccessibilityGuideStepItem(
                step = "1",
                text = "点击下方「前往无障碍设置」，进入已安装的服务并找到「LDQ远程 辅助控制服务」。",
              )
              AccessibilityGuideStepItem(
                step = "2",
                text = "先关闭无障碍开关，再重新打开并确认授权，让系统重新绑定服务。",
              )
              AccessibilityGuideStepItem(
                step = "3",
                text = if (onOpenBatteryOptimizationSettings != null) {
                  "建议点击下方「关闭电池优化（后台不受限制）」，避免待机或切换后台时被系统强杀导致再次掉线。"
                } else {
                  "建议点击「打开应用信息」→「电池」→ 设为「不受限制」，避免再次被系统强杀掉线。"
                },
              )
            } else {
              AccessibilityGuideStepItem(
                step = "1",
                text = "点击下方「前往无障碍设置」，进入已安装的服务并尝试点击「LDQ远程 辅助控制服务」。",
              )
              AccessibilityGuideStepItem(
                step = "2",
                text = "若提示“系统已拒绝 / 由受限设置控制”，先点“关闭”并返回此处，点击「打开应用信息」→ 右上角「⋮」→「允许受限设置」并验证锁屏密码。",
              )
              AccessibilityGuideStepItem(
                step = "3",
                text = "再点一次「前往无障碍设置」，即可正常打开开关。授权完成后返回应用，本窗口会自动关闭。",
              )
            }
          }
        }
        Text(
          text = if (serviceNeedsRestart) {
            "提示：无障碍掉线期间被控端仍保持在线并可观看画面，重开开关并设好电池不受限制即可恢复远程控制。"
          } else {
            "提示：部分系统需先在第 1 步触发一次受限提示后，应用信息右上角「⋮」才会显示「允许受限设置」。"
          },
          style = MaterialTheme.typography.labelSmall,
          color = TextMuted,
        )
      }
    },
    confirmButton = {
      Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
      ) {
        Button(
          onClick = onOpenAccessibilitySettings,
          modifier = Modifier.fillMaxWidth().height(38.dp),
          shape = RoundedCornerShape(10.dp),
          colors = ButtonDefaults.buttonColors(
            containerColor = AccentWhite,
            contentColor = AccentOnWhite,
          ),
          contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
        ) {
          Text(
            text = "前往无障碍设置",
            style = MaterialTheme.typography.labelLarge,
            fontWeight = FontWeight.SemiBold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
          )
        }
        if (onOpenBatteryOptimizationSettings != null) {
          OutlinedButton(
            onClick = onOpenBatteryOptimizationSettings,
            modifier = Modifier.fillMaxWidth().height(38.dp),
            shape = RoundedCornerShape(10.dp),
            border = BorderStroke(1.dp, HairlineBorder),
            contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
          ) {
            Text(
              text = "关闭电池优化（后台不受限制）",
              style = MaterialTheme.typography.labelMedium,
              color = TextPrimary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
        }
        OutlinedButton(
          onClick = onOpenAppDetailsSettings,
          modifier = Modifier.fillMaxWidth().height(38.dp),
          shape = RoundedCornerShape(10.dp),
          border = BorderStroke(1.dp, HairlineBorder),
          contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
        ) {
          Text(
            text = "打开应用信息",
            style = MaterialTheme.typography.labelMedium,
            color = TextPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
          )
        }
        Box(
          modifier = Modifier.fillMaxWidth(),
          contentAlignment = Alignment.CenterEnd,
        ) {
          TextButton(onClick = onDismiss) {
            Text("关闭", color = TextSecondary)
          }
        }
      }
    },
  )
}

@Composable
private fun AccessibilityGuideStepItem(
  step: String,
  text: String,
) {
  Row(
    modifier = Modifier.fillMaxWidth(),
    horizontalArrangement = Arrangement.spacedBy(8.dp),
    verticalAlignment = Alignment.Top,
  ) {
    Surface(
      shape = CircleShape,
      color = SurfaceElevated,
      border = BorderStroke(1.dp, BorderStrong),
      modifier = Modifier.size(20.dp),
    ) {
      Box(contentAlignment = Alignment.Center) {
        Text(
          text = step,
          style = MaterialTheme.typography.labelSmall,
          fontWeight = FontWeight.SemiBold,
          color = TextPrimary,
        )
      }
    }
    Text(
      text = text,
      style = MaterialTheme.typography.bodySmall,
      color = TextPrimary,
      modifier = Modifier.weight(1f),
    )
  }
}

@Composable
fun OverlayPermissionGuideDialog(
  onOpenOverlaySettings: () -> Unit,
  onDismiss: () -> Unit,
) {
  AlertDialog(
    onDismissRequest = onDismiss,
    containerColor = SurfaceBase,
    titleContentColor = TextPrimary,
    textContentColor = TextPrimary,
    shape = RoundedCornerShape(16.dp),
    title = {
      Text(
        text = "需要悬浮小窗权限",
        style = MaterialTheme.typography.titleMedium,
        fontWeight = FontWeight.SemiBold,
      )
    },
    text = {
      Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(
          text = "开启悬浮小窗前，需授予「显示在其他应用上层」系统权限，以便在切回桌面或切换其他应用时继续保留远程桌面小窗。",
          style = MaterialTheme.typography.bodySmall,
          color = TextSecondary,
        )
        Text(
          text = "授权完成后返回应用即可再次点击开启小窗。",
          style = MaterialTheme.typography.labelSmall,
          color = TextMuted,
        )
      }
    },
    confirmButton = {
      Row(
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        TextButton(onClick = onDismiss) {
          Text("暂不开启", color = TextSecondary)
        }
        Button(
          onClick = onOpenOverlaySettings,
          shape = RoundedCornerShape(9.dp),
          colors = ButtonDefaults.buttonColors(
            containerColor = AccentWhite,
            contentColor = AccentOnWhite,
          ),
          contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
        ) {
          Text("前往系统设置开启", fontWeight = FontWeight.SemiBold)
        }
      }
    },
  )
}
