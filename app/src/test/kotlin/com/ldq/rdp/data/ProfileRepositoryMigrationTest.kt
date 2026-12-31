package com.ldq.rdp.data

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.PairHostResult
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

  @Test
  fun mergePairedProfileHandlesAndroidScreenMetadataAndAutoTierDefaults() {
    val fp = "1122334455667788990011223344556677889900112233445566778899001122"
    val pairedAndroid = com.ldq.rdp.tunnel.PairHostResult(
      hostName = "Galaxy S23 Ultra",
      hostFingerprint = fp,
      localFingerprint = fp,
      serverHost = "203.0.113.30",
      serverPort = 34880,
      room = "s23-ultra",
      token = "tok-s23",
      streamPort = 34890,
      hostOs = "android",
      screenWidth = 1440,
      screenHeight = 3088,
    )
    val createdList = ProfileRepository.mergePairedProfile(emptyList(), pairedAndroid)
    assertEquals(1, createdList.size)
    val created = createdList.first()
    assertEquals("android", created.hostOs)
    assertEquals(1440, created.hostScreenWidth)
    assertEquals(3088, created.hostScreenHeight)
    assertEquals("auto", created.androidResolutionMode)
    assertEquals(0, created.width)
    assertEquals(0, created.height)
    assertFalse(created.useVirtualDisplay)
    assertFalse(created.privacyScreen)

    // Re-pairing with fixed tier preserves user's chosen tier and recalculates dimensions.
    val withTier = created.copy(
      androidResolutionMode = "1920",
      hostScreenWidth = 1080,
      hostScreenHeight = 2400,
      androidKeepUnlocked = true,
      androidDimScreen = true,
    )
    val updatedList = ProfileRepository.mergePairedProfile(listOf(withTier), pairedAndroid)
    assertEquals(1, updatedList.size)
    assertEquals("1920", updatedList.first().androidResolutionMode)
    assertEquals(1440, updatedList.first().hostScreenWidth)
    assertEquals(3088, updatedList.first().hostScreenHeight)
    assertEquals(896, updatedList.first().width)
    assertEquals(1920, updatedList.first().height)
    assertTrue(updatedList.first().androidKeepUnlocked)
    assertTrue(updatedList.first().androidDimScreen)
  }

  @Test
  fun applyAndroidHostTogglesUpdatesOnlyAndroidProfile() {
    val androidProf = com.ldq.rdp.model.ConnectionProfile(
      id = "and-1",
      name = "Galaxy S22 Ultra",
      host = "",
      hostOs = "android",
    )
    val winProf = com.ldq.rdp.model.ConnectionProfile(
      id = "win-1",
      name = "Workstation",
      host = "",
      hostOs = "windows",
    )
    val afterOn = ProfileRepository.applyAndroidHostToggles(
      profiles = listOf(androidProf, winProf),
      profileId = "and-1",
      keepUnlocked = true,
      dimScreen = true,
    )
    assertTrue(afterOn[0].androidKeepUnlocked)
    assertTrue(afterOn[0].androidDimScreen)
    assertFalse(afterOn[1].androidKeepUnlocked)
    assertFalse(afterOn[1].androidDimScreen)

    // Ignored for non-Android hosts even if invoked with their ID.
    val winAttempt = ProfileRepository.applyAndroidHostToggles(
      profiles = afterOn,
      profileId = "win-1",
      keepUnlocked = true,
      dimScreen = true,
    )
    assertFalse(winAttempt[1].androidKeepUnlocked)
    assertFalse(winAttempt[1].androidDimScreen)

    // Partial update off leaves the other flag intact cleanly.
    val afterDimOff = ProfileRepository.applyAndroidHostToggles(
      profiles = afterOn,
      profileId = "and-1",
      keepUnlocked = true,
      dimScreen = false,
    )
    assertTrue(afterDimOff[0].androidKeepUnlocked)
    assertFalse(afterDimOff[0].androidDimScreen)
  }

  @Test
  fun pairingOnlyKeepsRdpMicrophoneForTheSameBoundComputer() {
    val fp = "A".repeat(64)
    val paired = PairHostResult(
      hostName = "new", hostFingerprint = fp, localFingerprint = "C".repeat(64),
      serverHost = "relay.example.test:34880", serverPort = 34880, room = "lab", token = "new-token",
      hostOs = "windows",
    )
    val old = ConnectionProfile(
      id = "old", name = "old", host = "pc-a", sessionProtocol = SessionProtocol.RDP,
      tunnelRoom = paired.room, tunnelServer = paired.serverHost, redirectMicrophone = true,
    )
    fun merge(profile: ConnectionProfile, host: PairHostResult = paired): ConnectionProfile =
      ProfileRepository.mergePairedProfile(listOf(profile), host).single()

    val migrated = merge(old)
    assertEquals(old.id, migrated.id)
    assertEquals(fp, migrated.peerCertFingerprint)
    assertFalse(migrated.redirectMicrophone)
    assertFalse(merge(old.copy(transportMode = TransportMode.DIRECT_TCP)).redirectMicrophone)
    val bound = old.copy(peerCertFingerprint = fp.lowercase(), tunnelToken = "old-token")
    assertTrue(merge(bound).redirectMicrophone)
    assertFalse(merge(bound.copy(transportMode = TransportMode.DIRECT_TCP)).redirectMicrophone)
    assertFalse(merge(bound.copy(redirectMicrophone = false)).redirectMicrophone)
    assertFalse(merge(bound, paired.copy(hostOs = "android")).redirectMicrophone)
    assertFalse(merge(old.copy(peerCertFingerprint = "AA"), paired.copy(hostFingerprint = "AA")).redirectMicrophone)
  }

  @Test
  fun mergePairedProfileUpgradesPeerClientFingerprintPreservingRdpCredentials() {
    val hostFp = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    val newCliFp = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
    val legacyProfile = com.ldq.rdp.model.ConnectionProfile(
      id = "win-legacy-1",
      name = "Work-PC",
      host = "10.0.0.5",
      port = 3389,
      username = "Administrator",
      password = "MyRdpPassword!1",
      unlockPassword = "MyUnlockPin!2",
      sessionProtocol = SessionProtocol.RDP,
      width = 2560,
      height = 1440,
      peerCertFingerprint = hostFp,
      peerClientFingerprint = "",
      tunnelRoom = "work-pc",
      tunnelToken = "old-tok",
    )
    val paired = com.ldq.rdp.tunnel.PairHostResult(
      hostName = "Work-PC",
      hostFingerprint = hostFp,
      hostClientFingerprint = newCliFp.lowercase(),
      allowPeerControlMe = false,
      localFingerprint = newCliFp,
      serverHost = "203.0.113.50",
      serverPort = 34880,
      room = "work-pc",
      token = "rotated-tok",
      hostOs = "windows",
    )
    val merged = ProfileRepository.mergePairedProfile(listOf(legacyProfile), paired)
    assertEquals(1, merged.size)
    val upgraded = merged[0]
    assertEquals("win-legacy-1", upgraded.id)
    assertEquals(newCliFp, upgraded.peerClientFingerprint)
    assertEquals("rotated-tok", upgraded.tunnelToken)
    assertEquals(SessionProtocol.RDP, upgraded.sessionProtocol)
    assertEquals("Administrator", upgraded.username)
    assertEquals("MyRdpPassword!1", upgraded.password)
    assertEquals("MyUnlockPin!2", upgraded.unlockPassword)
    assertEquals(2560, upgraded.width)
    assertEquals(1440, upgraded.height)
  }

  @Test
  fun parseProbeResponsePreservesOnlineAndControlDeniedFlag() {
    val raw = """
      {
        "ok": true,
        "results": [
          {
            "profileId": "p1",
            "online": true,
            "latencyMs": 19,
            "probeRoute": "p2p",
            "hostOs": "windows",
            "controlDenied": true
          },
          {
            "profileId": "p2",
            "online": true,
            "latencyMs": 28,
            "probeRoute": "relay",
            "hostOs": "android",
            "controlDenied": false,
            "idleAccessDenied": true
          }
        ]
      }
    """.trimIndent()
    val parsed = com.ldq.rdp.tunnel.TunnelClientManager.parseProbeResponse(raw).getOrThrow()
    assertTrue(parsed["p1"]!!.online)
    assertTrue(parsed["p1"]!!.controlDenied)
    assertTrue(parsed["p1"]!!.idleAccessDenied)
    assertEquals(19L, parsed["p1"]!!.latencyMs)
    assertTrue(parsed["p2"]!!.online)
    assertFalse(parsed["p2"]!!.controlDenied)
    assertTrue(parsed["p2"]!!.idleAccessDenied)

    val reencoded = ProfileRepository.encodeCachedHostStatusesJson(parsed)
    val redecoded = ProfileRepository.decodeCachedHostStatusesJson(reencoded)
    assertTrue(redecoded["p1"]!!.controlDenied)
    assertTrue(redecoded["p1"]!!.idleAccessDenied)
    assertFalse(redecoded["p2"]!!.controlDenied)
    assertTrue(redecoded["p2"]!!.idleAccessDenied)
  }

  @Test
  fun muteWhenUnfocusedJsonRoundTripDefaultsTrueAndPreservesExplicitFalse() {
    assertTrue(ProfileRepository.decodeMuteWhenUnfocusedJson("{}"))

    val falseProfile = com.ldq.rdp.model.ConnectionProfile(
      id = "p-muted-off",
      name = "Stream PC",
      host = "10.0.0.8",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      muteWhenUnfocused = false,
    )
    val encodedFalse = ProfileRepository.encodeMuteWhenUnfocusedJson(falseProfile)
    assertFalse(ProfileRepository.decodeMuteWhenUnfocusedJson(encodedFalse))

    val trueProfile = falseProfile.copy(muteWhenUnfocused = true)
    val encodedTrue = ProfileRepository.encodeMuteWhenUnfocusedJson(trueProfile)
    assertTrue(ProfileRepository.decodeMuteWhenUnfocusedJson(encodedTrue))
  }

  @Test
  fun redirectClipboardJsonRoundTripDefaultsTrueAndPreservesExplicitFalse() {
    assertTrue(ProfileRepository.decodeRedirectClipboardJson("{}"))

    val falseProfile = com.ldq.rdp.model.ConnectionProfile(
      id = "p-clip-off",
      name = "Stream PC",
      host = "10.0.0.9",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      redirectClipboard = false,
    )
    val encodedFalse = ProfileRepository.encodeRedirectClipboardJson(falseProfile)
    assertFalse(ProfileRepository.decodeRedirectClipboardJson(encodedFalse))

    val trueProfile = falseProfile.copy(redirectClipboard = true)
    val encodedTrue = ProfileRepository.encodeRedirectClipboardJson(trueProfile)
    assertTrue(ProfileRepository.decodeRedirectClipboardJson(encodedTrue))
  }

  @Test
  fun mergePairedProfileAndFilterPeerUnpairRespectPeerPairedAtMs() {
    val hostFp = "1111111111111111111111111111111111111111111111111111111111111111"
    val cliFp = "2222222222222222222222222222222222222222222222222222222222222222"
    val paired = com.ldq.rdp.tunnel.PairHostResult(
      hostName = "PeerHost",
      hostFingerprint = hostFp,
      hostClientFingerprint = cliFp,
      allowPeerControlMe = false,
      localFingerprint = "3333333333333333333333333333333333333333333333333333333333333333",
      serverHost = "203.0.113.10",
      serverPort = 34880,
      room = "room-1",
      token = "tok-1",
      hostOs = "windows",
      pairedAtMs = 3000L,
    )
    val created = ProfileRepository.mergePairedProfile(emptyList(), paired)
    assertEquals(1, created.size)
    assertEquals(3000L, created[0].peerPairedAtMs)

    // Older or equal tombstone timestamp must be ignored after re-pair.
    val (keptStale, removedStale) = ProfileRepository.filterProfilesForPeerUnpair(
      existing = created,
      peerClientFp = cliFp,
      peerHostFp = hostFp,
      unpairedAtMs = 3000L,
    )
    assertEquals(1, keptStale.size)
    assertTrue(removedStale.isEmpty())

    // Strictly newer unpair timestamp removes the matched profile.
    val (keptNew, removedNew) = ProfileRepository.filterProfilesForPeerUnpair(
      existing = created,
      peerClientFp = "",
      peerHostFp = hostFp,
      unpairedAtMs = 3001L,
    )
    assertTrue(keptNew.isEmpty())
    assertEquals(1, removedNew.size)

    // Zero timestamp (online direct unpair without pairedAt comparison) matches by fingerprint.
    val (keptZero, removedZero) = ProfileRepository.filterProfilesForPeerUnpair(
      existing = created,
      peerClientFp = cliFp,
      peerHostFp = "",
      unpairedAtMs = 0L,
    )
    assertTrue(keptZero.isEmpty())
    assertEquals(1, removedZero.size)
  }
}
