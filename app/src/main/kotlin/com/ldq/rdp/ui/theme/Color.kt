package com.ldq.rdp.ui.theme

import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color

@Immutable
data class LdqColorPalette(
  val isLight: Boolean,
  val appBackground: Color,
  val surfaceBase: Color,
  val surfaceElevated: Color,
  val surfaceSubtle: Color,
  val hairlineBorder: Color,
  val borderStrong: Color,
  val textPrimary: Color,
  val textSecondary: Color,
  val textMuted: Color,
  val accentWhite: Color,
  val accentOnWhite: Color,
  val accentCool: Color,
  val statusSuccess: Color,
  val statusWarning: Color,
  val statusDanger: Color,
  val cardOfflineBg: Color,
  val cardOfflineBorder: Color,
  val bannerWarningText: Color,
  val controlledAccent: Color,
  val controlledPanelBg: Color,
  val controlledPanelBorder: Color,
  val controlledBtnText: Color,
  val controlledSummaryText: Color,
  val controlledChevronTint: Color,
  val remotePanelBg: Color,
  val remotePanelBorder: Color,
  val portForwardAccent: Color,
  val portForwardPanelBg: Color,
  val portForwardPanelBorder: Color,
  val markdownLink: Color,
  val markdownInlineCodeBg: Color,
  val osWindowsBgOnline: Color,
  val osWindowsFgOnline: Color,
  val osMacBgOnline: Color,
  val osMacFgOnline: Color,
  val osAndroidBg: Color,
  val osAndroidFg: Color,
  val dragGhostBgReady: Color,
  val dragGhostBgIdle: Color,
  val dirStroke: Color,
  val dirFill: Color,
  val driveAccent: Color,
)

// Neutral carbon dark palette tuned for low visual fatigue and clean contrast.
val DarkLdqPalette = LdqColorPalette(
  isLight = false,
  appBackground = Color(0xFF0A0A0C),
  surfaceBase = Color(0xFF131316),
  surfaceElevated = Color(0xFF1B1B20),
  surfaceSubtle = Color(0xFF17171B),
  hairlineBorder = Color(0xFF27272E),
  borderStrong = Color(0xFF3A3A44),
  textPrimary = Color(0xFFF4F4F5),
  textSecondary = Color(0xFFA1A1AA),
  textMuted = Color(0xFF71717A),
  accentWhite = Color(0xFFFAFAFA),
  accentOnWhite = Color(0xFF09090B),
  accentCool = Color(0xFFE4E4E7),
  statusSuccess = Color(0xFF34C759),
  statusWarning = Color(0xFFF59E0B),
  statusDanger = Color(0xFFEF4444),
  cardOfflineBg = Color(0xFF0F0F12),
  cardOfflineBorder = Color.White.copy(alpha = 0.05f),
  bannerWarningText = Color(0xFFFFD580),
  controlledAccent = Color(0xFF38BDF8),
  controlledPanelBg = Color(0xFF102033),
  controlledPanelBorder = Color(0xFF38BDF8).copy(alpha = 0.42f),
  controlledBtnText = Color(0xFFE0F2FE),
  controlledSummaryText = Color(0xFFBAE6FD),
  controlledChevronTint = Color(0xFF7DD3FC),
  remotePanelBg = Color(0xFF0E1F16),
  remotePanelBorder = Color(0xFF34C759).copy(alpha = 0.42f),
  portForwardAccent = Color(0xFFA78BFA),
  portForwardPanelBg = Color(0xFF1C1430),
  portForwardPanelBorder = Color(0xFFA78BFA).copy(alpha = 0.42f),
  markdownLink = Color(0xFF7DD3FC),
  markdownInlineCodeBg = Color(0xFF121216),
  osWindowsBgOnline = Color(0x263B82F6),
  osWindowsFgOnline = Color(0xFF60A5FA),
  osMacBgOnline = Color(0x24F4F4F5),
  osMacFgOnline = Color(0xFFF4F4F5),
  osAndroidBg = Color(0x243DDC84),
  osAndroidFg = Color(0xFF3DDC84),
  dragGhostBgReady = Color(0xEE183223),
  dragGhostBgIdle = Color(0xEE1D1D24),
  dirStroke = Color(0xFFFBBF24),
  dirFill = Color(0xFFF59E0B).copy(alpha = 0.22f),
  driveAccent = Color(0xFF60A5FA),
)

