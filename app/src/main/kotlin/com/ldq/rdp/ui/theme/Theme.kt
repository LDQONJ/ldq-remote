package com.ldq.rdp.ui.theme

import android.content.Context
import android.content.res.Configuration
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

enum class AppThemeMode(val wireName: String, val displayLabel: String) {
  LIGHT("light", "浅色"),
  DARK("dark", "深色"),
  SYSTEM("system", "跟随系统");

  companion object {
    fun fromWire(raw: String?): AppThemeMode = when (raw?.trim()?.lowercase()) {
      "light" -> LIGHT
      "system" -> SYSTEM
      else -> DARK
    }
  }
}

object AppThemePreferences {
  private const val PREFS_NAME = "ldq_ui_prefs"
  private const val KEY_THEME_MODE = "ui_theme_mode"

  private val stateLock = Any()

  @Volatile
  private var stateFlow: MutableStateFlow<AppThemeMode>? = null

  fun loadThemeMode(context: Context): AppThemeMode {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    return AppThemeMode.fromWire(prefs.getString(KEY_THEME_MODE, AppThemeMode.DARK.wireName))
  }

  fun themeFlow(context: Context): StateFlow<AppThemeMode> {
    stateFlow?.let { return it.asStateFlow() }
    return synchronized(stateLock) {
      val existing = stateFlow
      if (existing != null) {
        existing.asStateFlow()
      } else {
        val created = MutableStateFlow(loadThemeMode(context))
        stateFlow = created
        created.asStateFlow()
      }
    }
  }

  fun setThemeMode(context: Context, mode: AppThemeMode) {
    val appCtx = context.applicationContext
    appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
      .edit()
      .putString(KEY_THEME_MODE, mode.wireName)
      .apply()
    synchronized(stateLock) {
      val flow = stateFlow
      if (flow != null) {
        flow.value = mode
      } else {
        stateFlow = MutableStateFlow(mode)
      }
    }
  }
}

private val DarkColorScheme = darkColorScheme(
  primary = DarkLdqPalette.accentWhite,
  onPrimary = DarkLdqPalette.accentOnWhite,
  primaryContainer = DarkLdqPalette.surfaceElevated,
  onPrimaryContainer = DarkLdqPalette.textPrimary,
  secondary = DarkLdqPalette.surfaceElevated,
  onSecondary = DarkLdqPalette.textPrimary,
  secondaryContainer = DarkLdqPalette.surfaceElevated,
  onSecondaryContainer = DarkLdqPalette.textPrimary,
  background = DarkLdqPalette.appBackground,
  onBackground = DarkLdqPalette.textPrimary,
  surface = DarkLdqPalette.surfaceBase,
  onSurface = DarkLdqPalette.textPrimary,
  surfaceVariant = DarkLdqPalette.surfaceSubtle,
  onSurfaceVariant = DarkLdqPalette.textSecondary,
  outline = DarkLdqPalette.hairlineBorder,
  outlineVariant = DarkLdqPalette.hairlineBorder,
  error = DarkLdqPalette.statusDanger,
  onError = DarkLdqPalette.textPrimary,
)

private val LightColorScheme = lightColorScheme(
  primary = LightLdqPalette.accentWhite,
  onPrimary = LightLdqPalette.accentOnWhite,
  primaryContainer = LightLdqPalette.surfaceElevated,
  onPrimaryContainer = LightLdqPalette.textPrimary,
  secondary = LightLdqPalette.surfaceElevated,
  onSecondary = LightLdqPalette.textPrimary,
  secondaryContainer = LightLdqPalette.surfaceElevated,
  onSecondaryContainer = LightLdqPalette.textPrimary,
  background = LightLdqPalette.appBackground,
  onBackground = LightLdqPalette.textPrimary,
  surface = LightLdqPalette.surfaceBase,
  onSurface = LightLdqPalette.textPrimary,
  surfaceVariant = LightLdqPalette.surfaceSubtle,
  onSurfaceVariant = LightLdqPalette.textSecondary,
  outline = LightLdqPalette.hairlineBorder,
  outlineVariant = LightLdqPalette.hairlineBorder,
  error = LightLdqPalette.statusDanger,
  onError = LightLdqPalette.accentOnWhite,
)

fun isNightModeUiMask(uiMode: Int): Boolean =
  (uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES

fun resolveEffectiveLightTheme(mode: AppThemeMode, uiMode: Int): Boolean =
  resolveEffectiveLightTheme(mode, systemInDarkTheme = isNightModeUiMask(uiMode))

fun resolveEffectiveLightTheme(mode: AppThemeMode, systemInDarkTheme: Boolean): Boolean =
  when (mode) {
    AppThemeMode.LIGHT -> true
    AppThemeMode.DARK -> false
    AppThemeMode.SYSTEM -> !systemInDarkTheme
  }

@Composable
fun LdqRemoteTheme(
  themeMode: AppThemeMode? = null,
  content: @Composable () -> Unit,
) {
  val context = LocalContext.current
  val persistedMode by AppThemePreferences.themeFlow(context).collectAsStateWithLifecycle()
  val resolvedMode = themeMode ?: persistedMode
  val systemDark = isSystemInDarkTheme()
  val isLight = resolveEffectiveLightTheme(resolvedMode, systemDark)
  val palette = if (isLight) LightLdqPalette else DarkLdqPalette
  val colorScheme = if (isLight) LightColorScheme else DarkColorScheme

  CompositionLocalProvider(LocalLdqPalette provides palette) {
    MaterialTheme(
      colorScheme = colorScheme,
      typography = Typography(),
      content = content,
    )
  }
}
