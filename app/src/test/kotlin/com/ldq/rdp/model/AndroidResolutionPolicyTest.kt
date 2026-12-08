package com.ldq.rdp.model

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidResolutionPolicyTest {

  @Test
  fun normalizesModesAndWireCodesConsistently() {
    assertEquals(AndroidResolutionPolicy.MODE_AUTO, AndroidResolutionPolicy.normalizeMode(""))
    assertEquals(AndroidResolutionPolicy.MODE_AUTO, AndroidResolutionPolicy.normalizeMode("AUTO"))
    assertEquals(AndroidResolutionPolicy.MODE_AUTO, AndroidResolutionPolicy.normalizeMode("custom"))
    assertEquals(AndroidResolutionPolicy.MODE_1280, AndroidResolutionPolicy.normalizeMode("720p"))
    assertEquals(AndroidResolutionPolicy.MODE_1920, AndroidResolutionPolicy.normalizeMode("1080p"))
    assertEquals(AndroidResolutionPolicy.MODE_2560, AndroidResolutionPolicy.normalizeMode("2K"))
    assertEquals(AndroidResolutionPolicy.MODE_NATIVE, AndroidResolutionPolicy.normalizeMode("native"))

    assertEquals(AndroidResolutionPolicy.WIRE_AUTO, AndroidResolutionPolicy.wireCodeForMode("auto"))
    assertEquals(AndroidResolutionPolicy.WIRE_1280, AndroidResolutionPolicy.wireCodeForMode("1280"))
    assertEquals(AndroidResolutionPolicy.WIRE_1920, AndroidResolutionPolicy.wireCodeForMode("1920"))
    assertEquals(AndroidResolutionPolicy.WIRE_2560, AndroidResolutionPolicy.wireCodeForMode("2560"))
    assertEquals(AndroidResolutionPolicy.WIRE_NATIVE, AndroidResolutionPolicy.wireCodeForMode("native"))
    assertEquals(AndroidResolutionPolicy.MODE_1920, AndroidResolutionPolicy.modeFromWireCode(AndroidResolutionPolicy.WIRE_1920))
    assertEquals(AndroidResolutionPolicy.MODE_NATIVE, AndroidResolutionPolicy.modeFromWireCode(AndroidResolutionPolicy.WIRE_NATIVE))
  }

  @Test
  fun computesProportional5TiersAndDeduplicatesBelowThresholdScreens() {
    // 1440x3088 (Galaxy S23 Ultra): all 5 tiers are distinct.
    assertEquals(0 to 0, AndroidResolutionPolicy.computeTierDimensions(1440, 3088, AndroidResolutionPolicy.MODE_AUTO))
    assertEquals(596 to 1280, AndroidResolutionPolicy.computeTierDimensions(1440, 3088, AndroidResolutionPolicy.MODE_1280))
    assertEquals(896 to 1920, AndroidResolutionPolicy.computeTierDimensions(1440, 3088, AndroidResolutionPolicy.MODE_1920))
    assertEquals(1194 to 2560, AndroidResolutionPolicy.computeTierDimensions(1440, 3088, AndroidResolutionPolicy.MODE_2560))
    assertEquals(1440 to 3088, AndroidResolutionPolicy.computeTierDimensions(1440, 3088, AndroidResolutionPolicy.MODE_NATIVE))

    // Landscape phone rotation preserves orientation seamlessly.
    assertEquals(1920 to 896, AndroidResolutionPolicy.computeTierDimensions(3088, 1440, AndroidResolutionPolicy.MODE_1920))
    assertEquals(3088 to 1440, AndroidResolutionPolicy.computeTierDimensions(3088, 1440, AndroidResolutionPolicy.MODE_NATIVE))

    val opts1440 = AndroidResolutionPolicy.buildOptions(1440, 3088)
    assertEquals(listOf("auto", "1280", "1920", "2560", "native"), opts1440.map { it.mode })
    assertEquals("1440×3088 原生", opts1440.last().label)

    // 1080x2400 screen skips 2560 tier to avoid duplicate native entry, mapping "2560" -> "native" (exact 1080x2400).
    assertEquals(1080 to 2400, AndroidResolutionPolicy.computeTierDimensions(1080, 2400, AndroidResolutionPolicy.MODE_2560))
    val opts1080 = AndroidResolutionPolicy.buildOptions(1080, 2400)
    assertEquals(listOf("auto", "1280", "1920", "native"), opts1080.map { it.mode })
    assertEquals(
      AndroidResolutionPolicy.MODE_NATIVE,
      AndroidResolutionPolicy.resolveEffectiveOptionMode(AndroidResolutionPolicy.MODE_2560, 1080, 2400),
    )

    // Unknown physical screen exposes all 5 generic labels for controllers.
    val optsUnknown = AndroidResolutionPolicy.buildOptions(0, 0)
    assertEquals(listOf("auto", "1280", "1920", "2560", "native"), optsUnknown.map { it.mode })
    assertEquals("手机原生", optsUnknown.last().label)

    // Host device options represent output ceilings only (no "auto" chip), and migrate legacy "auto" -> "native".
    assertEquals(
      listOf("1280", "1920", "2560", "native"),
      AndroidResolutionPolicy.buildOptions(1440, 3088, forHostDevice = true).map { it.mode },
    )
    assertEquals(
      listOf("1280", "1920", "native"),
      AndroidResolutionPolicy.buildOptions(1080, 2400, forHostDevice = true).map { it.mode },
    )
    assertEquals(
      listOf("1280", "1920", "2560", "native"),
      AndroidResolutionPolicy.buildOptions(0, 0, forHostDevice = true).map { it.mode },
    )
    assertEquals(
      AndroidResolutionPolicy.MODE_NATIVE,
      AndroidResolutionPolicy.normalizeHostCeilingMode("auto"),
    )
    assertEquals(
      AndroidResolutionPolicy.MODE_NATIVE,
      AndroidResolutionPolicy.resolveEffectiveOptionMode(
        AndroidResolutionPolicy.MODE_AUTO,
        1440,
        3088,
        forHostDevice = true,
      ),
    )
  }

  @Test
  fun hostTargetDimensionsRespectViewportFitAndBreakOld2560CapForNative() {
    // Portrait phone (1440x3088) controlled from landscape 2560x1600 monitor in AUTO fits inside height 1600
    // with nearest even aspect pair (zero black-bar distortion).
    val (autoW, autoH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
      clientRequestedWidth = 2560,
      clientRequestedHeight = 1600,
      clientWireMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    assertEquals(746 to 1600, autoW to autoH)

    // User screenshot viewport (550x1197) on 1440x3088 must NOT degrade to 544x1184; picks 552x1184 or closer (~0px bars).
    val (winW, winH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
      clientRequestedWidth = 550,
      clientRequestedHeight = 1197,
      clientWireMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    val errPx = kotlin.math.abs(winW.toDouble() - winH.toDouble() * (1440.0 / 3088.0))
    assertTrue("Expected < 1px aspect distortion for 550x1197 on 1440x3088, got ${winW}x${winH} (err=$errPx)", errPx < 1.0)

    // Fallback alignment helper preserves aspect cleanly even when hardware encoder requires 16px alignment.
    val (fbW, fbH) = AndroidResolutionPolicy.computeAspectAlignedFallback(1440, 3088, 552, 1184, alignment = 16)
    assertEquals(560 to 1200, fbW to fbH)

    // Native mode unlocks full >2560 long edge (3088).
    val (natW, natH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
      clientRequestedWidth = 1440,
      clientRequestedHeight = 3088,
      clientWireMode = AndroidResolutionPolicy.WIRE_NATIVE,
    )
    assertEquals(1440 to 3088, natW to natH)

    // Explicit host tier cap acts as ceiling for controller requests.
    val (cappedW, cappedH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_1920,
      clientRequestedWidth = 1440,
      clientRequestedHeight = 3088,
      clientWireMode = AndroidResolutionPolicy.WIRE_NATIVE,
    )
    assertEquals(896 to 1920, cappedW to cappedH)

    // Host setting NATIVE acts strictly as a ceiling: controller AUTO still scales to viewport.
    val (nativeHostSmallWinW, nativeHostSmallWinH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_NATIVE,
      clientRequestedWidth = 2560,
      clientRequestedHeight = 1600,
      clientWireMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    assertEquals(746 to 1600, nativeHostSmallWinW to nativeHostSmallWinH)

    // With host AUTO, a huge 4K viewport stays capped <= MAX_AUTO_LONG_EDGE (2560) with zero distortion.
    val (autoLargeWinW, autoLargeWinH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
      clientRequestedWidth = 2160,
      clientRequestedHeight = 3840,
      clientWireMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    assertEquals(1192 to 2556, autoLargeWinW to autoLargeWinH)
    assertTrue(autoLargeWinH <= 2560)

    // With host NATIVE, a huge 4K viewport lets controller AUTO reach full native without cutting small windows.
    val (nativeHostLargeWinW, nativeHostLargeWinH) = AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = 1440,
      displayHeight = 3088,
      hostResolutionMode = AndroidResolutionPolicy.MODE_NATIVE,
      clientRequestedWidth = 2160,
      clientRequestedHeight = 3840,
      clientWireMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    assertEquals(1440 to 3088, nativeHostLargeWinW to nativeHostLargeWinH)

    // Wire request encoding returns 0x0 for auto and exact proportional size for fixed tiers.
    assertEquals(Triple(0, 0, AndroidResolutionPolicy.WIRE_AUTO), AndroidResolutionPolicy.resolveWireRequest("auto", 1440, 3088, 0, 0))
    assertEquals(Triple(896, 1920, AndroidResolutionPolicy.WIRE_1920), AndroidResolutionPolicy.resolveWireRequest("1920", 1440, 3088, 1280, 720))
    assertTrue(AndroidResolutionPolicy.formatSummaryLabel("auto", 1440, 3088, 752, 1600).contains("752×1600"))
  }
}
