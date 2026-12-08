package com.ldq.rdp.ui.theme

import android.content.res.Configuration
import androidx.compose.ui.graphics.Color
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AppThemeTest {
  @Test
  fun fromWireDefaultsToDarkAndNormalizesKnownModes() {
    assertEquals(AppThemeMode.DARK, AppThemeMode.fromWire(null))
    assertEquals(AppThemeMode.DARK, AppThemeMode.fromWire(""))
    assertEquals(AppThemeMode.DARK, AppThemeMode.fromWire("unknown"))
    assertEquals(AppThemeMode.LIGHT, AppThemeMode.fromWire("light"))
    assertEquals(AppThemeMode.LIGHT, AppThemeMode.fromWire("  LIGHT  "))
    assertEquals(AppThemeMode.SYSTEM, AppThemeMode.fromWire("system"))
    assertEquals(AppThemeMode.SYSTEM, AppThemeMode.fromWire(" SYSTEM "))
  }

  @Test
  fun resolveEffectiveLightThemeHandlesAllModes() {
    assertTrue(resolveEffectiveLightTheme(AppThemeMode.LIGHT, systemInDarkTheme = true))
    assertTrue(resolveEffectiveLightTheme(AppThemeMode.LIGHT, systemInDarkTheme = false))
    assertFalse(resolveEffectiveLightTheme(AppThemeMode.DARK, systemInDarkTheme = true))
    assertFalse(resolveEffectiveLightTheme(AppThemeMode.DARK, systemInDarkTheme = false))
    assertFalse(resolveEffectiveLightTheme(AppThemeMode.SYSTEM, systemInDarkTheme = true))
    assertTrue(resolveEffectiveLightTheme(AppThemeMode.SYSTEM, systemInDarkTheme = false))

    val systemNightUiMode = Configuration.UI_MODE_NIGHT_YES or Configuration.UI_MODE_TYPE_NORMAL
    val systemDayUiMode = Configuration.UI_MODE_NIGHT_NO or Configuration.UI_MODE_TYPE_NORMAL
    assertTrue(isNightModeUiMask(systemNightUiMode))
    assertFalse(isNightModeUiMask(systemDayUiMode))
    assertTrue(resolveEffectiveLightTheme(AppThemeMode.LIGHT, systemNightUiMode))
    assertFalse(resolveEffectiveLightTheme(AppThemeMode.DARK, systemDayUiMode))
    assertFalse(resolveEffectiveLightTheme(AppThemeMode.SYSTEM, systemNightUiMode))
    assertTrue(resolveEffectiveLightTheme(AppThemeMode.SYSTEM, systemDayUiMode))
  }

  @Test
  fun lightAndDarkPalettesMaintainStrongContrast() {
    assertFalse(DarkLdqPalette.isLight)
    assertTrue(LightLdqPalette.isLight)

    for (palette in listOf(DarkLdqPalette, LightLdqPalette)) {
      assertTrue(
        "textPrimary contrast on appBackground must be >= 4.5 (was ${contrastRatio(palette.textPrimary, palette.appBackground)})",
        contrastRatio(palette.textPrimary, palette.appBackground) >= 4.5,
      )
      assertTrue(
        "textPrimary contrast on surfaceBase must be >= 4.5 (was ${contrastRatio(palette.textPrimary, palette.surfaceBase)})",
        contrastRatio(palette.textPrimary, palette.surfaceBase) >= 4.5,
      )
      assertTrue(
        "accentWhite/accentOnWhite contrast must be >= 4.5 (was ${contrastRatio(palette.accentWhite, palette.accentOnWhite)})",
        contrastRatio(palette.accentWhite, palette.accentOnWhite) >= 4.5,
      )
      assertTrue(
        "controlledAccent contrast on controlledPanelBg must be >= 3.5 (was ${contrastRatio(palette.controlledAccent, palette.controlledPanelBg)})",
        contrastRatio(palette.controlledAccent, palette.controlledPanelBg) >= 3.5,
      )
    }
  }

  private fun contrastRatio(a: Color, b: Color): Double {
    val l1 = relativeLuminance(a)
    val l2 = relativeLuminance(b)
    return (max(l1, l2) + 0.05) / (min(l1, l2) + 0.05)
  }

  private fun relativeLuminance(c: Color): Double {
    fun linearize(channel: Float): Double =
      if (channel <= 0.03928f) channel / 12.92 else ((channel + 0.055) / 1.055).pow(2.4)
    return 0.2126 * linearize(c.red) + 0.7152 * linearize(c.green) + 0.0722 * linearize(c.blue)
  }
}
