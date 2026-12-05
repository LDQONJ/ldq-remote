package com.ldq.rdp.data

import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.RemoteControllerInfo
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
  fun cachedHostStatusesRoundTripKeepsExternalControllersAndDropsSelf() {
    val localFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val selfCtrl = RemoteControllerInfo(
      sessionId = "s-self",
      clientFp = "aabbccddeeff0011",
      deviceName = "My Tab",
      deviceType = "tablet",
      protocol = "stream",
      startedAtMs = 1_700_000_000_000L,
    )
    val externalCtrl = RemoteControllerInfo(
      sessionId = "s-ext",
      clientFp = "1122334455667788",
      deviceName = "Office PC",
      deviceType = "pc",
      protocol = "rdp",
      startedAtMs = 1_700_000_050_000L,
    )
    val input = mapOf(
      "pc-self-only" to HostProbeStatus(
        profileId = "pc-self-only",
        online = true,
        probed = true,
        latencyMs = 18L,
        activeControllers = listOf(selfCtrl),
      ),
      "pc-ext" to HostProbeStatus(
        profileId = "pc-ext",
        online = true,
        probed = true,
        latencyMs = 22L,
        activeControllers = listOf(selfCtrl, externalCtrl),
      ),
      "pc-offline" to HostProbeStatus(
        profileId = "pc-offline",
        online = false,
        probed = true,
        activeControllers = listOf(externalCtrl),
      ),
    )

    val json = ProfileRepository.encodeCachedHostStatusesJson(input, localFp)
    val restored = ProfileRepository.decodeCachedHostStatusesJson(json, localFp)
    assertTrue(restored["pc-self-only"]!!.online)
    assertTrue(restored["pc-self-only"]!!.activeControllers.isEmpty())
    assertEquals(1, restored["pc-ext"]!!.activeControllers.size)
    assertEquals("s-ext", restored["pc-ext"]!!.activeControllers[0].sessionId)
    assertEquals("Office PC", restored["pc-ext"]!!.activeControllers[0].deviceName)
    assertTrue(restored["pc-offline"]!!.activeControllers.isEmpty())

    // Decoding an external-only entry without a valid local fingerprint must fail closed.
    val restoredWithoutFp = ProfileRepository.decodeCachedHostStatusesJson(json, "")
    assertTrue(restoredWithoutFp["pc-ext"]!!.activeControllers.isEmpty())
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

  @Test
  fun mergePairedProfileHandlesDarwinMacHostAndCachedStatusRoundTrip() {
    val fp = "FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210"
    val pairedMac = com.ldq.rdp.tunnel.PairHostResult(
      hostName = "",
      hostFingerprint = fp,
      localFingerprint = fp,
      serverHost = "203.0.113.25",
      serverPort = 34880,
      room = "mac-mini",
      token = "tok-mac",
      streamPort = 34890,
      hostOs = "darwin",
    )
    val next = ProfileRepository.mergePairedProfile(emptyList(), pairedMac)
    assertEquals(1, next.size)
    assertEquals("darwin", next[0].hostOs)
    assertTrue(next[0].isMacOsHost)
    assertEquals("Mac 主机", next[0].name)
    assertEquals(SessionProtocol.DIRECT_STREAM, next[0].sessionProtocol)
    assertTrue(next[0].useVirtualDisplay)
    assertFalse(next[0].privacyScreen)
    assertFalse(next[0].autoUnlockWindows)

    val cachedJson = ProfileRepository.encodeCachedHostStatusesJson(
      mapOf(
        "mac-1" to HostProbeStatus(
          profileId = "mac-1",
          online = true,
          probed = true,
          latencyMs = 15L,
          probeRoute = "p2p",
          hostOs = "darwin",
          activeControllers = listOf(
            RemoteControllerInfo(
              sessionId = "s-mac-ctrl",
              clientFp = "0011223344556677",
              deviceName = "MacBook-Air",
              deviceType = "pc",
              hostOs = "darwin",
              protocol = "stream",
              startedAtMs = 1_700_000_000_000L,
            ),
          ),
        ),
      ),
      localFingerprint = fp,
    )
    val restored = ProfileRepository.decodeCachedHostStatusesJson(cachedJson, localFingerprint = fp)
    assertEquals("darwin", restored["mac-1"]?.hostOs)
    assertEquals("darwin", restored["mac-1"]?.activeControllers?.firstOrNull()?.hostOs)
  }
}
