package com.ldq.rdp.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidHostWallpaperProviderTest {
  @Test
  fun classifiesTabletThresholdAt600Dp() {
    assertFalse(AndroidHostWallpaperProvider.isTabletSmallestWidthDp(360))
    assertFalse(AndroidHostWallpaperProvider.isTabletSmallestWidthDp(599))
    assertTrue(AndroidHostWallpaperProvider.isTabletSmallestWidthDp(600))
    assertTrue(AndroidHostWallpaperProvider.isTabletSmallestWidthDp(800))
  }

  @Test
  fun cropsTabletsTo16By9LandscapeAndPreservesPhonePortraitAspect() {
    val tabWide = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 2560,
      srcH = 1600,
      isTablet = true,
      displayW = 2560,
      displayH = 1600,
    )
    assertEquals(AndroidHostWallpaperProvider.WallpaperCropRect(0, 80, 2560, 1440), tabWide)

    val tabSquare = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 2560,
      srcH = 2560,
      isTablet = true,
      displayW = 2560,
      displayH = 1600,
    )
    assertEquals(2560, tabSquare.width)
    assertEquals(1440, tabSquare.height)

    val tabPortraitSrc = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 1600,
      srcH = 2560,
      isTablet = true,
      displayW = 2560,
      displayH = 1600,
    )
    assertTrue(tabPortraitSrc.width > tabPortraitSrc.height)
    assertEquals(1600, tabPortraitSrc.width)
    assertEquals(900, tabPortraitSrc.height)

    val phonePortrait = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 1400,
      srcH = 3003,
      isTablet = false,
      displayW = 1440,
      displayH = 3088,
    )
    assertEquals(AndroidHostWallpaperProvider.WallpaperCropRect(0, 0, 1400, 3003), phonePortrait)

    val phoneSquareParallax = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 3088,
      srcH = 3088,
      isTablet = false,
      displayW = 1440,
      displayH = 3088,
    )
    assertEquals(1440, phoneSquareParallax.width)
    assertEquals(3088, phoneSquareParallax.height)
    assertEquals(824, phoneSquareParallax.x)
    assertEquals(0, phoneSquareParallax.y)

    val phoneWideLandscape = AndroidHostWallpaperProvider.computeWallpaperCropRect(
      srcW = 4000,
      srcH = 2667,
      isTablet = false,
      displayW = 1440,
      displayH = 3088,
    )
    assertTrue(phoneWideLandscape.width < phoneWideLandscape.height)
    assertTrue(phoneWideLandscape.x > 0)
    assertEquals(2667, phoneWideLandscape.height)
  }

  @Test
  fun computesTargetSizesAndSampleSizes() {
    val tabSizes = AndroidHostWallpaperProvider.computeWallpaperTargetSizes(2560, 1440, isTablet = true)
    assertEquals(
      listOf(
        AndroidHostWallpaperProvider.WallpaperSize(1280, 720),
        AndroidHostWallpaperProvider.WallpaperSize(960, 540),
      ),
      tabSizes,
    )

    val phoneSizes = AndroidHostWallpaperProvider.computeWallpaperTargetSizes(1440, 3088, isTablet = false)
    assertEquals(2, phoneSizes.size)
    assertEquals(960, phoneSizes[0].height)
    assertEquals(720, phoneSizes[1].height)
    assertTrue(phoneSizes.all { it.width < it.height && it.width >= 180 })

    val smallPhoneSizes = AndroidHostWallpaperProvider.computeWallpaperTargetSizes(400, 700, isTablet = false)
    assertTrue(smallPhoneSizes.all { it.height <= 700 && it.width < it.height })

    assertEquals(1, AndroidHostWallpaperProvider.computeInSampleSize(1080, 1920))
    assertEquals(2, AndroidHostWallpaperProvider.computeInSampleSize(1440, 3088))
    assertEquals(4, AndroidHostWallpaperProvider.computeInSampleSize(6000, 4000))
  }

  @Test
  fun computesShortSha256WallpaperHashMatchingGoHelper() {
    assertEquals("", AndroidHostWallpaperProvider.computeWallpaperHashHex(ByteArray(0)))
    assertEquals("2cf24dba5fb0a30e", AndroidHostWallpaperProvider.computeWallpaperHashHex("hello".toByteArray()))
  }
}
