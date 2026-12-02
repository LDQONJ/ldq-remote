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
        probeRoute = "lan",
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
    assertEquals("lan", restored["pc-1"]!!.probeRoute)
    assertEquals("abc123", restored["pc-1"]!!.wallpaperHash)
    assertTrue(restored["pc-2"]!!.probed && !restored["pc-2"]!!.online)
    assertFalse(restored.containsKey("pc-pending"))
  }

  @Test
  fun freshEmptyProfileListPairsDirectlyWithoutPlaceholder() {
    val fp = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
    val paired = com.ldq.rdp.tunnel.PairHostResult(
      hostName = "Studio-Desktop",
      hostFingerprint = fp,
      localFingerprint = fp,
      serverHost = "203.0.113.20",
      serverPort = 34880,
      room = "room-1",
      token = "tok-1",
      serverToken = "srv-tok",
      targetPort = 3389,
      streamPort = 34882,
    )
    val next = ProfileRepository.mergePairedProfile(emptyList(), paired)
    assertEquals(1, next.size)
    assertEquals("Studio-Desktop", next[0].name)
    assertEquals(SessionProtocol.DIRECT_STREAM, next[0].sessionProtocol)
    assertEquals("room-1", next[0].tunnelRoom)
    assertTrue(next[0].aggressivePunch)
  }
}
