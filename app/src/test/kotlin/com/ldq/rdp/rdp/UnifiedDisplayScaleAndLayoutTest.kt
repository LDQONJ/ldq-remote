package com.ldq.rdp.rdp

import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class UnifiedDisplayScaleAndLayoutTest {
  @Test
  fun unifiedScaleSynchronizesBothFieldsAcrossProtocolSwitches() {
    val base = ConnectionProfile(name = "arm", host = "127.0.0.1")
    assertEquals(0, base.resolvedUnifiedScale())
    assertEquals(100, base.resolvedRdpScalePercent())
    assertEquals(0, base.streamScalePercent)

    val scaled = base.withUnifiedScale(150).copy(width = 2560, height = 1600)
    assertEquals(150, scaled.resolvedUnifiedScale())
    assertEquals(150, scaled.resolvedRdpScalePercent())
    assertEquals(150, scaled.streamScalePercent)
    assertEquals(150, scaled.scalePercent)

    val asDirect = scaled.copy(sessionProtocol = SessionProtocol.DIRECT_STREAM)
    val backToRdp = asDirect.copy(sessionProtocol = SessionProtocol.RDP)
    assertEquals(2560, backToRdp.width)
    assertEquals(1600, backToRdp.height)
    assertEquals(150, backToRdp.resolvedUnifiedScale())
    assertEquals(150, backToRdp.resolvedRdpScalePercent())

    val resetDefault = backToRdp.withUnifiedScale(0)
    assertEquals(0, resetDefault.resolvedUnifiedScale())
    assertEquals(0, resetDefault.streamScalePercent)
    assertEquals(100, resetDefault.scalePercent)
    assertEquals(100, resetDefault.resolvedRdpScalePercent())
  }

  @Test
  fun buildFreeRdpArgsUsesScaleDesktopAndDispChannelCleanly() {
    val profile = ConnectionProfile(
      name = "arm",
      host = "10.0.0.2",
      port = 3389,
      username = "ldq",
      password = "secret",
      width = 2561,
      height = 1601,
    ).withUnifiedScale(175)

    val args = FreeRdpEngine.buildFreeRdpArgs(profile, hasH264 = true).toList()
    assertTrue(args.contains("/size:2560x1600"))
    assertTrue(args.contains("/scale-desktop:175"))
    assertTrue(args.contains("/scale-device:100"))
    assertTrue(args.contains("/disp"))
    assertFalse(args.any { it.startsWith("/scale:") })
  }

  @Test
  fun legacyProfileMigrationRemovesStale140JumpAndKeepsExplicitChoices() {
    val legacyDirectDefault = ConnectionProfile(
      name = "a",
      host = "1.1.1.1",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      scalePercent = 140,
      streamScalePercent = 0,
    )
    val legacyStream150 = ConnectionProfile(
      name = "b",
      host = "1.1.1.1",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      scalePercent = 140,
      streamScalePercent = 150,
    )
    val legacyRdpDefault140 = ConnectionProfile(
      name = "c",
      host = "1.1.1.1",
      sessionProtocol = SessionProtocol.RDP,
      scalePercent = 140,
      streamScalePercent = 0,
    )
    val legacyRdpCustom180 = ConnectionProfile(
      name = "d",
      host = "1.1.1.1",
      sessionProtocol = SessionProtocol.RDP,
      scalePercent = 180,
      streamScalePercent = 0,
    )

    val migrated = ProfileRepository.migrateLegacyUnifiedScale(
      listOf(legacyDirectDefault, legacyStream150, legacyRdpDefault140, legacyRdpCustom180)
    )

    assertEquals(0, migrated[0].resolvedUnifiedScale())
    assertEquals(100, migrated[0].resolvedRdpScalePercent())

    assertEquals(150, migrated[1].resolvedUnifiedScale())
    assertEquals(150, migrated[1].scalePercent)
    assertEquals(150, migrated[1].streamScalePercent)

    assertEquals(0, migrated[2].resolvedUnifiedScale())
    assertEquals(100, migrated[2].resolvedRdpScalePercent())

    assertEquals(180, migrated[3].resolvedUnifiedScale())
    assertEquals(180, migrated[3].streamScalePercent)
    assertEquals(180, migrated[3].scalePercent)
  }
}
