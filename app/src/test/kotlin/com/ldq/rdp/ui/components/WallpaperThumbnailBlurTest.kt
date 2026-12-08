package com.ldq.rdp.ui.components

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WallpaperThumbnailBlurTest {
  @Test
  fun detectsPortraitVsLandscapeAndSquareWallpapers() {
    assertTrue(isPortraitWallpaper(448, 960))
    assertFalse(isPortraitWallpaper(1280, 720))
    assertFalse(isPortraitWallpaper(1000, 1000))
    assertFalse(isPortraitWallpaper(0, 100))
    assertFalse(isPortraitWallpaper(100, -1))
  }

  @Test
  fun computesBoundedBlurredBackdropSize() {
    assertEquals(45 to 96, computeBlurredBackdropSize(450, 960, maxSide = 96))
    assertEquals(75 to 160, computeBlurredBackdropSize(450, 960, maxSide = 160))
    assertEquals(96 to 54, computeBlurredBackdropSize(1920, 1080, maxSide = 96))
    assertEquals(96 to 96, computeBlurredBackdropSize(0, 0, maxSide = 96))
  }

  @Test
  fun boxBlurPreservesSolidColorWithoutEdgeDarkeningAndSoftensStepEdge() {
    val w = 24
    val h = 16
    val solid = IntArray(w * h) { 0xFF3377BB.toInt() }
    boxBlurArgbPixels(solid, w, h, radius = 4, passes = 2)
    assertTrue(solid.all { it == 0xFF3377BB.toInt() })

    val stepW = 21
    val stepH = 11
    val step = IntArray(stepW * stepH) { idx ->
      val x = idx % stepW
      if (x < stepW / 2) 0xFF000000.toInt() else 0xFFFFFFFF.toInt()
    }
    boxBlurArgbPixels(step, stepW, stepH, radius = 3, passes = 2)

    assertTrue(step.all { ((it ushr 24) and 0xFF) == 0xFF })
    val midRow = (stepH / 2) * stepW
    val edgeL = step[midRow + (stepW / 2 - 1)] and 0xFF
    val edgeC = step[midRow + (stepW / 2)] and 0xFF
    val edgeR = step[midRow + (stepW / 2 + 1)] and 0xFF
    assertTrue("expected monotonic smoothed ramp: $edgeL <= $edgeC <= $edgeR", edgeL < edgeC && edgeC < edgeR)
    assertTrue("expected softened boundary pixels strictly inside (0..255)", edgeL > 0 && edgeR < 255)
  }
}
