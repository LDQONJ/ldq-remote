package com.ldq.rdp.ui.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable

private val DarkColorScheme = darkColorScheme(
  primary = AccentWhite,
  onPrimary = AccentOnWhite,
  primaryContainer = SurfaceElevated,
  onPrimaryContainer = TextPrimary,
  secondary = SurfaceElevated,
  onSecondary = TextPrimary,
  secondaryContainer = SurfaceElevated,
  onSecondaryContainer = TextPrimary,
  background = AppBackground,
  onBackground = TextPrimary,
  surface = SurfaceBase,
  onSurface = TextPrimary,
  surfaceVariant = SurfaceSubtle,
  onSurfaceVariant = TextSecondary,
  outline = HairlineBorder,
  outlineVariant = HairlineBorder,
  error = StatusDanger,
  onError = TextPrimary,
)

@Composable
fun LdqRemoteTheme(content: @Composable () -> Unit) {
  MaterialTheme(
    colorScheme = DarkColorScheme,
    typography = Typography(),
    content = content,
  )
}