// Clean porcelain minimalist light palette with crisp ink hierarchy and soft neutral cards.
val LightLdqPalette = LdqColorPalette(
  isLight = true,
  appBackground = Color(0xFFF4F5F7),
  surfaceBase = Color(0xFFFFFFFF),
  surfaceElevated = Color(0xFFF1F3F6),
  surfaceSubtle = Color(0xFFF8F9FB),
  hairlineBorder = Color(0xFFE2E5EB),
  borderStrong = Color(0xFFCBD0D8),
  textPrimary = Color(0xFF111827),
  textSecondary = Color(0xFF4B5563),
  textMuted = Color(0xFF6B7280),
  accentWhite = Color(0xFF18181B),
  accentOnWhite = Color(0xFFFFFFFF),
  accentCool = Color(0xFF27272A),
  statusSuccess = Color(0xFF16A34A),
  statusWarning = Color(0xFFD97706),
  statusDanger = Color(0xFFDC2626),
  cardOfflineBg = Color(0xFFEBEEF2),
  cardOfflineBorder = Color(0xFFD6DAE2),
  bannerWarningText = Color(0xFFB45309),
  controlledAccent = Color(0xFF0284C7),
  controlledPanelBg = Color(0xFFF0F9FF),
  controlledPanelBorder = Color(0xFF7DD3FC),
  controlledBtnText = Color(0xFF0369A1),
  controlledSummaryText = Color(0xFF0C4A6E),
  controlledChevronTint = Color(0xFF0284C7),
  remotePanelBg = Color(0xFFF0FDF4),
  remotePanelBorder = Color(0xFF86EFAC),
  portForwardAccent = Color(0xFF7C3AED),
  portForwardPanelBg = Color(0xFFF5F3FF),
  portForwardPanelBorder = Color(0xFFC4B5FD),
  markdownLink = Color(0xFF0284C7),
  markdownInlineCodeBg = Color(0xFFEDF0F5),
  osWindowsBgOnline = Color(0x1A2563EB),
  osWindowsFgOnline = Color(0xFF2563EB),
  osMacBgOnline = Color(0x16111827),
  osMacFgOnline = Color(0xFF1F2937),
  osAndroidBg = Color(0x1C16A34A),
  osAndroidFg = Color(0xFF16A34A),
  dragGhostBgReady = Color(0xF5ECFDF5),
  dragGhostBgIdle = Color(0xF5FFFFFF),
  dirStroke = Color(0xFFD97706),
  dirFill = Color(0xFFF59E0B).copy(alpha = 0.18f),
  driveAccent = Color(0xFF2563EB),
)

val LocalLdqPalette = staticCompositionLocalOf { DarkLdqPalette }

val AppBackground: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.appBackground
val SurfaceBase: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.surfaceBase
val SurfaceElevated: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.surfaceElevated
val SurfaceSubtle: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.surfaceSubtle
val HairlineBorder: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.hairlineBorder
val BorderStrong: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.borderStrong

val TextPrimary: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.textPrimary
val TextSecondary: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.textSecondary
val TextMuted: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.textMuted

val AccentWhite: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.accentWhite
val AccentOnWhite: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.accentOnWhite
val AccentCool: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.accentCool

val StatusSuccess: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.statusSuccess
val StatusWarning: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.statusWarning
val StatusDanger: Color
  @Composable @ReadOnlyComposable get() = LocalLdqPalette.current.statusDanger

// Kept as semantic aliases for theme stability.
val SkyBlue: Color
  @Composable @ReadOnlyComposable get() = AccentCool
val DeepSlate: Color
  @Composable @ReadOnlyComposable get() = AppBackground
val PanelSlate: Color
  @Composable @ReadOnlyComposable get() = SurfaceBase
val BorderSlate: Color
  @Composable @ReadOnlyComposable get() = HairlineBorder
val MintGreen: Color
  @Composable @ReadOnlyComposable get() = StatusSuccess
val AmberWarn: Color
  @Composable @ReadOnlyComposable get() = StatusWarning
