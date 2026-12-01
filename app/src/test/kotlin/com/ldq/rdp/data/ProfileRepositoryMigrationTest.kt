package com.ldq.rdp.data

import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.tunnel.HostProbeStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ProfileRepositoryMigrationTest {

  @Test
  fun resolveLoadedUnlockPasswordKeepsRdpPasswordSeparate() {
    assertEquals(
      "",
      ProfileRepository.resolveLoadedUnlockPassword(
        hasUnlockKey = false,
        rawUnlockPassword = "",
        rawPassword = "ms-account-password",
        sessionProtocol = SessionProtocol.RDP,
      ),
    )

    assertEquals(
      "legacy-pin",
      ProfileRepository.resolveLoadedUnlockPassword(
        hasUnlockKey = false,
        rawUnlockPassword = "",
        rawPassword = "legacy-pin",
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
      ),
    )

    assertEquals(
      "",
      ProfileRepository.resolveLoadedUnlockPassword(
        hasUnlockKey = true,
        rawUnlockPassword = "",
        rawPassword = "ms-account-password",
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
      ),
    )

    assertEquals(
      "654321",
      ProfileRepository.resolveLoadedUnlockPassword(
        hasUnlockKey = true,
        rawUnlockPassword = "654321",
        rawPassword = "ms-account-password",
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
      ),
    )
  }

  @Test
  fun cachedHostStatusesRoundTripPreservesOnlineOfflineAndDropsUnprobed() {
    val input = mapOf(
      "pc-1" to HostProbeStatus(
        profileId = "pc-1",
        online = true,
        probed = true,
        latencyMs = 24L,
        wallpaperHash = "abc123",
      ),
      "pc-2" to HostProbeStatus(
        profileId = "pc-2",
        online = false,
        probed = true,
        error = "offline",
      ),
      "pc-pending" to HostProbeStatus(
        profileId = "pc-pending",
        online = false,
        probed = false,
      ),
    )
    val json = ProfileRepository.encodeCachedHostStatusesJson(input)
    val restored = ProfileRepository.decodeCachedHostStatusesJson(json)
    assertEquals(2, restored.size)
    assertTrue(restored["pc-1"]!!.probed && restored["pc-1"]!!.online)
    assertEquals(24L, restored["pc-1"]!!.latencyMs)
    assertEquals("abc123", restored["pc-1"]!!.wallpaperHash)
    assertTrue(restored["pc-2"]!!.probed && !restored["pc-2"]!!.online)
    assertFalse(restored.containsKey("pc-pending"))
  }
}
